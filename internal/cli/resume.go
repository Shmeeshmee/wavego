package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// resumeRequest is what `wavego resume` parsed: Target is a plan folder, a run id, or "" (the active run).
type resumeRequest struct {
	Target  string
	Options sched.Options
	Detach  bool
	// Note is the owner's note for every session this resume starts or continues (v2.12 SPEC Q5); "" for none.
	Note string
}

// startResume continues a run, in the foreground or detached.
var startResume = func(cmd *cobra.Command, r resumeRequest) error {
	d, closeDeps, err := openResumeDeps(cmd, r.Target)
	if err != nil {
		return err
	}
	defer closeDeps()
	target, err := resumeTarget(d, r.Target)
	if err != nil {
		return err
	}
	id, err := sched.Locate(d, target, true)
	if err != nil {
		return err
	}
	if err := resumeNote(cmd, d, id, r); err != nil {
		return err
	}
	if r.Detach && !r.Options.DryRun {
		if err := sched.StartResume(d, id, r.Options); err != nil {
			return err
		}
		return detach(cmd, d, id)
	}
	ints, stop := interrupts()
	defer stop()
	d.Interrupts = ints
	err = sched.Resume(cmd.Context(), d, id, r.Options)
	if !r.Options.DryRun {
		runReport(cmd, d, id, err, true)
	}
	return err
}

// openResumeDeps is openDeps in the repository of the run target names, when the store knows a run of that id,
// so that a run is resumed from any folder (v2.31 SPEC S2). Any other target (a plan folder, a stored plan's
// name, none) means the repository of the working folder.
func openResumeDeps(cmd *cobra.Command, target string) (sched.Deps, func(), error) {
	repo, err := repoOfRun(target)
	if err != nil {
		return sched.Deps{}, nil, err
	}
	if repo == "" {
		return openDeps(cmd)
	}
	if _, err := os.Stat(repo); err != nil {
		return sched.Deps{}, nil, core.UsageErr(fmt.Errorf("open the repository of run %s: %w", target, err))
	}
	return openDepsIn(cmd, repo)
}

// repoOfRun is the repository of the run with this id, "" when the store knows none.
func repoOfRun(id string) (string, error) {
	if id == "" {
		return "", nil
	}
	cfg, err := config.Load()
	if err != nil {
		return "", core.UsageErr(err)
	}
	st, err := store.OpenWith(cfg.Home, storeOptions(cfg))
	if err != nil {
		return "", err
	}
	defer st.Close()
	repo, _, ok, err := st.FindRun(id)
	if err != nil || !ok {
		return "", err
	}
	return repo, nil
}

// resumeNote records the note of this resume in the run folder (v2.12 SPEC Q5), or unmarks one an earlier,
// refused resume left; a dry run only says what it would do.
func resumeNote(cmd *cobra.Command, d sched.Deps, id string, r resumeRequest) error {
	note := strings.TrimSpace(r.Note)
	if r.Options.DryRun {
		if note != "" {
			fmt.Fprintln(cmd.OutOrStdout(), "the note would be given to every session this resume starts or continues")
		}
		return nil
	}
	run, err := d.Store.OpenRun(id)
	if err != nil {
		return core.UsageErr(err)
	}
	if note == "" {
		return sched.ClearResumeNote(run.Dir())
	}
	path, err := sched.WriteResumeNote(run.Dir(), note)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "the note is in %s; every session this resume starts or continues gets it\n", path)
	return nil
}

// resumeTarget turns the name of a stored plan into the id of its active or latest unfinished run (v1.9
// SPEC §5). A run id, a plan folder, or anything that is no stored plan is returned as given, for sched.Locate.
func resumeTarget(d sched.Deps, target string) (string, error) {
	if target == "" {
		return "", nil
	}
	if _, err := d.Store.OpenRun(target); err == nil {
		return target, nil
	}
	root := d.Repo.Root()
	project, err := projectOf(d.Store, root)
	if err != nil {
		return target, nil
	}
	src, err := ResolvePlan(d.Repo, openPlanStore(d.Cfg.Home), project, target)
	if err != nil || src.Kind() != core.PlanStore {
		return target, nil
	}
	p, err := plan.Load(src)
	if err != nil {
		return "", core.UsageErr(err)
	}
	if run, ok, err := d.Store.Active(root, p.Prefix); err == nil && ok {
		return run.ID(), nil
	}
	runs, err := d.Store.Runs(core.RunFilter{Repo: root, Prefix: p.Prefix})
	if err != nil {
		return "", err
	}
	for _, s := range runs {
		if s.Status != core.RunFinished {
			return s.ID, nil
		}
	}
	return "", core.UsageErr(fmt.Errorf("the stored plan %s has no unfinished run in %s; start one with `wavego run %s`", src.Name(), root, src.Name()))
}

// parseMemCaps reads --mem: <package>=<size>, each package once.
func parseMemCaps(list []string) (map[core.PackageID]int64, error) {
	var caps map[core.PackageID]int64
	for _, s := range list {
		id, size, ok := strings.Cut(s, "=")
		pkg := core.PackageID(strings.TrimSpace(id))
		if !ok || pkg == "" {
			return nil, fmt.Errorf("--mem %q: write it as <package>=<size>, such as 2.1=16G", s)
		}
		n, err := config.ParseSize(strings.TrimSpace(size))
		if err != nil {
			return nil, fmt.Errorf("--mem %q: %w", s, err)
		}
		if _, twice := caps[pkg]; twice {
			return nil, fmt.Errorf("--mem names package %s twice", pkg)
		}
		if caps == nil {
			caps = map[core.PackageID]int64{}
		}
		caps[pkg] = n
	}
	return caps, nil
}

func newResumeCmd() *cobra.Command {
	var (
		r        resumeRequest
		headless bool
		caps     []string
	)
	o := &r.Options
	cmd := &cobra.Command{
		Use:   "resume [<plan>|<run-id>]",
		Short: "Continue a stopped run",
		Args:  usageArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				r.Target = args[0]
			}
			if b, ok := budgetRequested(cmd); ok {
				o.Budget = b
			}
			var err error
			if o.MemCaps, err = parseMemCaps(caps); err != nil {
				return core.UsageErr(err)
			}
			if cmd.Flags().Changed("note") {
				if r.Note == "-" {
					b, err := io.ReadAll(cmd.InOrStdin())
					if err != nil {
						return err
					}
					r.Note = string(b)
				}
				if strings.TrimSpace(r.Note) == "" {
					return core.UsageErr(fmt.Errorf("--note is empty; give the note's text, or - to read it from stdin"))
				}
			}
			return startResume(cmd, r)
		},
	}
	f := cmd.Flags()
	f.IntVar(&o.Max, "max", 0, "sessions of this run at once (default: as the run started)")
	f.BoolVar(&r.Detach, "detach", false, "run in the background")
	f.BoolVar(&o.DryRun, "dry-run", false, "print what would be done and change nothing")
	f.BoolVar(&o.NoPush, "no-push", false, "do not push or open pull requests")
	f.Var(durationValue{&o.Timeout}, "timeout", "total time per session, such as 90m")
	f.Var(durationValue{&o.IdleTimeout}, "idle-timeout", "time without output per session, such as 20m")
	f.BoolVar(&o.Force, "force", false, "start although memory says no")
	f.BoolVar(&o.ReloadPlan, "reload-plan", false, "for a stored plan, take the stored plan again instead of the run's copy")
	f.BoolVar(&o.TrustGit, "trust-git", false, "where git and the run's events disagree, take git's side")
	f.StringSliceVar(&o.UnholdPkgs, "unhold", nil, "release the hold of these packages of the run (ids, or all); RUN.tsv is not changed")
	f.StringVar(&o.UnholdBy, "unhold-by", "cli", "who released the holds: cli or chat")
	_ = f.MarkHidden("unhold-by")
	f.StringSliceVar(&caps, "mem", nil, "a higher memory cap for a package's session in this resume, such as 2.1=16G, for work that really needs it")
	f.StringVar(&r.Note, "note", "", "a note for every session this resume starts or continues (- reads it from stdin)")
	f.BoolVar(&headless, "headless", false, "accepted for the shell form; does nothing")
	_ = f.MarkHidden("headless")
	return cmd
}
