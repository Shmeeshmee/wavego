package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// The total rows under the tables and the compact memory estimates (v2.4 SPEC §2, §4).

// totalsServer is the fixture's store and queue behind a server whose queries are q (its totals fixed).
func totalsServer(t *testing.T, f *fixture, q *fakeOvQuery) *Server {
	t.Helper()
	s, err := New(Options{Store: ovStore{Store: f.st, q: q}, Queue: f.q, Clock: f.clk, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func queueOf(t *testing.T, s *Server, path string) QueuePage {
	t.Helper()
	rec := get(t, s, path)
	var p QueuePage
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("%s: %v\n%s", path, err, rec.Body.String())
	}
	return p
}

// tfootAfter is the total row of the first table after marker.
func tfootAfter(t *testing.T, body, marker string) string {
	t.Helper()
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("no %s", marker)
	}
	b := body[i:]
	b = b[:strings.Index(b, "</table>")]
	j := strings.Index(b, "<tfoot>")
	if j < 0 {
		t.Fatalf("the table after %s has no total row", marker)
	}
	return b[j:]
}

func cellTexts(tr *TotalRow) []string {
	out := []string{tr.Label}
	for _, c := range tr.Cells {
		out = append(out, c.Text)
	}
	return out
}

// TestTotalLabel: "Total of 37 runs" and "this page: 25" when they differ, only the first when they do not.
func TestTotalLabel(t *testing.T) {
	if r := newTotal(37, 25, "run", "runs", 1); r.Label != "Total of 37 runs" || r.Page != "this page: 25" {
		t.Errorf("37 of 25: %+v", r)
	}
	if r := newTotal(37, 37, "run", "runs", 1); r.Label != "Total of 37 runs" || r.Page != "" {
		t.Errorf("37 of 37: %+v", r)
	}
	if r := newTotal(1, 1, "run", "runs", 1); r.Label != "Total of 1 run" {
		t.Errorf("one: %+v", r)
	}
	if c := costCell(41.2, 2); c.Text != "$41.20 (2 partial)" || !c.Num || c.Title == "" {
		t.Errorf("partial cost %+v", c)
	}
	if c := costCell(41.2, 0); c.Text != "$41.20" || c.Title != "" {
		t.Errorf("cost %+v", c)
	}
	if c := tokensCell(29_412_345); c.Text != "29.4M" || c.Title != "29,412,345 tokens" {
		t.Errorf("tokens %+v", c)
	}
}

// TestQueueTotals: the active, waiting and recent runs of the queue end with their total rows; the active one
// from ActiveTotals, the recent one over every run the filter keeps.
func TestQueueTotals(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.finishedRuns(t, 30) // with the seed's three: 33 recent runs
	q := &fakeOvQuery{activeTotals: core.Totals{Rows: 1, Cost: 41.2, Partial: 2, Done: 3, NotDone: 1, Held: 1, Waiting: 1,
		Tokens: core.Usage{Input: 29_000_000, Output: 412_345}},
		runTotals: core.Totals{Session: time.Minute, Partial: 1}}
	s := totalsServer(t, f, q)

	p := queueOf(t, s, "/api/queue")
	if p.ActiveTotal == nil || p.RecentTotal == nil || p.WaitingRunsTotal != nil {
		t.Fatalf("totals: active %+v, recent %+v, waiting %+v", p.ActiveTotal, p.RecentTotal, p.WaitingRunsTotal)
	}
	a := strings.Join(cellTexts(p.ActiveTotal), " | ")
	for _, w := range []string{"Total of 1 run", "1 session running now, 4G in use", "| 6 |", "3 of 6 done", "29.4M", "$41.20 (2 partial)"} {
		if !strings.Contains(a, w) {
			t.Errorf("active total %q lacks %q", a, w)
		}
	}
	if p.ActiveTotal.Page != "" {
		t.Errorf("active total says %q though the page shows every run", p.ActiveTotal.Page)
	}
	if p.RecentTotal.Label != "Total of 33 runs" || p.RecentTotal.Page != "this page: 25" {
		t.Errorf("recent total %+v", p.RecentTotal)
	}
	// The recent sums are over the 33 runs, not the 25 of the page.
	runs, err := f.st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var cost float64
	var tokens int64
	for _, r := range runs {
		if !active(r.Status) {
			cost, tokens = cost+r.Usage.CostUSD, tokens+r.Usage.Total()
		}
	}
	rc := strings.Join(cellTexts(p.RecentTotal), " | ")
	for _, w := range []string{fmt.Sprintf("$%.2f (33 partial)", cost), shortInt(tokens), "33m0s in sessions", "merged"} {
		if !strings.Contains(rc, w) {
			t.Errorf("recent total %q lacks %q", rc, w)
		}
	}

	body := getOK(t, s, "/")
	act := tfootAfter(t, body, `<section id="active">`)
	for _, w := range []string{"Total of 1 run", `title="29,412,345 tokens"`, "29.4M", "$41.20 (2 partial)", "<tfoot>"} {
		if !strings.Contains(act, w) {
			t.Errorf("active total row lacks %q:\n%s", w, act)
		}
	}
	if strings.Contains(act, "this page") {
		t.Errorf("active total row says this page:\n%s", act)
	}
	rec := tfootAfter(t, body, `<section id="recent">`)
	if !strings.Contains(rec, "Total of 33 runs") || !strings.Contains(rec, "(this page: 25)") {
		t.Errorf("recent total row:\n%s", rec)
	}
	// Filtered to one project: the total follows the filter.
	fp := queueOf(t, s, "/api/queue?q=project:"+storetest.ProjectB)
	if fp.RecentTotal == nil || fp.RecentTotal.Label != "Total of 1 run" || fp.RecentTotal.Page != "" {
		t.Errorf("filtered recent total %+v", fp.RecentTotal)
	}
}

// TestQueueWaitingRunsTotal: the waiting runs end with their count and the packages they will run.
func TestQueueWaitingRunsTotal(t *testing.T) {
	r := waitingTotal([]RunRow{{Packages: 3}, {Packages: 4}})
	if got := strings.Join(cellTexts(r), " | "); got != "Total of 2 runs | 7 packages to run" {
		t.Errorf("waiting total %q", got)
	}
}

// TestRunPageTotals: each batch's package table ends with its total row; the run's own over its batches.
func TestRunPageTotals(t *testing.T) {
	t.Parallel()
	f := setup(t)
	var p RunPage
	f.api(t, "/api/runs/"+f.ids[0], &p)
	if len(p.Batches) != 1 || p.Batches[0].Total == nil || p.RunTotal != nil {
		t.Fatalf("batches %+v, run total %+v", p.Batches, p.RunTotal)
	}
	got := strings.Join(cellTexts(p.Batches[0].Total), " | ")
	for _, w := range []string{"Total of 2 packages and the integration", "2 done, 0 not done, 0 held", "in ", "cache write", "5G"} {
		if !strings.Contains(got, w) {
			t.Errorf("batch total %q lacks %q", got, w)
		}
	}
	body := f.page(t, "/runs/"+f.ids[0])
	foot := tfootAfter(t, body, `<section id="batches">`)
	if !strings.Contains(foot, "Total of 2 packages and the integration") || !strings.Contains(foot, "the highest peak of a session, not a sum") {
		t.Errorf("batch total row:\n%s", foot)
	}

	// The sums: cost with its partial figures, tokens split, session time, the highest peak (not a sum).
	var a pkgSum
	a.addPkg(core.PkgState{Status: core.PkgDone, Session: core.SessionState{PeakBytes: 3 << 30,
		Usage: core.Usage{Input: 1_200_000, Output: 30_100, CacheRead: 25_000_000, CacheWrite: 2_100_000, CostUSD: 20}}},
		PkgRow{DurationMS: 60_000})
	a.addPkg(core.PkgState{Status: core.PkgFailed, Session: core.SessionState{PeakBytes: 5 << 30,
		Usage: core.Usage{CostUSD: 21.2, Partial: true}}}, PkgRow{DurationMS: 30_000})
	a.addPkg(core.PkgState{Status: core.PkgHeld}, PkgRow{})
	var b pkgSum
	b.addPkg(core.PkgState{Status: core.PkgDone, Session: core.SessionState{Usage: core.Usage{Partial: true}}}, PkgRow{})
	a.merge(b)
	r := a.row(3)
	want := []string{"Total of 4 packages", "2 done, 1 not done, 1 held",
		"in 1.2M, out 30,100, cache read 25.0M, cache write 2.1M", "1m30s", "28.3M", "$41.20 (2 partial)", "5G", ""}
	if got := cellTexts(r); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("package total\n got %q\nwant %q", got, want)
	}
	if r.Page != "this page: 3" || r.Cells[1].Title != "in 1,200,000, out 30,100, cache read 25,000,000, cache write 2,100,000 tokens" {
		t.Errorf("package total %+v", r)
	}
}

// TestRunTotalOfSeveralBatches: a run of two batches has the total over both under its batches.
func TestRunTotalOfSeveralBatches(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.newRun(t, "two", ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "two", Project: storetest.ProjectA}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}}),
		ev(core.EvBatchStarted, 2, "", core.BatchStartedData{Packages: []core.PackageID{"2.1", "2.2"}}))
	var p RunPage
	f.api(t, "/api/runs/"+r.ID(), &p)
	if len(p.Batches) != 2 || p.RunTotal == nil || p.RunTotal.Label != "Total of 3 packages" {
		t.Fatalf("batches %d, run total %+v", len(p.Batches), p.RunTotal)
	}
	body := f.page(t, "/runs/"+r.ID(), "All batches")
	if !strings.Contains(tfootAfter(t, body, "<h2>All batches</h2>"), "Total of 3 packages") {
		t.Error("no run total row")
	}
}

// TestLandTotal: a land's pull requests end with merged, waiting on you, left, failed, the sessions and cost.
func TestLandTotal(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := storetest.SeedLand(t, f.st.Home(), f.clk.Now())
	var p RunPage
	f.api(t, "/api/runs/"+id, &p)
	if p.PullRequestsTotal == nil {
		t.Fatal("no total of the pull requests")
	}
	want := fmt.Sprintf("Total of 3 pull requests | 1 merged, 1 waiting on you, 0 left, 0 failed | 3 | $%.2f | ",
		storetest.LandCost1+2*storetest.LandCost2)
	if got := strings.Join(cellTexts(p.PullRequestsTotal), " | "); got != want {
		t.Errorf("land total\n got %q\nwant %q", got, want)
	}
	body := f.page(t, "/runs/"+id)
	if !strings.Contains(tfootAfter(t, body, `<section id="pull-requests">`), "1 merged, 1 waiting on you") {
		t.Error("no land total row")
	}
	if l := landTotal([]LandPRRow{{Result: core.PkgFailed, CostUSD: 1, partial: true}, {Result: core.PkgLeft}}); l.Cells[2].Text != "$1.00 (1 partial)" ||
		l.Cells[0].Text != "0 merged, 0 waiting on you, 1 left, 1 failed" {
		t.Errorf("land total %+v", l)
	}
}

// TestCompareOnlyTotal: an "only in" table ends with its cost and duration.
func TestCompareOnlyTotal(t *testing.T) {
	t.Parallel()
	o := compareOnly{Noun: "package", Nouns: "packages", Pkgs: []ComparePkg{
		{ID: "1.2", A: &ComparePkgSide{DurationMS: 90_000, CostUSD: 1.5}},
		{ID: "1.3", A: &ComparePkgSide{DurationMS: 30_000, CostUSD: 0.25}}}}
	r := o.Total()
	if got := strings.Join(cellTexts(r), " | "); got != "Total of 2 packages | "+fmtMS(120_000)+" | $1.75 | " || r.Span != 3 {
		t.Errorf("only total %q, span %d", got, r.Span)
	}
	o.Titles = true
	if o.Total().Span != 4 {
		t.Error("the label does not span the title column")
	}
	if (compareOnly{}).Total() != nil {
		t.Error("an empty table has a total row")
	}
	f := setup(t)
	body := f.page(t, "/compare?a="+f.ids[0]+"&b="+f.ids[2])
	if !strings.Contains(tfootAfter(t, body, `<table class="table data-table cmp-table cmp-only"`), "Total of 1 package") {
		t.Error("no total row under the only-in table")
	}
}

// TestOverviewRunsTotal: the Overview's runs table ends with the totals RunsPage gives for the range and filter.
func TestOverviewRunsTotal(t *testing.T) {
	q := sampleQuery() // 60 runs, 25 a page
	q.totals = core.Totals{Cost: 41.2, Partial: 2, Tokens: core.Usage{Input: 29_412_345}, Wall: 30 * time.Hour,
		Session: 45 * time.Hour, Done: 170, NotDone: 10, MergedPRs: 4}
	s := ovServer(t, q)
	body := getOK(t, s, "/overview")
	foot := tfootAfter(t, body, `<div class="panel" id="ov-runs">`)
	for _, w := range []string{"Total of 60 runs", "(this page: 25)", "4 pull requests merged", "29.4M tokens", `title="29,412,345 tokens"`,
		fmtSecs(30*3600) + " wall, " + fmtSecs(45*3600) + " in sessions", "170 done, 10 not done", "$41.20 (2 partial)"} {
		if !strings.Contains(foot, w) {
			t.Errorf("overview total row lacks %q:\n%s", w, foot)
		}
	}
	if strings.Contains(foot, "style=") {
		t.Error("the Overview's total row has a style attribute")
	}
	q.runs = q.runs[:3]
	foot = tfootAfter(t, getOK(t, s, "/overview"), `<div class="panel" id="ov-runs">`)
	if !strings.Contains(foot, "Total of 3 runs") || strings.Contains(foot, "this page") {
		t.Errorf("three runs:\n%s", foot)
	}
}

// TestQueueEstimatesCompact: the estimates grouped by project, each row its kind, class, estimate, source and
// the last 5 peaks (the others in a title), with a filter field over the table.
func TestQueueEstimatesCompact(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.q.estimates = []core.EstimateRow{
		{Project: storetest.ProjectB, Kind: core.KindPackage, Class: "stack", Estimate: 6 << 30, Source: core.EstimateLearned,
			Peaks: []int64{1 << 30, 2 << 30, 3 << 30, 4 << 30, 5 << 30, 6 << 30, 7 << 30}},
		{Project: storetest.ProjectA, Kind: core.KindPackage, Class: "bare", Estimate: 2 << 30, Source: core.EstimateDefault},
		{Project: storetest.ProjectB, Kind: core.KindIntegration, Class: "svc:db", Estimate: 3 << 30, Source: core.EstimateDefault},
	}
	body := f.page(t, "/", `name="est"`, "Memory class",
		`title="all 7 peaks, newest last: 1G, 2G, 3G, 4G, 5G, 6G, 7G">… 3G, 4G, 5G, 6G, 7G</td>`)
	sec := body[strings.Index(body, `<section id="estimates">`):]
	sec = sec[:strings.Index(sec, "</section>")]
	ia, ib := strings.Index(sec, "</span><strong>"+storetest.ProjectA+"</strong>"), strings.Index(sec, "</span><strong>"+storetest.ProjectB+"</strong>")
	if ia < 0 || ib < 0 || ia > ib || strings.Count(sec, `<details class="est-group"`) != 2 || !strings.Contains(sec, `<span class="dot" style="--c: `) {
		t.Errorf("not grouped by project:\n%s", sec)
	}
	var p QueuePage
	f.api(t, "/api/queue?est=svc", &p)
	if len(p.Estimates) != 3 || len(p.EstimatesShown) != 1 || p.EstimatesShown[0].Class != "svc:db" || p.EstimatesPager.Total != 1 {
		t.Errorf("filtered by class: every %d, shown %+v, pager %+v", len(p.Estimates), p.EstimatesShown, p.EstimatesPager)
	}
	f.api(t, "/api/queue?est="+storetest.ProjectA, &p)
	if len(p.EstimatesShown) != 1 || p.EstimatesShown[0].Project != storetest.ProjectA {
		t.Errorf("filtered by project: %+v", p.EstimatesShown)
	}
	f.page(t, "/?est=nothing-like-it", "No estimate matches nothing-like-it.")
	if (EstimateView{Peaks: []int64{1 << 30, 2 << 30}}).PeaksTitle() != "" {
		t.Error("a title for peaks all shown")
	}
}

// TestPagerSlotsKept: the pager lines under the paged tables are as 0.1 placed them.
func TestPagerSlotsKept(t *testing.T) {
	for file, lines := range map[string][]string{
		"queue.html": {`{{template "pager" .RunningPager}}`, `{{template "pager" .WaitingPager}}`,
			`{{template "pager" .EstimatesPager}}`, `{{template "pager" .ActivePager}}`, `{{template "pager" .RecentPager}}`},
		"run.html":     {`{{template "pager" .Pager}}`, `{{template "pager" $.BranchesPager}}`},
		"ov_body.html": {`{{template "pager" .Table.Pager}}`, `{{template "pager" .Runs.Pager}}`},
	} {
		src, err := templateFS.ReadFile("templates/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			if strings.Count(string(src), l+"\n") != 1 {
				t.Errorf("%s: the line %s is not there once", file, l)
			}
		}
	}
}
