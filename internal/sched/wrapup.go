package sched

import (
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// wrapPoll is how often a package session's turns are compared with its turn budget (v2.20 SPEC B2).
var wrapPoll = time.Second

// estimateTurns gives a package its turn budget; tests replace it.
var estimateTurns = budget.Estimate

// turnSamples is the history the turn estimate learns from: the earlier packages of the run's project, read
// as the dry run reads them, so that the run's budget equals the dry-run estimate.
var turnSamples = func(r *runner) []budget.Sample {
	s, _ := budget.ReadHistory(r.d.Cfg.Home)
	return s
}

// turnBudget is the turn budget of package pk with brief out, the same estimate the dry run prints.
func (r *runner) turnBudget(pk core.Package, out brief.Output) budget.Budget {
	return estimateTurns(pk, r.plan, r.historyProject(r.project), max(out.BytesWithInlined, out.Bytes), turnSamples(r))
}

// wrapUp watches the sessions of one package for its turn budget (v2.20 SPEC B2): once their main-thread
// turns pass budget × run.turn_budget_margin, the running session is stopped at a turn boundary and resumed
// with budget.WrapUpPrompt. It happens once per package. A nil *wrapUp watches nothing.
type wrapUp struct {
	b      budget.Budget
	margin float64

	mu      sync.Mutex
	base    int  // the turns of the package's sessions that ended
	live    int  // the turns of the running session so far
	asked   bool // the wrap-up happened: a second pass of the budget does nothing
	stopped bool // the running session was stopped by the wrap-up
}

// newWrapUp is the wrap-up watch of package pk with brief out; nil when run.turn_budget_margin is 0 or the
// package has no turn budget.
func (r *runner) newWrapUp(pk core.Package, out brief.Output) *wrapUp {
	return r.wrapUpWith(func() budget.Budget { return r.turnBudget(pk, out) })
}

// wrapUpWith is newWrapUp with the budget given by b, called only when run.turn_budget_margin is set.
func (r *runner) wrapUpWith(b func() budget.Budget) *wrapUp {
	r.cfgMu.Lock()
	margin := r.d.Cfg.Run.TurnBudgetMargin
	r.cfgMu.Unlock()
	if margin <= 0 {
		return nil
	}
	tb := b()
	if tb.Turns <= 0 {
		return nil
	}
	return &wrapUp{b: tb, margin: margin}
}

// watcher returns the function startSession runs beside a session of the package, or nil for no watch.
func (w *wrapUp) watcher(r *runner, ev evFn, id core.PackageID) func(core.Session, <-chan struct{}) {
	if w == nil {
		return nil
	}
	return func(s core.Session, done <-chan struct{}) { w.watch(r, ev, id, s, done) }
}

// watch compares the session's turns with the budget every wrapPoll until done is closed. Past the budget,
// it stops the session at the next turn boundary, with the normal stop grace, and emits pkg.wrapup.
func (w *wrapUp) watch(r *runner, ev evFn, id core.PackageID, s core.Session, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case <-r.d.Clock.After(wrapPoll):
		}
		p, ok := session.ProgressOf(s)
		if !ok {
			return
		}
		turns, stop, over := w.check(p)
		if over {
			return
		}
		if !stop {
			continue
		}
		s.Stop(termGrace)
		ev(core.EvPkgWrapUp, core.PkgWrapUpData{Turns: turns, Budget: w.b.Turns})
		r.say("%s: past its turn budget (%d turns, budget %d); stopped at the end of a turn to wrap up", id, turns, w.b.Turns)
		return
	}
}

// check takes the session's progress and says whether to stop it now; over is true once the wrap-up has
// happened and nothing is left to watch.
func (w *wrapUp) check(p core.Progress) (turns int, stop, over bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.asked {
		return 0, false, true
	}
	w.live = max(w.live, p.Turns)
	turns = w.base + w.live
	if !budget.Over(turns, w.b, w.margin) || !p.Boundary {
		return turns, false, false
	}
	w.asked, w.stopped = true, true
	return turns, true, false
}

// ended is called when a session of the package ended; it reports whether the wrap-up stopped it.
func (w *wrapUp) ended() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.base += w.live
	w.live = 0
	stopped := w.stopped
	w.stopped = false
	return stopped
}

// active reports whether the package was asked to wrap up: every resume after that keeps the wrap-up prompt.
func (w *wrapUp) active() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.asked
}

// wrapEnd reports whether a session ended because the wrap-up stopped it, and not also by a rate limit, the
// pressure guard or the second interrupt, which keep their own handling.
func wrapEnd(end sessionEnd, wrapped bool) bool {
	return wrapped && !end.stopped && !end.pressure && end.startErr == ""
}
