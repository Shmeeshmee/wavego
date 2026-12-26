package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// PlanGetter is what ResolvePlan needs of the plan store; *planstore.Store has it.
type PlanGetter interface {
	Get(project, name string) (core.PlanSource, planstore.Info, error)
}

// planStore is what `wavego plan` needs of the plan store; *planstore.Store has it, tests use a fake.
type planStore interface {
	mcp.PlanStore
	Import(project, name, folder string, check func(core.PlanSource) []planstore.Problem) (planstore.Info, []planstore.Problem, error)
	Export(project, name, folder string) error
}

// ResolvePlan finds the plan a command or a tool names (v1.9 SPEC §5): "store:<name>" is the stored plan;
// a folder of the repository is the folder, as before v1.9; a plan name that is no folder is looked up in the
// store of project; a name that is both is refused with a sentence asking which. Anything else is the folder,
// so a missing one fails as it always did.
func ResolvePlan(repo core.Repo, st PlanGetter, project, arg string) (core.PlanSource, error) {
	root := repo.Root()
	arg = strings.TrimSpace(arg)
	if name, ok := strings.CutPrefix(arg, mcp.StorePrefix); ok {
		if err := planstore.ValidName(name); err != nil {
			return nil, err
		}
		if isNilGetter(st) {
			return nil, fmt.Errorf("%s: the plan store is not available", arg)
		}
		src, _, err := st.Get(project, name)
		if errors.Is(err, planstore.ErrNotFound) {
			return nil, fmt.Errorf("no stored plan %s in project %s; `wavego plan list` lists them", name, project)
		}
		if err != nil {
			return nil, err
		}
		return src, nil
	}
	dir := strings.TrimRight(arg, "/")
	folder := dir
	if !filepath.IsAbs(folder) {
		folder = filepath.Join(root, dir)
	}
	isFolder := isDirPath(folder)
	if planstore.ValidName(dir) != nil || isNilGetter(st) {
		return folderSource(root, dir), nil
	}
	src, _, err := st.Get(project, dir)
	switch {
	case err == nil && isFolder:
		return nil, core.UsageErr(fmt.Errorf("%s is both a folder of the repository and a stored plan of project %s; "+
			"say which: %s%s for the stored plan, or ./%s for the folder", dir, project, mcp.StorePrefix, dir, dir))
	case err == nil:
		return src, nil
	case isFolder || errors.Is(err, planstore.ErrNotFound):
		return folderSource(root, dir), nil
	}
	return nil, fmt.Errorf("%s is no folder of the repository, and the plan store cannot be read: %w", dir, err)
}

// folderSource is the plan folder dir (relative to root, or absolute) as a plan source.
func folderSource(root, dir string) core.PlanSource {
	if filepath.IsAbs(dir) {
		if rel, err := filepath.Rel(root, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return plan.RepoDir(root, rel)
		}
		return plan.Dir(dir)
	}
	return plan.RepoDir(root, dir)
}

// isNilGetter reports whether st is nil, also as a nil pointer in the interface.
func isNilGetter(st PlanGetter) bool {
	if st == nil {
		return true
	}
	p, ok := st.(*planstore.Store)
	return ok && p == nil
}

func isDirPath(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// openPlanStore opens the plan store of a wavego home; tests replace it with a fake.
var openPlanStore = func(home string) planStore { return planstore.Open(home) }

// projectOf names the project of a repository as runs are named: through the run store when it can, else the
// folder's name.
func projectOf(st any, root string) (string, error) {
	if p, ok := st.(interface {
		ProjectName(string) (string, error)
	}); ok {
		return p.ProjectName(root)
	}
	return filepath.Base(root), nil
}

// MCPPlans returns what the MCP server needs for stored plans: the store of home and the resolver of
// ResolvePlan for a repository path.
func MCPPlans(home string) (mcp.PlanStore, func(repo, project, arg string) (core.PlanSource, error)) {
	ps := openPlanStore(home)
	return ps, func(repo, project, arg string) (core.PlanSource, error) {
		g, err := gitx.Open(repo)
		if err != nil {
			return nil, err
		}
		return ResolvePlan(g, ps, project, arg)
	}
}

// planEnv is what `wavego plan` works with: the plan store, the project of the current repository and the
// run history (nil when it cannot be opened).
type planEnv struct {
	plans   planStore
	project string
	runs    core.Store
	close   func()
}

// openPlanEnv opens the plan store and names the project of the working directory's repository; tests
// replace it.
var openPlanEnv = func(cmd *cobra.Command) (planEnv, error) {
	cfg, err := config.Load()
	if err != nil {
		return planEnv{}, core.UsageErr(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return planEnv{}, err
	}
	repo, err := gitx.Open(cwd)
	if err != nil {
		return planEnv{}, core.UsageErr(fmt.Errorf("%w; a stored plan belongs to the project of a repository: run this inside one", err))
	}
	st, err := store.OpenWith(cfg.Home, store.Options{})
	if err != nil {
		return planEnv{}, err
	}
	project, err := projectOf(st, repo.Root())
	if err != nil {
		st.Close()
		return planEnv{}, err
	}
	repairPlans(cfg.Home, cmd.ErrOrStderr())
	return planEnv{plans: openPlanStore(cfg.Home), project: project, runs: st, close: func() { st.Close() }}, nil
}

func newPlanCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Store, show, export and remove plans kept outside the repository",
		Long: "plan manages the plan store: plans kept under wavego's home, one folder per project and plan, never\n" +
			"in a checkout. `wavego run <name> --all` starts a stored plan; when a folder of the repository has the\n" +
			"same name, say which with store:<name> or ./<name>.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newPlanPutCmd(), newPlanListCmd(), newPlanShowCmd(), newPlanExportCmd(), newPlanRemoveCmd())
	return cmd
}

// withPlanEnv opens the plan environment, runs f and closes it.
func withPlanEnv(cmd *cobra.Command, f func(e planEnv) error) error {
	e, err := openPlanEnv(cmd)
	if err != nil {
		return err
	}
	if e.close != nil {
		defer e.close()
	}
	return f(e)
}

func newPlanPutCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "put <folder> [--name N]",
		Short: "Store a plan folder as a plan (default name: the folder's name)",
		Args:  usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			folder := strings.TrimRight(args[0], "/")
			if !isDirPath(folder) {
				return core.UsageErr(fmt.Errorf("%s is not a folder; give the plan folder to store", folder))
			}
			n := name
			if n == "" {
				abs, err := filepath.Abs(folder)
				if err != nil {
					return err
				}
				n = filepath.Base(abs)
			}
			if err := planstore.ValidName(n); err != nil {
				return core.UsageErr(fmt.Errorf("%w; give --name", err))
			}
			return withPlanEnv(cmd, func(e planEnv) error {
				return planPut(cmd.OutOrStdout(), e, n, folder)
			})
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "the name to store the plan under (default: the folder's name)")
	return cmd
}

func planPut(out io.Writer, e planEnv, name, folder string) error {
	var warnings []string
	var checked core.PlanSource
	check := func(src core.PlanSource) []planstore.Problem {
		p, w := mcp.CheckPlan(src)
		warnings, checked = w, src
		return p
	}
	info, problems, err := e.plans.Import(e.project, name, folder, check)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		fmt.Fprintf(out, "%s was not stored: %d problem(s)\n", folder, len(problems))
		for _, p := range problems {
			fmt.Fprintf(out, "  %s: %s\n", p.File, p.Message)
		}
		return fmt.Errorf("plan %s not stored: fix the %d problem(s) above and put it again", name, len(problems))
	}
	var runs []store.HistoryLine
	if st, ok := e.runs.(interface{ Home() string }); ok {
		runs, _ = budget.ReadRuns(st.Home())
	}
	if o := mcp.OrderOf(checked, e.project, runs, time.Now()); o != nil {
		fmt.Fprintf(out, "stored plan %s of project %s: %d package(s), each starts when what it is after is merged\n  %s\n  %s\n",
			name, e.project, info.Packages, o.ChainLine(), o.AtOnceLine())
		warnings = append(warnings, o.Warnings()...)
	} else {
		fmt.Fprintf(out, "stored plan %s of project %s: %d package(s) in %d batch(es)\n", name, e.project, info.Packages,
			len(info.Batches))
		for i, b := range info.Batches {
			fmt.Fprintf(out, "  batch %d: %s\n", i+1, strings.Join(b, " "))
		}
	}
	for _, w := range warnings {
		fmt.Fprintf(out, "warning: %s\n", w)
	}
	fmt.Fprintf(out, "start it with `wavego run %s --all`\n", name)
	return nil
}

func newPlanListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the stored plans of this repository's project",
		Args:  usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withPlanEnv(cmd, func(e planEnv) error { return planList(cmd.OutOrStdout(), e) })
		},
	}
}

func planList(out io.Writer, e planEnv) error {
	infos, err := e.plans.List(e.project)
	if err != nil {
		return err
	}
	if len(infos) == 0 {
		fmt.Fprintf(out, "no plan is stored for project %s; `wavego plan put <folder>` stores one\n", e.project)
		return nil
	}
	fmt.Fprintf(out, "stored plans of project %s\n", e.project)
	for _, in := range infos {
		last := "never run"
		if r, ok := lastStoredRun(e.runs, e.project, in.Name); ok {
			last = fmt.Sprintf("last run %s, %s", r.ID, r.Status)
		}
		fmt.Fprintf(out, "  %-20s %3d package(s)  put %s  %s\n", in.Name, in.Packages, in.PutAt.Local().Format("2006-01-02 15:04"), last)
	}
	return nil
}

// storedRun reports whether a run of the history is a run of the stored plan project/name.
func storedRun(r core.RunSummary, project, name string) bool {
	return r.Project == project && (r.Plan == name || r.Plan == mcp.StorePrefix+name)
}

// storedInUse returns the id of a run of the stored plan that is active or waiting, "" when there is none or
// the history cannot be read. The store does not refuse Remove itself (planstore.ErrInUse is the callers').
func storedInUse(runs core.Store, project, name string) string {
	if runs == nil {
		return ""
	}
	rows, err := runs.Runs(core.RunFilter{Project: project})
	if err != nil {
		return ""
	}
	for _, r := range rows {
		switch r.Status {
		case core.RunRunning, core.RunDraining, core.RunWaiting:
			if storedRun(r, project, name) {
				return r.ID
			}
		}
	}
	return ""
}

// lastStoredRun returns the newest run of a stored plan.
func lastStoredRun(runs core.Store, project, name string) (core.RunSummary, bool) {
	if runs == nil {
		return core.RunSummary{}, false
	}
	rows, err := runs.Runs(core.RunFilter{Project: project})
	if err != nil {
		return core.RunSummary{}, false
	}
	var best core.RunSummary
	found := false
	for _, r := range rows {
		if storedRun(r, project, name) && (!found || r.Started.After(best.Started)) {
			best, found = r, true
		}
	}
	return best, found
}

func newPlanShowCmd() *cobra.Command {
	var integrate bool
	cmd := &cobra.Command{
		Use:   "show <name> [file] | --integrate",
		Short: "List a stored plan's files, print one of them, or print the built-in integration prompt",
		Args:  usageArgs(0, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if integrate {
				if len(args) > 0 {
					return core.UsageErr(errors.New("--integrate takes no plan name"))
				}
				text := brief.BuiltinIntegrate()
				if strings.TrimSpace(text) == "" {
					fmt.Fprintln(out, "this wavego has no built-in integration prompt yet; a plan brings its own INTEGRATE.md")
					return nil
				}
				fmt.Fprint(out, text)
				if !strings.HasSuffix(text, "\n") {
					fmt.Fprintln(out)
				}
				return nil
			}
			if len(args) == 0 {
				return core.UsageErr(errors.New("name the stored plan to show, or give --integrate"))
			}
			file := ""
			if len(args) == 2 {
				file = args[1]
			}
			return withPlanEnv(cmd, func(e planEnv) error { return planShow(out, e, args[0], file) })
		},
	}
	cmd.Flags().BoolVar(&integrate, "integrate", false, "print the built-in integration prompt")
	return cmd
}

func planShow(out io.Writer, e planEnv, name, file string) error {
	src, info, err := e.plans.Get(e.project, name)
	if err != nil {
		return planErr(err, e.project, name)
	}
	if file == "" {
		fmt.Fprintf(out, "stored plan %s of project %s: %d package(s), put %s\n", name, e.project, info.Packages,
			info.PutAt.Local().Format("2006-01-02 15:04"))
		if len(info.Files) == 0 {
			fmt.Fprintln(out, "  (no files)")
		}
		for _, f := range info.Files {
			fmt.Fprintf(out, "  %-32s %d bytes\n", f.Name, f.Bytes)
		}
		return nil
	}
	file = filepath.ToSlash(file)
	names, err := src.Files()
	if err != nil {
		return err
	}
	found := false
	for _, n := range names {
		found = found || n == file
	}
	if !found {
		return fmt.Errorf("the stored plan %s has no file %s; `wavego plan show %s` lists its files", name, file, name)
	}
	b, err := src.ReadFile(file)
	if err != nil {
		return err
	}
	_, err = out.Write(b)
	return err
}

func newPlanExportCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "export <name> <folder>",
		Short: "Write a stored plan's files into a new or empty folder",
		Args:  usageArgs(2, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withPlanEnv(cmd, func(e planEnv) error {
				if err := e.plans.Export(e.project, args[0], args[1]); err != nil {
					return planErr(err, e.project, args[0])
				}
				fmt.Fprintf(cmd.OutOrStdout(), "wrote the stored plan %s into %s\n", args[0], args[1])
				return nil
			})
		},
	}
}

func newPlanRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a stored plan that no run is using",
		Args:  usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withPlanEnv(cmd, func(e planEnv) error {
				if id := storedInUse(e.runs, e.project, args[0]); id != "" {
					return core.UsageErr(fmt.Errorf("%w (run %s)", planErr(planstore.ErrInUse, e.project, args[0]), id))
				}
				if err := e.plans.Remove(e.project, args[0]); err != nil {
					return planErr(err, e.project, args[0])
				}
				fmt.Fprintf(cmd.OutOrStdout(), "removed the stored plan %s of project %s\n", args[0], e.project)
				return nil
			})
		},
	}
}

// planErr says what a store error means.
func planErr(err error, project, name string) error {
	switch {
	case errors.Is(err, planstore.ErrNotFound):
		return fmt.Errorf("no stored plan %s in project %s; `wavego plan list` lists them", name, project)
	case errors.Is(err, planstore.ErrInUse):
		return fmt.Errorf("the stored plan %s has an active or waiting run; stop it first (`wavego stop`)", name)
	}
	return err
}

// ---- gc of stored plans ----

// planGC is what gc needs of the plan store.
type planGC interface {
	Old(now time.Time, keep time.Duration, lastRun func(project, name string) (ended time.Time, unfinished bool)) []planstore.Info
	Remove(project, name string) error
}

// gcPlans opens the plan store gc works on; tests replace it.
var gcPlans = func(home string) planGC { return planstore.Open(home) }

// gcStoredPlans removes (or with dryRun names) the stored plans whose last run ended more than keep ago.
func gcStoredPlans(out io.Writer, ps planGC, runs core.Store, now time.Time, keep time.Duration, dryRun bool) (int, error) {
	lastRun := func(project, name string) (time.Time, bool) {
		rows, err := runs.Runs(core.RunFilter{Project: project})
		if err != nil {
			return time.Time{}, true // unknown: keep it
		}
		var ended time.Time
		for _, r := range rows {
			if !storedRun(r, project, name) {
				continue
			}
			if r.Ended.IsZero() {
				return time.Time{}, true
			}
			if r.Ended.After(ended) {
				ended = r.Ended
			}
		}
		return ended, false
	}
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	n := 0
	var errs []error
	for _, in := range ps.Old(now, keep, lastRun) {
		if !dryRun {
			if err := ps.Remove(in.Project, in.Name); err != nil {
				errs = append(errs, fmt.Errorf("stored plan %s/%s: %w", in.Project, in.Name, err))
				continue
			}
		}
		fmt.Fprintf(out, "%s stored plan %s/%s\n", verb, in.Project, in.Name)
		n++
	}
	return n, errors.Join(errs...)
}
