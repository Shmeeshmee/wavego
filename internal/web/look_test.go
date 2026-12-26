package web

import (
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// lookNames are forty invented project names.
func lookNames() []string {
	var names []string
	for i := 1; i <= 40; i++ {
		names = append(names, fmt.Sprintf("project-%02d", i))
	}
	return names
}

func readStatic(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("static", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// cssSheet is the stylesheet read into its :root variables and its rules.
type cssSheet struct {
	vars  map[string]string // name without -- to value
	rules []cssRule
	root  string // the :root block
	rest  string // everything outside it
}

type cssRule struct {
	sel   string
	decls map[string]string
}

func parseCSS(t *testing.T) cssSheet {
	t.Helper()
	src := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(readStatic(t, "style.css"), "")
	m := regexp.MustCompile(`(?s):root\s*\{([^}]*)\}`).FindStringSubmatchIndex(src)
	if m == nil {
		t.Fatal("the stylesheet has no :root block")
	}
	s := cssSheet{vars: map[string]string{}, root: src[m[2]:m[3]], rest: src[:m[0]] + src[m[1]:]}
	for _, d := range regexp.MustCompile(`--([\w-]+)\s*:\s*([^;]+);`).FindAllStringSubmatch(s.root, -1) {
		s.vars[d[1]] = strings.TrimSpace(d[2])
	}
	for _, r := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(s.rest, -1) {
		rule := cssRule{sel: strings.TrimSpace(r[1]), decls: map[string]string{}}
		for _, d := range strings.Split(r[2], ";") {
			if k, v, ok := strings.Cut(d, ":"); ok {
				rule.decls[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		s.rules = append(s.rules, rule)
	}
	return s
}

// rgb reads #rrggbb.
func rgb(t *testing.T, hex string) [3]float64 {
	t.Helper()
	if !regexp.MustCompile(`^#[0-9a-fA-F]{6}$`).MatchString(hex) {
		t.Fatalf("%q is not #rrggbb", hex)
	}
	var c [3]float64
	for i := range c {
		v, _ := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		c[i] = float64(v)
	}
	return c
}

func luminance(c [3]float64) float64 {
	var l [3]float64
	for i, v := range c {
		v /= 255
		if v <= 0.03928 {
			l[i] = v / 12.92
		} else {
			l[i] = math.Pow((v+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*l[0] + 0.7152*l[1] + 0.0722*l[2]
}

func contrast(a, b [3]float64) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func distance(a, b [3]float64) float64 {
	return math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2]))
}

// TestProjectColor shows a project's colour is stable, forty names use all twelve colours, the palette is the
// stylesheet's --p0 to --p11, and no project colour is (or is close to) a status colour.
func TestProjectColor(t *testing.T) {
	t.Parallel()
	css := parseCSS(t)
	pal := Palette()
	if len(pal) != 12 {
		t.Fatalf("palette of %d colours", len(pal))
	}
	seen := map[string]bool{}
	for i, c := range pal {
		if seen[c] {
			t.Errorf("colour %s twice in the palette", c)
		}
		seen[c] = true
		if v := css.vars[fmt.Sprintf("p%d", i)]; !strings.EqualFold(v, c) {
			t.Errorf("--p%d is %q, the palette says %s", i, v, c)
		}
	}
	for i := range pal {
		for j := i + 1; j < len(pal); j++ {
			if d := distance(rgb(t, pal[i]), rgb(t, pal[j])); d < 35 {
				t.Errorf("project colours %s and %s are too alike (%.0f)", pal[i], pal[j], d)
			}
		}
	}
	pal[0] = "#000000" // Palette returns a copy
	if Palette()[0] == "#000000" {
		t.Fatal("Palette hands out its own table")
	}

	used := map[string]int{}
	for _, n := range lookNames() {
		c := ProjectColor(n)
		if c != ProjectColor(n) {
			t.Fatalf("%s: two colours", n)
		}
		if !seen[c] {
			t.Fatalf("%s: %s is not in the palette", n, c)
		}
		used[c]++
	}
	if len(lookNames()) != 40 || len(used) != 12 {
		t.Fatalf("forty names use %d colours: %v", len(used), used)
	}
	// Over many names every colour gets close to its twelfth.
	spread := map[string]int{}
	for i := 0; i < 12000; i++ {
		spread[ProjectColor(fmt.Sprintf("name-%d", i))]++
	}
	for c, n := range spread {
		if n < 850 || n > 1150 {
			t.Errorf("%s holds %d of 12000 names", c, n)
		}
	}
	if ProjectColor("") == "" || ProjectColor("projekt-čž") == "" {
		t.Fatal("no colour for an empty or non-ASCII name")
	}

	for _, st := range []string{"done", "running", "waiting", "failed"} {
		sc := rgb(t, css.vars[st])
		for c := range seen {
			if strings.EqualFold(c, css.vars[st]) || distance(sc, rgb(t, c)) < 45 {
				t.Errorf("project colour %s is the status colour %s (%s)", c, st, css.vars[st])
			}
		}
	}
}

// TestScriptColorMatches shows wavego.color gives the same answers as ProjectColor: the palette table is
// compared by reading, and with node every name is run through the script.
func TestScriptColorMatches(t *testing.T) {
	t.Parallel()
	js := readStatic(t, "app.js")
	m := regexp.MustCompile(`(?s)var PALETTE = \[(.*?)\];`).FindStringSubmatch(js)
	if m == nil {
		t.Fatal("app.js has no PALETTE table")
	}
	var table []string
	for _, q := range regexp.MustCompile(`'(#[0-9a-f]{6})'`).FindAllStringSubmatch(m[1], -1) {
		table = append(table, q[1])
	}
	if strings.Join(table, ",") != strings.Join(Palette(), ",") {
		t.Fatalf("the script's palette %v is not %v", table, Palette())
	}
	for _, want := range []string{"h = 0x811c9dc5", "Math.imul(h, 0x01000193)", "Math.imul(h, 0x85ebca6b)", "% PALETTE.length", "color: color"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	names := append(lookNames(), "", "example-app", "other-app", "projekt-čž", "日本-app")
	var want []string
	for _, n := range names {
		want = append(want, ProjectColor(n))
	}
	out := runNode(t, `const { wavego } = require(process.argv[2]);
const names = JSON.parse(process.argv[3]);
console.log(names.map(n => wavego.color(n)).join(','));`, mustJSON(t, names))
	if out != strings.Join(want, ",") {
		t.Fatalf("wavego.color:\n%s\nProjectColor:\n%s", out, strings.Join(want, ","))
	}
}

func mustJSON(t *testing.T, v []string) string {
	t.Helper()
	q := make([]string, len(v))
	for i, s := range v {
		q[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(q, ",") + "]"
}

// runNode runs script with app.js's path and args through nodetest, and returns what it printed.
func runNode(t *testing.T, script string, args ...string) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("static", "app.js"))
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "look_test.js")
	if err := os.WriteFile(f, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", append([]string{f, abs}, args...)...)
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestLayout shows every page has the three navigation entries with the current one marked, the token meta
// tag, and the poll periods of the config on the body.
func TestLayout(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: st, Token: testToken, RefreshLive: 2 * time.Second, RefreshIdle: 40 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, here string }{{"/", "/"}, {"/overview", "/overview"}, {"/no-such-page", ""}} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878"+c.path, nil))
		body := rec.Body.String()
		for _, want := range []string{
			`<meta name="wavego-token" content="` + testToken + `">`,
			`data-poll-live="2000"`, `data-poll-idle="40000"`, `data-poll="40000"`,
			`<a href="/"`, `>Queue</a>`, `<a href="/overview"`, `>Overview</a>`, `<a href="/settings"`, `>Settings</a>`,
			`id="live-mark"`, `<link rel="stylesheet" href="/static/style.css">`, `<script src="/static/app.js"></script>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: no %q in\n%s", c.path, want, body)
			}
		}
		nav := body[strings.Index(body, "<nav"):strings.Index(body, "</nav>")]
		if strings.Contains(nav, `href="/graphs"`) || strings.Contains(nav, `href="/weekly"`) {
			t.Errorf("%s: the navigation still names Graphs or Weekly", c.path)
		}
		marked := regexp.MustCompile(`<a href="([^"]*)" class="here"`).FindAllStringSubmatch(body, -1)
		if c.here == "" && len(marked) != 0 || c.here != "" && (len(marked) != 1 || marked[0][1] != c.here) {
			t.Errorf("%s: marked %v, want %q", c.path, marked, c.here)
		}
	}
	b, err := templateFS.ReadFile("templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range []string{`{{block "title" .}}`, `{{block "content" .D}}`, `{{block "scripts" .D}}`} {
		if !strings.Contains(string(b), block) {
			t.Errorf("layout.html defines no %s", block)
		}
	}
}

// TestStylesheet shows the content is full width, every class other pages use is there, every colour is a
// variable, every text and background pair passes 4.5 to 1, and motion yields to the reduced-motion setting.
func TestStylesheet(t *testing.T) {
	t.Parallel()
	css := parseCSS(t)
	if strings.Contains(css.rest, "max-width") {
		t.Error("the stylesheet has a max-width: the content must take the full width")
	}
	for _, r := range css.rules {
		if regexp.MustCompile(`(^|[\s,])(main|body)\s*($|,)`).MatchString(r.sel) {
			if w, ok := r.decls["width"]; ok && w != "100%" {
				t.Errorf("%s has width %s", r.sel, w)
			}
		}
	}
	var sels []string
	for _, r := range css.rules {
		sels = append(sels, r.sel)
	}
	all := strings.Join(sels, "\n")
	for _, cl := range []string{"card", "card-value", "card-delta", "grid", "panel", "table", "num", "badge",
		"badge-done", "badge-running", "badge-waiting", "badge-failed", "badge-muted", "dot", "chip", "btn",
		"btn-quiet", "field", "tabs", "pager", "empty", "log", "log-error"} {
		if !regexp.MustCompile(`\.` + cl + `([^\w-]|$)`).MatchString(all) {
			t.Errorf("no rule for .%s", cl)
		}
	}
	if !regexp.MustCompile(`var\(--c\b`).MatchString(css.rest) {
		t.Error(".dot does not take its colour from --c")
	}
	for _, lit := range regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(rgba?|hsla?)\(`).FindAllString(css.rest, -1) {
		t.Errorf("colour %s outside the variables", lit)
	}
	for _, v := range regexp.MustCompile(`var\(--([\w-]+)`).FindAllStringSubmatch(css.rest, -1) {
		if _, ok := css.vars[v[1]]; !ok && v[1] != "c" {
			t.Errorf("var(--%s) is not defined", v[1])
		}
	}
	if !regexp.MustCompile(`@media\s*\(prefers-reduced-motion:\s*reduce\)`).MatchString(css.rest) {
		t.Error("no prefers-reduced-motion rule")
	}

	varOf := func(v string) string {
		if m := regexp.MustCompile(`^var\(--([\w-]+)\)$`).FindStringSubmatch(v); m != nil {
			return m[1]
		}
		return ""
	}
	type pair struct{ fg, bg string }
	pairs := map[pair]string{}
	surfaces := []string{"bg", "surface", "surface-2", "surface-3"}
	for _, r := range css.rules {
		fg := varOf(r.decls["color"])
		bg := varOf(r.decls["background"])
		if fg == "" {
			continue
		}
		if bg != "" {
			pairs[pair{fg, bg}] = r.sel
			continue
		}
		for _, s := range surfaces {
			pairs[pair{fg, s}] = r.sel
		}
	}
	for _, p := range []pair{{"fg", "btn-bg"}, {"fg", "btn-hover"}, {"fg", "log-bg"}, {"failed", "log-error-bg"},
		{"fg", "muted-bg"}, {"muted", "muted-bg"}, {"on-accent", "accent"}, {"waiting", "waiting-bg"}} {
		pairs[p] = "used together"
	}
	if len(pairs) < 20 {
		t.Fatalf("only %d text and background pairs found: %v", len(pairs), pairs)
	}
	for p, where := range pairs {
		if c := contrast(rgb(t, css.vars[p.fg]), rgb(t, css.vars[p.bg])); c < 4.5 {
			t.Errorf("%s: --%s on --%s has contrast %.2f, under 4.5", where, p.fg, p.bg, c)
		}
	}
	// The cards' tint: the accent at 10% over the surface, under every text a card holds.
	acc, sur := rgb(t, css.vars["accent"]), rgb(t, css.vars["surface"])
	var tint [3]float64
	for i := range tint {
		tint[i] = 0.1*acc[i] + 0.9*sur[i]
	}
	for _, fg := range []string{"fg", "muted", "done", "failed"} {
		if c := contrast(rgb(t, css.vars[fg]), tint); c < 4.5 {
			t.Errorf("--%s on a card's tint has contrast %.2f", fg, c)
		}
	}
}

// TestScriptChart shows wavego.chart sets gradient fills on lines and bars, keeps the legend click that hides
// and shows a series, applies the theme, and that the other members of wavego are there.
func TestScriptChart(t *testing.T) {
	t.Parallel()
	js := readStatic(t, "app.js")
	for _, want := range []string{"createLinearGradient", "addColorStop", "legend.onClick = legendClick", "ch.hide(item.datasetIndex)",
		"ch.show(item.datasetIndex)", "chart: chart", "getJSON:", "postJSON:", "'X-Wavego-Token': wavego.token",
		"onRefresh:", "fmt: fmt", "meta[name=\"wavego-token\"]", "window.wavego = wavego", "data-poll-live", "data-poll-idle",
		"prefers-reduced-motion"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %q", want)
		}
	}
	if strings.Contains(js, "new Chart(cv") {
		t.Error("the page's charts do not go through wavego.chart")
	}
	out := runNode(t, chartTestJS)
	if out != "ok" {
		t.Fatalf("node:\n%s", out)
	}
}

// chartTestJS draws with a stand-in for the chart library and checks what wavego.chart hands it.
const chartTestJS = `
const assert = require('assert');
class FakeChart { constructor(canvas, config) { this.canvas = canvas; this.config = config; } }
FakeChart.defaults = { font: {}, plugins: { legend: {} } };
global.Chart = FakeChart;
const { wavego } = require(process.argv[2]);

const stops = [];
const fakeCtx = { createLinearGradient: (x0, y0, x1, y1) => ({ y0, y1, addColorStop: (at, c) => stops.push([at, c]) }) };
const scripted = { chart: { chartArea: { top: 10, bottom: 210 }, ctx: fakeCtx } };

const line = wavego.chart({}, { type: 'line', data: { labels: ['a', 'b'], datasets: [{ label: 'example-app', data: [1, 2], color: wavego.color('example-app') }] },
  options: { scales: { x: { title: { display: true, text: 'day' } } } } });
assert.ok(line instanceof FakeChart);
const ds = line.config.data.datasets[0];
assert.strictEqual(ds.borderColor, wavego.color('example-app'));
assert.strictEqual(ds.fill, 'origin');
assert.strictEqual(typeof ds.backgroundColor, 'function');
const g = ds.backgroundColor(scripted);
assert.strictEqual(g.y0, 10); assert.strictEqual(g.y1, 210);
assert.strictEqual(stops.length, 2);
assert.match(stops[1][1], /,0\)$/, 'a line fades to nothing');
assert.strictEqual(typeof ds.backgroundColor({ chart: {} }), 'string', 'a plain colour before the chart has an area');
assert.ok(line.config.options.scales.x.grid.color, 'the grid takes the theme');
assert.ok(FakeChart.defaults.color, 'the theme sets the text colour');

stops.length = 0;
const bar = wavego.chart({}, { type: 'bar', data: { labels: ['a'], datasets: [{ label: 'x', data: [1] }, { label: 'y', data: [2], flat: true }] } });
const b0 = bar.config.data.datasets[0];
assert.strictEqual(b0.borderColor, wavego.palette[0]);
b0.backgroundColor(scripted);
assert.strictEqual(stops.length, 2);
assert.ok(!/,0\)$/.test(stops[1][1]), 'a bar fades only slightly');
assert.strictEqual(bar.config.data.datasets[1].backgroundColor, wavego.palette[1], 'flat keeps a plain fill');

// The legend click hides a series and shows it again.
const onClick = bar.config.options.plugins.legend.onClick;
assert.strictEqual(typeof onClick, 'function');
const hidden = new Set();
const fakeChart = { isDatasetVisible: i => !hidden.has(i), hide: i => hidden.add(i), show: i => hidden.delete(i) };
onClick({}, { datasetIndex: 1 }, { chart: fakeChart });
assert.ok(hidden.has(1));
onClick({}, { datasetIndex: 1 }, { chart: fakeChart });
assert.ok(!hidden.has(1));

// A chart that brings its own legend click keeps it.
const own = () => {};
assert.strictEqual(wavego.chart({}, { type: 'bar', data: { datasets: [] }, options: { plugins: { legend: { onClick: own } } } }).config.options.plugins.legend.onClick, own);

assert.strictEqual(wavego.fmt.money(1234.5), '$1,234.50');
assert.strictEqual(wavego.fmt.count(1234567), '1,234,567');
assert.strictEqual(wavego.fmt.bytes(1536), '1.5K');
assert.strictEqual(wavego.fmt.bytes(512), '512 B');
assert.strictEqual(wavego.fmt.duration(4.2), '4.2 s');
assert.strictEqual(wavego.fmt.duration(185), '3 min 05 s');
assert.strictEqual(wavego.fmt.duration(7500), '2 h 05 min');
for (const f of ['getJSON', 'postJSON', 'onRefresh', 'color', 'chart']) { assert.strictEqual(typeof wavego[f], 'function', f); }
assert.strictEqual(typeof wavego.token, 'string');
console.log('ok');
`
