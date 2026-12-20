package e2e

// The end-to-end tests of v2.1 (SPEC §2 to §5), with the stall clock of v2.5: a silent tool in progress and a
// silent session are both stopped as stalled with the reason; the machine-wide guard of one run stops the younger
// session of another run sharing the store; a killed session's usage is priced and marked partial; and
// `wavego version` and doctor's first line say which build runs.

import (
	"debug/buildinfo"
	"os/exec"
	"strings"
	"testing"

	wbuild "github.com/Shmeeshmee/wavego/internal/buildinfo"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// exitsOf returns the data of every session.exited of pkg.
func exitsOf(t *testing.T, evs []core.Event, pkg string) []core.SessionExitedData {
	t.Helper()
	var out []core.SessionExitedData
	for _, e := range evs {
		if e.Type == core.EvSessionExited && string(e.Pkg) == pkg {
			var d core.SessionExitedData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
	}
	return out
}

// TestE2ESilentToolStalls: since v2.5 a tool in progress no longer pauses the clock: a Bash tool that runs
// three times the stall time with no output, no CPU and no file change stops the session as stalled, naming
// the tool (v2.5 SPEC §2). The --idle-timeout flag still sets the stall time.
func TestE2ESilentToolStalls(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noTriage(h)
	h.Script("1.1", donePkg("1.1", Step{"tool": "Bash", "summary": "make test", "ms": 3000}))
	mustRun(t, h, 1, "run", Plan, "--all", "--idle-timeout", "1s")
	st, evs := state(t, h)
	const why = "stalled: no output, no CPU and no file change for 1s (last tool: Bash: make test)"
	if p := pkgState(st, "1.1"); p == nil || p.Status != core.PkgFailed || p.Stage != core.StageStalled || !strings.Contains(p.Reason, why) {
		t.Fatalf("1.1 %+v; want failed at stalled with %q\n%s", p, why, dump(t, h))
	}
	if exits := exitsOf(t, evs, "1.1"); len(exits) != 1 || exits[0].Timeout != "stall" || exits[0].StallReason != why {
		t.Errorf("session.exited of 1.1 %+v; want one stall stop with %q", exits, why)
	}
}

// TestE2ESilentSessionStalls: a silent session is stopped as stalled, and the reason says how long it made no
// progress and names its last tool (v2.5 SPEC §2).
func TestE2ESilentSessionStalls(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noTriage(h)
	h.Script("2.1", append(donePkg("2.1")[:2], Step{"sleep_ms": 20000}, Step{"report": "PACKAGE: 2.1\nSTATUS: done\n"}))
	mustRun(t, h, 1, "run", Plan, "--all", "--idle-timeout", "1s")
	st, evs := state(t, h)
	p := pkgState(st, "2.1")
	if p == nil || p.Status != core.PkgFailed || p.Stage != core.StageStalled || p.Session.Timeout != "stall" {
		t.Fatalf("2.1 %+v; want failed at stalled\n%s", p, dump(t, h))
	}
	const why = "stalled: no output, no CPU and no file change for 1s (last tool: Bash: git add -A && git commit -m 'e2e(2.1): change')"
	exits := exitsOf(t, evs, "2.1")
	if len(exits) != 1 || exits[0].Timeout != "stall" || exits[0].StallReason != why {
		t.Fatalf("session.exited of 2.1 %+v; want one stall stop with %q", exits, why)
	}
	if !strings.Contains(p.Reason, why) {
		t.Errorf("the reason %q does not say %q", p.Reason, why)
	}
}

// TestE2EGuardStopsOtherRun: two runs in two processes share a store and its queue. Only the first run's
// memory file falls below its floor (the test hook of the pressure); its guard picks the youngest session on
// the machine, the other run's, and that run stops it, says who asked, and finishes it after a resume (SPEC §3).
func TestE2EGuardStopsOtherRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	one := one21(t)
	other := one21(t)
	other.ShareHome(one)
	one.EditConfig("cap = false\n", "cap = false\nfloor = \"50G\"\n")
	one.SetMemAvailable(60 << 30) // above the floor until the other run's session runs
	one.Script("1.1", donePkg("1.1", Step{"tool": "Bash", "summary": "make test", "ms": 12000}))
	other.Script("1.1", donePkg("1.1", Step{"tool": "Bash", "summary": "make test", "ms": 25000}))
	other.Script("1.1.resume", []Step{{"report": "PACKAGE: 1.1\nSTATUS: done\n"}})

	first, _ := background(t, one, "run", Plan, "--all", "--detach")
	waitRun(t, one, first, "the first run's session", has(core.EvSessionStarted, "1.1"))
	second, _ := background(t, other, "run", Plan, "--all", "--detach")
	waitRun(t, other, second, "the second run's session", has(core.EvSessionStarted, "1.1"))

	one.SetMemAvailable(48 << 30)
	evs := waitRun(t, other, second, "a stop the first run asked for", has(core.EvMemPressure, "1.1"))
	one.SetMemAvailable(60 << 30)

	var stops []core.MemPressureData
	for _, e := range evs {
		if e.Type == core.EvMemPressure {
			var d core.MemPressureData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			stops = append(stops, d)
		}
	}
	if len(stops) != 1 || stops[0].StoppedPkg != "1.1" || stops[0].By != first {
		t.Fatalf("mem.pressure of the second run %+v, want one stop of 1.1 asked by %s", stops, first)
	}

	evs = waitRun(t, other, second, "the end of the second run", ended(core.EvRunFinished))
	if st := core.Fold(evs); st.Status != core.RunFinished {
		t.Fatalf("second run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, other))
	}
	if calls := callsOf(other, "1.1"); len(calls) != 2 || calls[1].Resume != calls[0].SessionID {
		t.Errorf("second run's 1.1 calls %+v: want the stopped session and its resume", calls)
	}
	evs = waitRun(t, one, first, "the end of the first run", ended(core.EvRunFinished))
	if st := core.Fold(evs); st.Status != core.RunFinished {
		t.Fatalf("first run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, one))
	}
	if n := count(evs, core.EvMemPressure, ""); n != 0 {
		t.Errorf("the first run stopped %d session(s) of its own; the younger one was the other run's", n)
	}
	if n := len(callsOf(one, "1.1")); n != 1 {
		t.Errorf("%d sessions of the first run's 1.1, want 1", n)
	}
}

// one21 is a harness whose plan has one package, 1.1, so each run has exactly one session at a time.
func one21(t *testing.T) *Harness {
	t.Helper()
	h := New(t)
	h.SetPlan([][]string{{"1.1"}})
	return h
}

// TestE2EKilledSessionPartialCost: a session killed after two assistant messages ends with the usage of those
// messages, priced and marked partial in session.exited and in `wavego report` (SPEC §4).
func TestE2EKilledSessionPartialCost(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noTriage(h)
	h.Script("1.1", []Step{
		{"tool": "Read", "summary": "README.md"},
		{"tool": "Grep", "summary": "TODO"},
		{"kill": "SIGKILL"},
	})
	mustRun(t, h, 1, "run", Plan, "--all")
	st, evs := state(t, h)
	exits := exitsOf(t, evs, "1.1")
	if len(exits) != 1 {
		t.Fatalf("%d session.exited of 1.1, want 1\n%s", len(exits), dump(t, h))
	}
	u := exits[0].Usage
	// The fake gives every assistant message 2 input and 16 output tokens.
	if !u.Partial || u.Input != 4 || u.Output != 32 || u.CostUSD <= 0 || exits[0].Turns != 2 {
		t.Fatalf("usage %+v, %d turn(s); want 4 input and 32 output tokens over 2 turns, priced, partial", u, exits[0].Turns)
	}
	out := mustRun(t, h, 0, "report", st.ID)
	if !strings.Contains(out, "(partial") {
		t.Errorf("the report does not mark the partial cost:\n%s", out)
	}
}

// TestE2EVersionMatchesBuild: `wavego version` prints the line of the build information in the binary, with
// the revision of this checkout, and doctor starts with the same line (SPEC §5).
func TestE2EVersionMatchesBuild(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	bi, err := buildinfo.ReadFile(h.Wavego)
	if err != nil {
		t.Fatal(err)
	}
	want := wbuild.FromBuild(bi)
	out := mustRun(t, h, 0, "version")
	if strings.TrimSpace(out) != want.Line() {
		t.Errorf("wavego version %q, want %q", strings.TrimSpace(out), want.Line())
	}
	if want.Revision != "" {
		cmd := exec.Command("git", "rev-parse", "HEAD")
		cmd.Dir = moduleRoot()
		head, err := cmd.Output()
		if err != nil {
			t.Fatalf("git rev-parse HEAD: %v", err)
		}
		if want.Revision != strings.TrimSpace(string(head)) {
			t.Errorf("the binary's revision %s, want this checkout's %s", want.Revision, head)
		}
	}
	doc, _ := h.Run("doctor") // fakeclaude has no --help, so doctor exits 1 on its flags line
	first, _, _ := strings.Cut(doc, "\n")
	if f := strings.Fields(first); len(f) < 3 || f[0] != "ok" || f[1] != "version" || !strings.HasSuffix(first, want.Line()) {
		t.Errorf("doctor's first line %q, want the version line %q", first, want.Line())
	}
}
