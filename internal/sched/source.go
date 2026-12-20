package sched

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
)

// planFolder is the run folder's copy of the plan (v1.9 SPEC §4): written when the run starts, for both kinds
// of plan. For a repository plan the purge archives the folder into it again at the finish.
const planFolder = "plan"

// The run.json options that record a stored plan; a repository plan records neither, as before v1.9.
const (
	optPlanKind = "plan_kind"
	optPlanName = "plan_name"
)

// The seams tests replace: the briefs. The branch of a stored plan is made with its run checkout (v2.11 SPEC R1).
var (
	packageBrief     = brief.Package
	integrationBrief = brief.Integration
)

// frozen is a run folder's copy of a stored plan: read from <run>/plan, with the stored plan's kind and name.
type frozen struct {
	core.PlanSource
	name string
}

func (f frozen) Kind() string { return core.PlanStore }
func (f frozen) Name() string { return f.name }

// frozenSource is the copy of the stored plan name in the run folder runDir.
func frozenSource(runDir, name string) core.PlanSource {
	return frozen{PlanSource: plan.Dir(filepath.Join(runDir, planFolder)), name: name}
}

// stored reports whether the run's plan is a stored plan.
func (r *runner) stored() bool { return r.src != nil && r.src.Kind() == core.PlanStore }

// planCopy is the run folder's copy of the plan, given to every session.
func (r *runner) planCopy() string { return filepath.Join(r.run.Dir(), planFolder) }

// briefPlanDir is the plan folder a brief names: the run folder's copy for a stored plan; "" for a repository
// plan, whose briefs name its folder as before.
func (r *runner) briefPlanDir(runDir string) string {
	if r.stored() {
		return filepath.Join(runDir, planFolder)
	}
	return ""
}

// addDirs are the --add-dir folders of a package session: its package folder and, for a stored plan, the run
// folder's copy of the plan; a repository plan is in the worktree already, so its sessions start as before.
func (r *runner) addDirs(pkgDir string) []string {
	if r.stored() {
		return []string{pkgDir, r.planCopy()}
	}
	return []string{pkgDir}
}

// storedPlan returns the stored plan project/name: Deps.Plans, else the plan store under the config's home.
func (d Deps) storedPlan(project, name string) (core.PlanSource, error) {
	if d.Plans != nil {
		return d.Plans(project, name)
	}
	src, _, err := planstore.Open(d.Cfg.Home).Get(project, name)
	return src, err
}

// runSource returns the source of the plan of an existing run: its frozen copy for a stored plan, nil for a
// repository plan (which is read from its folder, as before).
func runSource(run core.Run) core.PlanSource {
	o := runOptions(run.Dir())
	if o[optPlanKind] != core.PlanStore {
		return nil
	}
	return frozenSource(run.Dir(), o[optPlanName])
}

// snapshot copies every file of src into <runDir>/plan, replacing what was there; a failure leaves the old
// copy in place.
func snapshot(src core.PlanSource, runDir string) error {
	files, err := src.Files()
	if err != nil {
		return fmt.Errorf("list the files of the plan %s: %w", src.Name(), err)
	}
	dst := filepath.Join(runDir, planFolder)
	tmp := dst + ".new"
	_ = os.RemoveAll(tmp)
	for _, f := range files {
		data, err := src.ReadFile(f)
		if err != nil {
			_ = os.RemoveAll(tmp)
			return fmt.Errorf("read %s of the plan %s: %w", f, src.Name(), err)
		}
		p := filepath.Join(tmp, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			_ = os.RemoveAll(tmp)
			return err
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			_ = os.RemoveAll(tmp)
			return err
		}
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	if err := os.RemoveAll(dst); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// sourceLine is the dry run's line on where the plan comes from.
func sourceLine(src core.PlanSource) string {
	if src.Kind() == core.PlanStore {
		return fmt.Sprintf("plan: the stored plan %s, in %s (copied into the run folder when the run starts)", src.Name(), src.Path())
	}
	return fmt.Sprintf("plan: the repository folder %s (%s)", src.Name(), src.Path())
}

// wiring returns the `wiring:` notes of the reports of batch n's packages, word for word, each as
// "<pkg>: wiring: <text>"; a note that says only "none" is left out.
func (r *runner) wiring(n int) []string {
	var out []string
	for _, id := range r.batches[n-1] {
		b, err := os.ReadFile(filepath.Join(r.run.PkgDir(id), "report.md"))
		if err != nil {
			continue
		}
		out = append(out, wiringLines(id, string(b))...)
	}
	return out
}

// wiringLines returns the wiring: lines of one report, a list marker before them dropped.
func wiringLines(id core.PackageID, report string) []string {
	var out []string
	for _, l := range strings.Split(report, "\n") {
		t := strings.TrimSpace(l)
		for _, m := range []string{"- ", "* "} {
			t = strings.TrimSpace(strings.TrimPrefix(t, m))
		}
		if len(t) < len("wiring:") || !strings.EqualFold(t[:len("wiring:")], "wiring:") {
			continue
		}
		rest := strings.TrimSpace(t[len("wiring:"):])
		if rest == "" || strings.EqualFold(strings.TrimRight(rest, "."), "none") {
			continue
		}
		out = append(out, string(id)+": "+t)
	}
	return out
}
