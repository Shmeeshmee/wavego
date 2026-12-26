package web

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// planRun creates a run of the seed's first repository with its plan kept in run.json, as `wavego run` does,
// and emits run.started and batch.started for one batch of the packages, then the events.
func (f *fixture) planRun(t *testing.T, prefix, planDir string, plan *core.Plan, pkgs []core.PackageID, evs ...core.Event) core.Run {
	t.Helper()
	r, err := f.st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: planDir, Prefix: prefix, Feature: "feat/" + prefix, Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	head := []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA, Plan: planDir,
			Prefix: prefix, Feature: "feat/" + prefix, Batches: [][]core.PackageID{pkgs}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: pkgs}),
	}
	for _, e := range append(head, evs...) {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// session is a whole session of a package: started, exited after ms with the turns and usage, finalized.
func session(pkg core.PackageID, ms int64, turns int, u core.Usage, verdict string) []core.Event {
	evs := []core.Event{
		ev(core.EvSessionStarted, 1, pkg, core.SessionStartedData{Kind: "package", Model: storetest.Model, Effort: "medium"}),
		ev(core.EvSessionExited, 1, pkg, core.SessionExitedData{DurationMS: ms, Turns: turns, Usage: u}),
	}
	if verdict != "" {
		evs = append(evs, ev(core.EvPkgFinalized, 1, pkg, core.PkgFinalizedData{Verdict: verdict}))
	}
	return evs
}

// landRun is a finished land of the seed's first repository with one merged pull request per number.
func (f *fixture) landRun(t *testing.T, numbers ...int) core.Run {
	t.Helper()
	var prs []core.PackageID
	for _, n := range numbers {
		prs = append(prs, core.LandPkg(n))
	}
	evs := []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Project: storetest.ProjectA, Repo: storetest.RepoA, Prefix: core.LandPrefix,
			Batches: [][]core.PackageID{prs}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: prs}),
	}
	for i, pr := range prs {
		evs = append(evs,
			ev(core.EvLandRead, 0, pr, core.LandReadData{Number: numbers[i], Answer: "approved", Action: "merge", Reason: "approved"}),
			ev(core.EvLandCI, 0, pr, core.LandCIData{Number: numbers[i], State: core.CIPass}),
			ev(core.EvLandMerged, 0, pr, core.LandMergedData{Number: numbers[i], Method: "squash"}),
			ev(core.EvPkgFinalized, 1, pr, core.PkgFinalizedData{Verdict: core.VerdictMerged, Reason: "merged by squash"}))
	}
	evs = append(evs, ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished}))
	return f.newRun(t, core.LandPrefix, evs...)
}

// TestPackageNumbersBlock: the package page shows the turns, the context per turn, both sizes of the brief
// and the inlined and outlined files, the JSON the same numbers, and an older package a sentence.
func TestPackageNumbersBlock(t *testing.T) {
	t.Parallel()
	f := setup(t)
	u := core.Usage{Input: 1000, CacheRead: 9000, Output: 50, CostUSD: 0.5}
	evs := []core.Event{ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l", Class: "bare", BriefBytes: 1200, BriefInlinedBytes: 5400})}
	evs = append(evs, session("1.1", 60000, 4, u, "")...)
	evs = append(evs, session("1.1", 60000, 6, u, core.VerdictDone)...)
	evs = append(evs, ev(core.EvPkgQueued, 1, "1.2", core.PkgQueuedData{Lease: "l2", Class: "bare"}))
	evs = append(evs, session("1.2", 60000, 0, u, core.VerdictDone)...)
	r := f.planRun(t, "nb", "docs/nb", nil, []core.PackageID{"1.1", "1.2"}, evs...)
	write(t, filepath.Join(r.PkgDir("1.1"), "brief.md"), "# Brief\n\n# Files of the Reads line\n\n"+
		"These are in this brief. Do not read them again: `internal/a.go`, `docs/b.md`.\n\n"+
		"These are given as an outline with line numbers; read only the ranges you need: `internal/big.go`.\n")

	body := f.page(t, "/runs/"+r.ID()+"/1.1", `<section id="session-numbers">`, `<dd class="turns">10 turns</dd>`,
		`<dd class="per-turn">2,000 tokens</dd>`, `<dd class="brief-bytes">1,200 bytes</dd>`,
		`<dd class="brief-inlined-bytes">5,400 bytes</dd>`,
		`<ul class="inlined"><li><code>internal/a.go</code></li><li><code>docs/b.md</code></li></ul>`,
		`<ul class="outlined"><li><code>internal/big.go</code></li></ul>`)
	if strings.Contains(body, noteOlder) {
		t.Error("a package with numbers says it has none")
	}
	var p PkgPage
	m := f.api(t, "/api/runs/"+r.ID()+"/1.1", &p)
	n := p.Numbers
	if _, ok := m["numbers"]; !ok || !n.Known || n.Turns != 10 || n.ContextPerTurn != 2000 || n.BriefBytes != 1200 ||
		n.BriefInlinedBytes != 5400 || strings.Join(n.Inlined, ",") != "internal/a.go,docs/b.md" ||
		strings.Join(n.Outlined, ",") != "internal/big.go" {
		t.Fatalf("numbers %+v", n)
	}

	// A package older than the numbers: no turns and no brief sizes.
	f.page(t, "/runs/"+r.ID()+"/1.2", `<p class="empty numbers-none">`+noteOlder+`</p>`)
	var old PkgPage
	f.api(t, "/api/runs/"+r.ID()+"/1.2", &old)
	if old.Numbers.Known || old.Numbers.Note != noteOlder {
		t.Fatalf("older package %+v", old.Numbers)
	}
}

// heightsOf is every height the fragment draws, in its order.
func heightsOf(body string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<(?:rect|svg)[^>]* height="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestTimelineTextKeepsItsSize: the timeline's text and rows have fixed pixel sizes that do not depend on the
// drawing's width: the same rows drawn over 100 minutes and over 10 hours have the same heights and no
// viewBox, and the stylesheet sets the text in pixels in the page's font.
func TestTimelineTextKeepsItsSize(t *testing.T) {
	t.Parallel()
	short := sampleTimeline()
	long := sampleTimeline()
	long.End, long.Wall = tlStart.Add(10*time.Hour), 10*time.Hour
	long.Rows[3].Spans[1].End = long.End // still running, so nothing is idle
	a, _ := tlFragment(t, &fakeTLQuery{tl: short, fc: sampleForecast()})
	b, _ := tlFragment(t, &fakeTLQuery{tl: long, fc: sampleForecast()})
	ha, hb := heightsOf(a), heightsOf(b)
	if len(ha) == 0 || strings.Join(ha, ",") != strings.Join(hb, ",") {
		t.Fatalf("heights depend on the width of the data: %v and %v", ha, hb)
	}
	for _, body := range []string{a, b} {
		if strings.Contains(body, "viewBox") || strings.Contains(body, "font-size") || strings.Contains(body, "font-family") {
			t.Fatalf("the fragment scales or sets its own text:\n%s", body)
		}
	}
	// Rows of the set height: each row's bars sit tlRow apart.
	ys := regexp.MustCompile(`<g class="row"><title>[^<]*</title><line class="row-line" x1="0" x2="100%" y1="([^"]+)"`).FindAllStringSubmatch(a, -1)
	if len(ys) != 4 || ys[0][1] != f1(tlAxis+tlRow) || ys[1][1] != f1(tlAxis+2*tlRow) {
		t.Fatalf("row lines %v", ys)
	}
	css := string(mustStatic(t, "timeline.css"))
	if !regexp.MustCompile(`\.timeline-svg text \{[^}]*font-size: \d+px`).MatchString(css) ||
		!regexp.MustCompile(`\.timeline-labels li \{[^}]*height: 34px`).MatchString(css) {
		t.Error("timeline.css does not set the text and rows in pixels")
	}
	if strings.Contains(css, "mono") {
		t.Error("timeline.css uses a monospace font")
	}
	if tlRow != 34 {
		t.Errorf("a row is %v px", tlRow)
	}
}

// legendOf is the legend's words of a fragment.
func legendOf(t *testing.T, body string) []string {
	t.Helper()
	m := regexp.MustCompile(`<p class="timeline-legend">(.*)</p>`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no legend:\n%s", body)
	}
	var out []string
	for _, k := range regexp.MustCompile(`<span class="key key-([a-z]+)"></span>([^<]+)`).FindAllStringSubmatch(m[1], -1) {
		out = append(out, k[1]+"="+strings.TrimSpace(k[2]))
	}
	return out
}

// TestTimelineLegendAndSpeedUp: the legend lists exactly the states drawn; the speed-up shows only when two
// sessions ran at once.
func TestTimelineLegendAndSpeedUp(t *testing.T) {
	t.Parallel()
	body, _ := tlFragment(t, &fakeTLQuery{tl: sampleTimeline(), fc: sampleForecast()})
	if got := strings.Join(legendOf(t, body), "|"); got != "queued=queued|running=running|checking=checking|failed=check failed|paused=paused" {
		t.Fatalf("legend %s", got)
	}
	if !strings.Contains(body, "speed-up 2.5×") {
		t.Error("no speed-up for a run that had 3 sessions at once")
	}

	one := core.Timeline{Start: tlStart, End: tlAt(30), Wall: 30 * time.Minute, Sessions: 20 * time.Minute, MaxAtOnce: 1,
		Rows: []core.TimelineRow{{Pkg: "pr-1", Batch: 1, Kind: core.RowPackage, Verdict: core.PkgMerged, Spans: []core.Span{
			{State: core.SpanRunning, Start: tlAt(0), End: tlAt(20), OK: true},
			{State: core.SpanCI, Start: tlAt(20), End: tlAt(28), OK: true},
			{State: core.SpanMerging, Start: tlAt(28), End: tlAt(30), OK: true}}}}}
	body, _ = tlFragment(t, &fakeTLQuery{tl: one})
	if got := strings.Join(legendOf(t, body), "|"); got != "running=running|ci=waiting for CI|merging=merging" {
		t.Fatalf("legend %s", got)
	}
	if strings.Contains(body, "speed-up") || strings.Contains(body, "at once") ||
		!strings.Contains(body, "Wall time 30m0s") || !strings.Contains(body, "session time 20m0s") {
		t.Fatalf("a single session's summary:\n%s", body)
	}
	if !strings.Contains(body, "<title>waiting for CI, started") || !strings.Contains(body, "<title>merging, started") {
		t.Error("the new states have no words in their titles")
	}
	css := string(mustStatic(t, "timeline.css"))
	for _, k := range legendOrder {
		if !strings.Contains(css, ".key-"+k.Class) {
			t.Errorf("timeline.css has no colour for %s", k.Class)
		}
	}
}

// TestSeededLandTimeline: the seeded land's timeline has a ci and a merging span, computed here from its
// events, and draws them; a plan run's timeline has neither.
func TestSeededLandTimeline(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := storetest.SeedLand(t, f.st.Home(), f.clk.Now())
	r, err := f.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := r.Events()
	if err != nil {
		t.Fatal(err)
	}
	var pushed, ci, final time.Time
	for _, e := range evs {
		if e.Pkg != core.LandPkg(1) {
			continue
		}
		switch e.Type {
		case core.EvLandPushed:
			pushed = e.Time
		case core.EvLandCI:
			ci = e.Time
		case core.EvPkgFinalized:
			final = e.Time
		}
	}
	tl, err := f.st.Query().Timeline(id)
	if err != nil {
		t.Fatal(err)
	}
	var got []core.Span
	for _, row := range tl.Rows {
		if row.Pkg == core.LandPkg(1) {
			for _, sp := range row.Spans {
				if sp.State == core.SpanCI || sp.State == core.SpanMerging {
					got = append(got, sp)
				}
			}
		}
	}
	want := []core.Span{{State: core.SpanCI, Start: pushed, End: ci, OK: true}, {State: core.SpanMerging, Start: ci, End: final, OK: true}}
	if len(got) != 2 || !got[0].Start.Equal(want[0].Start) || !got[0].End.Equal(want[0].End) ||
		!got[1].Start.Equal(want[1].Start) || !got[1].End.Equal(want[1].End) || got[1].State != core.SpanMerging {
		t.Fatalf("pr-1 spans %+v, want %+v", got, want)
	}
	_, _, body := f.get(t, "/runs/"+id+"/timeline")
	if !strings.Contains(body, `class="bar bar-ci"`) || !strings.Contains(body, `class="bar bar-merging"`) {
		t.Fatalf("the land's fragment draws no ci or merging bar:\n%s", body)
	}
	legend := strings.Join(legendOf(t, body), "|")
	if !strings.Contains(legend, "ci=waiting for CI") || !strings.Contains(legend, "merging=merging") {
		t.Fatalf("legend %s", legend)
	}

	plan, err := f.st.Query().Timeline(f.ids[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range plan.Rows {
		for _, sp := range row.Spans {
			if sp.State == core.SpanCI || sp.State == core.SpanMerging {
				t.Fatalf("a plan run has a %s span", sp.State)
			}
		}
	}
	_, _, body = f.get(t, "/runs/"+f.ids[0]+"/timeline")
	if strings.Contains(body, "bar-ci") || strings.Contains(body, "bar-merging") || strings.Contains(body, "waiting for CI") {
		t.Fatal("a plan run's fragment draws a land's states")
	}
}

// TestCountsInWordsEverywhere: "1 pull request" and "2 pull requests", and no "(s)" on any page of the seeds.
func TestCountsInWordsEverywhere(t *testing.T) {
	t.Parallel()
	f := setup(t)
	seeded := storetest.SeedLand(t, f.st.Home(), f.clk.Now())
	one := f.landRun(t, 5)
	f.clk.Advance(time.Hour)
	two := f.landRun(t, 6, 7)
	body := f.page(t, "/runs/"+one.ID(), "1 pull request in this land.")
	if strings.Contains(body, "1 pull requests") || strings.Contains(body, "land of") {
		t.Error("a land of one pull request says it in the plural, or twice")
	}
	f.page(t, "/runs/"+two.ID(), "2 pull requests in this land.")

	pages := []string{"/", "/overview", "/compare", "/compare?a=" + f.ids[0] + "&b=" + f.ids[2], "/compare?a=" + one.ID() + "&b=" + two.ID()}
	for _, id := range append(append([]string{}, f.ids...), seeded, one.ID(), two.ID()) {
		pages = append(pages, "/runs/"+id, "/runs/"+id+"/timeline")
		r, err := f.st.OpenRun(id)
		if err != nil {
			t.Fatal(err)
		}
		st, err := r.State()
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range st.Batches {
			for _, p := range b.Packages {
				pages = append(pages, "/runs/"+id+"/"+string(p.ID))
			}
		}
	}
	for _, p := range pages {
		code, _, body := f.get(t, p)
		if code != http.StatusOK {
			t.Fatalf("GET %s: %d", p, code)
		}
		if i := strings.Index(body, "(s)"); i >= 0 {
			t.Errorf("GET %s writes %q", p, body[max(0, i-40):i+3])
		}
	}
}

// TestOutcomeRowsByKind: a land's Outcome has no integration and no pull-request card; a plan run's has both.
func TestOutcomeRowsByKind(t *testing.T) {
	t.Parallel()
	f := setup(t)
	land := storetest.SeedLand(t, f.st.Home(), f.clk.Now())
	outcome := func(id string) string {
		sec := block(t, f.page(t, "/runs/"+id), "outcome")
		return sec[:strings.Index(sec, "</section>")]
	}
	l := outcome(land)
	if strings.Contains(l, "Failed integrations") || strings.Contains(l, "<dt>Pull request</dt>") || strings.Contains(l, "<table") {
		t.Fatalf("land outcome:\n%s", l)
	}
	p := outcome(f.ids[0])
	if !strings.Contains(p, "<dt>Failed integrations</dt>") || !strings.Contains(p, "<dt>Pull request</dt>") ||
		!strings.Contains(p, `<dl class="outcome-cards">`) || strings.Contains(p, "<table") {
		t.Fatalf("plan outcome:\n%s", p)
	}
}

// TestEmptyContainersPanelIsOneLine: a Containers panel with nothing to show is one muted line, no box.
func TestEmptyContainersPanelIsOneLine(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	_, _, body := f.do(t, "GET", "/runs/"+f.run+"/1.3/containers")
	want := `<p class="empty">This package has no containers, and none were saved when it stopped.</p>`
	if strings.TrimSpace(body) != want || strings.Contains(body, "panel") {
		t.Fatalf("empty panel:\n%s", body)
	}
	// One with containers keeps its box.
	_, _, body = f.do(t, "GET", "/runs/"+f.run+"/1.1/containers")
	if !strings.Contains(body, `class="panel containers-panel"`) {
		t.Fatalf("panel with containers:\n%s", body)
	}
}

// TestFullReportClosed: the run report sits in a closed details section, each inner report under its heading
// with its lines kept.
func TestFullReportClosed(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.planRun(t, "fr", "docs/fr", nil, []core.PackageID{"1.1"})
	write(t, filepath.Join(r.Dir(), "RUN-REPORT.md"), "# Run report: fr\n\n- Status: **finished**\n\n## Reports\n\n"+
		"### 1.1 (done)\n\nPACKAGE: 1.1 Parser\nSTATUS: done\n\n### batch-1 (integrated)\n\nINTEGRATION: ok\n")
	sec := block(t, f.page(t, "/runs/"+r.ID()), "report")
	for _, w := range []string{
		"<details class=\"full-report\">\n<summary>Full report (text)</summary>",
		`<h3 class="report-heading level-1">Run report: fr</h3><pre class="report">- Status: **finished**</pre>`,
		`<h3 class="report-heading level-3">1.1 (done)</h3><pre class="report">PACKAGE: 1.1 Parser` + "\n" + `STATUS: done</pre>`,
		`<h3 class="report-heading level-3">batch-1 (integrated)</h3><pre class="report">INTEGRATION: ok</pre>`,
	} {
		if !strings.Contains(sec, w) {
			t.Errorf("no %q in\n%s", w, sec)
		}
	}
	if strings.Contains(sec, "<details open") || strings.Contains(sec, `class="full-report" open`) {
		t.Error("the full report is open")
	}
}

// TestRunPageLocalTime: every time of the run page is in the server's zone (east of UTC here), named once.
func TestRunPageLocalTime(t *testing.T) {
	t.Parallel()
	f := setup(t)
	loc := time.FixedZone("EEST", 3*3600)
	s, err := New(Options{Store: f.st, Queue: f.q, Clock: f.clk, Location: loc})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	g := &fixture{srv: srv}
	body := g.page(t, "/runs/"+f.ids[0], `title="2026-11-23 12:00:00"`, "times in EEST (UTC&#43;03:00)")
	if n := strings.Count(body, "times in"); n != 1 {
		t.Errorf("the zone is named %d times", n)
	}
	if strings.Contains(body, "2026-11-23 09:") {
		t.Error("a time is written in UTC")
	}
	for _, m := range regexp.MustCompile(`<tr><td class="num">\d+</td><td>([^<]+)</td>`).FindAllStringSubmatch(body, -1) {
		if !strings.HasPrefix(m[1], "2026-11-23 12:00:") {
			t.Errorf("event time %s", m[1])
		}
	}
	for _, c := range []struct {
		off  int
		name string
		want string
	}{{0, "UTC", "UTC"}, {19800, "", "UTC+05:30"}, {-12600, "-0330", "UTC-03:30"}, {3600, "CET", "CET (UTC+01:00)"}} {
		if got := zoneText(time.FixedZone(c.name, c.off), storetest.Start); got != c.want {
			t.Errorf("zone %q %d: %q, want %q", c.name, c.off, got, c.want)
		}
	}
	// The repository by name, its path as the title.
	if !strings.Contains(body, `<span class="repo" title="`+storetest.RepoA+`">alpha</span>`) {
		t.Error("the repository is not shown by name")
	}
}

// totalsOf is the totals of a compare answer by key.
func totalsOf(j CompareJSON) map[string]CompareTotal {
	out := map[string]CompareTotal{}
	for _, tt := range j.Totals {
		out[tt.Key] = tt
	}
	return out
}

// TestCompareOrderAndMarks: the older run first whichever way they are given; per cents and better or worse
// on cost, time and not-done; none on the other rows; one id per row with two links; short token counts;
// "never started"; the same plan with no sentence and no titles.
func TestCompareOrderAndMarks(t *testing.T) {
	t.Parallel()
	f := setup(t)
	pkgs := []core.PackageID{"1.1", "1.2", "1.3"}
	u1 := core.Usage{Input: 1000, Output: 100, CostUSD: 2}
	oldEvs := append(session("1.1", 120000, 5, u1, core.VerdictDone), session("1.2", 60000, 5, u1, core.VerdictFailed)...)
	older := f.planRun(t, "cp", "docs/cp", nil, pkgs, oldEvs...)
	f.clk.Advance(time.Hour)
	big := core.Usage{Input: 28_998_900, Output: 16_890, CacheRead: 400_000, CostUSD: 1}
	newEvs := append(session("1.1", 60000, 5, big, core.VerdictDone), session("1.2", 60000, 5, u1, core.VerdictDone)...)
	newer := f.planRun(t, "cp", "docs/cp", nil, pkgs, newEvs...)

	for _, q := range []string{"a=" + older.ID() + "&b=" + newer.ID(), "a=" + newer.ID() + "&b=" + older.ID()} {
		var j CompareJSON
		f.api(t, "/api/compare?"+q, &j)
		if j.A == nil || j.B == nil || j.A.ID != older.ID() || j.B.ID != newer.ID() {
			t.Fatalf("%s: the older run is not first: %+v %+v", q, j.A, j.B)
		}
	}
	var j CompareJSON
	f.api(t, "/api/compare?a="+newer.ID()+"&b="+older.ID(), &j)
	tt := totalsOf(j)
	for key, want := range map[string][2]string{
		"cost": {"-25.0%", "better"}, "session": {"-33.3%", "better"}, "not_done": {"-50.0%", "better"},
	} {
		if g := tt[key]; g.Pct != want[0] || g.Mark != want[1] {
			t.Errorf("%s: %+v, want %v", key, g, want)
		}
	}
	if g := tt["wall"]; g.Pct == "" || g.Mark == "" {
		t.Errorf("wall: %+v", g)
	}
	for _, key := range []string{"status", "cache_share", "done", "resumes"} {
		if g := tt[key]; g.Pct != "" || g.Mark != "" {
			t.Errorf("%s has a per cent or a mark: %+v", key, g)
		}
	}
	if g := tt["tokens"]; g.B != "29.4M tokens" || g.BTitle != "29,416,890 tokens" || g.Mark != "" {
		t.Errorf("tokens %+v", g)
	}
	body := f.page(t, "/compare?a="+newer.ID()+"&b="+older.ID(),
		`<td class="num" title="29,416,890 tokens">29.4M tokens</td>`, `<td class="num cmp-diff better">`, "never started")
	if strings.Contains(body, "cmp-plans") || strings.Contains(body, "cmp-title") || strings.Contains(body, "<th scope=\"col\">Title</th>") {
		t.Error("the same plan shows the different-plans sentence or titles")
	}
	row := regexp.MustCompile(`(?s)<tr data-pkg="1.1">(.*?)</tr>`).FindStringSubmatch(body)
	if row == nil || strings.Count(row[1], ">1.1<") != 1 || strings.Count(row[1], "<a ") != 2 ||
		!strings.Contains(row[1], `href="/runs/`+older.ID()+`/1.1"`) || !strings.Contains(row[1], `href="/runs/`+newer.ID()+`/1.1"`) {
		t.Fatalf("matched row %v", row)
	}
	// "never started" in place of dashes and "0 s" for 1.3, in both runs.
	row3 := regexp.MustCompile(`(?s)<tr data-pkg="1.3">(.*?)</tr>`).FindStringSubmatch(body)
	if row3 == nil || strings.Count(row3[1], "never started") != 2 || strings.Contains(row3[1], ">0 s<") {
		t.Fatalf("never started row %v", row3)
	}
	css := string(mustStatic(t, "compare.css"))
	if regexp.MustCompile(`(^|[^-])width: 100%`).MatchString(css) {
		t.Error("compare.css stretches a table across the page")
	}
}

// TestCompareDifferentPlans: two runs of different plans say so in one sentence, with both plans' titles, and
// show each package's title in both columns.
func TestCompareDifferentPlans(t *testing.T) {
	t.Parallel()
	f := setup(t)
	u := core.Usage{Input: 1000, CostUSD: 1}
	a := f.planRun(t, "pa", "docs/pa", &core.Plan{Dir: "docs/pa", Prefix: "pa", Title: "Parser rewrite",
		Packages: []core.Package{{ID: "1.1", Title: "Tokenizer"}}}, []core.PackageID{"1.1"}, session("1.1", 60000, 3, u, core.VerdictDone)...)
	f.clk.Advance(time.Hour)
	b := f.planRun(t, "pb", "docs/pb", &core.Plan{Dir: "docs/pb", Prefix: "pb", Title: "Billing page",
		Packages: []core.Package{{ID: "1.1", Title: "Invoice table"}}}, []core.PackageID{"1.1"}, session("1.1", 60000, 3, u, core.VerdictDone)...)
	body := f.page(t, "/compare?a="+a.ID()+"&b="+b.ID(), `<p class="cmp-plans">These runs are of different plans, &#34;Parser rewrite&#34; and &#34;Billing page&#34;`,
		`<td class="cmp-title">Tokenizer</td>`, `<td class="cmp-title">Invoice table</td>`)
	if n := strings.Count(body, `class="cmp-plans"`); n != 1 {
		t.Errorf("%d different-plans sentences", n)
	}
}

// TestCompareLandsSayPullRequests: two lands compare pull requests, and one never started says so.
func TestCompareLandsSayPullRequests(t *testing.T) {
	t.Parallel()
	f := setup(t)
	seeded := storetest.SeedLand(t, f.st.Home(), f.clk.Now())
	f.clk.Advance(time.Hour)
	other := f.landRun(t, 3, 9)
	body := f.page(t, "/compare?a="+seeded+"&b="+other.ID(), "Pull requests in both runs", "Pull requests merged",
		"Pull requests not merged", "never started", `title="skipped: the land did not touch this pull request"`)
	if strings.Contains(body, "Packages in both runs") || strings.Contains(body, "Packages done") {
		t.Error("a compare of two lands speaks of packages")
	}
}

// TestReportParts: a report cut at its headings keeps its lines and the text before the first heading.
func TestReportParts(t *testing.T) {
	t.Parallel()
	got := reportParts("intro\n\n# A\nline 1\n  line 2\n#not a heading\n## B\n\n### C\nx\n")
	want := []ReportPart{{Text: "intro"}, {Heading: "A", Level: 1, Text: "line 1\n  line 2\n#not a heading"},
		{Heading: "B", Level: 2}, {Heading: "C", Level: 3, Text: "x"}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("part %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	keys := []string{}
	for _, k := range []int64{999, 99_999, 100_000, 29_416_890, 1_500_000_000} {
		keys = append(keys, shortInt(k))
	}
	sort.Strings(keys)
	if strings.Join(keys, " ") != "1.5B 100.0K 29.4M 99,999 999" {
		t.Errorf("short counts %v", keys)
	}
}
