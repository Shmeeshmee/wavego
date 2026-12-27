package flow

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// footprintOf, planLanes and planLanesWith are FootprintOf, Plan and PlanWith of lanes.go; tests replace them.
var (
	footprintOf   = FootprintOf
	planLanes     = Plan
	planLanesWith = PlanWith
)

// shapeOf is store.ShapeOf: a plan as an estimate sees it.
var shapeOf = store.ShapeOf

// loadPlan is plan.Load; one name for both files.
var loadPlan = plan.Load

// detachStart is detach.Start.
var detachStart = detach.Start

func detachOptions(unit string, argv []string, dir, logPath string) detach.Options {
	return detach.Options{Unit: unit, Argv: argv, Dir: dir, LogPath: logPath, Env: os.Environ()}
}

// nameRe is what a flow's name may be: it becomes the branch flow/<name>.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Create checks a new flow (SPEC F1) and, unless in.DryRun or a problem, makes the flow branch when asked
// (SPEC F5), stores the flow and starts its supervisor. Refusals are in CreateOut.Problems, one per reason;
// nothing is written when there is any. The error is for what kept the checks or the start from running.
func Create(ctx context.Context, d Deps, in CreateIn) (CreateOut, error) {
	d = withDefaults(d)
	fs, err := storeOf(d)
	if err != nil {
		return CreateOut{}, err
	}
	root := in.Repo
	if root == "" {
		root = d.Repo.Root()
	}
	now := d.Clock.Now()
	stamp := now.Format("20060102-150405")
	out := CreateOut{ID: "flow-" + stamp}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = stamp
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if !nameRe.MatchString(name) || strings.Contains(name, "..") || strings.HasSuffix(name, ".lock") {
		add("name %q: give letters, digits, '.', '_' or '-'; it names the branch flow/<name>", name)
	}

	// The plans.
	if len(in.Plans) == 0 {
		add("no plans: give the stored plans of the flow, in order")
	}
	names := make([]string, 0, len(in.Plans))
	prints := map[string]Footprint{}
	loaded := map[string]*core.Plan{}
	prefixes := map[string]string{} // prefix -> the first plan with it
	for _, raw := range in.Plans {
		n := strings.TrimPrefix(strings.TrimSpace(raw), storePrefix)
		names = append(names, n)
		if folderPlan(root, n) {
			add("plan %s is a plan folder in the repository, not a stored plan: store it with wave_plan put", n)
			continue
		}
		if d.Plans == nil {
			add("plan %s: the plan store is not available", n)
			continue
		}
		src, err := d.Plans(root, n)
		if err != nil {
			add("plan %s is not a stored plan (%v): store it with wave_plan put", n, err)
			continue
		}
		pl, err := loadPlan(src)
		if err != nil {
			add("plan %s does not load: %v", n, err)
			continue
		}
		prints[n] = footprintOf(src)
		loaded[n] = pl
		if first, ok := prefixes[pl.Prefix]; ok {
			add("plans %s and %s have the same prefix %s", first, n, pl.Prefix)
		} else {
			prefixes[pl.Prefix] = n
		}
		if d.Runs != nil {
			if r, ok, err := d.Runs.Active(root, pl.Prefix); err == nil && ok {
				status := ""
				if st, err := r.State(); err == nil {
					status = st.Status
				}
				if !runEnded(status) {
					add("plan %s has an unfinished run %s (%s): let it finish or stop it first", n, r.ID(), orUnknown(status))
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			add("plan %s is named twice", n)
		}
		seen[n] = true
	}

	// The repository.
	remote := ""
	if d.Repo != nil && !d.Repo.HasRemote() {
		add("the repository %s has no remote: a flow pushes its runs and lands their pull requests", root)
	} else {
		remote = remoteName(ctx, d.Runner, root)
	}
	// Each plan's feature branch on the remote (v2.32 SPEC S7).
	if d.Repo != nil && d.Repo.HasRemote() {
		target := remote + "/" + defaultBranch(ctx, d.Runner, root, remote)
		checked, fetched := map[string]bool{}, false
		for _, n := range names {
			pl := loaded[n]
			if pl == nil || checked[pl.Prefix] {
				continue
			}
			checked[pl.Prefix] = true
			feature := "feat/" + pl.Prefix
			from := target // the run cuts a missing branch from the flow's target, made from the default branch
			if d.Repo.BranchExists(feature) {
				from = feature
			}
			warning, err := gitx.CheckRemoteBranch(d.Repo, feature, from)
			if err != nil && from == target {
				// What is known here of the target may be old: a branch that was merged into it is no clash.
				if !fetched {
					fetched = true
					if ferr := gitFetch(ctx, d.Runner, root, remote, defaultBranch(ctx, d.Runner, root, remote)); ferr != nil {
						fmt.Fprintf(d.Out, "warning: %v\n", ferr)
					}
				}
				warning, err = gitx.CheckRemoteBranch(d.Repo, feature, from)
			}
			if err != nil {
				add("plan %s: %v", n, err)
			}
			if warning != "" {
				fmt.Fprintf(d.Out, "warning: plan %s: %s\n", n, warning)
				break // the remote is one for all plans
			}
		}
	}
	if d.Forge == nil {
		add("no forge: a flow lands pull requests through gh")
	} else if login, err := d.Forge.Me(); err != nil || login == "" {
		why := "it names nobody"
		if err != nil {
			why = firstLine(err.Error())
		}
		add("gh is not signed in (%s): run `gh auth login`", why)
	}
	if flows, err := fs.List(root); err != nil {
		return CreateOut{}, fmt.Errorf("list the flows of %s: %w", root, err)
	} else {
		for _, f := range flows {
			if f.Status != FlowFinished {
				add("flow %s of this repository has not ended (%s): stop it, or let it finish", f.ID, orUnknown(f.Status))
			}
		}
	}

	// The target.
	def := defaultBranch(ctx, d.Runner, root, remote)
	out.Target = def
	if in.Branch {
		out.Target = "flow/" + name
		if remote != "" && nameRe.MatchString(name) && branchExists(ctx, d.Runner, root, remote, out.Target) {
			add("the branch %s exists already: give the flow another name", out.Target)
		}
	}

	if len(problems) > 0 {
		out.Problems = problems
		return out, nil
	}
	out.Lanes = planLanesWith(names, prints, d.Cfg.Flow.SharedOK)
	out.Skipped = skippedOf(names, prints)
	if in.DryRun {
		out.Estimates = estimates(d, projectOf(d, root), names, loaded, out.Lanes, now)
		return out, nil
	}

	if in.Branch {
		if err := gitFetch(ctx, d.Runner, root, remote, def); err != nil {
			return out, err
		}
		// Pushed from the remote's default branch: never forced, and the main folder is not touched.
		ref := "refs/remotes/" + remote + "/" + def + ":refs/heads/" + out.Target
		if _, stderr, code, err := d.Runner.Run(ctx, root, "git", "push", "--quiet", remote, ref); err != nil || code != 0 {
			why := firstLine(stderr)
			if err != nil {
				why = err.Error()
			}
			return out, fmt.Errorf("make the flow branch %s from %s/%s: %s", out.Target, remote, def, orUnknown(why))
		}
		if err := gitFetch(ctx, d.Runner, root, remote, out.Target); err != nil {
			return out, err
		}
	}

	project := projectOf(d, root)
	m := Meta{ID: out.ID, Name: name, Project: project, Repo: root, Plans: names, Target: out.Target,
		Branch: in.Branch, Default: def, Created: now}
	if err := fs.Create(m); err != nil {
		return out, fmt.Errorf("store flow %s: %w", out.ID, err)
	}
	if err := emit(d, fs, project, out.ID, "flow.created", "", createdData{Deps: depsOrEmpty(out.Lanes.Deps), Why: out.Lanes.Why}); err != nil {
		return out, err
	}
	if err := startSupervisor(d, fs.Dir(project, out.ID), root, out.ID); err != nil {
		return out, err
	}
	return out, nil
}

// estimates is the estimate of each plan and of the flow (v2.21 SPEC E1, E2), the plans laid in the lanes the
// dry run found, each over the session limit (memory.max_sessions); nil when the run store does not estimate.
func estimates(d Deps, project string, names []string, loaded map[string]*core.Plan, l Lanes, at time.Time) *Estimates {
	est, ok := d.Runs.(core.Estimator)
	if !ok || est == nil {
		return nil
	}
	index := make(map[string]int, len(names))
	shapes := make([]core.PlanShape, len(names))
	for i, n := range names {
		index[n] = i
		shapes[i] = shapeOf(loaded[n], project, d.Cfg.Memory.MaxSessions)
		shapes[i].PRs = 1 // a flow runs every plan with "--pr plan": one pull request, one land
	}
	lanes := make([][]int, 0, len(l.Lanes))
	for _, lane := range l.Lanes {
		ix := make([]int, 0, len(lane))
		for _, n := range lane {
			if i, ok := index[n]; ok {
				ix = append(ix, i)
			}
		}
		lanes = append(lanes, ix)
	}
	per, total := est.EstimateFlow(shapes, lanes, at)
	out := &Estimates{Plans: make([]PlanEstimate, len(names)), Total: total}
	for i, n := range names {
		out.Plans[i].Plan = n
		if i < len(per) {
			out.Plans[i].Estimate = per[i]
		}
	}
	return out
}

// depsOrEmpty keeps "no dependency" apart from "not recorded" in flow.created.
func depsOrEmpty(m map[string][]string) map[string][]string {
	if m == nil {
		return map[string][]string{}
	}
	return m
}

// folderPlan says whether name is a plan folder of the repository: a path, or a folder with a RUN.tsv.
func folderPlan(root, name string) bool {
	if name == "" || filepath.IsAbs(name) || strings.ContainsAny(name, `/\`) {
		return true
	}
	_, err := os.Stat(filepath.Join(root, name, plan.RunFile))
	return err == nil
}

// defaultBranch is the repository's default branch: <remote>/HEAD, else main (SPEC F5).
func defaultBranch(ctx context.Context, r core.Runner, root, remote string) string {
	if remote == "" {
		return "main"
	}
	out, _, code, err := r.Run(ctx, root, "git", "symbolic-ref", "--quiet", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil || code != 0 {
		return "main"
	}
	b := strings.TrimPrefix(strings.TrimSpace(out), remote+"/")
	if b == "" || strings.Contains(b, " ") {
		return "main"
	}
	return b
}

// branchExists says whether branch is a local branch or a branch of the remote.
func branchExists(ctx context.Context, r core.Runner, root, remote, branch string) bool {
	if _, _, code, err := r.Run(ctx, root, "git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil && code == 0 {
		return true
	}
	out, _, code, err := r.Run(ctx, root, "git", "ls-remote", "--heads", remote, "refs/heads/"+branch)
	return err == nil && code == 0 && strings.TrimSpace(out) != ""
}

// projectOf is the project of the repository as wavego's run store names it, else its folder name.
func projectOf(d Deps, root string) string {
	if p, ok := d.Runs.(interface{ ProjectName(string) (string, error) }); ok {
		if name, err := p.ProjectName(root); err == nil && name != "" {
			return name
		}
	}
	return filepath.Base(root)
}
