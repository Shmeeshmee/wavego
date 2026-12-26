package sched

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// PressureNote is the prompt that resumes a session the pressure guard stopped (v1.3 INTERFACES §4).
const PressureNote = "The session was stopped to free memory. Continue where you left off."

// NotifyFunc sends a notification; Deps.Notify replaces notify.Send in tests.
type NotifyFunc func(ctx context.Context, cfg config.Notify, r core.Runner, m notify.Message) []notify.Result

// The kinds of notification that are not a run's end status (v1.3 SPEC §5).
const (
	notifyPressure  = "pressure"
	notifyRateLimit = "rate_limit"
)

// reportFile is the run report the CLI writes when a run ends (report.FileName; report imports sched).
const reportFile = "RUN-REPORT.md"

// guard is what the pressure guard knows; under runner.mu.
type guard struct {
	hold     bool                   // a session was stopped: nothing starts until memory is above the reserve
	busy     bool                   // a stopped session has not ended yet: no second one is stopped
	last     time.Time              // the last stop: the next comes a sample period later at the soonest
	hits     map[core.PackageID]int // pressure stops per package (and integration) in this supervisor
	started  int                    // sessions started so far: the order that finds the youngest
	watching bool                   // watchStops runs (v2.1 SPEC §3)
}

// checkPressure is the pressure guard of v1.3 SPEC §3, run with every sample: when available memory is below
// memory.floor, the youngest session of this run is stopped and nothing starts until memory is back above
// the reserve.
func (r *runner) checkPressure() {
	r.startWatch()
	mem := r.mem()
	floor := mem.Floor
	if r.d.Mem == nil || floor <= 0 {
		return
	}
	avail, err := r.d.Mem.Available()
	if err != nil || avail >= floor {
		return
	}
	now := r.d.Clock.Now()
	r.mu.Lock()
	// One stop at a time, and the memory it frees gets a sample period to show before the next.
	if r.stopping || r.pg.busy || (!r.pg.last.IsZero() && now.Sub(r.pg.last) < samplePeriod) {
		r.mu.Unlock()
		return
	}
	if st, ok := queue.StopperOf(r.d.Queue); ok {
		r.pg.last = now
		r.mu.Unlock()
		r.machinePressure(st, avail, floor)
		return
	}
	var young *live
	for l := range r.sessions {
		if l.stopped || l.pressure {
			continue
		}
		if young == nil || l.seq > young.seq {
			young = l
		}
	}
	if young == nil {
		r.mu.Unlock()
		return
	}
	young.pressure = true
	r.pg.busy, r.pg.hold, r.pg.last = true, true, now
	r.mu.Unlock()
	r.stopPressured(young, avail, floor, "")
}

// stopPressured stops l, which the pressure guard chose: by names the run or land whose guard asked, "" for
// this run's own. l.pressure is set already.
func (r *runner) stopPressured(l *live, avail, floor int64, by string) {
	used := l.sm.current()
	r.emitData(core.EvMemPressure, l.n, l.pkg, core.MemPressureData{Available: avail, Floor: floor,
		StoppedPkg: l.pkg, StoppedBytes: used, By: by})
	reason := fmt.Sprintf("available memory %s is below the floor of %s; %s (%s) was stopped and goes back to the queue",
		gib(avail), gib(floor), l.pkg, gib(used))
	if by != "" {
		reason = fmt.Sprintf("%s asked to free memory; %s (%s) was stopped and goes back to the queue", by, l.pkg, gib(used))
	}
	r.say("memory pressure: %s; nothing starts until %s are available", reason, gib(r.mem().Reserve))
	l.s.Stop(termGrace)
	r.notify(notifyPressure, core.RunRunning, reason)
}

// machinePressure is the guard of v2.1 SPEC §3, when the queue keeps stop requests: it chooses an idle stack of
// containers, else the youngest session on the machine, of any run or land, and writes a stop request for it. One of this run's own is
// stopped at once; another's owner takes the request within its next poll. Nothing of this run starts until
// memory is back above the reserve.
func (r *runner) machinePressure(st queue.Stopper, avail, floor int64) {
	a, ok, err := queue.Pick(st, r.id)
	if err != nil || !ok {
		return
	}
	r.mu.Lock()
	r.pg.hold = true
	var own *live
	for l := range r.sessions {
		if leaseOf(l) == a.Lease {
			own = l
		}
	}
	r.mu.Unlock()
	if a.Kind == core.KindContainers { // an idle stack goes before any session (v2.34 SPEC C5)
		r.say("memory pressure: available memory %s is below the floor of %s; the idle containers of %s (%s) are stopped; "+
			"nothing starts until %s are available", gib(avail), gib(floor), a.Pkg, a.Run, gib(r.mem().Reserve))
		if a.Run == r.id {
			r.wakeStacks()
		}
		return
	}
	if own != nil {
		r.takeStop(st, own, "")
		return
	}
	what := fmt.Sprintf("%s, the youngest session on this machine", a.Pkg)
	if a.Kind == core.KindContainers {
		what = fmt.Sprintf("the idle containers of %s", a.Pkg)
	}
	r.say("memory pressure: available memory %s is below the floor of %s; asked %s to stop %s; "+
		"nothing starts until %s are available", gib(avail), gib(floor), a.Run, what, gib(r.mem().Reserve))
}

// takeStop takes the stop request on l's lease and stops l as the pressure guard does; by names the run or
// land that asked, "" for this run's own guard. A session that is stopping already is left as it is.
func (r *runner) takeStop(st queue.Stopper, l *live, by string) {
	_ = st.ClearStop(leaseOf(l))
	if by == r.id {
		by = ""
	}
	r.mu.Lock()
	if l.stopped || l.pressure || r.stopping {
		r.mu.Unlock()
		return
	}
	l.pressure = true
	r.pg.busy, r.pg.hold, r.pg.last = true, true, r.d.Clock.Now()
	r.mu.Unlock()
	var avail int64
	if r.d.Mem != nil {
		avail, _ = r.d.Mem.Available()
	}
	r.stopPressured(l, avail, r.mem().Floor, by)
}

// leaseOf is the queue's lease of l, "" when unknown.
func leaseOf(l *live) string {
	if l.sm == nil {
		return ""
	}
	return l.sm.sr.lease
}

// startWatch starts watchStops when the queue keeps stop requests, a session runs and no watch runs yet.
func (r *runner) startWatch() {
	st, ok := queue.StopperOf(r.d.Queue)
	if !ok {
		return
	}
	r.mu.Lock()
	start := !r.pg.watching && len(r.sessions) > 0
	if start {
		r.pg.watching = true
	}
	r.mu.Unlock()
	if start {
		go r.watchStops(st)
	}
}

// watchStops polls every admitPoll for the stop requests other guards wrote for this run's sessions (v2.1
// SPEC §3), and takes each. It ends when no session runs; the next sample starts it again.
func (r *runner) watchStops(st queue.Stopper) {
	for {
		<-r.d.Clock.After(admitPoll)
		r.mu.Lock()
		if len(r.sessions) == 0 {
			r.pg.watching = false
			r.mu.Unlock()
			return
		}
		var ls []*live
		for l := range r.sessions {
			if !l.stopped && !l.pressure && leaseOf(l) != "" {
				ls = append(ls, l)
			}
		}
		r.mu.Unlock()
		for _, l := range ls {
			if by, ok, err := st.StopRequested(leaseOf(l)); err == nil && ok {
				r.takeStop(st, l, by)
			}
		}
	}
}

// waitMemory waits, after the pressure guard stopped a session, until available memory is back above the
// reserve. false: the run drains, and the caller starts nothing.
func (r *runner) waitMemory() bool {
	for {
		r.mu.Lock()
		hold := r.pg.hold
		r.mu.Unlock()
		if !hold || r.d.Mem == nil {
			return !r.isDraining()
		}
		if avail, err := r.d.Mem.Available(); err == nil && avail >= r.mem().Reserve {
			r.mu.Lock()
			was := r.pg.hold
			r.pg.hold = false
			r.mu.Unlock()
			if was {
				r.say("memory is back above the reserve (%s available); sessions start again", gib(avail))
			}
			continue
		}
		select {
		case <-r.drainCh:
			return false
		case <-r.d.Clock.After(admitPoll):
		}
	}
}

// pressured counts a pressure stop of pkg in batch n and returns how often the guard stopped it in this run:
// the supervisor's own count, or the run's events' when those say more (a resumed run).
func (r *runner) pressured(n int, pkg core.PackageID) int {
	r.mu.Lock()
	if r.pg.hits == nil {
		r.pg.hits = map[core.PackageID]int{}
	}
	r.pg.hits[pkg]++
	k := r.pg.hits[pkg]
	r.mu.Unlock()
	if core.IntegrationBatch(pkg) == 0 {
		st := r.state()
		if p := pkgIn(&st, n, pkg); p != nil && p.Pressure > k {
			k = p.Pressure
		}
	}
	return k
}

// pressureEnd reports whether a session ended because the pressure guard stopped it.
func pressureEnd(end sessionEnd) bool { return end.pressure && !end.stopped && end.startErr == "" }

// checkBudget drains the run when its cost has reached its budget (v1.3 SPEC §7); called whenever a
// session ends.
func (r *runner) checkBudget() {
	budget := r.runBudget()
	if budget <= 0 {
		return
	}
	cost := r.state().Usage().CostUSD
	if cost < budget {
		return
	}
	r.mu.Lock()
	if r.budgetStop != "" {
		r.mu.Unlock()
		return
	}
	r.budgetStop = fmt.Sprintf("the run's cost $%.2f reached its budget of $%.2f; continue it with `wavego resume %s --budget <dollars>` "+
		"and a budget above $%.2f", cost, budget, r.id, cost)
	r.mu.Unlock()
	r.drain("budget")
}

// budgetReason returns why the budget stopped the run, or "".
func (r *runner) budgetReason() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.budgetStop
}

// chooseBudget is the run's budget: --budget, then the plan's "# budget:", then run.budget (v1.3 SPEC §7).
func chooseBudget(o Options, p *core.Plan, cfg config.Config) float64 {
	switch {
	case o.Budget > 0:
		return o.Budget
	case p != nil && p.Budget > 0:
		return p.Budget
	}
	return max(cfg.Run.Budget, 0)
}

// notify sends a notification of kind after its event and records what happened in notify.sent events and
// the supervisor's log. A failed notification never fails the run.
func (r *runner) notify(kind, status, reason string) {
	st := r.state()
	done, total := 0, 0
	for _, b := range r.batches {
		for _, id := range b {
			total++
			if p := st.Pkg(id); p != nil && p.Status == core.PkgDone {
				done++
			}
		}
	}
	planDir := ""
	if r.plan != nil {
		planDir = r.plan.Dir
	}
	m := notify.Message{Kind: kind, RunID: r.id, Project: r.project, Plan: planDir, Status: status, Reason: reason,
		ReportPath: filepath.Join(r.run.Dir(), reportFile), Done: done, Total: total, Cost: st.Usage().CostUSD,
		Triage: st.Triage}
	if !r.started.IsZero() {
		m.Duration = r.d.Clock.Since(r.started)
	}
	ctx := r.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	sendNotify(context.WithoutCancel(ctx), r.d, m, r.emit, r.log.Warn)
}

// sendNotify calls Deps.Notify (notify.Send when nil) and emits one notify.sent per result.
func sendNotify(ctx context.Context, d Deps, m notify.Message, emit func(core.Event), warn func(string, ...any)) {
	send := d.Notify
	if send == nil {
		send = notify.Send
	}
	for _, res := range send(ctx, d.Cfg.Notify, d.Runner, m) {
		emit(core.NewEvent(core.EvNotifySent, core.NotifySentData{Kind: res.Kind, OK: res.OK}))
		if !res.OK {
			warn("a notification failed", "kind", res.Kind, "notification", m.Kind, "detail", res.Detail)
		}
	}
}

// gib prints bytes as GiB with one decimal.
func gib(b int64) string { return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30)) }
