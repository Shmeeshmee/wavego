package sched

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// runner is one run being supervised.
type runner struct {
	d       Deps
	o       Options
	ctx     context.Context
	run     core.Run
	id      string
	project string
	root    string // the main checkout: identity, store keys, repository plan folders
	work    string // the run checkout: integration, purge commit, triage, chains, resume, rollback
	feature string
	plan    *core.Plan
	src     core.PlanSource // where the plan is read from: its folder, or the run folder's copy of a stored plan
	batches [][]core.PackageID
	max     int
	pr      core.PRMode
	notes   []string // warnings found before the run existed, emitted after run.started
	// prepared is the line of the branch made for a stored plan (prepare.Result.Line), said after run.started.
	prepared string
	// co is the run checkout this start placed (v2.11 SPEC R1), written as run.checkout after run.started,
	// and coLine the first line that says where the run works; nil and "" for a run that did not place one.
	co     *core.RunCheckoutData
	coLine string
	log    *slog.Logger

	// The purge of a finished run: the plan folder's commit and archive, and the warnings so far.
	planCommit, planArchive string
	purgeWarn               []string

	emitMu sync.Mutex
	copyMu sync.Mutex // one copy of a session's check events at a time
	stk    *stacks    // the containers of this run's sessions (v2.34, stacks.go)
	shr    sharedRun  // the services its packages share (v2.35, shared.go)

	mu       sync.Mutex
	draining bool
	stopping bool
	drainCh  chan struct{}
	stopCh   chan struct{}
	sessions map[*live]struct{}
	lim      limits // rate limits; under mu
	pg       guard  // the pressure guard; under mu

	budget     float64   // dollars the run may spend; 0: no cap
	budgetStop string    // set when the budget was reached: why the run ends stopped; under mu
	started    time.Time // when this supervisor started the run's loop
	// The warnings given once per run; under mu.
	warnedUncapped, warnedNoPeak bool

	// Live settings (v1.5 SPEC §7). cfgMu guards d.Cfg.Memory, d.Cfg.Run's live values, max, budget and the
	// slots; setMu serializes the reloads of the config file.
	cfgMu                 sync.Mutex
	setMu                 sync.Mutex
	cfgPath               string
	cfgStamp              fileStamp
	maxGiven, budgetGiven bool          // --max, --budget: the config file does not replace them
	slots                 int           // sessions of this run holding a slot of max
	slotWake              chan struct{} // closed when a slot is freed or max changes

	// unhold are the holds a resume releases (v2.3 SPEC §3), written as pkg.unheld after run.started;
	// heldStop is set when a hold stopped the run, which then gets no triage.
	unhold   []core.PackageID
	heldStop bool

	// The packages in question and those continued with their answer (v2.12 SPEC Q2, Q3); askMu guards ask,
	// pollMu serializes the looks for answer files.
	askMu  sync.Mutex
	pollMu sync.Mutex
	ask    *asks

	gr graphShared // what a graph run shares (v2.33, graph.go)
}

// live is a running session the runner may have to stop.
type live struct {
	s        core.Session
	stopped  bool // stopped by the second interrupt
	pressure bool // stopped by the pressure guard
	seq      int  // start order in this supervisor
	n        int
	pkg      core.PackageID
	sm       *sampler
}

// mode says what a package of a resumed batch needs.
type mode struct {
	skip     bool   // done already
	finalize bool   // finished but not finalized: finalize it, no session
	resumeID string // resume this session
	reason   string // why it is resumed
	// cont is set for a left package whose branch has commits beyond the base: a new session continues it
	// with the "Continue from here" section (v2.5 SPEC §3).
	cont *brief.ContinueInfo
	// answer is set for a package continued with the owner's answer: its session resumeID is resumed with
	// answer as the prompt (v2.12 SPEC Q3).
	answer string
	// question is set for a package in question when the batch starts: no session starts; it waits for its
	// answer, which continues it (v2.12 SPEC Q5).
	question bool
	// queued, when set, is told once the package's request is in the machine's queue (graph runs).
	queued *graphQueued
}

// resumePlan is what Resume found for the first unfinished batch.
type resumePlan struct {
	first         int
	modes         map[core.PackageID]mode
	baseHead      string
	integrateOnly bool

	// Of a graph run (v2.33): the packages in the feature branch, those done but not merged in the order they
	// ended, and the integration notes no join session applied yet.
	merged    map[core.PackageID]bool
	toMerge   []core.PackageID
	openNotes []string
}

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
	if d.Purge == nil {
		d.Purge = purgePkg{}
	}
	if d.Checkpoint == nil {
		d.Checkpoint = gitx.Checkpoint
	}
	return d
}

func newRunner(d Deps, o Options) *runner {
	root := d.Repo.Root()
	return &runner{d: d, o: o, root: root, work: root, drainCh: make(chan struct{}), stopCh: make(chan struct{}),
		stk: newStacks(), sessions: map[*live]struct{}{}, slotWake: make(chan struct{}), log: slog.New(slog.NewJSONHandler(io.Discard, nil))}
}

// workRepo is the repository at the run checkout: the git work of the run happens there.
func (r *runner) workRepo() core.Repo { return r.d.Repo.At(r.work) }

// prepare loads the plan, chooses the batches and, with checks, tests every precondition of SPEC §5.1 and
// makes or finds the run checkout (v2.11 SPEC R1, R2). The main checkout has no precondition: any branch, a
// detached HEAD, uncommitted or untracked files.
func prepare(d Deps, o Options, checks bool) (*runner, error) {
	d = withDefaults(d)
	r := newRunner(d, o)
	r.src = o.Source
	if r.src == nil {
		r.src = plan.RepoDir(r.root, relTo(r.root, o.PlanDir))
	}
	p, err := plan.Load(r.src)
	if err != nil {
		return nil, core.UsageErr(err)
	}
	r.plan = p
	withBase(p, o)
	if err := r.choose(o, true); err != nil {
		return nil, err
	}
	r.budget, r.budgetGiven = chooseBudget(o, p, d.Cfg), o.Budget > 0
	r.feature = "feat/" + p.Prefix
	if !checks {
		r.findCheckout()
		return r, nil
	}
	if err := checkBaseFrom(d, o); err != nil {
		return nil, err
	}
	if err := r.checkServiceNames(); err != nil {
		return nil, err
	}
	if err := r.checkActive(); err != nil {
		return nil, err
	}
	from := cutFrom(o, p.Base)
	if r.d.Repo.BranchExists(r.feature) {
		from = r.feature
	}
	if err := r.checkRemote(from); err != nil {
		return nil, err
	}
	if err := r.placeCheckout(); err != nil {
		return nil, err
	}
	return r, nil
}

// checkRemote refuses a run that pushes when the remote has the feature branch with commits none of tips has
// (v2.32 SPEC S7); a remote that cannot be read is a note.
func (r *runner) checkRemote(tips ...string) error {
	if !r.pushing() {
		return nil
	}
	warning, err := gitx.CheckRemoteBranch(r.d.Repo, r.feature, tips...)
	if err != nil {
		return core.UsageErr(err)
	}
	if warning != "" {
		r.notes = append(r.notes, warning)
	}
	return nil
}

// findCheckout sets the run checkout of a run whose start placed it already (the detached supervisor): the
// folder where the feature branch is checked out, else the run checkout's path.
func (r *runner) findCheckout() {
	if at, err := r.d.Repo.CheckedOutAt(r.feature); err == nil && at != "" {
		r.work = at
		return
	}
	r.work = r.d.Repo.RunCheckoutPath(r.plan.Prefix)
}

// placeCheckout chooses the folder the run works in (v2.11 SPEC R1) and, unless this is a dry run, makes it:
//   - the feature branch checked out in the main checkout, clean: the main checkout, shared, as before v2.11;
//   - checked out in the main checkout with changes, or in a worktree that is not the run checkout: refused,
//     naming the folder;
//   - else the run checkout ../<repo>-<prefix>-run, made (with the branch, from the plan's base, when the
//     branch does not exist) or reused.
//
// Every refusal comes before anything changes. A repository plan must be committed on its feature branch, so
// a missing branch refuses it (--prepare makes the branch first).
func (r *runner) placeCheckout() error {
	feature := r.feature
	ready := func(exists bool) error {
		if !exists && !r.stored() && !r.o.DryRun {
			return fmt.Errorf("the branch %s does not exist; commit the plan %s on it, or start with --prepare", feature, r.plan.Dir)
		}
		return nil
	}
	from := cutFrom(r.o, r.plan.Base)
	pl, err := placeRun(r.d, r.plan.Prefix, feature, from, false, r.o.DryRun, "start", ready)
	if err != nil {
		return core.UsageErr(err)
	}
	r.work = pl.path
	r.co = &core.RunCheckoutData{Path: pl.path, Created: pl.created, Shared: pl.shared}
	if r.stored() {
		r.prepared = r.storedLine(!pl.exists)
	}
	switch {
	case pl.shared:
		r.coLine = sharedLine(feature)
	case r.o.DryRun && !pl.exists:
		r.coLine = fmt.Sprintf("the run would make %s from %s and work in a new run checkout %s", feature, from, pl.path)
	case r.o.DryRun && pl.created:
		r.coLine = fmt.Sprintf("the run would work in a new run checkout %s on %s", pl.path, feature)
	case r.o.DryRun:
		r.coLine = fmt.Sprintf("the run would work in its run checkout %s on %s", pl.path, feature)
	case pl.created:
		r.coLine = fmt.Sprintf("the run works in its run checkout %s on %s (made now); your folder is not touched", pl.path, feature)
	default:
		r.coLine = fmt.Sprintf("the run works in its run checkout %s on %s; your folder is not touched", pl.path, feature)
	}
	return nil
}

// storedLine is the line of a stored plan's branch, said after run.started: made from the plan's base, or
// there already. A dry run says what it would do.
func (r *runner) storedLine(made bool) string {
	head := "prepare: "
	if r.o.DryRun {
		head = "prepare (dry run): "
	}
	what := "on " + r.feature
	if made {
		what = fmt.Sprintf("created %s from %s", r.feature, cutFrom(r.o, r.plan.Base))
	}
	return head + what + "; the plan is kept outside the repository, so nothing is committed"
}

// shared reports whether the run works in the main checkout.
func (r *runner) shared() bool { return r.work == "" || samePath(r.work, r.root) }

// checkServiceNames refuses a run (and its dry run) that names a service the repository's compose file does
// not have; without a compose file the names are taken as given (v1.4 SPEC §8).
func (r *runner) checkServiceNames() error {
	if _, set := plan.IntegrationServices(r.plan); !set || r.d.Docker == nil {
		return nil
	}
	// The compose file is the feature branch's: the run checkout's when it exists already (v2.11 SPEC R4).
	dir := r.root
	if p := r.d.Repo.RunCheckoutPath(r.plan.Prefix); r.d.Repo.IsWorktree(p) {
		dir = p
	}
	known, err := r.d.Docker.ComposeServices(dir)
	if err != nil {
		r.notes = append(r.notes, fmt.Sprintf("the compose file could not be read (%v); the plan's service names are taken as given", err))
		return nil
	}
	var ids []core.PackageID
	for _, b := range r.batches {
		ids = append(ids, b...)
	}
	if err := plan.CheckServices(r.root, r.plan, known, ids); err != nil {
		return core.UsageErr(err)
	}
	return nil
}

// choose sets the run's batches, its max and its PR mode from the options, the plan and the config. With
// sections, every package must also have its section in IMPLEMENTATION_PLAN.md.
func (r *runner) choose(o Options, sections bool) error {
	p := r.plan
	r.batches = o.Batches
	if o.All {
		r.batches = planBatches(p)
	}
	if p.Graph && len(r.batches) > 1 { // --then: a graph plan has one batch
		r.batches = [][]core.PackageID{slices.Concat(r.batches...)}
	}
	if len(r.batches) == 0 {
		return core.UsageErr(fmt.Errorf("the run has no packages; give --all or name packages of %s", p.Dir))
	}
	if sections {
		if err := r.checkPackages(r.batches); err != nil {
			return err
		}
	} else {
		for _, b := range r.batches {
			for _, id := range b {
				if _, ok := p.Package(id); !ok {
					return core.UsageErr(fmt.Errorf("package %s is not in %s/RUN.tsv; add a row or fix the name", id, p.Dir))
				}
			}
		}
	}
	if err := plan.CheckSubset(p, slices.Concat(r.batches...)); err != nil {
		return core.UsageErr(err)
	}
	r.max, r.maxGiven = o.Max, o.Max > 0
	if r.max <= 0 {
		r.max = r.d.Cfg.Run.Max
	}
	if r.max <= 0 {
		r.max = 3
	}
	r.pr = o.PR
	if r.pr == core.PRDefault {
		r.pr = p.PR
	}
	if r.pr == core.PRDefault {
		r.pr = core.PRNone
	}
	if p.Graph && r.pr == core.PRBatch {
		return core.UsageErr(errors.New("--pr batch does not work with a plan that has an after column: such a plan has " +
			"no batches; use --pr plan or --pr none"))
	}
	return nil
}

// checkActive refuses a run while another run of the same prefix is active or, without --replace, did not
// finish; a replaced run is noted.
func (r *runner) checkActive() error {
	d, o, p := r.d, r.o, r.plan
	if run, ok, err := d.Store.Active(r.root, p.Prefix); err != nil {
		r.notes = append(r.notes, fmt.Sprintf("the active run of %s could not be read: %v", p.Prefix, err))
	} else if ok {
		if on, pid := runAlive(run); on {
			// Even --replace never replaces a run whose supervisor still runs: two supervisors would share worktrees.
			return core.UsageErr(fmt.Errorf("run %s of %s is still active (pid %d); follow it with `wavego status %s`, "+
				"stop it with `wavego stop %s`, then continue it with `wavego resume %s` (or start over with `wavego run %s --replace`)",
				run.ID(), p.Prefix, pid, run.ID(), run.ID(), o.PlanDir, o.PlanDir))
		}
		if st, err := run.State(); err == nil && st.Status != core.RunFinished && st.Status != core.RunCancelled {
			if !o.Replace {
				return core.UsageErr(fmt.Errorf("run %s of %s did not finish (%s); continue it with `wavego resume %s`, "+
					"or give --replace to start a new run that replaces it", run.ID(), p.Prefix, st.Status, o.PlanDir))
			}
			r.notes = append(r.notes, fmt.Sprintf("run %s of %s did not finish (%s); --replace: this run replaces it, reusing its worktrees", run.ID(), p.Prefix, st.Status))
		}
	}
	return nil
}

// planBatches returns the plan's batches, or one batch of every package when it has no "# batch:" line.
func planBatches(p *core.Plan) [][]core.PackageID {
	if len(p.Batches) > 0 {
		return p.Batches
	}
	var all []core.PackageID
	for _, pk := range p.Packages {
		all = append(all, pk.ID)
	}
	if len(all) == 0 {
		return nil
	}
	return [][]core.PackageID{all}
}

// checkPackages tests that every package is in RUN.tsv once and has a section in the plan.
func (r *runner) checkPackages(batches [][]core.PackageID) error {
	src := r.planSource()
	impl, err := src.ReadFile("IMPLEMENTATION_PLAN.md")
	if err != nil {
		return core.UsageErr(fmt.Errorf("read the plan: %w; every plan folder needs IMPLEMENTATION_PLAN.md", err))
	}
	seen := map[core.PackageID]bool{}
	for _, b := range batches {
		for _, id := range b {
			if seen[id] {
				return core.UsageErr(fmt.Errorf("package %s is named twice; name each package once", id))
			}
			seen[id] = true
			if _, ok := r.plan.Package(id); !ok {
				return core.UsageErr(fmt.Errorf("package %s is not in %s/RUN.tsv; add a row or fix the name", id, r.plan.Dir))
			}
			if s, err := plan.Section(impl, id); err != nil || strings.TrimSpace(s) == "" {
				return core.UsageErr(fmt.Errorf("package %s has no section in %s/IMPLEMENTATION_PLAN.md; add a heading that starts with %q", id, r.plan.Dir, string(id)+" "))
			}
		}
	}
	// Every plan may leave INTEGRATE.md out: the integration then runs with the built-in prompt (v2.0 SPEC §2).
	return nil
}

// short lists at most five names.
func short(names []string) string {
	if len(names) > 5 {
		return strings.Join(names[:5], ", ") + fmt.Sprintf(" and %d more", len(names)-5)
	}
	return strings.Join(names, ", ")
}

// create makes the run in the store and marks it active.
func (r *runner) create() error {
	opts := encodeOptions(r.o, r.max, r.pr, r.budgetGiven)
	if r.stored() {
		opts[optPlanKind], opts[optPlanName] = core.PlanStore, r.src.Name()
	}
	run, err := r.d.Store.CreateRun(core.RunMeta{Repo: r.root, PlanDir: r.plan.Dir, Prefix: r.plan.Prefix,
		Feature: r.feature, Plan: r.plan, Options: opts, PlanKind: r.src.Kind(), PlanName: r.src.Name()})
	if err != nil {
		return err
	}
	r.run, r.id, r.project = run, run.ID(), projectOf(run.Dir())
	// A run that waits with --after copies its plan when it starts, from the branch it then is on.
	if r.o.After == "" {
		if err := r.copyPlan(); err != nil {
			return err
		}
	}
	if err := r.d.Store.SetActive(r.root, r.plan.Prefix, r.id); err != nil {
		return err
	}
	return nil
}

// copyPlan copies the plan into the run folder; a stored plan is read from that copy from then on (v1.9
// SPEC §4). A repository plan stays read from its folder, so a failed copy is only a warning for it.
func (r *runner) copyPlan() error {
	if err := snapshot(r.src, r.run.Dir()); err != nil {
		if r.stored() {
			return fmt.Errorf("copy the plan into the run folder %s: %w; check its permissions, then start again", r.run.Dir(), err)
		}
		r.notes = append(r.notes, fmt.Sprintf("the plan folder could not be copied into the run folder: %v", err))
	}
	if r.stored() {
		r.src = frozenSource(r.run.Dir(), r.src.Name())
	}
	return nil
}

// emit sets nothing but order: it writes e to the run's events. A failed write is logged.
func (r *runner) emit(e core.Event) {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	if err := r.run.Emit(e); err != nil {
		r.log.Error("write an event failed", "type", e.Type, "err", err)
		fmt.Fprintf(r.d.Out, "warning: writing the %s event failed: %v\n", e.Type, err)
	}
}

func (r *runner) emitData(typ string, batch int, pkg core.PackageID, data any) {
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	r.emit(e)
}

func (r *runner) warn(batch int, pkg core.PackageID, text string) {
	r.emitData(core.EvWarning, batch, pkg, core.WarningData{Text: text})
	r.say("warning: %s", text)
}

// say prints one line to the terminal and to supervisor.log.
func (r *runner) say(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	fmt.Fprintln(r.d.Out, msg)
	r.log.Info(msg)
}

func (r *runner) state() core.RunState {
	st, err := r.run.State()
	if err != nil {
		r.log.Error("read the run state failed", "err", err)
	}
	return st
}

func (r *runner) isDraining() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.draining
}

func (r *runner) isStopping() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopping
}

// drain is the first interrupt: no new session or integration starts; running sessions finish.
func (r *runner) drain(by string) {
	r.mu.Lock()
	if r.draining {
		r.mu.Unlock()
		return
	}
	r.draining = true
	close(r.drainCh)
	r.mu.Unlock()
	r.emitData(core.EvRunDraining, 0, "", core.ByData{By: by})
	if by == "budget" {
		r.say("draining: %s; no new session or integration starts; running sessions finish", r.budgetReason())
		return
	}
	r.say("draining: no new session starts; running sessions finish. Interrupt again (or `wavego stop --now %s`) to stop them now.", r.id)
}

// stopNow is the second interrupt: every session of the run gets SIGTERM, then SIGKILL.
func (r *runner) stopNow(by string) {
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return
	}
	if !r.draining {
		r.draining = true
		close(r.drainCh)
	}
	r.stopping = true
	close(r.stopCh)
	var ls []*live
	for l := range r.sessions {
		l.stopped = true
		ls = append(ls, l)
	}
	r.mu.Unlock()
	r.emitData(core.EvRunStopping, 0, "", core.ByData{By: by})
	r.say("stopping: the sessions of run %s get SIGTERM now", r.id)
	for _, l := range ls {
		l.s.Stop(termGrace)
	}
}

// register adds a started session; one started while stopping is stopped at once.
func (r *runner) register(s core.Session, n int, pkg core.PackageID, sm *sampler) *live {
	l := &live{s: s, n: n, pkg: pkg, sm: sm}
	r.mu.Lock()
	r.pg.started++
	l.seq = r.pg.started
	r.sessions[l] = struct{}{}
	stop := r.stopping
	if stop {
		l.stopped = true
	}
	r.mu.Unlock()
	if stop {
		s.Stop(termGrace)
	}
	return l
}

// unregister removes a session that ended and returns whether the second interrupt or the pressure guard
// stopped it.
func (r *runner) unregister(l *live) (stopped, pressure bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.sessions, l)
	if l.pressure {
		r.pg.busy = false
	}
	return l.stopped, l.pressure && !l.stopped
}

// watch turns interrupts into drain and stop until done is closed.
func (r *runner) watch(ctx context.Context, done <-chan struct{}) {
	in := r.d.Interrupts
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			r.stopNow("signal")
			return
		case i, ok := <-in:
			if !ok {
				in = nil
				continue
			}
			by := i.By
			if by == "" {
				by = "signal"
			}
			if i.Now || r.isDraining() {
				r.stopNow(by)
			} else {
				r.drain(by)
			}
		}
	}
}

// openLog points the runner's log at supervisor.log in the run folder.
func (r *runner) openLog() func() {
	f, err := os.OpenFile(filepath.Join(r.run.Dir(), "supervisor.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return func() {}
	}
	r.log = slog.New(slog.NewJSONHandler(f, nil)).With("run", r.id)
	return func() { _ = f.Close() }
}

// loop runs the batches from first on, or the one graph of a graph plan; rp is set for a resume.
func (r *runner) loop(ctx context.Context, first int, rp *resumePlan) error {
	r.ctx = ctx
	r.watchSettings()
	defer r.openLog()()
	done := make(chan struct{})
	defer close(done)
	go r.watch(ctx, done)

	argv := os.Args
	r.started = r.d.Clock.Now()
	r.emitData(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.id, Project: r.project, Repo: r.root,
		Plan: r.plan.Dir, Prefix: r.plan.Prefix, Feature: r.feature, PR: r.pr, Max: r.max, PID: os.Getpid(),
		Argv: argv, Batches: r.batches, Budget: r.budget, Graph: r.graphAfter()})
	if r.co != nil {
		r.emitData(core.EvRunCheckout, 0, "", *r.co)
		if r.coLine != "" {
			r.say("%s", r.coLine)
		}
	}
	switch {
	case r.plan.Graph && rp != nil:
		r.say("resuming run %s", r.id)
	case r.plan.Graph:
		r.say("run %s: %s, each started when what it waits on is merged, at most %d session(s) at once",
			r.id, countPackages(len(slices.Concat(r.batches...))), r.max)
	case rp != nil:
		r.say("resuming run %s at batch %d", r.id, rp.first)
	default:
		r.say("run %s: %d batch(es), at most %d session(s) at once", r.id, len(r.batches), r.max)
	}
	if r.budget > 0 {
		r.say("budget: $%.2f; the run drains when its cost reaches it", r.budget)
	}
	if r.prepared != "" && rp == nil {
		r.say("%s", r.prepared)
	}
	for _, n := range r.notes {
		r.warn(0, "", n)
	}
	r.emitUnheld()
	if _, err := r.d.Store.GC(r.d.Clock.Now(), false); err != nil {
		r.log.Warn("gc failed", "err", err)
	}
	r.stopIdleContainers()
	if rp != nil {
		r.resumeStacks()
	}
	r.startShared()
	r.startStacks()

	if rp != nil {
		if stop := r.publishLeft(first); stop != "" {
			return r.finish(core.RunStopped, stop)
		}
	}
	for n := first; n <= len(r.batches); n++ {
		var m *resumePlan
		if rp != nil && n == rp.first {
			m = rp
		}
		runOne := r.runBatch
		if r.plan.Graph {
			runOne = func(_ int, m *resumePlan) (string, string) { return r.runGraph(m) }
		}
		status, reason := runOne(n, m)
		if status != "" {
			return r.finish(status, reason)
		}
		if n < len(r.batches) && r.isDraining() {
			return r.finish(core.RunInterrupted, fmt.Sprintf("drained after batch %d", n))
		}
	}
	if stop := r.complete(); stop != "" {
		return r.finish(core.RunStopped, stop)
	}
	return r.finish(core.RunFinished, "")
}

// complete ends a run whose batches are all integrated (SPEC §7): the plan folder is archived and removed,
// then the final push and pull request, then the purge after the run and purge.done; run.finished follows. A
// push that failed ends it there: the plan folder is put back for the resume, and stop is why the run stops
// (v2.32 SPEC S7).
func (r *runner) complete() (stop string) {
	r.purgePlan()
	// A resume that found every batch integrated publishes the last batch here too: it never was.
	if last := len(r.batches); last > 0 {
		if stop := r.publishBatch(last); stop != "" {
			r.restorePlan()
			return stop
		}
	}
	if r.pr == core.PRPlan {
		r.openPlanPR()
	}
	r.purgeAfter()
	return ""
}

// restorePlan reverts the commit that removed the plan folder: a resume reads a repository plan from the
// feature branch. A revert, not a reset, since the branch may be on the remote already.
func (r *runner) restorePlan() {
	if r.planCommit == "" {
		return
	}
	_, stderr, code, err := r.d.Runner.Run(context.Background(), r.work, "git", "revert", "--no-edit", r.planCommit)
	if err == nil && code != 0 {
		err = fmt.Errorf("git revert exited %d: %s", code, strings.TrimSpace(stderr))
	}
	if err != nil {
		r.warn(0, "", fmt.Sprintf("putting the plan folder %s back failed: %v; run `git revert %s` on %s before the resume",
			r.plan.Dir, err, r.planCommit, r.feature))
		return
	}
	r.say("the plan folder %s is back on %s for the resume", r.plan.Dir, r.feature)
	r.planCommit, r.planArchive = "", ""
}

// finish writes run.finished, clears the active run of a finished run, and returns the run's error.
func (r *runner) finish(status, reason string) error {
	r.endRunStacks()
	r.endShared()
	// A run the budget drained ends stopped with the budget's reason (v1.3 SPEC §7).
	if why := r.budgetReason(); why != "" && status == core.RunInterrupted {
		status, reason = core.RunStopped, why
	}
	if status == core.RunFinished {
		r.removeCheckout()
	}
	r.emitData(core.EvRunFinished, 0, "", core.RunFinishedData{Status: status, Reason: reason})
	r.printSummary(status, reason)
	r.triage()
	if status != core.RunFinished {
		r.stopCheckout()
	}
	r.notify(status, status, reason)
	r.logHeap()
	switch status {
	case core.RunFinished:
		if err := r.d.Store.ClearActive(r.root, r.plan.Prefix); err != nil {
			r.log.Warn("clear the active run failed", "err", err)
		}
		return nil
	case core.RunInterrupted:
		return &stopError{base: core.ErrInterrupted, id: r.id, reason: reason}
	default:
		return &stopError{base: core.ErrStopped, id: r.id, reason: reason}
	}
}

// removeCheckout removes the run checkout of a finished run when it is clean, and its compose projects, as a
// done package's (v2.11 SPEC R1); one with uncommitted files is kept and said. A shared main checkout is never
// removed, and the branch stays in every case.
func (r *runner) removeCheckout() {
	if r.shared() || !r.d.Repo.IsWorktree(r.work) {
		return
	}
	tracked, untracked, err := r.workRepo().Dirty("")
	if err != nil {
		r.warn(0, "", fmt.Sprintf("cannot check the run checkout %s, so it is kept: %v", r.work, err))
		return
	}
	if n := len(tracked) + len(untracked); n > 0 {
		r.warn(0, "", fmt.Sprintf("the run checkout %s has %d uncommitted files (%s), so it is kept; look at them, then remove it with `git worktree remove`",
			r.work, n, short(append(tracked, untracked...))))
		r.stopCheckout()
		return
	}
	if r.d.Docker != nil && r.d.Docker.Available() {
		if _, _, _, err := r.d.Docker.Remove(r.work, r.root); err != nil {
			r.warn(0, "", fmt.Sprintf("removing the compose projects of %s failed: %v", r.work, err))
		}
	}
	if err := r.d.Repo.RemoveWorktree(r.work); err != nil {
		r.warn(0, "", err.Error())
		return
	}
	r.say("removed the run checkout %s; the branch %s stays", r.work, r.feature)
}

// stopCheckout stops the containers of the run checkout of a run that did not finish; the checkout stays for
// resume and rollback (v2.11 SPEC R1).
func (r *runner) stopCheckout() {
	if r.shared() || r.d.Docker == nil || !r.d.Docker.Available() {
		return
	}
	if _, err := r.d.Docker.Stop(r.work, r.root); err != nil {
		r.log.Warn("stop the containers of the run checkout failed", "dir", r.work, "err", err)
	}
}

func (r *runner) printSummary(status, reason string) {
	st := r.state()
	fmt.Fprintf(r.d.Out, "\nrun %s %s", r.id, status)
	if reason != "" {
		fmt.Fprintf(r.d.Out, ": %s", reason)
	}
	fmt.Fprintln(r.d.Out)
	for _, b := range st.Batches {
		fmt.Fprintf(r.d.Out, "  batch %d: %s\n", b.N, b.Status)
		for _, p := range b.Packages {
			line := fmt.Sprintf("    %-8s %-11s", p.ID, p.Status)
			if p.Commit != "" {
				line += " " + p.Commit
			}
			if p.Reason != "" {
				line += " (" + p.Reason + ")"
			}
			fmt.Fprintln(r.d.Out, line)
		}
	}
	fmt.Fprintf(r.d.Out, "  the run folder: %s\n", r.run.Dir())
}

// stopIdleContainers stops the Docker containers of this repository's wave and wavego worktrees no running
// session of any run uses. They are never removed.
func (r *runner) stopIdleContainers() {
	if r.d.Docker == nil || !r.d.Docker.Available() {
		return
	}
	paths, err := r.d.Repo.WaveWorktrees()
	if err != nil {
		r.log.Warn("list worktrees failed", "err", err)
		return
	}
	busy := map[string]bool{}
	if leases, err := r.d.Queue.Snapshot(); err == nil {
		for _, l := range leases {
			busy[r.d.Repo.WorktreePath(prefixOfRun(l.RunID), l.Pkg)] = true
		}
	}
	for _, p := range paths {
		if busy[p] {
			continue
		}
		if n, err := r.d.Docker.Stop(p, r.root); err != nil {
			r.log.Warn("stop containers failed", "worktree", p, "err", err)
		} else if n > 0 {
			r.say("stopped %d container(s) of the idle worktree %s", n, p)
		}
	}
}

// prefixOfRun returns the prefix of a run id <prefix>-<YYYYMMDD>-<HHMMSS>[...].
func prefixOfRun(id string) string {
	parts := strings.Split(id, "-")
	for i := len(parts) - 1; i > 0; i-- {
		if len(parts[i]) == 8 && isDigits(parts[i]) {
			return strings.Join(parts[:i], "-")
		}
	}
	return id
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return s != ""
}

// runBatch runs batch n: its packages, the main-checkout guard and the integration. A non-empty status ends
// the run with it.
func (r *runner) runBatch(n int, rp *resumePlan) (status, reason string) {
	if r.isDraining() {
		return core.RunInterrupted, fmt.Sprintf("drained before batch %d", n)
	}
	ids := r.batches[n-1]
	modes := map[core.PackageID]mode{}
	if rp != nil {
		modes = rp.modes
	}
	var held, run []core.PackageID
	released := r.released()
	for _, id := range ids {
		pk, _ := r.plan.Package(id)
		if pk.Hold && !r.o.Unhold && !modes[id].skip && !released[id] {
			held = append(held, id)
		} else {
			run = append(run, id)
		}
	}
	baseHead := ""
	if rp != nil {
		baseHead = rp.baseHead
	}
	if baseHead == "" {
		h, err := r.d.Repo.Head(r.feature)
		if err != nil {
			return core.RunStopped, fmt.Sprintf("batch %d: %v", n, err)
		}
		baseHead = h
	}
	if len(held) > 0 {
		// No batch.finished: the batch never ran, so it folds as held, not failed (v2.3 SPEC §3).
		r.emitData(core.EvBatchStarted, n, "", core.BatchStartedData{Packages: run, BaseHead: baseHead, Held: held})
		r.heldStop = true
		return core.RunStopped, fmt.Sprintf("on hold: %s of batch %d; release it with `wavego resume %s --unhold %s`, or take hold off in RUN.tsv and resume",
			joinIDs(held), n, r.id, strings.Join(idStrings(held), ","))
	}
	_, before, err := r.workRepo().Dirty("")
	if err != nil {
		return core.RunStopped, fmt.Sprintf("batch %d: %v", n, err)
	}
	var mainBefore []string
	if !r.shared() {
		_, mainBefore, _ = r.d.Repo.Dirty("")
	}
	r.emitData(core.EvBatchStarted, n, "", core.BatchStartedData{Packages: ids, BaseHead: baseHead})
	r.say("batch %d: %s (from %s)", n, joinIDs(ids), baseHead)
	r.setBase(n, baseHead)

	if rp == nil || !rp.integrateOnly {
		r.runPackages(n, ids, modes, baseHead)
		if r.isStopping() {
			r.emitData(core.EvBatchFinished, n, "", core.BatchFinishedData{OK: false})
			return core.RunInterrupted, fmt.Sprintf("stopped during batch %d", n)
		}
		var problems []string
		if changed := r.guardMain(n, before); len(changed) > 0 {
			problems = append(problems, fmt.Sprintf("%s has changed tracked files: %s; restore or commit them, then resume", r.workName(), short(changed)))
		}
		r.watchMain(n, mainBefore)
		st := r.state()
		for _, id := range ids {
			p := pkgIn(&st, n, id)
			if p == nil {
				problems = append(problems, fmt.Sprintf("%s never started", id))
			} else if p.Status != core.PkgDone {
				why := p.Status
				if p.Reason != "" {
					why += ": " + p.Reason
				}
				problems = append(problems, fmt.Sprintf("%s %s", p.ID, why))
			}
		}
		if r.isDraining() {
			r.emitData(core.EvBatchFinished, n, "", core.BatchFinishedData{OK: false})
			why := fmt.Sprintf("drained in batch %d; no integration started", n)
			if len(problems) > 0 {
				why += " (" + strings.Join(problems, "; ") + ")"
			}
			// A drained run with questions ends stopped and keeps them (v2.12 SPEC Q2).
			if k := questionsIn(&st, n, ids); k > 0 {
				return core.RunStopped, fmt.Sprintf("%s; %d question(s) wait on you", why, k)
			}
			return core.RunInterrupted, why
		}
		if len(problems) > 0 {
			r.emitData(core.EvBatchFinished, n, "", core.BatchFinishedData{OK: false})
			return core.RunStopped, fmt.Sprintf("batch %d not integrated: %s", n, strings.Join(problems, "; "))
		}
	}

	ok, interrupted, why := r.integrate(n, before)
	if !ok {
		r.emitData(core.EvBatchFinished, n, "", core.BatchFinishedData{OK: false})
		if interrupted {
			return core.RunInterrupted, why
		}
		return core.RunStopped, why
	}
	// The wiring: notes of the batch are carried to the briefs of the last batch (v1.9 SPEC §4).
	r.emitData(core.EvBatchFinished, n, "", core.BatchFinishedData{OK: true, Wiring: r.wiring(n)})
	if err := r.reload(n); err != nil {
		why := err.Error()
		if stop := r.publishBatch(n); stop != "" {
			why += "; " + stop
		}
		return core.RunStopped, why
	}
	// The last batch is published by complete, after the plan folder is removed.
	if n < len(r.batches) {
		if stop := r.publishBatch(n); stop != "" {
			return core.RunStopped, stop
		}
	}
	return "", ""
}

func joinIDs(ids []core.PackageID) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return strings.Join(s, " ")
}

// runPackages starts the packages in order, never more than max at once (a reload of the config may change
// max while they run), and waits for all of them, and for the packages that asked until they are answered
// and continued (v2.12 SPEC Q2).
func (r *runner) runPackages(n int, ids []core.PackageID, modes map[core.PackageID]mode, baseHead string) {
	var wg sync.WaitGroup
	defer r.waitAsked(n)
	resumed := false
dispatch:
	for _, id := range ids {
		m := modes[id]
		if m.skip {
			continue
		}
		if m.question {
			// Asked before the resume: continued at once when answered, else it waits for its answer.
			if r.continueAnswered(n, id) {
				continue
			}
			st := r.state()
			if p := pkgIn(&st, n, id); p != nil && p.Question != nil {
				r.track(n, id, *p.Question)
				resumed = true
				continue
			}
		}
		if m.finalize {
			r.finalizeOnly(n, id, baseHead)
			continue
		}
		if !r.takeSlot() {
			break dispatch
		}
		if r.isDraining() {
			r.freeSlot()
			break
		}
		wait := r.startPackage(n, id, m, baseHead)
		if wait == nil {
			r.freeSlot()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer r.freeSlot()
			wait()
		}()
	}
	if resumed {
		r.pollAnswers()
	}
	wg.Wait()
}

// guardMain guards the run checkout (v2.11 SPEC R5): the untracked files that appeared in it since before are
// moved to strays/, and the changed tracked files are returned. When the run shares the main checkout, that
// is the folder guarded, as before v2.11.
func (r *runner) guardMain(n int, before []string) []string {
	where := r.workName()
	tracked, untracked, err := r.workRepo().Dirty("")
	if err != nil {
		r.warn(n, "", fmt.Sprintf("cannot check %s: %v", where, err))
		return nil
	}
	var moved []string
	for _, f := range added(before, untracked) {
		dst := filepath.Join(r.run.Dir(), "strays", filepath.FromSlash(f))
		if err := moveFile(filepath.Join(r.work, filepath.FromSlash(f)), dst); err != nil {
			r.warn(n, "", fmt.Sprintf("cannot move the stray file %s out of %s: %v", f, where, err))
			continue
		}
		moved = append(moved, f)
	}
	if len(moved) > 0 {
		sort.Strings(moved)
		r.emitData(core.EvMainStrays, n, "", core.MainStraysData{Files: moved})
		r.warn(n, "", fmt.Sprintf("moved %d stray file(s) from %s to %s: %s",
			len(moved), where, filepath.Join(r.run.Dir(), "strays"), short(moved)))
	}
	return tracked
}

// watchMain only watches the main checkout of a run that does not share it (v2.11 SPEC R5): the untracked
// files that appeared since before are listed in one warning and left where they are; tracked changes are
// not looked at, since the owner may be working there.
func (r *runner) watchMain(n int, before []string) {
	if r.shared() {
		return
	}
	_, untracked, err := r.d.Repo.Dirty("")
	if err != nil {
		return
	}
	if fresh := added(before, untracked); len(fresh) > 0 {
		sort.Strings(fresh)
		r.warn(n, "", fmt.Sprintf("%d new untracked file(s) appeared in your folder %s while the packages ran: %s; they are left there",
			len(fresh), r.root, short(fresh)))
	}
}

// added returns the names of now that are not in before.
func added(before, now []string) []string {
	had := map[string]bool{}
	for _, f := range before {
		had[f] = true
	}
	var out []string
	for _, f := range now {
		if !had[f] {
			out = append(out, f)
		}
	}
	return out
}

// workName is how messages name the folder the run works in.
func (r *runner) workName() string {
	if r.shared() {
		return "the main checkout"
	}
	return "the run checkout " + r.work
}

// moveFile renames src to dst, copying when they are on different file systems.
func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		return err
	}
	return os.Remove(src)
}

// reload reads RUN.tsv again after batch done was integrated (SPEC §5.2).
func (r *runner) reload(done int) error {
	src := r.planSource()
	np, err := plan.Load(src)
	if err != nil {
		return fmt.Errorf("RUN.tsv no longer loads after batch %d: %v; fix it and resume", done, err)
	}
	nb := r.batches
	if r.o.All {
		nb = planBatches(np)
	}
	if len(nb) < done {
		return fmt.Errorf("RUN.tsv changed batches that have started: it has %d batch(es) now, %d have run; restore them and resume", len(nb), done)
	}
	for i := 0; i < done; i++ {
		if joinIDs(nb[i]) != joinIDs(r.batches[i]) {
			return fmt.Errorf("RUN.tsv changed batch %d, which has started (%s, now %s); restore it and resume",
				i+1, joinIDs(r.batches[i]), joinIDs(nb[i]))
		}
	}
	var changed []string
	for i := done; i < len(nb) || i < len(r.batches); i++ {
		var was, now string
		if i < len(r.batches) {
			was = joinIDs(r.batches[i])
		}
		if i < len(nb) {
			now = joinIDs(nb[i])
		}
		if was != now {
			changed = append(changed, fmt.Sprintf("batch %d: %q -> %q", i+1, was, now))
		}
	}
	for _, b := range nb[done:] {
		for _, id := range b {
			newPk, ok := np.Package(id)
			if !ok {
				return fmt.Errorf("package %s of a coming batch is no longer in RUN.tsv; add it back or remove it from the batch, then resume", id)
			}
			oldPk, _ := r.plan.Package(id)
			if newPk.Settings != oldPk.Settings || newPk.Hold != oldPk.Hold {
				changed = append(changed, fmt.Sprintf("%s: %s/%s hold=%t -> %s/%s hold=%t", id, oldPk.Model, oldPk.Effort, oldPk.Hold,
					newPk.Model, newPk.Effort, newPk.Hold))
			}
		}
	}
	if np.Defaults != r.plan.Defaults || np.Integrate != r.plan.Integrate {
		changed = append(changed, "plan defaults")
	}
	if done < len(nb) {
		if err := (&runner{root: r.root, plan: np, src: src}).checkPackages(nb[done:]); err != nil {
			return fmt.Errorf("after the reload of RUN.tsv: %v", err)
		}
	}
	np.Dir = r.plan.Dir
	withBase(np, r.o) // the run's --base outlives a reload of RUN.tsv
	r.plan, r.batches = np, nb
	r.planShared()
	if changed == nil {
		changed = []string{}
	}
	r.emitData(core.EvRunPlanReloaded, 0, "", core.PlanReloadedData{Changed: changed})
	if len(changed) > 0 {
		r.say("RUN.tsv changed: %s", strings.Join(changed, "; "))
	}
	return nil
}

// pkgIn returns package id of batch n in st, or nil.
func pkgIn(st *core.RunState, n int, id core.PackageID) *core.PkgState {
	b := st.Batch(n)
	if b == nil {
		return nil
	}
	for i := range b.Packages {
		if b.Packages[i].ID == id {
			return &b.Packages[i]
		}
	}
	return nil
}
