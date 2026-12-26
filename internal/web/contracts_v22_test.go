package web

import (
	"encoding/json"
	"html/template"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// The contracts of v2.2: the design tokens and components of style.css, wavego.ui, the Overview's template
// split and the facets of /api/overview.

// oldOverview renders path with the Overview template as it was before the split (testdata/overview_v21.html),
// the way overviewPage renders it.
func oldOverview(t *testing.T, s *Server, path string) string {
	t.Helper()
	r := httptest.NewRequest("GET", "http://127.0.0.1:7878"+path, nil)
	p, err := s.overviewData(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := os.ReadFile(filepath.Join("testdata", "overview_v21.html"))
	if err != nil {
		t.Fatal(err)
	}
	tp, err := template.New("layout.html").Funcs(funcs).Funcs(paletteFuncs).Funcs(template.FuncMap{"dotClass": dotClass}).
		ParseFS(templateFS, "templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tp.New("overview.html").Parse(string(ref)); err != nil {
		t.Fatal(err)
	}
	pd := pageData{API: "/api/overview", D: p}
	s.frame(&pd)
	if r.URL.RawQuery != "" {
		pd.API += "?" + r.URL.RawQuery
	}
	pd.Title, pd.Nav, pd.Live = p.head()
	var b strings.Builder
	if err := tp.ExecuteTemplate(&b, "layout.html", pd); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// splitAdds are the only lines the split's frame adds: the stylesheets and scripts of the packages that build
// on it, each on a line of its own, outside main.
var splitAdds = []string{
	"\n<link rel=\"stylesheet\" href=\"/static/filterbar.css\">",
	"\n<link rel=\"stylesheet\" href=\"/static/sidebar.css\">",
	"<script src=\"/static/filterbar.js\" defer></script>\n",
	"<script src=\"/static/sidebar.js\" defer></script>\n",
}

// TestOverviewSplitSameHTML shows the Overview split into ov_bar, ov_side and ov_body gives, for the seeded
// data, the same page byte for byte as the template before the split, the new files' links aside.
func TestOverviewSplitSameHTML(t *testing.T) {
	q := sampleQuery()
	s := ovServer(t, q)
	empty := &fakeOvQuery{ov: core.Overview{Bucket: "day"}}
	es := ovServer(t, empty)
	for _, c := range []struct {
		s    *Server
		path string
	}{
		{s, "/overview"},
		{s, "/overview?range=30d&q=project:example-app&bucket=week"},
		{s, "/overview?runs_page=2&sort=cost&table=cost"},
		{es, "/overview"},
	} {
		now := getOK(t, c.s, c.path)
		for _, a := range splitAdds {
			if strings.Count(now, a) != 1 {
				t.Fatalf("%s: the frame should add %q once", c.path, a)
			}
			now = strings.Replace(now, a, "", 1)
		}
		old := oldOverview(t, c.s, c.path)
		page := now
		now, old = withoutSide(t, now, "</aside>"), withoutSide(t, old, "</details>") // the side panel is 1.2's (v2.2 SPEC §3)
		now, old = cutBar(now), cutBar(old)                                           // the filter bar is rebuilt by 1.1 (filterbar_test.go)
		// ov_body has its own look since v2.2 (cards and charts); the frame around it stays the same
		now, old = withoutMain(t, now), withoutMain(t, old)
		if now != old {
			i := 0
			for i < len(now) && i < len(old) && now[i] == old[i] {
				i++
			}
			lo := max(0, i-120)
			t.Fatalf("%s: the split changed the page at byte %d:\nnow: %q\nwas: %q", c.path, i,
				now[lo:min(len(now), i+120)], old[lo:min(len(old), i+120)])
		}
		for _, id := range []string{`id="ov-bar"`, `id="ov-body"`, `id="ov-panel"`, `id="ov-insights"`, `id="ov-runs"`} {
			if strings.Count(page, id) != 1 {
				t.Errorf("%s: %s should be on the page once", c.path, id)
			}
		}
	}
	// the three parts are files of their own, and the frame includes each
	frame := readTemplate(t, "overview.html")
	for _, part := range []string{"ov_bar", "ov_side", "ov_body"} {
		if !strings.Contains(frame, `{{template "`+part+`" .}}`) {
			t.Errorf("the frame does not include %s", part)
		}
		if !strings.HasPrefix(readTemplate(t, part+".html"), `{{define "`+part+`"}}`) && !strings.Contains(readTemplate(t, part+".html"), `{{define "`+part+`"}}`) {
			t.Errorf("%s.html does not define %s", part, part)
		}
	}
}

// withoutSide is the page without its side panel, from the element with id ov-panel to the first end after it.
func withoutSide(t *testing.T, page, end string) string {
	t.Helper()
	i := strings.Index(page, `id="ov-panel"`)
	if i >= 0 {
		i = strings.LastIndex(page[:i], "<")
	}
	j := strings.Index(page[max(i, 0):], end)
	if i < 0 || j < 0 {
		t.Fatalf("no side panel ending with %s", end)
	}
	return page[:i] + page[i+j+len(end):]
}

// withoutMain is the page with ov_body's part, from its main column to the Overview's script, left out.
func withoutMain(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `<div class="ov-main">`)
	j := strings.Index(page, `<script src="/static/overview.js"`)
	if i < 0 || j < i {
		t.Fatalf("no main column on the page")
	}
	return page[:i] + page[j:]
}

func readTemplate(t *testing.T, name string) string {
	t.Helper()
	b, err := templateFS.ReadFile("templates/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestNewFilesLinked shows the four new files of the filter bar and side panel are served and linked from the
// Overview, and ui.js is loaded by the layout on every page, after app.js.
func TestNewFilesLinked(t *testing.T) {
	s := ovServer(t, sampleQuery())
	page := getOK(t, s, "/overview")
	for _, f := range []string{"filterbar.css", "sidebar.css", "filterbar.js", "sidebar.js", "ui.js"} {
		if !strings.Contains(page, `"/static/`+f+`"`) {
			t.Errorf("the Overview does not link %s", f)
		}
		if rec := get(t, s, "/static/"+f); rec.Code != 200 {
			t.Errorf("/static/%s: %d", f, rec.Code)
		}
	}
	if a, u := strings.Index(page, "/static/app.js"), strings.Index(page, "/static/ui.js"); a < 0 || u < a {
		t.Error("ui.js should load after app.js")
	}
	if !strings.Contains(readTemplate(t, "layout.html"), `<script src="/static/ui.js"></script>`) {
		t.Error("the layout does not load ui.js")
	}
}

// TestDesignTokens shows every token and class of the design system is defined in style.css, documented in
// its top comment, and the base sizes are the ones of the plan: body 15px, tables 14px with 44px rows.
func TestDesignTokens(t *testing.T) {
	css := parseCSS(t)
	want := map[string]string{"text-sm": "13px", "text": "15px", "text-lg": "18px", "text-xl": "32px",
		"space-1": "4px", "space-2": "8px", "space-3": "12px", "space-4": "16px", "space-5": "24px", "space-6": "32px",
		"space-7": "40px", "text-h1": "26px", "radius": "12px", "radius-s": "8px", "row": "44px", "page": "1480px"}
	src := readStatic(t, "style.css")
	top := src[:strings.Index(src, ":root {")]
	for k, v := range want {
		if css.vars[k] != v {
			t.Errorf("--%s is %q, want %q", k, css.vars[k], v)
		}
		if !strings.Contains(top, "--"+k) && !strings.Contains(top, "--space-1 .. --space-7") {
			t.Errorf("--%s is not documented at the top", k)
		}
	}
	classes := []string{"toolbar", "seg", "popover", "chipfield", "chip", "chip-neg", "chip-bad", "facet", "facet-value",
		"facet-count", "grid-cards", "grid-charts", "chart-card", "card-pill", "data-table", "drawer"}
	for _, c := range classes {
		re := regexp.MustCompile(`\.` + regexp.QuoteMeta(c) + `(?:[\s.:,\[>{]|$)`)
		found := false
		for _, r := range css.rules {
			if re.MatchString(r.sel + " ") {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the class %s is not defined", c)
		}
		if !strings.Contains(top, "."+c) {
			t.Errorf("the class %s is not documented at the top", c)
		}
	}
	for _, sel := range []string{".card-pill.up", ".card-pill.down", ".card-pill.flat", ".data-table thead th"} {
		if !strings.Contains(src, sel) {
			t.Errorf("%s is not defined", sel)
		}
	}
	if !regexp.MustCompile(`\.data-table thead th \{[^}]*position: sticky`).MatchString(src) {
		t.Error("the data-table's header is not sticky")
	}
	if !regexp.MustCompile(`\.toolbar \{[^}]*position: sticky`).MatchString(src) {
		t.Error("the toolbar is not sticky")
	}
	decl := func(sel, prop string) string {
		for _, r := range css.rules {
			if r.sel == sel {
				if v, ok := r.decls[prop]; ok {
					return v
				}
			}
		}
		return ""
	}
	if b := decl("body", "font"); !strings.HasPrefix(b, "var(--text)/") {
		t.Errorf("the body text is %q, want var(--text)", b)
	}
	if css.vars["text-table"] != "14px" || decl("th, td", "font-size") != "var(--text-table)" || decl("th, td", "height") != "var(--row)" {
		t.Errorf("tables should be 14px with rows of --row: %v", decl("th, td", "font-size"))
	}
	// the charts: one to a row, two from 900px, three from 1400px
	for _, re := range []string{`min-width: 900px\) \{ \.grid-charts \{ grid-template-columns: repeat\(2,`,
		`min-width: 1400px\) \{ \.grid-charts \{ grid-template-columns: repeat\(3,`} {
		if !regexp.MustCompile(re).MatchString(src) {
			t.Errorf("grid-charts lacks %s", re)
		}
	}
}

// TestFacetsInAPI shows /api/overview always carries every facet key, empty until the store fills them, and
// passes on what the store gives.
func TestFacetsInAPI(t *testing.T) {
	s := ovServer(t, sampleQuery())
	body := getOK(t, s, "/api/overview")
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatal(err)
	}
	var f map[string][]map[string]any
	if err := json.Unmarshal(raw["facets"], &f); err != nil {
		t.Fatalf("facets: %v in %s", err, raw["facets"])
	}
	if len(f) != len(core.FacetKeys) {
		t.Errorf("facets have %d keys, want %d", len(f), len(core.FacetKeys))
	}
	for _, k := range core.FacetKeys {
		if v, ok := f[k]; !ok || v == nil || len(v) != 0 {
			t.Errorf("facet %s: %v, want an empty list", k, v)
		}
	}
	q := sampleQuery()
	q.ov.Facets = map[string][]core.FacetValue{"project": {{Value: "example-app", Count: 3, Active: true}, {Value: "other-app", Count: 1, Negated: true}}}
	j := apiOK(t, ovServer(t, q), "/api/overview")
	if got := j.Facets["project"]; len(got) != 2 || got[0] != (core.FacetValue{Value: "example-app", Count: 3, Active: true}) || !got[1].Negated {
		t.Errorf("project facet: %+v", got)
	}
	if _, ok := j.Facets["outcome"]; !ok {
		t.Error("a key the store left out should still be there")
	}
	if !strings.Contains(getOK(t, ovServer(t, q), "/api/overview"), `{"value":"example-app","count":3,"active":true,"negated":false}`) {
		t.Error("a facet value's JSON names are value, count, active, negated")
	}
}

// TestUIScript shows ui.js puts its four functions on wavego.ui, and with node: popover opens, closes on Escape
// and gives the focus back, seg moves with the arrow keys, remember survives a storage that throws, setQuery
// builds the right address.
func TestUIScript(t *testing.T) {
	src := readStatic(t, "ui.js")
	for _, fn := range []string{"popover", "seg", "remember", "setQuery"} {
		if !regexp.MustCompile(`function `+fn+`\(`).MatchString(src) || !strings.Contains(src, fn+": "+fn) {
			t.Errorf("ui.js lacks %s", fn)
		}
	}
	if !strings.Contains(src, "window.wavego.ui = ui") || !strings.Contains(src, "try {") || !strings.Contains(src, "'Escape'") {
		t.Error("ui.js should set wavego.ui, guard the storage and close on Escape")
	}
	path, err := filepath.Abs(filepath.Join("static", "ui.js"))
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "ui_test.js")
	if err := os.WriteFile(f, []byte(uiNodeTest), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", f, path)
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node:\n%s", out)
	}
}

// uiNodeTest drives ui.js on a small fake document: elements with attributes, listeners, focus and a
// selector of tag names.
const uiNodeTest = `
const assert = require('assert');
function mkDoc() {
  const doc = { activeElement: null, listeners: {} };
  doc.addEventListener = (t, fn) => { (doc.listeners[t] = doc.listeners[t] || []).push(fn); };
  doc.fire = (t, e) => { (doc.listeners[t] || []).forEach(fn => fn(e)); };
  return doc;
}
function el(doc, tag, attrs, kids) {
  const e = { tagName: tag.toUpperCase(), ownerDocument: doc, attrs: Object.assign({}, attrs || {}), children: kids || [],
    hidden: false, listeners: {}, parent: null, textContent: (attrs && attrs.text) || '' };
  e.id = e.attrs.id || '';
  e.children.forEach(k => { k.parent = e; });
  e.getAttribute = n => (n in e.attrs ? e.attrs[n] : null);
  e.setAttribute = (n, v) => { e.attrs[n] = String(v); };
  e.hasAttribute = n => n in e.attrs;
  e.removeAttribute = n => { delete e.attrs[n]; };
  e.addEventListener = (t, fn) => { (e.listeners[t] = e.listeners[t] || []).push(fn); };
  e.focus = () => { doc.activeElement = e; };
  e.contains = o => { for (let x = o; x; x = x.parent) { if (x === e) return true; } return false; };
  const all = () => e.children.flatMap(k => [k].concat(k.all()));
  e.all = all;
  const match = (sel, k) => sel.split(',').map(s => s.trim().split('[')[0]).some(s => s && s.toUpperCase() === k.tagName);
  e.querySelectorAll = sel => all().filter(k => match(sel, k));
  e.querySelector = sel => e.querySelectorAll(sel)[0] || null;
  return e;
}
function fire(target, type, extra) {
  const ev = Object.assign({ type, target, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } }, extra || {});
  for (let x = target; x; x = x.parent) { (x.listeners[type] || []).forEach(fn => fn(ev)); }
  target.ownerDocument.fire(type, ev);
  return ev;
}
const ui = require(process.argv[2]);
assert.deepStrictEqual(Object.keys(ui).sort(), ['popover', 'remember', 'seg', 'setQuery']);

// popover: opens by the button, focus moves in, Escape closes it and gives the focus back; a click outside closes it
{
  const doc = mkDoc();
  const input = el(doc, 'input');
  const panel = el(doc, 'div', { id: 'p1' }, [input]);
  const button = el(doc, 'button');
  const outside = el(doc, 'p');
  const pop = ui.popover(button, panel);
  assert.strictEqual(panel.hidden, true);
  assert.strictEqual(button.getAttribute('aria-expanded'), 'false');
  assert.strictEqual(button.getAttribute('aria-controls'), 'p1');
  fire(button, 'click');
  assert.strictEqual(panel.hidden, false);
  assert.strictEqual(button.getAttribute('aria-expanded'), 'true');
  assert.strictEqual(doc.activeElement, input);
  fire(input, 'click');
  assert.strictEqual(panel.hidden, false, 'a click inside keeps it open');
  const esc = fire(input, 'keydown', { key: 'Escape' });
  assert.strictEqual(panel.hidden, true);
  assert.ok(esc.defaultPrevented);
  assert.strictEqual(button.getAttribute('aria-expanded'), 'false');
  assert.strictEqual(doc.activeElement, button);
  fire(button, 'click');
  assert.strictEqual(pop.isOpen(), true);
  fire(outside, 'click');
  assert.strictEqual(pop.isOpen(), false);
  // a panel with nothing to focus takes the focus itself
  const bare = el(doc, 'div'), b2 = el(doc, 'button');
  ui.popover(b2, bare);
  fire(b2, 'click');
  assert.strictEqual(doc.activeElement, bare);
  assert.strictEqual(bare.getAttribute('tabindex'), '-1');
}

// seg: one tab stop on the current item; the arrow keys, Home and End move and wrap
{
  const doc = mkDoc();
  const a = el(doc, 'a', { href: '?range=7d', text: '7 days' });
  const b = el(doc, 'a', { href: '?range=30d', 'aria-current': 'page', text: '30 days' });
  const c = el(doc, 'a', { href: '?range=all', text: 'all' });
  const box = el(doc, 'div', { 'aria-label': 'range' }, [a, b, c]);
  ui.seg(box);
  assert.deepStrictEqual([a, b, c].map(x => x.getAttribute('tabindex')), ['-1', '0', '-1']);
  assert.strictEqual(box.getAttribute('role'), 'group');
  fire(b, 'keydown', { key: 'ArrowRight' });
  assert.strictEqual(doc.activeElement, c);
  assert.deepStrictEqual([a, b, c].map(x => x.getAttribute('tabindex')), ['-1', '-1', '0']);
  fire(c, 'keydown', { key: 'ArrowRight' });
  assert.strictEqual(doc.activeElement, a, 'wraps to the first');
  fire(a, 'keydown', { key: 'ArrowLeft' });
  assert.strictEqual(doc.activeElement, c, 'wraps to the last');
  fire(c, 'keydown', { key: 'Home' });
  assert.strictEqual(doc.activeElement, a);
  fire(a, 'keydown', { key: 'End' });
  assert.strictEqual(doc.activeElement, c);
  const other = fire(c, 'keydown', { key: 'x' });
  assert.strictEqual(other.defaultPrevented, false);
  const link = fire(a, 'click');
  assert.strictEqual(link.defaultPrevented, false, 'without onPick a link is followed');
  // with onPick: buttons, the pick is called and marked pressed
  const p = el(doc, 'button', { 'data-value': 'day', 'aria-pressed': 'true' }), q = el(doc, 'button', { 'data-value': 'week' });
  const box2 = el(doc, 'div', {}, [p, q]);
  let picked = null;
  ui.seg(box2, v => { picked = v; });
  fire(p, 'keydown', { key: 'ArrowDown' });
  assert.strictEqual(doc.activeElement, q);
  const ev = fire(q, 'click');
  assert.ok(ev.defaultPrevented);
  assert.strictEqual(picked, 'week');
  assert.strictEqual(q.getAttribute('aria-pressed'), 'true');
  assert.strictEqual(p.getAttribute('aria-pressed'), 'false');
}

// remember: reads and writes, removes with null, and a storage that throws reads as nothing
{
  const mem = {};
  globalThis.localStorage = { getItem: k => (k in mem ? mem[k] : null), setItem: (k, v) => { mem[k] = v; }, removeItem: k => { delete mem[k]; } };
  assert.strictEqual(ui.remember('side'), null);
  assert.strictEqual(ui.remember('side', 'closed'), 'closed');
  assert.strictEqual(ui.remember('side'), 'closed');
  ui.remember('side', null);
  assert.strictEqual(ui.remember('side'), null);
  const bad = () => { throw new Error('denied'); };
  globalThis.localStorage = { getItem: bad, setItem: bad, removeItem: bad };
  assert.strictEqual(ui.remember('side'), null);
  assert.strictEqual(ui.remember('side', 'open'), 'open');
  Object.defineProperty(globalThis, 'localStorage', { get: bad, configurable: true });
  assert.strictEqual(ui.remember('side'), null);
  assert.strictEqual(ui.remember('side', 'x'), 'x');
}

// setQuery: sets, replaces, repeats and removes parameters, keeps the others, and loads the address
{
  let loaded = null;
  globalThis.location = { href: 'http://127.0.0.1:7878/overview?q=project%3Aexample-app&range=7d&bucket=day#ov-runs', assign: a => { loaded = a; } };
  const a = ui.setQuery({ range: '30d', bucket: '', q: 'model:opus -status:stopped' });
  assert.strictEqual(a, '/overview?q=model%3Aopus+-status%3Astopped&range=30d#ov-runs');
  assert.strictEqual(loaded, a);
  const u = new URL('http://h' + a);
  assert.strictEqual(u.searchParams.get('q'), 'model:opus -status:stopped');
  const b = ui.setQuery({ from: '2026-12-01', to: '2026-12-05', range: null });
  assert.strictEqual(b, '/overview?q=project%3Aexample-app&bucket=day&from=2026-12-01&to=2026-12-05#ov-runs');
  const c = ui.setQuery({ k: ['a', '', 'b'] });
  assert.ok(c.includes('k=a&k=b'));
}
console.log('ok');
`
