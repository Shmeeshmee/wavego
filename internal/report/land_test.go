package report_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// landFixture seeds the four runs of storetest.Seed and a land run, and loads the land run's view with the
// addresses of its pull requests made from the history (as status and report do).
func landFixture(t *testing.T) (*store.Store, *report.View, []core.RunSummary) {
	t.Helper()
	home := t.TempDir()
	storetest.Seed(t, home)
	id := storetest.SeedLand(t, home, now)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(now.Add(time.Hour)), NoSync: true})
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
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	v.SetPRBase(runs)
	return st, v, runs
}

// landWant is what every land table must say of each pull request: answer, action, result, reason,
// sessions, cost and address.
var landWant = [][]string{
	{"pr-1", "approved", "fix, merge", "merged (squash)", "merged by squash", "1", "$1.25", storetest.LandPRBase + "1"},
	{"pr-2", "changes requested", "fix, wait", "waiting", "waits for octo-user to review again", "2", "$1.50", storetest.LandPRBase + "2"},
	{"pr-3", "none", "skip", "skipped", "not reviewed", "0", "$0.00", storetest.LandPRBase + "3"},
}

func TestLandStatus(t *testing.T) {
	_, v, _ := landFixture(t)
	if !v.IsLand() {
		t.Fatal("not a land view")
	}
	var b bytes.Buffer
	if err := v.WriteStatus(&b, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "land of 3 pull requests") || !strings.Contains(out, "PR  ") || strings.Contains(out, "BATCH") {
		t.Fatalf("status:\n%s", out)
	}
	lines := strings.Split(out, "\n")
	for _, w := range landWant {
		var line string
		for _, l := range lines {
			if strings.HasPrefix(l, w[0]+" ") {
				line = l
			}
		}
		if line == "" {
			t.Fatalf("no row of %s:\n%s", w[0], out)
		}
		// Cells are separated by two spaces at least; each must appear in order.
		rest := line
		for _, c := range w {
			i := strings.Index(rest, c)
			if i < 0 {
				t.Fatalf("row of %s lacks %q in order:\n%s", w[0], c, line)
			}
			rest = rest[i+len(c):]
		}
	}
}

func TestLandStatusJSON(t *testing.T) {
	_, v, _ := landFixture(t)
	b, err := report.JSON(v.Doc(now.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	var d report.StatusDoc
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	if d.Kind != core.RunKindLand || len(d.PullRequests) != 3 {
		t.Fatalf("doc: %s", b)
	}
	p := d.PullRequests[1]
	if p.Number != 2 || p.Answer != "changes_requested" || p.Action != "fix_wait" || p.Result != core.PkgWaiting ||
		p.Sessions != 2 || p.Usage.CostUSD != 2*storetest.LandCost2 || p.Address != storetest.LandPRBase+"2" || p.Replies != 1 || p.CI != core.CIPass {
		t.Fatalf("pr-2: %+v", p)
	}
}

func TestLandReport(t *testing.T) {
	_, v, _ := landFixture(t)
	md := v.Markdown(now.Add(time.Hour))
	if !strings.Contains(md, "## Pull requests") || strings.Contains(md, "## Packages") || strings.Contains(md, "Integration of batch") {
		t.Fatalf("report:\n%s", md)
	}
	if !strings.Contains(md, "| Pull request | Answer | Action | Result | Reason | Sessions | Cost | Address |") {
		t.Fatalf("no pull request table:\n%s", md)
	}
	for _, w := range landWant {
		if w[0] == "pr-2" {
			// A pull request waiting on the owner reads "waiting on you" with what to do (v1.8 SPEC §5).
			w = append([]string{}, w...)
			w[3], w[4] = "waiting on you", report.WaitingText(core.StageReview, w[4])
		}
		if want := "| " + strings.Join(w, " | ") + " |"; !strings.Contains(md, want) {
			t.Fatalf("report lacks %q:\n%s", want, md)
		}
	}
	if !strings.Contains(md, "- pr-2 waiting on you at "+storetest.LandPRBase+"2: waits for octo-user to review again; review it again") {
		t.Fatalf("left to do:\n%s", md)
	}
}

func TestLandList(t *testing.T) {
	_, _, runs := landFixture(t)
	var b bytes.Buffer
	if err := report.WriteList(&b, runs, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var landLine string
	for _, l := range strings.Split(b.String(), "\n") {
		if strings.HasPrefix(l, core.LandPrefix+"-") {
			landLine = l
		}
	}
	if !strings.Contains(landLine, "land: 1/3 merged") {
		t.Fatalf("list:\n%s", b.String())
	}
	if strings.Count(b.String(), "land:") != 1 {
		t.Fatalf("a plan run is marked as a land:\n%s", b.String())
	}
	var kinds []string
	for _, d := range report.RunDocs(runs) {
		kinds = append(kinds, d.Kind)
	}
	if strings.Join(kinds, ",") != "land,plan,plan,plan,plan" {
		t.Fatalf("kinds %v", kinds)
	}
}

func TestLandAddress(t *testing.T) {
	// With no pull request known in the history, the address is the number.
	v := report.FromEvents("land-x", t.TempDir(), []core.Event{
		withPkg(core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "land-x", Prefix: core.LandPrefix,
			Batches: [][]core.PackageID{{core.LandPkg(7), core.LandPkg(8)}}}), ""),
		withPkg(core.NewEvent(core.EvLandRead, core.LandReadData{Number: 7, Answer: "approved", Action: "merge"}), core.LandPkg(7)),
		// A land.read that carries the address uses it as is.
		withPkg(core.NewEvent(core.EvLandRead, core.LandReadData{Number: 8, Answer: "land", Action: "merge",
			URL: "https://example.test/o/r/pull/8"}), core.LandPkg(8)),
	})
	rows := v.LandRows()
	if len(rows) != 2 || rows[0].Address != "#7" || rows[1].Address != "https://example.test/o/r/pull/8" {
		t.Fatalf("rows %+v", rows)
	}
	if report.AnswerText(rows[1].Answer) != "/land" {
		t.Fatalf("answer %q", rows[1].Answer)
	}
}

// TestServicesExtraIsAWarning: a services.extra event is one warning naming the package and its services.
func TestServicesExtraIsAWarning(t *testing.T) {
	v := report.FromEvents("s1-x", t.TempDir(), []core.Event{
		withPkg(core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "s1-x", Prefix: "s1",
			Batches: [][]core.PackageID{{"1.1"}}}), ""),
		withPkg(core.NewEvent(core.EvServicesExtra, core.ServicesExtraData{Services: []string{"db", "redis"}}), "1.1"),
	})
	if len(v.Warn) != 1 || v.Warn[0] != "1.1: services ran that the plan did not allow: db, redis" {
		t.Fatalf("warnings %q", v.Warn)
	}
}

func withPkg(e core.Event, pkg core.PackageID) core.Event {
	e.Pkg = pkg
	return e
}

// TestAnswerTextSaysWhereTheApprovalCameFrom: the say-so answer reads "reviewed (say-so)" in a land table.
func TestAnswerTextSaysWhereTheApprovalCameFrom(t *testing.T) {
	for in, want := range map[string]string{"reviewed": "reviewed (say-so)", "land": "/land", "hold": "/hold",
		"changes_requested": "changes requested", "-": "-"} {
		if got := report.AnswerText(in); got != want {
			t.Errorf("AnswerText(%q) = %q, want %q", in, got, want)
		}
	}
}
