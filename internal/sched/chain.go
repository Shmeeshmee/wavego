package sched

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// chainPoll is how often a waiting run reads the state of the run it waits for (v1.2 INTERFACES §5).
var chainPoll = 5 * time.Second

// prepareWaiting checks and loads a run started with --after (v1.2 SPEC §4). The main checkout may be busy
// with the earlier run, so only what holds now is checked: the run waited for, its single waiter, the plan
// on the run's branch, and that branch.
func prepareWaiting(d Deps, o Options) (*runner, string, error) {
	d = onMain(withDefaults(d))
	if err := checkBaseFrom(d, o); err != nil {
		return nil, "", err
	}
	r := newRunner(d, o)
	pred, err := Locate(d, o.After, false)
	if err != nil {
		return nil, "", err
	}
	if id, err := waiterOf(d, pred); err != nil {
		return nil, "", err
	} else if id != "" {
		return nil, "", core.UsageErr(fmt.Errorf("run %s is already waited on by run %s; a run can be waited on by one run only "+
			"(wait for %s instead, or stop it with `wavego stop %s`)", pred, id, id, id))
	}
	stored := o.Source != nil && o.Source.Kind() == core.PlanStore
	if stored {
		// A stored plan is read from the store, never from a branch (v2.0 SPEC §2).
		p, err := plan.Load(o.Source)
		if err != nil {
			return nil, "", core.UsageErr(err)
		}
		r.plan, r.src = p, o.Source
	} else {
		p, err := loadPlanOn(d, r.root, o.PlanDir, o.Branch)
		if err != nil {
			return nil, "", core.UsageErr(err)
		}
		r.plan, r.src = p, plan.RepoDir(r.root, p.Dir)
	}
	p := r.plan
	branch := o.Branch
	if branch == "" {
		branch = "feat/" + p.Prefix
	}
	exists := d.Repo.BranchExists(branch)
	if !exists && !stored {
		return nil, "", core.UsageErr(fmt.Errorf("the branch %s does not exist; commit the plan %s on it first (or name its branch with --branch)",
			branch, p.Dir))
	}
	r.feature = branch
	if err := r.choose(o, stored); err != nil {
		return nil, "", err
	}
	if err := r.checkActive(); err != nil {
		return nil, "", err
	}
	// What it would push: its branch (or the base it is cut from) with the earlier run's branch merged.
	tips := []string{branch}
	if !exists {
		tips[0] = cutFrom(o, p.Base)
	}
	if run, err := d.Store.OpenRun(pred); err == nil {
		if st, err := run.State(); err == nil {
			tips = append(tips, st.Feature)
		}
	}
	known := len(r.notes)
	if err := r.checkRemote(tips...); err != nil {
		return nil, "", err
	}
	for _, n := range r.notes[known:] {
		fmt.Fprintf(d.Out, "warning: %s\n", n)
	}
	if stored && !exists {
		// The wait needs a branch to merge into: it is cut from the plan's base branch, as a start would cut it
		// (v2.11 SPEC R1), once every check has passed. Nothing is committed on it.
		from := p.Base
		if from == "" {
			from = "HEAD"
		}
		head, err := d.Repo.Head(from)
		if err != nil {
			return nil, "", core.UsageErr(fmt.Errorf("the base %s has no commit to cut %s from: %v", from, branch, err))
		}
		if err := d.Repo.SetBranch(branch, head); err != nil {
			return nil, "", fmt.Errorf("create the branch %s of the waiting run: %w", branch, err)
		}
		fmt.Fprintf(d.Out, "created %s from %s for the stored plan %s; the plan is kept outside the repository, so nothing is committed\n",
			branch, shortHash(head), o.Source.Name())
	}
	return r, pred, nil
}

// shortHash is a commit's first 7 characters.
func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}

// pendingStored names the stored plan of a waiting run that has not read it yet: a kind and a name, and no
// files until startAfterWait reads the stored plan.
type pendingStored struct{ name string }

func (p pendingStored) Kind() string                    { return core.PlanStore }
func (p pendingStored) Name() string                    { return p.name }
func (p pendingStored) Path() string                    { return "" }
func (p pendingStored) ReadFile(string) ([]byte, error) { return nil, fs.ErrNotExist }
func (p pendingStored) Files() ([]string, error)        { return nil, nil }

// waitingStored returns the name of the stored plan of a waiting run: from its request (v2.0 INTERFACES §2),
// else from its run.json; "" for a repository plan.
func waitingStored(run core.Run, req superviseReq) string {
	if req.PlanKind != "" {
		if req.PlanKind == core.PlanStore {
			return req.PlanName
		}
		return ""
	}
	if o := runOptions(run.Dir()); o[optPlanKind] == core.PlanStore {
		return o[optPlanName]
	}
	return ""
}

// loadPlanOn reads the plan's RUN.tsv from branch when one is named and it is there, else from the main
// checkout.
func loadPlanOn(d Deps, root, planDir, branch string) (*core.Plan, error) {
	dir := relTo(root, planDir)
	if branch != "" {
		out, _, code, err := d.Runner.Run(context.Background(), root, "git", "show", branch+":"+path.Join(dir, plan.RunFile))
		if err == nil && code == 0 {
			p, perr := plan.Parse([]byte(out))
			if perr != nil {
				return nil, fmt.Errorf("%s:%s/%s: %w", branch, dir, plan.RunFile, perr)
			}
			p.Dir = dir
			return p, nil
		}
	}
	p, err := plan.Load(plan.RepoDir(root, dir))
	if err != nil && branch == "" {
		return nil, fmt.Errorf("%v; when the plan is committed only on its own branch, name it with --branch", err)
	}
	return p, err
}

// waiterOf returns the run that waits for run pred, or "".
func waiterOf(d Deps, pred string) (string, error) {
	runs, err := d.Store.Runs(core.RunFilter{Repo: d.Repo.Root()})
	if err != nil {
		return "", err
	}
	for _, s := range runs {
		if s.ID == pred || (s.Status != core.RunWaiting && s.Status != "") {
			continue
		}
		run, err := d.Store.OpenRun(s.ID)
		if err != nil {
			continue
		}
		if st, err := run.State(); err == nil && st.Status == core.RunWaiting && st.After == pred {
			return s.ID, nil
		}
	}
	return "", nil
}

// startWaiting creates a run that waits for another: status waiting, and run.waiting in its events.
func startWaiting(d Deps, o Options) (string, error) {
	r, pred, err := prepareWaiting(d, o)
	if err != nil {
		return "", err
	}
	if err := r.create(); err != nil {
		return "", err
	}
	r.emitData(core.EvRunWaiting, 0, "", core.RunWaitingData{After: pred, Branch: r.feature})
	o.After = pred
	if err := writeSupervise(r.run.Dir(), newSuperviseReq(false, o)); err != nil {
		return "", err
	}
	return r.id, nil
}

// Cancel ends a waiting run as cancelled with the reason; its supervisor sees it on its next look and exits.
// `wavego stop` calls it for a waiting run.
func Cancel(d Deps, runID, reason string) error {
	run, err := d.Store.OpenRun(runID)
	if err != nil {
		return core.UsageErr(err)
	}
	st, err := run.State()
	if err != nil {
		return err
	}
	if st.Status != core.RunWaiting {
		return core.UsageErr(fmt.Errorf("run %s is %s, not waiting; only a waiting run can be cancelled", runID, st.Status))
	}
	return cancelRun(d, run, st, reason)
}

func cancelRun(d Deps, run core.Run, st core.RunState, reason string) error {
	if err := run.Emit(core.NewEvent(core.EvRunCancelled, core.RunCancelledData{Reason: reason})); err != nil {
		return err
	}
	if st.Prefix == "" {
		st.Prefix = prefixOfRun(run.ID())
	}
	if a, ok, err := d.Store.Active(d.Repo.Root(), st.Prefix); err == nil && ok && a.ID() == run.ID() {
		_ = d.Store.ClearActive(d.Repo.Root(), st.Prefix)
	}
	return nil
}

// cancelledError is the error of a waiting run that was cancelled.
type cancelledError struct{ id, reason string }

func (e *cancelledError) Error() string {
	return fmt.Sprintf("run %s cancelled: %s; nothing was started", e.id, e.reason)
}

// Unwrap returns core.ErrStopped.
func (e *cancelledError) Unwrap() error { return core.ErrStopped }

// superviseWaiting waits, in the detached supervisor, for the run o.After to end (v1.2 SPEC §4). When it
// finished, the run's own run checkout is made or reused on its branch, the earlier run's feature branch is
// merged there (v2.11 SPEC R4), and the run starts in it; else the run is cancelled with the reason.
func superviseWaiting(ctx context.Context, d Deps, run core.Run, o Options) error {
	d = withDefaults(d)
	cancel := func(reason string) error {
		st, _ := run.State()
		if st.Status == core.RunWaiting {
			if err := cancelRun(d, run, st, reason); err != nil {
				return err
			}
		}
		fmt.Fprintf(d.Out, "run %s cancelled: %s\n", run.ID(), reason)
		return &cancelledError{id: run.ID(), reason: reason}
	}
	in := d.Interrupts
	for {
		st, err := run.State()
		if err != nil {
			return err
		}
		if st.Status != core.RunWaiting {
			reason := st.Reason
			if reason == "" {
				reason = "it is " + st.Status
			}
			return &cancelledError{id: run.ID(), reason: reason}
		}
		why, ready, err := predecessorEnded(d, o.After)
		if err != nil {
			return cancel(err.Error())
		}
		if why != "" {
			return cancel(why)
		}
		if ready != "" {
			pfx := st.Prefix
			if pfx == "" {
				pfx = prefixOfRun(run.ID())
			}
			co, why := mergeCheckout(d, pfx, st.AfterBranch, o.After, ready)
			if co == nil {
				return cancel(why)
			}
			return startAfterWait(ctx, d, run, o, co, st.AfterBranch)
		}
		select {
		case <-ctx.Done():
			return cancel("the supervisor was stopped while the run waited")
		case i, ok := <-in:
			if !ok {
				in = nil
				continue
			}
			by := i.By
			if by == "" {
				by = "signal"
			}
			return cancel(fmt.Sprintf("stopped by %s while it waited for run %s", by, o.After))
		case <-d.Clock.After(chainPoll):
		}
	}
}

// predecessorEnded looks at run pred: why not empty, it ended without finishing; feature not empty, it
// finished and its supervisor has exited, and feature is its feature branch; both empty, it has not ended.
func predecessorEnded(d Deps, pred string) (why, feature string, err error) {
	run, err := d.Store.OpenRun(pred)
	if err != nil {
		return "", "", fmt.Errorf("the run %s it waits for cannot be read: %v", pred, err)
	}
	events, err := run.Events()
	if err != nil {
		return "", "", fmt.Errorf("the run %s it waits for cannot be read: %v", pred, err)
	}
	st := core.Fold(events)
	if st.Status == core.RunWaiting {
		return "", "", nil // a chain: it waits itself
	}
	// A run has ended only when its supervisor has exited (v1.2 SPEC §5).
	if sd, at, ok := lastStarted(events); ok && alive(sd.PID, at) {
		return "", "", nil
	}
	switch st.Status {
	case core.RunFinished:
		if st.Feature == "" {
			return fmt.Sprintf("run %s finished but names no feature branch to merge", pred), "", nil
		}
		return "", st.Feature, nil
	case core.RunRunning, core.RunDraining, "":
		if on, _ := runAlive(run); on {
			return "", "", nil
		}
		return fmt.Sprintf("run %s did not finish: its supervisor is gone", pred), "", nil
	}
	why = fmt.Sprintf("run %s ended as %s", pred, st.Status)
	if st.Reason != "" {
		why += ": " + st.Reason
	}
	return why, "", nil
}

// mergeInRunCheckout makes or reuses the waiting run's run checkout on branch (v2.11 SPEC R1, R4) and merges
// the earlier run's feature branch into it there with --no-ff; the main checkout is not looked at unless branch
// is checked out in it. It returns the run checkout, or why it could not.
func mergeInRunCheckout(d Deps, prefix, branch, pred, feature string) (work, why string) {
	co, why := mergeCheckout(d, prefix, branch, pred, feature)
	if co == nil {
		return "", why
	}
	return co.Path, ""
}

// mergeCheckout is mergeInRunCheckout returning the run.checkout data of the checkout it merged in: its path,
// whether it was made now, and whether it is the main checkout (v2.11 SPEC R1).
func mergeCheckout(d Deps, prefix, branch, pred, feature string) (*core.RunCheckoutData, string) {
	if !d.Repo.BranchExists(branch) {
		return nil, fmt.Sprintf("the branch %s no longer exists", branch)
	}
	pl, err := placeRun(d, prefix, branch, "", false, false, "start", nil)
	if err != nil {
		return nil, fmt.Sprintf("%v; nothing was merged", err)
	}
	work, created, shared := pl.path, pl.created, pl.shared
	if shared {
		fmt.Fprintln(d.Out, sharedLine(branch))
	}
	if created {
		fmt.Fprintf(d.Out, "made the run checkout %s on %s\n", work, branch)
	}
	wr := d.Repo.At(work)
	tracked, untracked, err := wr.Dirty("")
	if err != nil {
		return nil, fmt.Sprintf("the run checkout %s cannot be checked: %v", work, err)
	}
	if n := len(tracked) + len(untracked); n > 0 {
		return nil, fmt.Sprintf("the run checkout %s is not clean (%d files: %s); nothing was merged",
			work, n, short(append(tracked, untracked...)))
	}
	msg := fmt.Sprintf("Merge %s (run %s) into %s", feature, pred, branch)
	if err := wr.Merge(feature, msg); err != nil {
		return nil, fmt.Sprintf("merging %s into %s in %s failed, and the merge was aborted: %v", feature, branch, work, err)
	}
	fmt.Fprintf(d.Out, "run %s finished; %s is merged into %s in %s\n", pred, feature, branch, work)
	return &core.RunCheckoutData{Path: work, Created: created, Shared: shared}, ""
}

// startAfterWait runs a waiting run in its run checkout co, on branch with the earlier run merged; the run
// writes run.checkout for it after run.started (v2.11 SPEC R1).
func startAfterWait(ctx context.Context, d Deps, run core.Run, o Options, co *core.RunCheckoutData, branch string) error {
	work := co.Path
	var err error
	if o.Source != nil && o.Source.Kind() == core.PlanStore {
		// The stored plan as it is now (v2.0 SPEC §2); copyPlan freezes it into the run folder below.
		o.Source, err = d.storedPlan(projectOf(run.Dir()), o.Source.Name())
	} else {
		// A repository plan is committed on the run's branch, so it is read from the run checkout.
		o.Source = planIn(d.Repo.Root(), work, o.PlanDir)
	}
	var r *runner
	if err == nil {
		r, err = prepare(d, o, false)
	}
	if err == nil {
		r.work, r.feature, r.co = work, branch, co
		// The remote branch may have been taken while the run waited.
		err = r.checkRemote(branch)
	}
	if err != nil {
		st, _ := run.State()
		reason := fmt.Sprintf("the plan cannot start: %v", err)
		if cerr := cancelRun(withDefaults(d), run, st, reason); cerr != nil {
			return cerr
		}
		return &cancelledError{id: run.ID(), reason: reason}
	}
	r.run, r.id, r.project = run, run.ID(), projectOf(run.Dir())
	if co.Shared {
		r.coLine = sharedLine(branch)
	} else {
		r.coLine = fmt.Sprintf("the run works in its run checkout %s on %s; your folder is not touched", work, branch)
	}
	if err := r.copyPlan(); err != nil {
		return err
	}
	return r.loop(ctx, 1, nil)
}

// IsCancelled reports whether err is the error of a cancelled waiting run.
func IsCancelled(err error) bool {
	var c *cancelledError
	return errors.As(err, &c)
}

// notifyCancelled tells a person that a waiting run was cancelled (v1.3 SPEC §5), after run.cancelled.
func notifyCancelled(d Deps, run core.Run, o Options, err error) {
	st, _ := run.State()
	reason := st.Reason
	if reason == "" {
		var c *cancelledError
		if errors.As(err, &c) {
			reason = c.reason
		}
	}
	m := notify.Message{Kind: core.RunCancelled, RunID: run.ID(), Project: projectOf(run.Dir()), Plan: relTo(d.Repo.Root(), o.PlanDir),
		Status: core.RunCancelled, Reason: reason, ReportPath: filepath.Join(run.Dir(), reportFile)}
	for _, b := range o.Batches {
		m.Total += len(b)
	}
	emit := func(e core.Event) { _ = run.Emit(e) }
	sendNotify(context.Background(), d, m, emit, func(string, ...any) {})
}
