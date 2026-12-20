package land

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// requestLauncher runs the fake launcher's sessions; those stopAt names run until stopped, and another
// process's guard (other, a second queue on the same file) writes a stop request for their lease as they start.
type requestLauncher struct {
	t      *testing.T
	in     *fakeLauncher
	other  *queue.Queue
	stopAt func(k int) bool
	mu     sync.Mutex
	count  map[core.PackageID]int
}

func (g *requestLauncher) Start(ctx context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	var pkg core.PackageID
	for _, e := range spec.Env {
		if v, ok := strings.CutPrefix(e, "WAVEGO_PKG="); ok {
			pkg = core.PackageID(v)
		}
	}
	g.mu.Lock()
	g.count[pkg]++
	k := g.count[pkg]
	g.mu.Unlock()
	s, err := g.in.Start(ctx, spec, emit)
	if err != nil {
		return nil, err
	}
	gs := &guardSession{in: s, stop: make(chan struct{})}
	if g.stopAt(k) {
		gs.block = true
		adm, err := g.other.Admitted()
		if err != nil {
			g.t.Fatal(err)
		}
		lease := ""
		for _, a := range adm {
			if a.Pkg == string(pkg) {
				lease = a.Lease
			}
		}
		if err := g.other.RequestStop(lease, "run-z"); err != nil {
			g.t.Errorf("request stop of %s (%q): %v", pkg, lease, err)
		}
	}
	return gs, nil
}

// stillClock is the queue's clock in these tests: the land's world moves its own clock 10 s at a time, faster
// than an owner's poll can answer, which would expire every stop request; the owners poll on the world's.
func stillClock() core.Clock { return core.NewFakeClock(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)) }

// requested sets up a world whose land leases through the real queue, and a second process on the same queue
// file whose guard asks to stop the sessions stopAt names.
func requested(t *testing.T, stopAt func(k int) bool) *world {
	w := newWorld(t)
	home, qclock := t.TempDir(), stillClock()
	open := func() *queue.Queue {
		q, err := queue.OpenOptions(home, config.Default().Memory, fakeMem{}, queue.Options{Clock: qclock})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { q.Close() })
		return q
	}
	mine, other := open(), open()
	w.leaser = &queue.Leaser{Q: mine, Project: "example-app", RunMax: 3, Clock: w.clock}
	w.mem = fakeMem{}
	w.launchWrap = func(in *fakeLauncher) core.Launcher {
		return &requestLauncher{t: t, in: in, other: other, stopAt: stopAt, count: map[core.PackageID]int{}}
	}
	t.Cleanup(func() {
		if adm, _ := other.Admitted(); len(adm) != 0 {
			t.Errorf("leases still held at the end: %+v", adm)
		}
	})
	return w
}

// pressureBy returns the By of every mem.pressure of pull request n.
func pressureBy(w *world, id string, n int) []string {
	var out []string
	for _, e := range w.events(id) {
		if e.Type == core.EvMemPressure && e.Pkg == core.LandPkg(n) {
			var d core.MemPressureData
			_ = e.Decode(&d)
			out = append(out, d.By)
		}
	}
	return out
}

// A land session another process's guard asked to stop is stopped, run once more, and mem.pressure names who
// asked.
func TestRequestedStopRunsLandSessionOnceMore(t *testing.T) {
	w := requested(t, func(k int) bool { return k == 1 })
	fixing(w, 4, "feat/demo")
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if w.launch.starts(4) != 2 {
		t.Fatalf("sessions %d, want 2", w.launch.starts(4))
	}
	if by := pressureBy(w, id, 4); len(by) != 1 || by[0] != "run-z" {
		t.Fatalf("mem.pressure by %v", by)
	}
}

// A land session stopped this way twice is left with stage oom.
func TestRequestedStopTwiceLeavesOOM(t *testing.T) {
	w := requested(t, func(int) bool { return true })
	fixing(w, 4, "feat/demo")
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 4)
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageOOM {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(4) != 2 || len(w.forge.Merged) != 0 {
		t.Fatalf("sessions %d merged %v", w.launch.starts(4), w.forge.Merged)
	}
	if by := pressureBy(w, id, 4); len(by) != 2 {
		t.Fatalf("mem.pressure by %v", by)
	}
}

// lowMem is fakeMem with available memory below the 2 GB floor.
type lowMem struct{ fakeMem }

func (lowMem) Available() (int64, error) { return 1 << 30, nil }

// waitLauncher runs the fake launcher's sessions; with each it admits a package of another process, and the
// session ends once that process took a stop request for it.
type waitLauncher struct {
	in    *fakeLauncher
	other *queue.Queue
	clock core.Clock
	held  []core.SessionLease
	mu    sync.Mutex
	by    string
}

type waitSession struct {
	core.Session
	g *waitLauncher
	h *queue.Held
}

// Wait returns once the other process, watching its lease as an owner does, took a stop request for it.
func (s waitSession) Wait() core.SessionResult {
	select {
	case <-s.h.Stopped():
		s.g.mu.Lock()
		s.g.by = s.h.By()
		s.g.mu.Unlock()
	case <-time.After(5 * time.Second):
	}
	return s.Session.Wait()
}

func (g *waitLauncher) Start(ctx context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	s, err := g.in.Start(ctx, spec, emit)
	if err != nil {
		return nil, err
	}
	// The other process's package is admitted after this land's lease: it is the younger.
	l := &queue.Leaser{Q: g.other, Project: "other-app", RunMax: 1, Clock: g.clock}
	h, err := l.Acquire(ctx, "run-z", "1.1", core.KindPackage, core.ClassStack)
	if err != nil {
		return nil, err
	}
	g.held = append(g.held, h)
	held := h.(*queue.Held)
	held.Stopped() // the other process watches for stop requests on its lease
	return waitSession{Session: s, g: g, h: held}, nil
}

// Under pressure, a land's guard asks for a stop of the youngest session on the machine, here another
// process's package, and its own older session runs on.
func TestLandGuardAsksOtherOwner(t *testing.T) {
	w := newWorld(t)
	home, qclock := t.TempDir(), stillClock()
	open := func() *queue.Queue {
		q, err := queue.OpenOptions(home, config.Default().Memory, fakeMem{}, queue.Options{Clock: qclock})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { q.Close() })
		return q
	}
	mine, other := open(), open()
	w.realQueue = mine
	w.leaser = &queue.Leaser{Q: mine, Project: "example-app", RunMax: 3, Clock: w.clock}
	w.mem = lowMem{}
	w.cfg.Memory.Floor = 2 << 30
	g := &waitLauncher{other: other, clock: w.clock}
	w.launchWrap = func(in *fakeLauncher) core.Launcher { g.in = in; return g }
	t.Cleanup(func() {
		for _, h := range g.held {
			h.Release(0)
		}
	})
	fixing(w, 4, "feat/demo")
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	g.mu.Lock()
	by := g.by
	g.mu.Unlock()
	if by != id {
		t.Fatalf("the request was asked by %q, want the land %s", by, id)
	}
	if w.launch.starts(4) != 1 || len(pressureBy(w, id, 4)) != 0 {
		t.Fatalf("the land stopped its own session: %d starts, %v", w.launch.starts(4), pressureBy(w, id, 4))
	}
	if !strings.Contains(w.out.String(), "asked run-z to stop 1.1") {
		t.Fatalf("output:\n%s", w.out.String())
	}
}
