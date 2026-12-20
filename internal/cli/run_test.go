package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/prepare"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestRunReplaceOption: --replace reaches sched.Options.Replace; without it the option is off.
func TestRunReplaceOption(t *testing.T) {
	got := captureRun(t)
	if _, errOut, code := run(t, "run", "x", "--all", "--replace"); code != 0 || !got.Options.Replace {
		t.Fatalf("exit %d, Replace %v: %s", code, got.Options.Replace, errOut)
	}
	if _, errOut, code := run(t, "run", "x", "--all"); code != 0 || got.Options.Replace {
		t.Fatalf("exit %d, Replace %v: %s", code, got.Options.Replace, errOut)
	}
}

// TestRunAfterImpliesDetach: --after reaches the options and detaches; --branch needs --after.
func TestRunAfterImpliesDetach(t *testing.T) {
	got := captureRun(t)
	if _, errOut, code := run(t, "run", "x", "--all", "--after", "pa-20261204-100000", "--branch", "feat/demo"); code != 0 ||
		got.Options.After != "pa-20261204-100000" || got.Options.Branch != "feat/demo" || !got.Detach {
		t.Fatalf("exit %d, %+v: %s", code, got, errOut)
	}
	if _, _, code := run(t, "run", "x", "--all"); code != 0 || got.Detach || got.Options.After != "" {
		t.Fatalf("exit %d, %+v", code, got)
	}
	if _, _, code := run(t, "run", "x", "--all", "--branch", "feat/demo"); code != 2 {
		t.Fatalf("--branch alone: exit %d", code)
	}
}

// TestReportClipboardOnlyOnTerminal: the run report is printed, and copied only when stdout is a terminal.
func TestReportClipboardOnlyOnTerminal(t *testing.T) {
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Repo: t.TempDir(), Prefix: "cb"})
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Emit(core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Prefix: "cb"}))
	_ = r.Emit(core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished}))
	copies := 0
	oldCopy, oldTerm := copyClipboard, isTerminal
	t.Cleanup(func() { copyClipboard, isTerminal = oldCopy, oldTerm })
	copyClipboard = func(string) (string, error) { copies++; return "copied", nil }
	for _, term := range []bool{false, true} {
		isTerminal = func(io.Writer) bool { return term }
		var out bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		runReport(cmd, sched.Deps{Store: st}, r.ID(), nil, true)
		if !strings.Contains(out.String(), r.ID()) {
			t.Errorf("terminal %v: no report printed: %q", term, out.String())
		}
	}
	if copies != 1 {
		t.Errorf("%d copies, want 1 (terminal only)", copies)
	}
	if isTerminalReal := oldTerm(&bytes.Buffer{}); isTerminalReal {
		t.Error("a buffer counts as a terminal")
	}
}

// TestPrepareRun: with --prepare, prepare.Do runs with the plan folder and --dry-run, and its first line is
// printed; without it nothing is called; its refusal is returned.
func TestPrepareRun(t *testing.T) {
	type call struct {
		dir string
		dry bool
	}
	var calls []call
	var answer error
	old := prepareDo
	prepareDo = func(r core.Runner, repo core.Repo, st core.Store, planDir string, dryRun bool) (prepare.Result, error) {
		calls = append(calls, call{planDir, dryRun})
		return prepare.Result{Branch: "feat/demo", From: "main", Created: true, Commit: "0123456789abcdef", Plan: []string{"docs/demo"}}, answer
	}
	t.Cleanup(func() { prepareDo = old })
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)

	if err := prepareRun(cmd, sched.Deps{}, sched.Options{PlanDir: "docs/demo"}); err != nil || len(calls) != 0 {
		t.Fatalf("without --prepare: %v %v", err, calls)
	}
	if err := prepareRun(cmd, sched.Deps{}, sched.Options{PlanDir: "docs/demo", Prepare: true, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != (call{"docs/demo", true}) {
		t.Fatalf("calls %v", calls)
	}
	if s := out.String(); strings.Count(s, "\n") != 1 || !strings.Contains(s, "prepare (dry run): created feat/demo from main; would commit 1 plan files") {
		t.Fatalf("output %q", s)
	}
	answer = core.UsageErr(io.ErrUnexpectedEOF)
	if err := prepareRun(cmd, sched.Deps{}, sched.Options{PlanDir: "docs/demo", Prepare: true}); err == nil {
		t.Fatal("the refusal was not returned")
	}
}
