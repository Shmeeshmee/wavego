package web

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// The cards and charts of v2.6: the grey "new in this range" pill, large numbers written short, the two charts
// that drew nothing, the head first in every chart card, and long labels clipped in the middle.

// TestOverviewCardNewPill: a card with no value in the period before has the grey new pill, without an arrow
// and neither better nor worse; a card with both values keeps its red or green.
func TestOverviewCardNewPill(t *testing.T) {
	q := sampleQuery()
	q.ov.Previous.Runs = 0
	q.ov.Previous.MergedPRs, q.ov.Previous.CostPerMergedPR = 0, 0
	q.ov.Previous.PackagesDone, q.ov.Previous.PackagesNotDone = 0, 0
	s := ovServer(t, q)
	body := getOK(t, s, "/overview")
	for _, id := range []string{"card-runs", "card-per_pr", "card-failure"} {
		b := block(t, body, id)
		if !strings.Contains(b, `<div class="card-pill card-delta new" aria-hidden="true">new in this range</div>`) {
			t.Errorf("%s lacks the grey new pill: %s", id, b)
		}
		for _, w := range []string{"▲", "▼", " good", " bad", "none in the period before", "better", "worse"} {
			if strings.Contains(b, w) {
				t.Errorf("%s shows %q: %s", id, w, b)
			}
		}
	}
	if b := block(t, body, "card-cost"); !strings.Contains(b, `class="card-pill card-delta down good"`) || !strings.Contains(b, "▼ -25% better") {
		t.Errorf("a card with both values lost its colour: %s", b)
	}
	if b := block(t, body, "card-queue"); !strings.Contains(b, `class="card-pill card-delta up bad"`) {
		t.Errorf("a card with both values lost its colour: %s", b)
	}
	j := apiOK(t, s, "/api/overview")
	if c := j.Cards[0]; c.Delta != "new in this range" || c.Trend != "new" {
		t.Errorf("runs card %+v", c)
	}
	// nothing now and nothing before: the same, not new
	if d, tr := relDelta(0, 0); tr != "same" || d != "the same as the period before" {
		t.Errorf("relDelta(0, 0) = %q %q", d, tr)
	}
	if !regexp.MustCompile(`(?m)^\.ov-cards \.card-pill\.new \{ color: var\(--muted\); background: var\(--muted-bg\); \}`).MatchString(readStatic(t, "overview.css")) {
		t.Error("overview.css lacks the grey .ov-cards .card-pill.new")
	}
}

// TestOverviewShortNumbers: a large count on a card is short, with the exact figure as its title.
func TestOverviewShortNumbers(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 12: "12", 10000: "10,000", 99999: "99,999", 100000: "100K", 123456: "123.5K",
		999960: "1M", 1500000: "1.5M", 994549745: "994.5M", 1234567890: "1.2B", -2500000: "-2.5M"} {
		if got := fmtShort(n); got != want {
			t.Errorf("fmtShort(%d) = %q, want %q", n, got, want)
		}
	}
	q := sampleQuery()
	q.ov.Cards.Tokens = core.Usage{Input: 994549745}
	s := ovServer(t, q)
	b := block(t, getOK(t, s, "/overview"), "card-tokens")
	if !strings.Contains(b, `<div class="card-value" title="994,549,745">994.5M</div>`) {
		t.Errorf("tokens card: %s", b)
	}
	if !strings.Contains(b, "994,549,745 in") {
		t.Errorf("the details lost the exact figures: %s", b)
	}
	j := apiOK(t, s, "/api/overview")
	if c := j.Cards[4]; c.ID != "tokens" || c.Value != "994.5M" || c.Exact != "994,549,745" {
		t.Errorf("tokens card %+v", c)
	}
	if c := j.Cards[0]; c.Value != "12" || c.Exact != "" {
		t.Errorf("a small count got shortened: %+v", c)
	}
}

// TestOverviewChartCardHeadFirst: every chart card, on the page and in the Insights, starts with its head: the
// card's title with the controls of its one chart, or the title alone over charts that each have their own.
func TestOverviewChartCardHeadFirst(t *testing.T) {
	body := getOK(t, insServer(t, sampleInsQuery()), "/overview")
	re := regexp.MustCompile(`<div class="panel (?:chart|ins)-panel chart-card" id="panel-([^"]+)">\s*(<div class="ov-chart" id="chart-[^"]+">\s*)?<div class="chart-head card-head"><h[23]>([^<]+)</h[23]>`)
	heads := map[string]string{}
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		heads[m[1]] = html.UnescapeString(m[3])
	}
	if n := strings.Count(body, `chart-card" id="panel-`); n != len(heads) || n != 15 {
		t.Fatalf("%d chart cards, %d start with their head: %v", n, len(heads), heads)
	}
	for id, title := range map[string]string{"tools": "Time by tool, checks apart", "expensive": "The most expensive packages",
		"checks": "Checks", "cost": "Cost over time, by project", "accuracy": "Forecast against actual", "causes": "Why packages stop"} {
		if heads[id] != title {
			t.Errorf("panel %s heads with %q, want %q", id, heads[id], title)
		}
	}
	// the head of a chart alone in its card holds its controls; the panel's title is written once
	tools := block(t, body, "chart-tools")
	if h := tools[:strings.Index(tools, `<div class="chart">`)]; !strings.Contains(h, `data-param="top_tools"`) {
		t.Errorf("the tools card's head lacks its controls: %s", h)
	}
	if n := strings.Count(body, "Time by tool, checks apart</h2>"); n != 1 {
		t.Errorf("the tools title is written %d times", n)
	}
	css := readStatic(t, "overview.css")
	if r := ovRule(t, css, ".ov-charts .chart-card"); !strings.Contains(r, "flex-direction: column") || !strings.Contains(r, "justify-content: flex-start") {
		t.Errorf("a chart card is not a column from the top: %s", r)
	}
	if strings.Contains(css, "display: contents") || strings.Contains(css, ":only-of-type") {
		t.Error("overview.css still lays a lone chart's head out among the card's own lines")
	}
}

// nodeOverview runs script with node, overview.js's path as its first argument and the extra ones after it,
// and decodes what it prints.
func nodeOverview(t *testing.T, script string, args ...string) map[string]any {
	t.Helper()
	path, err := filepath.Abs("static/overview.js")
	if err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", append([]string{"-e", script, path}, args...)...)
	if err != nil {
		t.Fatalf("node: %v %s", err, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	return got
}

// fakeCanvas is the JavaScript of a canvas in its chart room, enough for drawOne.
const fakeCanvas = `
function room() {
  const box = {kids: [], offsetWidth: 400, ownerDocument: {createElement: (n) => ({tag: n, textContent: ''})},
    appendChild(k) { this.kids.push(k); k.parentNode = this; }, removeChild(k) { this.kids = this.kids.filter((x) => x !== k); },
    querySelector(s) { return this.kids.find((k) => s === 'p.ov-chart-msg' && k.className === 'empty ov-chart-msg') || null; }};
  const cv = {hidden: false, parentNode: box};
  return cv;
}
function msg(cv) { const p = cv.parentNode.kids[0]; return p ? p.textContent : ''; }
`

// TestOverviewToolsAndExpensiveDraw: both charts that drew nothing have data in the seeded /api/overview and,
// with node, the configuration the script builds for them has datasets and is drawn; with no data each shows
// its sentence, and a chart the library cannot draw says so and logs why.
func TestOverviewToolsAndExpensiveDraw(t *testing.T) {
	j := apiOK(t, ovServer(t, sampleQuery()), "/api/overview")
	var two []*ovChart
	for _, c := range j.Charts {
		if c.ID == "tools" || c.ID == "expensive" {
			if c.Empty != "" || len(c.Labels) == 0 || !hasData(c) {
				t.Fatalf("chart %s has no data: %+v", c.ID, c)
			}
			two = append(two, c)
		}
	}
	if len(two) != 2 {
		t.Fatalf("%d of the two charts in /api/overview", len(two))
	}
	f := filepath.Join(t.TempDir(), "charts.json")
	b, _ := json.Marshal(two)
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	script := `
const o = require(process.argv[1]);
const charts = JSON.parse(require('fs').readFileSync(process.argv[2], 'utf8'));
` + fakeCanvas + `
const out = {}, logs = [];
const log = (m) => logs.push(m);
const drawn = (cv, cfg) => ({chartArea: {left: 120, right: 380, top: 30, bottom: 340}, cfg: cfg});
for (const c of charts) {
  const cfg = o.config(c);
  const cv = room();
  const r = o.drawOne(cv, c, null, drawn, log);
  out[c.id] = {sets: cfg.data.datasets.length, points: cfg.data.datasets.reduce((n, d) => n + d.data.filter((v) => v > 0).length, 0),
    labels: cfg.data.labels.length, state: r.state, hidden: cv.hidden, msg: msg(cv)};
  const none = Object.assign({}, c, {labels: [], series: [], empty: c.id === 'tools' ? 'No tool call was recorded in this range.' : 'No package ended in this range.'});
  const ecv = room();
  out[c.id + '_empty'] = {state: o.drawOne(ecv, none, null, drawn, log).state, msg: msg(ecv), hidden: ecv.hidden};
  const fcv = room();
  out[c.id + '_failed'] = {state: o.drawOne(fcv, c, null, () => { throw new Error('no context'); }, log).state, msg: msg(fcv)};
  const ncv = room();
  out[c.id + '_noroom'] = o.drawOne(ncv, c, null, () => ({chartArea: {left: 400, right: 380, top: 30, bottom: 340}, destroy() {}}), log).state;
  // drawn again after a failure, the chart takes its room back
  out[c.id + '_again'] = {state: o.drawOne(fcv, c, null, drawn, log).state, hidden: fcv.hidden, msg: msg(fcv)};
}
out.logs = logs;
console.log(JSON.stringify(out));`
	got := nodeOverview(t, script, f)
	for _, id := range []string{"tools", "expensive"} {
		d := got[id].(map[string]any)
		if d["sets"].(float64) < 1 || d["points"].(float64) < 1 || d["labels"].(float64) < 2 || d["state"] != "drawn" || d["hidden"] != false || d["msg"] != "" {
			t.Errorf("%s: %v", id, d)
		}
		e := got[id+"_empty"].(map[string]any)
		if e["state"] != "empty" || e["hidden"] != true || !strings.HasPrefix(e["msg"].(string), "No ") {
			t.Errorf("%s with no data: %v", id, e)
		}
		fl := got[id+"_failed"].(map[string]any)
		if fl["state"] != "failed" || fl["msg"] != "This chart could not be drawn" {
			t.Errorf("%s failing: %v", id, fl)
		}
		if got[id+"_noroom"] != "failed" {
			t.Errorf("%s with no room: %v", id, got[id+"_noroom"])
		}
		if a := got[id+"_again"].(map[string]any); a["state"] != "drawn" || a["hidden"] != false || a["msg"] != "" {
			t.Errorf("%s drawn again: %v", id, a)
		}
	}
	logs := got["logs"].([]any)
	if len(logs) != 4 || !strings.Contains(logs[0].(string), "could not be drawn: no context") || !strings.Contains(logs[1].(string), "no room") {
		t.Errorf("the console got %v", logs)
	}
	js := readStatic(t, "overview.js")
	for _, w := range []string{"This chart could not be drawn", "console.error", "drawOne(cv, c, shared, makeChart, log"} {
		if !strings.Contains(js, w) {
			t.Errorf("overview.js lacks %q", w)
		}
	}
}

// TestOverviewLongLabels: a 70-character check name is shown on the chart as its first and last characters
// around … at 40, whole in the tooltip and in the table.
func TestOverviewLongLabels(t *testing.T) {
	long := "/tmp/store-e2e.lock env E2E_INSTANCE=9 make e2e-mobile e2e-screens-x90" // 70 characters
	if len(long) != 70 {
		t.Fatalf("the name has %d characters", len(long))
	}
	q := sampleQuery()
	q.ov.ChecksSlow[0].Name = long
	q.ov.ChecksFailing[0].Name = long
	s := ovServer(t, q)
	body := getOK(t, s, "/overview")
	for _, id := range []string{"chart-checks_slow", "chart-checks_failing"} {
		if b := block(t, body, id); !strings.Contains(b, "<td>"+long+"</td>") {
			t.Errorf("%s's table lacks the whole name", id)
		}
	}
	var slow *ovChart
	for _, c := range apiOK(t, s, "/api/overview").Charts {
		if c.ID == "checks_slow" {
			slow = c
		}
	}
	f := filepath.Join(t.TempDir(), "chart.json")
	b, _ := json.Marshal(slow)
	if err := os.WriteFile(f, b, 0o644); err != nil {
		t.Fatal(err)
	}
	script := `
const o = require(process.argv[1]);
const c = JSON.parse(require('fs').readFileSync(process.argv[2], 'utf8'));
const cfg = o.config(c);
const tick = cfg.options.scales.y.ticks.callback(0);
const line = o.config({kind: 'bar', unit: 'count', labels: [c.labels[0]], series: [{name: 's', data: [1]}]});
console.log(JSON.stringify({tick: tick, len: Array.from(tick).length, short: o.clip('make test'), exact40: o.clip('x'.repeat(40)),
  xtick: line.options.scales.x.ticks.callback(0),
  title: cfg.options.plugins.tooltip.callbacks.title([{dataIndex: 0}]), label: c.labels[0]}));`
	got := nodeOverview(t, script, f)
	want := long[:20] + "…" + long[51:]
	if got["tick"] != want || got["len"] != 40.0 || got["xtick"] != want {
		t.Errorf("tick %q (%v characters), want %q", got["tick"], got["len"], want)
	}
	if got["title"] != long || got["label"] != long {
		t.Errorf("tooltip %q, label %q", got["title"], got["label"])
	}
	if got["short"] != "make test" || got["exact40"] != strings.Repeat("x", 40) {
		t.Errorf("a short label changed: %v", got)
	}
}
