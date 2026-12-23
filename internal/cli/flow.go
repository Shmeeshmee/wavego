package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/pr"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// `wavego flow` (v2.14 SPEC F1-F4, v2.17 G2): create, status, list, stop, resume, answer and add, and the hidden root flag
// --_flow <id> that runs a flow's supervisor. Each calls the flow package. The command stays hidden from
// --help until docs/COMMANDS.md lists it.

// flowFuncs are the flow functions the commands call; tests replace them with fakes.
var flowFuncs = mcp.NewFlowFuncs()

// flowEnv opens what the flow commands work with: the deps of the repository at repo ("" for the flow store
// and the config alone), with the run store; tests replace it.
var flowEnv = func(cmd *cobra.Command, repo string) (flow.Deps, func(), error) {
	cfg, err := config.Load()
	if err != nil {
		return flow.Deps{}, nil, core.UsageErr(err)
	}
	st, err := store.OpenWith(cfg.Home, storeOptions(cfg))
	if err != nil {
		return flow.Deps{}, nil, err
	}
	d, err := flowDepsOf(cfg, repo, st, cmd.OutOrStdout())
	if err != nil {
		st.Close()
		return flow.Deps{}, nil, err
	}
	return d, func() { st.Close() }, nil
}

func init() {
	// The MCP server's wave_flow builds its deps here, with its own run store; its output is never the
	// protocol stream.
	mcp.FlowDeps = func(repo string, runs core.Store) (flow.Deps, error) {
		cfg, err := config.Load()
		if err != nil {
			return flow.Deps{}, err
		}
		return flowDepsOf(cfg, repo, runs, io.Discard)
	}
}

// flowDepsOf builds the flow deps of the repository at repo, at its main checkout: the flow store under the
// wavego home, its stored plans, the forge and publisher, the exec of this binary, detach.Start and the
// notifications of the config. repo "" gives the flow store and the config alone.
func flowDepsOf(cfg config.Config, repo string, runs core.Store, out io.Writer) (flow.Deps, error) {
	d := flow.Deps{Store: flow.Store{Home: cfg.Home}, Cfg: cfg, Runs: runs, Runner: core.ExecRunner{},
		Clock: core.RealClock{}, Out: out, Detach: startDetached}
	d.Notify = func(m notify.Message) { notify.Send(context.Background(), cfg.Notify, core.ExecRunner{}, m) }
	exe, err := os.Executable()
	if err != nil {
		exe = "wavego"
	}
	d.Exec = flowExec(exe, d.Runner)
	if strings.TrimSpace(repo) == "" {
		return d, nil
	}
	g, err := gitx.Open(repo)
	if err != nil {
		return flow.Deps{}, core.UsageErr(err)
	}
	g = atMain(g)
	root := g.Root()
	project, err := projectOf(runs, root)
	if err != nil || project == "" {
		project = filepath.Base(root)
	}
	ps := openPlanStore(cfg.Home)
	d.Repo = g
	d.Forge = newForge(root)
	d.Pub = pr.New(root)
	d.Plans = func(_, name string) (core.PlanSource, error) {
		return ResolvePlan(g, ps, project, mcp.StorePrefix+strings.TrimPrefix(name, mcp.StorePrefix))
	}
	return d, nil
}

// flowExec runs this wavego binary in dir and returns what it printed; a failure carries its error output.
func flowExec(exe string, r core.Runner) func(ctx context.Context, dir string, args ...string) (string, error) {
	return func(ctx context.Context, dir string, args ...string) (string, error) {
		stdout, stderr, exit, err := r.Run(ctx, dir, exe, args...)
		if err != nil {
			return stdout, err
		}
		if exit != 0 {
			msg := strings.TrimSpace(stderr)
			if msg == "" {
				msg = strings.TrimSpace(stdout)
			}
			return stdout, fmt.Errorf("wavego %s: exit %d: %s", strings.Join(args, " "), exit, msg)
		}
		return stdout, nil
	}
}

// flowRepo is the main checkout of the repository of the working directory.
var flowRepo = func() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	g, err := gitx.Open(cwd)
	if err != nil {
		return "", core.UsageErr(err)
	}
	return atMain(g).Root(), nil
}

// openFlow finds the flow id in the flow store and opens it; d needs only the store.
func openFlow(d flow.Deps, id string) (string, flow.State, error) {
	project, err := flowFuncs.Find(d.Store, id)
	if err != nil {
		return "", flow.State{}, err
	}
	st, err := flowFuncs.Open(d.Store, project, id)
	return project, st, err
}

// withFlow opens the flow id, then the deps of its repository, and calls f with them.
func withFlow(cmd *cobra.Command, id string, f func(d flow.Deps, project string, st flow.State) error) error {
	d0, close0, err := flowEnv(cmd, "")
	if err != nil {
		return err
	}
	project, st, err := openFlow(d0, id)
	close0()
	if err != nil {
		return err
	}
	d, closeDeps, err := flowEnv(cmd, st.Repo)
	if err != nil {
		return err
	}
	defer closeDeps()
	return f(d, project, st)
}

// superviseFlow runs the supervisor of a flow: the detached `wavego --_flow <id>` process. SIGINT and
// SIGTERM end it; flow resume starts it again.
var superviseFlow = func(cmd *cobra.Command, id string) error {
	return withFlow(cmd, id, func(d flow.Deps, project string, _ flow.State) error {
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return flowFuncs.Supervise(ctx, d, project, id)
	})
}

func newFlowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "flow",
		Short: "Run stored plans one after another on their own: create, status, list, stop, resume, answer, add",
		Long: "A flow is an ordered list of stored plans of one repository. wavego starts each plan's run as soon\n" +
			"as the earlier plans it overlaps have merged, and lands each pull request with --reviewed: making the\n" +
			"flow is your blessing. A plan stuck after its land asks a question (wavego questions).",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newFlowCreateCmd(), newFlowStatusCmd(), newFlowListCmd(), newFlowStopCmd(), newFlowResumeCmd(),
		newFlowAnswerCmd(), newFlowAddCmd())
	return cmd
}

// printJSON writes v indented.
func printJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func newFlowCreateCmd() *cobra.Command {
	var in flow.CreateIn
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "create <plan>... [--name N] [--branch] [--dry-run] [--json]",
		Short: "Make a flow of stored plans, in the order they should land",
		Long: "Run in the repository's main checkout. The plans are stored plans (wavego plan put), in the order\n" +
			"they should land. --dry-run checks the same, writes nothing and shows the lanes. --branch runs and\n" +
			"lands every plan into a new branch flow/<name> and opens one pull request from it at the end.",
		Args: usageArgs(1, -1),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo, err := flowRepo()
			if err != nil {
				return err
			}
			for _, a := range args {
				if a = strings.TrimPrefix(strings.TrimSpace(a), mcp.StorePrefix); a != "" {
					in.Plans = append(in.Plans, a)
				}
			}
			if len(in.Plans) == 0 {
				return core.UsageErr(errors.New("flow create: name the stored plans"))
			}
			in.Repo = repo
			d, closeDeps, err := flowEnv(cmd, repo)
			if err != nil {
				return err
			}
			defer closeDeps()
			if asJSON { // the supervisor's lines must not mix with the JSON on stdout
				d.Out = cmd.ErrOrStderr()
			}
			out, err := flowFuncs.Create(cmd.Context(), d, in)
			if err != nil {
				return err
			}
			if len(out.Problems) > 0 {
				return fmt.Errorf("flow create refused; nothing was written:\n  - %s", strings.Join(out.Problems, "\n  - "))
			}
			res := mcp.CreateResult(repo, in.Plans, out, in.DryRun)
			if asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}
			printFlowCreate(cmd.OutOrStdout(), res)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&in.Name, "name", "", "the flow's name (default the date and time of its id)")
	f.BoolVar(&in.Branch, "branch", false, "run and land into a new branch flow/<name>; one pull request from it at the end")
	f.BoolVar(&in.DryRun, "dry-run", false, "check the plans and show the lanes; write and start nothing")
	f.BoolVar(&asJSON, "json", false, "print the answer as JSON")
	return cmd
}

// printFlowCreate writes what create made, or would make: the lanes, what each plan waits for, and in a dry
// run each plan's estimate and the flow's.
func printFlowCreate(w io.Writer, r mcp.FlowCreateOut) {
	switch {
	case r.DryRun:
		fmt.Fprintf(w, "dry run: nothing written; the flow would aim at %s\n", r.Target)
	default:
		fmt.Fprintf(w, "flow %s created, aiming at %s; its supervisor started\n", r.Flow, r.Target)
	}
	for i, l := range r.Lanes {
		fmt.Fprintf(w, "  lane %d: %s\n", i+1, strings.Join(l, ", "))
	}
	for _, p := range r.Plans {
		if len(p.WaitsFor) == 0 {
			continue
		}
		fmt.Fprintf(w, "  %s waits for %s", p.Plan, strings.Join(p.WaitsFor, ", "))
		if len(p.Why) > 0 {
			fmt.Fprintf(w, " (%s)", strings.Join(p.Why, "; "))
		}
		fmt.Fprintln(w)
	}
	printPlanNotes(w, r.Plans)
	for _, p := range r.Plans { // a dry run's estimates (v2.21 SPEC E2)
		if p.Estimate != nil {
			fmt.Fprintf(w, "  %s: %s\n", p.Plan, p.Estimate.Line())
		}
	}
	if r.Estimate != nil {
		fmt.Fprintf(w, "  the flow: %s\n", r.Estimate.Line())
	}
	if r.DryRun {
		fmt.Fprintln(w, "next: the same without --dry-run makes the flow and starts it")
	} else {
		fmt.Fprintf(w, "next: wavego flow status %s\n", r.Flow)
	}
}

// flowNow is the clock of a flow's finish; tests replace it.
var flowNow = time.Now

// flowLive is the finish of st, with the deps of its repository; deps that cannot be opened are its reason.
func flowLive(cmd *cobra.Command, st flow.State, now time.Time) flow.LiveFinish {
	d, closeDeps, err := flowEnv(cmd, st.Repo)
	if err != nil {
		return flow.LiveFinish{None: "the repository cannot be opened: " + firstLine(err.Error(), nil)}
	}
	defer closeDeps()
	return flowFuncs.Live(d, st, now)
}

func newFlowStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status <flow> [--json]",
		Short: "Show a flow and its plans",
		Args:  usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, closeDeps, err := flowEnv(cmd, "")
			if err != nil {
				return err
			}
			_, st, err := openFlow(d, strings.TrimSpace(args[0]))
			closeDeps()
			if err != nil {
				return err
			}
			res := mcp.StatusResult(st)
			now := flowNow()
			if mcp.FlowGoes(st) && flowFuncs.Live != nil {
				res.SetFinish(flowLive(cmd, st, now), now)
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}
			printFlowStatus(cmd.OutOrStdout(), res, partsOf(st), now)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the flow as JSON")
	return cmd
}

// partsOf is the pull requests of each plan whose run opened several, in stack order (v2.22 SPEC S2).
func partsOf(st flow.State) map[string][]int {
	parts := map[string][]int{}
	for _, p := range st.Plans {
		if len(p.PRs) > 1 {
			parts[p.Name] = p.PRs
		}
	}
	return parts
}

// printFlowStatus writes a flow: its status and when it will be done as of now, then per plan its state, run,
// pull request (or the parts of its stack: "prs #12 #13 #14"), expected time and reason.
func printFlowStatus(w io.Writer, r mcp.FlowStatusOut, parts map[string][]int, now time.Time) {
	name := ""
	if r.Name != "" && r.Name != r.Flow {
		name = " (" + r.Name + ")"
	}
	fmt.Fprintf(w, "flow %s%s: %s; %s, target %s\n", r.Flow, name, r.Status, r.Repo, r.Target)
	if r.Finish != nil {
		line := "  " + r.FinishLine
		if r.Finish.Basis != "" {
			line += "; " + r.Finish.Basis
		}
		fmt.Fprintln(w, line)
	}
	for _, p := range r.Plans {
		line := fmt.Sprintf("  %-20s %-8s", p.Plan, p.State)
		if p.Run != "" {
			line += " run " + p.Run
		}
		if p.Land != "" {
			line += " land " + p.Land
		}
		switch {
		case len(parts[p.Plan]) > 1:
			line += " prs"
			for _, n := range parts[p.Plan] {
				line += fmt.Sprintf(" #%d", n)
			}
		case p.PRURL != "":
			line += " " + p.PRURL
		case p.PR > 0:
			line += fmt.Sprintf(" #%d", p.PR)
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
		if p.Finish != nil {
			fmt.Fprintln(w, "      "+p.Finish.Line(now, nil))
		}
		if p.Note != "" {
			fmt.Fprintln(w, "      note for the land: "+p.Note)
		}
		if p.Reason != "" {
			fmt.Fprintln(w, "      "+p.Reason)
		}
		if p.Todo != "" {
			fmt.Fprintln(w, "      to do: "+p.Todo)
		}
		if p.Question != "" {
			fmt.Fprintf(w, "      question %s: wavego flow answer %s %s <retry|skip|note>\n", p.Question, r.Flow, p.Plan)
		}
	}
	if r.PRURL != "" {
		fmt.Fprintln(w, "  flow pull request: "+r.PRURL)
	}
	if r.Note != "" {
		fmt.Fprintln(w, r.Note)
	}
}

func newFlowListCmd() *cobra.Command {
	var all, asJSON bool
	cmd := &cobra.Command{
		Use:   "list [--all] [--json]",
		Short: "List the flows of this repository, newest first",
		Args:  usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			repo := ""
			if !all {
				r, err := flowRepo()
				if err != nil {
					return fmt.Errorf("%w; --all lists the flows of every repository", err)
				}
				repo = r
			}
			d, closeDeps, err := flowEnv(cmd, "")
			if err != nil {
				return err
			}
			defer closeDeps()
			states, err := flowFuncs.List(d.Store, repo)
			if err != nil {
				return err
			}
			res := mcp.FlowListOut{Flows: []mcp.FlowListItem{}}
			for _, st := range states {
				res.Flows = append(res.Flows, mcp.ListItem(st))
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}
			w := cmd.OutOrStdout()
			if len(states) == 0 {
				fmt.Fprintln(w, "no flows")
				return nil
			}
			for _, st := range states {
				line := fmt.Sprintf("%s  %-9s %d plans: %s", st.ID, st.Status, len(st.Meta.Plans), mcp.StateCounts(st))
				if all {
					line += "  " + st.Repo
				}
				if st.PRURL != "" {
					line += "  " + st.PRURL
				}
				fmt.Fprintln(w, line)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "the flows of every repository")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the flows as JSON")
	return cmd
}

func newFlowStopCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "stop <flow>",
		Short: "Start no new run or land in a flow; those already going carry on",
		Args:  usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			return withFlow(cmd, id, func(d flow.Deps, project string, _ flow.State) error {
				if err := flowFuncs.Stop(d, project, id); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "flow %s stopping: no new run or land starts; the runs and lands already "+
					"going carry on to their end; `wavego flow resume %s` takes it up again\n", id, id)
				return nil
			})
		},
	}
}

func newFlowResumeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "resume <flow>",
		Short: "Take a stopped flow up again",
		Args:  usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			return withFlow(cmd, id, func(d flow.Deps, project string, _ flow.State) error {
				if err := flowFuncs.Resume(cmd.Context(), d, project, id); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "flow %s resumed; follow it with `wavego flow status %s`\n", id, id)
				return nil
			})
		},
	}
}

func newFlowAnswerCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "answer <flow> <plan> <text>",
		Short: "Answer a flow's question about a stuck plan: skip, retry, or a note to land it again with",
		Long: "skip leaves the plan's pull request open and lets the plans that wait for it start; retry queues\n" +
			"the plan's land again; any other answer queues it again with your words as a note for its fix\n" +
			"sessions (wavego land --note).",
		Args: usageArgs(3, -1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, name := strings.TrimSpace(args[0]), strings.TrimPrefix(strings.TrimSpace(args[1]), mcp.StorePrefix)
			text := strings.TrimSpace(strings.Join(args[2:], " "))
			if text == "" {
				return core.UsageErr(errors.New("flow answer: give the answer: skip, or retry"))
			}
			d, closeDeps, err := flowEnv(cmd, "")
			if err != nil {
				return err
			}
			defer closeDeps()
			project, st, err := openFlow(d, id)
			if err != nil {
				return err
			}
			found := false
			for _, p := range st.Plans {
				found = found || p.Name == name
			}
			if !found {
				return core.UsageErr(fmt.Errorf("flow answer: flow %s has no plan %s; its plans: %s", id, name,
					strings.Join(st.Meta.Plans, ", ")))
			}
			verdict := core.AnswerVerdict
			if strings.EqualFold(text, "skip") {
				verdict = core.OverruleVerdict
			}
			if err := flowFuncs.Answer(d.Store, project, id, name, text, verdict, core.AnsweredByCLI); err != nil {
				return err
			}
			what := "its land is queued again"
			if note := flow.NoteOf(text, verdict); note != "" {
				what += " with the note: " + note
			}
			if verdict == core.OverruleVerdict {
				what = "it is skipped; its pull request stays open and the plans that wait for it may start"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "flow %s, plan %s answered: %s\n", id, name, what)
			return nil
		},
	}
}

func newFlowAddCmd() *cobra.Command {
	var dryRun, asJSON bool
	cmd := &cobra.Command{
		Use:   "add <flow> <plan>... [--dry-run] [--json]",
		Short: "Add stored plans to the end of a flow that has not ended",
		Long: "The plans are stored plans (wavego plan put), in the order they should land. Each waits for the plans\n" +
			"of the flow it overlaps that have not merged or been skipped; the flow's supervisor starts it on its\n" +
			"next look. --dry-run checks the same, writes nothing and shows the flow's lanes after the add.",
		Args: usageArgs(2, -1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := strings.TrimSpace(args[0])
			var plans []string
			for _, a := range args[1:] {
				if a = strings.TrimPrefix(strings.TrimSpace(a), mcp.StorePrefix); a != "" {
					plans = append(plans, a)
				}
			}
			if len(plans) == 0 {
				return core.UsageErr(errors.New("flow add: name the stored plans to add"))
			}
			return withFlow(cmd, id, func(d flow.Deps, project string, st flow.State) error {
				out, err := flowFuncs.Add(cmd.Context(), d, project, id, flow.AddIn{Plans: plans, DryRun: dryRun})
				if err != nil {
					return err
				}
				if len(out.Problems) > 0 {
					return fmt.Errorf("flow add refused; nothing was written:\n  - %s", strings.Join(out.Problems, "\n  - "))
				}
				res := mcp.AddResult(st.Repo, id, plans, out, dryRun)
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				printFlowAdd(cmd.OutOrStdout(), res)
				return nil
			})
		},
	}
	f := cmd.Flags()
	f.BoolVar(&dryRun, "dry-run", false, "check the plans and show the lanes; write nothing")
	f.BoolVar(&asJSON, "json", false, "print the answer as JSON")
	return cmd
}

// printFlowAdd writes what add did, or would do: the flow's lanes and what each added plan waits for.
func printFlowAdd(w io.Writer, r mcp.FlowCreateOut) {
	names := make([]string, 0, len(r.Plans))
	for _, p := range r.Plans {
		names = append(names, p.Plan)
	}
	if r.DryRun {
		fmt.Fprintf(w, "dry run: nothing written; flow %s would get %s\n", r.Flow, strings.Join(names, ", "))
	} else {
		fmt.Fprintf(w, "flow %s: added %s; its supervisor starts each on its next look\n", r.Flow, strings.Join(names, ", "))
	}
	for i, l := range r.Lanes {
		fmt.Fprintf(w, "  lane %d: %s\n", i+1, strings.Join(l, ", "))
	}
	for _, p := range r.Plans {
		if len(p.WaitsFor) == 0 {
			fmt.Fprintf(w, "  %s waits for nothing\n", p.Plan)
			continue
		}
		fmt.Fprintf(w, "  %s waits for %s", p.Plan, strings.Join(p.WaitsFor, ", "))
		if len(p.Why) > 0 {
			fmt.Fprintf(w, " (%s)", strings.Join(p.Why, "; "))
		}
		fmt.Fprintln(w)
	}
	printPlanNotes(w, r.Plans)
	if r.DryRun {
		fmt.Fprintln(w, "next: the same without --dry-run adds the plans")
	} else {
		fmt.Fprintf(w, "next: wavego flow status %s\n", r.Flow)
	}
}

// printPlanNotes prints each plan's shared files that did not order it and its §1 tokens not read as paths
// (v2.26 SPEC S1, S2).
func printPlanNotes(w io.Writer, plans []mcp.FlowPlanOut) {
	for _, p := range plans {
		for _, n := range p.Shared {
			fmt.Fprintf(w, "  %s %s\n", p.Plan, n)
		}
		if len(p.Skipped) > 0 {
			fmt.Fprintf(w, "  %s: not read as paths: %s\n", p.Plan, strings.Join(p.Skipped, ", "))
		}
	}
}
