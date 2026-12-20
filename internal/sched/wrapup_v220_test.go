package sched

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// progLauncher is the fake launcher whose sessions report the progress the test sets, and count how often
// it was read, so that a test knows the wrap-up watch has looked.
type progLauncher struct {
	*fakeLauncher
	mu    sync.Mutex
	prog  core.Progress
	reads int
}

func (l *progLauncher) Start(ctx context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	s, err := l.fakeLauncher.Start(ctx, spec, emit)
	if err != nil {
		return nil, err
	}
	return &progSession{Session: s, l: l}, nil
}

func (l *progLauncher) set(p core.Progress) {
	l.mu.Lock()
	l.prog = p
	l.mu.Unlock()
}

func (l *progLauncher) specList() []core.SessionSpec {
	l.fakeLauncher.mu.Lock()
	defer l.fakeLauncher.mu.Unlock()
	return append([]core.SessionSpec(nil), l.fakeLauncher.specs...)
}

func (l *progLauncher) readCount() int { l.mu.Lock(); defer l.mu.Unlock(); return l.reads }

type progSession struct {
	core.Session
	l *progLauncher
}

func (s *progSession) Progress() core.Progress {
	s.l.mu.Lock()
	defer s.l.mu.Unlock()
	s.l.reads++
	return s.l.prog
}

// wrapWorld is a one-package world whose package has a turn budget of budgetTurns, under margin; its
// sessions wait for finish.
func wrapWorld(t *testing.T, budgetTurns int, margin float64) (*world, *progLauncher) {
	t.Helper()
	w := newWorld(t, "1.1")
	w.launc.gate = true
	pl := &progLauncher{fakeLauncher: w.launc}
	w.tune = func(d *Deps) {
		d.Launcher = pl
		d.Cfg.Run.TurnBudgetMargin = margin
	}
	old := estimateTurns
	estimateTurns = func(core.Package, *core.Plan, string, int, []budget.Sample) budget.Budget {
		return budget.Budget{Turns: budgetTurns, Source: budget.SourceColumn}
	}
	t.Cleanup(func() { estimateTurns = old })
	return w, pl
}

// looks advances the fake clock until the wrap-up watch has read the session's progress n more times.
func looks(t *testing.T, w *world, pl *progLauncher, n int) {
	t.Helper()
	want := pl.readCount() + n
	until(t, "the wrap-up watch", func() bool {
		if pl.readCount() >= want {
			return true
		}
		w.clock.Advance(wrapPoll)
		return false
	})
}

// last lets the package's running session end and the sessions after it (the integration) run ungated.
func last(w *world) {
	w.launc.mu.Lock()
	w.launc.gate = false
	w.launc.mu.Unlock()
	w.launc.finish("1.1")
}

// pkgSessions counts the sessions of package 1.1, without the integration's.
func pkgSessions(pl *progLauncher) int {
	n := 0
	for _, s := range pl.specList() {
		if pkgOf(s) == "1.1" {
			n++
		}
	}
	return n
}

// sessionStarted waits for the k-th session of the run.
func sessionStarted(t *testing.T, w *world, k int) {
	t.Helper()
	until(t, "session start", func() bool { return w.launc.started() >= k })
}

func wrapUps(t *testing.T, w *world) []core.PkgWrapUpData {
	t.Helper()
	var out []core.PkgWrapUpData
	for _, e := range eventsOf(t, w.store.only(t), core.EvPkgWrapUp) {
		var d core.PkgWrapUpData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

// TestWrapUpStopsAtBoundaryAndResumes: past budget × margin the session is not stopped in the middle of a
// turn, only at a boundary; it is resumed as the same session with the wrap-up prompt and the same timeouts,
// pkg.wrapup says the turns and the budget, and a second pass of the budget does nothing more.
func TestWrapUpStopsAtBoundaryAndResumes(t *testing.T) {
	w, pl := wrapWorld(t, 10, 1.5)
	o := w.opts()
	o.Timeout, o.IdleTimeout = 40*time.Minute, 10*time.Minute
	ch := w.start(o)
	sessionStarted(t, w, 1)

	pl.set(core.Progress{Turns: 15, Boundary: true}) // at budget × margin, not past it
	looks(t, w, pl, 3)
	pl.set(core.Progress{Turns: 20}) // past it, in the middle of a turn
	looks(t, w, pl, 3)
	if w.launc.stopped("1.1") || w.has(core.EvPkgWrapUp) {
		t.Fatal("stopped before a turn boundary or before passing the budget")
	}
	pl.set(core.Progress{Turns: 20, Boundary: true})
	until(t, "the wrap-up stop", func() bool {
		if w.launc.started() >= 2 {
			return true
		}
		w.clock.Advance(wrapPoll)
		return false
	})
	specs := pl.specList()
	first, again := specs[0], specs[1]
	if again.ResumeID == "" || again.ResumeID != first.SessionID || again.SessionID != "" || again.Prompt != budget.WrapUpPrompt {
		t.Fatalf("resume spec: resume %q session %q prompt %q (first %q)", again.ResumeID, again.SessionID, again.Prompt, first.SessionID)
	}
	if again.Timeout != first.Timeout || again.IdleTimeout != first.IdleTimeout {
		t.Errorf("timeouts %v/%v, first %v/%v", again.Timeout, again.IdleTimeout, first.Timeout, first.IdleTimeout)
	}
	if got := wrapUps(t, w); len(got) != 1 || got[0] != (core.PkgWrapUpData{Turns: 20, Budget: 10}) {
		t.Fatalf("pkg.wrapup %+v", got)
	}

	// The resumed session passes the budget again, at a boundary: nothing more happens.
	pl.set(core.Progress{Turns: 50, Boundary: true})
	w.clock.Advance(5 * wrapPoll)
	time.Sleep(20 * time.Millisecond)
	if w.launc.stopped("1.1") {
		t.Fatal("the resumed session was stopped a second time")
	}
	last(w)
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if n := pkgSessions(pl); n != 2 {
		t.Fatalf("%d sessions, want 2", n)
	}
	if got := wrapUps(t, w); len(got) != 1 {
		t.Fatalf("%d pkg.wrapup events", len(got))
	}
	if st, _ := w.store.only(t).State(); st.Pkg("1.1").Status != core.PkgDone {
		t.Fatalf("status %q: a wrap-up is not a failure", st.Pkg("1.1").Status)
	}
}

// TestWrapUpOffAtMarginZero: with run.turn_budget_margin 0 no session is ever stopped for its turns.
func TestWrapUpOffAtMarginZero(t *testing.T) {
	w, pl := wrapWorld(t, 10, 0)
	ch := w.start(w.opts())
	sessionStarted(t, w, 1)
	pl.set(core.Progress{Turns: 1000, Boundary: true})
	w.clock.Advance(10 * wrapPoll)
	time.Sleep(20 * time.Millisecond)
	if pl.readCount() != 0 || w.launc.stopped("1.1") {
		t.Fatalf("watched (%d reads) or stopped at margin 0", pl.readCount())
	}
	last(w)
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if n := pkgSessions(pl); n != 1 || w.has(core.EvPkgWrapUp) {
		t.Fatalf("%d sessions, wrap-up %v", n, w.has(core.EvPkgWrapUp))
	}
}

// TestRateLimitDuringWrapUpKeepsPrompt: a rate limit of the wrap-up session resumes it after the pause with
// the wrap-up prompt, not the rate-limit note, as the same session.
func TestRateLimitDuringWrapUpKeepsPrompt(t *testing.T) {
	w, pl := wrapWorld(t, 10, 1.5)
	reset := w.clock.Now().Add(20 * time.Minute)
	calls := 0
	w.launc.scripts["1.1"] = func(spec core.SessionSpec) core.SessionResult {
		calls++
		switch calls {
		case 1:
			return core.SessionResult{SessionID: spec.SessionID}
		case 2:
			return core.SessionResult{SessionID: spec.ResumeID, Exit: 1, RateLimited: true, ResetsAt: reset}
		}
		writeReport(spec, "STATUS: done")
		return core.SessionResult{SessionID: spec.ResumeID}
	}
	ch := w.start(w.opts())
	sessionStarted(t, w, 1)
	pl.set(core.Progress{Turns: 16, Boundary: true})
	until(t, "the wrap-up resume", func() bool {
		if w.launc.started() >= 2 {
			return true
		}
		w.clock.Advance(wrapPoll)
		return false
	})
	w.launc.finish("1.1") // the wrap-up session hits the rate limit
	until(t, "the resume after the limit", func() bool {
		if w.launc.started() >= 3 {
			return true
		}
		w.clock.Advance(time.Minute)
		return false
	})
	specs := pl.specList()
	first, third := specs[0], specs[2]
	if third.ResumeID != first.SessionID || third.Prompt != budget.WrapUpPrompt {
		t.Fatalf("resume after the limit: resume %q (first %q) prompt %q", third.ResumeID, first.SessionID, third.Prompt)
	}
	last(w)
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if got := wrapUps(t, w); len(got) != 1 {
		t.Fatalf("%d pkg.wrapup events", len(got))
	}
}

// TestWrapUpTurnsAddUpOverResumes: the turns of a session resumed after a rate limit add to those before it,
// and a package with no budget, or a nil watch, never wraps up.
func TestWrapUpTurnsAddUpOverResumes(t *testing.T) {
	wu := &wrapUp{b: budget.Budget{Turns: 10}, margin: 1.5}
	if _, stop, _ := wu.check(core.Progress{Turns: 12, Boundary: true}); stop {
		t.Fatal("stopped at 12 of 15")
	}
	if wu.ended() {
		t.Fatal("ended reports a wrap-up that did not happen")
	}
	if turns, stop, _ := wu.check(core.Progress{Turns: 4, Boundary: true}); !stop || turns != 16 {
		t.Fatalf("after the resume: turns %d stop %v, want 16 true", turns, stop)
	}
	if !wu.ended() || !wu.active() {
		t.Fatal("the wrap-up stop is not reported")
	}
	if _, stop, over := wu.check(core.Progress{Turns: 100, Boundary: true}); stop || !over {
		t.Fatal("a second wrap-up")
	}
	var none *wrapUp
	if none.ended() || none.active() || none.watcher(nil, nil, "1.1") != nil {
		t.Fatal("a nil watch did something")
	}
	r := &runner{d: Deps{}, plan: &core.Plan{}}
	r.d.Cfg.Run.TurnBudgetMargin = 1.5
	old := estimateTurns
	defer func() { estimateTurns = old }()
	estimateTurns = func(core.Package, *core.Plan, string, int, []budget.Sample) budget.Budget { return budget.Budget{} }
	if r.newWrapUp(core.Package{ID: "1.1"}, brief.Output{}) != nil {
		t.Fatal("a package with no budget is watched")
	}
}

// TestTurnBudgetOnPkgQueued: pkg.queued records the package's turn budget and its source, also with the
// wrap-up off (v2.20 SPEC B1); the integration's pkg.queued carries none.
func TestTurnBudgetOnPkgQueued(t *testing.T) {
	w, _ := wrapWorld(t, 25, 0)
	ch := w.start(w.opts())
	sessionStarted(t, w, 1)
	last(w)
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	var pkg, other int
	for _, e := range eventsOf(t, w.store.only(t), core.EvPkgQueued) {
		var d core.PkgQueuedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		switch {
		case e.Pkg == "1.1":
			if d.TurnBudget != 25 || d.TurnBudgetSource != budget.SourceColumn {
				t.Fatalf("pkg.queued of 1.1: budget %d source %q", d.TurnBudget, d.TurnBudgetSource)
			}
			pkg++
		case d.TurnBudget != 0:
			t.Fatalf("pkg.queued of %s carries a turn budget %d", e.Pkg, d.TurnBudget)
		default:
			other++
		}
	}
	if pkg != 1 || other == 0 {
		t.Fatalf("pkg.queued: %d of 1.1, %d others", pkg, other)
	}
}
