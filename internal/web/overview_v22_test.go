package web

import (
	"encoding/json"
	"html"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// ovRule is the body of the first rule of css whose selector is exactly sel.
func ovRule(t *testing.T, css, sel string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(sel) + ` \{([^}]*)\}`).FindStringSubmatch(css)
	if m == nil {
		t.Fatalf("no rule %q", sel)
	}
	return m[1]
}

// TestOverviewCardsLook shows the cards: at least 180 px each and five to a row at most, every row filled, the value
// large, the change as a pill with its direction and word, and the details in the card's title.
func TestOverviewCardsLook(t *testing.T) {
	body := getOK(t, ovServer(t, sampleQuery()), "/overview")
	if !strings.Contains(body, `<div class="grid-cards ov-cards">`) {
		t.Fatal("the cards are not in the cards grid")
	}
	css := readStatic(t, "overview.css")
	if r := ovRule(t, css, ".ov-cards > .card"); !strings.Contains(r, "flex: 1 1 max(180px, calc((100% - 4 * var(--space-4)) / 5 - 1px))") {
		t.Errorf("the width of a card: %s", r)
	}
	if r := ovRule(t, css, ".ov-cards .card-value"); !strings.Contains(r, "var(--text-xl)") {
		t.Errorf("card value: %s", r)
	}
	for _, sel := range []string{".ov-cards .card-pill.bad", ".ov-cards .card-pill.good", ".ov-cards .card-pill.flat"} {
		ovRule(t, css, sel)
	}
	for id, want := range map[string][]string{
		// more or less, not better or worse: grey, with the arrow (v2.28)
		"card-runs": {`class="card-pill card-delta up flat"`, ">▲ +50%<"},
		"card-cost": {`class="card-pill card-delta down flat"`, ">▼ -25%<"},
		// the queue wait grows: worse, red
		"card-queue": {`class="card-pill card-delta up bad"`, ">▲ +50% worse<"},
		// no direction: grey, no arrow
		"card-packages": {`class="card-pill card-delta same flat"`, ">the same as the period before<",
			`title="3 not finished; the same as the period before"`},
		// the details in the title instead of lines of text
		"card-tokens": {`title="1,000 in, 2,000 out, 3,000 cache read, 4,000 cache write; `},
	} {
		b := html.UnescapeString(block(t, body, id))
		for _, w := range want {
			if !strings.Contains(b, w) {
				t.Errorf("%s lacks %q in %s", id, w, b)
			}
		}
		if strings.Contains(b, `class="meta"`) {
			t.Errorf("%s still writes its details as a line of text", id)
		}
	}
}

// TestOverviewChartGrid shows the charts in the grid of three media steps: one, two from 900 px, three from
// 1400 px, each in a card 360 px tall for the chart.
func TestOverviewChartGrid(t *testing.T) {
	body := getOK(t, ovServer(t, sampleQuery()), "/overview")
	if !strings.Contains(body, `<div class="grid-charts ov-charts">`) || !strings.Contains(body, `class="panel chart-panel chart-card" id="panel-cost"`) {
		t.Fatal("the charts are not cards of the chart grid")
	}
	style := readStatic(t, "style.css")
	for _, w := range []string{
		".grid-charts { display: grid; gap: var(--space-4); grid-template-columns: 1fr;",
		"@media (min-width: 900px) { .grid-charts { grid-template-columns: repeat(2, minmax(0, 1fr)); } }",
		"@media (min-width: 1400px) { .grid-charts { grid-template-columns: repeat(3, minmax(0, 1fr)); } }",
	} {
		if !strings.Contains(style, w) {
			t.Errorf("style.css lacks %q", w)
		}
	}
	if r := ovRule(t, readStatic(t, "overview.css"), ".ov-main .chart"); !strings.Contains(r, "height: 360px") {
		t.Errorf("chart height: %s", r)
	}
}

// TestOverviewChartHead shows each chart card's head: "Chart | Table" (shown by the script), and "Top 5 | 10 |
// 25" as a segmented control of links that the script turns into address rewrites.
func TestOverviewChartHead(t *testing.T) {
	body := getOK(t, ovServer(t, sampleQuery()), "/overview?top_cost=5")
	for _, id := range []string{"cost", "packages", "tokens", "tools", "checks_slow", "expensive", "outcomes"} {
		b := block(t, body, "chart-"+id)
		view := `<div class="seg ov-view" role="group" aria-label="Show `
		if !strings.Contains(b, view) || !strings.Contains(b, `data-ov-view="`+id+`" hidden>`) ||
			!strings.Contains(b, `<button type="button" data-value="chart" aria-pressed="true">Chart</button>`) ||
			!strings.Contains(b, `<button type="button" data-value="table" aria-pressed="false">Table</button>`) {
			t.Errorf("%s lacks Chart | Table: %s", id, b)
		}
		if !strings.Contains(b, `<details id="table-`+id+`" class="ov-table"`) || !strings.Contains(b, `<div class="ov-table-wrap">`) ||
			!strings.Contains(b, `<table class="table data-table">`) {
			t.Errorf("%s lacks its table view", id)
		}
	}
	b := block(t, body, "chart-cost")
	if !strings.Contains(b, `<nav class="seg ov-top" aria-labelledby="top-label-cost" data-param="top_cost">`) ||
		!strings.Contains(b, `data-value="5" aria-label="top 5" aria-current="true">5</a>`) {
		t.Fatalf("top control: %s", b)
	}
	for _, n := range []string{"5", "10", "25"} {
		if u := linkWith(t, b, n); u.Query().Get("top_cost") != n {
			t.Errorf("top %s links to %s", n, u)
		}
	}
	if b := block(t, body, "chart-expensive"); !strings.Contains(b, `<nav class="seg ov-by" aria-label="Rank `) {
		t.Errorf("rank control: %s", b)
	}
	// the hidden control stays hidden in spite of .seg's display
	if r := ovRule(t, readStatic(t, "overview.css"), ".ov-view[hidden]"); !strings.Contains(r, "display: none") {
		t.Error(r)
	}
	js := readStatic(t, "overview.js")
	for _, w := range []string{"data-ov-view", "u.seg(g, pick)", "pickTop(u, param, v)", "ui.setQuery(p)", "g.hidden = false"} {
		if !strings.Contains(js, w) {
			t.Errorf("overview.js lacks %q", w)
		}
	}
}

// TestOverviewEmptyChartKeepsSize shows an empty chart keeps the room of the chart and says why, centred.
func TestOverviewEmptyChartKeepsSize(t *testing.T) {
	body := getOK(t, ovServer(t, &fakeOvQuery{ov: core.Overview{Bucket: "day"}}), "/overview")
	b := block(t, body, "chart-cost")
	if !strings.Contains(b, `<div class="chart chart-empty"><p class="empty">No run cost anything in this range.</p></div>`) {
		t.Fatal(b)
	}
	if strings.Contains(b, "data-ov-view") {
		t.Error("an empty chart offers a table")
	}
	r := ovRule(t, readStatic(t, "overview.css"), ".ov-main .chart-empty")
	for _, w := range []string{"display: flex", "align-items: center", "justify-content: center"} {
		if !strings.Contains(r, w) {
			t.Errorf("empty chart lacks %q", w)
		}
	}
}

// TestOverviewTableView shows the table view: it fills the chart's room and scrolls inside it past 12 rows; the
// runs table takes the shared style and the full width.
func TestOverviewTableView(t *testing.T) {
	css := readStatic(t, "overview.css")
	if r := ovRule(t, css, ".ov-table-wrap"); !strings.Contains(r, "max-height: calc(var(--row) * 13)") || !strings.Contains(r, "overflow: auto") {
		t.Errorf("table scroll: %s", r)
	}
	if r := ovRule(t, css, ".ov-chart.ov-js.ov-as-table .ov-table-wrap"); !strings.Contains(r, "min-height: 360px") {
		t.Errorf("table room: %s", r)
	}
	if r := ovRule(t, css, ".ov-chart.ov-js.ov-as-table .chart"); !strings.Contains(r, "display: none") {
		t.Errorf("table view: %s", r)
	}
	body := getOK(t, ovServer(t, sampleQuery()), "/overview")
	if !strings.Contains(body, `<table class="table data-table runs">`) {
		t.Error("the runs table lacks the shared style")
	}
	if r := ovRule(t, css, "#ov-runs .data-table"); !strings.Contains(r, "width: 100%") {
		t.Error(r)
	}
}

// TestOverviewChartConfigs shows, with Node, the legend at the top right of every chart, integer ticks for
// counts, short ticks under a unit title for money, time and tokens, and Top rewriting the address.
func TestOverviewChartConfigs(t *testing.T) {
	dir, err := filepath.Abs("static")
	if err != nil {
		t.Fatal(err)
	}
	script := `
const dir = process.argv[1];
const o = require(dir + '/overview.js');
const app = require(dir + '/app.js');
const legends = ['bar', 'stacked', 'line', 'hbar', 'hstacked'].map(k =>
  o.config({kind: k, unit: 'count', labels: ['a'], series: [{name: 's', data: [1]}]}).options.plugins.legend);
const themed = app.themed({type: 'bar', data: {datasets: []}, options: {}}).options.plugins.legend;
const count = o.config({kind: 'bar', unit: 'count', labels: ['a'], series: [{name: 's', data: [2]}]}).options.scales.y;
const ticks = [0, 0.25, 0.5, 0.75, 1, 1.25, 1.5, 1.75, 2].map(v => count.ticks.callback(v));
const usd = o.config({kind: 'stacked', unit: 'usd', labels: ['a'], series: [{name: 's', data: [1000000]}, {name: 't', data: [500000]}]}).options.scales.y;
const tok = o.config({kind: 'hbar', unit: 'tokens', labels: ['a'], series: [{name: 's', data: [2500000]}]}).options.scales.x;
const time = o.config({kind: 'line', unit: 'seconds', labels: ['a'], series: [{name: 's', data: [600]}]}).options.scales.y;
const hours = o.axis('seconds', 3 * 3600);
let set = null;
const addr = o.pickTop({setQuery: p => { set = p; return '/overview?top_cost=' + p.top_cost; }}, 'top_cost', '25');
globalThis.location = {href: 'http://127.0.0.1:7878/overview?q=project%3Aexample-app&top_cost=10', assign(a) { this.to = a; }};
const ui = require(dir + '/ui.js');
o.pickTop(ui, 'top_cost', '5');
console.log(JSON.stringify({legends, themed: {position: themed.position, align: themed.align}, ticks, precision: count.ticks.precision,
  countTitle: count.title || null,
  usd: {title: usd.title.text, shown: usd.title.display, tick: usd.ticks.callback(1500000), small: usd.ticks.callback(0.25)},
  tok: {title: tok.title.text, tick: tok.ticks.callback(2500000)},
  time: {title: time.title.text, tick: time.ticks.callback(180)}, hours: {title: hours.title, tick: hours.tick(5400)},
  set, addr, to: globalThis.location.to}));`
	out, err := nodetest.Run(t, "", "-e", script, dir)
	if err != nil {
		t.Fatalf("node: %v %s", err, out)
	}
	var got struct {
		Legends    []map[string]string
		Themed     map[string]string
		Ticks      []*string
		Precision  *int
		CountTitle any
		Usd        map[string]any
		Tok, Time  map[string]string
		Hours      map[string]string
		Set        map[string]string
		Addr, To   string
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	for i, l := range got.Legends {
		if l["position"] != "top" || l["align"] != "end" {
			t.Errorf("legend %d: %v", i, l)
		}
	}
	if got.Themed["position"] != "top" || got.Themed["align"] != "end" {
		t.Errorf("wavego.chart legend: %v", got.Themed)
	}
	var labels []string
	seen := map[string]bool{}
	for _, p := range got.Ticks {
		if p == nil {
			continue
		}
		if seen[*p] {
			t.Errorf("tick %q repeated", *p)
		}
		seen[*p] = true
		labels = append(labels, *p)
	}
	if strings.Join(labels, ",") != "0,1,2" || got.Precision == nil || *got.Precision != 0 {
		t.Errorf("count ticks %v precision %v", labels, got.Precision)
	}
	if got.CountTitle != nil {
		t.Errorf("count axis title %v", got.CountTitle)
	}
	if got.Usd["title"] != "US dollars" || got.Usd["shown"] != true || got.Usd["tick"] != "1.5M" || got.Usd["small"] != "0.25" {
		t.Errorf("money axis %v", got.Usd)
	}
	if got.Tok["title"] != "tokens" || got.Tok["tick"] != "2.5M" {
		t.Errorf("tokens axis %v", got.Tok)
	}
	if got.Time["title"] != "minutes" || got.Time["tick"] != "3" || got.Hours["title"] != "hours" || got.Hours["tick"] != "1.5" {
		t.Errorf("time axis %v %v", got.Time, got.Hours)
	}
	if got.Set["top_cost"] != "25" || got.Addr != "/overview?top_cost=25" {
		t.Errorf("pickTop %v %s", got.Set, got.Addr)
	}
	if got.To != "/overview?q=project%3Aexample-app&top_cost=5" {
		t.Errorf("the address after Top 5: %s", got.To)
	}
}
