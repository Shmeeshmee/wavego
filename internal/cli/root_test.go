package cli

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/scaffold"
)

func run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	t.Setenv("WAVEGO_HOME", t.TempDir())
	var o, e bytes.Buffer
	code = Main("test", args, &o, &e)
	return o.String(), e.String(), code
}

// captureRun replaces the run stub for one test and returns what it received.
func captureRun(t *testing.T) *runRequest {
	t.Helper()
	got, _ := captureRunCmd(t)
	return got
}

// captureRunCmd is captureRun that also returns whether the run command was given --replace.
func captureRunCmd(t *testing.T) (*runRequest, *bool) {
	t.Helper()
	got, replace := &runRequest{}, new(bool)
	old := startRun
	startRun = func(cmd *cobra.Command, r runRequest) error { *got, *replace = r, replaceRequested(cmd); return nil }
	t.Cleanup(func() { startRun = old })
	return got, replace
}

var commands = []string{"run", "resume", "stop", "rollback", "status", "report", "trace", "logs", "queue",
	"check", "serve", "mcp", "doctor", "gc", "purge", "allow", "version", "questions", "answer"}

func TestHelpListsEveryCommand(t *testing.T) {
	out, _, code := run(t, "--help")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, c := range commands {
		if !strings.Contains(out, "\n  "+c+" ") {
			t.Errorf("help does not list %s:\n%s", c, out)
		}
	}
	if strings.Contains(out, "_supervise") || strings.Contains(out, "completion") {
		t.Errorf("help shows a hidden flag or completion:\n%s", out)
	}
	if out2, _, _ := run(t); out2 != out {
		t.Error("no arguments does not print the help")
	}
}

func TestLegacyFormReachesRun(t *testing.T) {
	got := captureRun(t)
	_, errOut, code := run(t, "docs/x", "--all", "--max", "2", "--headless", "--dry-run")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	o := got.Options
	if o.PlanDir != "docs/x" || !o.All || o.Max != 2 || !o.DryRun || o.Batches != nil || got.Detach {
		t.Fatalf("%+v", got)
	}
}

func TestRunFlags(t *testing.T) {
	got := captureRun(t)
	_, errOut, code := run(t, "run", "docs/x/", "1.1", "1.2", "--then", "2.1", "2.2", "--then", "3.1",
		"--pr", "batch", "--detach", "--notes", "1.2=n.txt", "--unhold", "--no-push",
		"--timeout", "2h", "--idle-timeout", "1d", "--force", "--headless")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	o := got.Options
	want := [][]core.PackageID{{"1.1", "1.2"}, {"2.1", "2.2"}, {"3.1"}}
	if o.PlanDir != "docs/x" || o.All || !reflect.DeepEqual(o.Batches, want) || o.PR != core.PRBatch || !got.Detach ||
		o.Notes["1.2"] != "n.txt" || !o.Unhold || !o.NoPush || o.Timeout != 2*time.Hour || o.IdleTimeout != 24*time.Hour ||
		!o.Force || o.Max != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestPurgeRegistered(t *testing.T) {
	c, _, err := NewRoot("test").Find([]string{"purge"})
	if err != nil || c.Name() != "purge" || c.Flags().Lookup("dry-run") == nil {
		t.Fatalf("purge: %v %v", c, err)
	}
}

func TestRunReplace(t *testing.T) {
	got, replace := captureRunCmd(t)
	_, errOut, code := run(t, "run", "x", "--all", "--replace")
	if code != 0 || !*replace || got.Options.PlanDir != "x" || !got.Options.All {
		t.Fatalf("exit %d replace %v %+v: %s", code, *replace, got, errOut)
	}
	_, errOut, code = run(t, "x", "--all", "--headless")
	if code != 0 || *replace {
		t.Fatalf("without --replace: exit %d replace %v: %s", code, *replace, errOut)
	}
	_, errOut, code = run(t, "x", "--all", "--replace", "--headless")
	if code != 0 || !*replace {
		t.Fatalf("legacy form: exit %d replace %v: %s", code, *replace, errOut)
	}
}

func TestStubsAndExitCodes(t *testing.T) {
	cases := []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"run", "docs/x"}, core.ExitUsage, "--all"},
		{[]string{"run", "docs/x", "--all", "1.1"}, core.ExitUsage, "--all"},
		{[]string{"run", "docs/x", "--all", "--pr", "sometimes"}, core.ExitUsage, "none, plan or batch"},
		{[]string{"run", "docs/x", "--all", "--timeout", "soon"}, core.ExitUsage, "90m"},
		{[]string{"run", "docs/x", "1.1", "--notes", "oops"}, core.ExitUsage, "PKG=FILE"},
		{[]string{"run", "docs/x", "--all", "--bogus"}, core.ExitUsage, "unknown flag"},
		{[]string{"run"}, core.ExitUsage, "at least 1"},
		{[]string{"logs", "only-one"}, core.ExitUsage, "at least 2"},
		{[]string{"queue", "extra"}, core.ExitUsage, "at most 0"},
		{[]string{"check"}, core.ExitUsage, "at least 1"},
		{[]string{"purge", "extra"}, core.ExitUsage, "at most 0"},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			_, errOut, code := run(t, c.args...)
			if code != c.code || !strings.Contains(errOut, c.msg) {
				t.Fatalf("exit %d, want %d; stderr %q, want %q", code, c.code, errOut, c.msg)
			}
		})
	}
}

func TestNormalize(t *testing.T) {
	root := NewRoot("test")
	cases := map[string]string{
		"":                                 "",
		"docs/v1 --all --max 3 --headless": "run docs/v1 --all --max 3",
		"docs/v1 --resume-batches --all --headless": "resume docs/v1",
		"docs/v1 --all --max 3 --resume-batches":    "resume docs/v1 --max 3",
		"run docs/v1 1.1 --then 2.1 2.2 --max 2":    "run docs/v1 1.1 --then=2.1,2.2 --max 2",
		"run docs/v1 1.1 --then":                    "run docs/v1 1.1 --then",
		"run docs/v1 1.1 -- --then 2.1":             "run docs/v1 1.1 -- --then 2.1",
		"status docs/v1":                            "status docs/v1",
		"--help":                                    "--help",
		"help run":                                  "help run",
	}
	for in, want := range cases {
		got := strings.Join(Normalize(root, strings.Fields(in)), " ")
		if got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunAfterBranch(t *testing.T) {
	var after, branch string
	got := &runRequest{}
	old := startRun
	startRun = func(cmd *cobra.Command, r runRequest) error {
		*got = r
		after, branch = chainRequested(cmd)
		return nil
	}
	t.Cleanup(func() { startRun = old })
	_, errOut, code := run(t, "run", "x", "--all", "--after", "y", "--branch", "z")
	if code != 0 || after != "y" || branch != "z" || got.Options.PlanDir != "x" || !got.Options.All {
		t.Fatalf("exit %d after %q branch %q %+v: %s", code, after, branch, got, errOut)
	}
	_, errOut, code = run(t, "x", "--all", "--headless", "--after", "y")
	if code != 0 || after != "y" || branch != "" {
		t.Fatalf("legacy form: exit %d after %q branch %q: %s", code, after, branch, errOut)
	}
}

func TestInitReachesItsCode(t *testing.T) {
	var gotDir string
	var gotOpt scaffold.Options
	old := initPlan
	initPlan = func(_ *cobra.Command, dir string, o scaffold.Options) error { gotDir, gotOpt = dir, o; return nil }
	_, errOut, code := run(t, "init", "d/", "--prefix", "dm", "--title", "Demo")
	if code != 0 || gotDir != "d" || gotOpt != (scaffold.Options{Prefix: "dm", Title: "Demo"}) {
		t.Fatalf("exit %d dir %q %+v: %s", code, gotDir, gotOpt, errOut)
	}
	initPlan = old
	if _, errOut, code = run(t, "init"); code != core.ExitUsage {
		t.Fatalf("no folder: exit %d: %s", code, errOut)
	}
}

// TestBudgetAndRequireCapReachRunAndResume shows that run --budget 5 --require-cap and resume --budget 5
// reach their code with the values, and that a bad amount is a usage error.
func TestBudgetAndRequireCapReachRunAndResume(t *testing.T) {
	var budget float64
	var given, requireCap bool
	got := &runRequest{}
	oldRun := startRun
	startRun = func(cmd *cobra.Command, r runRequest) error {
		*got = r
		budget, given = budgetRequested(cmd)
		requireCap = requireCapRequested(cmd)
		return nil
	}
	t.Cleanup(func() { startRun = oldRun })
	_, errOut, code := run(t, "run", "x", "--all", "--budget", "5", "--require-cap")
	if code != 0 || budget != 5 || !given || !requireCap || got.Options.PlanDir != "x" {
		t.Fatalf("exit %d budget %v given %v require-cap %v: %s", code, budget, given, requireCap, errOut)
	}
	_, errOut, code = run(t, "run", "x", "--all", "--budget", "$12.50")
	if code != 0 || budget != 12.5 || requireCap {
		t.Fatalf("dollar sign: exit %d budget %v require-cap %v: %s", code, budget, requireCap, errOut)
	}
	_, errOut, code = run(t, "run", "x", "--all")
	if code != 0 || given || requireCap {
		t.Fatalf("without the flags: exit %d given %v require-cap %v: %s", code, given, requireCap, errOut)
	}
	if _, errOut, code = run(t, "run", "x", "--all", "--budget", "lots"); code != core.ExitUsage || !strings.Contains(errOut, "lots") {
		t.Fatalf("bad budget: exit %d: %s", code, errOut)
	}

	var target string
	oldResume := startResume
	startResume = func(cmd *cobra.Command, r resumeRequest) error {
		target = r.Target
		budget, given = budgetRequested(cmd)
		return nil
	}
	t.Cleanup(func() { startResume = oldResume })
	_, errOut, code = run(t, "resume", "x", "--budget", "5")
	if code != 0 || budget != 5 || !given || target != "x" {
		t.Fatalf("resume: exit %d budget %v given %v target %q: %s", code, budget, given, target, errOut)
	}
	if _, errOut, code = run(t, "resume", "x", "--require-cap"); code != core.ExitUsage {
		t.Fatalf("resume --require-cap: exit %d: %s", code, errOut)
	}
}

// TestAllowReachesItsCode shows that allow parses its path and flags.
func TestAllowReachesItsCode(t *testing.T) {
	var got allowRequest
	old := runAllow
	runAllow = func(_ *cobra.Command, r allowRequest) error { got = r; return nil }
	t.Cleanup(func() { runAllow = old })
	_, errOut, code := run(t, "allow", "--list")
	if code != 0 || got != (allowRequest{List: true}) {
		t.Fatalf("--list: exit %d %+v: %s", code, got, errOut)
	}
	if _, errOut, code = run(t, "allow", "/home/user/code", "--parent", "--remove"); code != 0 ||
		got != (allowRequest{Path: "/home/user/code", Parent: true, Remove: true}) {
		t.Fatalf("path: exit %d %+v: %s", code, got, errOut)
	}
	if _, errOut, code = run(t, "allow", "a", "b"); code != core.ExitUsage {
		t.Fatalf("two paths: exit %d: %s", code, errOut)
	}
}

// TestLandReachesItsCode shows that land parses its flags and reaches its code with them.
func TestLandReachesItsCode(t *testing.T) {
	var got landRequest
	var calls int
	old := startLand
	startLand = func(_ *cobra.Command, r landRequest) error { got, calls = r, calls+1; return nil }
	t.Cleanup(func() { startLand = old })

	_, errOut, code := run(t, "land", "--dry-run", "--pr", "3", "--pr", "4")
	if code != 0 || calls != 1 {
		t.Fatalf("exit %d calls %d: %s", code, calls, errOut)
	}
	o := got.Options
	if !reflect.DeepEqual(o.PRs, []int{3, 4}) || !o.DryRun || o.All || o.NoMerge || o.Max != 0 || o.Budget != 0 || got.Detach {
		t.Fatalf("%+v", got)
	}
	_, errOut, code = run(t, "land", "--all", "--detach", "--max", "2", "--budget", "$7.5", "--no-merge")
	if o := got.Options; code != 0 || !o.All || !got.Detach || o.Max != 2 || o.Budget != 7.5 || !o.NoMerge || o.DryRun || o.PRs != nil {
		t.Fatalf("exit %d %+v: %s", code, got, errOut)
	}
	for _, c := range []struct {
		args []string
		msg  string
	}{
		{[]string{"land", "--all", "--pr", "3"}, "--all"},
		{[]string{"land", "--pr", "0"}, "--pr 0"},
		{[]string{"land", "--pr", "x"}, "invalid argument"},
		{[]string{"land", "--max", "-1"}, "--max -1"},
		{[]string{"land", "extra"}, "at most 0"},
	} {
		if _, errOut, code := run(t, c.args...); code != core.ExitUsage || !strings.Contains(errOut, c.msg) {
			t.Errorf("%q: exit %d: %s", c.args, code, errOut)
		}
	}
	if calls != 2 {
		t.Fatalf("a bad command line reached land: %d calls", calls)
	}
}

// TestLandRegistered shows that land is a command with its help, while it is hidden from the list.
func TestLandRegistered(t *testing.T) {
	out, errOut, code := run(t, "land", "--help")
	if code != 0 || !strings.Contains(out, "--no-merge") || !strings.Contains(out, "--pr") {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
}

// TestRunPrepareFlag shows that run takes --prepare.
func TestRunPrepareFlag(t *testing.T) {
	var prep, called bool
	old := startRun
	startRun = func(cmd *cobra.Command, r runRequest) error { prep, called = prepareRequested(cmd), true; return nil }
	t.Cleanup(func() { startRun = old })
	if _, errOut, code := run(t, "run", "docs/x", "--all", "--prepare"); code != 0 || !called || !prep {
		t.Fatalf("exit %d called %v prepare %v: %s", code, called, prep, errOut)
	}
	if _, _, code := run(t, "run", "docs/x", "--all"); code != 0 || prep {
		t.Fatalf("without --prepare: exit %d prepare %v", code, prep)
	}
}
