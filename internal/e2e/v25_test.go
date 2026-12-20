package e2e

// The end-to-end checks of docs/v2.5 (stall detection, checkpoints, reports): a session that burns CPU in
// silence and one that only writes files now and then both finish; one that hangs with nothing is stopped as
// stalled; one stopped by the owner leaves a checkpoint that `wavego resume` continues with the "Continue from
// here" section in its brief; a report in a code fence reads as done; `wavego doctor` has a timeouts line.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// setTimeouts replaces the harness's run.timeout and run.stall_timeout.
func setTimeouts(h *Harness, ceiling, stall string) {
	h.EditConfig("timeout = \"30s\"\nstall_timeout = \"10s\"\n",
		"timeout = \""+ceiling+"\"\nstall_timeout = \""+stall+"\"\n")
}

// exitedOf returns the data of the last session.exited of pkg.
func exitedOf(t *testing.T, evs []core.Event, pkg string) core.SessionExitedData {
	t.Helper()
	var d core.SessionExitedData
	found := false
	for _, e := range evs {
		if e.Type == core.EvSessionExited && string(e.Pkg) == pkg {
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("no session.exited of %s", pkg)
	}
	return d
}

// TestE2EV25BusySessionAndFencedReport: a session that prints nothing for three stall times but keeps a core
// busy is not stopped and ends done; a report written inside a code fence, with its keys in bold, reads as
// done (v2.5 SPEC §2, §4).
func TestE2EV25BusySessionAndFencedReport(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	setTimeouts(h, "2m", "3s")
	h.Script("1.1", []Step{
		{"write": "fake/1.1.txt", "text": "change for 1.1\n"},
		{"burn_ms": 9000},
		{"commit": Prefix + "(1.1): change"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n"},
	})
	h.Script("1.2", append(donePkg("1.2")[:2], Step{"report": "```text\n**PACKAGE:** 1.2\n**STATUS:** done\n```\n"}))
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	_, evs := state(t, h)
	if d := exitedOf(t, evs, "1.1"); d.Timeout != "" || d.StallReason != "" || d.DurationMS < 9000 {
		t.Errorf("1.1's session: %+v; want it to run its 9s of silent CPU and end by itself", d)
	}
	b, err := os.ReadFile(filepath.Join(onlyRun(t, h), "packages", "1.2", "report.md"))
	if err != nil || !strings.HasPrefix(string(b), "```text") {
		t.Errorf("1.2's report in the store: %v %q; want the fenced one", err, b)
	}
}

// TestE2EV25FilesKeepASessionHangStalls: of two silent sessions of the same length, the one that writes a
// file now and then ends done, and the one that hangs with nothing is stopped as stalled with the reason SPEC
// §2 words, naming its last tool. With a stall time under a minute the worktree is walked every half stall
// time, so a short one sees the file changes.
func TestE2EV25FilesKeepASessionHangStalls(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.SetPlan([][]string{{"1.1", "1.2"}})
	setTimeouts(h, "5m", "8s")
	h.Script("1.1", []Step{
		{"touch": "fake/1.1.txt", "every_ms": 1000, "for_ms": 20000},
		{"commit": Prefix + "(1.1): change"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n"},
	})
	h.Script("1.2", []Step{{"tool": "Bash", "summary": "sleep 600"}, {"hang": true}})
	detached(t, h, "run", Plan, "--all")
	var evs []core.Event
	for deadline := time.Now().Add(runWait); ; time.Sleep(200 * time.Millisecond) {
		if dirs := runDirs(h); len(dirs) == 1 {
			if evs = readEvents(t, dirs[0]); finishedRuns(1)(evs) {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for the run to end\n%s", dump(t, h))
		}
	}
	st := core.Fold(evs)
	if p := pkgState(st, "1.1"); p == nil || p.Status != core.PkgDone {
		t.Errorf("1.1: %+v, want done: its file changes are progress\n%s", p, dump(t, h))
	}
	if d := exitedOf(t, evs, "1.1"); d.Timeout != "" || d.DurationMS < 20000 {
		t.Errorf("1.1's session: %+v; want it to run its 20s and end by itself", d)
	}
	const why = "stalled: no output, no CPU and no file change for 8s (last tool: Bash: sleep 600)"
	p := pkgState(st, "1.2")
	if p == nil || p.Status != core.PkgFailed || p.Stage != core.StageStalled || !strings.Contains(p.Reason, why) {
		t.Errorf("1.2: %+v; want failed at stage stalled with %q\n%s", p, why, dump(t, h))
	}
	if d := exitedOf(t, evs, "1.2"); d.Timeout != "stall" || d.StallReason != why {
		t.Errorf("1.2's session: %+v; want timeout stall with %q", d, why)
	}
	if p != nil && p.Checkpoint != "" {
		t.Errorf("1.2 has a checkpoint %s, but its worktree had no change", p.Checkpoint)
	}
}

// TestE2EV25StoppedCheckpointThenContinue: a session the owner stops with uncommitted files leaves them in a
// checkpoint commit, the package `left` at stage stopped; `wavego resume` starts a new session on the branch,
// not a reset one, whose brief has the "Continue from here" section, and the run finishes (v2.5 SPEC §3).
func TestE2EV25StoppedCheckpointThenContinue(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	setTimeouts(h, "2m", "1m")
	h.Script("1.1", []Step{
		{"write": "fake/1.1.txt", "text": "change for 1.1\n"},
		{"write": "fake/1.1-more.txt", "text": "more for 1.1\n"},
		{"hang": true},
	})
	id := detached(t, h, "run", Plan, "--all")
	wt := filepath.Join(h.Root, "repo-"+Prefix+"-1.1")
	waitFor(t, h, "1.1 to write its files", func([]core.Event) bool {
		_, err := os.Stat(filepath.Join(wt, "fake", "1.1-more.txt"))
		return err == nil
	})
	waitFor(t, h, "1.2 to finish", has(core.EvPkgFinalized, "1.2"))
	mustRun(t, h, 0, "stop", id, "--now")
	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	st := core.Fold(evs)
	p := pkgState(st, "1.1")
	if p == nil || p.Status != core.PkgLeft || p.Stage != core.StageStopped || p.Checkpoint == "" {
		t.Fatalf("1.1: %+v; want left at stage stopped with a checkpoint\n%s", p, dump(t, h))
	}
	if count(evs, core.EvPkgCheckpoint, "1.1") != 1 || !strings.Contains(p.Reason, "wave_resume") {
		t.Errorf("want one pkg.checkpoint of 1.1 and a reason naming wave_resume: %q", p.Reason)
	}
	branch := "wt/" + Prefix + "/1.1"
	if head := h.Git("rev-parse", branch); !strings.HasPrefix(head, p.Checkpoint) {
		t.Errorf("the head of %s is %s, want the checkpoint %s", branch, head, p.Checkpoint)
	}
	if subj := h.Git("log", "-1", "--format=%s", branch); !strings.Contains(subj, "wavego checkpoint (stopped)") {
		t.Errorf("the checkpoint's subject %q", subj)
	}
	if files := h.Git("show", "--name-only", "--format=", branch); files != "fake/1.1-more.txt\nfake/1.1.txt" {
		t.Errorf("the checkpoint holds %q, want both files", files)
	}
	if s := h.GitIn(wt, "status", "--porcelain"); s != "" {
		t.Errorf("the worktree is not clean after the checkpoint:\n%s", s)
	}

	h.Script("1.1", []Step{
		{"write": "fake/1.1-last.txt", "text": "the rest of 1.1\n"},
		{"commit": Prefix + "(1.1): change"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n"},
	})
	capturedDir := capturingSessions(h)
	mustRun(t, h, 0, "resume", id)
	assertFinished(t, h)
	calls := callsOf(h, "1.1")
	if len(calls) != 2 || calls[1].Resume != "" {
		t.Fatalf("1.1 calls %+v: want a new session after the first, not a --resume", calls)
	}
	if log := h.Git("log", "--format=%s", Feature); !strings.Contains(log, "wavego checkpoint (stopped)") || !strings.Contains(log, Prefix+"(1.1): change") {
		t.Errorf("%s does not hold the checkpoint and the final commit:\n%s", Feature, log)
	}
	b := captured(t, h, capturedDir, "1.1.brief")
	for _, want := range []string{"## Continue from here", "stopped", "wavego checkpoint (stopped)", "fake/1.1-more.txt"} {
		if !strings.Contains(b, want) {
			t.Errorf("the continued brief lacks %q:\n%s", want, b)
		}
	}
}

// TestE2EDoctorTimeouts: `wavego doctor` has a timeouts line with the stall time and the ceiling of the
// config it reads.
func TestE2EDoctorTimeouts(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	setTimeouts(h, "3h", "7m")
	out, _ := h.Run("doctor")
	var line string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[1] == "timeouts" {
			line = l
		}
	}
	for _, want := range []string{"ok ", "stalled after 7m with no output, no CPU and no file change (run.stall_timeout)", "ceiling of 3h (run.timeout)"} {
		if !strings.Contains(line, want) {
			t.Errorf("doctor's timeouts line %q lacks %q\n%s", line, want, out)
		}
	}
}
