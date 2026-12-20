package report_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/report/reporttest"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// waitingLandAt is when the waiting land of these tests was created: an hour before now.
var waitingLandAt = now.Add(-time.Hour)

// waitingLand loads the view of reporttest.SeedWaitingLand: one merged, one waiting of each stage, one left
// and one failed.
func waitingLand(t *testing.T) *report.View {
	t.Helper()
	home := t.TempDir()
	id := reporttest.SeedWaitingLand(t, home, waitingLandAt)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(now), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

const waitingLine = "finished (6 pull requests: 1 merged, 3 waiting on you, 1 left, 1 failed)"

// TestWaitingLandReadsAsSpec: the report, the summary and the status of a land with pull requests waiting
// on the owner count them apart in the status line and give one action line each (golden files).
func TestWaitingLandReadsAsSpec(t *testing.T) {
	v := waitingLand(t)
	md := v.Markdown(now)
	sum := report.Summary(v, now)
	var b bytes.Buffer
	if err := v.WriteStatus(&b, now); err != nil {
		t.Fatal(err)
	}
	golden(t, "land-waiting-report", md)
	golden(t, "land-waiting-summary", sum)
	golden(t, "land-waiting-status", b.String())

	if !strings.Contains(md, "- Status: **"+waitingLine+"**") || !strings.Contains(sum, "- Status: **"+waitingLine+"**") ||
		!strings.Contains(b.String(), "status "+waitingLine+"  started") {
		t.Fatalf("status line missing:\n%s\n%s\n%s", md, sum, b.String())
	}
	if got := report.StatusLine(v.State); got != waitingLine {
		t.Fatalf("StatusLine = %q", got)
	}
	// Waiting on you comes first in the summary, before the outcome and the table.
	if i, j := strings.Index(sum, "## Waiting on you"), strings.Index(sum, "## Pull requests"); i < 0 || i > j {
		t.Fatalf("waiting on you is not first:\n%s", sum)
	}
	// Each waiting pull request has exactly one action line, with its page and a command, first in Left to do.
	for _, text := range []string{md, sum} {
		left := text[strings.Index(text, "## Left to do"):]
		lines := strings.Split(strings.TrimSpace(left), "\n")[2:]
		for i, n := range []string{"12", "13", "14"} {
			pkg := "pr-" + n
			if c := strings.Count(text, "- "+pkg+" waiting on you at "+reporttest.WaitingPRBase+n+": "); c != 2-boolInt(text == md) {
				t.Fatalf("%s has %d action lines:\n%s", pkg, c, text)
			}
			if !strings.HasPrefix(lines[i], "- "+pkg+" waiting on you at ") || !strings.Contains(lines[i], "`wavego land`") {
				t.Fatalf("left to do line %d: %q", i, lines[i])
			}
		}
	}
	// "failed" is only the push that was refused; no waiting row reads failed or left.
	for _, text := range []string{md, sum, b.String()} {
		for _, l := range strings.Split(text, "\n") {
			says := strings.Contains(l, "| failed |") || strings.Contains(l, " failed (") || strings.Contains(l, "  failed  ")
			if says && !strings.HasPrefix(strings.TrimLeft(l, "|- "), "pr-16 ") {
				t.Errorf("failed is not only pr-16's: %q", l)
			}
		}
	}
	// wavego status gives each waiting pull request's action after the table.
	for _, n := range []string{"12", "13", "14"} {
		if c := strings.Count(b.String(), "  pr-"+n+" waiting on you at "+reporttest.WaitingPRBase+n+": "); c != 1 {
			t.Errorf("status has %d action lines for pr-%s:\n%s", c, n, b.String())
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestWaitingLandJSON: the --json of a waiting land carries each waiting pull request's stage and action.
func TestWaitingLandJSON(t *testing.T) {
	v := waitingLand(t)
	b, err := report.JSON(v.Doc(now))
	if err != nil {
		t.Fatal(err)
	}
	var d report.StatusDoc
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"pr-12": core.StageReview, "pr-13": core.StageCIBlocked, "pr-14": core.StageProtected}
	for _, r := range d.PullRequests {
		stage, waiting := want[string(r.Pkg)]
		if waiting != (r.Result == core.PkgWaiting) || (waiting && (r.Stage != stage || r.Todo == "")) || (!waiting && r.Todo != "") {
			t.Errorf("%s: %+v", r.Pkg, r)
		}
	}
}

// TestWaitingText: each stage gives what holds the pull request, then one action with a command.
func TestWaitingText(t *testing.T) {
	for _, c := range []struct{ stage, reason, want string }{
		{core.StageReview, "", "waits for its reviewer; review it again on its page; the next `wavego land` merges it once it is approved"},
		{core.StageReview, "waits for octo-user to review again.", "waits for octo-user to review again; review it again on its page"},
		{core.StageCIBlocked, "", "CI cannot start and no local checks are known; clear the account's block on CI and re-run the checks, or add `.wavego/checks`"},
		{core.StageCIBlocked, "CI could not start: payments failed", "CI could not start: payments failed; clear the account's block"},
		{core.StageProtected, "", "the base branch's rule refuses the merge: required checks did not run; clear the account's block on CI and re-run the checks, or change the base branch's rule"},
		{"other", "", "waits on you; look at it on its page, then run `wavego land` again"},
	} {
		got := report.WaitingText(c.stage, c.reason)
		if !strings.HasPrefix(got, c.want) || strings.Contains(got, "\n") || !strings.Contains(got, "`wavego land`") {
			t.Errorf("WaitingText(%q, %q) = %q, want it to start %q", c.stage, c.reason, got, c.want)
		}
	}
}

// TestLandWithNoneWaitingReadsAsBefore: a land whose pull requests all ended without waiting keeps its plain
// status line, and a plan run never gets counts.
func TestLandWithNoneWaitingReadsAsBefore(t *testing.T) {
	v := report.FromEvents("land-x", t.TempDir(), []core.Event{
		withPkg(core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "land-x", Prefix: core.LandPrefix,
			Batches: [][]core.PackageID{{core.LandPkg(7), core.LandPkg(8)}}}), ""),
		withPkg(core.NewEvent(core.EvPkgFinalized, core.PkgFinalizedData{Verdict: core.VerdictMerged}), core.LandPkg(7)),
		withPkg(core.NewEvent(core.EvPkgFinalized, core.PkgFinalizedData{Verdict: core.VerdictLeft, Reason: "no"}), core.LandPkg(8)),
		withPkg(core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished}), ""),
	})
	if got := report.StatusLine(v.State); got != core.RunFinished {
		t.Fatalf("StatusLine = %q", got)
	}
	if w := v.WaitingOnYou(); len(w) != 0 {
		t.Fatalf("waiting %q", w)
	}
	if s := report.Summary(v, now); strings.Contains(s, "Waiting on you") || strings.Contains(s, "waiting on you") {
		t.Fatalf("summary:\n%s", s)
	}
}
