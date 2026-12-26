package land

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/store"
)

const me = "octo-user"

// world is one test's fakes: the forge, a repository, the store, the queue, the launcher and the runner.
type world struct {
	t      *testing.T
	parent string
	forge  *forgetest.Fake
	repo   *fakeRepo
	st     *store.Store
	queue  *fakeQueue
	launch *fakeLauncher
	git    *core.FakeRunner
	clock  *core.FakeClock
	out    *syncBuf
	ints   chan sched.Interrupt
	cfg    config.Config
	wrap   func(core.Runner) core.Runner // when set, the land's runner is wrap(git)
	// forgeWrap, when set, is the land's forge around the fake, for a test that changes the forge's
	// answers as the land goes.
	forgeWrap func(core.Forge) core.Forge
	docker    *fakeDocker
	check     *fakeCheck
	ids       []string // the runs of this test, for the checks of every scenario
	// leaser, mem and launchWrap, when set, are the land's Leaser, memory probe and launcher around the fake.
	leaser     core.Leaser
	mem        core.MemProbe
	launchWrap func(*fakeLauncher) core.Launcher
	// realQueue, when set, is the land's Queue in place of the fake (v2.1: the machine-wide guard).
	realQueue core.Queue

	mu        sync.Mutex
	heads     map[string]string // HEAD by worktree
	ancestors map[string]bool   // "merge-base --is-ancestor a b" answers; missing: yes
	decisions map[int]landrule.Decision
	briefs    []brief.LandInput
}

func newWorld(t *testing.T) *world {
	t.Helper()
	parent := t.TempDir()
	w := &world{t: t, parent: parent, forge: forgetest.New(me), clock: core.NewFakeClock(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)),
		out: &syncBuf{}, ints: make(chan sched.Interrupt, 4), heads: map[string]string{}, ancestors: map[string]bool{},
		decisions: map[int]landrule.Decision{}, git: &core.FakeRunner{}}
	w.repo = &fakeRepo{root: filepath.Join(parent, "example-app"), dirty: map[string][]string{}, branch: "main",
		worktrees: map[string]bool{}}
	w.docker = &fakeDocker{}
	w.check = &fakeCheck{}
	st, err := store.OpenWith(filepath.Join(parent, "home"), store.Options{Clock: w.clock, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w.st = st
	w.queue = &fakeQueue{}
	w.launch = &fakeLauncher{w: w, scripts: map[core.PackageID]func(n int, spec core.SessionSpec) act{}}
	w.cfg = config.Default()
	w.cfg.Home = filepath.Join(parent, "home")
	w.cfg.Memory.Cap = false
	w.cfg.Land.CITimeout = 5 * time.Minute

	w.git.On("git remote", core.Response{Stdout: "origin\n"})
	w.git.OnFunc("git rev-parse HEAD", func(c core.Call) core.Response {
		w.mu.Lock()
		defer w.mu.Unlock()
		h := w.heads[c.Dir]
		if h == "" {
			h = "head000"
		}
		return core.Response{Stdout: h + "\n"}
	})
	w.git.OnFunc("git merge-base --is-ancestor", func(c core.Call) core.Response {
		w.mu.Lock()
		defer w.mu.Unlock()
		if ok, set := w.ancestors[strings.Join(c.Args[2:], " ")]; set && !ok {
			return core.Response{Exit: 1}
		}
		return core.Response{}
	})

	oldDecide, oldOrder, oldBrief, oldReplies, oldNotify, oldAlive := decide, order, landBrief, landReplies, sendNotify, alive
	t.Cleanup(func() {
		decide, order, landBrief, landReplies, sendNotify, alive = oldDecide, oldOrder, oldBrief, oldReplies, oldNotify, oldAlive
	})
	decide = func(in landrule.Input) landrule.Decision {
		w.mu.Lock()
		defer w.mu.Unlock()
		if d, ok := w.decisions[in.PR.Number]; ok {
			return d
		}
		return landrule.Decision{Action: landrule.Skip, Answer: landrule.AnswerNone, Reason: "not reviewed"}
	}
	order = fakeOrder
	landBrief = func(in brief.LandInput) (brief.Output, error) {
		w.mu.Lock()
		w.briefs = append(w.briefs, in)
		w.mu.Unlock()
		return brief.Output{Brief: "brief of #" + fmt.Sprint(in.PR.Number), Prompt: "read the brief"}, nil
	}
	landReplies = fakeReplies
	sendNotify = func(context.Context, config.Notify, core.Runner, notify.Message) []notify.Result { return nil }
	alive = func(int, time.Time) bool { return false }
	t.Cleanup(func() { w.mainUntouched(); w.neverRule11() })
	return w
}

// fakeOrder puts a base before what is stacked on it (head of one is the base of the other).
func fakeOrder(prs []core.PullRequest) ([]core.PullRequest, map[int]int) {
	dep := map[int]int{}
	byHead := map[string]int{}
	for _, p := range prs {
		byHead[p.Head] = p.Number
	}
	for _, p := range prs {
		dep[p.Number] = byHead[p.Base]
	}
	depth := func(n int) int {
		d := 0
		for dep[n] != 0 && d < len(prs) {
			n, d = dep[n], d+1
		}
		return d
	}
	out := append([]core.PullRequest(nil), prs...)
	sort.SliceStable(out, func(i, j int) bool { return depth(out[i].Number) < depth(out[j].Number) })
	return out, dep
}

var replyLine = regexp.MustCompile(`^REPLY (\S+) (fixed|answered|disagree): (.*)$`)

func fakeReplies(report string) []brief.Reply {
	var out []brief.Reply
	for _, l := range strings.Split(report, "\n") {
		if m := replyLine.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			out = append(out, brief.Reply{CommentID: m[1], Verdict: m[2], Text: m[3]})
		}
	}
	return out
}

func (w *world) deps() Deps {
	var run core.Runner = w.git
	if w.wrap != nil {
		run = w.wrap(w.git)
	}
	var forge core.Forge = w.forge
	if w.forgeWrap != nil {
		forge = w.forgeWrap(w.forge)
	}
	var launch core.Launcher = w.launch
	if w.launchWrap != nil {
		launch = w.launchWrap(w.launch)
	}
	var q core.Queue = w.queue
	if w.realQueue != nil {
		q = w.realQueue
	}
	return Deps{Cfg: w.cfg, Repo: w.repo, Store: w.st, Queue: q, Launcher: launch, Forge: forge,
		Clock: w.clock, Runner: run, Out: w.out, Interrupts: w.ints, Check: w.check.run, Docker: w.docker,
		Leaser: w.leaser, Mem: w.mem}
}

// land runs a land to its end. The fake clock moves only while something waits on it: moving it while the land
// works would add to the waits it measures on a busy machine.
func (w *world) land(o Options) (string, error) {
	w.t.Helper()
	type res struct {
		id  string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		id, err := Run(context.Background(), w.deps(), o)
		ch <- res{id, err}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		select {
		case r := <-ch:
			if r.id != "" {
				w.ids = append(w.ids, r.id)
			}
			return r.id, r.err
		case <-time.After(200 * time.Microsecond):
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("the land did not end; output:\n%s", w.out.String())
		}
		if w.clock.Waiters() > 0 {
			w.clock.Advance(10 * time.Second)
		}
	}
}

// events returns the events of run id.
func (w *world) events(id string) []core.Event {
	w.t.Helper()
	run, err := w.st.OpenRun(id)
	if err != nil {
		w.t.Fatal(err)
	}
	ev, err := run.Events()
	if err != nil {
		w.t.Fatal(err)
	}
	return ev
}

// final returns the pkg.finalized data of pull request n.
func (w *world) final(id string, n int) core.PkgFinalizedData {
	w.t.Helper()
	var d core.PkgFinalizedData
	found := false
	for _, e := range w.events(id) {
		if e.Type == core.EvPkgFinalized && e.Pkg == core.LandPkg(n) {
			_ = e.Decode(&d)
			found = true
		}
	}
	if !found {
		w.t.Fatalf("#%d was not finalized; output:\n%s", n, w.out.String())
	}
	return d
}

// types returns the event types of pull request n, in order.
func (w *world) types(id string, n int) []string {
	var out []string
	for _, e := range w.events(id) {
		if e.Pkg == core.LandPkg(n) {
			out = append(out, e.Type)
		}
	}
	return out
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// calls returns the forge calls whose method is one of methods.
func (w *world) calls(methods ...string) []string {
	var out []string
	for _, c := range w.forge.CallLog() {
		for _, m := range methods {
			if strings.HasPrefix(c, m+"(") {
				out = append(out, c)
			}
		}
	}
	return out
}

// changing lists the forge's methods that change something.
var changing = []string{"Reply", "Resolve", "RequestReview", "UpdateBranch", "Merge", "SetBase"}

// mainUntouched checks that the main checkout was never switched or changed.
func (w *world) mainUntouched() {
	w.t.Helper()
	if w.repo.switched > 0 || w.repo.merged > 0 {
		w.t.Errorf("the main checkout was switched %d times, merged into %d times", w.repo.switched, w.repo.merged)
	}
	for _, c := range w.git.Calls() {
		if c.Dir != w.repo.root || len(c.Args) == 0 {
			continue
		}
		switch c.Args[0] {
		case "checkout", "switch", "reset", "merge", "rebase", "stash", "commit", "pull", "clean":
			w.t.Errorf("git %s ran in the main checkout", strings.Join(c.Args, " "))
		}
	}
}

// pushed returns the branches the land pushed to, in order: each push names its branch, from a worktree.
func (w *world) pushed() []string {
	var out []string
	for _, c := range w.git.Calls() {
		if len(c.Args) == 3 && c.Args[0] == "push" {
			out = append(out, strings.TrimPrefix(c.Args[2], "HEAD:refs/heads/"))
		}
	}
	return out
}

// neverRule11 checks the three things a land never does over every recorded command and event of the test:
// a forced push, a merge with administrator rights, and a merge after a check that ran and failed with no
// pass since (v1.8 rule 11).
func (w *world) neverRule11() {
	w.t.Helper()
	if p := w.repo.pushes(); len(p) > 0 {
		w.t.Errorf("the land pushed through the main checkout: %v", p)
	}
	for _, c := range w.git.Calls() {
		line := c.Line()
		if strings.Contains(strings.ToLower(line), "admin") {
			w.t.Errorf("git call %q names administrator rights", line)
		}
		if len(c.Args) == 0 || c.Args[0] != "push" {
			continue
		}
		if c.Dir == w.repo.root {
			w.t.Errorf("a push ran in the main checkout: %q", line)
		}
		for _, a := range c.Args[1:] {
			if strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "--force") || strings.HasPrefix(a, "+") || a == "--mirror" {
				w.t.Errorf("a forced push: %q", line)
			}
		}
		if len(c.Args) != 3 || !strings.HasPrefix(c.Args[2], "HEAD:refs/heads/") {
			w.t.Errorf("a push that does not name its branch: %q", line)
		}
	}
	for _, l := range w.forge.CallLog() {
		if strings.Contains(strings.ToLower(l), "admin") {
			w.t.Errorf("forge call %q names administrator rights", l)
		}
	}
	for _, id := range w.ids {
		ci := map[core.PackageID]string{}
		localOK := map[core.PackageID]bool{}
		for _, e := range w.events(id) {
			switch e.Type {
			case core.EvLandCI:
				var d core.LandCIData
				_ = e.Decode(&d)
				ci[e.Pkg], localOK[e.Pkg] = d.State, false
			case core.EvLandLocalChecks:
				var d core.LandLocalChecksData
				_ = e.Decode(&d)
				localOK[e.Pkg] = d.OK
			case core.EvLandMerged:
				switch ci[e.Pkg] {
				case core.CIPass:
				case core.CIBlocked:
					if !localOK[e.Pkg] {
						w.t.Errorf("%s merged on blocked checks without a local pass", e.Pkg)
					}
				default:
					w.t.Errorf("%s merged after the checks were %q", e.Pkg, ci[e.Pkg])
				}
			}
		}
	}
}

// wt returns the worktree path of pull request n.
func (w *world) wt(n int) string {
	return w.repo.WorktreePath(core.LandPrefix, core.PackageID(fmt.Sprint(n)))
}

// pr adds an open pull request of the signed-in user with passing checks.
func (w *world) pr(n int, head, base string) core.PullRequest {
	p := core.PullRequest{Number: n, Title: fmt.Sprintf("Change %d", n), Author: me, Head: head, Base: base,
		HeadSHA: "head000", Mergeable: core.MergeableYes}
	w.forge.Add(p, nil, nil, []core.Check{{Name: "test", State: "pass"}})
	return p
}

func (w *world) decide(n int, d landrule.Decision) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.decisions[n] = d
}

// session scripts what the fix sessions of pull request n do: k counts its sessions from 1.
type act struct {
	report string
	commit bool
	dirty  bool
	res    core.SessionResult
}

func (w *world) script(n int, fn func(k int, spec core.SessionSpec) act) {
	w.launch.mu.Lock()
	defer w.launch.mu.Unlock()
	w.launch.scripts[core.LandPkg(n)] = fn
}

// fakeLauncher runs scripted sessions: each writes its report, and may commit or leave the tree dirty.
type fakeLauncher struct {
	w       *world
	mu      sync.Mutex
	scripts map[core.PackageID]func(n int, spec core.SessionSpec) act
	count   map[core.PackageID]int
	specs   []core.SessionSpec
}

func (l *fakeLauncher) Start(_ context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	var pkg core.PackageID
	var report string
	for _, e := range spec.Env {
		if v, ok := strings.CutPrefix(e, "WAVEGO_PKG="); ok {
			pkg = core.PackageID(v)
		}
		if v, ok := strings.CutPrefix(e, "WAVEGO_REPORT="); ok {
			report = v
		}
	}
	l.mu.Lock()
	if l.count == nil {
		l.count = map[core.PackageID]int{}
	}
	l.count[pkg]++
	k := l.count[pkg]
	l.specs = append(l.specs, spec)
	fn := l.scripts[pkg]
	l.mu.Unlock()
	var s act
	if fn != nil {
		s = fn(k, spec)
	}
	if s.report != "" {
		_ = os.WriteFile(report, []byte(s.report), 0o644)
	}
	w := l.w
	w.mu.Lock()
	if s.commit {
		w.heads[spec.Dir] = fmt.Sprintf("fix%03d", k)
	}
	w.mu.Unlock()
	if s.dirty {
		w.repo.mu.Lock()
		w.repo.dirty[spec.Dir] = []string{"main.go"}
		w.repo.mu.Unlock()
	}
	emit(core.NewEvent(core.EvSessionStarted, core.SessionStartedData{Kind: core.KindPackage, SessionID: fmt.Sprintf("s-%s-%d", pkg, k)}))
	emit(core.NewEvent(core.EvSessionExited, core.SessionExitedData{Usage: s.res.Usage}))
	return &fakeSession{res: s.res}, nil
}

// starts returns how many sessions pull request n had.
func (l *fakeLauncher) starts(n int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.count[core.LandPkg(n)]
}

type fakeSession struct{ res core.SessionResult }

func (s *fakeSession) PID() int                 { return 0 }
func (s *fakeSession) Scope() string            { return "" }
func (s *fakeSession) Wait() core.SessionResult { return s.res }
func (s *fakeSession) Stop(grace time.Duration) {}

// fakeQueue admits every lease at once.
type fakeQueue struct {
	mu       sync.Mutex
	n        int
	released int
	paused   []time.Time
}

func (q *fakeQueue) Estimate(project, kind, class string, planFixed int64) int64 { return 2 << 30 }
func (q *fakeQueue) Enqueue(core.LeaseRequest) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.n++
	return fmt.Sprintf("lease-%d", q.n), nil
}
func (q *fakeQueue) TryAdmit(string) (bool, string, error) { return true, "", nil }
func (q *fakeQueue) Used(string, int64) error              { return nil }
func (q *fakeQueue) Release(string, int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.released++
	return nil
}
func (q *fakeQueue) Snapshot() ([]core.Lease, error) { return nil, nil }
func (q *fakeQueue) Pause(until time.Time, reason string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.paused = append(q.paused, until)
	return nil
}
func (q *fakeQueue) Paused() (time.Time, string, bool)      { return time.Time{}, "", false }
func (q *fakeQueue) Estimates() ([]core.EstimateRow, error) { return nil, nil }
func (q *fakeQueue) Close() error                           { return nil }

// fakeRepo is the main checkout: it records pushes and removed worktrees, and must never be switched.
type fakeRepo struct {
	mu        sync.Mutex
	root      string
	branch    string          // the branch checked out in the main folder
	worktrees map[string]bool // the paths IsWorktree says yes to
	dirty     map[string][]string
	pushed    []string
	removed   []string
	switched  int
	merged    int
	notMain   bool
	noRemote  bool
	main      func() func() // when set, called around each git command the repository runs in the main checkout
}

// inMain calls the main hook around fn.
func (r *fakeRepo) inMain(fn func()) {
	if r.main != nil {
		defer r.main()()
	}
	fn()
}

func (r *fakeRepo) Root() string                  { return r.root }
func (r *fakeRepo) Name() string                  { return filepath.Base(r.root) }
func (r *fakeRepo) CommonDir() string             { return filepath.Join(r.root, ".git") }
func (r *fakeRepo) IsMainCheckout() (bool, error) { return !r.notMain, nil }
func (r *fakeRepo) Branch() (string, error) {
	var b string
	r.inMain(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		b = r.branch
	})
	return b, nil
}
func (r *fakeRepo) Head(string) (string, error) { return "base000", nil }
func (r *fakeRepo) Dirty(dir string) ([]string, []string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dirty[dir], nil, nil
}
func (r *fakeRepo) WorktreePath(prefix string, id core.PackageID) string {
	return filepath.Join(filepath.Dir(r.root), r.Name()+"-"+prefix+"-"+string(id))
}
func (r *fakeRepo) WorktreeBranch(prefix string, id core.PackageID) string {
	return "wt/" + prefix + "/" + string(id)
}
func (r *fakeRepo) IsWorktree(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.worktrees[path]
}
func (r *fakeRepo) EnsureWorktree(string, core.PackageID, string) (string, bool, error) {
	return "", false, fmt.Errorf("a land makes its worktrees itself")
}
func (r *fakeRepo) Inspect(string, core.PackageID, string) (core.Verdict, error) {
	return core.Verdict{}, nil
}
func (r *fakeRepo) RemoveWorktree(path string) error {
	r.inMain(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.removed = append(r.removed, path)
	})
	return nil
}
func (r *fakeRepo) WaveWorktrees() ([]string, error)        { return nil, nil }
func (r *fakeRepo) MergeInProgress() bool                   { return false }
func (r *fakeRepo) AbortMerge() error                       { return nil }
func (r *fakeRepo) ResetHard(string) error                  { r.switched++; return nil }
func (r *fakeRepo) Log(string, string) ([]string, error)    { return nil, nil }
func (r *fakeRepo) HasRemote() bool                         { return !r.noRemote }
func (r *fakeRepo) RemoteHead(string) (string, bool, error) { return "", false, nil }
func (r *fakeRepo) Contains(string, string) bool            { return false }
func (r *fakeRepo) SetBranch(string, string) error          { return nil }
func (r *fakeRepo) Push(branch string) error {
	r.inMain(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.pushed = append(r.pushed, branch)
	})
	return nil
}
func (r *fakeRepo) Switch(string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.switched++
	return nil
}
func (r *fakeRepo) Merge(string, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.merged++
	return nil
}
func (r *fakeRepo) BranchExists(string) bool { return false }
func (r *fakeRepo) MainCheckout() string     { return r.root }
func (r *fakeRepo) RunCheckoutPath(prefix string) string {
	return filepath.Join(filepath.Dir(r.root), r.Name()+"-"+prefix+"-run")
}
func (r *fakeRepo) CheckedOutAt(string) (string, error) { return "", nil }
func (r *fakeRepo) EnsureRunCheckout(string, string, string) (string, bool, error) {
	return "", false, fmt.Errorf("a land makes no run checkout")
}
func (r *fakeRepo) At(string) core.Repo { return r }

func (r *fakeRepo) pushes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.pushed...)
}

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// fakeCheck is the land's Check function: it records each command and answers from fn (nil: it passes).
type fakeCheck struct {
	mu    sync.Mutex
	calls []checkCall
	fn    func(k int, c checkCall) (bool, string) // k counts the calls from 1
}

type checkCall struct {
	Dir     string
	Argv    []string
	Timeout time.Duration
}

func (f *fakeCheck) run(_ context.Context, dir string, argv []string, timeout time.Duration) (bool, string) {
	c := checkCall{Dir: dir, Argv: append([]string(nil), argv...), Timeout: timeout}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	k, fn := len(f.calls), f.fn
	f.mu.Unlock()
	if fn == nil {
		return true, "ok  " + argv[len(argv)-1] + "  (1s)  log: /tmp/checks/1.log\n"
	}
	return fn(k, c)
}

// commands returns the command lines run, in order.
func (f *fakeCheck) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, c.Argv[len(c.Argv)-1])
	}
	return out
}

// fakeDocker records the worktrees whose containers were stopped.
type fakeDocker struct {
	mu      sync.Mutex
	stopped []string
}

func (d *fakeDocker) Available() bool                                           { return true }
func (d *fakeDocker) Projects(string, string) []string                          { return nil }
func (d *fakeDocker) Up(context.Context, string, []string, time.Duration) error { return nil }
func (d *fakeDocker) StopServices(string, string) error                         { return nil }
func (d *fakeDocker) ServicesBytes(string, string) int64                        { return 0 }
func (d *fakeDocker) Stop(wt, _ string) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = append(d.stopped, wt)
	return 1, nil
}
func (d *fakeDocker) Remove(string, string) (int, int, int, error)        { return 0, 0, 0, nil }
func (d *fakeDocker) Bytes(string, string) int64                          { return 0 }
func (d *fakeDocker) Services(string, string) ([]string, error)           { return nil, nil }
func (d *fakeDocker) ComposeServices(string) ([]string, error)            { return nil, nil }
func (d *fakeDocker) Containers(string, string) ([]core.Container, error) { return nil, nil }
func (d *fakeDocker) Logs(string, int) ([]byte, error)                    { return nil, nil }

// mergeable sets what the forge says of pull request n's merge with its base.
func (w *world) mergeable(n int, m string) {
	w.forge.Lock()
	defer w.forge.Unlock()
	p := w.forge.PRs[n]
	p.Mergeable = m
	w.forge.PRs[n] = p
}

// The Docker calls of v2.35 on the fake: nothing here asks for shared services.
func (d *fakeDocker) ComposeConfig(string) ([]byte, error) { return nil, nil }
func (d *fakeDocker) ComposeVersion() (string, error)      { return "", nil }
func (d *fakeDocker) UpProject(context.Context, string, string, string, []string, time.Duration) error {
	return nil
}
func (d *fakeDocker) Port(string, string, int) (int, error) { return 0, nil }
func (d *fakeDocker) RemoveProject(string) error            { return nil }
