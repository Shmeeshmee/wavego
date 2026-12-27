package sched

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/notify"
)

// world is one test's fakes: a repository folder with a plan, a store, a queue, a launcher and the rest.
type world struct {
	t     *testing.T
	root  string
	repo  *fakeRepo
	store *fakeStore
	queue *fakeQueue
	launc *fakeLauncher
	dock  *fakeDocker
	pub   *fakePublisher
	clock *core.FakeClock
	out   *syncBuf
	ints  chan Interrupt
	purge *fakePurger
	mem   *fakeMem
	note  *fakeNotify
	tune  func(*Deps) // changes the deps of every start, if set
}

const prefix = "tp"
const planDir = "docs/tp"
const feature = "feat/tp"

// newWorld writes a plan with the given batches (a package id ending in "!" is on hold) and returns the fakes.
func newWorld(t *testing.T, batches ...string) *world {
	t.Helper()
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	w := &world{t: t, root: root, clock: core.NewFakeClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)),
		out: &syncBuf{}, ints: make(chan Interrupt, 4)}
	var tsv, impl strings.Builder
	fmt.Fprintf(&tsv, "# prefix: %s\n# title: test plan\n", prefix)
	impl.WriteString("# Plan\n\n## Rules for every package\n\nBuild.\n\n")
	var rows []string
	for _, b := range batches {
		var ids []string
		for _, id := range strings.Fields(b) {
			hold := ""
			if strings.HasSuffix(id, "!") {
				id, hold = strings.TrimSuffix(id, "!"), "hold"
			}
			ids = append(ids, id)
			rows = append(rows, fmt.Sprintf("%s\t-\tPackage %s\t%s", id, id, hold))
			fmt.Fprintf(&impl, "### %s Package %s\n\nDo it.\n\n", id, id)
		}
		fmt.Fprintf(&tsv, "# batch: %s\n", strings.Join(ids, " "))
	}
	tsv.WriteString("# package\ttickets\ttitle\thold\n" + strings.Join(rows, "\n") + "\n")
	for name, text := range map[string]string{"RUN.tsv": tsv.String(), "IMPLEMENTATION_PLAN.md": impl.String(),
		"INTEGRATE.md": "Integrate batch {batch}: {packages}.\n"} {
		writeFile(t, filepath.Join(root, planDir, name), text)
	}
	w.repo = &fakeRepo{root: root, branch: feature, head: "base000", worktrees: map[string]bool{},
		verdicts: map[core.PackageID]core.Verdict{}}
	w.store = &fakeStore{home: filepath.Join(parent, "home"), active: map[string]string{}}
	w.queue = &fakeQueue{}
	w.launc = &fakeLauncher{scripts: map[core.PackageID]func(core.SessionSpec) core.SessionResult{}}
	w.dock = &fakeDocker{}
	w.pub = &fakePublisher{}
	w.purge = &fakePurger{}
	w.mem = &fakeMem{avail: 48 << 30, tree: 1 << 30}
	w.note = &fakeNotify{}
	alive = func(pid int, at time.Time) bool { return false }
	t.Cleanup(func() { alive = Alive })
	return w
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (w *world) deps() Deps {
	cfg := config.Default()
	cfg.Home = w.store.home
	cfg.Memory.Cap = false
	// v1.2 has no default model or effort (SPEC F7); these tests were written with a configured pair.
	cfg.Run.Model, cfg.Run.Effort = "claude-opus-5-5", "medium"
	d := Deps{Cfg: cfg, Repo: w.repo, Store: w.store, Queue: w.queue, Launcher: w.launc, Docker: w.dock,
		Publisher: w.pub, Clock: w.clock, Out: w.out, Interrupts: w.ints, Purge: w.purge, Mem: w.mem,
		Notify: w.note.send}
	if w.tune != nil {
		w.tune(&d)
	}
	return d
}

func (w *world) opts() Options { return Options{PlanDir: planDir, All: true} }

// run runs the plan in the background and returns a channel with Run's error.
func (w *world) start(o Options) <-chan error {
	ch := make(chan error, 1)
	go func() {
		_, err := Run(context.Background(), w.deps(), o)
		ch <- err
	}()
	return ch
}

func (w *world) wait(ch <-chan error) error {
	w.t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		w.t.Fatalf("the run did not end; output:\n%s", w.out.String())
		return nil
	}
}

// events returns the events of the only run.
func (w *world) events() []core.Event {
	w.t.Helper()
	r := w.store.only(w.t)
	ev, _ := r.Events()
	return ev
}

func (w *world) types() []string {
	var out []string
	for _, e := range w.events() {
		out = append(out, e.Type)
	}
	return out
}

func (w *world) has(typ string) bool {
	for _, e := range w.events() {
		if e.Type == typ {
			return true
		}
	}
	return false
}

func (w *world) finished(t *testing.T) core.RunFinishedData {
	t.Helper()
	var d core.RunFinishedData
	for _, e := range w.events() {
		if e.Type == core.EvRunFinished {
			_ = e.Decode(&d)
		}
	}
	return d
}

// until polls cond for up to 5 s.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// fakeRepo is a repository: worktrees are folders, verdicts are scripted.
type fakeRepo struct {
	mu        sync.Mutex
	root      string
	branch    string
	head      string
	remote    bool
	merging   bool
	worktrees map[string]bool
	verdicts  map[core.PackageID]core.Verdict
	dirty     func() (tracked, untracked []string)
	contains  func(ref, commit string) bool
	goneBr    map[string]bool
	resets    []string
	pushes    []string
	setBr     []string
	aborted   bool
	removed   []string
	branches  map[string]bool // existing branches besides the checked-out one
	switched  []string
	merged    []string
	mergeErr  error
	switchErr error
	at        []string // the folders At was asked for
}

func (f *fakeRepo) MainCheckout() string { return f.root }
func (f *fakeRepo) RunCheckoutPath(p string) string {
	return filepath.Join(filepath.Dir(f.root), "repo-"+p+"-run")
}
func (f *fakeRepo) CheckedOutAt(b string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b != "" && b == f.branch {
		return f.root, nil
	}
	return "", nil
}
func (f *fakeRepo) EnsureRunCheckout(p, b, from string) (string, bool, error) {
	path := f.RunCheckoutPath(p)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.worktrees[path] {
		return path, false, nil
	}
	f.worktrees[path] = true
	if b != f.branch {
		if f.branches == nil {
			f.branches = map[string]bool{}
		}
		f.branches[b] = true
	}
	return path, true, os.MkdirAll(path, 0o755)
}

// At records dir and returns the same fake: its git state is one for every folder.
func (f *fakeRepo) At(dir string) core.Repo {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.at = append(f.at, dir)
	return f
}

func (f *fakeRepo) Root() string                     { return f.root }
func (f *fakeRepo) Name() string                     { return filepath.Base(f.root) }
func (f *fakeRepo) CommonDir() string                { return filepath.Join(f.root, ".git") }
func (f *fakeRepo) IsMainCheckout() (bool, error)    { return true, nil }
func (f *fakeRepo) Branch() (string, error)          { f.mu.Lock(); defer f.mu.Unlock(); return f.branch, nil }
func (f *fakeRepo) WaveWorktrees() ([]string, error) { return nil, nil }
func (f *fakeRepo) MergeInProgress() bool            { f.mu.Lock(); defer f.mu.Unlock(); return f.merging }
func (f *fakeRepo) HasRemote() bool                  { return f.remote }

// RemoteHead: the fake's remote never has a branch; remote_v232_test.go uses a real one.
func (f *fakeRepo) RemoteHead(string) (string, bool, error) { return "", false, nil }
func (f *fakeRepo) Switch(b string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.switchErr != nil {
		return f.switchErr
	}
	f.switched = append(f.switched, b)
	f.branch = b
	return nil
}
func (f *fakeRepo) Merge(ref, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.mergeErr != nil {
		f.aborted = true
		return f.mergeErr
	}
	f.merged = append(f.merged, f.branch+"<-"+ref)
	return nil
}
func (f *fakeRepo) BranchExists(b string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return b == f.branch || f.branches[b]
}
func (f *fakeRepo) Head(ref string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.goneBr[ref] {
		return "", fmt.Errorf("%s is not a commit", ref)
	}
	return f.head, nil
}
func (f *fakeRepo) Dirty(dir string) ([]string, []string, error) {
	f.mu.Lock()
	fn := f.dirty
	f.mu.Unlock()
	if fn == nil || dir != "" {
		return nil, nil, nil
	}
	t, u := fn()
	return t, u, nil
}
func (f *fakeRepo) WorktreePath(p string, id core.PackageID) string {
	return filepath.Join(filepath.Dir(f.root), "repo-"+p+"-"+string(id))
}
func (f *fakeRepo) WorktreeBranch(p string, id core.PackageID) string {
	return "wt/" + p + "/" + string(id)
}
func (f *fakeRepo) IsWorktree(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.worktrees[path]
}
func (f *fakeRepo) EnsureWorktree(p string, id core.PackageID, from string) (string, bool, error) {
	path := f.WorktreePath(p, id)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.worktrees[path] {
		return path, false, nil
	}
	f.worktrees[path] = true
	return path, true, os.MkdirAll(path, 0o755)
}
func (f *fakeRepo) Inspect(p string, id core.PackageID, base string) (core.Verdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.verdicts[id]; ok {
		return v, nil
	}
	return core.Verdict{Ready: true, Commit: "c" + string(id)}, nil
}
func (f *fakeRepo) RemoveWorktree(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.worktrees, path)
	f.removed = append(f.removed, path)
	return nil
}
func (f *fakeRepo) AbortMerge() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborted, f.merging = true, false
	return nil
}
func (f *fakeRepo) ResetHard(ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resets = append(f.resets, ref)
	return nil
}
func (f *fakeRepo) Log(from, to string) ([]string, error) {
	return []string{"m1 merge", "m2 merge"}, nil
}
func (f *fakeRepo) Contains(ref, commit string) bool {
	if f.contains != nil {
		return f.contains(ref, commit)
	}
	return true
}
func (f *fakeRepo) SetBranch(name, commit string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.setBr = append(f.setBr, name)
	if name != f.branch {
		if f.branches == nil {
			f.branches = map[string]bool{}
		}
		f.branches[name] = true
	}
	return nil
}
func (f *fakeRepo) Push(branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pushes = append(f.pushes, branch)
	return nil
}

// fakeStore keeps runs in memory, with a folder per run for the files.
type fakeStore struct {
	mu     sync.Mutex
	home   string
	runs   []*fakeRun
	active map[string]string
}

func (s *fakeStore) only(t *testing.T) *fakeRun {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.runs) != 1 {
		t.Fatalf("%d runs, want 1", len(s.runs))
	}
	return s.runs[0]
}

func (s *fakeStore) CreateRun(m core.RunMeta) (core.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fmt.Sprintf("%s-20261204-1000%02d", m.Prefix, len(s.runs))
	r := &fakeRun{id: id, dir: filepath.Join(s.home, "projects", "repo", "runs", id)}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return nil, err
	}
	s.runs = append(s.runs, r)
	return r, nil
}

// add makes a run with the given events, as a run that stopped earlier.
func (s *fakeStore) add(t *testing.T, events ...core.Event) *fakeRun {
	t.Helper()
	r, err := s.CreateRun(core.RunMeta{Prefix: prefix})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		_ = r.Emit(e)
	}
	return r.(*fakeRun)
}

func (s *fakeStore) OpenRun(id string) (core.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runs {
		if r.id == id {
			return r, nil
		}
	}
	return nil, fmt.Errorf("no run %s", id)
}
func (s *fakeStore) Active(repo, p string) (core.Run, bool, error) {
	s.mu.Lock()
	id := s.active[p]
	s.mu.Unlock()
	if id == "" {
		return nil, false, nil
	}
	r, err := s.OpenRun(id)
	return r, err == nil, err
}
func (s *fakeStore) SetActive(repo, p, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active[p] = id
	return nil
}
func (s *fakeStore) ClearActive(repo, p string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, p)
	return nil
}
func (s *fakeStore) Runs(core.RunFilter) ([]core.RunSummary, error) {
	s.mu.Lock()
	runs := append([]*fakeRun(nil), s.runs...)
	s.mu.Unlock()
	var out []core.RunSummary
	for i := len(runs) - 1; i >= 0; i-- {
		st, _ := runs[i].State()
		out = append(out, core.RunSummary{ID: runs[i].id, Repo: st.Repo, Prefix: st.Prefix, Status: st.Status})
	}
	return out, nil
}
func (s *fakeStore) MarkRead(string) error                { return nil }
func (s *fakeStore) GC(time.Time, bool) ([]string, error) { return nil, nil }
func (s *fakeStore) Query() core.Query                    { return nil }
func (s *fakeStore) Close() error                         { return nil }

type fakeRun struct {
	mu     sync.Mutex
	id     string
	dir    string
	events []core.Event
}

func (r *fakeRun) ID() string  { return r.id }
func (r *fakeRun) Dir() string { return r.dir }
func (r *fakeRun) PkgDir(id core.PackageID) string {
	d := filepath.Join(r.dir, "packages", string(id))
	_ = os.MkdirAll(d, 0o755)
	return d
}
func (r *fakeRun) BatchDir(n int) string {
	d := filepath.Join(r.dir, "batches", fmt.Sprint(n))
	_ = os.MkdirAll(d, 0o755)
	return d
}
func (r *fakeRun) Emit(e core.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.Seq = int64(len(r.events) + 1)
	if e.Time.IsZero() {
		e.Time = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC).Add(time.Duration(e.Seq) * time.Second)
	}
	r.events = append(r.events, e)
	return nil
}
func (r *fakeRun) Events() ([]core.Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]core.Event(nil), r.events...), nil
}
func (r *fakeRun) State() (core.RunState, error) {
	ev, _ := r.Events()
	return core.Fold(ev), nil
}

// fakeQueue admits everything at once unless never is set.
type fakeQueue struct {
	mu       sync.Mutex
	n        int
	never    bool
	released []string
	forced   int
	pauses   []time.Time
	reqs     []core.LeaseRequest
	peaks    map[string]int64         // the peaks released above zero, by lease
	estimate func(class string) int64 // nil: 2 GiB for every class
	rows     []core.EstimateRow       // what Estimates answers
}

func (q *fakeQueue) Estimate(_, _, class string, _ int64) int64 {
	if q.estimate != nil {
		return q.estimate(class)
	}
	return 2 << 30
}
func (q *fakeQueue) Enqueue(r core.LeaseRequest) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.n++
	q.reqs = append(q.reqs, r)
	if r.Force {
		q.forced++
	}
	return fmt.Sprintf("lease-%d", q.n), nil
}
func (q *fakeQueue) TryAdmit(string) (bool, string, error) {
	if q.never {
		return false, "never fits: estimate above total memory", nil
	}
	return true, "", nil
}
func (q *fakeQueue) Used(string, int64) error { return nil }
func (q *fakeQueue) Release(id string, peak int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.released = append(q.released, id)
	if peak > 0 {
		if q.peaks == nil {
			q.peaks = map[string]int64{}
		}
		q.peaks[id] = peak
	}
	return nil
}
func (q *fakeQueue) Snapshot() ([]core.Lease, error) { return nil, nil }
func (q *fakeQueue) Pause(until time.Time, _ string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pauses = append(q.pauses, until)
	return nil
}
func (q *fakeQueue) Estimates() ([]core.EstimateRow, error) { return q.rows, nil }
func (q *fakeQueue) Paused() (time.Time, string, bool)      { return time.Time{}, "", false }
func (q *fakeQueue) Close() error                           { return nil }

// fakeLauncher runs scripted sessions. A session reports done by default; with gate set, it waits for release.
type fakeLauncher struct {
	mu       sync.Mutex
	gate     bool
	scripts  map[core.PackageID]func(core.SessionSpec) core.SessionResult
	specs    []core.SessionSpec
	runs     map[string]string // the version an alias runs, as the stream would show it; nil: the name itself
	order    []string
	running  int
	maxSeen  int
	sessions map[string]*fakeSession
}

func pkgOf(spec core.SessionSpec) core.PackageID {
	for _, kv := range spec.Env {
		if v, ok := strings.CutPrefix(kv, "WAVEGO_PKG="); ok {
			return core.PackageID(v)
		}
	}
	return ""
}

func envOf(spec core.SessionSpec, key string) string {
	for _, kv := range spec.Env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

func (l *fakeLauncher) Start(ctx context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	pkg := pkgOf(spec)
	l.mu.Lock()
	script, gate := l.scripts[pkg], l.gate
	l.mu.Unlock()
	s := &fakeSession{l: l, spec: spec, emit: emit, release: make(chan core.SessionResult, 1)}
	sid := spec.SessionID
	if spec.ResumeID != "" {
		sid = spec.ResumeID
	}
	model, asked := spec.Model, ""
	if v := l.runs[model]; v != "" {
		model, asked = v, model
	}
	emit(core.NewEvent(core.EvSessionStarted, core.SessionStartedData{Kind: spec.Kind, Model: model, Asked: asked,
		ModelFrom: spec.ModelFrom, EffortFrom: spec.EffortFrom, Effort: spec.Effort, SessionID: sid, Resumed: spec.ResumeID != "", UncappedWhy: "the fake makes no scopes"}))
	res := core.SessionResult{SessionID: sid}
	if script != nil {
		res = script(spec)
	} else {
		writeReport(spec, "STATUS: done")
	}
	if gate {
		s.pending = res
	} else {
		s.release <- res
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.specs = append(l.specs, spec)
	l.order = append(l.order, string(pkg))
	l.running++
	if l.running > l.maxSeen {
		l.maxSeen = l.running
	}
	if l.sessions == nil {
		l.sessions = map[string]*fakeSession{}
	}
	l.sessions[string(pkg)] = s
	return s, nil
}

func writeReport(spec core.SessionSpec, text string) {
	if p := envOf(spec, "WAVEGO_REPORT"); p != "" {
		_ = os.WriteFile(p, []byte("REPORT\n"+text+"\n"), 0o644)
	}
}

func (l *fakeLauncher) started() int { l.mu.Lock(); defer l.mu.Unlock(); return len(l.order) }
func (l *fakeLauncher) live() int    { l.mu.Lock(); defer l.mu.Unlock(); return l.running }
func (l *fakeLauncher) stopped(pkg string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sessions[pkg].stopped
}
func (l *fakeLauncher) get(pkg string) *fakeSession {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sessions[pkg]
}
func (l *fakeLauncher) startedOrder() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.order, " ")
}

// finish lets a gated session end with its scripted result.
func (l *fakeLauncher) finish(pkg string) {
	s := l.get(pkg)
	s.release <- s.pending
}

type fakeSession struct {
	l       *fakeLauncher
	spec    core.SessionSpec
	emit    func(core.Event)
	pending core.SessionResult
	release chan core.SessionResult
	once    sync.Once
	stopped bool
}

func (s *fakeSession) PID() int      { return 4242 }
func (s *fakeSession) Scope() string { return "" }
func (s *fakeSession) Wait() core.SessionResult {
	res := <-s.release
	s.l.mu.Lock()
	s.l.running--
	s.l.mu.Unlock()
	s.emit(core.NewEvent(core.EvSessionExited, core.SessionExitedData{Exit: res.Exit, Signal: res.Signal,
		RateLimited: res.RateLimited, Usage: res.Usage}))
	return res
}
func (s *fakeSession) Stop(time.Duration) {
	s.once.Do(func() {
		s.l.mu.Lock()
		s.stopped = true
		s.l.mu.Unlock()
		select {
		case s.release <- core.SessionResult{Exit: -1, Signal: "SIGTERM"}:
		default:
		}
	})
}

type fakeDocker struct {
	mu       sync.Mutex
	stopped  []string
	removed  []string
	services []string // what Services answers: the compose services that ran in any worktree
	noPort   string   // a service that is not up: it has no port
	compose  []string // what ComposeServices answers; nil: no compose file
	bytes    []string // the worktrees whose Docker memory was sampled
	// containers is what Containers answers for every worktree; logs is what Logs answers per container ID.
	containers []core.Container
	logs       map[string][]byte
	off        bool            // Docker is not available
	onStop     func(wt string) // called at each Stop, before it is recorded
	down       []string        // the worktrees StopServices was called for
	downErr    error           // what StopServices answers
	stackBytes int64           // what ServicesBytes answers
	version    string          // what ComposeVersion answers
	config     string          // what ComposeConfig answers
	ups        []string        // the projects UpProject was called for
	gone       []string        // the projects RemoveProject removed
	goneErr    error           // what RemoveProject answers
}

func (d *fakeDocker) Available() bool                                           { d.mu.Lock(); defer d.mu.Unlock(); return !d.off }
func (d *fakeDocker) Projects(string, string) []string                          { return nil }
func (d *fakeDocker) Up(context.Context, string, []string, time.Duration) error { return nil }
func (d *fakeDocker) ServicesBytes(string, string) int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stackBytes
}
func (d *fakeDocker) StopServices(wt, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.down = append(d.down, filepath.Base(wt))
	return d.downErr
}
func (d *fakeDocker) Stop(wt, _ string) (int, error) {
	d.mu.Lock()
	hook := d.onStop
	d.mu.Unlock()
	if hook != nil {
		hook(wt)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = append(d.stopped, filepath.Base(wt))
	return 0, nil
}
func (d *fakeDocker) Remove(wt, _ string) (int, int, int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.removed = append(d.removed, filepath.Base(wt))
	return 0, 0, 0, nil
}
func (d *fakeDocker) Bytes(wt, _ string) int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.bytes = append(d.bytes, filepath.Base(wt))
	return 0
}

type fakePublisher struct {
	mu   sync.Mutex
	reqs []core.PRRequest
}

func (p *fakePublisher) Open(r core.PRRequest) (core.PRResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqs = append(p.reqs, r)
	return core.PRResult{URL: "https://example.invalid/pr/" + fmt.Sprint(len(p.reqs)), Copilot: "requested"}, nil
}
func (p *fakePublisher) Merged(string) (bool, error) { return false, nil }

func sorted(s []string) []string { s = append([]string(nil), s...); sort.Strings(s); return s }

// fakeMem is the machine's memory: available memory and every session's process tree are set by the test.
type fakeMem struct {
	mu    sync.Mutex
	avail int64
	tree  int64
	trees int // Tree calls
}

func (m *fakeMem) setAvail(b int64) { m.mu.Lock(); m.avail = b; m.mu.Unlock() }
func (m *fakeMem) setTree(b int64)  { m.mu.Lock(); m.tree = b; m.mu.Unlock() }
func (m *fakeMem) Available() (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.avail, nil
}
func (m *fakeMem) Total() (int64, error)               { return 64 << 30, nil }
func (m *fakeMem) Cgroup(string) (int64, int64, error) { return 0, 0, nil }
func (m *fakeMem) ScopesAvailable() bool               { return false }
func (m *fakeMem) treeCalls() int                      { m.mu.Lock(); defer m.mu.Unlock(); return m.trees }
func (m *fakeMem) Tree(pid int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trees++
	return m.tree, nil
}

// fakeNotify records the notifications; with results set, each one reports a desktop and a command result.
type fakeNotify struct {
	mu      sync.Mutex
	results bool
	msgs    []notify.Message
}

func (n *fakeNotify) send(_ context.Context, _ config.Notify, _ core.Runner, m notify.Message) []notify.Result {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.msgs = append(n.msgs, m)
	if !n.results {
		return nil
	}
	return []notify.Result{{Kind: core.NotifyDesktop, OK: true}, {Kind: core.NotifyCommand, OK: false, Detail: "exit 1"}}
}

func (n *fakeNotify) sent() []notify.Message {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]notify.Message(nil), n.msgs...)
}
func (d *fakeDocker) Services(string, string) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.services, nil
}
func (d *fakeDocker) ComposeServices(string) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.compose, nil
}
func (d *fakeDocker) Containers(string, string) ([]core.Container, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]core.Container(nil), d.containers...), nil
}
func (d *fakeDocker) Logs(id string, _ int) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.logs[id], nil
}

// The Docker calls of v2.35, for shared services.
func (d *fakeDocker) ComposeConfig(string) ([]byte, error) { return []byte(d.config), nil }
func (d *fakeDocker) ComposeVersion() (string, error)      { return d.version, nil }
func (d *fakeDocker) UpProject(_ context.Context, _, project, _ string, _ []string, _ time.Duration) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ups = append(d.ups, project)
	return nil
}
func (d *fakeDocker) Port(_, service string, port int) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if service == d.noPort {
		return 0, fmt.Errorf("no container of %s", service)
	}
	return 40000 + port, nil
}
func (d *fakeDocker) RemoveProject(project string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.goneErr == nil {
		d.gone = append(d.gone, project)
	}
	return d.goneErr
}
