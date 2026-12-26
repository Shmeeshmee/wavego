package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// fakeTLQuery answers Timeline and Forecast from fixed data; the rest is the real store's.
type fakeTLQuery struct {
	core.Query
	tl        core.Timeline
	fc        core.Forecast
	fcErr     error
	forecasts int
}

func (q *fakeTLQuery) Timeline(run string) (core.Timeline, error) {
	tl := q.tl
	tl.Run = run
	return tl, nil
}

func (q *fakeTLQuery) Forecast(run string) (core.Forecast, error) {
	q.forecasts++
	return q.fc, q.fcErr
}

type tlStore struct {
	core.Store
	q *fakeTLQuery
}

func (s tlStore) Query() core.Query { return s.q }

var tlStart = time.Date(2026, 12, 5, 9, 0, 0, 0, time.Local)

func tlAt(m int) time.Time { return tlStart.Add(time.Duration(m) * time.Minute) }

// sampleTimeline is an active run of 100 minutes: two packages in batch 1 (one resumed, one with a failed
// check and a rate-limit pause), the integration of batch 1, and a package of batch 2 that was queued and runs.
func sampleTimeline() core.Timeline {
	return core.Timeline{
		Start: tlStart, End: tlAt(100), Active: true,
		Wall: 100 * time.Minute, Sessions: 250 * time.Minute, MaxAtOnce: 3,
		Rows: []core.TimelineRow{
			{Pkg: "1.1", Batch: 1, Kind: core.RowPackage, Verdict: "done", Spans: []core.Span{
				{State: core.SpanQueued, Start: tlAt(0), End: tlAt(5), OK: true},
				{State: core.SpanRunning, Start: tlAt(5), End: tlAt(30), Label: "1", OK: true},
				{State: core.SpanRunning, Start: tlAt(32), End: tlAt(50), Label: "2", OK: true},
				{State: core.SpanChecking, Start: tlAt(40), End: tlAt(45), Label: "make check", OK: true},
			}},
			{Pkg: "1.2", Batch: 1, Kind: core.RowPackage, Verdict: "done", Spans: []core.Span{
				{State: core.SpanRunning, Start: tlAt(0), End: tlAt(60), OK: true},
				{State: core.SpanChecking, Start: tlAt(20), End: tlAt(25), Label: "go test", OK: false},
				{State: core.SpanPaused, Start: tlAt(30), End: tlAt(35), OK: true},
			}},
			{Pkg: "batch-1", Batch: 1, Kind: core.RowIntegration, Verdict: "integrated", Spans: []core.Span{
				{State: core.SpanRunning, Start: tlAt(60), End: tlAt(80), OK: true},
			}},
			{Pkg: "2.1", Batch: 2, Kind: core.RowPackage, Spans: []core.Span{
				{State: core.SpanQueued, Start: tlAt(80), End: tlAt(90), OK: true},
				{State: core.SpanRunning, Start: tlAt(90), End: tlAt(100), OK: true},
			}},
		},
		Missing: []string{"the waits for a check slot were not recorded before v1.6"},
	}
}

func sampleForecast() core.Forecast {
	return core.Forecast{Basis: 12, Remaining: 2,
		Finish: tlAt(150), FinishLow: tlAt(130), FinishHigh: tlAt(190),
		Cost: 12.5, CostLow: 10.25, CostHigh: 16}
}

func tlServer(t *testing.T, q *fakeTLQuery) (*httptest.Server, []string) {
	t.Helper()
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: tlStore{Store: st, q: q}, Token: testToken, Clock: core.NewFakeClock(tlAt(100))})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv, ids
}

func tlGet(t *testing.T, srv *httptest.Server, path string) (int, string, string) {
	t.Helper()
	f := &fixture{srv: srv}
	return f.get(t, path)
}

func tlFragment(t *testing.T, q *fakeTLQuery) (string, string) {
	t.Helper()
	srv, ids := tlServer(t, q)
	code, ct, body := tlGet(t, srv, "/runs/"+ids[0]+"/timeline")
	if code != http.StatusOK || !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("GET timeline: %d %s\n%s", code, ct, body)
	}
	return body, ids[0]
}

// wantX is the x the test expects for minute m of a run of total minutes, in per cent of the plot.
func wantX(m, total float64) float64 { return 100 * m / total }

func f1(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }

var rectRe = regexp.MustCompile(`<rect class="([^"]+)" x="([^"]+)%" y="[^"]+" width="([^"]+)%" height="[^"]+"><title>([^<]*)</title></rect>`)

// TestTimelineRowsAndBars: a row per package and integration in batch order, a bar per span with its state
// class, positions and widths that follow from the times, a failed check in the failed class, and titles.
func TestTimelineRowsAndBars(t *testing.T) {
	t.Parallel()
	q := &fakeTLQuery{tl: sampleTimeline(), fc: sampleForecast()}
	body, id := tlFragment(t, q)

	// rows in batch order, packages linked to their pages, the integration not
	labels := regexp.MustCompile(`<li class="row-label[^"]*" title="[^"]*">(?:<a href="[^"]*">)?([^<]+)`).FindAllStringSubmatch(body, -1)
	var got []string
	for _, l := range labels {
		got = append(got, l[1])
	}
	if strings.Join(got, "|") != "1.1|1.2|integration 1|2.1" {
		t.Fatalf("rows %q", got)
	}
	for _, p := range []string{"1.1", "1.2", "2.1"} {
		if !strings.Contains(body, `<a href="/runs/`+id+`/`+p+`">`) {
			t.Errorf("row %s does not link to its page", p)
		}
	}
	if strings.Contains(body, `/runs/`+id+`/batch-1"`) {
		t.Error("the integration row links to a package page")
	}
	if !strings.Contains(body, "<title>package 1.2 in batch 1: done</title>") ||
		!strings.Contains(body, "<title>integration of batch 1: integrated</title>") ||
		!strings.Contains(body, "<title>package 2.1 in batch 2: not ended yet</title>") {
		t.Error("a row's title does not name it and its verdict")
	}

	// bars: one per span, in the order of the rows and spans
	rects := rectRe.FindAllStringSubmatch(body, -1)
	var spans []core.Span
	for _, r := range sampleTimeline().Rows { // the checks of a row last, over the running bar
		for _, check := range []bool{false, true} {
			for _, sp := range r.Spans {
				if (sp.State == core.SpanChecking) == check {
					spans = append(spans, sp)
				}
			}
		}
	}
	if len(rects) != len(spans) {
		t.Fatalf("%d bars for %d spans:\n%s", len(rects), len(spans), body)
	}
	for i, sp := range spans {
		r := rects[i]
		class := "bar bar-" + sp.State
		if sp.State == core.SpanChecking && !sp.OK {
			class += " bar-failed"
		}
		if r[1] != class {
			t.Errorf("bar %d: class %q, want %q", i, r[1], class)
		}
		m0, m1 := sp.Start.Sub(tlStart).Minutes(), sp.End.Sub(tlStart).Minutes()
		if x := f1(wantX(m0, 100)); r[2] != x {
			t.Errorf("bar %d: x %s, want %s", i, r[2], x)
		}
		if w := f1(100 * (m1 - m0) / 100); r[3] != w {
			t.Errorf("bar %d: width %s, want %s", i, r[3], w)
		}
		title := r[4]
		if !strings.Contains(title, sp.State) || !strings.Contains(title, "started "+fmtTime(sp.Start)) ||
			!strings.Contains(title, "lasted "+fmtDur(sp.End.Sub(sp.Start))) {
			t.Errorf("bar %d: title %q lacks state, start or duration", i, title)
		}
	}
	if !strings.Contains(body, "<title>checking go test, failed, started "+fmtTime(tlAt(20))+", lasted 5m0s</title>") {
		t.Error("the failed check's title does not give its name and result")
	}
	if !strings.Contains(body, "<title>checking make check, passed, started") {
		t.Error("the passed check's title does not give its name and result")
	}
	if !strings.Contains(body, "<title>running, session 2, started") {
		t.Error("a resumed session's bar does not say its number")
	}
	if !strings.Contains(body, "<title>paused for the rate limit, started") {
		t.Error("the pause has no title in words")
	}
	if strings.Count(body, `class="bar bar-checking bar-failed"`) != 1 {
		t.Error("the failed check is not in the failed class")
	}
	css := string(mustStatic(t, "timeline.css"))
	if !regexp.MustCompile(`\.bar-checking\.bar-failed[^{]*\{[^}]*fill: var\(--failed\)`).MatchString(css) {
		t.Error("timeline.css does not draw a failed check in the failed colour")
	}
}

func mustStatic(t *testing.T, name string) []byte {
	t.Helper()
	b, err := staticFS.ReadFile("static/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestTimelineAxisAndSVG: the SVG has no viewBox, so it does not scale its text with the page: it is as
// wide as the section and as high as its rows in pixels. It has a text alternative and an axis with time ticks.
func TestTimelineAxisAndSVG(t *testing.T) {
	t.Parallel()
	body, id := tlFragment(t, &fakeTLQuery{tl: sampleTimeline(), fc: sampleForecast()})
	svg := regexp.MustCompile(`<svg [^>]*>`).FindString(body)
	h := tlAxis + 4*tlRow + tlBottom
	if strings.Contains(svg, `viewBox`) || !strings.Contains(svg, `width="100%"`) || !strings.Contains(svg, `height="`+strconv.FormatFloat(h, 'f', -1, 64)+`"`) {
		t.Fatalf("the SVG is not drawn in pixels: %s", svg)
	}
	if !strings.Contains(svg, `role="img"`) || !strings.Contains(svg, `aria-labelledby="timeline-title timeline-desc"`) ||
		!strings.Contains(body, `<title id="timeline-title">Timeline of run `+id+`</title>`) ||
		!regexp.MustCompile(`<desc id="timeline-desc">Timeline of run [^<]+ 4 rows [^<]+</desc>`).MatchString(body) {
		t.Fatalf("the SVG has no text alternative:\n%s", body)
	}
	if !regexp.MustCompile(`\.timeline-svg \{[^}]*width: 100%`).Match(mustStatic(t, "timeline.css")) {
		t.Error("timeline.css does not give the SVG the section's width")
	}
	// 100 minutes: a tick every 15 minutes, 0 to 90, labelled with the clock
	ticks := regexp.MustCompile(`<text class="tick-label" x="([^"]+)%" y="14" text-anchor="[a-z]+">([^<]+)</text>`).FindAllStringSubmatch(body, -1)
	if len(ticks) != 7 {
		t.Fatalf("%d ticks, want 7", len(ticks))
	}
	for i, tk := range ticks {
		m := float64(15 * i)
		if tk[1] != f1(wantX(m, 100)) || tk[2] != tlAt(15*i).Format("15:04") {
			t.Errorf("tick %d: %v, want x %s at %s", i, tk[1:], f1(wantX(m, 100)), tlAt(15*i).Format("15:04"))
		}
	}
}

// TestTimelineSummaryAndForecast: the summary line and, for an active run, the forecast with its range.
func TestTimelineSummaryAndForecast(t *testing.T) {
	t.Parallel()
	q := &fakeTLQuery{tl: sampleTimeline(), fc: sampleForecast()}
	body, _ := tlFragment(t, q)
	for _, w := range []string{"Wall time 1h40m0s", "session time 4h10m0s", "speed-up 2.5×", "at most 3 sessions at once",
		`<dd class="forecast-finish">` + tlAt(150).Format("2006-01-02 15:04") + ` <span class="forecast-range">(between ` +
			tlAt(130).Format("2006-01-02 15:04") + ` and ` + tlAt(190).Format("2006-01-02 15:04") + `)</span>`,
		`<dd class="forecast-cost">$12.50 <span class="forecast-range">(between $10.25 and $16.00)</span>`,
		"2 packages and integrations left, forecast from 12 past packages of the same project."} {
		if !strings.Contains(body, w) {
			t.Errorf("no %q in the fragment", w)
		}
	}
	// the missing parts, in words
	if !strings.Contains(body, "<li>the waits for a check slot were not recorded before v1.6</li>") {
		t.Error("Missing is not shown")
	}
}

// TestTimelineForecastReason: an active run with no forecast says why.
func TestTimelineForecastReason(t *testing.T) {
	t.Parallel()
	q := &fakeTLQuery{tl: sampleTimeline(), fc: core.Forecast{Reason: "fewer than 3 ended packages of this project in the last 90 days"}}
	body, _ := tlFragment(t, q)
	if !strings.Contains(body, `<p class="forecast-none">No forecast: Fewer than 3 ended packages of this project in the last 90 days.</p>`) {
		t.Fatalf("no reason:\n%s", body)
	}
	if strings.Contains(body, "forecast-finish") {
		t.Error("a forecast with a reason shows values")
	}
	q = &fakeTLQuery{tl: sampleTimeline(), fcErr: errors.New("history unreadable")}
	body, _ = tlFragment(t, q)
	if !strings.Contains(body, "No forecast: The forecast of run") || !strings.Contains(body, "<svg") {
		t.Errorf("a failed forecast does not leave the timeline with a sentence:\n%s", body)
	}
}

// TestTimelineEndedRun: an ended run shows no forecast block.
func TestTimelineEndedRun(t *testing.T) {
	t.Parallel()
	tl := sampleTimeline()
	tl.Active = false
	q := &fakeTLQuery{tl: tl, fc: sampleForecast()}
	body, _ := tlFragment(t, q)
	if strings.Contains(body, `class="forecast`) || strings.Contains(body, "Forecast") {
		t.Fatalf("an ended run shows a forecast:\n%s", body)
	}
	if q.forecasts != 0 {
		t.Error("the fragment of an ended run asked for its forecast")
	}
	if !strings.Contains(body, "ended: 4 rows") {
		t.Error("the text alternative does not say the run ended")
	}
}

// TestTimelineEmptyRun: a run with no row yet says so in a sentence and draws no SVG.
func TestTimelineEmptyRun(t *testing.T) {
	t.Parallel()
	body, _ := tlFragment(t, &fakeTLQuery{tl: core.Timeline{Start: tlStart, End: tlStart, Active: true}, fc: sampleForecast()})
	if strings.Contains(body, "<svg") || !strings.Contains(body, `<p class="empty">No package of this run has been queued yet;`) {
		t.Fatalf("empty run:\n%s", body)
	}
	if strings.Contains(body, "speed-up") {
		t.Error("a run with no wall time shows a speed-up")
	}
}

// TestTimelineFragmentIsBare: the fragment has no script and no layout.
func TestTimelineFragmentIsBare(t *testing.T) {
	t.Parallel()
	body, _ := tlFragment(t, &fakeTLQuery{tl: sampleTimeline(), fc: sampleForecast()})
	for _, no := range []string{"<script", "<html", "<head", "<body", "<nav", "<!DOCTYPE", "<!doctype"} {
		if strings.Contains(body, no) {
			t.Errorf("the fragment has %q", no)
		}
	}
	if regexp.MustCompile(`\son[a-z]+=`).MatchString(body) {
		t.Error("the fragment has an event handler attribute")
	}
	if strings.Contains(body, "<link") {
		t.Error("the fragment loads a stylesheet; the run page's head does")
	}
}

// TestTimelineUnknownRun: an unknown run answers 404 on both routes.
func TestTimelineUnknownRun(t *testing.T) {
	t.Parallel()
	srv, _ := tlServer(t, &fakeTLQuery{tl: sampleTimeline()})
	code, _, body := tlGet(t, srv, "/runs/no-such-run/timeline")
	if code != http.StatusNotFound || !strings.Contains(body, `<p class="empty">No run no-such-run`) {
		t.Errorf("fragment: %d %s", code, body)
	}
	code, ct, body := tlGet(t, srv, "/api/runs/no-such-run/timeline")
	if code != http.StatusNotFound || ct != "application/json" || !strings.Contains(body, `"error"`) {
		t.Errorf("api: %d %s %s", code, ct, body)
	}
}

// TestTimelineAPI: the JSON route answers {"timeline": Timeline, "forecast": Forecast}.
func TestTimelineAPI(t *testing.T) {
	t.Parallel()
	srv, ids := tlServer(t, &fakeTLQuery{tl: sampleTimeline(), fc: sampleForecast()})
	code, ct, body := tlGet(t, srv, "/api/runs/"+ids[0]+"/timeline")
	if code != http.StatusOK || ct != "application/json" {
		t.Fatalf("%d %s %s", code, ct, body)
	}
	var got struct {
		Timeline core.Timeline `json:"timeline"`
		Forecast core.Forecast `json:"forecast"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got.Timeline.Run != ids[0] || len(got.Timeline.Rows) != 4 || got.Timeline.MaxAtOnce != 3 ||
		got.Forecast.Basis != 12 || got.Forecast.Cost != 12.5 || !got.Forecast.Finish.Equal(tlAt(150)) {
		t.Fatalf("%+v", got)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &m); err != nil || len(m) != 2 {
		t.Fatalf("keys: %v %v", m, err)
	}
}

// TestTimelineScript: the script only loads the fragment into the section and reloads it on refresh.
func TestTimelineScript(t *testing.T) {
	t.Parallel()
	js := string(mustStatic(t, "timeline.js"))
	for _, w := range []string{`getElementById("timeline")`, `"/timeline"`, "wavego.onRefresh", "fetch("} {
		if !strings.Contains(js, w) {
			t.Errorf("timeline.js has no %q", w)
		}
	}
	for _, no := range []string{"createElementNS", "<svg", "chart"} {
		if strings.Contains(js, no) {
			t.Errorf("timeline.js draws something itself (%q)", no)
		}
	}
}
