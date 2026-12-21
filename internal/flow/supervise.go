package flow

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/pr"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// Poll is how often the supervisor looks at its runs, its lands and its events (SPEC F3).
const Poll = 10 * time.Second

// storePrefix names a stored plan on wavego run's command line (mcp.StorePrefix).
const storePrefix = "store:"

// flowStore is what create.go and supervise.go use of Store (store.go, package 1.2).
type flowStore interface {
	Create(m Meta) error
	Append(project, id string, e Event) error
	List(repo string) ([]State, error)
	Dir(project, id string) string
}

// storeOf returns the flow store of d; tests replace it.
var storeOf = func(d Deps) (flowStore, error) { return d.Store, nil }

// The data of the events this package appends. Every field is optional; a reader takes what it knows.
type (
	createdData struct {
		Deps map[string][]string `json:"deps"`
		Why  map[string][]string `json:"why,omitempty"`
	}
	supervisorData struct {
		PID int `json:"pid"`
	}
	planData struct {
		Run    string `json:"run,omitempty"`
		Land   string `json:"land,omitempty"`
		Status string `json:"status,omitempty"` // plan.run_ended: the run's status
		Result string `json:"result,omitempty"` // plan.stuck after a land: the land's result for the pull request
		Reason string `json:"reason,omitempty"`
		Todo   string `json:"todo,omitempty"`
		PR     int    `json:"pr,omitempty"`
		PRURL  string `json:"pr_url,omitempty"`
		// PRs and PRURLs are the run's pull requests in stack order when it opened more than one (v2.22 SPEC
		// S2); PR and PRURL are then the first of them. Left out for a run with one pull request.
		PRs      []int    `json:"prs,omitempty"`
		PRURLs   []string `json:"pr_urls,omitempty"`
		Question string   `json:"question,omitempty"` // plan.stuck: the flow question's id, when it has one
		Kind     string   `json:"kind,omitempty"`     // plan.stuck: run | land | start
		Resumed  bool     `json:"resumed,omitempty"`  // plan.started: the stopped run was resumed
		Started  bool     `json:"started,omitempty"`  // plan.landing: the land was started (its id may come later)
		Note     string   `json:"note,omitempty"`     // plan.landing: the owner's note for the land (SPEC N2)
	}
	answerData struct {
		Text    string `json:"text,omitempty"`
		Answer  string `json:"answer,omitempty"`
		Verdict string `json:"verdict,omitempty"`
		By      string `json:"by,omitempty"`
	}
	finishedData struct {
		Merged  int `json:"merged"`
		Skipped int `json:"skipped"`
		Stuck   int `json:"stuck"`
	}
	prData struct {
		URL string `json:"url"`
	}
)

// The kinds of stuck plan.
const (
	stuckRun   = "run"   // its run stopped; the run's own stopped question stands for it (SPEC F4)
	stuckLand  = "land"  // its land did not merge; a flow question
	stuckStart = "start" // its run did not start; a flow question
)

// planRow is one plan as the supervisor sees it, replayed from the events.
type planRow struct {
	name, state, run, land, reason, todo, prURL, question, kind string
	note                                                        string // the note of the land queued last
	pr                                                          int
	prs                                                         []int    // the parts in stack order, when several (SPEC S2)
	prURLs                                                      []string // their addresses, same order
	landStarted                                                 bool
	startedAt, landAt                                           time.Time
	queued                                                      int // the event index that queued its land
	answer                                                      *answerData
}

// flowView is a flow as the supervisor sees it.
type flowView struct {
	meta   Meta
	status string
	pid    int
	prURL  string
	deps   map[string][]string
	why    map[string][]string // flow.created's reasons, and those of the plans added
	hasDep bool                // flow.created named the dependencies
	added  map[string][]string // the dependencies of each plan added after the flow was made (SPEC G2)
	plans  []*planRow
	byName map[string]*planRow
}

// readEvents reads the flow's events.jsonl; a line that does not parse is left out.
func readEvents(dir string) ([]Event, error) {
	f, err := os.Open(filepath.Join(dir, "events.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Type != "" {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

// readMeta reads the flow's flow.json.
func readMeta(dir string) (Meta, error) {
	data, err := os.ReadFile(filepath.Join(dir, "flow.json"))
	if err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(data, &m); err != nil {
		return Meta{}, fmt.Errorf("read %s: %w", filepath.Join(dir, "flow.json"), err)
	}
	return m, nil
}

// replay folds the events into the supervisor's view of the flow.
func replay(m Meta, events []Event) *flowView {
	f := &flowView{meta: m, status: FlowRunning, byName: map[string]*planRow{}}
	for _, n := range m.Plans {
		p := &planRow{name: n, state: PlanWaiting}
		f.plans = append(f.plans, p)
		f.byName[n] = p
	}
	for i, e := range events {
		var d planData
		if len(e.Data) > 0 {
			_ = json.Unmarshal(e.Data, &d)
		}
		switch e.Type {
		case "flow.created":
			var c createdData
			if json.Unmarshal(e.Data, &c) == nil && c.Deps != nil {
				f.deps, f.hasDep = c.Deps, true
				f.why = c.Why
			}
		case EventAdded:
			if e.Plan == "" || f.byName[e.Plan] != nil {
				break
			}
			var a addedData
			_ = json.Unmarshal(e.Data, &a)
			p := &planRow{name: e.Plan, state: PlanWaiting}
			f.plans = append(f.plans, p)
			f.byName[e.Plan] = p
			f.meta.Plans = append(append([]string(nil), f.meta.Plans...), e.Plan)
			if f.added == nil {
				f.added = map[string][]string{}
			}
			f.added[e.Plan] = append([]string{}, a.Deps...)
			if f.why == nil {
				f.why = map[string][]string{}
			}
			f.why[e.Plan] = a.Why
		case "supervisor.started":
			var s supervisorData
			_ = json.Unmarshal(e.Data, &s)
			f.pid = s.PID
			if f.status != FlowFinished {
				f.status = FlowRunning
			}
		case "flow.stopping":
			if f.status == FlowRunning {
				f.status = FlowStopping
			}
		case "flow.stopped":
			if f.status != FlowFinished {
				f.status = FlowStopped
			}
		case "flow.finished":
			f.status = FlowFinished
		case "flow.pr":
			var p prData
			if json.Unmarshal(e.Data, &p) == nil {
				f.prURL = p.URL
			}
		}
		p := f.byName[e.Plan]
		if p == nil || !strings.HasPrefix(e.Type, "plan.") {
			continue
		}
		switch e.Type {
		case "plan.started":
			if d.Run != "" || p.state != PlanRunning {
				p.run = d.Run
			}
			if p.state != PlanRunning {
				p.startedAt = e.Time
			}
			p.note = ""
			p.state, p.reason, p.todo, p.question, p.kind, p.answer = PlanRunning, "", "", "", "", nil
		case "plan.landing":
			if p.state != PlanLanding || (d.Land == "" && !d.Started) {
				p.queued = i
				p.land, p.landStarted, p.note = "", false, d.Note
			}
			if d.Note != "" {
				p.note = d.Note
			}
			if d.Started || d.Land != "" {
				if !p.landStarted {
					p.landAt = e.Time
				}
				p.landStarted = true
			}
			if d.Land != "" {
				p.land = d.Land
			}
			if d.PR != 0 {
				p.pr, p.prs = d.PR, d.PRs
			}
			if d.PRURL != "" {
				p.prURL, p.prURLs = d.PRURL, d.PRURLs
			}
			p.state, p.reason, p.todo, p.question, p.kind, p.answer = PlanLanding, "", "", "", "", nil
		case "plan.merged":
			p.state, p.reason, p.todo, p.question, p.kind, p.answer = PlanMerged, "", "", "", "", nil
			p.landStarted = false
		case "plan.stuck":
			p.state, p.reason, p.todo, p.question, p.kind, p.answer = PlanStuck, d.Reason, d.Todo, d.Question, d.Kind, nil
			p.landStarted = false
			if d.Land != "" {
				p.land = d.Land
			}
			if d.PR != 0 {
				p.pr, p.prs = d.PR, d.PRs
			}
			if d.PRURL != "" {
				p.prURL, p.prURLs = d.PRURL, d.PRURLs
			}
		case "plan.skipped":
			p.state, p.reason, p.question, p.kind, p.answer = PlanSkipped, d.Reason, "", "", nil
			p.landStarted = false
		case "plan.answered":
			if p.state == PlanStuck {
				var a answerData
				_ = json.Unmarshal(e.Data, &a)
				p.answer = &a
			}
		}
	}
	return f
}

// load reads the flow from its folder.
func load(fs flowStore, project, id string) (*flowView, string, error) {
	dir := fs.Dir(project, id)
	m, err := readMeta(dir)
	if err != nil {
		return nil, dir, fmt.Errorf("flow %s: %w", id, err)
	}
	events, err := readEvents(dir)
	if err != nil {
		return nil, dir, fmt.Errorf("flow %s: %w", id, err)
	}
	return replay(m, events), dir, nil
}

// supervisor is one Supervise call.
type supervisor struct {
	ctx     context.Context
	d       Deps
	fs      flowStore
	project string
	id      string
	f       *flowView
	remote  string
	prefix  map[string]string // plan -> its prefix, read when needed
}

// Supervise runs the supervisor of a flow: the --_flow process (SPEC F3). It returns when the flow is
// finished or stopped, or when ctx ends.
func Supervise(ctx context.Context, d Deps, project, id string) error {
	d = withDefaults(d)
	s, err := newSupervisor(ctx, d, project, id)
	if err != nil || s == nil {
		return err
	}
	for {
		done, err := s.tick()
		if err != nil || done {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-d.Clock.After(Poll):
		}
	}
}

// newSupervisor checks that no other supervisor of the flow lives and records this one; nil when the flow
// has finished.
func newSupervisor(ctx context.Context, d Deps, project, id string) (*supervisor, error) {
	fs, err := storeOf(d)
	if err != nil {
		return nil, err
	}
	f, _, err := load(fs, project, id)
	if err != nil {
		return nil, err
	}
	if f.status == FlowFinished {
		fmt.Fprintf(d.Out, "flow %s has finished\n", id)
		return nil, nil
	}
	if f.pid > 0 && f.pid != os.Getpid() && pidAlive(f.pid) {
		return nil, fmt.Errorf("flow %s: its supervisor (pid %d) still runs; a second one is never started", id, f.pid)
	}
	s := &supervisor{ctx: ctx, d: d, fs: fs, project: project, id: id, f: f, prefix: map[string]string{}}
	if err := s.emit("supervisor.started", "", supervisorData{PID: os.Getpid()}); err != nil {
		return nil, err
	}
	s.remote = remoteName(ctx, d.Runner, s.root())
	return s, nil
}

func (s *supervisor) root() string {
	if s.f != nil && s.f.meta.Repo != "" {
		return s.f.meta.Repo
	}
	return s.d.Repo.Root()
}

// emit appends one event.
func (s *supervisor) emit(typ, planName string, data any) error {
	return emit(s.d, s.fs, s.project, s.id, typ, planName, data)
}

func emit(d Deps, fs flowStore, project, id, typ, planName string, data any) error {
	e := Event{Type: typ, Time: d.Clock.Now(), Plan: planName}
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		e.Data = raw
	}
	if err := fs.Append(project, id, e); err != nil {
		return fmt.Errorf("flow %s: record %s: %w", id, typ, err)
	}
	return nil
}

// reload reads the events again after a change.
func (s *supervisor) reload() error {
	f, _, err := load(s.fs, s.project, s.id)
	if err != nil {
		return err
	}
	s.f = f
	return nil
}

// tick is one look at the flow: it records what ended and starts what may start. done: the flow is finished
// or stopped.
func (s *supervisor) tick() (done bool, err error) {
	if err := s.reload(); err != nil {
		return false, err
	}
	switch s.f.status {
	case FlowFinished, FlowStopped:
		return true, nil
	}
	// What ended: runs, lands, answers.
	for _, p := range s.f.plans {
		var err error
		switch p.state {
		case PlanRunning:
			err = s.checkRun(p)
		case PlanStuck:
			err = s.checkStuck(p)
		case PlanLanding:
			if p.landStarted {
				err = s.checkLand(p)
			}
		}
		if err != nil {
			return false, err
		}
	}
	if err := s.reload(); err != nil {
		return false, err
	}
	if s.f.status == FlowRunning {
		for _, p := range s.f.plans {
			if p.state == PlanWaiting && s.ready(p) {
				if err := s.start(p); err != nil {
					return false, err
				}
			}
		}
		if err := s.nextLand(); err != nil {
			return false, err
		}
		if err := s.reload(); err != nil {
			return false, err
		}
	}
	if s.f.status == FlowStopping && !s.inFlight() {
		if err := s.emit("flow.stopped", "", nil); err != nil {
			return false, err
		}
		fmt.Fprintf(s.d.Out, "flow %s stopped\n", s.id)
		return true, nil
	}
	if s.ended() {
		return true, s.finish()
	}
	return false, nil
}

// ready says whether every plan p depends on has merged or was skipped.
func (s *supervisor) ready(p *planRow) bool {
	for _, dep := range s.depsOf(p.name) {
		q := s.f.byName[dep]
		if q != nil && q.state != PlanMerged && q.state != PlanSkipped {
			return false
		}
	}
	return true
}

// depsOf are the plans name waits for: from its plan.added, else from flow.created, else every earlier plan
// of the list (the safe order when the lanes are not known).
func (s *supervisor) depsOf(name string) []string {
	if d, ok := s.f.added[name]; ok {
		return d
	}
	if s.f.hasDep {
		return s.f.deps[name]
	}
	var out []string
	for _, n := range s.f.meta.Plans {
		if n == name {
			break
		}
		out = append(out, n)
	}
	return out
}

// inFlight says whether a run or a land the flow started is still going.
func (s *supervisor) inFlight() bool {
	for _, p := range s.f.plans {
		if p.state == PlanRunning || (p.state == PlanLanding && p.landStarted) {
			return true
		}
	}
	return false
}

// ended says whether no plan is waiting, running, landing or stuck.
func (s *supervisor) ended() bool {
	for _, p := range s.f.plans {
		switch p.state {
		case PlanWaiting, PlanRunning, PlanLanding, PlanStuck:
			return false
		}
	}
	return true
}

// start fetches the target and starts p's run (SPEC F3 step 1).
func (s *supervisor) start(p *planRow) error {
	target := s.f.meta.Target
	if err := s.fetch(target); err != nil {
		return s.stuck(p, planData{Kind: stuckStart, Reason: "the run did not start: " + err.Error()})
	}
	out, err := s.d.Exec(s.ctx, s.root(), "run", storePrefix+p.name, "--all", "--detach", "--pr", "plan",
		"--base", target, "--from", s.remote+"/"+target)
	if err != nil {
		return s.stuck(p, planData{Kind: stuckStart, Reason: "the run did not start: " + firstLine(err.Error())})
	}
	id := s.findRun(p.name, out)
	fmt.Fprintf(s.d.Out, "flow %s: started %s (run %s)\n", s.id, p.name, orUnknown(id))
	return s.emit("plan.started", p.name, planData{Run: id})
}

// fetch runs `git fetch <remote> <ref>` in the main checkout: fetch only, the main folder's files and branch
// are never changed (SPEC F3 step 1).
func (s *supervisor) fetch(ref string) error {
	return gitFetch(s.ctx, s.d.Runner, s.root(), s.remote, ref)
}

func gitFetch(ctx context.Context, r core.Runner, root, remote, ref string) error {
	_, stderr, code, err := r.Run(ctx, root, "git", "fetch", "--quiet", remote, ref)
	if err != nil {
		return fmt.Errorf("git fetch %s %s: %w", remote, ref, err)
	}
	if code != 0 {
		return fmt.Errorf("git fetch %s %s: %s", remote, ref, orUnknown(firstLine(stderr)))
	}
	return nil
}

// findRun finds the id of p's run in what wavego run printed, else as the plan's active run.
func (s *supervisor) findRun(name, stdout string) string {
	prefix := s.prefixOf(name)
	if prefix != "" {
		if m := regexp.MustCompile(regexp.QuoteMeta(prefix) + `-\d{8}-\d{6}`).FindString(stdout); m != "" {
			return m
		}
		if r, ok, err := s.d.Runs.Active(s.root(), prefix); err == nil && ok {
			return r.ID()
		}
		return ""
	}
	return runIDRe.FindString(stdout)
}

// prefixOf is the prefix of a stored plan, "" when it does not load.
func (s *supervisor) prefixOf(name string) string {
	if p, ok := s.prefix[name]; ok {
		return p
	}
	prefix := ""
	if s.d.Plans != nil {
		if src, err := s.d.Plans(s.root(), name); err == nil {
			if pl, err := loadPlan(src); err == nil {
				prefix = pl.Prefix
			}
		}
	}
	s.prefix[name] = prefix
	return prefix
}

var runIDRe = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9._-]*-\d{8}-\d{6}`)

var landIDRe = regexp.MustCompile(regexp.QuoteMeta(core.LandPrefix) + `-\d{8}-\d{6}`)

// runEnded says whether a run's status is an end.
func runEnded(status string) bool {
	switch status {
	case core.RunFinished, core.RunStopped, core.RunInterrupted, core.RunCancelled, "failed":
		return true
	}
	return false
}

// idLimit is how long a started run or land may go without its id being found before it counts as not started.
const idLimit = 10 * time.Minute

// checkRun records the end of p's run (SPEC F3 step 2).
func (s *supervisor) checkRun(p *planRow) error {
	if p.run == "" {
		id := s.findRun(p.name, "")
		if id != "" {
			return s.emit("plan.started", p.name, planData{Run: id})
		}
		if !p.startedAt.IsZero() && s.d.Clock.Since(p.startedAt) > idLimit {
			return s.stuck(p, planData{Kind: stuckStart, Reason: "the run did not start: no run of it was found"})
		}
		return nil
	}
	st, ok := s.runState(p.run)
	if !ok || !runEnded(st.Status) {
		return nil
	}
	return s.runEnded(p, st)
}

// runEnded moves p on from its run's end.
func (s *supervisor) runEnded(p *planRow, st core.RunState) error {
	url := st.Outcome.PRURL
	var urls []string
	if url != "" {
		urls = s.runPRs(p.run, url)
		url = urls[0]
	}
	ended := planData{Run: p.run, Status: st.Status, Reason: st.Reason, PRURL: url}
	if len(urls) > 1 {
		ended.PRURLs = urls
	}
	if err := s.emit("plan.run_ended", p.name, ended); err != nil {
		return err
	}
	switch {
	case st.Status == core.RunFinished && url == "":
		fmt.Fprintf(s.d.Out, "flow %s: %s finished with nothing to merge\n", s.id, p.name)
		return s.emit("plan.merged", p.name, planData{Run: p.run, Reason: "nothing to merge"})
	case st.Status == core.RunFinished:
		nums := make([]int, len(urls))
		for i, u := range urls {
			if nums[i] = prNumber(u); nums[i] == 0 {
				return s.stuck(p, planData{Kind: stuckLand, PRURL: u,
					Reason: "the pull request number is not in its address " + u})
			}
		}
		landing := planData{PR: nums[0], PRURL: url}
		if len(nums) > 1 {
			landing.PRs, landing.PRURLs = nums, urls
		}
		return s.emit("plan.landing", p.name, landing)
	default:
		why := st.Reason
		if why == "" {
			why = st.Status
		}
		return s.stuck(p, planData{Kind: stuckRun, Run: p.run, Reason: "the run stopped: " + why})
	}
}

// runPRs are the addresses of the pull requests a run opened, in the order it opened them: every pr.opened of
// the run once, so the parts of a split run come in stack order (SPEC S2). last, the run state's pull request,
// stands for them when the run's events cannot be read or name none.
func (s *supervisor) runPRs(id, last string) []string {
	var urls []string
	if s.d.Runs != nil && id != "" {
		if r, err := s.d.Runs.OpenRun(id); err == nil {
			if events, err := r.Events(); err == nil {
				seen := map[string]bool{}
				for _, e := range events {
					var d core.PROpenedData
					if e.Type != core.EvPROpened || e.Decode(&d) != nil || d.URL == "" || seen[d.URL] {
						continue
					}
					seen[d.URL] = true
					urls = append(urls, d.URL)
				}
			}
		}
	}
	if len(urls) == 0 {
		urls = []string{last}
	}
	return urls
}

// parts are p's pull requests in stack order: its parts when its run opened several, else its one.
func (p *planRow) parts() []int {
	if len(p.prs) > 0 {
		return p.prs
	}
	return []int{p.pr}
}

// withPRs is d with p's pull requests, as every event about p's land carries them.
func (p *planRow) withPRs(d planData) planData {
	d.PR, d.PRURL, d.PRs, d.PRURLs = p.pr, p.prURL, p.prs, p.prURLs
	return d
}

// prWords names p's pull requests: "pull request #7", or "pull requests #12 #13 #14".
func prWords(parts []int) string {
	if len(parts) == 1 {
		return "pull request #" + strconv.Itoa(parts[0])
	}
	w := "pull requests"
	for _, n := range parts {
		w += " #" + strconv.Itoa(n)
	}
	return w
}

// runState reads a run's state from wavego's run store.
func (s *supervisor) runState(id string) (core.RunState, bool) {
	if s.d.Runs == nil || id == "" {
		return core.RunState{}, false
	}
	r, err := s.d.Runs.OpenRun(id)
	if err != nil {
		return core.RunState{}, false
	}
	st, err := r.State()
	if err != nil {
		return core.RunState{}, false
	}
	return st, true
}

// checkStuck carries a stuck plan on: its run resumed or ended again, or the owner's answer (SPEC F4).
func (s *supervisor) checkStuck(p *planRow) error {
	if a := p.answer; a != nil {
		text := strings.ToLower(strings.TrimSpace(a.Text + a.Answer))
		if text == "skip" || a.Verdict == "overrule" {
			by := ""
			if a.By != "" {
				by = " by " + a.By
			}
			fmt.Fprintf(s.d.Out, "flow %s: %s skipped\n", s.id, p.name)
			return s.emit("plan.skipped", p.name, p.withPRs(planData{Reason: "skipped" + by}))
		}
		if s.f.status != FlowRunning {
			return nil // taken up when the flow runs again
		}
		switch p.kind {
		case stuckLand:
			if p.pr == 0 {
				return nil
			}
			return s.emit("plan.landing", p.name, p.withPRs(planData{Note: NoteOf(a.Text+a.Answer, a.Verdict)}))
		case stuckStart:
			return s.start(p)
		}
	}
	if p.kind == stuckRun && p.run != "" {
		st, ok := s.runState(p.run)
		if !ok {
			return nil
		}
		switch {
		case st.Status == core.RunFinished:
			return s.runEnded(p, st)
		case !runEnded(st.Status):
			fmt.Fprintf(s.d.Out, "flow %s: the run of %s was resumed\n", s.id, p.name)
			return s.emit("plan.started", p.name, planData{Run: p.run, Resumed: true})
		}
	}
	return nil
}

// nextLand starts the first queued land when no land of the repository is going (SPEC F3 step 3).
func (s *supervisor) nextLand() error {
	var queue []*planRow
	for _, p := range s.f.plans {
		if p.state != PlanLanding {
			continue
		}
		if p.landStarted {
			return nil // one at a time
		}
		queue = append(queue, p)
	}
	if len(queue) == 0 {
		return nil
	}
	if r, ok, err := s.d.Runs.Active(s.root(), core.LandPrefix); err == nil && ok {
		if st, err := r.State(); err == nil && !runEnded(st.Status) {
			return nil // a land of the repository runs: land refuses a second
		}
	}
	sort.SliceStable(queue, func(i, j int) bool { return queue[i].queued < queue[j].queued })
	p := queue[0]
	args := []string{"land"}
	for _, n := range p.parts() {
		args = append(args, "--pr", strconv.Itoa(n)) // one land of the whole stack, in order (SPEC S2)
	}
	args = append(args, "--reviewed", "--detach")
	if p.note != "" {
		args = append(args, "--note", p.note) // the owner's answer (SPEC N2)
	}
	out, err := s.d.Exec(s.ctx, s.root(), args...)
	if err != nil {
		reason := "the land did not start: " + firstLine(err.Error())
		return s.stuck(p, p.withPRs(planData{Kind: stuckLand, Reason: reason,
			Todo: report.WaitingText("", reason)}))
	}
	id := landIDRe.FindString(out)
	if id == "" {
		id = s.activeLand()
	}
	fmt.Fprintf(s.d.Out, "flow %s: landing %s (%s, land %s)\n", s.id, p.name, prWords(p.parts()), orUnknown(id))
	return s.emit("plan.landing", p.name, p.withPRs(planData{Land: id, Started: true, Note: p.note}))
}

// activeLand is the id of the repository's active land, "" when none.
func (s *supervisor) activeLand() string {
	if r, ok, err := s.d.Runs.Active(s.root(), core.LandPrefix); err == nil && ok {
		return r.ID()
	}
	return ""
}

// checkLand records the end of p's land.
func (s *supervisor) checkLand(p *planRow) error {
	if p.land == "" {
		if id := s.activeLand(); id != "" {
			return s.emit("plan.landing", p.name, p.withPRs(planData{Land: id, Started: true}))
		}
		if !p.landAt.IsZero() && s.d.Clock.Since(p.landAt) > idLimit {
			reason := "the land did not start: no land run was found"
			return s.stuck(p, p.withPRs(planData{Kind: stuckLand, Reason: reason,
				Todo: report.WaitingText("", reason)}))
		}
		return nil
	}
	st, ok := s.runState(p.land)
	if !ok || !runEnded(st.Status) {
		return nil
	}
	// The plan merged when every part merged; the first part that did not is what the plan is stuck on
	// (SPEC S2).
	parts := p.parts()
	var pkg *core.PkgState
	open, at := 0, 0
	for k, n := range parts {
		pkg = landPkgOf(st, n)
		if pkg != nil && (pkg.Status == core.PkgMerged || (pkg.Land != nil && pkg.Land.Merged)) {
			continue
		}
		open, at = n, k
		break
	}
	if open == 0 && len(parts) > 0 && parts[0] != 0 {
		fmt.Fprintf(s.d.Out, "flow %s: %s merged\n", s.id, p.name)
		return s.emit("plan.merged", p.name, p.withPRs(planData{Land: p.land}))
	}
	reason, stage, result := "", "", st.Status
	if pkg != nil {
		reason, stage, result = pkg.Reason, pkg.Stage, pkg.Status
		if reason == "" && pkg.Land != nil {
			reason = pkg.Land.Reason
		}
	}
	if reason == "" {
		reason = "the land ended " + st.Status
		if st.Reason != "" {
			reason += ": " + st.Reason
		}
		if pkg == nil {
			reason += " without pull request #" + strconv.Itoa(open)
		}
	}
	if len(parts) > 1 && pkg != nil {
		reason = fmt.Sprintf("part %d of %d, pull request #%d: %s", at+1, len(parts), open, reason)
	}
	return s.stuck(p, p.withPRs(planData{Kind: stuckLand, Land: p.land, Result: result,
		Reason: reason, Todo: report.WaitingText(stage, reason)}))
}

// landPkgOf is the package of a land run for pull request n, nil when the land has none.
func landPkgOf(st core.RunState, n int) *core.PkgState {
	var pkg *core.PkgState
	for i := range st.Batches {
		for j := range st.Batches[i].Packages {
			if q := &st.Batches[i].Packages[j]; q.ID == core.LandPkg(n) {
				pkg = q
			}
		}
	}
	return pkg
}

// stuck records p stuck and notifies once (SPEC F3 steps 3, 7).
func (s *supervisor) stuck(p *planRow, d planData) error {
	if d.Kind != stuckRun {
		d.Question = QuestionID(s.id, p.name)
	}
	if err := s.emit("plan.stuck", p.name, d); err != nil {
		return err
	}
	fmt.Fprintf(s.d.Out, "flow %s: %s is stuck: %s\n", s.id, p.name, d.Reason)
	body := p.name + " is stuck: " + d.Reason
	if d.Todo != "" && d.Todo != d.Reason {
		body = p.name + " is stuck: " + d.Todo
	}
	if d.PRURL != "" {
		body += " " + d.PRURL
	}
	if d.Question != "" {
		body += ` (answer "skip" to go on without it, "retry" to land it again, or a note for the fix session to land it again with it)`
	}
	s.notify(body)
	return nil
}

func (s *supervisor) notify(body string) {
	if s.d.Notify == nil {
		return
	}
	s.d.Notify(notify.Message{Kind: "flow", Project: s.project, RunID: s.id, Plan: s.f.meta.Name,
		TitleText: "wavego · " + s.project + " · flow " + s.f.meta.Name, BodyText: body})
}

// finish records the flow finished, opening the flow branch's pull request first (SPEC F3 step 5).
func (s *supervisor) finish() error {
	var n finishedData
	var lines []string
	for _, p := range s.f.plans {
		switch p.state {
		case PlanMerged:
			n.Merged++
		case PlanSkipped:
			n.Skipped++
		case PlanStuck:
			n.Stuck++
		}
		lines = append(lines, "- "+s.planLine(p))
	}
	m := s.f.meta
	url := s.f.prURL
	if m.Branch && n.Merged > 0 && url == "" && s.d.Pub != nil {
		res, err := s.d.Pub.Open(core.PRRequest{Head: m.Target, Base: m.Default,
			Title: fmt.Sprintf("Flow %s: %d plans", m.Name, len(m.Plans)),
			Body:  "The plans of flow " + m.ID + ", in order:\n\n" + strings.Join(lines, "\n") + "\n"})
		if w, ok := s.d.Pub.(pr.Warner); ok {
			// A file mark that failed (v2.22 SPEC V1) is a warning in the supervisor's log, never a failure.
			for _, text := range w.Warnings() {
				fmt.Fprintf(s.d.Out, "flow %s: warning: %s\n", s.id, text)
			}
		}
		if err != nil {
			fmt.Fprintf(s.d.Out, "flow %s: the flow branch's pull request was not opened: %v\n", s.id, err)
		} else {
			url = res.URL
			if err := s.emit("flow.pr", "", prData{URL: url}); err != nil {
				return err
			}
		}
	}
	if err := s.emit("flow.finished", "", n); err != nil {
		return err
	}
	body := fmt.Sprintf("flow %s finished: %d merged, %d skipped, %d stuck", m.Name, n.Merged, n.Skipped, n.Stuck)
	if url != "" {
		body += "; the flow branch's pull request: " + url
	}
	fmt.Fprintln(s.d.Out, body)
	s.notify(body)
	return nil
}

// planLine is one line of the closing pull request: the plan's title, its pull request and its result.
func (s *supervisor) planLine(p *planRow) string {
	title := p.name
	if s.d.Plans != nil {
		if src, err := s.d.Plans(s.root(), p.name); err == nil {
			if pl, err := loadPlan(src); err == nil && pl.Title != "" {
				title = pl.Title + " (" + p.name + ")"
			}
		}
	}
	line := title
	if p.prURL != "" {
		line += ": " + p.prURL
	}
	return line + ": " + p.state
}

// Stop makes the flow stopping: no new run or land is started; what runs carries on to its end (SPEC F3
// step 6). A flow whose supervisor is gone is stopped at once.
func Stop(d Deps, project, id string) error {
	d = withDefaults(d)
	fs, err := storeOf(d)
	if err != nil {
		return err
	}
	f, _, err := load(fs, project, id)
	if err != nil {
		return err
	}
	switch f.status {
	case FlowFinished, FlowStopped:
		return fmt.Errorf("flow %s is %s already", id, f.status)
	case FlowRunning:
		if err := emit(d, fs, project, id, "flow.stopping", "", nil); err != nil {
			return err
		}
	}
	if !supervisorAlive(d, id, f.pid) {
		return emit(d, fs, project, id, "flow.stopped", "", nil)
	}
	return nil
}

// Resume takes a stopped flow up again by starting its supervisor; refused while the supervisor lives.
func Resume(ctx context.Context, d Deps, project, id string) error {
	d = withDefaults(d)
	fs, err := storeOf(d)
	if err != nil {
		return err
	}
	f, dir, err := load(fs, project, id)
	if err != nil {
		return err
	}
	if f.status == FlowFinished {
		return fmt.Errorf("flow %s has finished; there is nothing to resume", id)
	}
	if supervisorAlive(d, id, f.pid) {
		return fmt.Errorf("flow %s: its supervisor still runs; stop it with `wavego flow stop %s` and wait for it to end", id, id)
	}
	root := f.meta.Repo
	if root == "" {
		root = d.Repo.Root()
	}
	return startSupervisor(d, dir, root, id)
}

// Unit is the systemd user unit of a flow's supervisor.
func Unit(id string) string { return "wavego-flow-" + id }

// supervisorAlive says whether the flow's supervisor runs: its unit is active or its pid lives.
func supervisorAlive(d Deps, id string, pid int) bool {
	_, _, code, err := d.Runner.Run(context.Background(), "", "systemctl", "--user", "is-active", "--quiet", Unit(id))
	if err == nil && code == 0 {
		return true
	}
	return pid > 0 && pid != os.Getpid() && pidAlive(pid)
}

// pidAlive says whether a process of that id exists; tests replace it.
var pidAlive = func(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// executable is the wavego binary; tests replace it.
var executable = os.Executable

// startSupervisor starts `wavego --_flow <id>` detached (SPEC F1).
func startSupervisor(d Deps, dir, root, id string) error {
	exe, err := executable()
	if err != nil {
		return fmt.Errorf("find the wavego binary: %w", err)
	}
	logPath := filepath.Join(dir, "supervisor.log")
	how, warning, err := d.Detach(detachOptions(Unit(id), []string{exe, "--_flow", id}, root, logPath))
	if err != nil {
		return fmt.Errorf("start the supervisor of flow %s: %w", id, err)
	}
	if warning != "" {
		fmt.Fprintln(d.Out, "warning: "+warning)
	}
	fmt.Fprintf(d.Out, "flow %s: supervisor started (%s); its log is %s\n", id, how, logPath)
	return nil
}

// withDefaults fills what tests and callers may leave out.
func withDefaults(d Deps) Deps {
	if d.Clock == nil {
		d.Clock = core.RealClock{}
	}
	if d.Out == nil {
		d.Out = io.Discard
	}
	if d.Runner == nil {
		d.Runner = core.ExecRunner{}
	}
	if d.Detach == nil {
		d.Detach = detachStart
	}
	return d
}

// remoteName is the remote runs and lands use: origin, else the first, else "origin".
func remoteName(ctx context.Context, r core.Runner, root string) string {
	out, _, code, err := r.Run(ctx, root, "git", "remote")
	if err != nil || code != 0 {
		return "origin"
	}
	names := strings.Fields(out)
	for _, n := range names {
		if n == "origin" {
			return n
		}
	}
	if len(names) > 0 {
		return names[0]
	}
	return "origin"
}

var prNumberRe = regexp.MustCompile(`/pull/(\d+)`)

// prNumber is the number of a pull request from its address, 0 when none.
func prNumber(url string) int {
	m := prNumberRe.FindStringSubmatch(url)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func orUnknown(s string) string {
	if s == "" {
		return "not known yet"
	}
	return s
}
