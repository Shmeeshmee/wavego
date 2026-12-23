package sched

import (
	"context"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// runTriage is triage.Run; tests replace it.
var runTriage = triage.Run

// triage runs the triage session of a run that just ended, when triage.Wanted says the way it ended gets
// one (v2.0 SPEC §4). It comes after run.finished and the summary, before the notification. A failed triage
// never fails the run.
func (r *runner) triage() {
	// A run a hold stopped waits for its owner, not for a diagnosis (v2.3 SPEC §3).
	if r.heldStop {
		return
	}
	st := r.state()
	if !triage.Wanted(&st, r.d.Cfg.Triage) {
		return
	}
	// The triage session cannot run in a memory-capped scope yet, so a run that requires a cap gets none.
	if r.o.RequireCap || r.mem().RequireCap {
		r.emit(core.NewEvent(core.EvWarning, core.WarningData{Text: "triage did not start: the run requires a memory cap and a triage session runs without one"}))
		return
	}
	ctx := r.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	// The triage session runs on the plan's default model and effort (v2.0 SPEC §8), else on the project's for
	// packages, else on the machine's (v2.30 SPEC S2).
	cfg := r.d.Cfg
	set := r.below(config.UsePackage)
	if r.plan != nil {
		set = r.plan.ResolveFrom("", set)
	}
	cfg.Run.Model, cfg.Run.Effort = set.Model, set.Effort
	// The session and its guard run in the run checkout (v2.11 SPEC R4); the main checkout is not looked at.
	d := triage.Deps{Cfg: cfg, Repo: r.workRepo(), Store: r.d.Store, Queue: r.d.Queue, Launcher: r.d.Launcher,
		Clock: r.d.Clock, Runner: r.d.Runner, Emit: func(e core.Event) { r.emit(e) }, Exec: r.d.TriageExec}
	// The result reaches the notification through the run's state (RunState.Triage), which notify reads.
	if _, err := runTriage(context.WithoutCancel(ctx), d, r.id); err != nil {
		r.log.Warn("triage failed", "err", err)
	}
}
