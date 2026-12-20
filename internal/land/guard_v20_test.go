package land

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// fakeLeaser hands out leases, at most `at` at once (0: any number), and records every acquire and release.
type fakeLeaser struct {
	t    *testing.T
	mu   sync.Mutex
	at   int
	live map[string]*fakeLease // by package: a pull request holds one lease at a time
	most int                   // the most leases held at once
	log  []string              // "acquire <pkg> <kind> <class>", "release <pkg> <peak>"
}

func newLeaser(t *testing.T, at int) *fakeLeaser {
	return &fakeLeaser{t: t, at: at, live: map[string]*fakeLease{}}
}

func (f *fakeLeaser) Acquire(ctx context.Context, run, pkg, kind, class string) (core.SessionLease, error) {
	for {
		f.mu.Lock()
		if f.at == 0 || len(f.live) < f.at {
			if f.live[pkg] != nil {
				f.t.Errorf("%s took a second lease while it held one", pkg)
			}
			l := &fakeLease{f: f, pkg: pkg, stopped: make(chan struct{})}
			f.live[pkg] = l
			f.most = max(f.most, len(f.live))
			f.log = append(f.log, fmt.Sprintf("acquire %s %s %s", pkg, kind, class))
			f.mu.Unlock()
			return l, nil
		}
		f.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

// holds returns the lease pkg holds now, or nil.
func (f *fakeLeaser) holds(pkg core.PackageID) *fakeLease {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live[string(pkg)]
}

func (f *fakeLeaser) lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.log...)
}

func (f *fakeLeaser) idle() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.live) == 0
}

type fakeLease struct {
	f        *fakeLeaser
	pkg      string
	once     sync.Once
	stopOnce sync.Once
	stopped  chan struct{}
}

func (l *fakeLease) Release(peak int64) {
	l.once.Do(func() {
		l.f.mu.Lock()
		defer l.f.mu.Unlock()
		delete(l.f.live, l.pkg)
		l.f.log = append(l.f.log, fmt.Sprintf("release %s %d", l.pkg, peak))
	})
}
func (l *fakeLease) Stopped() <-chan struct{} { return l.stopped }

// stop is the guard choosing this lease's session to stop.
func (l *fakeLease) stop() { l.stopOnce.Do(func() { close(l.stopped) }) }

// guardLauncher runs the fake launcher's sessions in a scope, records whether each started inside a lease,
// and has the guard stop the sessions stopAt names: those run until stopped.
type guardLauncher struct {
	in     *fakeLauncher
	l      *fakeLeaser
	stopAt func(pkg core.PackageID, k int) bool
	mu     sync.Mutex
	count  map[core.PackageID]int
	bare   []string // sessions started without a lease
}

func (g *guardLauncher) Start(ctx context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	var pkg core.PackageID
	for _, e := range spec.Env {
		if v, ok := strings.CutPrefix(e, "WAVEGO_PKG="); ok {
			pkg = core.PackageID(v)
		}
	}
	lease := g.l.holds(pkg)
	g.mu.Lock()
	if g.count == nil {
		g.count = map[core.PackageID]int{}
	}
	g.count[pkg]++
	k := g.count[pkg]
	if lease == nil {
		g.bare = append(g.bare, fmt.Sprintf("%s session %d", pkg, k))
	}
	g.mu.Unlock()
	s, err := g.in.Start(ctx, spec, emit)
	if err != nil {
		return nil, err
	}
	gs := &guardSession{in: s, stop: make(chan struct{})}
	if g.stopAt != nil && g.stopAt(pkg, k) && lease != nil {
		gs.block = true
		lease.stop()
	}
	return gs, nil
}

type guardSession struct {
	in    core.Session
	block bool
	once  sync.Once
	stop  chan struct{}
}

func (s *guardSession) PID() int      { return 0 }
func (s *guardSession) Scope() string { return "wavego-test.scope" }
func (s *guardSession) Wait() core.SessionResult {
	if s.block {
		<-s.stop
		return core.SessionResult{Signal: "SIGTERM", Exit: -1}
	}
	return s.in.Wait()
}
func (s *guardSession) Stop(time.Duration) { s.once.Do(func() { close(s.stop) }) }

// fakeMem measures every scope at 1 GiB now with a peak of 3 GiB, and has memory to spare.
type fakeMem struct{}

func (fakeMem) Available() (int64, error)           { return 64 << 30, nil }
func (fakeMem) Total() (int64, error)               { return 64 << 30, nil }
func (fakeMem) Cgroup(string) (int64, int64, error) { return 1 << 30, 3 << 30, nil }
func (fakeMem) ScopesAvailable() bool               { return true }
func (fakeMem) Tree(int) (int64, error)             { return 0, nil }

// leased sets up a world whose land has a Leaser (at leases at once) and the guard launcher.
func leased(t *testing.T, at int, stopAt func(pkg core.PackageID, k int) bool) (*world, *fakeLeaser, *guardLauncher) {
	w := newWorld(t)
	l := newLeaser(t, at)
	g := &guardLauncher{l: l, stopAt: stopAt}
	w.leaser, w.mem = l, fakeMem{}
	w.launchWrap = func(in *fakeLauncher) core.Launcher { g.in = in; return g }
	t.Cleanup(func() {
		if !l.idle() {
			t.Errorf("leases still held at the end: %v", l.lines())
		}
		if len(g.bare) > 0 {
			t.Errorf("sessions started without a lease: %v", g.bare)
		}
	})
	return w, l, g
}

// fixing makes pull request n a reviewed one with a comment to fix, whose sessions commit and reply.
func fixing(w *world, n int, head string) {
	w.pr(n, head, "main")
	w.decide(n, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(n, func(k int, spec core.SessionSpec) act {
		return act{commit: true, report: "REPLY c1 fixed: renamed it\nSTATUS: done\n"}
	})
}

// recordPushes makes a reset move the fake HEAD, and records the HEAD of each push.
func recordPushes(w *world) *[]string {
	var pushed []string
	w.git.OnFunc("git reset --hard", func(c core.Call) core.Response {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.heads[c.Dir] = c.Args[2]
		return core.Response{}
	})
	w.git.OnFunc("git push", func(c core.Call) core.Response {
		w.mu.Lock()
		defer w.mu.Unlock()
		pushed = append(pushed, w.heads[c.Dir])
		return core.Response{}
	})
	return &pushed
}

// TestLandSessionLeased: with a Leaser, a fix session acquires a lease of kind land before it starts and
// releases it with its peak; the queue's own calls are not made.
func TestLandSessionLeased(t *testing.T) {
	w, l, _ := leased(t, 0, nil)
	fixing(w, 4, "feat/demo")
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged || f.Commit != "fix001" {
		t.Fatalf("%+v", f)
	}
	pkg := string(core.LandPkg(4))
	want := []string{"acquire " + pkg + " land stack", fmt.Sprintf("release %s %d", pkg, int64(3<<30))}
	if got := l.lines(); !reflect.DeepEqual(got, want) {
		t.Fatalf("leases %v, want %v", got, want)
	}
	if w.queue.n != 0 {
		t.Fatalf("the queue's own calls were made too: %d enqueued", w.queue.n)
	}
	types := w.types(id, 4)
	for _, typ := range []string{core.EvPkgQueued, core.EvPkgAdmitted, core.EvMemPeak, core.EvSessionStarted} {
		if !has(types, typ) {
			t.Errorf("no %s in %v", typ, types)
		}
	}
}

// TestLocalChecksInsideLease: local checks run while the pull request holds its lease, and it is given back
// after them.
func TestLocalChecksInsideLease(t *testing.T) {
	w, l, _ := leased(t, 0, nil)
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "make vet\nmake test\n")
	w.check.fn = func(k int, c checkCall) (bool, string) {
		if l.holds(core.LandPkg(3)) == nil {
			t.Errorf("check %d (%v) ran outside a lease", k, c.Argv)
		}
		return true, "ok\n"
	}
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if got := w.check.commands(); !reflect.DeepEqual(got, []string{"make vet", "make test"}) {
		t.Fatalf("commands %v", got)
	}
	pkg := string(core.LandPkg(3))
	if got := l.lines(); !reflect.DeepEqual(got, []string{"acquire " + pkg + " land stack", "release " + pkg + " 0"}) {
		t.Fatalf("leases %v", got)
	}
}

// TestGuardStopRunsSessionOnceMore: a session the guard stops ends, the worktree goes back to the pull
// request's head, nothing it committed is pushed, and the session runs once more.
func TestGuardStopRunsSessionOnceMore(t *testing.T) {
	w, l, _ := leased(t, 0, func(_ core.PackageID, k int) bool { return k == 1 })
	fixing(w, 4, "feat/demo")
	pushed := recordPushes(w)
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged || f.Commit != "fix002" {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if w.launch.starts(4) != 2 {
		t.Fatalf("sessions %d, want 2", w.launch.starts(4))
	}
	if !reflect.DeepEqual(*pushed, []string{"fix002"}) {
		t.Fatalf("pushed heads %v: the stopped session's commit fix001 must never be pushed", *pushed)
	}
	var reset, clean bool
	for _, c := range w.git.Calls() {
		line := strings.Join(c.Args, " ")
		if c.Dir == w.wt(4) && line == "reset --hard head000" {
			reset = true
		}
		if c.Dir == w.wt(4) && line == "clean -fd" {
			clean = true
		}
	}
	if !reset || !clean {
		t.Fatalf("worktree not reset to the head (reset %v, clean %v): %v", reset, clean, w.git.Lines())
	}
	if n := strings.Count(strings.Join(l.lines(), "\n"), "acquire "); n != 2 {
		t.Fatalf("%d leases, want 2: %v", n, l.lines())
	}
	if !strings.Contains(w.out.String(), "runs once more") {
		t.Fatalf("output:\n%s", w.out.String())
	}
}

// TestSecondGuardStopLeavesOOM: a second stop leaves the pull request with stage oom and the advice, and
// pushes and merges nothing.
func TestSecondGuardStopLeavesOOM(t *testing.T) {
	w, _, _ := leased(t, 0, func(core.PackageID, int) bool { return true })
	fixing(w, 4, "feat/demo")
	pushed := recordPushes(w)
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 4)
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageOOM || !strings.Contains(f.Reason, "land fewer pull requests at once") {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(4) != 2 || len(*pushed) != 0 || len(w.forge.Merged) != 0 {
		t.Fatalf("sessions %d pushes %v merged %v", w.launch.starts(4), *pushed, w.forge.Merged)
	}
}

// TestGuardStopDuringLocalChecks: local checks the guard stops are run again from the start, once.
func TestGuardStopDuringLocalChecks(t *testing.T) {
	w, l, _ := leased(t, 0, nil)
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "make vet\nmake test\n")
	w.check.fn = func(k int, c checkCall) (bool, string) {
		if k == 1 {
			l.holds(core.LandPkg(3)).stop()
			return false, "killed\n"
		}
		return true, "ok\n"
	}
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if got := w.check.commands(); !reflect.DeepEqual(got, []string{"make vet", "make vet", "make test"}) {
		t.Fatalf("commands %v", got)
	}
	if evs := localEvents(w, id); len(evs) != 1 || !evs[0].OK {
		t.Fatalf("land.local_checks %+v", evs)
	}
}

// TestLeaserOneAtATime: three pull requests and a leaser that admits one at a time run one after another.
func TestLeaserOneAtATime(t *testing.T) {
	w, l, _ := leased(t, 1, nil)
	fixing(w, 4, "feat/a")
	fixing(w, 5, "feat/b")
	fixing(w, 6, "feat/c")
	id, err := w.land(Options{PRs: []int{4, 5, 6}, Max: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{4, 5, 6} {
		if f := w.final(id, n); f.Verdict != core.VerdictMerged {
			t.Fatalf("#%d %+v", n, f)
		}
	}
	lines := l.lines()
	if l.most != 1 || len(lines) != 6 {
		t.Fatalf("most at once %d, leases %v", l.most, lines)
	}
	for i := 0; i < len(lines); i += 2 {
		pkg := strings.Fields(lines[i])[1]
		if !strings.HasPrefix(lines[i], "acquire ") || lines[i+1] != fmt.Sprintf("release %s %d", pkg, int64(3<<30)) {
			t.Fatalf("not one after another: %v", lines)
		}
	}
}

// TestNoLeaserAsBefore: with no Leaser, a fix session is queued through the queue's own calls, as kind
// package, as before v2.0.
func TestNoLeaserAsBefore(t *testing.T) {
	w := newWorld(t)
	fixing(w, 4, "feat/demo")
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if w.queue.n != 1 || w.queue.released != 1 {
		t.Fatalf("enqueued %d released %d", w.queue.n, w.queue.released)
	}
}
