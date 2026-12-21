package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/testrun"
)

func init() {
	// internal/brief imports internal/testrun, so the test session's brief is wired here.
	testrun.Brief = func(in testrun.BriefInput) (string, string, error) {
		out, err := brief.Test(brief.TestInput{Area: in.Area, File: in.File, Where: in.Where, BaseURL: in.BaseURL,
			Commit: in.Commit, Changes: in.Changes, FindingsPath: in.FindingsPath, ReportPath: in.ReportPath,
			BriefPath: in.BriefPath, Worktree: in.Worktree})
		return out.Brief, out.Prompt, err
	}
	testrun.WriteReport = report.Write
	testrun.Detach = func(ctx context.Context, d testrun.Deps, o testrun.Options) (string, error) {
		return detachTest(d.Out, d.Repo.Root(), o)
	}
}

// startTest starts a test run (v2.23 T2), in the foreground or, with --detach, through testrun.Detach once
// the request is checked. Tests replace it to see what test parsed.
var startTest = func(cmd *cobra.Command, o testrun.Options) error {
	d, closeDeps, err := openDeps(cmd)
	if err != nil {
		return err
	}
	defer closeDeps()
	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()
	ints, stop := interrupts()
	defer stop()
	go func() {
		select {
		case <-ints:
			cancel()
		case <-ctx.Done():
		}
	}()
	id, err := testrun.Start(ctx, testDeps(d, newForge(d.Repo.Root()), cmd.OutOrStdout()), o)
	if !o.Detach {
		runReport(cmd, d, id, err, os.Getenv(testChildEnv) == "")
	}
	return err
}

// testJira is the Jira forge of a repository of tickets.jira_projects; tests replace it.
var testJira = questions.JiraForge

// newIssues returns the issue forge of a repository whose forge files none; tests replace it.
var newIssues = func(root string) core.IssueForge { return forge.NewIssues(root, core.ExecRunner{}) }

// testDeps are the deps of a test run from those of the command line: its sessions under the machine's queue
// as kind test (T2), its findings filed through the repository's forge.
func testDeps(d sched.Deps, f core.Forge, out io.Writer) testrun.Deps {
	td := testrun.Deps{Cfg: d.Cfg, Repo: d.Repo, Store: d.Store, Queue: d.Queue, Launcher: d.Launcher,
		Pub: d.Publisher, Clock: d.Clock, Runner: d.Runner, Out: out}
	if i, ok := f.(core.IssueForge); ok {
		td.Issues = i
	} else if f != nil {
		td.Issues = newIssues(d.Repo.Root())
	}
	if root := d.Repo.Root(); d.Cfg.Tickets.JiraProject(root) != "" {
		// A repository of tickets.jira_projects files its findings as Jira tickets, never as GitHub issues.
		td.Issues = nil
		if j, err := testJira(d.Cfg.Tickets, root); err != nil {
			fmt.Fprintf(out, "warning: the Jira project of %s cannot be reached: %v; findings will not be filed\n", root, err)
		} else {
			td.Jira = j
		}
	}
	if d.Queue != nil {
		project, err := projectOf(d.Store, d.Repo.Root())
		if err != nil || project == "" {
			project = filepath.Base(d.Repo.Root())
		}
		// Every area at once (one batch), as many as the machine's memory admits.
		td.Leaser = &queue.Leaser{Q: d.Queue, Project: project, Clock: d.Clock}
	}
	return td
}

// testChildEnv marks the background process of a detached test run.
const testChildEnv = "WAVEGO_TEST_DETACHED"

// testArgs returns the command line of the background process of a detached test run: the request Start
// checked, with its place, commit and areas spelled out.
func testArgs(o testrun.Options) []string {
	args := []string{"test", "--" + o.Where}
	if o.Commit != "" {
		args = append(args, "--commit", o.Commit)
	}
	for _, a := range o.Areas {
		args = append(args, "--area", a)
	}
	for _, f := range []struct{ flag, v string }{{"since", o.Since}, {"after-deploy", o.After.Deploy},
		{"after-land", o.After.Land}, {"after-flow", o.After.Flow}, {"after-plan-run", o.After.PlanRun}} {
		if f.v != "" {
			args = append(args, "--"+f.flag, f.v)
		}
	}
	return args
}

// testStarted finds the run id in the lines a test run prints ("test <id>: ...").
var testStarted = regexp.MustCompile(`test (test-[0-9A-Za-z-]+): `)

// detachTest starts the test run of o detached, as `deploy --detach` does, from the repository's folder dir,
// prints its run id once the background process made the run and returns it; "" when the background process
// ended first (a request left to the test run that runs) or has not named its run yet.
var detachTest = func(out io.Writer, dir string, o testrun.Options) (string, error) {
	cfg, err := config.Load()
	if err != nil {
		return "", core.UsageErr(err)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the wavego binary: %w; run without --detach", err)
	}
	logDir := filepath.Join(cfg.Home, "test")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return "", err
	}
	stamp := time.Now().Format("20060102-150405.000000000")
	logPath := filepath.Join(logDir, "test-"+stamp+".log")
	unit := "wavego-test-" + strings.ReplaceAll(stamp, ".", "-")
	var pid int
	how, warning, err := startDetached(bg.Options{
		Unit: unit, Argv: append([]string{exe}, testArgs(o)...), Dir: dir, LogPath: logPath,
		Env: append(os.Environ(), testChildEnv+"=1"), Started: func(p int) { pid = p },
	})
	if err != nil {
		return "", fmt.Errorf("start the test run in the background: %w; run without --detach", err)
	}
	if warning != "" {
		fmt.Fprintln(out, "warning: "+warning)
	}
	where := "unit " + unit
	alive := func() bool { return landUnitActive(unit) }
	if how != bg.HowUnit {
		where = fmt.Sprintf("pid %d", pid)
		alive = func() bool { return syscall.Kill(pid, 0) == nil }
	}
	deadline := time.Now().Add(detachWait)
	for {
		b, _ := os.ReadFile(logPath)
		if m := testStarted.FindSubmatch(b); m != nil {
			id := string(m[1])
			fmt.Fprintf(out, "test %s started in the background (%s); follow it with `wavego status %s`, "+
				"stop it with `wavego stop %s`; its log is %s\n", id, where, id, id, logPath)
			return id, nil
		}
		if !alive() {
			b, _ := os.ReadFile(logPath)
			if testStarted.Match(b) {
				continue // it named its run as it ended
			}
			fmt.Fprint(out, string(bytes.TrimSpace(b))+"\n")
			if landFailed.Match(b) {
				return "", fmt.Errorf("the test run ended before it started; its log is %s", logPath)
			}
			return "", nil
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(out, "test run started in the background (%s) and has not named its run yet; its log is %s\n", where, logPath)
			return "", nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// checkTests is `wavego test --check`: it prints the problems of the current repository's TESTS.md (T1).
var checkTests = func(cmd *cobra.Command) error {
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := gitx.Open(wd)
	if err != nil {
		return core.UsageErr(fmt.Errorf("wavego test works on the repository of the current folder: %w", err))
	}
	_, ok, problems := testrun.Load(repo.Root())
	if !ok {
		return core.UsageErr(fmt.Errorf("%s has no %s", repo.Root(), testrun.FileName))
	}
	if len(problems) == 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: no problems\n", testrun.FileName)
		return nil
	}
	for _, p := range problems {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", testrun.FileName, p)
	}
	return fmt.Errorf("%s has %d problem(s)", testrun.FileName, len(problems))
}

// newTestCmd is `wavego test [--local|--staging] [--area <name>]... [--check]` (v2.23 T1, T2): test the app
// of the current repository by the areas of its .wavego/TESTS.md..
func newTestCmd() *cobra.Command {
	var o testrun.Options
	var local, staging, check bool
	cmd := &cobra.Command{
		Use:   "test [--local|--staging] [--area <name>]... [--commit <sha>] [--detach] [--check]",
		Short: "Test the app of the current repository by the areas of its .wavego/TESTS.md",
		Long: "Run in a repository with a .wavego/TESTS.md. wavego starts one session per area, all at once\n" +
			"through the machine's queue, against the app running locally (--local) or on staging (--staging);\n" +
			"each writes its findings, which become issues. --check only reports the file's problems.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if check {
				return checkTests(cmd)
			}
			if local && staging {
				return core.UsageErr(errors.New("give --local or --staging, not both"))
			}
			switch {
			case local:
				o.Where = testrun.WhereLocal
			case staging:
				o.Where = testrun.WhereStaging
			}
			o.Commit = strings.TrimSpace(o.Commit)
			areas := o.Areas[:0]
			for _, a := range o.Areas {
				if a = strings.TrimSpace(a); a != "" {
					areas = append(areas, a)
				}
			}
			o.Areas = areas
			return startTest(cmd, o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&local, "local", false, "test the app at the file's local: URL, started with local-start when given")
	f.BoolVar(&staging, "staging", false, "test the app at the file's staging: URL")
	f.StringArrayVar(&o.Areas, "area", nil, "test this area only; give it again for more; default every area")
	f.StringVar(&o.Commit, "commit", "", "the commit under test; default the head of the default branch")
	f.BoolVar(&o.Detach, "detach", false, "run in the background; follow it with status, logs, stop")
	f.BoolVar(&check, "check", false, "only report the problems of .wavego/TESTS.md")
	// What a background test run, or one after a deploy, is given by the process that checked it.
	for _, h := range []struct {
		name string
		v    *string
	}{{"since", &o.Since}, {"after-deploy", &o.After.Deploy}, {"after-land", &o.After.Land},
		{"after-flow", &o.After.Flow}, {"after-plan-run", &o.After.PlanRun}} {
		f.StringVar(h.v, h.name, "", "")
		_ = f.MarkHidden(h.name)
	}
	return cmd
}
