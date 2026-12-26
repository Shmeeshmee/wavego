// Package cli is the wavego command line: the root command, the legacy flag form and one file per command.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// Main runs the command line args (without the program name) and returns the binary's exit code.
func Main(version string, args []string, stdout, stderr io.Writer) int {
	root := NewRoot(version)
	root.SetArgs(Normalize(root, args))
	root.SetOut(stdout)
	root.SetErr(stderr)
	err := root.ExecuteContext(context.Background())
	var xe *core.ExitError
	if err != nil && !(errors.As(err, &xe) && xe.Err == nil) {
		fmt.Fprintf(stderr, "wavego: %v\n", err)
		var ue *core.UsageError
		if errors.As(err, &ue) {
			fmt.Fprintln(stderr, "Run 'wavego --help' or 'wavego <command> --help' for usage.")
		}
	}
	return core.ExitCode(err)
}

// NewRoot builds the root command with every command of SPEC §4 registered.
func NewRoot(version string) *cobra.Command {
	var superviseID, flowID string
	root := &cobra.Command{
		Use:   "wavego",
		Short: "Run an implementation plan as parallel headless Claude Code sessions",
		Long: "wavego runs the packages of a plan folder as parallel headless Claude Code sessions,\n" +
			"one per package, each in its own git worktree, batch after batch.\n\n" +
			"The shell form also works: wavego <plan> --all --max N --headless is wavego run,\n" +
			"and wavego <plan> --resume-batches is wavego resume <plan>.",
		Version:       version,
		SilenceErrors: true,
		SilenceUsage:  true,
		Args:          usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if superviseID != "" {
				return supervise(cmd, superviseID)
			}
			if flowID != "" {
				return superviseFlow(cmd, flowID)
			}
			return cmd.Help()
		},
	}
	root.Flags().StringVar(&superviseID, "_supervise", "", "run the supervisor of a detached run (internal)")
	_ = root.Flags().MarkHidden("_supervise")
	root.Flags().StringVar(&flowID, "_flow", "", "run the supervisor of a flow (internal)")
	_ = root.Flags().MarkHidden("_flow")
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return core.UsageErr(err) })
	runCmd := newRunCmd()
	addReplaceFlag(runCmd)
	addChainFlags(runCmd)
	addBudgetFlag(runCmd)
	addRequireCapFlag(runCmd)
	addPrepareFlag(runCmd)
	resumeCmd := newResumeCmd()
	addBudgetFlag(resumeCmd)
	root.AddCommand(
		runCmd, resumeCmd, newStopCmd(), newRollbackCmd(),
		newStatusCmd(), newReportCmd(), newTraceCmd(), newLogsCmd(),
		newQueueCmd(), newCheckCmd(), newServeCmd(), newMCPCmd(), newDoctorCmd(), newGCCmd(),
		newPurgeCmd(), newInitCmd(), newAllowCmd(), newPathCmd(), newLandCmd(),
		newPlanCmd(), newWatchCmd(), newVersionCmd(), newTicketsCmd(), newSetupCmd(), newQuestionsCmd(),
		newAnswerCmd(), newFlowCmd(), newSyncCmd(), newDeployCmd(), newPairCmd(), newTestCmd(), newProgressCmd(),
	)
	return root
}

// addReplaceFlag registers run's --replace: start even though an unfinished run of the same prefix exists.
func addReplaceFlag(run *cobra.Command) {
	run.Flags().Bool("replace", false, "start even though an unfinished run of this plan's prefix exists (it is left as it is)")
}

// replaceRequested reports whether run was given --replace. The run command copies it into
// sched.Options.Replace.
func replaceRequested(cmd *cobra.Command) bool {
	v, _ := cmd.Flags().GetBool("replace")
	return v
}

// addChainFlags registers run's --after and --branch: start once another run of the same repository has
// finished, on a branch of its own (v1.2 SPEC F5).
func addChainFlags(run *cobra.Command) {
	run.Flags().String("after", "", "wait for this run (a run id or a plan folder) to finish, then start")
	run.Flags().String("branch", "", "the branch of a run started with --after (default: feat/<prefix>)")
}

// chainRequested returns run's --after and --branch. The run command copies them into sched.Options.After
// and sched.Options.Branch.
func chainRequested(cmd *cobra.Command) (after, branch string) {
	after, _ = cmd.Flags().GetString("after")
	branch, _ = cmd.Flags().GetString("branch")
	return after, branch
}

// addBudgetFlag registers --budget on run or resume: the dollars the run may spend before it drains
// (v1.3 G9).
func addBudgetFlag(cmd *cobra.Command) {
	cmd.Flags().Var(&budgetValue{}, "budget", "dollars the run may spend before it drains, such as 25 or $25 (default: the plan's # budget:, else run.budget)")
}

// budgetRequested returns --budget of run or resume, and whether it was given. The command copies it into
// sched.Options.Budget.
func budgetRequested(cmd *cobra.Command) (float64, bool) {
	f := cmd.Flags().Lookup("budget")
	if f == nil || !f.Changed {
		return 0, false
	}
	return f.Value.(*budgetValue).v, true
}

// addRequireCapFlag registers run's --require-cap: refuse to start a session without a memory-capped scope.
func addRequireCapFlag(run *cobra.Command) {
	run.Flags().Bool("require-cap", false, "refuse to start a session that cannot run in a memory-capped scope")
}

// requireCapRequested reports whether run was given --require-cap. The run command copies it into
// sched.Options.RequireCap (or memory.require_cap of the config when not given).
func requireCapRequested(cmd *cobra.Command) bool {
	v, _ := cmd.Flags().GetBool("require-cap")
	return v
}

// addPrepareFlag registers run's --prepare: make the run's branch and commit the plan folder first (v1.4 SPEC
// §7).
func addPrepareFlag(run *cobra.Command) {
	run.Flags().Bool("prepare", false, "make the branch and commit the plan folder first; refuses when anything else is uncommitted")
}

// prepareRequested reports whether run was given --prepare. The run command copies it into
// sched.Options.Prepare and calls prepare.Do before the run starts.
func prepareRequested(cmd *cobra.Command) bool {
	v, _ := cmd.Flags().GetBool("prepare")
	return v
}

// parseBudget reads a budget in dollars: "25", "$25", "12.50"; never negative.
func parseBudget(s string) (float64, error) {
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "$"))
	v, err := strconv.ParseFloat(t, 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%q is not an amount of dollars; write it like 25 or $25", s)
	}
	return v, nil
}

// budgetValue is the --budget flag.
type budgetValue struct{ v float64 }

// String returns the amount, or "" when unset.
func (b *budgetValue) String() string {
	if b == nil || b.v == 0 {
		return ""
	}
	return strconv.FormatFloat(b.v, 'f', -1, 64)
}

// Set parses an amount.
func (b *budgetValue) Set(s string) error {
	v, err := parseBudget(s)
	if err != nil {
		return err
	}
	b.v = v
	return nil
}

// Type names the value in help.
func (*budgetValue) Type() string { return "dollars" }

// Normalize maps the shell script's command line onto the commands, and groups the packages after each
// --then of run into one "--then=a,b" flag:
//
//	wavego <plan> --all --max N --headless   ->  wavego run <plan> --all --max N
//	wavego <plan> --resume-batches ...       ->  wavego resume <plan> ...
func Normalize(root *cobra.Command, args []string) []string {
	if len(args) == 0 {
		return args
	}
	first := args[0]
	if strings.HasPrefix(first, "-") {
		return args
	}
	if c, _, err := root.Find([]string{first}); err == nil && c != root {
		if c.Name() == "run" {
			return append([]string{first}, groupThen(args[1:])...)
		}
		return args
	}
	if first == "help" {
		return args
	}
	var rest []string
	resume := false
	for _, a := range args[1:] {
		switch a {
		case "--headless":
		case "--resume-batches":
			resume = true
		default:
			rest = append(rest, a)
		}
	}
	if resume {
		out := []string{"resume", first}
		for _, a := range rest {
			if a != "--all" {
				out = append(out, a)
			}
		}
		return out
	}
	return append([]string{"run", first}, groupThen(rest)...)
}

// groupThen turns "--then a b" into "--then=a,b" so each --then names one batch.
func groupThen(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return append(out, args[i:]...)
		}
		if a != "--then" {
			out = append(out, a)
			continue
		}
		var ids []string
		for i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i++
			ids = append(ids, args[i])
		}
		if len(ids) == 0 {
			out = append(out, a)
			continue
		}
		out = append(out, "--then="+strings.Join(ids, ","))
	}
	return out
}

// usageArgs accepts between min and max positional arguments (max < 0: no limit); else a usage error.
func usageArgs(min, max int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		n := len(args)
		switch {
		case n < min:
			return core.UsageErr(fmt.Errorf("%s: needs at least %d argument(s), got %d; see 'wavego %s --help'", cmd.CommandPath(), min, n, cmd.Name()))
		case max >= 0 && n > max:
			if cmd.Parent() == nil {
				return core.UsageErr(fmt.Errorf("unknown command %q; see 'wavego --help'", args[0]))
			}
			return core.UsageErr(fmt.Errorf("%s: takes at most %d argument(s), got %d (%s); see 'wavego %s --help'", cmd.CommandPath(), max, n, strings.Join(args, " "), cmd.Name()))
		}
		return nil
	}
}

// durationValue is a flag that reads durations with config.ParseDuration ("90m", "2h", "1d").
type durationValue struct{ d *time.Duration }

// String returns the duration, or "" when unset.
func (v durationValue) String() string {
	if v.d == nil || *v.d == 0 {
		return ""
	}
	return v.d.String()
}

// Set parses a duration.
func (v durationValue) Set(s string) error {
	d, err := config.ParseDuration(s)
	if err != nil {
		return err
	}
	*v.d = d
	return nil
}

// Type names the value in help.
func (durationValue) Type() string { return "duration" }

// prValue is the --pr flag: none, plan or batch.
type prValue struct{ m *core.PRMode }

// String returns the mode.
func (v prValue) String() string {
	if v.m == nil {
		return ""
	}
	return string(*v.m)
}

// Set checks and sets the mode.
func (v prValue) Set(s string) error {
	m := core.PRMode(s)
	if s == "" || !m.Valid() {
		return fmt.Errorf("%q is not a pull request mode; use none, plan or batch", s)
	}
	*v.m = m
	return nil
}

// Type names the value in help.
func (prValue) Type() string { return "none|plan|batch" }
