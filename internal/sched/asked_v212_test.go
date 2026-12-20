package sched

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

const askReport = "PACKAGE: 1.1 Package 1.1\nSTATUS: question\nCOMMIT: c1\nQUESTION:\n1. Keep the old flag?\n2. Which name, wait or hold?\nDEFAULT: keep the flag and call it wait\nQUESTIONS FOR A PERSON: none\n"

// asker scripts package id: each session writes the next report of reports (the last one repeats) and the
// specs it got are kept.
type asker struct {
	mu      sync.Mutex
	reports []string
	specs   []core.SessionSpec
}

func (a *asker) script(spec core.SessionSpec) core.SessionResult {
	a.mu.Lock()
	k := len(a.specs)
	a.specs = append(a.specs, spec)
	text := a.reports[min(k, len(a.reports)-1)]
	a.mu.Unlock()
	if p := envOf(spec, "WAVEGO_REPORT"); p != "" {
		_ = os.WriteFile(p, []byte(text), 0o644)
	}
	sid := spec.SessionID
	if spec.ResumeID != "" {
		sid = spec.ResumeID
	}
	return core.SessionResult{SessionID: sid}
}

func (a *asker) got() []core.SessionSpec {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]core.SessionSpec(nil), a.specs...)
}

// captureQuestions replaces the question notification for one test.
func captureQuestions(t *testing.T) func() []core.Question {
	var mu sync.Mutex
	var got []core.Question
	old := notifyQuestion
	notifyQuestion = func(_ config.Config, q core.Question, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, q)
		return nil
	}
	t.Cleanup(func() { notifyQuestion = old })
	return func() []core.Question {
		mu.Lock()
		defer mu.Unlock()
		return append([]core.Question(nil), got...)
	}
}

// created waits until the run exists.
func (w *world) created() {
	w.t.Helper()
	until(w.t, "the run", func() bool { w.store.mu.Lock(); defer w.store.mu.Unlock(); return len(w.store.runs) == 1 })
}

func (w *world) count(typ string) int {
	k := 0
	for _, e := range w.events() {
		if e.Type == typ {
			k++
		}
	}
	return k
}

func (w *world) runState() core.RunState {
	st, _ := w.store.only(w.t).State()
	return st
}

// answer writes the owner's answer for pkg and moves the fake time until the supervisor picked it up.
func (w *world) answer(pkg, text string, picked int) {
	w.t.Helper()
	writeFile(w.t, filepath.Join(w.store.only(w.t).Dir(), "answers", pkg+".md"), text+"\n")
	until(w.t, "the answer picked up", func() bool {
		if w.count(core.EvPkgAnswered) >= picked {
			return true
		}
		w.clock.Advance(answerPoll)
		return false
	})
}

// A package that asks frees its lease and keeps its worktree, the others of its batch finish, the
// integration waits, the run stays active and says it waits on the owner; the answer resumes the same
// session with Q3's message, and the package finishes.
func TestAskWaitsAndAnswerContinues(t *testing.T) {
	notes := captureQuestions(t)
	w := newWorld(t, "1.1 1.2")
	a := &asker{reports: []string{askReport, "STATUS: done\n"}}
	w.launc.scripts["1.1"] = a.script
	ch := w.start(w.opts())
	w.created()

	until(t, "the question", func() bool { return w.has(core.EvPkgQuestion) })
	until(t, "1.2 done", func() bool { st := w.runState(); p := st.Pkg("1.2"); return p != nil && p.Status == core.PkgDone })
	until(t, "the waiting line", func() bool { return strings.Contains(w.out.String(), "waiting on you: 1 question(s)") })

	st := w.runState()
	p := st.Pkg("1.1")
	if p.Status != core.PkgQuestion || p.Question == nil || st.Questions != 1 || st.Status != core.RunRunning {
		t.Fatalf("state %s %d %+v", st.Status, st.Questions, p)
	}
	q := p.Question
	first := a.got()[0]
	if !slices.Equal(q.Questions, []string{"1. Keep the old flag?", "2. Which name, wait or hold?"}) ||
		q.Default != "keep the flag and call it wait" || q.Session != first.SessionID || q.Session == "" {
		t.Fatalf("question %+v, first session %q", q, first.SessionID)
	}
	if w.has(core.EvIntegrationStarted) || w.has(core.EvRunFinished) {
		t.Fatalf("the integration or the end did not wait: %v", w.types())
	}
	for _, e := range w.events() {
		if e.Type == core.EvPkgFinalized && e.Pkg == "1.1" {
			t.Fatalf("1.1 was finalized: %s", e.Data)
		}
	}
	// The lease of 1.1 is released; its worktree stays and its containers are stopped.
	w.queue.mu.Lock()
	lease := ""
	for i, r := range w.queue.reqs {
		if r.Pkg == "1.1" {
			lease = fmt.Sprintf("lease-%d", i+1)
		}
	}
	released := slices.Contains(w.queue.released, lease)
	w.queue.mu.Unlock()
	if !released {
		t.Fatalf("the lease %s of 1.1 is not released", lease)
	}
	wt := w.repo.WorktreePath(prefix, "1.1")
	if !w.repo.IsWorktree(wt) {
		t.Fatalf("the worktree of 1.1 is gone")
	}
	w.dock.mu.Lock()
	stopped := slices.Contains(w.dock.stopped, filepath.Base(wt))
	w.dock.mu.Unlock()
	if !stopped {
		t.Fatalf("the containers of 1.1 were not stopped")
	}
	if ns := notes(); len(ns) != 1 || ns[0].ID != questionID(st.ID, "1.1") || ns[0].Kind != core.QuestionPackage ||
		!ns[0].Blocking || !strings.HasPrefix(ns[0].Text, "1. Keep the old flag?") || ns[0].Default == "" {
		t.Fatalf("notifications %+v", ns)
	}
	if _, active, _ := w.store.Active(w.root, prefix); !active {
		t.Fatalf("the run is no longer active")
	}

	w.answer("1.1", "Keep it, call it wait.", 1)
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	specs := a.got()
	if len(specs) != 2 {
		t.Fatalf("%d sessions of 1.1", len(specs))
	}
	want := "The owner answered your question:\n\nKeep it, call it wait.\n\nContinue the package from where you stopped. The rules and the report format are unchanged."
	if specs[1].ResumeID != first.SessionID || specs[1].Prompt != want || specs[1].Dir != first.Dir {
		t.Fatalf("resumed spec %q %q in %s", specs[1].ResumeID, specs[1].Prompt, specs[1].Dir)
	}
	var ans core.PkgAnsweredData
	for _, e := range w.events() {
		if e.Type == core.EvPkgAnswered {
			_ = e.Decode(&ans)
		}
	}
	if ans.Text != "Keep it, call it wait." {
		t.Fatalf("answered %+v", ans)
	}
	dir := w.store.only(t).Dir()
	if _, err := os.Stat(filepath.Join(dir, "answers", "done", "1.1-1.md")); err != nil {
		t.Fatalf("the answer was not moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "answers", "1.1.md")); err == nil {
		t.Fatalf("the answer file stays")
	}
	if st := w.runState(); st.Pkg("1.1").Status != core.PkgDone || st.Questions != 0 || st.Status != core.RunFinished {
		t.Fatalf("end state %s %d %+v", st.Status, st.Questions, st.Pkg("1.1"))
	}
}

// A resumed session may ask again; a second answer continues it again, and who answered is read from
// answers.jsonl.
func TestAskAgain(t *testing.T) {
	captureQuestions(t)
	w := newWorld(t, "1.1")
	again := strings.Replace(askReport, "1. Keep the old flag?", "1. And the new one?", 1)
	a := &asker{reports: []string{askReport, again, "STATUS: done\n"}}
	w.launc.scripts["1.1"] = a.script
	ch := w.start(w.opts())
	w.created()

	until(t, "the question", func() bool { return w.count(core.EvPkgQuestion) == 1 })
	dir := w.store.only(t).Dir()
	writeFile(t, filepath.Join(dir, "answers.jsonl"), fmt.Sprintf(`{"id":%q,"by":"chat","text":"one"}`+"\n", questionID(w.store.only(t).ID(), "1.1")))
	w.answer("1.1", "one", 1)
	until(t, "the second question", func() bool { return w.count(core.EvPkgQuestion) == 2 })
	if st := w.runState(); st.Pkg("1.1").Status != core.PkgQuestion || st.Pkg("1.1").Question.Questions[0] != "1. And the new one?" {
		t.Fatalf("asked again: %+v", st.Pkg("1.1"))
	}
	f, err := os.OpenFile(filepath.Join(dir, "answers.jsonl"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, `{"id":%q,"by":"page","text":"two"}`+"\n", questionID(w.store.only(t).ID(), "1.1"))
	_ = f.Close()
	w.answer("1.1", "two", 2)
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	specs := a.got()
	if len(specs) != 3 || specs[2].ResumeID != specs[0].SessionID || !strings.Contains(specs[2].Prompt, "\n\ntwo\n\n") {
		t.Fatalf("specs %+v", specs)
	}
	var bys []string
	for _, e := range w.events() {
		if e.Type == core.EvPkgAnswered {
			var d core.PkgAnsweredData
			_ = e.Decode(&d)
			bys = append(bys, d.By)
		}
	}
	if !slices.Equal(bys, []string{"chat", "page"}) {
		t.Fatalf("answered by %q", bys)
	}
	for _, f := range []string{"1.1-1.md", "1.1-2.md"} {
		if _, err := os.Stat(filepath.Join(dir, "answers", "done", f)); err != nil {
			t.Fatalf("answer %s: %v", f, err)
		}
	}
}

// A drain while a question waits ends the run stopped; the question and an answer written after the drain
// are kept.
func TestDrainWithQuestion(t *testing.T) {
	captureQuestions(t)
	w := newWorld(t, "1.1 1.2", "2.1")
	w.launc.scripts["1.1"] = (&asker{reports: []string{askReport}}).script
	ch := w.start(w.opts())
	w.created()
	until(t, "the waiting line", func() bool { return strings.Contains(w.out.String(), "waiting on you: 1 question(s)") })
	w.ints <- Interrupt{By: "stop"}
	err := w.wait(ch)
	if err == nil {
		t.Fatalf("the run finished")
	}
	f := w.finished(t)
	if f.Status != core.RunStopped || !strings.Contains(f.Reason, "1 question(s) wait on you") {
		t.Fatalf("finished %+v", f)
	}
	st := w.runState()
	if st.Questions != 1 || st.Pkg("1.1").Status != core.PkgQuestion || st.Pkg("1.1").Question == nil {
		t.Fatalf("state %d %+v", st.Questions, st.Pkg("1.1"))
	}
	if w.has(core.EvIntegrationStarted) || st.Pkg("2.1") != nil && st.Pkg("2.1").Status != core.PkgPending {
		t.Fatalf("work went on: %v", w.types())
	}
	if w.has(core.EvPkgAnswered) {
		t.Fatalf("a drained run picked up an answer")
	}
}

// A report with STATUS: question and no QUESTION: line is a stopped package with the reason.
func TestAskWithoutQuestion(t *testing.T) {
	notes := captureQuestions(t)
	w := newWorld(t, "1.1")
	w.launc.scripts["1.1"] = (&asker{reports: []string{"STATUS: question\nDEFAULT: go on\n"}}).script
	if err := w.wait(w.start(w.opts())); err == nil {
		t.Fatalf("the run finished")
	}
	st := w.runState()
	p := st.Pkg("1.1")
	if p.Status != core.PkgLeft || p.Reason != askedWithoutQuestion || w.has(core.EvPkgQuestion) || len(notes()) != 0 {
		t.Fatalf("package %+v", p)
	}
	if f := w.finished(t); f.Status != core.RunStopped || !strings.Contains(f.Reason, askedWithoutQuestion) {
		t.Fatalf("finished %+v", f)
	}
}

func TestReadQuestion(t *testing.T) {
	for _, c := range []struct {
		report string
		asks   bool
		qs     []string
		def    string
	}{
		{askReport, true, []string{"1. Keep the old flag?", "2. Which name, wait or hold?"}, "keep the flag and call it wait"},
		{"**STATUS:** Question\n**QUESTION:** 1. One?\n\n2. Two: really?\n**DEFAULT:** the first\nREADINGS: x\n", true,
			[]string{"1. One?", "2. Two: really?"}, "the first"},
		{"STATUS: question\nDEFAULT: go\n", true, nil, "go"},
		{"STATUS: done\nQUESTIONS FOR A PERSON: none\n", false, nil, ""},
		{"```\nSTATUS: question\nQUESTION: 1. Fenced?\n```\n", true, []string{"1. Fenced?"}, ""},
	} {
		asks, qs, def := readQuestion(c.report)
		if asks != c.asks || !slices.Equal(qs, c.qs) || def != c.def {
			t.Errorf("readQuestion(%q) = %v %q %q", c.report, asks, qs, def)
		}
	}
}
