package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// realTicketFlow is the flow the wiring gives. TestMain swaps it out for the whole package, so no test of
// this package reaches Claude, gh or `wavego run` through a poll: a Deps without the flow's functions leaves
// every ticket where it is.
var realTicketFlow = ticketFlow

func TestMain(m *testing.M) {
	ticketFlow = func(config.Config) tickets.Deps { return tickets.Deps{} }
	checkAvailable = func() (int64, error) { return 64 << 30, nil } // a busy machine must not change a check's cap
	os.Exit(m.Run())
}

// fakeRunner records the commands and answers each with out, errOut and exit.
type fakeRunner struct {
	calls       [][]string
	out, errOut string
	exit        int
}

func (f *fakeRunner) Run(_ context.Context, dir, name string, args ...string) (string, string, int, error) {
	f.calls = append(f.calls, append([]string{dir}, args...))
	return f.out, f.errOut, f.exit, nil
}

func TestTicketFlowIsWired(t *testing.T) {
	d := realTicketFlow(config.Config{Home: t.TempDir()})
	if d.Plan == nil || d.Start == nil || d.RunState == nil || d.Guard == nil || d.Land == nil {
		t.Errorf("the flow lacks a function: %+v", d)
	}
	cfg := config.Config{Home: "/h", Tickets: config.Default().Tickets}
	if got := ticketDeps(cfg); got.Forge == nil || got.Home != "/h" || got.Now == nil || got.Config.Label != "wavego" {
		t.Errorf("ticketDeps %+v", got)
	}
}

func TestStartTicket(t *testing.T) {
	if got := startArgs("issue-7", "", ""); !slices.Equal(got, []string{"run", "store:issue-7", "--all", "--detach", "--prepare"}) {
		t.Errorf("args %q", got)
	}
	got := startArgs("issue-8", "i7-20261201-090000", "")
	if !slices.Equal(got, []string{"run", "store:issue-8", "--all", "--after", "i7-20261201-090000", "--detach", "--prepare"}) {
		t.Errorf("args with after %q", got)
	}

	old := ticketRunner
	t.Cleanup(func() { ticketRunner = old })
	r := &fakeRunner{out: "prepared feat/i7\nstarted i7-20261201-090000 (detached)\n"}
	ticketRunner = r
	cfg := config.Config{Home: t.TempDir()}
	id, err := startTicket(context.Background(), cfg, "/src/alpha", "issue-7", "")
	if err != nil || id != "i7-20261201-090000" || len(r.calls) != 1 || r.calls[0][0] != "/src/alpha" {
		t.Errorf("start: %q %v %q", id, err, r.calls)
	}

	ticketRunner = &fakeRunner{errOut: "wavego: the plan has a cycle\n", exit: 2}
	if _, err := startTicket(context.Background(), cfg, "/src/alpha", "issue-7", ""); err == nil || !strings.Contains(err.Error(), "the plan has a cycle") {
		t.Errorf("failed start: %v", err)
	}
}

func TestReportNotes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "report.md")
	text := "PACKAGE: 1.1 The flag\nSTATUS: done\nHOW TO TRY: run `wavego run --fast`\n- **What to look at:** the help text\n" +
		"What to look at:\nnothing else\n"
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := reportNotes(file); !slices.Equal(got, []string{"run `wavego run --fast`", "the help text"}) {
		t.Errorf("notes %q", got)
	}
	if got := reportNotes(filepath.Join(t.TempDir(), "none.md")); got != nil {
		t.Errorf("missing report: %q", got)
	}
}

func TestPRNumber(t *testing.T) {
	for url, want := range map[string]int{"https://forge.test/o/r/pull/12": 12, "https://forge.test/o/r/pull/12/": 12, "": 0, "x": 0} {
		if got := prNumber(url); got != want {
			t.Errorf("prNumber(%q) = %d", url, got)
		}
	}
}

// TestTicketRunInfo reads runs from a real store: a finished run with its pull request, a stopped one whose
// triage runs, and a land.
func TestTicketRunInfo(t *testing.T) {
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	add := func(prefix string, evs ...core.Event) string {
		t.Helper()
		r, err := st.CreateRun(core.RunMeta{Project: "alpha", Repo: "/src/alpha", PlanDir: "issue-7", Prefix: prefix})
		if err != nil {
			t.Fatal(err)
		}
		all := append([]core.Event{core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Project: "alpha",
			Repo: "/src/alpha", Plan: "issue-7", Prefix: prefix})}, evs...)
		for _, e := range all {
			if err := r.Emit(e); err != nil {
				t.Fatal(err)
			}
		}
		return r.ID()
	}
	done := add("i7",
		core.NewEvent(core.EvPROpened, core.PROpenedData{URL: "https://forge.test/o/r/pull/12"}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished}))
	stopped := add("i8",
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunStopped, Reason: "package 1.1 failed"}),
		core.NewEvent(core.EvTriageStarted, core.TriageStartedData{Session: "s"}))
	inBatch := func(e core.Event) core.Event { e.Batch, e.Pkg = 1, "pr-12"; return e }
	landed := add(core.LandPrefix,
		core.NewEvent(core.EvBatchStarted, core.BatchStartedData{Packages: []core.PackageID{"pr-12"}}),
		inBatch(core.NewEvent(core.EvPkgFinalized, core.PkgFinalizedData{Verdict: core.VerdictMerged, Reason: "merged"})),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished, Reason: "1 of 1 merged"}))
	left := add(core.LandPrefix,
		core.NewEvent(core.EvBatchStarted, core.BatchStartedData{Packages: []core.PackageID{"pr-12"}}),
		inBatch(core.NewEvent(core.EvPkgFinalized, core.PkgFinalizedData{Verdict: core.VerdictLeft, Reason: "the base does not merge"})),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished, Reason: "0 of 1 merged"}))
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Home: home}

	info, err := ticketRunInfo(cfg, done)
	if err != nil || info.Status != core.RunFinished || info.PR != 12 || info.Merged {
		t.Errorf("finished run: %+v %v", info, err)
	}
	info, err = ticketRunInfo(cfg, stopped)
	if err != nil || info.Status != core.RunStopped || info.PR != 0 || !info.TriageRunning || info.Reason != "package 1.1 failed" {
		t.Errorf("stopped run: %+v %v", info, err)
	}
	info, err = ticketRunInfo(cfg, landed)
	if err != nil || !info.Merged || info.Status != core.RunFinished {
		t.Errorf("merged land: %+v %v", info, err)
	}
	info, err = ticketRunInfo(cfg, left)
	if err != nil || info.Merged || info.Reason != "the base does not merge" {
		t.Errorf("land without a merge: %+v %v", info, err)
	}
	if _, err := ticketRunInfo(cfg, "nope-20261201-090000"); err == nil {
		t.Error("a missing run gave no error")
	}
	if _, err := ticketRunInfo(cfg, ""); err == nil {
		t.Error("no run gave no error")
	}
}

// TestResumeTicket: the flow resumes a run a signal interrupted with `wavego resume <run> --detach` in the
// repository; a refused resume is an error with what it printed (v2.13 D4).
func TestResumeTicket(t *testing.T) {
	if d := realTicketFlow(config.Config{Home: t.TempDir()}); d.Resume == nil {
		t.Error("the flow has no Resume")
	}
	old := ticketRunner
	t.Cleanup(func() { ticketRunner = old })
	r := &fakeRunner{out: "resumed i7-20261201-090000 (detached)\n"}
	ticketRunner = r
	if err := resumeTicket(context.Background(), "/src/alpha", "i7-20261201-090000"); err != nil {
		t.Errorf("resume: %v", err)
	}
	if len(r.calls) != 1 || !slices.Equal(r.calls[0], []string{"/src/alpha", "resume", "i7-20261201-090000", "--detach"}) {
		t.Errorf("calls %q", r.calls)
	}
	ticketRunner = &fakeRunner{errOut: "wavego: the run's supervisor is still alive\n", exit: 1}
	if err := resumeTicket(context.Background(), "/src/alpha", "i7-20261201-090000"); err == nil ||
		!strings.Contains(err.Error(), "supervisor is still alive") {
		t.Errorf("refused resume: %v", err)
	}
}

// TestTicketRunInfoStopBy: who stopped a run reaches the flow.
func TestTicketRunInfoStopBy(t *testing.T) {
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(core.RunMeta{Project: "alpha", Repo: "/src/alpha", PlanDir: "issue-7", Prefix: "i7"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Project: "alpha", Repo: "/src/alpha", Plan: "issue-7", Prefix: "i7"}),
		core.NewEvent(core.EvRunStopping, core.ByData{By: "signal"}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunInterrupted, Reason: "stopped during batch 1"}),
	} {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	id := r.ID()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := ticketRunInfo(config.Config{Home: home}, id)
	if err != nil || info.Status != core.RunInterrupted || info.StopBy != "signal" {
		t.Errorf("signalled run: %+v %v", info, err)
	}
}
