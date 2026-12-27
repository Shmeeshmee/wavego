package sched

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/models"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/scaffold"
	"github.com/Shmeeshmee/wavego/internal/session"
	sharedsvc "github.com/Shmeeshmee/wavego/internal/shared"
	"github.com/Shmeeshmee/wavego/internal/startorder"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// dryRun prints what a run would do and changes nothing: batches, settings, memory and admission, the
// commands, and each brief's size.
func (r *runner) dryRun() error {
	w := r.d.Out
	project := filepath.Base(r.root)
	runDir := filepath.Join(r.d.Cfg.Home, "projects", project, "runs", r.plan.Prefix+"-<date>-<time>")
	fmt.Fprintf(w, "dry run of %s (prefix %s) in %s; nothing changes\n", r.plan.Dir, r.plan.Prefix, r.root)
	fmt.Fprintln(w, sourceLine(r.src))
	if r.prepared != "" {
		fmt.Fprintln(w, r.prepared)
	}
	fmt.Fprintf(w, "feature branch %s, at most %d session(s) at once, pull requests: %s\n", r.feature, r.max, r.pr)
	if r.coLine != "" {
		fmt.Fprintf(w, "checkout: %s\n", r.coLine)
	}
	for _, n := range r.notes {
		fmt.Fprintf(w, "warning: %s\n", n)
	}
	avail, haveAvail := int64(0), false
	if r.d.Mem != nil {
		if a, err := r.d.Mem.Available(); err == nil {
			avail, haveAvail = a, true
		}
	}
	reserve := r.d.Cfg.Memory.Reserve
	estimates, _ := r.d.Queue.Estimates()
	sh, hint := r.dryRunShared(estimates, project)
	below := r.below(config.UsePackage)
	defModel := r.plan.ResolveFrom("", below).Model // the plan's "# model:", else the setting
	var pins []string
	var off, tooBig []string
	hist, _ := budget.ReadHistory(r.d.Cfg.Home)
	histProject := r.historyProject(project)
	for i, ids := range r.batches {
		n := i + 1
		if r.plan.Graph {
			fmt.Fprintf(w, "\npackages: %s\n", joinIDs(ids))
		} else {
			fmt.Fprintf(w, "\nbatch %d: %s\n", n, joinIDs(ids))
		}
		for _, id := range ids {
			pk, _ := r.plan.Package(id)
			set := r.plan.ResolveFrom(id, below)
			pins = addPin(pins, set, "package "+string(id), "the plan's header")
			typ := plan.TypeOf(r.plan, id)
			line := fmt.Sprintf("  %-8s model %s (%s), effort %s, type %s", id, orDefault(set.Model), set.ModelFrom, orDefault(set.Effort), typeText(typ))
			if set.Model != defModel {
				off = append(off, fmt.Sprintf("  %-8s model %s instead of %s (type %s)", id, orDefault(set.Model), orDefault(defModel), typeText(typ)))
			}
			if set.Effort != "" && config.CheckEffort(set.Effort) != nil {
				line += " (the claude command does not know this effort and would ignore it)"
			}
			if pk.Hold && !r.o.Unhold {
				if r.plan.Graph {
					line += "; on hold: neither it nor what waits on it starts"
				} else {
					line += "; on hold: the run stops before this batch"
				}
			}
			fmt.Fprintln(w, line)
			svc := r.pkgServices(id)
			est := r.d.Queue.Estimate(project, core.KindPackage, svc.class, r.plan.MemEstimate)
			if svc.set {
				fmt.Fprintf(w, "    services %s, class %s\n", servicesText(svc.names), svc.class)
			}
			fmt.Fprintf(w, "    memory estimate %s (%s); %s\n", config.FormatSize(est),
				r.estimateSource(estimates, project, core.KindPackage, svc.class),
				admission(est, avail, reserve, haveAvail, r.o.Force))
			r.dryRunStack(estimates, project, svc, sh)
			wt := r.d.Repo.WorktreePath(r.plan.Prefix, id)
			branch := r.d.Repo.WorktreeBranch(r.plan.Prefix, id)
			fmt.Fprintf(w, "    git worktree add -b %s %s %s (or reuse it)\n", branch, wt, r.feature)
			dir := filepath.Join(runDir, "packages", string(id))
			out, err := packageBrief(brief.PackageInput{Plan: r.plan, Pkg: pk, RepoRoot: r.root, Worktree: wt, Branch: branch,
				ReportPath: filepath.Join(dir, "report.md"), BriefPath: filepath.Join(dir, "brief.md"), NotesFile: r.o.Notes[id],
				InlineFile: r.d.Cfg.Run.InlineFile, InlineTotal: r.d.Cfg.Run.InlineTotal,
				Source: r.src, PlanDir: r.briefPlanDir(runDir), NoProgress: r.stored(),
				SessionContainers: r.cfg().Containers.Mode == modeSession, Shared: sh})
			if err != nil {
				fmt.Fprintf(w, "    brief: %v\n", err)
				continue
			}
			spec := core.SessionSpec{Kind: core.KindPackage, Name: "wavego-" + r.plan.Prefix + "-" + string(id), Dir: wt,
				Prompt: "<prompt>", Settings: set.Settings, SessionID: "<uuid>", AddDirs: dryAddDirs(r, dir, runDir),
				StrictMCP: r.strictMCP()}
			args, _ := session.Args(session.Installed, spec)
			fmt.Fprintf(w, "    brief %d bytes, prompt %d bytes\n    %s %s\n", len(out.Brief), len(out.Prompt), r.d.Cfg.Claude, strings.Join(args, " "))
			b := budget.Estimate(pk, r.plan, histProject, max(out.BytesWithInlined, out.Bytes), hist)
			fmt.Fprintf(w, "    %s\n", budget.Line(id, typ, b))
			if msg := budget.TooBig(id, typ, b, r.d.Cfg.Run.TurnTooBig, budget.Typical(histProject, typ, hist)); msg != "" {
				tooBig = append(tooBig, msg)
			}
		}
		set := r.integrationSettings()
		header := "the plan's header"
		if r.plan.Integrate.Model != "" {
			header = "the plan's integrate-model"
		}
		pins = addPin(pins, set, "", header)
		where := r.plan.Dir
		if r.stored() {
			where = r.src.Path()
		}
		prompt := "from " + where + "/INTEGRATE.md"
		if _, builtin, err := brief.IntegratePrompt(r.src, 1); err == nil && builtin {
			prompt = "built-in"
		}
		what := "integration"
		if r.plan.Graph {
			what = "finishing session"
		}
		fmt.Fprintf(w, "  %s in %s: model %s (%s), effort %s, prompt %s\n", what, r.work, orDefault(set.Model), set.ModelFrom,
			orDefault(set.Effort), prompt)
		if svc := r.integrationServices(); svc.set {
			est := r.d.Queue.Estimate(project, core.KindIntegration, svc.class, r.plan.MemEstimate)
			fmt.Fprintf(w, "    services %s, class %s, memory estimate %s (%s)\n", servicesText(svc.names), svc.class,
				config.FormatSize(est), r.estimateSource(estimates, project, core.KindIntegration, svc.class))
			r.dryRunStack(estimates, project, svc, sh)
		}
		if !r.o.NoPush && r.d.Repo.HasRemote() {
			fmt.Fprintf(w, "  git push %s\n", r.feature)
			if r.pr == core.PRBatch {
				fmt.Fprintf(w, "  pull request %s\n", batchBranch(r.plan.Prefix, n))
			}
		}
	}
	if r.pr == core.PRPlan && !r.o.NoPush && r.d.Repo.HasRemote() {
		fmt.Fprintf(w, "\npull request %s -> %s\n", r.feature, r.plan.Base)
		if r.d.Cfg.PR.MaxLines > 0 {
			fmt.Fprintf(w, "pull requests: split by pr.max_lines at the end (%d lines of real code each)\n", r.d.Cfg.PR.MaxLines)
		}
	}
	runs, _ := budget.ReadRuns(r.d.Cfg.Home)
	graphWarnings, err := r.dryRunGraph(histProject, runs)
	if err != nil {
		return err
	}
	if len(off) == 0 {
		fmt.Fprintf(w, "\nevery package runs on the plan's default model (%s)\n", orDefault(defModel))
	} else {
		fmt.Fprintf(w, "\n%d package(s) off the plan's default model (%s):\n%s\n", len(off), orDefault(defModel), strings.Join(off, "\n"))
	}
	if r.projectModelHidden() {
		fmt.Fprintln(w, "note: the plan's header sets the model, so the project's setting is not used")
	}
	for _, msg := range pins {
		fmt.Fprintf(w, "warning: %s\n", msg)
	}
	if line := r.estimateLine(histProject); line != "" {
		fmt.Fprintln(w, line)
	}
	if hint != "" {
		fmt.Fprintln(w, hint)
	}
	for _, msg := range tooBig {
		fmt.Fprintf(w, "warning: %s\n", msg)
	}
	for _, msg := range graphWarnings {
		fmt.Fprintf(w, "warning: %s\n", msg)
	}
	for _, msg := range budget.UnusedWarnings(r.src, r.plan, histProject, runs) {
		fmt.Fprintf(w, "warning: %s\n", msg)
	}
	return nil
}

// dryRunGraph prints how the packages of a graph plan would start (v2.33 SPEC G5) and returns its warnings; for a
// plan with batches it does nothing.
func (r *runner) dryRunGraph(project string, runs []store.HistoryLine) ([]string, error) {
	if !r.plan.Graph {
		return nil, nil
	}
	o, err := startorder.Of(r.plan, slices.Concat(r.batches...), project, runs, r.d.Clock.Now())
	if err != nil {
		return nil, err
	}
	lanes := r.max
	if m := r.d.Cfg.Memory.MaxSessions; m > 0 {
		lanes = min(lanes, m)
	}
	fmt.Fprintf(r.d.Out, "\n%s\n", strings.Join(o.Lines(lanes), "\n"))
	return append(plan.Warnings(r.plan), o.Warnings()...), nil
}

// addPin adds the warning about a model name that pins a version (v2.30 SPEC S1), once per place that names it.
// row and header are what the plan's row and its header are called.
func addPin(pins []string, set core.Sourced, row, header string) []string {
	where := ""
	switch set.ModelFrom {
	case core.FromRow:
		where = row
	case core.FromPlan:
		where = header
	case core.FromProject:
		where = "the project's setting (models.by_repo)"
	case core.FromMachine:
		where = "the machine's setting (run.model)"
	}
	msg := models.Warning(where, set.Model)
	if msg == "" || slices.Contains(pins, msg) {
		return pins
	}
	return append(pins, msg)
}

// projectModelHidden reports whether the plan's "# model:" hides a model the project sets for packages or
// integrations.
func (r *runner) projectModelHidden() bool {
	return r.plan.Defaults.Model != "" && (r.below(config.UsePackage).ModelFrom == core.FromProject ||
		r.below(config.UseIntegration).ModelFrom == core.FromProject)
}

// estimateLine is the plan's estimate line (v2.21 SPEC E2) through the run store when it is a core.Estimator
// (*store.Store is), "" when it is not. The session limit is --max when given, else memory.max_sessions.
func (r *runner) estimateLine(project string) string {
	est, ok := r.d.Store.(core.Estimator)
	if !ok {
		return ""
	}
	lanes := r.d.Cfg.Memory.MaxSessions
	if r.maxGiven || lanes <= 0 {
		lanes = r.max
	}
	return est.EstimatePlan(store.ShapeOf(r.plan, project, lanes), r.d.Clock.Now()).Line()
}

// historyProject is the project the history names the repository's runs by: the store's name for it, else
// the folder's name.
func (r *runner) historyProject(base string) string {
	if st, ok := r.d.Store.(interface {
		ProjectName(string) (string, error)
	}); ok {
		if p, err := st.ProjectName(r.root); err == nil && p != "" {
			return p
		}
	}
	return base
}

// orDefault is a model or effort as the dry run prints it: "the claude command's default" when none is set.
func orDefault(s string) string {
	if s == "" {
		return "the claude command's default"
	}
	return s
}

// typeText is a package type as the dry run prints it: "none" when it has none.
func typeText(t string) string {
	if t == "" {
		return "none"
	}
	return t
}

// servicesText is a services value as the plan writes it: "none", "all" or the names joined by commas.
func servicesText(names []string) string {
	if len(names) == 0 {
		return core.ServicesNone
	}
	return strings.Join(names, ",")
}

// estimateSource says where the estimate of a project, kind and class comes from: the plan's # mem:, the
// peaks learned, or the default of its class.
func (r *runner) estimateSource(rows []core.EstimateRow, project, kind, class string) string {
	if r.plan.MemEstimate > 0 {
		return "the plan's # mem:"
	}
	for _, e := range rows {
		c := e.Class
		if c == "" {
			c = core.ClassStack
		}
		if e.Project == project && e.Kind == kind && c == class && e.Source == core.EstimateLearned {
			if len(e.Peaks) == 1 {
				return "learned from 1 session"
			}
			return fmt.Sprintf("learned from %d sessions", len(e.Peaks))
		}
	}
	if class == core.ClassBare {
		return "default for bare, memory.bare_estimate"
	}
	return "default"
}

// dryRunStack prints how the containers of a session are counted when they have leases of their own (v2.34 SPEC C4),
// and which of its services are the run's shared ones, which are counted once (v2.35 SPEC H4).
func (r *runner) dryRunStack(rows []core.EstimateRow, project string, svc services, sh *sharedsvc.File) {
	if svc.stack == svc.class {
		return
	}
	class := svc.stack
	if sh != nil {
		if together, own := sh.Uses(svc.names); len(together) > 0 {
			fmt.Fprintf(r.d.Out, "    shared with the run's other packages: %s\n", strings.Join(together, ", "))
			if class = core.ServiceClass(own, true); class == core.ClassBare {
				return
			}
		}
	}
	est, source := r.containersEstimate(rows, project, class)
	fmt.Fprintf(r.d.Out, "    containers only while a check needs them: class %s, memory estimate %s (%s)\n", class,
		config.FormatSize(est), source)
}

// containersEstimate is the memory estimate of the containers of a class, and whether it is learned.
func (r *runner) containersEstimate(rows []core.EstimateRow, project, class string) (est int64, source string) {
	source = "default"
	for _, e := range rows {
		if e.Project == project && e.Kind == core.KindContainers && e.Class == class && e.Source == core.EstimateLearned {
			source = "learned"
		}
	}
	return r.d.Queue.Estimate(project, core.KindContainers, class, 0), source
}

// dryRunShared reads the repository's services.conf, prints what the run would share and warns about what stops it.
// It returns the file when services are shared, else nil; and, for a repository without the file, the line that says
// what sharing would save, "" when it would save nothing (v2.35 SPEC H5).
func (r *runner) dryRunShared(rows []core.EstimateRow, project string) (sh *sharedsvc.File, hint string) {
	if !r.countedApart() || r.d.Docker == nil {
		return nil, ""
	}
	w := r.d.Out
	var ids []core.PackageID
	for _, b := range r.batches {
		ids = append(ids, b...)
	}
	dir := r.root // or the run checkout, as in checkServiceNames
	if p := r.d.Repo.RunCheckoutPath(r.plan.Prefix); r.d.Repo.IsWorktree(p) {
		dir = p
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(sharedsvc.Path)))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(w, "warning: %s cannot be read: %v\n", sharedsvc.Path, err)
		return nil, ""
	}
	if err != nil {
		for _, msg := range brief.OwnWarnings(r.plan, nil, ids) {
			fmt.Fprintf(w, "warning: %s\n", msg)
		}
		return nil, r.sharingHint(rows, project, dir)
	}
	known, err := r.d.Docker.ComposeServices(dir)
	if err == nil && known == nil {
		known = []string{} // no compose file: no service that the file could name
	}
	f, err := sharedsvc.Parse(data, known)
	if err != nil {
		fmt.Fprintf(w, "warning: %s: %v; fix it before the run (`wavego doctor` checks it)\n", sharedsvc.Path, err)
		return nil, ""
	}
	for _, msg := range brief.OwnWarnings(r.plan, f, ids) {
		fmt.Fprintf(w, "warning: %s\n", msg)
	}
	var names []string
	users := 0
	for _, id := range ids {
		svc := r.pkgServices(id)
		if !svc.set {
			continue
		}
		if together, _ := f.Uses(svc.names); len(together) > 0 {
			users++
			names = append(names, together...)
		}
	}
	if svc := r.integrationServices(); svc.set {
		together, _ := f.Uses(svc.names)
		names = append(names, together...)
	}
	if len(names) == 0 {
		return f, ""
	}
	if err := r.trySharing(f, dir, project); err != nil {
		if errors.Is(err, sharedsvc.ErrOldCompose) {
			fmt.Fprintf(w, "warning: %v; every package gets its own services\n", err)
		} else {
			fmt.Fprintf(w, "warning: the services of %s cannot be shared: %v\n", sharedsvc.Path, err)
		}
		return nil, ""
	}
	slices.Sort(names)
	names = slices.Compact(names)
	est, source := r.containersEstimate(rows, project, core.ServiceClass(f.Shared, true))
	fmt.Fprintf(w, "shared services: %s, one server for %d package(s), memory estimate %s (%s)\n", strings.Join(names, ", "),
		users, config.FormatSize(est), source)
	return f, ""
}

// trySharing makes the override file of the shared services in a temporary folder: everything that can stop them
// short of starting them.
func (r *runner) trySharing(f *sharedsvc.File, dir, project string) error {
	tmp, err := os.MkdirTemp("", "wavego-dry-run-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	_, err = sharedsvc.Prepare(r.d.Docker, f, dir, tmp, sharedsvc.ServerProject(project, r.plan.Prefix, r.root))
	return err
}

// sharingHint says what sharing the databases of dir's compose file would save this run: the servers that could be
// up at once, but for one. "" when at most one package at a time uses one, or the compose file has none.
func (r *runner) sharingHint(rows []core.EstimateRow, project, dir string) string {
	uses := false
	for _, b := range r.batches {
		for _, id := range b {
			svc := r.pkgServices(id)
			uses = uses || svc.set && svc.stack != core.ClassBare
		}
	}
	if !uses {
		return ""
	}
	conf, err := r.d.Docker.ComposeConfig(dir)
	if err != nil {
		return ""
	}
	found, err := scaffold.FindShareable(conf)
	if err != nil || !slices.ContainsFunc(found, func(s scaffold.Shareable) bool { return s.Database }) {
		return ""
	}
	all := &sharedsvc.File{}
	for _, s := range found {
		all.Shared = append(all.Shared, s.Name)
	}
	lanes := r.max
	if m := r.d.Cfg.Memory.MaxSessions; m > 0 {
		lanes = min(lanes, m)
	}
	best, bestServers := int64(0), 0
	var names []string
	for _, b := range r.batches {
		var sizes []int64
		for _, id := range b {
			svc := r.pkgServices(id)
			if !svc.set {
				continue
			}
			if together, _ := all.Uses(svc.names); len(together) > 0 {
				names = append(names, together...)
				est, _ := r.containersEstimate(rows, project, core.ServiceClass(together, true))
				sizes = append(sizes, est)
			}
		}
		slices.Sort(sizes)
		slices.Reverse(sizes)
		sizes = sizes[:min(len(sizes), max(lanes, 0))]
		saved := int64(0)
		for i, n := range sizes {
			if i > 0 { // the first stays: it is the shared one
				saved += n
			}
		}
		if saved > best {
			best, bestServers = saved, len(sizes)
		}
	}
	if best == 0 {
		return ""
	}
	slices.Sort(names)
	return fmt.Sprintf("note: up to %d packages at once start their own %s; sharing would save up to %s of memory. "+
		"`wavego init --services` writes a first %s", bestServers, strings.Join(slices.Compact(names), ", "), config.FormatSize(best), sharedsvc.Path)
}

// admission says whether a session of estimate est would be admitted now by memory.
func admission(est, avail, reserve int64, have, force bool) string {
	switch {
	case force:
		return "--force: admitted without the memory test"
	case !have:
		return "available memory unknown"
	case est <= avail-reserve:
		return fmt.Sprintf("fits now (%s available, %s reserved)", config.FormatSize(avail), config.FormatSize(reserve))
	default:
		return fmt.Sprintf("would wait for memory (%s available, %s reserved)", config.FormatSize(avail), config.FormatSize(reserve))
	}
}

// dryAddDirs are the --add-dir folders the dry run prints, as addDirs gives them to a started session.
func dryAddDirs(r *runner, dir, runDir string) []string {
	if r.stored() {
		return []string{dir, filepath.Join(runDir, planFolder)}
	}
	return []string{dir}
}
