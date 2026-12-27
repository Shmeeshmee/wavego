package sched

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/notify"
)

// answerPoll is how often a live supervisor with open questions looks for answer files (v2.12 SPEC Q3).
var answerPoll = 5 * time.Second

// notifyQuestion tells the owner a package asked (v2.12 SPEC Q8); tests replace it.
var notifyQuestion = notify.Question

// askedWithoutQuestion is the reason of a package whose report says STATUS: question with no QUESTION: line.
const askedWithoutQuestion = "asked without a question"

// askedPkg is a package of this supervisor in question, or continuing after its answer.
type askedPkg struct {
	n          int
	q          core.PkgQuestionData
	continuing bool   // its answer was picked up and its session is being resumed
	seated     bool   // a continuing one that holds its slot
	answer     string // the answer being continued with, put back if the continuation never starts
}

// asks is the runner's record of the packages in question; under askMu.
type asks struct {
	pkgs    map[core.PackageID]*askedPkg
	bases   map[int]string // the base head of each batch run so far, for continuations
	wake    chan struct{}  // closed when pkgs changes
	polling bool           // the answer poller runs
	closed  bool           // no answer is picked up and none continued any more (a graph run whose merging stopped)
}

// askState returns the record, made on first use; under askMu.
func (r *runner) askState() *asks {
	if r.ask == nil {
		r.ask = &asks{pkgs: map[core.PackageID]*askedPkg{}, bases: map[int]string{}, wake: make(chan struct{})}
	}
	return r.ask
}

// askChanged wakes whoever waits on the record; under askMu.
func (a *asks) changed() {
	close(a.wake)
	a.wake = make(chan struct{})
}

// setBase records the base head of batch n.
func (r *runner) setBase(n int, baseHead string) {
	r.askMu.Lock()
	defer r.askMu.Unlock()
	r.askState().bases[n] = baseHead
}

// asked records a package of batch n that ended with STATUS: question (v2.12 SPEC Q2): its lease is already
// released, its worktree, branch and session stay, its containers are stopped; pkg.question is emitted, the
// owner is notified, and the answer poller runs until it is answered.
func (r *runner) asked(n int, id core.PackageID, q core.PkgQuestionData) {
	r.emitData(core.EvPkgQuestion, n, id, q)
	first := ""
	if len(q.Questions) > 0 {
		first = q.Questions[0]
	}
	r.say("%s: asks the owner: %s; it waits for the answer (`wavego answer %s <text>`)", id, oneLine(first), questionID(r.id, id))
	r.endStacks(id, "", func() {
		wt := r.d.Repo.WorktreePath(r.plan.Prefix, id)
		if wt == "" || r.d.Docker == nil || !r.d.Docker.Available() {
			return
		}
		r.saveContainers(id, wt)
		if _, err := r.d.Docker.Stop(wt, r.root); err != nil {
			r.warn(n, id, fmt.Sprintf("stopping the containers of %s failed: %v", wt, err))
		}
	})
	r.track(n, id, q)
	text := strings.Join(q.Questions, "\n")
	cq := core.Question{ID: questionID(r.id, id), Kind: core.QuestionPackage, Blocking: true, Project: r.project,
		Repo: r.root, Run: r.id, Pkg: id, Text: text, Default: q.Default, Asked: r.d.Clock.Now()}
	if err := notifyQuestion(r.cfg(), cq, pageURL(r.cfg())); err != nil {
		r.log.Warn("the question notification failed", "pkg", id, "err", err)
	}
}

// track records id of batch n as waiting on its answer and starts the answer poller.
func (r *runner) track(n int, id core.PackageID, q core.PkgQuestionData) {
	r.askMu.Lock()
	a := r.askState()
	a.pkgs[id] = &askedPkg{n: n, q: q}
	a.changed()
	start := !a.polling
	a.polling = true
	r.askMu.Unlock()
	if start {
		go r.pollLoop()
	}
}

// pollLoop calls pollAnswers every answerPoll while a package of this supervisor waits on its answer.
func (r *runner) pollLoop() {
	for {
		select {
		case <-r.drainCh:
		case <-r.d.Clock.After(answerPoll):
			r.pollAnswers()
		}
		r.askMu.Lock()
		a := r.askState()
		if r.isDraining() || a.closed || a.waiting(0) == 0 {
			a.polling = false
			r.askMu.Unlock()
			return
		}
		r.askMu.Unlock()
	}
}

// waiting counts the packages of batch n (any batch for 0) waiting on their answer; under askMu.
func (a *asks) waiting(n int) int {
	k := 0
	for _, p := range a.pkgs {
		if !p.continuing && (n == 0 || p.n == n) {
			k++
		}
	}
	return k
}

// continuing counts the packages of batch n being continued with their answer; under askMu.
func (a *asks) continuingIn(n int) int {
	k := 0
	for _, p := range a.pkgs {
		if p.continuing && p.n == n {
			k++
		}
	}
	return k
}

// pollAnswers looks for answer files and continues those packages (v2.12 SPEC Q3); called by the poller and
// at each admission. A draining run picks up nothing: the answers stay for a resume.
func (r *runner) pollAnswers() {
	r.pollMu.Lock()
	defer r.pollMu.Unlock()
	if r.isDraining() || r.run == nil {
		return
	}
	r.askMu.Lock()
	var ids []core.PackageID
	for id, p := range r.askState().pkgs {
		if !p.continuing {
			ids = append(ids, id)
		}
	}
	r.askMu.Unlock()
	for _, id := range ids {
		path := answerPath(r.run.Dir(), id)
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(b))
		if text == "" {
			continue
		}
		r.askMu.Lock()
		a := r.askState()
		p := a.pkgs[id]
		if p == nil || p.continuing || a.closed {
			r.askMu.Unlock()
			continue
		}
		p.continuing, p.answer = true, text
		n := p.n
		a.changed()
		r.askMu.Unlock()
		by := answeredBy(r.run.Dir(), questionID(r.id, id))
		r.emitData(core.EvPkgAnswered, n, id, core.PkgAnsweredData{Text: text, By: by})
		if done, err := moveAnswer(r.run.Dir(), id); err != nil {
			r.warn(n, id, fmt.Sprintf("cannot move the answer file of %s: %v", id, err))
		} else {
			r.log.Info("answer picked up", "pkg", id, "moved", done)
		}
		r.say("%s: the owner answered; its session continues", id)
		go r.continueAsked(n, id, r.withResumeNote(resumeAnswerMessage(text)))
	}
}

// continueAsked resumes the package's session with message once admitted (v2.12 SPEC Q3). The resumed
// session may finish the package or ask again. When the run drains before the session starts, the answer is
// put back and the package returns to question, so that a resume continues it.
func (r *runner) continueAsked(n int, id core.PackageID, message string) {
	r.askMu.Lock()
	a := r.askState()
	p := a.pkgs[id]
	base := a.bases[n]
	r.askMu.Unlock()
	if p == nil {
		return
	}
	defer func() {
		r.askMu.Lock()
		if cur := a.pkgs[id]; cur == p && cur.continuing {
			delete(a.pkgs, id)
		}
		a.changed()
		r.askMu.Unlock()
	}()
	m := mode{resumeID: p.q.Session, answer: message}
	if !r.takeSlot() {
		r.unanswer(n, id, p)
		return
	}
	defer r.freeSlot()
	r.askMu.Lock()
	p.seated = true
	closed := a.closed
	a.changed()
	r.askMu.Unlock()
	if closed || r.isDraining() {
		r.unanswer(n, id, p)
		return
	}
	wait := r.startPackage(n, id, m, base)
	if wait == nil {
		st := r.state()
		if q := pkgIn(&st, n, id); q == nil || q.Status == core.PkgQueued {
			r.unanswer(n, id, p)
		}
		return
	}
	wait()
}

// unanswer puts back the answer of a package whose continuation never started: the answer file is written
// again (unless a newer one is there) and the package returns to question with the same questions.
func (r *runner) unanswer(n int, id core.PackageID, p *askedPkg) {
	path := answerPath(r.run.Dir(), id)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := writeAtomic(path, []byte(p.answer+"\n")); err != nil {
			r.warn(n, id, fmt.Sprintf("cannot put back the answer of %s: %v", id, err))
		}
	}
	r.emitData(core.EvPkgQuestion, n, id, p.q)
	r.askMu.Lock()
	a := r.askState()
	a.pkgs[id] = &askedPkg{n: n, q: p.q}
	a.changed()
	r.askMu.Unlock()
}

// waitAsked waits, after the sessions of batch n ended, until no package of the batch waits on its answer
// or is being continued with it (v2.12 SPEC Q2); a draining run waits only for the continued sessions. While
// it waits the supervisor stays alive with no session and says how many questions wait on the owner.
func (r *runner) waitAsked(n int) {
	said := -1
	for {
		r.askMu.Lock()
		a := r.askState()
		waiting, cont, wake := a.waiting(n), a.continuingIn(n), a.wake
		r.askMu.Unlock()
		draining := r.isDraining()
		if cont == 0 && (waiting == 0 || draining) {
			return
		}
		if waiting > 0 && waiting != said && cont == 0 && !draining {
			r.say("batch %d: waiting on you: %d question(s); answer with `wavego questions` and `wavego answer`", n, waiting)
			said = waiting
		}
		if draining {
			<-wake
			continue
		}
		select {
		case <-wake:
		case <-r.drainCh:
		}
	}
}

// The packages askedNow counts.
func unanswered(p *askedPkg) bool { return !p.continuing }
func continuing(p *askedPkg) bool { return p.continuing }
func unseated(p *askedPkg) bool   { return p.continuing && !p.seated }

// askedNow counts the packages in question or continuing that is picks.
func (r *runner) askedNow(is func(*askedPkg) bool) int {
	r.askMu.Lock()
	defer r.askMu.Unlock()
	k := 0
	for _, p := range r.askState().pkgs {
		if is(p) {
			k++
		}
	}
	return k
}

// isAsked reports whether package id is in question or continues after its answer.
func (r *runner) isAsked(id core.PackageID) bool {
	r.askMu.Lock()
	defer r.askMu.Unlock()
	return r.askState().pkgs[id] != nil
}

// askWake is closed at the next change of the packages in question.
func (r *runner) askWake() <-chan struct{} {
	r.askMu.Lock()
	defer r.askMu.Unlock()
	return r.askState().wake
}

// closeAsks leaves every question open from now on, for a resume; sessions that continue already go on.
func (r *runner) closeAsks() {
	r.askMu.Lock()
	defer r.askMu.Unlock()
	r.askState().closed = true
}

// questionsIn counts the packages of batch n in question in the run's state.
func questionsIn(st *core.RunState, n int, ids []core.PackageID) int {
	k := 0
	for _, id := range ids {
		if p := pkgIn(st, n, id); p != nil && p.Status == core.PkgQuestion {
			k++
		}
	}
	return k
}

// questionID is the id of a package question (v2.12 SPEC Q1).
func questionID(run string, id core.PackageID) string { return "p:" + run + ":" + string(id) }

// answerPath is where the answer to package id's question is written (v2.12 SPEC Q3).
func answerPath(runDir string, id core.PackageID) string {
	return filepath.Join(runDir, "answers", string(id)+".md")
}

// moveAnswer moves the answer file of id to answers/done/<pkg>-<n>.md, n the first number not taken.
func moveAnswer(runDir string, id core.PackageID) (string, error) {
	doneDir := filepath.Join(runDir, "answers", "done")
	if err := os.MkdirAll(doneDir, 0o755); err != nil {
		return "", err
	}
	for k := 1; ; k++ {
		dst := filepath.Join(doneDir, fmt.Sprintf("%s-%d.md", id, k))
		if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
			return dst, os.Rename(answerPath(runDir, id), dst)
		}
	}
}

// writeAtomic writes path through a temporary file in its folder.
func writeAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// answeredBy returns who answered question qid: the "by" of its last line in answers.jsonl, "" when none.
func answeredBy(runDir, qid string) string {
	f, err := os.Open(filepath.Join(runDir, "answers.jsonl"))
	if err != nil {
		return ""
	}
	defer f.Close()
	by := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var l struct {
			ID string `json:"id"`
			By string `json:"by"`
		}
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.ID == qid {
			by = l.By
		}
	}
	return by
}

// pageURL is the page's address for a notification's link.
func pageURL(cfg config.Config) string {
	if cfg.Serve.Addr == "" {
		return ""
	}
	return "http://" + cfg.Serve.Addr
}

// cfg returns the config as last loaded.
func (r *runner) cfg() config.Config {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	return r.d.Cfg
}

// readQuestion reads a package report that asks (v2.12 SPEC Q2): asks is true when its STATUS is question;
// questions are the lines under QUESTION: until the next field, def the DEFAULT: text. internal/report
// imports this package, so its ParseQuestion cannot be called from here; this reads the same fields.
func readQuestion(report string) (asks bool, questions []string, def string) {
	lines := strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n")
	field := ""
	status := ""
	var defs []string
	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "```") {
			continue
		}
		if key, val, ok := reportField(t); ok {
			field = key
			switch key {
			case "STATUS":
				if status == "" {
					status = strings.ToLower(strings.Trim(val, "*`_ ."))
				}
			case "QUESTION", "QUESTIONS":
				if val != "" {
					questions = append(questions, val)
				}
			case "DEFAULT":
				if val != "" {
					defs = append(defs, val)
				}
			}
			continue
		}
		if t == "" {
			continue
		}
		switch field {
		case "QUESTION", "QUESTIONS":
			questions = append(questions, t)
		case "DEFAULT":
			defs = append(defs, t)
		}
	}
	return status == "question", questions, strings.Join(defs, " ")
}

// reportFields are the fields of a package report (brief's report form, v2.12 SPEC Q2).
var reportFields = map[string]bool{"PACKAGE": true, "STATUS": true, "COMMIT": true, "BUILT": true, "CHECKS": true,
	"READINGS": true, "QUESTION": true, "QUESTIONS": true, "DEFAULT": true, "INTEGRATION": true, "WIRING": true,
	"DEFERRED": true, "QUESTIONS FOR A PERSON": true, "STOP REASON": true}

// reportField reads a report line that opens a field: KEY: value, possibly in bold, under a heading mark or
// a list mark.
func reportField(t string) (key, val string, ok bool) {
	t = strings.TrimLeft(t, "#>-* \t")
	k, v, found := strings.Cut(t, ":")
	if !found {
		return "", "", false
	}
	k = strings.ToUpper(strings.Trim(k, "*_ "))
	if !reportFields[k] {
		return "", "", false
	}
	return k, strings.TrimSpace(strings.Trim(strings.TrimSpace(v), "*_")), true
}
