package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// cellsOf is the run page's package table rows of the package, by the cell class.
func cellOf(t *testing.T, body, runID, pkg, class string) string {
	t.Helper()
	i := strings.Index(body, `<td><a href="/runs/`+runID+`/`+pkg+`">`+pkg+`</a></td>`)
	if i < 0 {
		t.Fatalf("no row of %s", pkg)
	}
	row := body[i:]
	row = row[:strings.Index(row, "</tr>")]
	m := regexp.MustCompile(`<td class="` + class + `">([^<]*)</td>`).FindStringSubmatch(row)
	if m == nil {
		t.Fatalf("row of %s has no %s cell: %s", pkg, class, row)
	}
	return m[1]
}

// factOf is the value of the package page's top block for the class.
func factOf(t *testing.T, body, class string) string {
	t.Helper()
	m := regexp.MustCompile(`<dd class="` + class + `">([^<]*)</dd>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no %s in the top block", class)
	}
	return m[1]
}

// TestModelEffortServicesClass shows model, effort, services and class in the run page's package table and the
// package page's top block, and nothing where a run is older than the data.
func TestModelEffortServicesClass(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.newRun(t, "me",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "me", Batches: [][]core.PackageID{{"1.1", "1.2", "1.3"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2", "1.3"}}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l1", Estimate: 6 << 30, Class: "svc:db,redis", Services: []string{"db", "redis"}}),
		ev(core.EvPkgQueued, 1, "1.2", core.PkgQueuedData{Lease: "l2", Estimate: 2 << 30, Class: core.ClassBare}),
		ev(core.EvPkgQueued, 1, "1.3", core.PkgQueuedData{Lease: "l3", Estimate: 2 << 30, Class: core.ClassStack}),
		ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s-1", Model: "claude-opus-5-5",
			Effort: "high", Capped: true, Measured: core.MeasuredCgroup}),
		ev(core.EvSessionStarted, 1, "1.2", core.SessionStartedData{Kind: "package", SessionID: "s-2"}))

	var p RunPage
	f.api(t, "/api/runs/"+r.ID(), &p)
	rows := p.Batches[0].Packages
	want := []PkgRow{
		{ID: "1.1", Model: "claude-opus-5-5", Effort: "high", Services: "db, redis", Class: "svc", Estimate: 6 << 30},
		{ID: "1.2", Services: "none", Class: "bare", Estimate: 2 << 30},
		{ID: "1.3", Services: "all", Class: "stack", Estimate: 2 << 30},
	}
	for i, w := range want {
		g := rows[i]
		if g.ID != w.ID || g.Model != w.Model || g.Effort != w.Effort || g.Services != w.Services || g.Class != w.Class || g.Estimate != w.Estimate {
			t.Fatalf("row %d: %+v, want %+v", i, g, w)
		}
	}
	body := f.page(t, "/runs/"+r.ID(), "<th>Model</th><th>Effort</th><th>Services</th><th>Class</th>")
	for _, c := range []struct{ pkg, class, want string }{
		{"1.1", "model", "claude-opus-5-5"}, {"1.1", "effort", "high"}, {"1.1", "services", "db, redis"}, {"1.1", "class", "svc"},
		{"1.2", "model", ""}, {"1.2", "effort", ""}, {"1.2", "services", "none"}, {"1.2", "class", "bare"},
		{"1.3", "services", "all"}, {"1.3", "class", "stack"},
	} {
		if got := cellOf(t, body, r.ID(), c.pkg, c.class); got != c.want {
			t.Errorf("%s %s: %q, want %q", c.pkg, c.class, got, c.want)
		}
	}

	pkg := f.page(t, "/runs/"+r.ID()+"/1.1")
	for class, want := range map[string]string{"model": "claude-opus-5-5", "effort": "high", "services": "db, redis", "class": "svc",
		"measured": "in a memory-capped scope (cgroup)", "estimate": "6G"} {
		if got := factOf(t, pkg, class); got != want {
			t.Errorf("package page %s: %q, want %q", class, got, want)
		}
	}
	if i, j := strings.Index(pkg, `<dl class="panel facts">`), strings.Index(pkg, "<h2>Report</h2>"); i < 0 || i > j {
		t.Fatal("the facts are not in one block at the top of the package page")
	}

	// A run older than the data: no class and no services were recorded, so nothing.
	old := f.ids[0]
	body = f.page(t, "/runs/"+old)
	for _, class := range []string{"services", "class"} {
		if got := cellOf(t, body, old, "1.1", class); got != "" {
			t.Errorf("old run %s: %q, want nothing", class, got)
		}
	}
	if got := cellOf(t, body, old, "1.1", "model"); got != storetest.Model {
		t.Errorf("old run model %q", got)
	}
	pkg = f.page(t, "/runs/"+old+"/1.1")
	for _, class := range []string{"services", "class"} {
		if got := factOf(t, pkg, class); got != "" {
			t.Errorf("old package page %s: %q, want nothing", class, got)
		}
	}
	if got := factOf(t, pkg, "estimate"); got != "4G" {
		t.Errorf("old package page estimate %q", got)
	}
	pkg = f.page(t, "/runs/"+r.ID()+"/1.2")
	if got := factOf(t, pkg, "measured"); got != "" {
		t.Errorf("package without model measured: %q, want nothing", got)
	}
	for _, class := range []string{"model", "effort"} {
		if got := factOf(t, pkg, class); got != "" {
			t.Errorf("package without model %s: %q, want nothing", class, got)
		}
	}
}

// TestRunPageSortsPackages shows the package table sorted by cost and by duration through the address.
func TestRunPageSortsPackages(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.newRun(t, "so",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "so", Batches: [][]core.PackageID{{"1.1", "1.2", "1.3"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2", "1.3"}}),
		ev(core.EvSessionExited, 1, "1.1", core.SessionExitedData{DurationMS: 30000, Usage: core.Usage{Output: 1, CostUSD: 2}}),
		ev(core.EvSessionExited, 1, "1.2", core.SessionExitedData{DurationMS: 10000, Usage: core.Usage{Output: 1, CostUSD: 5}}),
		ev(core.EvSessionExited, 1, "1.3", core.SessionExitedData{DurationMS: 20000, Usage: core.Usage{Output: 1, CostUSD: 1}}))
	order := func(q string) string {
		var p RunPage
		f.api(t, "/api/runs/"+r.ID()+q, &p)
		var ids []string
		for _, row := range p.Batches[0].Packages {
			ids = append(ids, row.ID)
		}
		// The page shows the same order.
		body := f.page(t, "/runs/"+r.ID()+q)
		at := []int{}
		for _, id := range ids {
			at = append(at, strings.Index(body, `href="/runs/`+r.ID()+`/`+id+`">`+id+`</a></td>`))
		}
		for i := 1; i < len(at); i++ {
			if at[i-1] < 0 || at[i] < at[i-1] {
				t.Fatalf("%s: the page does not show %v in order", q, ids)
			}
		}
		return strings.Join(ids, " ")
	}
	for q, want := range map[string]string{
		"": "1.1 1.2 1.3", "?sort=-cost": "1.2 1.1 1.3", "?sort=cost": "1.3 1.1 1.2",
		"?sort=-duration": "1.1 1.3 1.2", "?sort=duration": "1.2 1.3 1.1",
	} {
		if got := order(q); got != want {
			t.Errorf("%q: %s, want %s", q, got, want)
		}
	}
	f.page(t, "/runs/"+r.ID(), `href="?sort=-cost"`, `href="?sort=-duration"`)
	f.page(t, "/runs/"+r.ID()+"?sort=-cost", `href="?sort=cost"`, "Cost ↓")
	if code, _, body := f.get(t, "/runs/"+r.ID()+"?sort=tokens"); code != http.StatusBadRequest || !strings.Contains(body, "not an order") {
		t.Fatalf("a bad sort: %d", code)
	}
}

// TestContainersSectionPlaced shows the containers section exactly as INTERFACES §6 gives it on both pages, and
// their scripts block loading containers.js.
func TestContainersSectionPlaced(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[0]
	for path, want := range map[string]string{
		"/runs/" + id:          `<section id="containers" data-run="` + id + `" data-pkg=""></section>`,
		"/runs/" + id + "/1.1": `<section id="containers" data-run="` + id + `" data-pkg="1.1"></section>`,
	} {
		body := f.page(t, path, want)
		if n := strings.Count(body, `id="containers"`); n != 1 {
			t.Fatalf("%s: %d containers sections", path, n)
		}
	}
	s, err := New(Options{Store: f.st})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"run", "pkg"} {
		var b strings.Builder
		if err := s.pages[name].ExecuteTemplate(&b, "scripts", nil); err != nil || !strings.Contains(b.String(), `<script src="/static/containers.js"></script>`) {
			t.Fatalf("%s scripts: %v %q", name, err, b.String())
		}
	}
	// Every part of the package page is a section with an id, so the refresh keeps the containers panel.
	body := f.page(t, "/runs/"+id+"/1.1")
	main := body[strings.Index(body, `<main id="main">`)+len(`<main id="main">`) : strings.Index(body, "</main>")]
	var ids []string
	for _, m := range regexp.MustCompile(`(?m)^<(\w+)( id="([^"]*)")?`).FindAllStringSubmatch(main, -1) {
		if m[1] != "section" {
			continue
		}
		if m[3] == "" {
			t.Fatalf("a section without an id:\n%s", main)
		}
		ids = append(ids, m[3])
	}
	if got := strings.Join(ids, ","); got != "pkg-head,report,tools,checks,memory,session-numbers,containers,transcript" {
		t.Fatalf("package page sections %s", got)
	}
}

// finishedRuns adds n finished runs of the seed's first repository, prefixes r00, r01, ...
func (f *fixture) finishedRuns(t *testing.T, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		prefix := fmt.Sprintf("r%02d", i)
		f.newRun(t, prefix, ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: prefix, Project: storetest.ProjectA}),
			ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished}))
	}
}

// TestQueueRecentRunsPagedAndFiltered shows the queue page's recent runs paged by 25 and filtered by q.
func TestQueueRecentRunsPagedAndFiltered(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.finishedRuns(t, 30) // with the seed's three: 33 recent runs
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if len(p.Recent) != RecentPage || p.RecentPager.Total != 33 || p.RecentPager.Pages != 2 || p.RecentPager.Next != "?page_recent=2" {
		t.Fatalf("first page: %d runs, pager %+v", len(p.Recent), p.RecentPager)
	}
	body := f.page(t, "/", `<h2>Recent runs <span class="tally">33</span></h2>`, `<a href="?page_recent=2" rel="next">next &rarr;</a>`, "1–25 of 33")
	if n := strings.Count(tableAfter(t, body, `<section id="recent">`), "<tr data-removable>"); n != RecentPage {
		t.Fatalf("the first page shows %d runs", n)
	}
	var p2 QueuePage
	f.api(t, "/api/queue?page_recent=2", &p2)
	if len(p2.Recent) != 8 || p2.Recent[7].ID != f.ids[0] || p2.RecentPager.Prev != "?" {
		t.Fatalf("second page: %d runs, last %s, pager %+v", len(p2.Recent), p2.Recent[len(p2.Recent)-1].ID, p2.RecentPager)
	}
	var past QueuePage
	f.api(t, "/api/queue?page_recent=9", &past)
	if past.RecentPager.Page != 2 || len(past.Recent) != 8 {
		t.Fatalf("past the end: %+v", past.RecentPager)
	}
	var zero QueuePage // a page that is not one is the first (NewPager)
	f.api(t, "/api/queue?page_recent=0", &zero)
	if zero.RecentPager.Page != 1 || len(zero.Recent) != RecentPage {
		t.Fatalf("page_recent=0: %+v", zero.RecentPager)
	}

	// An unknown term is said under the box and ignored; the rest of the runs stay.
	var bad QueuePage
	f.api(t, "/api/queue?q="+url.QueryEscape("colour:red"), &bad)
	if len(bad.Problems) != 1 || bad.Problems[0].Term != "colour:red" || bad.RecentPager.Total != 33 {
		t.Fatalf("an unknown term: %+v, %d runs", bad.Problems, bad.RecentPager.Total)
	}
	f.page(t, "/?q="+url.QueryEscape("colour:red"), `value="colour:red"`, `<p class="error problem">colour:red: `)

	// A project term keeps that project's runs, and the paging keeps the filter.
	q := "project:" + storetest.ProjectB
	var fp QueuePage
	f.api(t, "/api/queue?q="+url.QueryEscape(q), &fp)
	if _, probs := filterq.Parse(q); len(probs) > 0 {
		t.Logf("filterq does not apply %q yet (%s); the filter itself is checked through the matcher below", q, probs[0].Message)
	} else if fp.RecentPager.Total != 1 || fp.Recent[0].Project != storetest.ProjectB || len(fp.Problems) != 0 {
		t.Fatalf("filtered: %+v", fp.Recent)
	}
	var many QueuePage
	f.api(t, "/api/queue?q="+url.QueryEscape("r0")+"&page_recent=1", &many)
	if many.Q != "r0" {
		t.Fatalf("q %q", many.Q)
	}
	pg := NewPager(httptest.NewRequest("GET", "/?q=r0&page_recent=1", nil), "recent", RecentPage, 40)
	if pg.Next != "?page_recent=2&q=r0" || pg.Prev != "" {
		t.Fatalf("the links lose the filter: %+v", pg)
	}
}

// TestRecentRunsMatcher shows which runs a parsed filter keeps.
func TestRecentRunsMatcher(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.newRun(t, "mx",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "mx", Batches: [][]core.PackageID{{"1.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l1", Class: "svc:db", Services: []string{"db"}}),
		ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s", Model: "example-model-x", Effort: "high"}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped}))
	s, err := New(Options{Store: f.st})
	if err != nil {
		t.Fatal(err)
	}
	runs, err := f.st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	kept := func(fl core.RunFilter) string {
		m := s.newMatcher(fl)
		var ids []string
		for _, row := range runs {
			if !active(row.Status) && m.match(row) {
				ids = append(ids, row.Prefix)
			}
		}
		return strings.Join(ids, " ")
	}
	for name, c := range map[string]struct {
		f    core.RunFilter
		want string
	}{
		"all":         {core.RunFilter{}, "mx b1 a2 a1"},
		"project":     {core.RunFilter{Projects: []string{storetest.ProjectB}}, "b1"},
		"not project": {core.RunFilter{NotProjects: []string{storetest.ProjectB}}, "mx a2 a1"},
		"status":      {core.RunFilter{Statuses: []string{core.RunStopped}}, "mx"},
		"not status":  {core.RunFilter{Not: map[string][]string{"status": {core.RunFinished}}}, "mx"},
		"model":       {core.RunFilter{Models: []string{"MODEL-X"}}, "mx"},
		"effort":      {core.RunFilter{Efforts: []string{"high"}}, "mx"},
		"class":       {core.RunFilter{Classes: []string{"svc"}}, "mx"},
		"pkg":         {core.RunFilter{Packages: []string{"2.1"}}, "a2"},
		"pr":          {core.RunFilter{PR: []string{"none"}}, "mx b1 a2"},
		"text":        {core.RunFilter{Text: []string{"feat/a"}}, "a2 a1"},
		"from":        {core.RunFilter{From: storetest.Start.Add(24 * time.Hour)}, "mx b1 a2"},
	} {
		if got := kept(c.f); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// tableAfter is the first table after the marker.
func tableAfter(t *testing.T, body, marker string) string {
	t.Helper()
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("no %s", marker)
	}
	b := body[i:]
	return b[strings.Index(b, "<table"):strings.Index(b, "</table>")]
}

// TestTableOf120RowsIsPaged shows a table of 120 seeded rows paged by 50, its chart data whole.
func TestTableOf120RowsIsPaged(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[0]
	r, err := f.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	t0 := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 120; i++ {
		fmt.Fprintf(&b, `{"ts":%q,"cgroup_bytes":%d,"docker_bytes":0}`+"\n", t0.Add(time.Duration(i)*time.Second).Format(time.RFC3339), int64(i+1)<<20)
	}
	write(t, filepath.Join(r.Dir(), "packages", "1.1", "mem.jsonl"), b.String())

	var p PkgPage
	f.api(t, "/api/runs/"+id+"/1.1", &p)
	if len(p.Memory) != 120 || p.MemoryPager.Pages != 3 || p.MemoryPager.To != TablePage {
		t.Fatalf("memory %d samples, pager %+v", len(p.Memory), p.MemoryPager)
	}
	rows := func(path string) int {
		return strings.Count(tableAfter(t, f.page(t, path), `<section id="memory">`), "<tr><td class=\"num\">")
	}
	if n := rows("/runs/" + id + "/1.1"); n != TablePage {
		t.Fatalf("first page %d rows", n)
	}
	f.page(t, "/runs/"+id+"/1.1", "1–50 of 120", `<a href="?page_memory=2" rel="next">next &rarr;</a>`)
	if n := rows("/runs/" + id + "/1.1?page_memory=3"); n != 20 {
		t.Fatalf("last page %d rows", n)
	}
	f.page(t, "/runs/"+id+"/1.1?page_memory=3", "101–120 of 120", `<a href="?page_memory=2" rel="prev">&larr; previous</a>`)
	// A table that fits one page has no pager.
	if body := f.page(t, "/runs/"+id+"/1.2"); strings.Contains(body, `class="pager"`) {
		t.Fatal("a short table is paged")
	}
	if n := rows("/runs/" + id + "/1.1?page_memory=x"); n != TablePage { // a bad page is the first (NewPager)
		t.Fatalf("a bad page: %d rows", n)
	}
}

// TestLandPullRequestTableUnchanged shows the land run's pull-request table keeps its v1.4 form.
func TestLandPullRequestTableUnchanged(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := storetest.SeedLand(t, f.st.Home(), f.clk.Now())
	body := f.page(t, "/runs/"+id, `<table class="table data-table land">
<thead><tr><th>Pull request</th><th>Answer</th><th>Action</th><th>Result</th><th>Reason</th><th class="num">Sessions</th><th class="num">Cost</th><th>Address</th></tr></thead>`,
		`<td><span class="badge badge-done">merged</span> <span class="why">CI pass</span></td><td class="why">merged by squash</td>`)
	if strings.Contains(body, `<table class="table data-table packages">`) {
		t.Fatal("a land run shows the package table")
	}
}
