package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/sched"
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
	d, closeDeps, err := openDeps(cmd)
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

func newResumeCmd() *cobra.Command {
	var (
		r        resumeRequest
		headless bool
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
	f.StringVar(&r.Note, "note", "", "a note for every session this resume starts or continues (- reads it from stdin)")
	f.BoolVar(&headless, "headless", false, "accepted for the shell form; does nothing")
	_ = f.MarkHidden("headless")
	return cmd
}
