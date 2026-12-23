package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/pr"
	"github.com/Shmeeshmee/wavego/internal/prepare"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/session"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// runRequest is what `wavego run` parsed from its command line.
type runRequest struct {
	Options sched.Options
	Detach  bool
}

// startRun starts the run, in the foreground or detached. Tests replace it to see what run parsed.
var startRun = func(cmd *cobra.Command, r runRequest) error {
	d, closeDeps, err := openDeps(cmd)
	if err != nil {
		return err
	}
	defer closeDeps()
	if err := resolveRun(d, &r.Options); err != nil {
		return err
	}
	for id, f := range r.Options.Notes {
		if abs, err := filepath.Abs(f); err == nil {
			r.Options.Notes[id] = abs
		}
	}
	// A stored plan that waits with --after has its branch made by the waiting run, from the current commit:
	// the main checkout stays as the earlier run needs it (v2.0 SPEC §2).
	if r.Options.After != "" && r.Options.Source != nil && r.Options.Source.Kind() == core.PlanStore {
		r.Options.Prepare = false
	}
	if err := prepareOnBase(&r.Options); err != nil {
		return err
	}
	if err := prepareRun(cmd, d, r.Options); err != nil {
		return err
	}
	if r.Detach && !r.Options.DryRun {
		id, err := sched.Start(d, r.Options)
		if err != nil {
			return err
		}
		return detach(cmd, d, id)
	}
	ints, stop := interrupts()
	defer stop()
	d.Interrupts = ints
	id, err := sched.Run(cmd.Context(), d, r.Options)
	runReport(cmd, d, id, err, true)
	return err
}

// prepareOnBase squares --prepare with --base and --from (v2.14 SPEC R1). A stored plan's branch is made by
// the run with its run checkout, from --from, so --prepare is left to it; a repository plan's --prepare cuts
// the branch from the plan's own base and commits the plan there, so it is refused with them.
func prepareOnBase(o *sched.Options) error {
	if !o.Prepare || (o.Base == "" && o.From == "") {
		return nil
	}
	if o.Source != nil && o.Source.Kind() == core.PlanStore {
		o.Prepare = false
		return nil
	}
	return core.UsageErr(fmt.Errorf("run: --prepare makes the branch of a plan folder from the plan's own base; " +
		"prepare it without --base and --from first, then start the run with them"))
}

// prepareDo is prepare.Do; tests replace it.
var prepareDo = prepare.Do

// prepareBranchOnly prepares the branch of a run of a stored plan, which has no folder to commit: it reads the
// plan from src and commits nothing. Tests replace it.
var prepareBranchOnly = func(r core.Runner, repo core.Repo, st core.Store, src core.PlanSource, dryRun bool) (prepare.Result, error) {
	return prepare.DoWith(r, repo, st, src.Name(), dryRun, prepare.Options{BranchOnly: true, Source: src})
}

// resolveRun finds the plan `wavego run` names (ResolvePlan, v1.9 SPEC §5). A folder of the repository keeps
// working exactly as before: PlanDir as given and no Source. A stored plan sets Source, and PlanDir becomes
// its name.
func resolveRun(d sched.Deps, o *sched.Options) error {
	project, err := projectOf(d.Store, d.Repo.Root())
	if err != nil {
		return err
	}
	src, err := ResolvePlan(d.Repo, openPlanStore(d.Cfg.Home), project, o.PlanDir)
	if err != nil {
		return err
	}
	if src.Kind() == core.PlanStore {
		o.Source, o.PlanDir = src, src.Name()
	}
	return nil
}

// prepareRun carries out --prepare before the run starts (v1.4 SPEC §7): it makes the run's branch and commits
// the plan folder, or with --dry-run says what it would do, and prints the first line of what it did.
func prepareRun(cmd *cobra.Command, d sched.Deps, o sched.Options) error {
	if !o.Prepare {
		return nil
	}
	r := d.Runner
	if r == nil {
		r = core.ExecRunner{}
	}
	var res prepare.Result
	var err error
	if o.Source != nil && o.Source.Kind() == core.PlanStore {
		res, err = prepareBranchOnly(r, d.Repo, d.Store, o.Source, o.DryRun)
	} else {
		res, err = prepareDo(r, d.Repo, d.Store, o.PlanDir, o.DryRun)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), res.Line(o.DryRun))
	return nil
}

// runReport writes RUN-REPORT.md of a run that ended (SPEC §5.7); in the foreground (show) it also prints the
// report and copies it to the clipboard. A run that never started (no id, or a usage error) has no report.
func runReport(cmd *cobra.Command, d sched.Deps, id string, err error, show bool) {
	var ue *core.UsageError
	if id == "" || errors.As(err, &ue) {
		return
	}
	run, oerr := d.Store.OpenRun(id)
	if oerr != nil {
		return
	}
	text, werr := report.Write(run, time.Now())
	if werr != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "wavego: %v\n", werr)
	}
	if !show || text == "" {
		return
	}
	fmt.Fprintf(cmd.OutOrStdout(), "\n%s", text)
	if !strings.HasSuffix(text, "\n") {
		fmt.Fprintln(cmd.OutOrStdout())
	}
	// The report goes to the clipboard only when standard output is a terminal (v1.2 SPEC §5).
	if !isTerminal(cmd.OutOrStdout()) {
		return
	}
	msg, _ := copyClipboard(text)
	fmt.Fprintln(cmd.OutOrStdout(), msg)
}

// isTerminal reports whether w is a terminal; tests replace it.
var isTerminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// copyClipboard copies the run report to the clipboard; tests replace it.
var copyClipboard = func(text string) (string, error) { return report.Clipboard{}.Copy(text) }

// supervise runs the supervisor of a detached run (`wavego --_supervise <run-id>`).
var supervise = func(cmd *cobra.Command, runID string) error {
	d, closeDeps, err := openDeps(cmd)
	if err != nil {
		return err
	}
	defer closeDeps()
	ints, stop := interrupts()
	defer stop()
	d.Interrupts = ints
	err = sched.Supervise(cmd.Context(), d, runID)
	if !sched.IsCancelled(err) {
		runReport(cmd, d, runID, err, false)
	}
	return err
}

// openDeps opens what the supervisor works with: config, the repository of the working directory, the store,
// the queue, the launcher, Docker and the publisher.
func openDeps(cmd *cobra.Command) (sched.Deps, func(), error) {
	cwd, err := os.Getwd()
	if err != nil {
		return sched.Deps{}, nil, err
	}
	return openDepsIn(cmd, cwd)
}

// openDepsIn is openDeps for the repository of dir.
func openDepsIn(cmd *cobra.Command, dir string) (sched.Deps, func(), error) {
	cfg, err := config.Load()
	if err != nil {
		return sched.Deps{}, nil, core.UsageErr(err)
	}
	printConfigWarnings(cmd, cfg)
	repo, err := gitx.Open(dir)
	if err != nil {
		return sched.Deps{}, nil, core.UsageErr(err)
	}
	// wavego may be started from any worktree of the repository: it works from the main checkout, which the
	// git common dir names (v2.11 SPEC R2).
	repo = atMain(repo)
	st, err := store.OpenWith(cfg.Home, store.Options{
		ReadDays:   cfg.Retention.ReadDays,
		UnreadDays: cfg.Retention.UnreadDays,
		Merged:     func(repo, url string) (bool, error) { return pr.New(repo).Merged(url) },
	})
	if err != nil {
		return sched.Deps{}, nil, err
	}
	probe := mem.NewProbe()
	q, err := queue.Open(cfg.Home, cfg.Memory, probe)
	if err != nil {
		st.Close()
		return sched.Deps{}, nil, err
	}
	repairPlans(cfg.Home, cmd.ErrOrStderr())
	d := sched.Deps{
		Cfg: cfg, Repo: repo, Store: st, Queue: q, Launcher: session.NewLauncher(cfg), Docker: dockerx.New(),
		Publisher: pr.New(repo.Root()), Clock: core.RealClock{}, Out: cmd.OutOrStdout(), Mem: probe,
		Runner: core.ExecRunner{}, TriageExec: triage.Process,
	}
	return d, func() { q.Close(); st.Close() }, nil
}

// atMain returns repo at its main checkout; repo itself when it was opened there.
func atMain(repo core.Repo) core.Repo {
	if m := repo.MainCheckout(); m != "" && m != repo.Root() {
		return repo.At(m)
	}
	return repo
}

// planRepairer is what repairPlans needs of the plan store; *planstore.Store has it.
type planRepairer interface {
	Repair() (restored, removed []string, err error)
}

// repairOnce makes repairPlans run once per process; openRepairer opens the store it repairs. Tests replace
// both.
var (
	repairOnce   = &sync.Once{}
	openRepairer = func(home string) planRepairer { return planstore.Open(home) }
)

// repairPlans puts back what an interrupted put left in the plan store (planstore.Repair, v2.0 SPEC §2), once
// per process, and writes a warning naming each plan it put back and each half-written folder it removed. A
// detached supervisor's warnings go to its supervisor.log.
func repairPlans(home string, w io.Writer) {
	repairOnce.Do(func() {
		restored, removed, err := openRepairer(home).Repair()
		writeRepair(w, restored, removed, err)
	})
}

// writeRepair writes the warnings of one repair of the plan store; nothing when there was nothing to do.
func writeRepair(w io.Writer, restored, removed []string, err error) {
	for _, p := range restored {
		fmt.Fprintf(w, "wavego: warning: the stored plan %s was missing after an interrupted put; its version before (%s.prev) was put back\n", p, path.Base(p))
	}
	for _, p := range removed {
		fmt.Fprintf(w, "wavego: warning: the half-written plan folder %s, left by an interrupted put, was removed\n", p)
	}
	if err != nil {
		fmt.Fprintf(w, "wavego: warning: the plan store could not be repaired: %v; check the permissions of its folders\n", err)
	}
}

// interrupts turns SIGINT (drain, then stop), SIGTERM (stop), and the SIGUSR1 (drain) and SIGUSR2 (stop)
// that `wavego stop` sends into the supervisor's interrupts.
func interrupts() (<-chan sched.Interrupt, func()) {
	sig := make(chan os.Signal, 4)
	out := make(chan sched.Interrupt, 4)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case s := <-sig:
				var i sched.Interrupt
				switch s {
				case syscall.SIGINT:
					i = sched.Interrupt{By: "signal"}
				case syscall.SIGTERM:
					i = sched.Interrupt{Now: true, By: "signal"}
				case syscall.SIGUSR1:
					i = sched.Interrupt{By: "stop"}
				case syscall.SIGUSR2:
					i = sched.Interrupt{Now: true, By: "stop"}
				}
				select {
				case out <- i:
				default:
				}
			}
		}
	}()
	return out, func() { signal.Stop(sig); cancel() }
}

// detach starts `wavego --_supervise <id>` detached (v2.13 SPEC D1): in the systemd user service
// wavego-<id>, or in a session of its own when there is no user manager; its output goes to supervisor.log.
func detach(cmd *cobra.Command, d sched.Deps, id string) error {
	run, err := d.Store.OpenRun(id)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find the wavego binary: %w; run without --detach", err)
	}
	return startSupervisor(cmd.OutOrStdout(), cmd.ErrOrStderr(), run, exe, d.Repo.Root())
}

// startDetached is detach.Start; tests replace it.
var startDetached = bg.Start

// startSupervisor starts the supervisor of run, records the fallback's warning in the run (and prints it on
// errW) and prints on w where the run went.
func startSupervisor(w, errW io.Writer, run core.Run, exe, dir string) error {
	id := run.ID()
	logPath := filepath.Join(run.Dir(), "supervisor.log")
	unit := "wavego-" + id
	var pid int
	how, warning, err := startDetached(bg.Options{
		Unit: unit, Argv: []string{exe, "--_supervise", id}, Dir: dir, LogPath: logPath, Env: os.Environ(),
		Started: func(p int) { pid = p },
	})
	if err != nil {
		return fmt.Errorf("start the supervisor of %s: %w; run without --detach", id, err)
	}
	where := "unit " + unit
	if how != bg.HowUnit {
		where = fmt.Sprintf("pid %d", pid)
	}
	if warning != "" {
		_ = run.Emit(core.NewEvent(core.EvWarning, core.WarningData{Text: warning}))
		fmt.Fprintln(errW, "warning: "+warning)
	}
	fmt.Fprintln(w, startMessage(run, where, logPath))
	return nil
}

// startMessage is what run --detach and resume --detach print; a waiting run says what it waits for
// (v1.3 SPEC §8).
func startMessage(run core.Run, where, logPath string) string {
	id := run.ID()
	if st, err := run.State(); err == nil && st.Status == core.RunWaiting {
		return fmt.Sprintf("run %s started in the background (%s) and waits for run %s to finish; then %s is checked out, "+
			"the feature branch of run %s is merged into it and the run starts. Follow it with `wavego status %s`, "+
			"cancel it with `wavego stop %s`; its log is %s", id, where, st.After, st.AfterBranch, st.After, id, id, logPath)
	}
	return fmt.Sprintf("run %s started in the background (%s); follow it with `wavego status %s`, "+
		"stop it with `wavego stop %s`; its log is %s", id, where, id, id, logPath)
}

func newRunCmd() *cobra.Command {
	var (
		r        runRequest
		then     []string
		notes    []string
		headless bool
	)
	o := &r.Options
	cmd := &cobra.Command{
		Use:   "run <plan> --all | <pkg>... [--then <pkg>...]",
		Short: "Start a run of a plan",
		Long: "Start a run of the plan folder <plan>: every batch with --all, or the packages named,\n" +
			"then the packages after each --then as a further batch. <plan> may also be the name of a stored\n" +
			"plan (`wavego plan list`); store:<name> says so when a folder has the same name.",
		Args: usageArgs(1, -1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.PlanDir = strings.TrimRight(args[0], "/")
			ids := args[1:]
			switch {
			case o.All && (len(ids) > 0 || len(then) > 0):
				return core.UsageErr(fmt.Errorf("run: --all runs every batch; do not also name packages"))
			case !o.All && len(ids) == 0:
				return core.UsageErr(fmt.Errorf("run: name the packages to run, or give --all"))
			case o.Max < 0:
				return core.UsageErr(fmt.Errorf("run: --max %d: give 1 or more", o.Max))
			}
			o.Batches = nil
			if len(ids) > 0 {
				o.Batches = append(o.Batches, pkgIDs(ids))
			}
			for _, t := range then {
				b := pkgIDs(strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' }))
				if len(b) == 0 {
					return core.UsageErr(fmt.Errorf("run: --then needs packages"))
				}
				o.Batches = append(o.Batches, b)
			}
			n, err := parseNotes(notes)
			if err != nil {
				return err
			}
			o.Notes = n
			o.Replace = replaceRequested(cmd)
			o.After, o.Branch = chainRequested(cmd)
			if b, ok := budgetRequested(cmd); ok {
				o.Budget = b
			}
			o.RequireCap = requireCapRequested(cmd)
			o.Prepare = prepareRequested(cmd)
			switch {
			case o.Branch != "" && o.After == "":
				return core.UsageErr(fmt.Errorf("run: --branch names the branch of a run started with --after; give --after too"))
			case o.After != "" && (o.Base != "" || o.From != ""):
				return core.UsageErr(fmt.Errorf("run: --base and --from cannot be given with --after: a waiting run carries on from the run it waits for"))
			case o.After != "":
				r.Detach = true // a waiting run waits in the background (v1.2 INTERFACES §5)
			}
			return startRun(cmd, r)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.All, "all", false, "run every batch of the plan")
	f.StringArrayVar(&then, "then", nil, "packages of a further batch (repeatable)")
	f.IntVar(&o.Max, "max", 0, "sessions of this run at once (default: run.max of the config, 3)")
	f.Var(prValue{&o.PR}, "pr", "open pull requests: none, plan or batch")
	f.BoolVar(&r.Detach, "detach", false, "run in the background; follow it with status, logs, stop")
	f.BoolVar(&o.DryRun, "dry-run", false, "print what would be done and change nothing")
	f.StringArrayVar(&notes, "notes", nil, "extra notes for a package, as PKG=FILE (repeatable)")
	f.BoolVar(&o.Unhold, "unhold", false, "run packages marked hold too")
	f.BoolVar(&o.NoPush, "no-push", false, "do not push or open pull requests")
	f.Var(durationValue{&o.Timeout}, "timeout", "total time per session, such as 90m (default: plan, then config)")
	f.Var(durationValue{&o.IdleTimeout}, "idle-timeout", "time without output per session, such as 20m")
	f.BoolVar(&o.Force, "force", false, "start although memory says no")
	f.StringVar(&o.Base, "base", "", "the branch the pull request goes into, in place of the plan's base")
	f.StringVar(&o.From, "from", "", "the commit a new feature branch is cut from (default: --base, else the plan's base)")
	f.BoolVar(&headless, "headless", false, "accepted for the shell form; does nothing")
	_ = f.MarkHidden("headless")
	return cmd
}

func pkgIDs(ss []string) []core.PackageID {
	var out []core.PackageID
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, core.PackageID(s))
		}
	}
	return out
}

// parseNotes reads --notes PKG=FILE values.
func parseNotes(vals []string) (map[core.PackageID]string, error) {
	if len(vals) == 0 {
		return nil, nil
	}
	m := map[core.PackageID]string{}
	for _, v := range vals {
		id, file, ok := strings.Cut(v, "=")
		if !ok || id == "" || file == "" {
			return nil, core.UsageErr(fmt.Errorf("--notes %q: write it as PKG=FILE, such as --notes 1.2=notes.txt", v))
		}
		m[core.PackageID(id)] = file
	}
	return m, nil
}

// printConfigWarnings prints, once per command, what the config file's parse noticed without refusing it,
// such as a key read as an alias of a newer one.
func printConfigWarnings(cmd *cobra.Command, cfg config.Config) {
	for _, w := range cfg.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "wavego: config: %s\n", w)
	}
}
