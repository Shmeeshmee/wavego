package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/notify"
)

// ---- fakes ----

// fakeStore is a flow store in a temporary folder, laid out as SPEC F1 says.
type fakeStore struct{ home string }

func (s fakeStore) Dir(project, id string) string { return filepath.Join(s.home, "flows", project, id) }

func (s fakeStore) Create(m Meta) error {
	dir := s.Dir(m.Project, m.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, _ := json.Marshal(m)
	return os.WriteFile(filepath.Join(dir, "flow.json"), data, 0o644)
}

func (s fakeStore) Append(project, id string, e Event) error {
	f, err := os.OpenFile(filepath.Join(s.Dir(project, id), "events.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	data, _ := json.Marshal(e)
	_, err = f.Write(append(data, '\n'))
	return err
}

func (s fakeStore) List(repo string) ([]State, error) {
	var out []State
	dirs, _ := filepath.Glob(filepath.Join(s.home, "flows", "*", "*"))
	for _, dir := range dirs {
		m, err := readMeta(dir)
		if err != nil || (repo != "" && m.Repo != repo) {
			continue
		}
		ev, _ := readEvents(dir)
		out = append(out, State{Meta: m, Status: replay(m, ev).status})
	}
	return out, nil
}

// fakeRun is a run of the fake run store; tests set its state.
type fakeRun struct {
	mu     sync.Mutex
	id     string
	st     core.RunState
	events []core.Event
}

func (r *fakeRun) ID() string                   { return r.id }
func (r *fakeRun) Dir() string                  { return "" }
func (r *fakeRun) PkgDir(core.PackageID) string { return "" }
func (r *fakeRun) BatchDir(int) string          { return "" }
func (r *fakeRun) Emit(core.Event) error        { return nil }
func (r *fakeRun) Events() ([]core.Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]core.Event(nil), r.events...), nil
}
func (r *fakeRun) State() (core.RunState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.st, nil
}

// fakeRuns is wavego's run store: OpenRun and Active.
type fakeRuns struct {
	core.Store
	mu   sync.Mutex
	runs map[string]*fakeRun
	last map[string]string // prefix -> the last run id
}

func newFakeRuns() *fakeRuns {
	return &fakeRuns{runs: map[string]*fakeRun{}, last: map[string]string{}}
}

func (f *fakeRuns) add(id, prefix, status string) *fakeRun {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := &fakeRun{id: id, st: core.RunState{ID: id, Prefix: prefix, Status: status}}
	f.runs[id], f.last[prefix] = r, id
	return r
}

func (f *fakeRuns) get(id string) *fakeRun {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runs[id]
}

func (f *fakeRuns) OpenRun(id string) (core.Run, error) {
	if r := f.get(id); r != nil {
		return r, nil
	}
	return nil, errors.New("no such run")
}

func (f *fakeRuns) Active(repo, prefix string) (core.Run, bool, error) {
	f.mu.Lock()
	id := f.last[prefix]
	f.mu.Unlock()
	r := f.get(id)
	if r == nil {
		return nil, false, nil
	}
	st, _ := r.State()
	if runEnded(st.Status) {
		return nil, false, nil
	}
	return r, true, nil
}

// set changes a run's status (and its pull request, for a plan run).
func (f *fakeRuns) set(id, status, reason, prURL string) {
	r := f.get(id)
	r.mu.Lock()
	r.st.Status, r.st.Reason = status, reason
	if prURL != "" {
		r.st.Outcome.PRURL = prURL
	}
	r.mu.Unlock()
}

// landEnd ends a land run with its pull request's status, stage and reason.
func (f *fakeRuns) landEnd(id string, pr int, status, stage, reason string) {
	r := f.get(id)
	r.mu.Lock()
	r.st.Status = core.RunFinished
	r.st.Batches = []core.BatchState{{N: 1, Packages: []core.PkgState{{ID: core.LandPkg(pr), Status: status, Stage: stage, Reason: reason}}}}
	r.mu.Unlock()
}

type fakePub struct {
	reqs  []core.PRRequest
	warns []string // what Warnings gives after the next Open (pr.Warner, v2.22)
}

func (p *fakePub) Open(r core.PRRequest) (core.PRResult, error) {
	p.reqs = append(p.reqs, r)
	return core.PRResult{URL: "https://github.com/o/r/pull/99"}, nil
}
func (p *fakePub) Merged(string) (bool, error) { return false, nil }
func (p *fakePub) Warnings() []string {
	w := p.warns
	p.warns = nil
	return w
}

// dirSource is a stored plan in a folder.
type dirSource struct{ name, path string }

func (s dirSource) Kind() string { return core.PlanStore }
func (s dirSource) Name() string { return s.name }
func (s dirSource) Path() string { return s.path }
func (s dirSource) ReadFile(n string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.path, n))
}
func (s dirSource) Files() ([]string, error) { return []string{"RUN.tsv"}, nil }

// ---- the harness ----

type harness struct {
	t       *testing.T
	root    string
	home    string
	fs      fakeStore
	runs    *fakeRuns
	runner  *core.FakeRunner
	forge   *forgetest.Fake
	pub     *fakePub
	clock   *core.FakeClock
	mu      sync.Mutex
	execs   [][]string
	execErr map[string]error // by the first argument
	notes   []notify.Message
	detach  []detach.Options
	paths   map[string][]string // footprints: plan -> paths
	n       int
}

var st0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func newHarness(t *testing.T) *harness {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	h := &harness{t: t, root: t.TempDir(), home: home, fs: fakeStore{home: home}, runs: newFakeRuns(),
		runner: &core.FakeRunner{}, forge: forgetest.New("me"), pub: &fakePub{}, clock: core.NewFakeClock(st0),
		execErr: map[string]error{}, paths: map[string][]string{}}
	h.runner.On("git remote", core.Response{Stdout: "origin\n"})
	h.runner.On("git symbolic-ref", core.Response{Stdout: "origin/main\n"})
	h.runner.On("git rev-parse --verify", core.Response{Exit: 1})
	h.runner.On("systemctl", core.Response{Exit: 3})
	oldStore, oldFp, oldLanes, oldLanesWith, oldExe, oldAlive := storeOf, footprintOf, planLanes, planLanesWith, executable, pidAlive
	t.Cleanup(func() {
		storeOf, footprintOf, planLanes, planLanesWith, executable, pidAlive = oldStore, oldFp, oldLanes, oldLanesWith, oldExe, oldAlive
	})
	storeOf = func(Deps) (flowStore, error) { return h.fs, nil }
	footprintOf = func(src core.PlanSource) Footprint { return Footprint{Paths: h.paths[src.Name()]} }
	planLanes = fakeLanes
	planLanesWith = func(names []string, prints map[string]Footprint, _ []string) Lanes { return fakeLanes(names, prints) }
	executable = func() (string, error) { return "/bin/wavego", nil }
	pidAlive = func(int) bool { return false }
	return h
}

// fakeLanes: a plan depends on every earlier plan it shares a path with.
func fakeLanes(names []string, prints map[string]Footprint) Lanes {
	l := Lanes{Deps: map[string][]string{}, Why: map[string][]string{}}
	for i, n := range names {
		for _, e := range names[:i] {
			for _, p := range prints[n].Paths {
				if hasString(prints[e].Paths, p) {
					l.Deps[n] = append(l.Deps[n], e)
					l.Why[n] = append(l.Why[n], "shares "+p+" with "+e)
					break
				}
			}
		}
	}
	return l
}

func hasString(xs []string, x string) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}

// plan stores a plan named name with prefix and footprint paths.
func (h *harness) plan(name, prefix string, paths ...string) {
	dir := filepath.Join(h.home, "plans", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.t.Fatal(err)
	}
	tsv := "# prefix: " + prefix + "\n# title: Title of " + name + "\n1.1\t\tOne\t\n"
	if err := os.WriteFile(filepath.Join(dir, "RUN.tsv"), []byte(tsv), 0o644); err != nil {
		h.t.Fatal(err)
	}
	h.paths[name] = paths
}

func (h *harness) deps() Deps {
	return Deps{
		Store: Store{Home: h.home},
		Repo:  fakeRepo{root: h.root, remote: true},
		Plans: func(repo, name string) (core.PlanSource, error) {
			dir := filepath.Join(h.home, "plans", name)
			if _, err := os.Stat(dir); err != nil {
				return nil, fmt.Errorf("no stored plan %s", name)
			}
			return dirSource{name: name, path: dir}, nil
		},
		Runs: h.runs, Forge: h.forge, Pub: h.pub, Runner: h.runner, Clock: h.clock,
		Exec: h.exec,
		Detach: func(o detach.Options) (string, string, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.detach = append(h.detach, o)
			return detach.HowUnit, "", nil
		},
		Notify: func(m notify.Message) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.notes = append(h.notes, m)
		},
	}
}

// exec is the fake wavego: run and land print their run id and the run store knows the run.
func (h *harness) exec(ctx context.Context, dir string, args ...string) (string, error) {
	h.mu.Lock()
	h.execs = append(h.execs, append([]string{dir}, args...))
	err := h.execErr[args[0]]
	h.n++
	n := h.n
	h.mu.Unlock()
	if err != nil {
		return "", err
	}
	stamp := fmt.Sprintf("20261220-1200%02d", n)
	switch args[0] {
	case "run":
		name := strings.TrimPrefix(args[1], storePrefix)
		prefix := prefixOfTest(h, name)
		id := prefix + "-" + stamp
		h.runs.add(id, prefix, core.RunRunning)
		return "run " + id + " started in the background (unit wavego-" + id + ")\n", nil
	case "land":
		id := core.LandPrefix + "-" + stamp
		h.runs.add(id, core.LandPrefix, core.RunRunning)
		return "land " + id + " started in the background\n", nil
	}
	return "", nil
}

func prefixOfTest(h *harness, name string) string {
	data, _ := os.ReadFile(filepath.Join(h.home, "plans", name, "RUN.tsv"))
	line, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimPrefix(line, "# prefix: ")
}

// runOf is the id of the last run of the plan with prefix.
func (h *harness) runOf(prefix string) string {
	h.runs.mu.Lock()
	defer h.runs.mu.Unlock()
	return h.runs.last[prefix]
}

func (h *harness) execsOf(cmd string) [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out [][]string
	for _, e := range h.execs {
		if e[1] == cmd {
			out = append(out, e)
		}
	}
	return out
}

func (h *harness) notesText() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, m := range h.notes {
		out = append(out, m.BodyText)
	}
	return out
}

// fakeRepo is the repository: its root and whether it has a remote.
type fakeRepo struct {
	core.Repo
	root   string
	remote bool
}

func (r fakeRepo) Root() string    { return r.root }
func (r fakeRepo) Name() string    { return filepath.Base(r.root) }
func (r fakeRepo) HasRemote() bool { return r.remote }
func (r fakeRepo) RemoteHead(string) (string, bool, error) {
	return "", false, nil // the remote has no feature branch
}
func (r fakeRepo) BranchExists(string) bool { return false }
func (r fakeRepo) CommonDir() string        { return filepath.Join(r.root, ".git") }

// create makes a flow with Create and returns its id.
func (h *harness) create(in CreateIn) string {
	h.t.Helper()
	if in.Repo == "" {
		in.Repo = h.root
	}
	out, err := Create(context.Background(), h.deps(), in)
	if err != nil {
		h.t.Fatal(err)
	}
	if len(out.Problems) > 0 {
		h.t.Fatalf("refused: %v", out.Problems)
	}
	return out.ID
}

func (h *harness) project() string { return filepath.Base(h.root) }

// sup starts a supervisor in this process, as the --_flow process would.
func (h *harness) sup(id string) *supervisor {
	h.t.Helper()
	s, err := newSupervisor(context.Background(), withDefaults(h.deps()), h.project(), id)
	if err != nil || s == nil {
		h.t.Fatalf("supervisor: %v", err)
	}
	return s
}

func (h *harness) tick(s *supervisor) bool {
	h.t.Helper()
	done, err := s.tick()
	if err != nil {
		h.t.Fatal(err)
	}
	return done
}

func (h *harness) state(id string) *flowView {
	h.t.Helper()
	f, _, err := load(h.fs, h.project(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return f
}

func (h *harness) planState(id, name string) *planRow {
	return h.state(id).byName[name]
}

func (h *harness) wantStates(id string, want map[string]string) {
	h.t.Helper()
	f := h.state(id)
	for n, w := range want {
		if got := f.byName[n].state; got != w {
			h.t.Errorf("plan %s: state %s, want %s (reason %q)", n, got, w, f.byName[n].reason)
		}
	}
}

// answer appends plan.answered as Store.Answer does.
func (h *harness) answer(id, planName, text, verdict string) {
	h.t.Helper()
	raw, _ := json.Marshal(map[string]string{"text": text, "verdict": verdict, "by": "owner"})
	if err := h.fs.Append(h.project(), id, Event{Type: "plan.answered", Time: h.clock.Now(), Plan: planName, Data: raw}); err != nil {
		h.t.Fatal(err)
	}
}

// ---- the tests ----

func TestRunAndLandArgv(t *testing.T) {
	h := newHarness(t)
	h.plan("alpha", "al1", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"alpha"}})
	s := h.sup(id)
	h.tick(s)
	runs := h.execsOf("run")
	if len(runs) != 1 {
		t.Fatalf("runs started: %v", runs)
	}
	want := []string{h.root, "run", "store:alpha", "--all", "--detach", "--pr", "plan", "--base", "main", "--from", "origin/main"}
	if strings.Join(runs[0], " ") != strings.Join(want, " ") {
		t.Errorf("run argv %v, want %v", runs[0], want)
	}
	h.runs.set(h.runOf("al1"), core.RunFinished, "", "https://github.com/o/r/pull/7")
	h.tick(s)
	lands := h.execsOf("land")
	if len(lands) != 1 {
		t.Fatalf("lands started: %v", lands)
	}
	wantLand := []string{h.root, "land", "--pr", "7", "--reviewed", "--detach"}
	if strings.Join(lands[0], " ") != strings.Join(wantLand, " ") {
		t.Errorf("land argv %v, want %v", lands[0], wantLand)
	}
	p := h.planState(id, "alpha")
	if p.state != PlanLanding || p.land != h.runOf(core.LandPrefix) || p.pr != 7 {
		t.Errorf("plan after land start: %+v", p)
	}
	h.runs.landEnd(p.land, 7, core.PkgMerged, "", "")
	if !h.tick(s) {
		t.Fatal("the flow did not finish")
	}
	if st := h.state(id); st.status != FlowFinished || st.byName["alpha"].state != PlanMerged {
		t.Errorf("end: %s %s", st.status, st.byName["alpha"].state)
	}
	assertGitFetchOnly(t, h)
}

// assertGitFetchOnly: no command of the supervisor changes the main folder: every git argv is a fetch or the
// remotes' list (read only), and wavego is only run for run and land.
func assertGitFetchOnly(t *testing.T, h *harness) {
	t.Helper()
	for _, c := range h.runner.Calls() {
		if c.Name != "git" {
			continue
		}
		switch c.Args[0] {
		case "fetch", "remote", "symbolic-ref", "rev-parse", "ls-remote":
		case "push":
			for _, a := range c.Args {
				if strings.HasPrefix(a, "-f") || a == "--force" || strings.HasPrefix(a, "+") || strings.HasPrefix(a, "--force") {
					t.Errorf("forced push: %v", c.Args)
				}
			}
		default:
			t.Errorf("git %v in %s changes the checkout", c.Args, c.Dir)
		}
	}
	for _, e := range h.execs {
		if e[1] != "run" && e[1] != "land" {
			t.Errorf("wavego %v", e[1:])
		}
	}
}

func TestIndependentStartTogetherDependentAfterBothMerged(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("b", "pb", "internal/b/")
	h.plan("c", "pc", "internal/a/", "internal/b/")
	id := h.create(CreateIn{Plans: []string{"a", "b", "c"}})
	s := h.sup(id)
	h.tick(s)
	if n := len(h.execsOf("run")); n != 2 {
		t.Fatalf("%d runs started at once, want 2", n)
	}
	h.wantStates(id, map[string]string{"a": PlanRunning, "b": PlanRunning, "c": PlanWaiting})

	// a merges (nothing to merge), b goes through its land; c waits for both.
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "")
	h.runs.set(h.runOf("pb"), core.RunFinished, "", "https://github.com/o/r/pull/2")
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanMerged, "b": PlanLanding, "c": PlanWaiting})
	if n := len(h.execsOf("run")); n != 2 {
		t.Fatalf("c started before b merged")
	}
	fetchesBefore := countFetch(h)
	h.runs.landEnd(h.runOf(core.LandPrefix), 2, core.PkgMerged, "", "")
	h.tick(s)
	h.wantStates(id, map[string]string{"b": PlanMerged, "c": PlanRunning})
	if n := len(h.execsOf("run")); n != 3 {
		t.Fatalf("c did not start after both merged")
	}
	if countFetch(h) <= fetchesBefore {
		t.Error("c started without a fetch of the target")
	}
	// The fetch came before the start of c's run.
	calls := h.runner.Calls()
	if last := calls[len(calls)-1]; last.Name != "git" || last.Args[0] != "fetch" || last.Args[len(last.Args)-1] != "main" {
		t.Errorf("last git call before c's run: %v", last)
	}
	assertGitFetchOnly(t, h)
}

func countFetch(h *harness) int {
	n := 0
	for _, c := range h.runner.Calls() {
		if c.Name == "git" && c.Args[0] == "fetch" {
			n++
		}
	}
	return n
}

func TestStuckLandWhileUnrelatedPlanMerges(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("b", "pb", "internal/b/")
	h.plan("a2", "pa2", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"a", "b", "a2"}})
	s := h.sup(id)
	h.tick(s)
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "https://github.com/o/r/pull/1")
	h.tick(s)
	// b finishes while a's land runs: its land is queued, one at a time.
	h.runs.set(h.runOf("pb"), core.RunFinished, "", "https://github.com/o/r/pull/2")
	h.tick(s)
	if n := len(h.execsOf("land")); n != 1 {
		t.Fatalf("%d lands at once, want 1", n)
	}
	h.runs.landEnd(h.runOf(core.LandPrefix), 1, core.PkgWaiting, core.StageReview, "a change was requested")
	h.tick(s)
	p := h.planState(id, "a")
	if p.state != PlanStuck || p.question != "f:"+id+":a" || !strings.Contains(p.todo, "a change was requested") {
		t.Fatalf("a: %+v", p)
	}
	if n := len(h.execsOf("land")); n != 2 {
		t.Fatalf("b's land did not start after a's ended: %d lands", n)
	}
	h.runs.landEnd(h.runOf(core.LandPrefix), 2, core.PkgMerged, "", "")
	h.tick(s)
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanStuck, "b": PlanMerged, "a2": PlanWaiting})
	notes := h.notesText()
	stuck := 0
	for _, n := range notes {
		if strings.Contains(n, "a is stuck") {
			stuck++
		}
	}
	if stuck != 1 {
		t.Errorf("stuck notifications %d, want 1: %v", stuck, notes)
	}

	// Any other answer lands it again.
	h.answer(id, "a", "retry", "confirm")
	h.tick(s)
	if n := len(h.execsOf("land")); n != 3 {
		t.Fatalf("the land was not queued again: %d lands", n)
	}
	h.runs.landEnd(h.runOf(core.LandPrefix), 1, core.PkgMerged, "", "")
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanMerged, "a2": PlanRunning})
}

func TestSkipReleasesDependents(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("a2", "pa2", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"a", "a2"}})
	s := h.sup(id)
	h.tick(s)
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "https://github.com/o/r/pull/1")
	h.tick(s)
	h.runs.landEnd(h.runOf(core.LandPrefix), 1, core.PkgFailed, "ci", "CI failed: test")
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanStuck, "a2": PlanWaiting})
	h.answer(id, "a", "skip", "answer")
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanSkipped, "a2": PlanRunning})
	if p := h.planState(id, "a"); p.prURL != "https://github.com/o/r/pull/1" {
		t.Errorf("skipped plan lost its pull request: %+v", p)
	}
	// overrule skips too
	h.runs.set(h.runOf("pa2"), core.RunFinished, "", "https://github.com/o/r/pull/3")
	h.tick(s)
	h.runs.landEnd(h.runOf(core.LandPrefix), 3, core.PkgLeft, "", "conflict")
	h.tick(s)
	h.answer(id, "a2", "no", "overrule")
	if !h.tick(s) {
		t.Fatal("not finished")
	}
	h.wantStates(id, map[string]string{"a2": PlanSkipped})
	if len(h.pub.reqs) != 0 {
		t.Errorf("a pull request without the flow branch: %v", h.pub.reqs)
	}
	notes := h.notesText()
	if last := notes[len(notes)-1]; !strings.Contains(last, "0 merged, 2 skipped, 0 stuck") {
		t.Errorf("finished notification %q", last)
	}
}

func TestStoppedRunResumedAndCarriedOn(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"a"}})
	s := h.sup(id)
	h.tick(s)
	run := h.runOf("pa")
	h.runs.set(run, core.RunStopped, "rate limited", "")
	h.tick(s)
	p := h.planState(id, "a")
	if p.state != PlanStuck || p.reason != "the run stopped: rate limited" || p.question != "" {
		t.Fatalf("a: %+v", p)
	}
	h.runs.set(run, core.RunRunning, "", "")
	h.tick(s)
	if p := h.planState(id, "a"); p.state != PlanRunning || p.run != run {
		t.Fatalf("resumed run not taken up: %+v", p)
	}
	h.runs.set(run, core.RunFinished, "", "https://github.com/o/r/pull/4")
	h.tick(s)
	if p := h.planState(id, "a"); p.state != PlanLanding || p.pr != 4 {
		t.Fatalf("after the resumed run finished: %+v", p)
	}
	// A run resumed and finished between two looks goes straight on too.
	h2 := newHarness(t)
	h2.plan("b", "pb", "x/")
	id2 := h2.create(CreateIn{Plans: []string{"b"}})
	s2 := h2.sup(id2)
	h2.tick(s2)
	h2.runs.set(h2.runOf("pb"), core.RunInterrupted, "", "")
	h2.tick(s2)
	h2.runs.set(h2.runOf("pb"), core.RunFinished, "", "")
	h2.tick(s2)
	h2.wantStates(id2, map[string]string{"b": PlanMerged})
}

func TestStopAndResumeFromEvents(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("a2", "pa2", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"a", "a2"}})
	s := h.sup(id)
	h.tick(s)

	// The supervisor lives (its unit is active): stop makes it stopping only.
	h.runner.On("systemctl", core.Response{Exit: 0})
	if err := Stop(h.deps(), h.project(), id); err != nil {
		t.Fatal(err)
	}
	if st := h.state(id); st.status != FlowStopping {
		t.Fatalf("status %s, want stopping", st.status)
	}
	if err := Resume(context.Background(), h.deps(), h.project(), id); err == nil || !strings.Contains(err.Error(), "still runs") {
		t.Fatalf("resume while the supervisor lives: %v", err)
	}
	// The run carries on to its end and is recorded; no land starts; then stopped.
	if h.tick(s) {
		t.Fatal("stopped while a run was going")
	}
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "https://github.com/o/r/pull/1")
	if !h.tick(s) {
		t.Fatal("the supervisor did not end after the run ended")
	}
	st := h.state(id)
	if st.status != FlowStopped || st.byName["a"].state != PlanLanding || st.byName["a"].landStarted {
		t.Fatalf("after stop: %s %+v", st.status, st.byName["a"])
	}
	if n := len(h.execsOf("land")); n != 0 {
		t.Fatalf("a land started while stopping")
	}

	// Resume: the supervisor is started again and carries on from the events.
	h.runner.On("systemctl", core.Response{Exit: 3})
	if err := Resume(context.Background(), h.deps(), h.project(), id); err != nil {
		t.Fatal(err)
	}
	if n := len(h.detach); n != 2 {
		t.Fatalf("detach calls %d, want 2 (create, resume)", n)
	}
	if o := h.detach[1]; o.Unit != "wavego-flow-"+id || strings.Join(o.Argv, " ") != "/bin/wavego --_flow "+id {
		t.Errorf("resume detach %+v", o)
	}
	s = h.sup(id)
	if st := h.state(id); st.status != FlowRunning {
		t.Fatalf("status after the new supervisor started: %s", st.status)
	}
	h.tick(s)
	if n := len(h.execsOf("land")); n != 1 {
		t.Fatalf("the queued land did not start after resume")
	}
	h.runs.landEnd(h.runOf(core.LandPrefix), 1, core.PkgMerged, "", "")
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanMerged, "a2": PlanRunning})

	// Stop with no supervisor alive: stopped at once; stopping twice is refused once stopped.
	if err := Stop(h.deps(), h.project(), id); err != nil {
		t.Fatal(err)
	}
	if st := h.state(id); st.status != FlowStopped {
		t.Fatalf("status %s, want stopped", st.status)
	}
	if err := Stop(h.deps(), h.project(), id); err == nil {
		t.Error("stop of a stopped flow was not refused")
	}
}

func TestSecondSupervisorRefused(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "x/")
	id := h.create(CreateIn{Plans: []string{"a"}})
	raw, _ := json.Marshal(supervisorData{PID: 999999})
	_ = h.fs.Append(h.project(), id, Event{Type: "supervisor.started", Time: st0, Data: raw})
	pidAlive = func(pid int) bool { return pid == 999999 }
	if _, err := newSupervisor(context.Background(), withDefaults(h.deps()), h.project(), id); err == nil {
		t.Fatal("a second supervisor was started")
	}
	if err := Resume(context.Background(), h.deps(), h.project(), id); err == nil {
		t.Fatal("resume while the supervisor's pid lives")
	}
}

func TestClosingPullRequestWithFlowBranch(t *testing.T) {
	h := newHarness(t)
	h.runner.On("git ls-remote", core.Response{Stdout: ""})
	h.plan("a", "pa", "x/")
	h.plan("b", "pb", "y/")
	id := h.create(CreateIn{Plans: []string{"a", "b"}, Name: "night", Branch: true})
	s := h.sup(id)
	h.tick(s)
	runs := h.execsOf("run")
	if len(runs) != 2 {
		f := h.state(id)
		t.Fatalf("runs %v; a %+v; b %+v", runs, *f.byName["a"], *f.byName["b"])
	}
	for _, r := range runs {
		if !strings.Contains(strings.Join(r, " "), "--base flow/night --from origin/flow/night") {
			t.Errorf("run without the flow branch: %v", r)
		}
	}
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "https://github.com/o/r/pull/1")
	h.runs.set(h.runOf("pb"), core.RunFinished, "", "")
	h.tick(s)
	h.runs.landEnd(h.runOf(core.LandPrefix), 1, core.PkgMerged, "", "")
	if !h.tick(s) {
		t.Fatal("not finished")
	}
	if len(h.pub.reqs) != 1 {
		t.Fatalf("closing pull requests: %v", h.pub.reqs)
	}
	r := h.pub.reqs[0]
	if r.Head != "flow/night" || r.Base != "main" || r.Title != "Flow night: 2 plans" ||
		!strings.Contains(r.Body, "Title of a (a): https://github.com/o/r/pull/1: merged") || !strings.Contains(r.Body, "Title of b (b): merged") {
		t.Errorf("closing pull request %+v", r)
	}
	if st := h.state(id); st.prURL != "https://github.com/o/r/pull/99" {
		t.Errorf("flow.pr %q", st.prURL)
	}
	notes := h.notesText()
	if last := notes[len(notes)-1]; !strings.Contains(last, "2 merged, 0 skipped, 0 stuck") || !strings.Contains(last, "pull/99") {
		t.Errorf("finished notification %q", last)
	}
	assertGitFetchOnly(t, h)
}

func TestNoClosingPullRequestWhenNothingMerged(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "x/")
	id := h.create(CreateIn{Plans: []string{"a"}, Name: "n2", Branch: true})
	s := h.sup(id)
	h.tick(s)
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "https://github.com/o/r/pull/1")
	h.tick(s)
	h.runs.landEnd(h.runOf(core.LandPrefix), 1, core.PkgWaiting, core.StageCIBlocked, "")
	h.tick(s)
	h.answer(id, "a", "skip", "")
	if !h.tick(s) {
		t.Fatal("not finished")
	}
	if len(h.pub.reqs) != 0 {
		t.Errorf("closing pull request with nothing merged: %v", h.pub.reqs)
	}
}

func TestSuperviseLoopPolls(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "x/")
	id := h.create(CreateIn{Plans: []string{"a"}})
	done := make(chan error, 1)
	go func() { done <- Supervise(context.Background(), h.deps(), h.project(), id) }()
	waitFor(t, func() bool { return h.clock.Waiters() == 1 })
	if n := len(h.execsOf("run")); n != 1 {
		t.Fatalf("runs %d", n)
	}
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "")
	h.clock.Advance(Poll - time.Second)
	select {
	case <-done:
		t.Fatal("polled before 10 seconds")
	case <-time.After(20 * time.Millisecond):
	}
	h.clock.Advance(time.Second)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the supervisor did not end")
	}
	h.wantStates(id, map[string]string{"a": PlanMerged})
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestStartFailureIsAQuestionAndRetried(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "x/")
	id := h.create(CreateIn{Plans: []string{"a"}})
	s := h.sup(id)
	h.execErr["run"] = errors.New("exit status 1: the queue refused")
	h.tick(s)
	p := h.planState(id, "a")
	if p.state != PlanStuck || p.kind != stuckStart || p.question == "" {
		t.Fatalf("a: %+v", p)
	}
	delete(h.execErr, "run")
	h.answer(id, "a", "retry", "")
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanRunning})
}

func TestPRNumber(t *testing.T) {
	if n := prNumber("https://github.com/o/r/pull/123"); n != 123 {
		t.Error(n)
	}
	if n := prNumber("https://example.com"); n != 0 {
		t.Error(n)
	}
}
