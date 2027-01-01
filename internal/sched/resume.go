package sched

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// Resume continues a stopped or interrupted run (SPEC §9): state from its events, checked against git.
func Resume(ctx context.Context, d Deps, runID string, o Options) error {
	r, rp, err := prepareResume(d, runID, o)
	if err != nil {
		return err
	}
	if o.DryRun {
		r.printResume(rp)
		return nil
	}
	if err := r.abortHalfMerge(); err != nil {
		return err
	}
	if err := d.Store.SetActive(r.root, r.plan.Prefix, r.id); err != nil {
		return err
	}
	// The note of this resume (v2.12 SPEC Q5) goes to every session it starts or continues; the packages that
	// asked are left in question for runPackages, which continues those with their answer (continueAnswered).
	r.setResumeNote(takeResumeNote(r.run.Dir()))
	r.ctx = ctx
	return r.loop(ctx, rp.first, rp)
}

// prepareResume rebuilds a run's runner and decides, per package of the first unfinished batch, what to do.
// A stored plan taken again with --reload-plan replaces the run folder's copy only once every check passed.
func prepareResume(d Deps, runID string, o Options) (*runner, *resumePlan, error) {
	reloaded := false
	r, rp, err := resumeChecks(d, runID, o, &reloaded)
	if err == nil && !reloaded && !o.DryRun {
		err = r.keepGraphPlan()
	}
	if err != nil || !reloaded || o.DryRun {
		return r, rp, err
	}
	if err := snapshot(r.src, r.run.Dir()); err != nil {
		return nil, nil, fmt.Errorf("copy the stored plan %s into the run folder %s: %w; the run keeps its earlier copy", r.src.Name(), r.run.Dir(), err)
	}
	r.emitData(core.EvRunPlanReloaded, 0, "", core.PlanReloadedData{Changed: []string{"the stored plan " + r.src.Name() + " was taken again"}})
	fmt.Fprintf(r.d.Out, "the stored plan %s is taken again into %s\n", r.src.Name(), r.planCopy())
	r.src = frozenSource(r.run.Dir(), r.src.Name())
	return r, rp, nil
}

// resumeChecks is prepareResume without the copy of a reloaded stored plan; it sets *reloaded when r.src is
// the stored plan itself.
func resumeChecks(d Deps, runID string, o Options, reloaded *bool) (*runner, *resumePlan, error) {
	d = onMain(withDefaults(d))
	run, err := d.Store.OpenRun(runID)
	if err != nil {
		return nil, nil, core.UsageErr(err)
	}
	events, err := run.Events()
	if err != nil {
		return nil, nil, err
	}
	st := core.Fold(events)
	started, _, ok := lastStarted(events)
	if !ok {
		return nil, nil, core.UsageErr(fmt.Errorf("run %s never started; start a new run with `wavego run`", runID))
	}
	if st.Status == core.RunFinished {
		return nil, nil, core.UsageErr(fmt.Errorf("run %s finished; there is nothing to resume", runID))
	}
	if on, pid := runAlive(run); on {
		return nil, nil, core.UsageErr(fmt.Errorf("run %s is still running (pid %d); stop it with `wavego stop %s` first", runID, pid, runID))
	}

	recorded := runOptions(run.Dir())
	orig := decodeOptions(recorded)
	opts := orig
	opts.PlanDir = started.Plan
	if o.Max > 0 {
		opts.Max = o.Max
	}
	opts.NoPush = orig.NoPush || o.NoPush
	opts.Force = o.Force
	opts.TrustGit = o.TrustGit
	opts.DryRun = o.DryRun
	opts.UnholdBy = o.UnholdBy
	opts.MemCaps = o.MemCaps
	if o.Timeout != 0 {
		opts.Timeout = o.Timeout
	}
	if o.IdleTimeout != 0 {
		opts.IdleTimeout = o.IdleTimeout
	}
	if started.PR != "" {
		opts.PR = started.PR
	}

	r := newRunner(d, opts)
	r.run, r.id, r.project = run, run.ID(), projectOf(run.Dir())
	r.feature = started.Feature
	pfx := started.Prefix
	if pfx == "" {
		pfx = prefixOfRun(runID)
	}
	// The run checkout (v2.11 SPEC R4): reused, or rebuilt from the feature branch; the checks are made there.
	if !d.Repo.BranchExists(r.feature) {
		return nil, nil, core.UsageErr(fmt.Errorf("the feature branch %s of run %s no longer exists; there is nothing to resume on", r.feature, runID))
	}
	pl, err := placeRun(d, pfx, r.feature, "", st.Checkout.Shared, o.DryRun, "resume", nil)
	if err != nil {
		return nil, nil, core.UsageErr(err)
	}
	work, created, shared := pl.path, pl.created, pl.shared
	if shared && !st.Checkout.Shared {
		fmt.Fprintln(d.Out, sharedLine(r.feature))
	}
	r.work = work
	if created {
		what := "is rebuilt"
		if o.DryRun {
			what = "would be rebuilt"
		}
		r.notes = append(r.notes, fmt.Sprintf("the run checkout %s was not there; it %s from %s", work, what, r.feature))
	}
	// A run checkout a dry run would make has nothing to check yet.
	wr := checkout{repo: r.workRepo(), path: work, shared: shared, none: created && o.DryRun}

	// A stored plan is read from the run folder's copy, or with --reload-plan from the store again (v1.9
	// SPEC §4); a repository plan, committed on the feature branch, from its folder in the run checkout.
	r.src = planIn(r.root, work, started.Plan)
	if recorded[optPlanKind] == core.PlanStore {
		name := recorded[optPlanName]
		r.src = frozenSource(run.Dir(), name)
		if o.ReloadPlan {
			src, err := d.storedPlan(r.project, name)
			if err != nil {
				return nil, nil, core.UsageErr(fmt.Errorf("the stored plan %s of project %s cannot be read (%v); resume without --reload-plan to use the run's copy",
					name, r.project, err))
			}
			r.src, *reloaded = src, true
		}
	}
	p, err := plan.Load(r.src)
	if err != nil {
		return nil, nil, core.UsageErr(err)
	}
	r.plan = p
	withBase(p, opts) // the run's --base, recorded in run.json (v2.14 SPEC R1)
	r.max = opts.Max
	// A run that recorded no max_given (before v1.5) keeps its max as if it had been given.
	r.maxGiven = o.Max > 0 || recorded["max_given"] != "false"
	if r.max <= 0 {
		r.max = d.Cfg.Run.Max
	}
	if r.max <= 0 {
		r.max = 3
	}
	r.pr = opts.PR
	if r.pr == core.PRDefault {
		r.pr = core.PRNone
	}

	// The budget: --budget, else the one the run had (v1.3 SPEC §7). A run already at its budget needs more.
	r.budget = started.Budget
	r.budgetGiven = o.Budget > 0 || recorded["budget_given"] != "false"
	if o.Budget > 0 {
		r.budget = o.Budget
	}
	if cost := st.Usage().CostUSD; r.budget > 0 && cost >= r.budget {
		return nil, nil, core.UsageErr(fmt.Errorf("run %s has cost $%.2f, its budget is $%.2f; continue it with a larger budget: "+
			"`wavego resume %s --budget <dollars>`", runID, cost, r.budget, runID))
	}

	r.batches = started.Batches
	if err := r.checkMemCaps(o.MemCaps); err != nil {
		return nil, nil, err
	}
	// A graph run is one batch, resumed package by package (v2.33).
	if p.Graph || isGraphRun(run, &st) {
		if err := r.graphPlan(&st, run, events); err != nil {
			return nil, nil, err
		}
		if r.unhold, err = r.resolveUnhold(&st, o.UnholdPkgs); err != nil {
			return nil, nil, err
		}
		rp, err := r.resumeGraph(&st, run, events)
		if err != nil {
			return nil, nil, err
		}
		return r, rp, nil
	}

	// Batches: those that have started stay; a run of --all takes the rest from RUN.tsv again.
	first := len(r.batches) + 1
	for i, b := range st.Batches {
		if b.Status != core.BatchDone {
			first = i + 1
			break
		}
	}
	if opts.All {
		nb := planBatches(p)
		for i := 0; i < first-1 && i < len(r.batches); i++ {
			if i >= len(nb) || joinIDs(nb[i]) != joinIDs(r.batches[i]) {
				return nil, nil, core.UsageErr(fmt.Errorf("RUN.tsv changed batch %d, which has run; restore it, then resume", i+1))
			}
		}
		if first <= len(r.batches) && st.Batches[first-1].Status != core.BatchPending {
			if first > len(nb) || joinIDs(nb[first-1]) != joinIDs(r.batches[first-1]) {
				return nil, nil, core.UsageErr(fmt.Errorf("RUN.tsv changed batch %d, which has started; restore it, then resume", first))
			}
		}
		r.batches = nb
	}
	if first <= len(r.batches) {
		if err := r.checkPackages(r.batches[first-1:]); err != nil {
			return nil, nil, err
		}
	}
	// The holds to release (v2.3 SPEC §3): checked here, written as pkg.unheld by the resumed run itself.
	if r.unhold, err = r.resolveUnhold(&st, o.UnholdPkgs); err != nil {
		return nil, nil, err
	}

	rp := &resumePlan{first: first, modes: map[core.PackageID]mode{}}
	if first > len(r.batches) {
		return r, rp, wr.checkClean("")
	}
	var bs core.BatchState
	if first <= len(st.Batches) {
		bs = st.Batches[first-1]
	}
	rp.baseHead = bs.PreHead
	ids := r.batches[first-1]
	allDone := len(ids) > 0
	for _, id := range ids {
		if p := pkgIn(&st, first, id); p == nil || p.Status != core.PkgDone {
			allDone = false
		}
	}
	if allDone && bs.Status != core.BatchPending {
		// The integration failed or was interrupted.
		if !wr.none && wr.repo.MergeInProgress() {
			return nil, nil, core.UsageErr(fmt.Errorf("a merge is in progress in %s; finish or abort it, "+
				"or undo the integration with `wavego rollback %s --batch %d`", wr.name(), r.id, first))
		}
		if err := wr.checkClean(fmt.Sprintf("or undo the integration with `wavego rollback %s --batch %d`", r.id, first)); err != nil {
			return nil, nil, err
		}
		pre := readPreHead(run, first, bs.PreHead)
		if pre != "" && !d.Repo.Contains(r.feature, pre) {
			return nil, nil, core.UsageErr(fmt.Errorf("%s no longer contains the commit %s it had before the integration of batch %d; "+
				"reset it with `wavego rollback %s --batch %d`", r.feature, pre, first, r.id, first))
		}
		rp.integrateOnly = true
		for _, id := range ids {
			rp.modes[id] = mode{skip: true}
		}
		return r, rp, nil
	}
	if err := wr.checkClean(""); err != nil {
		return nil, nil, err
	}

	// Packages that asked the owner (v2.12 SPEC Q5) get no new session from the batch: an answered one is
	// continued in its own session with the answer, an unanswered one stays in question and the run waits.
	asked := askedOnResume(run, events, &st, first, ids)
	withWorktree := worktreesRecorded(events, first)
	var disagree []string
	for _, id := range ids {
		p := pkgIn(&st, first, id)
		m, problem := r.decide(run, p, id, rp.baseHead, withWorktree[id])
		if problem != "" {
			if !opts.TrustGit {
				disagree = append(disagree, problem)
				continue
			}
			fmt.Fprintf(d.Out, "trusting git: %s; %s starts fresh\n", problem, id)
			m = mode{}
			delete(asked, id)
		} else if _, ok := asked[id]; ok {
			m = mode{question: true}
		}
		rp.modes[id] = m
	}
	if len(disagree) > 0 {
		return nil, nil, core.UsageErr(fmt.Errorf("the events and git disagree:\n  %s\nfix git, or resume with --trust-git to take git's side",
			strings.Join(disagree, "\n  ")))
	}
	r.resumeExtra().asked = asked
	return r, rp, nil
}

// worktreesRecorded gives the packages of batch n whose events have a pkg.worktree: the only ones git is
// expected to have a branch and a worktree for. A session or a checkpoint, which only run in a worktree,
// count as well.
func worktreesRecorded(events []core.Event, n int) map[core.PackageID]bool {
	out := map[core.PackageID]bool{}
	for _, e := range events {
		if e.Batch != n || e.Pkg == "" {
			continue
		}
		switch e.Type {
		case core.EvPkgWorktree, core.EvSessionStarted, core.EvPkgCheckpoint:
			out[e.Pkg] = true
		}
	}
	return out
}

// decide applies the resume table of SPEC §9 to one package; problem is set when git and the events disagree.
// hadWorktree says whether its events have a pkg.worktree: one queued or admitted whose worktree was never
// made is never started, so it starts fresh with no git check (v2.13 SPEC D3).
func (r *runner) decide(run core.Run, p *core.PkgState, id core.PackageID, baseHead string, hadWorktree bool) (m mode, problem string) {
	if p == nil {
		return mode{}, ""
	}
	switch p.Status {
	case core.PkgDone:
		return mode{skip: true}, ""
	case core.PkgPending, core.PkgHeld, core.PkgQueued, "":
		return mode{}, ""
	}
	if !hadWorktree {
		return mode{}, ""
	}
	wt := r.d.Repo.WorktreePath(r.plan.Prefix, id)
	branch := r.d.Repo.WorktreeBranch(r.plan.Prefix, id)
	if _, err := r.d.Repo.Head(branch); err != nil {
		return mode{}, fmt.Sprintf("events: %s is %s with branch %s; git: that branch is gone", id, p.Status, branch)
	}
	if !r.d.Repo.IsWorktree(wt) {
		return mode{}, fmt.Sprintf("events: %s is %s in the worktree %s; git: that worktree is gone", id, p.Status, wt)
	}
	ready := false
	if baseHead != "" {
		if v, err := r.d.Repo.Inspect(r.plan.Prefix, id, baseHead); err == nil && v.Ready {
			ready = true
			b, _ := os.ReadFile(filepath.Join(run.Dir(), "packages", string(id), "report.md"))
			if brief.Status(string(b)) == "done" {
				return mode{finalize: true}, ""
			}
		}
	}
	reason := p.Status
	if p.Reason != "" {
		reason += ": " + p.Reason
	}
	if p.Status == core.PkgLeft && ready {
		// Its branch has commits beyond the base: a new session continues it; the branch is not reset
		// (v2.5 SPEC §3).
		return mode{cont: r.continueInfo(run, p, id, baseHead), reason: reason}, ""
	}
	if p.Session.SessionID != "" {
		return mode{resumeID: p.Session.SessionID, reason: reason}, ""
	}
	return mode{}, ""
}

// checkout is the folder a resumed run works in: repo is the repository there; shared, it is the main checkout;
// none, a dry run would make it, so there is nothing in it to check.
type checkout struct {
	repo         core.Repo
	path         string
	shared, none bool
}

// name says which checkout it is, for messages.
func (c checkout) name() string {
	if c.shared {
		return "the main checkout " + c.path
	}
	return "the run checkout " + c.path
}

// checkClean refuses a checkout with uncommitted files; hint is added to the message.
func (c checkout) checkClean(hint string) error {
	if c.none {
		return nil
	}
	tracked, untracked, err := c.repo.Dirty("")
	if err != nil {
		return core.UsageErr(err)
	}
	if n := len(tracked) + len(untracked); n > 0 {
		msg := fmt.Sprintf("%s has %d uncommitted files (%s); commit or remove them", c.name(), n, short(append(tracked, untracked...)))
		if hint != "" {
			msg += ", " + hint
		}
		return core.UsageErr(fmt.Errorf("%s", msg))
	}
	return nil
}

// placement is where placeRun puts a run: path, the folder it works in; created, made now (a dry run: would be
// made); shared, the main checkout; exists, whether the branch existed before.
type placement struct {
	path                    string
	created, shared, exists bool
}

// placeRun finds or makes the run checkout of prefix on branch (v2.11 SPEC R1), for a start, a chained run and
// a resume: the main checkout when branch is checked out there (shared), the run's own worktree beside it when
// branch is checked out there or nowhere (then made, from base when the branch does not exist). Branch checked
// out in another folder, or in the main checkout with uncommitted files, is refused; ownMain skips that last
// refusal when the run already works in the main checkout, whose files the caller checks itself. ready, when
// given, is asked before anything is made, with whether the branch exists; its error refuses. dry makes
// nothing: created then says the run checkout would be made. again is the command the refusals ask to run
// again. Every refusal comes before anything changes; the caller says what was chosen.
func placeRun(d Deps, prefix, branch, base string, ownMain, dry bool, again string, ready func(exists bool) error) (placement, error) {
	at, err := checkedOutAt(d.Repo, branch)
	if err != nil {
		return placement{}, err
	}
	main, own := d.Repo.MainCheckout(), d.Repo.RunCheckoutPath(prefix)
	switch {
	case at != "" && samePath(at, main):
		if !ownMain {
			mr := d.Repo
			if !samePath(main, mr.Root()) {
				mr = mr.At(main)
			}
			tracked, untracked, err := mr.Dirty("")
			if err != nil {
				return placement{}, err
			}
			if n := len(tracked) + len(untracked); n > 0 {
				return placement{}, fmt.Errorf("%s is checked out in your folder %s, which has %d uncommitted files (%s); "+
					"switch that folder to another branch, then %s again", branch, main, n, short(append(tracked, untracked...)), again)
			}
		}
		return placement{path: main, shared: true, exists: true}, nil
	case at != "" && !samePath(at, own):
		return placement{}, fmt.Errorf("%s is checked out in %s; switch that folder to another branch, then %s again", branch, at, again)
	}
	exists := at != "" || d.Repo.BranchExists(branch)
	if ready != nil {
		if err := ready(exists); err != nil {
			return placement{}, err
		}
	}
	if dry {
		return placement{path: own, created: at == "" && !d.Repo.IsWorktree(own), exists: exists}, nil
	}
	path, created, err := d.Repo.EnsureRunCheckout(prefix, branch, base)
	return placement{path: path, created: created, exists: exists}, err
}

// sharedLine is the line said when a run works in the main checkout, where branch is checked out.
func sharedLine(branch string) string {
	return fmt.Sprintf("%s is checked out in your folder; the run works there", branch)
}

// onMain is d with its repository at the main checkout, wherever wavego was started (v2.12 SPEC Q12): a
// chained start, a resume and a rollback started in a linked worktree act on the repository from there.
func onMain(d Deps) Deps {
	if m := d.Repo.MainCheckout(); m != "" && !samePath(m, d.Repo.Root()) {
		d.Repo = d.Repo.At(m)
	}
	return d
}

// checkedOutAt is repo.CheckedOutAt(branch), with "" for a worktree that git still lists but whose folder was
// deleted by hand: making the run checkout prunes it.
func checkedOutAt(repo core.Repo, branch string) (string, error) {
	at, err := repo.CheckedOutAt(branch)
	if err != nil || at == "" {
		return at, err
	}
	if _, err := os.Stat(at); os.IsNotExist(err) {
		return "", nil
	}
	return at, nil
}

// samePath reports whether a and b name the same folder, symbolic links resolved.
func samePath(a, b string) bool {
	clean := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return p
	}
	return clean(a) == clean(b)
}

// planIn is the repository plan folder dir (relative to root, or absolute under it) read from the checkout
// work when it is there, else from root.
func planIn(root, work, dir string) core.PlanSource {
	dir = relTo(root, dir)
	if work != "" {
		if fi, err := os.Stat(filepath.Join(work, filepath.FromSlash(dir))); err == nil && fi.IsDir() {
			return plan.RepoDir(work, dir)
		}
	}
	return plan.RepoDir(root, dir)
}

// planSource is the plan a reload and the package checks read (v2.12 SPEC Q12): r.src, else the plan folder in
// the main checkout; a repository plan under the main checkout is read from the run checkout instead when the
// run works apart from it and the folder is there, as planIn does on a resume.
func (r *runner) planSource() core.PlanSource {
	src := r.src
	if src == nil {
		src = plan.RepoDir(r.root, r.plan.Dir)
	}
	if src.Kind() != core.PlanRepo || r.work == "" || samePath(r.work, r.root) {
		return src
	}
	rel, err := filepath.Rel(r.root, src.Path())
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return src
	}
	if fi, err := os.Stat(filepath.Join(r.work, rel)); err == nil && fi.IsDir() {
		return plan.RepoDir(r.work, filepath.ToSlash(rel))
	}
	return src
}

// readPreHead returns batches/<n>/pre-head of a run, else fallback.
func readPreHead(run core.Run, n int, fallback string) string {
	b, err := os.ReadFile(filepath.Join(run.Dir(), "batches", strconv.Itoa(n), "pre-head"))
	if err != nil {
		return fallback
	}
	if s := strings.TrimSpace(string(b)); s != "" {
		return s
	}
	return fallback
}

// printResume tells what a resume would do (resume --dry-run).
func (r *runner) printResume(rp *resumePlan) {
	w := r.d.Out
	fmt.Fprintf(w, "resume of run %s (dry run; nothing changes)\n", r.id)
	fmt.Fprintf(w, "it works in %s\n", r.work)
	for _, n := range r.notes {
		fmt.Fprintln(w, n)
	}
	if rp.first > len(r.batches) {
		fmt.Fprintln(w, "every batch is done; the run would only finish")
		return
	}
	if r.plan.Graph {
		r.printResumeGraph(rp)
		return
	}
	fmt.Fprintf(w, "batch %d from %s:\n", rp.first, rp.baseHead)
	if rp.integrateOnly {
		fmt.Fprintln(w, "  every package is done; the integration runs again")
		return
	}
	released := r.released()
	for _, id := range r.batches[rp.first-1] {
		what := r.resumeWhat(id, rp.modes[id], released)
		fmt.Fprintf(w, "  %-8s %s\n", id, what)
	}
	for n := rp.first + 1; n <= len(r.batches); n++ {
		fmt.Fprintf(w, "batch %d: %s\n", n, joinIDs(r.batches[n-1]))
	}
}

// resumeWhat says what a resume does with package id, in mode m; released are the holds the run no longer has.
func (r *runner) resumeWhat(id core.PackageID, m mode, released map[core.PackageID]bool) string {
	pk, _ := r.plan.Package(id)
	switch {
	case r.resumeExtra().asked[id].waiting():
		return "asked the owner, no answer yet: it stays in question and the run waits for the answer"
	case r.resumeExtra().asked[id].answered():
		return "asked the owner and was answered: its session is resumed with the answer"
	case pk.Hold && !r.o.Unhold && !m.skip && !released[id]:
		if r.plan.Graph {
			return fmt.Sprintf("on hold: it does not start, nor does what waits on it; release it with --unhold %s", id)
		}
		return fmt.Sprintf("on hold: the run stops here; release it with --unhold %s", id)
	case m.skip:
		return "done, nothing to do"
	case m.finalize:
		return "finished: finalize it, no session"
	case m.cont != nil:
		return fmt.Sprintf("continue from its branch, %d commits beyond the base (%s)", len(m.cont.Log), m.cont.Reason)
	case m.resumeID != "":
		return fmt.Sprintf("resume session %s (%s)", m.resumeID, m.reason)
	}
	return "fresh session"
}

// Rollback moves the feature branch back to before batch's integration (SPEC §9). batch 0 is the last batch
// that integrated. A graph run goes back to the commit before the run (v2.33 SPEC D2). It asks on in unless yes.
func Rollback(d Deps, runID string, batch int, yes bool, in io.Reader) error {
	d = onMain(withDefaults(d))
	run, err := d.Store.OpenRun(runID)
	if err != nil {
		return core.UsageErr(err)
	}
	events, err := run.Events()
	if err != nil {
		return err
	}
	st := core.Fold(events)
	started, _, ok := lastStarted(events)
	if !ok {
		return core.UsageErr(fmt.Errorf("run %s never started; there is nothing to roll back", runID))
	}
	if on, pid := runAlive(run); on {
		return core.UsageErr(fmt.Errorf("run %s is active (pid %d); stop it with `wavego stop %s`, then roll back", runID, pid, runID))
	}
	if a, ok, err := d.Store.Active(d.Repo.Root(), started.Prefix); err == nil && ok && a.ID() != runID {
		if on, pid := runAlive(a); on {
			return core.UsageErr(fmt.Errorf("run %s of %s is active (pid %d); stop it first", a.ID(), started.Prefix, pid))
		}
	}
	// What the messages call the part undone, the commit it goes back to and the flag that names the part.
	graph := isGraphRun(run, &st)
	part, at, flag := "", "pre-head", ""
	pre := ""
	if graph {
		if pre, err = graphRollback(events, runID, batch); err != nil {
			return err
		}
		batch, part, at = 1, "the whole graph", "the commit before the run"
	}
	if batch == 0 {
		for n := len(st.Batches); n >= 1; n-- {
			if readPreHead(run, n, "") != "" {
				batch = n
				break
			}
		}
		if batch == 0 {
			return core.UsageErr(fmt.Errorf("run %s has no integration to roll back", runID))
		}
	}
	if !graph {
		pre, part, flag = readPreHead(run, batch, ""), fmt.Sprintf("batch %d", batch), fmt.Sprintf(" --batch %d", batch)
	}
	if pre == "" {
		return core.UsageErr(fmt.Errorf("batch %d of run %s has no pre-head: its integration never started", batch, runID))
	}
	feature := started.Feature
	// The reset happens in the run checkout (v2.11 SPEC R4); in the main checkout only when the run works there.
	work, err := rollbackCheckout(d, st, runID, started.Prefix, feature)
	if err != nil {
		return err
	}
	merging := false
	if work != "" {
		merging = d.Repo.At(work).MergeInProgress()
	}
	head, err := d.Repo.Head(feature)
	if err != nil {
		return err
	}
	dropped, err := d.Repo.Log(pre, feature)
	if err != nil {
		return err
	}
	w := d.Out
	where := "in " + work
	if work == "" {
		where = "in its run checkout " + d.Repo.RunCheckoutPath(started.Prefix) + ", rebuilt from " + feature
	}
	fmt.Fprintf(w, "rollback of run %s, %s: %s goes from %s back to %s (%s), %s\n", runID, part, feature, head, pre, at, where)
	to, before, again := fmt.Sprintf("the pre-head of batch %d", batch), part, fmt.Sprintf("Run batch %d again", batch)
	if graph {
		to, before, again = at, "the run", "Its packages are merged again"
	}
	// record writes what a reset branch means for the run.
	record := func() {
		emit := func(typ string, n int, data any) {
			e := core.NewEvent(typ, data)
			e.Batch = n
			_ = run.Emit(e)
		}
		emit(core.EvRunRolledBack, batch, core.RunRolledBackData{From: head, To: pre})
		emit(core.EvWarning, batch, core.WarningData{Text: fmt.Sprintf("%s %s reset from %s to %s, %s", rolledBack, feature, head, pre, to)})
		for n := batch; n <= len(st.Batches); n++ {
			if st.Batches[n-1].Status != core.BatchPending {
				emit(core.EvBatchFinished, n, core.BatchFinishedData{OK: false})
			}
		}
		if st.Status == core.RunFinished || st.Status == core.RunRunning || st.Status == core.RunDraining {
			emit(core.EvRunFinished, 0, core.RunFinishedData{Status: core.RunStopped, Reason: "rolled back to before " + before})
		}
		_ = d.Store.SetActive(d.Repo.Root(), started.Prefix, runID)
	}
	if len(dropped) == 0 && !merging {
		rollbackShared(d, run, started.Prefix, started.Repo)
		// A rollback that was killed after the reset left the packages on record as merged.
		if graph && slices.ContainsFunc(st.Batches[0].Packages, func(p core.PkgState) bool { return p.Merged }) {
			record()
		}
		fmt.Fprintf(w, "nothing to drop; the branch is at %s already\n", at)
		return nil
	}
	fmt.Fprintf(w, "these %d commit(s) are dropped from %s (package branches stay):\n", len(dropped), feature)
	for _, c := range dropped {
		fmt.Fprintf(w, "  %s\n", c)
	}
	if d.Repo.HasRemote() {
		remote := "origin/" + feature
		if rh, err := d.Repo.Head(remote); err == nil && !d.Repo.Contains(pre, rh) {
			fmt.Fprintf(w, "%s (at %s) was pushed past %s; rollback changes only the local branch and never force-pushes\n", remote, rh, at)
			if !yes {
				return core.UsageErr(fmt.Errorf("the branch was pushed past %s; run `wavego rollback %s%s --yes` to roll back the local branch anyway", at, runID, flag))
			}
		}
	}
	if !yes {
		fmt.Fprint(w, "Roll back? [y/N] ")
		line, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(w, "nothing changed")
			return nil
		}
	}
	if work == "" {
		if work, _, err = d.Repo.EnsureRunCheckout(started.Prefix, feature, ""); err != nil {
			return err
		}
	}
	wr := d.Repo.At(work)
	if merging {
		if err := wr.AbortMerge(); err != nil {
			return err
		}
	}
	if err := wr.ResetHard(pre); err != nil {
		return err
	}
	rollbackShared(d, run, started.Prefix, started.Repo)
	record()
	fmt.Fprintf(w, "%s is at %s. %s with `wavego resume %s`.\n", feature, pre, again, runID)
	return nil
}

// rollbackCheckout returns the folder where a rollback resets feature: the main checkout when the run works
// there (shared), else the run checkout; "" when feature is checked out nowhere, and the run checkout is to be
// rebuilt. A main checkout the run does not share, or another folder, with feature checked out is refused.
func rollbackCheckout(d Deps, st core.RunState, runID, prefix, feature string) (string, error) {
	at, err := checkedOutAt(d.Repo, feature)
	if err != nil {
		return "", err
	}
	main := d.Repo.MainCheckout()
	switch {
	case at == "":
		return "", nil
	case samePath(at, main) && st.Checkout.Shared:
		return main, nil
	case samePath(at, main):
		return "", core.UsageErr(fmt.Errorf("%s is checked out in your folder %s, where run %s does not work; "+
			"switch that folder to another branch, then roll back again", feature, main, runID))
	case samePath(at, d.Repo.RunCheckoutPath(prefix)):
		return at, nil
	}
	return "", core.UsageErr(fmt.Errorf("%s is checked out in %s; switch that folder to another branch, then roll back again", feature, at))
}

// checkMemCaps refuses a raised cap when sessions have none, for a package the plan does not have, and one that raises
// nothing.
func (r *runner) checkMemCaps(caps map[core.PackageID]int64) error {
	if len(caps) > 0 && !r.mem().Cap {
		return core.UsageErr(fmt.Errorf("--mem: memory.cap is off in the config, so sessions have no memory cap to raise; leave --mem out"))
	}
	for id, size := range caps {
		if !slices.ContainsFunc(r.plan.Packages, func(p core.Package) bool { return p.ID == id }) {
			return core.UsageErr(fmt.Errorf("--mem: %s is no package of the plan of run %s", id, r.id))
		}
		// The cap startPackage gives it without --mem, from the same estimate.
		est := r.d.Queue.Estimate(r.project, core.KindPackage, r.pkgServices(id).class, r.plan.MemEstimate)
		if now := session.CapFor(est); size <= now {
			return core.UsageErr(fmt.Errorf("--mem: %s for %s is not above its memory cap of %s; give more, or leave it out",
				config.FormatSize(size), id, config.FormatSize(now)))
		}
	}
	return nil
}

// ---- v2.12: a resume's note and the packages that asked (SPEC Q5) ----

// The note of a resume is written to notes/resume-<n>.md in the run folder; notes/pending names the one the
// next resume gives to its sessions, and that resume takes it away.
const (
	resumeNotesDir    = "notes"
	resumeNotePending = "pending"
)

// WriteResumeNote records text as the note of the run's next resume (`wavego resume --note`): it writes
// notes/resume-<n>.md, n one more than the notes before it, and marks it for the resume. It returns the path.
func WriteResumeNote(runDir, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", core.UsageErr(fmt.Errorf("the note is empty; give its text, or resume without --note"))
	}
	dir := filepath.Join(runDir, resumeNotesDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	n := 1
	if names, err := filepath.Glob(filepath.Join(dir, "resume-*.md")); err == nil {
		for _, f := range names {
			if k, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "resume-"), ".md")); err == nil && k >= n {
				n = k + 1
			}
		}
	}
	path := filepath.Join(dir, fmt.Sprintf("resume-%d.md", n))
	if err := writeResumeFile(path, text+"\n"); err != nil {
		return "", err
	}
	if err := writeResumeFile(filepath.Join(dir, resumeNotePending), filepath.Base(path)+"\n"); err != nil {
		return "", err
	}
	return path, nil
}

// ClearResumeNote unmarks a note an earlier resume left untaken (it was refused before it started), so that a
// resume without --note gives none; the note file itself stays as the owner's record.
func ClearResumeNote(runDir string) error {
	err := os.Remove(filepath.Join(runDir, resumeNotesDir, resumeNotePending))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// takeResumeNote returns the note marked for this resume and unmarks it; "" when there is none.
func takeResumeNote(runDir string) string {
	pending := filepath.Join(runDir, resumeNotesDir, resumeNotePending)
	b, err := os.ReadFile(pending)
	if err != nil {
		return ""
	}
	_ = os.Remove(pending)
	name := filepath.Base(strings.TrimSpace(string(b)))
	if !strings.HasPrefix(name, "resume-") || !strings.HasSuffix(name, ".md") {
		return ""
	}
	note, err := os.ReadFile(filepath.Join(runDir, resumeNotesDir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(note))
}

// writeResumeFile writes data to path through a temporary file, so a reader never sees half of it.
func writeResumeFile(path, data string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(data), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// resumeExtras is what a resume adds to its runner (v2.12): the owner's note and the packages that asked.
type resumeExtras struct {
	note  string
	asked map[core.PackageID]*resumeAsked
	// A graph run (v2.33): the package whose merge a killed wavego left half done, and what changed in the
	// RUN.tsv of a repository plan since the run's copy of it was made.
	halfMerge core.PackageID
	replanned []string
}

// resumeExtrasOf holds the resumeExtras of each runner (*runner → *resumeExtras).
var resumeExtrasOf sync.Map

func (r *runner) resumeExtra() *resumeExtras {
	v, _ := resumeExtrasOf.LoadOrStore(r, &resumeExtras{})
	return v.(*resumeExtras)
}

func (r *runner) setResumeNote(note string) { r.resumeExtra().note = strings.TrimSpace(note) }

// resumeNote is the note of the resume this runner runs (v2.12 SPEC Q5), for every session it starts or
// continues: brief.PackageInput.NoteFromOwner, brief.IntegrationInput.NoteFromOwner; "" for none.
func (r *runner) resumeNote() string { return r.resumeExtra().note }

// withResumeNote is message followed by the "A note from the owner" section of this resume's note, for a
// session that is continued with a message instead of a brief.
func (r *runner) withResumeNote(message string) string {
	if s := brief.OwnerNote(r.resumeNote()); s != "" {
		return message + "\n\n" + s
	}
	return message
}

// resumeAsked is a package of the resumed batch that asked the owner (v2.12 SPEC Q2, Q5).
type resumeAsked struct {
	session string               // the session that asked
	q       core.PkgQuestionData // what it asked, put back if its continuation never starts
	text    string               // the answer; "" while there is none
	by      string               // who answered: page, chat or cli
	file    string               // answers/<pkg>.md while the answer is not picked up; "" once pkg.answered took it
}

func (a *resumeAsked) waiting() bool  { return a != nil && a.text == "" }
func (a *resumeAsked) answered() bool { return a != nil && a.text != "" }

// resumeAnswerMessage is the message that continues a session with the owner's answer (v2.12 SPEC Q3), the
// same whether the answer came while the run went on (pollAnswers) or before a resume (continueAnswered).
func resumeAnswerMessage(answer string) string {
	return "The owner answered your question:\n\n" + strings.TrimSpace(answer) +
		"\n\nContinue the package from where you stopped. The rules and the report format are unchanged."
}

// askedOnResume finds the packages of batch n that asked the owner: those in question, answered when
// answers/<pkg>.md holds the answer, and those whose answer pkg.answered took but whose session was not
// continued before the run ended (whatever state the end left them in).
func askedOnResume(run core.Run, events []core.Event, st *core.RunState, n int, ids []core.PackageID) map[core.PackageID]*resumeAsked {
	out := map[core.PackageID]*resumeAsked{}
	for _, id := range ids {
		p := pkgIn(st, n, id)
		if p == nil {
			continue
		}
		switch p.Status {
		case core.PkgQuestion:
			a := &resumeAsked{session: p.Session.SessionID}
			if p.Question != nil {
				a.q = *p.Question
				if p.Question.Session != "" {
					a.session = p.Question.Session
				}
			}
			path := filepath.Join(run.Dir(), "answers", string(id)+".md")
			if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) != "" {
				a.text, a.file, a.by = strings.TrimSpace(string(b)), path, answeredBy(run.Dir(), questionID(run.ID(), id))
				if a.by == "" {
					a.by = core.AnsweredByCLI
				}
			}
			out[id] = a
		case core.PkgDone:
		default:
			// Answered while the run went on (pkg.answered queued it), then the run ended before its session
			// was continued: the end folds it as interrupted or left.
			if d, ok := answeredNotContinued(events, n, id); ok {
				q := lastQuestion(events, n, id)
				session := p.Session.SessionID
				if q.Session != "" {
					session = q.Session
				}
				out[id] = &resumeAsked{session: session, q: q, text: d.Text, by: d.By}
			}
		}
	}
	return out
}

// answeredNotContinued returns the last pkg.answered of package id in batch n when no session of the package
// started or ended after it.
func answeredNotContinued(events []core.Event, n int, id core.PackageID) (core.PkgAnsweredData, bool) {
	var last *core.PkgAnsweredData
	for _, e := range events {
		if e.Pkg != id || e.Batch != n {
			continue
		}
		switch e.Type {
		case core.EvPkgAnswered:
			var d core.PkgAnsweredData
			if e.Decode(&d) == nil && strings.TrimSpace(d.Text) != "" {
				last = &d
			}
		case core.EvSessionStarted, core.EvPkgFinalized, core.EvPkgQuestion:
			last = nil
		}
	}
	if last == nil {
		return core.PkgAnsweredData{}, false
	}
	return *last, true
}

// lastQuestion is the last pkg.question of package id in batch n; zero when none.
func lastQuestion(events []core.Event, n int, id core.PackageID) core.PkgQuestionData {
	var q core.PkgQuestionData
	for _, e := range events {
		if e.Type == core.EvPkgQuestion && e.Pkg == id && e.Batch == n {
			var d core.PkgQuestionData
			if e.Decode(&d) == nil {
				q = d
			}
		}
	}
	return q
}

// continueAskedHook is (*runner).continueAsked; tests replace it to see what a resume continues.
var continueAskedHook = (*runner).continueAsked

// continueAnswered continues, in its own session, package id of batch n when it asked before this resume
// and has its answer (v2.12 SPEC Q5), and reports whether it did. Called by runPackages for a package in
// mode question: an answer file not yet picked up is recorded as pkg.answered and moved to answers/done
// first, as the supervisor does with an answer that comes while it runs (Q3). The package is recorded as
// continuing, so the batch waits for its session, and continueAsked resumes it with Q3's message and the note.
func (r *runner) continueAnswered(n int, id core.PackageID) bool {
	a := r.resumeExtra().asked[id]
	if !a.answered() {
		return false
	}
	if a.file != "" {
		r.emitData(core.EvPkgAnswered, n, id, core.PkgAnsweredData{Text: a.text, By: a.by})
		if err := moveAnswerDone(a.file, id); err != nil {
			r.warn(n, id, fmt.Sprintf("cannot move the answer file %s to answers/done: %v", a.file, err))
		}
		a.file = ""
	}
	q := a.q
	q.Session = a.session
	r.askMu.Lock()
	st := r.askState()
	st.pkgs[id] = &askedPkg{n: n, q: q, continuing: true, answer: a.text}
	st.changed()
	r.askMu.Unlock()
	r.say("%s: its session %s is resumed with the owner's answer", id, a.session)
	go continueAskedHook(r, n, id, r.withResumeNote(resumeAnswerMessage(a.text)))
	return true
}

// moveAnswerDone moves answers/<pkg>.md to answers/done/<pkg>-<n>.md, n one more than the answers before it.
func moveAnswerDone(path string, id core.PackageID) error {
	done := filepath.Join(filepath.Dir(path), "done")
	if err := os.MkdirAll(done, 0o755); err != nil {
		return err
	}
	n := 1
	for {
		dst := filepath.Join(done, fmt.Sprintf("%s-%d.md", id, n))
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			return os.Rename(path, dst)
		}
		n++
	}
}
