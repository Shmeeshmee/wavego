package e2e

// The end-to-end scenarios of the v2.25 SPEC, with the real binary, cmd/fakegh as GitHub and a bare repository
// as the remote: a check that fails once and passes when re-run is merged with a flaky line in the report
// (L2); a check that also fails on main waits for main and is merged once main turns green (L3); a branch
// behind main is updated and merged with no fix session (L1); and a fix session that writes NOT IN PR ends
// the pull request with its sentence (L4).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// v225Check is a check as fakegh reads it, with the state a re-run of its run gives it ("" fails again).
type v225Check struct {
	GHCheck
	Rerun string `json:"rerun,omitempty"`
}

// v225PR is a pull request as fakegh reads it, with what v2.25 added: re-run states, merge_state and the
// checks that run once its branch is updated.
type v225PR struct {
	GHPR
	Checks      []v225Check `json:"checks,omitempty"`
	MergeState  string      `json:"merge_state,omitempty"`
	AfterUpdate []v225Check `json:"after_update,omitempty"`
}

// v225CommitChecks is an entry of fakegh's commit-checks.json: the check runs of a commit or a branch's
// head, the Then ones from read After on.
type v225CommitChecks struct {
	Ref    string      `json:"ref"`
	Checks []v225Check `json:"checks"`
	After  int         `json:"after,omitempty"`
	Then   []v225Check `json:"then,omitempty"`
}

func check225(name, state, run, rerun string) v225Check {
	return v225Check{GHCheck: GHCheck{Name: name, State: state, RunID: run}, Rerun: rerun}
}

// flakyLog is the failed log of a Go test that fails now and then, as gh run view --log-failed prints it.
const flakyLog = "test\tRun checks\t2026-12-01T09:00:01.0000000Z === RUN   TestClockTick\n" +
	"test\tRun checks\t2026-12-01T09:00:02.0000000Z --- FAIL: TestClockTick (0.20s)\n" +
	"test\tRun checks\t2026-12-01T09:00:02.1000000Z FAIL\texample.com/app/clock\t0.21s\n"

// landOnce runs one land of pull request 1 and returns its stdout, its run folder and events, and the exit.
func landOnce(t *testing.T, h *Harness) (string, string, []core.Event, int) {
	t.Helper()
	out, code := h.Run("land", "--pr", "1")
	dirs := runDirs(h)
	if len(dirs) != 1 {
		t.Fatalf("%d runs, want the one land (exit %d)\nstdout:\n%s\nstderr:\n%s", len(dirs), code, out, h.Stderr)
	}
	return out, dirs[0], readEvents(t, dirs[0]), code
}

// TestE2EV225FlakyCheckMerged: the check fails, the branch is up to date, the land re-runs the failed job
// and it passes: the pull request is merged with no fix session, land.flaky has the first failure lines of
// the earlier log, and the land's report lists it under Flaky checks (SPEC L2).
func TestE2EV225FlakyCheckMerged(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch(demoBranch(1), "origin/"+Base, "demo-1.txt")
	p := v225PR{GHPR: approvedPR(1), Checks: []v225Check{check225("test", "fail", "2001", "pass")}}
	p.Logs = map[string]string{"2001": flakyLog}
	f.write("pr-1.json", p)

	out, dir, evs, code := landOnce(t, h)
	if v := verdicts(t, evs)["pr-1"]; v.Verdict != core.VerdictMerged || code != 0 {
		t.Fatalf("pr-1: %+v (exit %d), want merged\n%s\n%s", v, code, out, dump(t, h))
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s), want none: the re-run passed", n)
	}
	reruns := changesOf(f.Changes(), "rerun")
	if len(reruns) != 1 || reruns[0].Number != 0 {
		t.Errorf("reruns %+v, want one", reruns)
	}
	if calls := f.Calls(); !hasCall(calls, "run", "rerun", "2001", "--failed") {
		t.Errorf("no `gh run rerun 2001 --failed` among the gh calls %v", calls)
	}
	flaky := eventsOf[core.LandFlakyData](t, evs, core.EvLandFlaky)
	if len(flaky) != 1 || flaky[0].Number != 1 || strings.Join(flaky[0].Checks, ",") != "test" {
		t.Fatalf("land.flaky %+v, want one for #1 naming test\n%s", flaky, dump(t, h))
	}
	want := []string{"--- FAIL: TestClockTick (0.20s)", "FAIL\texample.com/app/clock\t0.21s"}
	if strings.Join(flaky[0].FirstFailures, "|") != strings.Join(want, "|") {
		t.Errorf("first_failures %q, want %q", flaky[0].FirstFailures, want)
	}
	if n := count(evs, core.EvLandStale, "") + count(evs, core.EvLandBaseRed, ""); n != 0 {
		t.Errorf("%d land.stale or land.base_red, want none", n)
	}
	if !strings.Contains(out, "#1: test failed, then passed when re-run") {
		t.Errorf("the land did not say the check was flaky:\n%s", out)
	}
	report := mustRun(t, h, 0, "report", filepath.Base(dir))
	for _, w := range []string{"## Flaky checks", "test", "--- FAIL: TestClockTick (0.20s)"} {
		if !strings.Contains(report, w) {
			t.Errorf("the land's report lacks %q:\n%s", w, report)
		}
	}
}

// TestE2EV225RedMainWaitsThenMerges: the check fails on the pull request, fails again when re-run, and also
// fails on main's head: no fix session; the land waits for main (land.base_red with the waiting reason),
// main turns green at the next poll of the base, the branch is updated, its new checks pass and it is
// merged (SPEC L3).
func TestE2EV225RedMainWaitsThenMerges(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	h.EditConfig("ci_timeout = \"1s\"\n", "ci_timeout = \"1s\"\nbase_poll = \"1m\"\nbase_wait = \"10m\"\n")
	f.Branch(demoBranch(1), "origin/"+Base, "demo-1.txt")
	p := v225PR{GHPR: approvedPR(1), Checks: []v225Check{check225("test", "fail", "2101", "")},
		AfterUpdate: []v225Check{check225("test", "pass", "2102", "")}}
	p.Logs = map[string]string{"2101": flakyLog}
	f.write("pr-1.json", p)
	// Read 1 is the land's look before a fix session; read 2, one base poll later, is green.
	f.write("commit-checks.json", []v225CommitChecks{{Ref: Base,
		Checks: []v225Check{check225("test", "fail", "3001", ""), check225("lint", "pass", "3002", "")},
		After:  2, Then: []v225Check{check225("test", "pass", "3003", ""), check225("lint", "pass", "3004", "")}}})
	mainHead := f.RemoteHead(Base)

	out, _, evs, code := landOnce(t, h)
	if v := verdicts(t, evs)["pr-1"]; v.Verdict != core.VerdictMerged || code != 0 {
		t.Fatalf("pr-1: %+v (exit %d), want merged\n%s\n%s", v, code, out, dump(t, h))
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s), want none: the failure was main's", n)
	}
	if n := len(changesOf(f.Changes(), "rerun")); n != 1 {
		t.Errorf("%d re-runs, want 1 before the base is read", n)
	}
	red := eventsOf[core.LandBaseRedData](t, evs, core.EvLandBaseRed)
	wantReason := "main is red: test fails on " + mainHead[:7]
	if len(red) != 1 || red[0].Number != 1 || strings.Join(red[0].Checks, ",") != "test" || red[0].SHA != mainHead ||
		red[0].Reason != wantReason {
		t.Fatalf("land.base_red %+v, want one for #1 naming test on %s with %q\n%s", red, mainHead, wantReason, dump(t, h))
	}
	green := eventsOf[core.LandBaseGreenData](t, evs, core.EvLandBaseGreen)
	if len(green) != 1 || green[0].Number != 1 || green[0].SHA != mainHead {
		t.Fatalf("land.base_green %+v, want one for #1 on %s", green, mainHead)
	}
	if n := len(changesOf(f.Changes(), "update_branch")); n != 1 {
		t.Errorf("%d branch updates, want the one after main turned green", n)
	}
	if n := count(evs, core.EvLandFlaky, "") + count(evs, core.EvLandStale, ""); n != 0 {
		t.Errorf("%d land.flaky or land.stale, want none", n)
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 1 || ms[0].Number != 1 {
		t.Errorf("merges %+v, want #1", ms)
	}
	for _, w := range []string{wantReason + "; no fix session: waiting for main to turn green",
		"#1: main is green again on " + mainHead[:7]} {
		if !strings.Contains(out, w) {
			t.Errorf("the land did not say %q:\n%s", w, out)
		}
	}
}

// TestE2EV225StaleBranchUpdated: main moved on after the branch was cut and the check fails: the land
// updates the branch instead of starting a fix session, the new checks pass, and it is merged with no
// re-run and no session (SPEC L1).
func TestE2EV225StaleBranchUpdated(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch(demoBranch(1), "origin/"+Base, "demo-1.txt")
	onBase(h, map[string]string{"moved.txt": "main moved on\n"})
	p := v225PR{GHPR: approvedPR(1), Checks: []v225Check{check225("test", "fail", "2201", "")},
		AfterUpdate: []v225Check{check225("test", "pass", "2202", "")}}
	p.Logs = map[string]string{"2201": flakyLog}
	f.write("pr-1.json", p)
	mainHead := f.RemoteHead(Base)

	out, _, evs, code := landOnce(t, h)
	if v := verdicts(t, evs)["pr-1"]; v.Verdict != core.VerdictMerged || code != 0 {
		t.Fatalf("pr-1: %+v (exit %d), want merged\n%s\n%s", v, code, out, dump(t, h))
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s), want none: the checks ran on an old main", n)
	}
	stale := eventsOf[core.LandStaleData](t, evs, core.EvLandStale)
	if len(stale) != 1 || stale[0].Number != 1 || stale[0].BaseHead != mainHead {
		t.Fatalf("land.stale %+v, want one for #1 with base head %s\n%s", stale, mainHead, dump(t, h))
	}
	if n := len(changesOf(f.Changes(), "update_branch")); n != 1 {
		t.Errorf("%d branch updates, want 1", n)
	}
	if n := len(changesOf(f.Changes(), "rerun")); n != 0 {
		t.Errorf("%d re-runs, want none: the branch was behind", n)
	}
	if n := count(evs, core.EvLandFlaky, "") + count(evs, core.EvLandBaseRed, ""); n != 0 {
		t.Errorf("%d land.flaky or land.base_red, want none", n)
	}
	if w := "#1: the checks ran on an old main; updated the branch and ran them again"; !strings.Contains(out, w) {
		t.Errorf("the land did not say %q:\n%s", w, out)
	}
}

// TestE2EV225FixSessionNotInPR: the check fails again when re-run and passes on main, so a fix session runs;
// its brief says what the land found, and it changes nothing and writes NOT IN PR: the pull request is left
// at stage ci with the session's sentence, not "the session made no commit", and is not merged (SPEC L4).
func TestE2EV225FixSessionNotInPR(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch(demoBranch(1), "origin/"+Base, "demo-1.txt")
	p := v225PR{GHPR: approvedPR(1), Checks: []v225Check{check225("test", "fail", "2301", "")}}
	p.Logs = map[string]string{"2301": flakyLog}
	f.write("pr-1.json", p)
	f.write("commit-checks.json", []v225CommitChecks{{Ref: Base, Checks: []v225Check{check225("test", "pass", "3101", "")}}})
	why := "TestClockTick depends on the CI machine's clock, which this change does not touch"
	h.Script("pr-1", []Step{{"report": "PACKAGE: pr-1\nSTATUS: done\nNOT IN PR: " + why + "\n"}})
	headBefore := f.RemoteHead(demoBranch(1))

	out, dir, evs, _ := landOnce(t, h)
	v := verdicts(t, evs)["pr-1"]
	wantReason := "the fix session found the failure outside this pull request: " + why
	if v.Verdict != core.VerdictLeft || v.Stage != core.StageCI || v.Reason != wantReason {
		t.Fatalf("pr-1: %+v, want left at stage ci with %q\n%s\n%s", v, wantReason, out, dump(t, h))
	}
	if n := len(h.Calls()); n != 1 {
		t.Errorf("%d session(s), want the one fix session", n)
	}
	if n := len(changesOf(f.Changes(), "rerun")); n != 1 {
		t.Errorf("%d re-runs, want 1 before the fix session", n)
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 0 {
		t.Errorf("merges %+v, want none", ms)
	}
	if got := f.RemoteHead(demoBranch(1)); got != headBefore {
		t.Errorf("the branch moved from %s to %s, want nothing pushed", headBefore, got)
	}
	b, err := os.ReadFile(filepath.Join(dir, "packages", "pr-1", "brief.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"NOT IN PR:", "re-run failed again", "passes on main"} {
		if !strings.Contains(string(b), w) {
			t.Errorf("the fix session's brief lacks %q", w)
		}
	}
}

// hasCall reports whether argv is among the gh calls.
func hasCall(calls [][]string, argv ...string) bool {
	want := strings.Join(argv, "\x00")
	for _, c := range calls {
		if strings.Join(c, "\x00") == want {
			return true
		}
	}
	return false
}
