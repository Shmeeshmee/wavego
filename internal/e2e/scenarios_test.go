package e2e

// The end-to-end scenarios of docs/DESIGN.md ("Tests"), one test each: the real wavego binary runs the harness
// plan against fakeclaude.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestE2EHappyPathTwoBatches: both batches run, are integrated, and the text commands read the run.
func TestE2EHappyPathTwoBatches(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	runOut := mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	st, evs := state(t, h)
	md, err := os.ReadFile(filepath.Join(onlyRun(t, h), "RUN-REPORT.md"))
	if err != nil || !strings.Contains(runOut, strings.TrimSpace(string(md))) {
		t.Errorf("the foreground run did not write and print RUN-REPORT.md: %v\n%s", err, runOut)
	}
	if strings.Contains(runOut, "clipboard:") {
		t.Errorf("a clipboard line although standard output is not a terminal (v1.2 SPEC §5):\n%s", runOut)
	}
	if len(st.Batches) != 2 || count(evs, core.EvIntegrationFinished, "") != 2 {
		t.Errorf("%d batches, %d integrations", len(st.Batches), count(evs, core.EvIntegrationFinished, ""))
	}
	if got := len(h.Calls()); got != 5 {
		t.Errorf("%d sessions, want 5 (three packages, two integrations)", got)
	}
	out := mustRun(t, h, 0, "status", st.ID)
	if !strings.Contains(out, "2.1") {
		t.Errorf("status does not show 2.1:\n%s", out)
	}
	if out := mustRun(t, h, 0, "report", st.ID); !strings.Contains(out, "1.2") {
		t.Errorf("report does not show 1.2:\n%s", out)
	}
	if out := mustRun(t, h, 0, "trace", st.ID); strings.TrimSpace(out) == "" {
		t.Error("trace printed nothing")
	}
}

// TestE2EPackageStopsThenResume: a package whose report says STATUS: stopped stops the run before the
// integration; resume continues its own session and finishes the run.
func TestE2EPackageStopsThenResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("1.2", []Step{
		{"write": "fake/1.2.txt", "text": "half\n"},
		{"commit": "e2e(1.2): half"},
		{"report": "PACKAGE: 1.2\nSTATUS: stopped\nSTOP REASON: needs a person\n"},
	})
	mustRun(t, h, 1, "run", Plan, "--all")
	st, evs := state(t, h)
	p := pkgState(st, "1.2")
	if st.Status != core.RunStopped || p == nil || p.Status != core.PkgLeft || p.Stage != core.StageReport {
		t.Fatalf("run %s, 1.2 %+v; want stopped, 1.2 left at report", st.Status, p)
	}
	if count(evs, core.EvIntegrationStarted, "") != 0 || len(callsOf(h, "2.1")) != 0 {
		t.Error("the run went on after a stopped package")
	}
	if _, err := os.Stat(filepath.Join(h.Root, "repo-"+Prefix+"-1.2")); err != nil {
		t.Errorf("the worktree of 1.2 was not kept: %v", err)
	}

	// 1.2 is left with a commit beyond the base: a new session continues its branch (v2.5 SPEC §3).
	h.Script("1.2", []Step{
		{"write": "fake/1.2.txt", "text": "whole\n"},
		{"commit": "e2e(1.2): the rest"},
		{"report": "PACKAGE: 1.2\nSTATUS: done\n"},
	})
	mustRun(t, h, 0, "resume", Plan)
	assertFinished(t, h)
	calls := callsOf(h, "1.2")
	if len(calls) != 2 || calls[1].Resume != "" {
		t.Fatalf("1.2 calls %+v: want a second, new session continuing the branch", calls)
	}
	if log := h.Git("log", "--format=%s", Feature); !strings.Contains(log, "e2e(1.2): half") || !strings.Contains(log, "e2e(1.2): the rest") {
		t.Errorf("the branch was not continued:\n%s", log)
	}
	if !strings.Contains(calls[1].Prompt, "1.2") {
		t.Errorf("the resumed prompt does not name the package: %q", calls[1].Prompt)
	}
	if len(callsOf(h, "1.1")) != 1 {
		t.Error("the done package 1.1 ran again")
	}
}

// TestE2ESessionDiesThenResume: a session killed by a signal fails its package; resume finishes it.
func TestE2ESessionDiesThenResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("1.1", []Step{{"write": "fake/1.1.txt", "text": "x\n"}, {"kill": "SIGKILL"}})
	h.Script("1.1.resume", donePkg("1.1"))
	mustRun(t, h, 1, "run", Plan, "--all")
	st, _ := state(t, h)
	p := pkgState(st, "1.1")
	if p == nil || p.Status != core.PkgFailed || p.Stage != core.StageSession || !strings.Contains(p.Reason, "SIGKILL") {
		t.Fatalf("1.1 %+v; want failed at session, killed by SIGKILL", p)
	}
	if q := pkgState(st, "1.2"); q == nil || q.Status != core.PkgDone {
		t.Errorf("1.2 %+v: the other package of the batch should finish", q)
	}

	mustRun(t, h, 0, "resume")
	assertFinished(t, h)
	if calls := callsOf(h, "1.1"); len(calls) != 2 || calls[1].Resume != calls[0].SessionID {
		t.Errorf("1.1 calls %+v: want a resume of the first session", calls)
	}
}

// TestE2ESessionHangsThenResume: a session without output, CPU or file change is stopped as stalled; resume
// finishes it.
func TestE2ESessionHangsThenResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("2.1", append(donePkg("2.1")[:2], Step{"hang": true}))
	mustRun(t, h, 1, "run", Plan, "--all", "--idle-timeout", "1s")
	st, _ := state(t, h)
	p := pkgState(st, "2.1")
	if p == nil || p.Status != core.PkgFailed || p.Stage != core.StageStalled || p.Session.Timeout != "stall" {
		t.Fatalf("2.1 %+v; want failed at stalled", p)
	}
	if len(st.Batches) < 1 || st.Batches[0].Status != core.BatchDone {
		t.Errorf("batch 1 %+v, want done", st.Batches)
	}

	mustRun(t, h, 0, "resume", Plan)
	assertFinished(t, h)
	if calls := callsOf(h, "2.1"); len(calls) != 2 || calls[1].Resume != calls[0].SessionID {
		t.Errorf("2.1 calls %+v: want a resume of the first session", calls)
	}
}

// TestE2EReportInMainCheckout: a report written to the legacy path in the main checkout is moved into the
// store and counts; the main checkout stays clean.
func TestE2EReportInMainCheckout(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("1.1", append([]Step{{"report_in": "main"}}, donePkg("1.1")...))
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	legacy := filepath.Join(h.Repo, ".claude", "runs", Prefix, "1.1.report.md")
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Errorf("the report stayed in the main checkout: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(onlyRun(t, h), "packages", "1.1", "report.md"))
	if err != nil || !strings.Contains(string(b), "STATUS: done") {
		t.Errorf("report in the store: %v %q", err, b)
	}
}

// TestE2EDrainThenResume: `wavego stop` drains a background run: the running session finishes, nothing new
// starts, no integration runs; resume does the rest.
func TestE2EDrainThenResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	for _, p := range Batches[0] {
		h.Script(p, donePkg(p, Step{"sleep_ms": 1500}))
	}
	id := detached(t, h, "run", Plan, "--all", "--max", "1")
	waitFor(t, h, "a session to start", has(core.EvSessionStarted, ""))
	out := mustRun(t, h, 0, "stop", id)
	if !strings.Contains(out, "drain") {
		t.Errorf("stop said %q", out)
	}
	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	st := core.Fold(evs)
	if st.Status != core.RunInterrupted {
		t.Fatalf("run %s (%s), want interrupted", st.Status, st.Reason)
	}
	if n := count(evs, core.EvSessionStarted, ""); n != 1 {
		t.Errorf("%d sessions started, want 1: nothing new starts while draining", n)
	}
	if count(evs, core.EvRunDraining, "") != 1 || count(evs, core.EvIntegrationStarted, "") != 0 {
		t.Error("want one run.draining and no integration")
	}
	done := 0
	for _, p := range Batches[0] {
		if ps := pkgState(st, p); ps != nil && ps.Status == core.PkgDone {
			done++
		}
	}
	if done != 1 {
		t.Errorf("%d packages done, want the one that was running", done)
	}

	mustRun(t, h, 0, "resume", id)
	assertFinished(t, h)
	for _, p := range Batches[0] {
		if n := len(callsOf(h, p)); n != 1 {
			t.Errorf("%s ran %d times, want 1", p, n)
		}
	}
}

// TestE2EStopNowThenResume: `wavego stop --now` stops a background run with its session; the worktree is
// kept and resume continues the interrupted session.
func TestE2EStopNowThenResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("1.1", append(donePkg("1.1")[:2], Step{"hang": true}))
	id := detached(t, h, "run", Plan, "--all")
	waitFor(t, h, "1.1 to commit", func([]core.Event) bool {
		_, err := os.Stat(filepath.Join(h.Root, "repo-"+Prefix+"-1.1", "fake", "1.1.txt"))
		return err == nil && len(callsOf(h, "1.1")) == 1
	})
	waitFor(t, h, "1.2 to finish", has(core.EvPkgFinalized, "1.2"))
	mustRun(t, h, 0, "stop", id, "--now")
	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	st := core.Fold(evs)
	p := pkgState(st, "1.1")
	if st.Status != core.RunInterrupted || p == nil || p.Status != core.PkgInterrupted {
		t.Fatalf("run %s, 1.1 %+v; want interrupted twice", st.Status, p)
	}
	if count(evs, core.EvRunStopping, "") != 1 {
		t.Error("no run.stopping event")
	}
	if _, err := os.Stat(filepath.Join(h.Root, "repo-"+Prefix+"-1.1")); err != nil {
		t.Errorf("the worktree of 1.1 was not kept: %v", err)
	}

	mustRun(t, h, 0, "resume", id)
	assertFinished(t, h)
	if calls := callsOf(h, "1.1"); len(calls) != 2 || calls[1].Resume != calls[0].SessionID {
		t.Errorf("1.1 calls %+v: want a resume of the first session", calls)
	}
}

// TestE2EModelColumn: the model and effort of RUN.tsv (header defaults, columns, integration keys) reach
// each session unchanged.
func TestE2EModelColumn(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	tsv := "# prefix: e2e\n# title: e2e test plan\n# base: main\n" +
		"# model: claude-sonnet-5\n# effort: low\n# integrate-model: claude-fable-5\n# integrate-effort: max\n" +
		"# batch: 1.1 1.2\n# batch: 2.1\n" +
		"# package\ttickets\ttitle\thold\tmodel\teffort\n" +
		"1.1\t-\tPackage 1.1\t\t-\t-\n" +
		"1.2\t-\tPackage 1.2\t\tclaude-haiku-5\thigh\n" +
		"2.1\t-\tPackage 2.1\t\t\txhigh\n"
	if err := os.WriteFile(filepath.Join(h.Repo, Plan, "RUN.tsv"), []byte(tsv), 0o644); err != nil {
		t.Fatal(err)
	}
	h.Git("commit", "-q", "-am", "e2e: models")
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	want := map[string][2]string{
		"1.1": {"claude-sonnet-5", "low"}, "1.2": {"claude-haiku-5", "high"}, "2.1": {"claude-sonnet-5", "xhigh"},
		"integrate-1": {"claude-fable-5", "max"}, "integrate-2": {"claude-fable-5", "max"},
	}
	for name, w := range want {
		calls := callsOf(h, name)
		if len(calls) != 1 || calls[0].Model != w[0] || calls[0].Effort != w[1] {
			t.Errorf("%s: calls %+v, want model %s effort %s", name, calls, w[0], w[1])
		}
	}
}

// TestE2EMemoryGate: a session waits in the queue while memory is short and starts once it is free.
func TestE2EMemoryGate(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.SetMemAvailable(1536 << 20) // reserve 1G + estimate 1G does not fit
	detached(t, h, "run", Plan, "--all")
	evs := waitFor(t, h, "a queued package", has(core.EvPkgQueued, ""))
	if count(evs, core.EvPkgAdmitted, "") != 0 || len(h.Calls()) != 0 {
		t.Fatal("a session started although memory is short")
	}
	// The queue has refused the lease once it records the memory reason.
	waitFor(t, h, "the queue to hold a package for memory", func([]core.Event) bool {
		out, _ := h.Run("queue")
		return strings.Contains(out, "memory: needs")
	})
	if out, _ := h.Run("queue"); !strings.Contains(out, "WAITING") {
		t.Errorf("wavego queue does not show the waiting package:\n%s", out)
	}
	h.SetMemAvailable(48 << 30)
	evs = waitFor(t, h, "the run to end", finishedRuns(1))
	waitFor(t, h, "the background run's RUN-REPORT.md", func([]core.Event) bool {
		_, err := os.Stat(filepath.Join(onlyRun(t, h), "RUN-REPORT.md"))
		return err == nil
	})
	assertFinished(t, h)
	waited := false
	for _, e := range evs {
		var d core.PkgAdmittedData
		if e.Type == core.EvPkgAdmitted && e.Batch == 1 && e.Decode(&d) == nil && d.WaitedMS >= 500 {
			waited = true
		}
	}
	if !waited {
		t.Errorf("no package of batch 1 reports a wait in pkg.admitted\n%s", dump(t, h))
	}
}

// TestE2ERollbackAfterFailedIntegration: an integration that fails half way leaves the feature branch moved;
// rollback puts it back to the pre-head, and resume integrates again.
func TestE2ERollbackAfterFailedIntegration(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("integrate-2", []Step{{"merge": []string{"2.1"}}, {"exit": 3}})
	mustRun(t, h, 1, "run", Plan, "--all")
	st, _ := state(t, h)
	if st.Status != core.RunStopped || len(st.Batches) != 2 || st.Batches[1].Status != core.BatchFailed {
		t.Fatalf("run %s, batches %+v; want stopped with batch 2 failed", st.Status, st.Batches)
	}
	pre, err := os.ReadFile(filepath.Join(onlyRun(t, h), "batches", "2", "pre-head"))
	if err != nil {
		t.Fatal(err)
	}
	preHead := h.Git("rev-parse", strings.TrimSpace(string(pre)))
	if head := h.Git("rev-parse", Feature); head == preHead {
		t.Fatal("the failed integration did not move the feature branch; the scenario needs it moved")
	}

	out := mustRun(t, h, 0, "rollback", st.ID, "--yes")
	if head := h.Git("rev-parse", Feature); head != preHead {
		t.Fatalf("after rollback %s is at %s, want the pre-head %s\n%s", Feature, head, preHead, out)
	}
	if h.Git("status", "--porcelain") != "" {
		t.Error("rollback left the main checkout dirty")
	}

	// After a rollback the integration starts again in a fresh session; this time it succeeds.
	h.Script("integrate-2", []Step{{"merge": []string{"2.1"}}, {"report": "BATCH: 2\nSTATUS: done\n"}})
	mustRun(t, h, 0, "resume", st.ID)
	assertFinished(t, h)
	if calls := callsOf(h, "integrate-2"); len(calls) != 2 || calls[1].Resume != "" {
		t.Errorf("integration 2 calls %+v, want two fresh sessions", calls)
	}
}
