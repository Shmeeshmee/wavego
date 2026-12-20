package web

import (
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// The filter bar of v2.2 SPEC §2: ov_bar.html, filterbar.js, filterbar.css and views.js.

// cutBar replaces the title, the trail and the filter bar of an Overview page with a mark, so that the split's
// byte-for-byte test compares the rest of the page.
func cutBar(page string) string {
	start := strings.Index(page, "<h1>Overview</h1>")
	if i := strings.Index(page, `<div id="ov-head"`); i >= 0 && (start < 0 || i < start) {
		start = i
	}
	if i := strings.Index(page, `<section id="ov-bar"`); i >= 0 && (start < 0 || i < start) {
		start = i
	}
	bar := strings.Index(page, `id="ov-bar"`)
	if start < 0 || bar < 0 {
		return page
	}
	end := strings.Index(page[bar:], "</section>")
	if end < 0 {
		return page
	}
	return page[:start] + `[id="ov-bar"]` + page[bar+end+len("</section>"):]
}

// barSection is the section#ov-bar of a page.
func barSection(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `<section id="ov-bar"`)
	if i < 0 {
		t.Fatal("no filter bar")
	}
	j := strings.Index(page[i:], "</section>")
	return page[i : i+j+len("</section>")]
}

func facetQuery() *fakeOvQuery {
	q := sampleQuery()
	q.ov.Facets = core.EmptyFacets()
	q.ov.Facets["project"] = []core.FacetValue{{Value: "example-app", Count: 3}, {Value: "other-app", Count: 1}}
	q.ov.Facets["status"] = []core.FacetValue{{Value: "stopped", Count: 2, Active: true}, {Value: "finished", Count: 5}}
	return q
}

// TestFilterBarHTML: the bar has the chip field with its label, the segmented range with the current one
// marked, the steps select, the Views and "?" buttons with labels, each hidden until the script shows it; the
// plain field and links are there for the script-off case; the facets and problems are there for the script.
func TestFilterBarHTML(t *testing.T) {
	s := ovServer(t, facetQuery())
	page := getOK(t, s, "/overview?q="+url.QueryEscape("status:stopped bogus:x")+"&range=30d&bucket=day")
	bar := barSection(t, page)
	if !strings.Contains(page, "<h1>Overview</h1>\n<p class=\"trail\">") || strings.Index(page, `<p class="trail">`) > strings.Index(page, `id="ov-bar"`) {
		t.Error("the title and the trail come before the bar")
	}
	if !strings.Contains(bar, `class="toolbar ov-bar"`) {
		t.Error("the bar is a toolbar")
	}
	for _, want := range []string{
		`<div class="ov-chips ov-js" hidden>`,
		`<label class="ov-chips-label" for="ov-chip-input">Filter</label>`,
		`<div class="chipfield" id="ov-chipfield" data-q="status:stopped bogus:x">`,
		`<input id="ov-chip-input" type="text" role="combobox"`,
		`aria-controls="ov-suggest"`,
		`id="ov-suggest" role="listbox" aria-label="Suggestions" hidden>`,
		`<span class="seg ov-range" id="ov-range" role="group" aria-label="Range">`,
		`data-value="30d" title="last 30 days" aria-current="true">30d</a>`,
		`<button type="button" id="ov-custom-btn" data-value="custom" aria-controls="ov-custom" aria-pressed="false"`,
		`id="ov-custom" role="group" aria-label="Custom range">`,
		`<label for="ov-bucket">Steps</label>`,
		`<option value="day" selected>Days</option>`,
		`<option value="auto">Auto</option>`,
		`id="ov-views-btn" aria-controls="ov-views" title="saved views" hidden>Views</button>`,
		`id="ov-help-btn" aria-controls="ov-filter-help" aria-label="Help with the filter syntax"`,
		`<label for="ov-view-name">Save current view…</label>`,
		// the plain field and links, for the script off
		`<div class="ov-plain ov-nojs nojs">`,
		`<label for="ov-q">Filter</label>`,
		`<input class="field" id="ov-q" type="search" name="q" value="status:stopped bogus:x"`,
		`<ul class="problems"><li class="log-error"><code>bogus:x</code>: There is no key bogus.</li></ul>`,
		`<strong>last 30 days</strong>`,
		`<strong>days</strong>`,
	} {
		if !strings.Contains(bar, want) {
			t.Errorf("the bar lacks %s", want)
		}
	}
	if n := strings.Count(bar, `aria-current="true"`); n != 1 {
		t.Errorf("%d ranges marked current", n)
	}
	// Each range of the control is the preset link of its value.
	for _, m := range regexp.MustCompile(`<a href="([^"]*)" data-value="([^"]*)"`).FindAllStringSubmatch(bar, -1) {
		u, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil || u.Path != "/overview" || u.Query().Get("range") != m[2] || u.Query().Get("q") != "status:stopped bogus:x" {
			t.Errorf("range %s links to %s", m[2], m[1])
		}
	}
	if strings.Count(bar, `data-value=`) != 6 {
		t.Error("the range control has 24h, 7d, 30d, 90d, All and Custom")
	}
	// every control of the bar is labelled: inputs and selects by a label, buttons by text or aria-label
	for _, m := range regexp.MustCompile(`<(input|select) [^>]*id="([^"]+)"`).FindAllStringSubmatch(bar, -1) {
		if !strings.Contains(bar, `for="`+m[2]+`"`) {
			t.Errorf("%s has no label", m[2])
		}
	}
	for _, m := range regexp.MustCompile(`<button [^>]*>([^<]*)</button>`).FindAllStringSubmatch(bar, -1) {
		if strings.TrimSpace(m[1]) == "" || (len([]rune(strings.TrimSpace(m[1]))) < 2 && !strings.Contains(m[0], "aria-label=")) {
			t.Errorf("button without a label: %s", m[0])
		}
	}
	// the data the script reads
	if !strings.Contains(bar, `<script type="application/json" id="ov-facets">`) ||
		!strings.Contains(bar, `{"value":"example-app","count":3,"active":false,"negated":false}`) {
		t.Errorf("the facets are not in the bar as JSON")
	}
	if !strings.Contains(bar, `<script type="application/json" id="ov-problems">[{"Term":"bogus:x","Message":"There is no key bogus."}]</script>`) {
		t.Errorf("the problems are not in the bar as JSON")
	}

	// From and to given: Custom is the current one and no preset is.
	bar = barSection(t, getOK(t, s, "/overview?from=2026-11-01&to=2026-11-10"))
	if !strings.Contains(bar, `id="ov-custom-btn" data-value="custom" aria-controls="ov-custom" aria-pressed="true"`) || strings.Contains(bar, `aria-current="true"`) {
		t.Error("a custom range marks Custom")
	}
	if !strings.Contains(bar, `name="from" value="2026-11-01"`) || !strings.Contains(bar, `<option value="auto" selected>Auto</option>`) {
		t.Error("the custom dates and the steps")
	}
}

// mainChildren lists the elements directly inside <main id="main"> of a page, as tag and id.
func mainChildren(t *testing.T, page string) [][2]string {
	t.Helper()
	i := strings.Index(page, `<main id="main">`)
	j := strings.LastIndex(page, "</main>")
	if i < 0 || j < i {
		t.Fatal("no main")
	}
	void := map[string]bool{"input": true, "meta": true, "br": true, "img": true, "link": true, "hr": true, "col": true, "wbr": true, "source": true}
	idOf := regexp.MustCompile(`\sid="([^"]*)"`)
	var out [][2]string
	depth := 0
	for _, m := range regexp.MustCompile(`<!--[\s\S]*?-->|<(/?)([a-zA-Z][\w-]*)([^>]*)>`).FindAllStringSubmatch(page[i+len(`<main id="main">`):j], -1) {
		tag := strings.ToLower(m[2])
		switch {
		case tag == "" || void[tag] || strings.HasSuffix(m[3], "/"):
			if tag != "" && depth == 0 {
				out = append(out, [2]string{tag, ""})
			}
		case m[1] == "/":
			depth--
		default:
			if depth == 0 {
				id := ""
				if k := idOf.FindStringSubmatch(m[3]); k != nil {
					id = k[1]
				}
				out = append(out, [2]string{tag, id})
			}
			depth++
		}
	}
	return out
}

// TestOverviewRefreshKeepsTheBar (v2.6 SPEC §1 V1): every child of the Overview's main has an id, so the page's
// refresh (app.js swapParts) replaces only the parts whose html changed and never puts the whole page back; the
// bar is enhanced again through wavego.onRefresh when its own html changed (TestFilterBarScript drives that).
func TestOverviewRefreshKeepsTheBar(t *testing.T) {
	s := ovServer(t, facetQuery())
	for _, path := range []string{"/overview", "/overview?q=" + url.QueryEscape("status:stopped bogus:x") + "&range=30d"} {
		kids := mainChildren(t, getOK(t, s, path))
		var ids []string
		for _, k := range kids {
			if k[1] == "" {
				t.Errorf("%s: a <%s> inside main has no id, so every refresh replaces the whole page", path, k[0])
			}
			ids = append(ids, k[1])
		}
		if strings.Join(ids, " ") != "ov-head ov-bar ov-body" {
			t.Errorf("%s: main holds %v, want ov-head, ov-bar and ov-body", path, ids)
		}
	}
	src := readStatic(t, "filterbar.js")
	if !regexp.MustCompile(`wavego\.onRefresh\(function \(\) \{ init\(document\); \}\)`).MatchString(src) {
		t.Error("filterbar.js does not wire the bar again after a refresh")
	}
	if strings.Contains(src, "'.ov-nojs', function") || strings.Contains(src, "removeChild(plain") {
		t.Error("the script hides or removes the no-script controls itself; style.css does")
	}
}

// TestFilterBarHelpOnlyInPopover (v2.6 SPEC §1 V1): the syntax help is in the page once, inside the "?"
// popover; with the script on, the CSS keeps every popover of a bar not wired yet shut and hides the no-script
// part; with the script off every control is still there: the plain filter, the range and steps links, the
// custom dates, the saved views and their save form, and the help as text.
func TestFilterBarHelpOnlyInPopover(t *testing.T) {
	page := getOK(t, ovServer(t, facetQuery()), "/overview")
	bar := barSection(t, page)
	if n := strings.Count(page, "The keys are project, model"); n != 1 {
		t.Fatalf("the syntax help is in the page %d times", n)
	}
	help := regexp.MustCompile(`<div class="popover ov-help meta" id="ov-filter-help" role="note">[^<]*<code>`)
	if !help.MatchString(bar) || strings.Index(bar, "The keys are project") < strings.Index(bar, `id="ov-filter-help"`) {
		t.Error("the syntax help is not inside the help popover")
	}
	plain := bar[strings.Index(bar, `<div class="ov-plain ov-nojs nojs">`):]
	if strings.Contains(plain, "The keys are") {
		t.Error("the no-script part repeats the help")
	}
	for _, want := range []string{
		`<form class="ov-filter" method="get" action="/overview">`, `<button class="btn" type="submit">Apply</button>`,
		`<p class="tabs ranges">Range: `, `<p class="tabs buckets">Steps of the time charts: `,
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("without the script the page lacks %s", want)
		}
	}
	for _, want := range []string{
		`<form class="ov-dates" method="get" action="/overview">`, `<form class="ov-save" id="ov-save" action="/api/views" method="post">`,
	} {
		if !strings.Contains(bar, want) {
			t.Errorf("without the script the page lacks %s", want)
		}
	}
	for _, id := range []string{"ov-custom", "ov-views", "ov-filter-help"} {
		if regexp.MustCompile(`id="` + id + `"[^>]*\shidden`).MatchString(bar) {
			t.Errorf("%s is hidden in the html; without the script it would be gone", id)
		}
	}
	if !regexp.MustCompile(`(?m)^\.js \.ov-bar:not\(\.ov-live\) \.popover \{ display: none; \}`).MatchString(readStatic(t, "filterbar.css")) {
		t.Error("filterbar.css does not keep the popovers of an unwired bar shut while the script runs")
	}
	if !regexp.MustCompile(`(?m)^\.js \.nojs \{ display: none; \}`).MatchString(readStatic(t, "style.css")) {
		t.Error("style.css does not hide .nojs while the script runs")
	}
}

// TestFilterBarCSS: filterbar.css builds on the tokens: no colour and no size of its own besides 1px and 2px lines.
func TestFilterBarCSS(t *testing.T) {
	css := readStatic(t, "filterbar.css")
	if regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgb|hsl`).MatchString(css) {
		t.Error("filterbar.css names a colour")
	}
	for _, m := range regexp.MustCompile(`\b(\d+)px\b`).FindAllStringSubmatch(css, -1) {
		if m[1] != "1" && m[1] != "2" {
			t.Errorf("filterbar.css uses %spx; use the tokens", m[1])
		}
	}
	if !strings.Contains(css, ".ov-bar:not(.ov-live)") {
		t.Error("without the script the bar should not stick")
	}
}

// TestFilterBarScript drives filterbar.js, ui.js and views.js with node on a small test DOM made of the bar
// the server renders: suggestions of keys and of facet values with counts, Enter, Backspace, the chip's two
// clicks, the red chip, Custom, Steps, Range, and the Views list, removal and save with the token.
func TestFilterBarScript(t *testing.T) {
	src := readStatic(t, "filterbar.js")
	for _, w := range []string{"setQuery", "wavego.ui", "chip-bad", "Backspace", "ov-facets"} {
		if !strings.Contains(src, w) {
			t.Errorf("filterbar.js lacks %q", w)
		}
	}
	if strings.Contains(src, "http://") || strings.Contains(src, "https://") || strings.Contains(src, "innerHTML") {
		t.Error("filterbar.js loads from another host or writes HTML")
	}
	dir := t.TempDir()
	chips := barSection(t, getOK(t, ovServer(t, facetQuery()), "/overview?q="+url.QueryEscape("status:stopped bogus:x")+"&range=30d"))

	f := setup(t)
	q := f.st.Query()
	for _, v := range []core.View{{Name: "mine", Range: "30d"}, {Name: "all of it", Range: "all"}} {
		if err := q.SaveView(v); err != nil {
			t.Fatal(err)
		}
	}
	views := barSection(t, f.page(t, "/overview"))

	files := map[string]string{"chips.html": chips, "views.html": views, "test.js": filterbarNodeTest}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	static, err := filepath.Abs("static")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"chips", "views"} {
		out, err := nodetest.Run(t, "", filepath.Join(dir, "test.js"), static, filepath.Join(dir, mode+".html"), mode)
		if err != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("node %s: %v\n%s", mode, err, out)
		}
	}
}

// TestFilterBarFunctions checks filterbar.js's pure parts with node: terms split and quoted as filterq does.
func TestFilterBarFunctions(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("static", "filterbar.js"))
	if err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require('assert');
const fb = require(process.argv[1]);
assert.deepStrictEqual(fb.split('project:a  -status:"x y" word'), ['project:a', '-status:"x y"', 'word']);
assert.strictEqual(fb.label('-status:stopped'), 'not status: stopped');
assert.strictEqual(fb.label('project:a,b'), 'project: a, b');
assert.strictEqual(fb.label('"two words"'), 'text: two words');
assert.strictEqual(fb.quote('two words', false), '"two words"');
assert.strictEqual(fb.quote('a:b', true), '"a:b"');
assert.strictEqual(fb.quote('plain', false), 'plain');
assert.deepStrictEqual(fb.suggest('pro', {}).map(s => s.label), ['project']);
assert.deepStrictEqual(fb.suggest('pr', {}).map(s => s.label), ['project', 'pr']);
assert.deepStrictEqual(fb.suggest('-st', {}).map(s => s.text), ['-status:']);
assert.strictEqual(fb.suggest('', {}).length, fb.KEYS.length);
assert.deepStrictEqual(fb.suggest('kind:', {}).map(s => s.text), ['kind:plan', 'kind:land', 'kind:integration']);
assert.deepStrictEqual(fb.suggest('project:ot', {project: [{value: 'example-app', count: 3}, {value: 'other app', count: 1}]}).map(s => [s.text, s.count]), [['project:"other app"', 1]]);
assert.deepStrictEqual(fb.suggest('bogus:', {}), []);
assert.deepStrictEqual(fb.addTerms(['a:b'], 'a:b status: word'), ['a:b', 'word']);
assert.deepStrictEqual(fb.flip(['a:b', 'w'], 0), ['-a:b', 'w']);
assert.deepStrictEqual(fb.flip(['-a:b', 'w'], 0), ['w']);
assert.deepStrictEqual(fb.flip(['a:b', 'w'], 1), ['a:b']);
console.log('ok');`
	out, err := nodetest.Run(t, "", "-e", script, path)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// filterbarNodeTest parses the bar's HTML into a small DOM (elements, attributes, text, events that bubble,
// simple selectors), loads ui.js, views.js and filterbar.js on it and drives them.
const filterbarNodeTest = `'use strict';
const assert = require('assert');
const fs = require('fs');
const path = require('path');
const [, , staticDir, htmlFile, mode] = process.argv;

const VOID = new Set(['input', 'meta', 'br', 'img', 'link', 'hr']);
function decode(s) {
  return s.replace(/&(#x[0-9a-f]+|#\d+|amp|lt|gt|quot|apos);/gi, (m, e) => {
    if (e[0] === '#') { return String.fromCodePoint(e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10)); }
    return { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'" }[e.toLowerCase()];
  });
}

class Text { constructor(doc, t) { this.ownerDocument = doc; this.parentNode = null; this.data = t; this.nodeType = 3; }
  get textContent() { return this.data; } }

class El {
  constructor(doc, tag) {
    this.ownerDocument = doc; this.tagName = tag.toUpperCase(); this.nodeType = 1;
    this.attrs = new Map(); this.childNodes = []; this.parentNode = null; this.listeners = {};
    this._value = null;
    const self = this;
    this.classList = {
      contains: c => self.cls().includes(c),
      add: c => { if (!self.cls().includes(c)) { self.setAttribute('class', self.cls().concat(c).join(' ')); } },
      remove: c => { self.setAttribute('class', self.cls().filter(x => x !== c).join(' ')); },
    };
  }
  cls() { return (this.getAttribute('class') || '').split(/\s+/).filter(Boolean); }
  getAttribute(n) { return this.attrs.has(n) ? this.attrs.get(n) : null; }
  setAttribute(n, v) { this.attrs.set(n, String(v)); }
  hasAttribute(n) { return this.attrs.has(n); }
  removeAttribute(n) { this.attrs.delete(n); }
  get id() { return this.getAttribute('id') || ''; } set id(v) { this.setAttribute('id', v); }
  get className() { return this.getAttribute('class') || ''; } set className(v) { this.setAttribute('class', v); }
  get hidden() { return this.hasAttribute('hidden'); } set hidden(v) { if (v) { this.setAttribute('hidden', ''); } else { this.removeAttribute('hidden'); } }
  get type() { return this.getAttribute('type') || ''; } set type(v) { this.setAttribute('type', v); }
  get name() { return this.getAttribute('name') || ''; }
  get value() {
    if (this._value !== null) { return this._value; }
    if (this.tagName === 'SELECT') { const o = this.querySelectorAll('option'); const s = o.find(x => x.hasAttribute('selected')) || o[0]; return s ? s.getAttribute('value') : ''; }
    return this.getAttribute('value') || '';
  }
  set value(v) { this._value = String(v); }
  get children() { return this.childNodes.filter(n => n.nodeType === 1); }
  get firstChild() { return this.childNodes[0] || null; }
  get textContent() { return this.childNodes.map(n => n.textContent).join(''); }
  set textContent(t) { this.childNodes.forEach(n => { n.parentNode = null; }); this.childNodes = []; if (t !== '') { this.appendChild(new Text(this.ownerDocument, String(t))); } }
  appendChild(n) { return this.insertBefore(n, null); }
  insertBefore(n, ref) {
    if (n.parentNode) { n.parentNode.removeChild(n); }
    const i = ref ? this.childNodes.indexOf(ref) : -1;
    if (i < 0) { this.childNodes.push(n); } else { this.childNodes.splice(i, 0, n); }
    n.parentNode = this; return n;
  }
  removeChild(n) {
    // as the DOM does: a node that is not a child throws, so a removal either shrinks the list or stops the test
    const i = this.childNodes.indexOf(n);
    if (i < 0) { throw new Error('removeChild: not a child'); }
    this.childNodes.splice(i, 1); n.parentNode = null; return n;
  }
  contains(o) { for (let x = o; x; x = x.parentNode) { if (x === this) { return true; } } return false; }
  all() { return this.children.flatMap(k => [k].concat(k.all())); }
  matches(sel) { return matches(this, sel); }
  closest(sel) { for (let x = this; x && x.nodeType === 1; x = x.parentNode) { if (matches(x, sel)) { return x; } } return null; }
  querySelectorAll(sel) { return this.all().filter(k => matches(k, sel)); }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  addEventListener(t, fn) { (this.listeners[t] = this.listeners[t] || []).push(fn); }
  focus() { const was = this.ownerDocument.activeElement; this.ownerDocument.activeElement = this; if (was !== this) { fire(this, 'focus', {}, false); } }
}

function compound(el, c) {
  const re = /([a-zA-Z][\w-]*)|#([\w-]+)|\.([\w-]+)|\[([\w-]+)(?:="([^"]*)")?\]/g;
  let m, any = false;
  while ((m = re.exec(c))) {
    any = true;
    if (m[1] && el.tagName !== m[1].toUpperCase()) { return false; }
    if (m[2] && el.id !== m[2]) { return false; }
    if (m[3] && !el.classList.contains(m[3])) { return false; }
    if (m[4] && (!el.hasAttribute(m[4]) || (m[5] !== undefined && el.getAttribute(m[4]) !== m[5]))) { return false; }
  }
  return any;
}
function matches(el, sel) {
  return sel.split(',').some(one => {
    const parts = one.trim().split(/\s+/);
    if (!compound(el, parts[parts.length - 1])) { return false; }
    let i = parts.length - 2;
    for (let x = el.parentNode; x && i >= 0; x = x.parentNode) { if (x.nodeType === 1 && compound(x, parts[i])) { i--; } }
    return i < 0;
  });
}

function fire(target, type, extra, bubbles = true) {
  const ev = Object.assign({ type, target, defaultPrevented: false, stopped: false,
    preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; } }, extra || {});
  for (let x = target; x; x = x.parentNode) {
    (x.listeners[type] || []).slice().forEach(fn => fn.call(x, ev));
    if (!bubbles || ev.stopped) { return ev; }
  }
  return ev;
}

function parse(doc, src) {
  const root = new El(doc, 'body');
  let cur = root;
  const re = /<!--[\s\S]*?-->|<(\/?)([a-zA-Z][\w-]*)((?:\s+[^\s=>\/]+(?:="[^"]*"|='[^']*'|=[^\s>]+)?)*)\s*\/?>|([^<]+)/g;
  let m;
  while ((m = re.exec(src))) {
    if (m[4] !== undefined) { cur.appendChild(new Text(doc, decode(m[4]))); continue; }
    if (!m[2]) { continue; }
    const tag = m[2].toLowerCase();
    if (m[1]) { while (cur !== root && cur.tagName !== tag.toUpperCase()) { cur = cur.parentNode; } if (cur !== root) { cur = cur.parentNode; } continue; }
    const el = new El(doc, tag);
    const ar = /([^\s=]+)(?:="([^"]*)")?/g;
    let a;
    while ((a = ar.exec(m[3]))) { el.setAttribute(a[1], a[2] === undefined ? '' : decode(a[2])); }
    cur.appendChild(el);
    if (!VOID.has(tag)) { cur = el; }
  }
  return root;
}

const doc = { activeElement: null, listeners: {}, parentNode: null, nodeType: 9 };
doc.addEventListener = (t, fn) => { (doc.listeners[t] = doc.listeners[t] || []).push(fn); };
doc.createElement = t => new El(doc, t);
doc.createTextNode = t => new Text(doc, t);
const body = parse(doc, '<meta name="wavego-token" content="tok-1">' + fs.readFileSync(htmlFile, 'utf8'));
body.parentNode = doc;
doc.body = body;
doc.getElementById = id => body.querySelectorAll('#' + id)[0] || null;
doc.querySelectorAll = s => body.querySelectorAll(s);
doc.querySelector = s => body.querySelector(s);

const assigned = [];
const loc = { href: 'http://127.0.0.1:7878/overview?q=status%3Astopped+bogus%3Ax&range=30d&page=2', assign(a) { assigned.push(a); }, reload() { loc.reloaded++; }, reloaded: 0 };
const posts = [];
const hooks = [];
global.window = { location: loc, wavego: { onRefresh(fn) { hooks.push(fn); } } };
global.document = doc;
global.location = loc;
global.fetch = (p, o) => { posts.push({ path: p, headers: o.headers, body: JSON.parse(o.body) }); return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({}) }); };

require(path.join(staticDir, 'ui.js'));
require(path.join(staticDir, 'views.js'));
require(path.join(staticDir, 'filterbar.js'));

const $ = id => doc.getElementById(id);
// listeners counts the document's listeners by type: the scripts' first wiring sets them, a refresh adds none
const listeners = () => Object.keys(doc.listeners).sort().map(t => t + ':' + doc.listeners[t].length).join(' ');
const wiredOnce = listeners();
const bar = $('ov-bar');
assert.ok(bar.classList.contains('ov-live'), 'the bar is live');
bar.querySelectorAll('.ov-js').forEach(e => assert.ok(!e.hidden, 'shown: ' + e.className));
// shown models the page's CSS while the script runs (<html class="js">): [hidden], .js .nojs and
// .js .ov-bar:not(.ov-live) .popover hide an element; the Go test keeps those rules in the stylesheets.
const shown = el => {
  for (let x = el; x && x.nodeType === 1; x = x.parentNode) {
    if (x.hidden || x.classList.contains('nojs')) { return false; }
    if (x.classList.contains('popover')) { const b = x.closest('.ov-bar'); if (b && !b.classList.contains('ov-live')) { return false; } }
  }
  return true;
};
bar.querySelectorAll('.ov-nojs').forEach(e => {
  assert.ok(e.classList.contains('nojs'), 'a no-script part is .nojs: ' + e.className);
  assert.ok(!e.hidden, 'the script does not hide the no-script part itself: ' + e.className);
  assert.ok(!shown(e), 'the CSS hides: ' + e.className);
});
assert.ok(!shown($('ov-filter-help')), 'the help is shut until "?" opens it');
assert.strictEqual(hooks.length, 1, 'filterbar.js registers one refresh hook');
const last = () => { const a = assigned[assigned.length - 1]; assert.ok(a, 'no address loaded'); return new URL(a, 'http://x'); };
const key = (el, k) => fire(el, 'keydown', { key: k });

if (mode === 'chips') {
  const input = $('ov-chip-input'), list = $('ov-suggest'), field = $('ov-chipfield');
  const chips = () => field.querySelectorAll('.chip');
  const options = () => list.querySelectorAll('li').map(li => li.textContent);

  // the chips of q: a plain one and the red one with the server's message
  assert.deepStrictEqual(chips().map(c => c.querySelector('.ov-chip-flip').textContent), ['status: stopped', 'bogus: x']);
  assert.ok(chips()[1].classList.contains('chip-bad'));
  assert.strictEqual(chips()[1].getAttribute('title'), 'There is no key bogus.');
  assert.ok(!chips()[0].classList.contains('chip-bad'));
  chips().forEach(c => c.querySelectorAll('button').forEach(b => assert.ok(b.getAttribute('aria-label'), 'a chip button has a label')));

  // typing pro suggests project; Enter on it goes on with project: and its values with counts
  input.value = 'pro'; fire(input, 'input');
  assert.deepStrictEqual(options(), ['project:key']);
  assert.ok(!list.hidden);
  assert.strictEqual(input.getAttribute('aria-expanded'), 'true');
  key(input, 'ArrowDown');
  assert.strictEqual(input.getAttribute('aria-activedescendant'), 'ov-sug-0');
  key(input, 'Enter');
  assert.strictEqual(input.value, 'project:');
  assert.deepStrictEqual(options(), ['example-app3', 'other-app1']);
  assert.strictEqual(list.querySelectorAll('.facet-count').length, 2);
  assert.strictEqual(assigned.length, 0, 'a key alone loads nothing');
  key(input, 'Escape');
  assert.ok(list.hidden);

  // Enter adds the chip and rewrites q through setQuery; the page goes back to its first page
  input.value = 'project:oth'; fire(input, 'input');
  assert.deepStrictEqual(options(), ['other-app1']);
  key(input, 'Enter');
  assert.strictEqual(last().searchParams.get('q'), 'status:stopped bogus:x project:oth');
  assert.strictEqual(last().searchParams.get('range'), '30d');
  assert.strictEqual(last().searchParams.get('page'), null);
  assert.strictEqual(input.value, '');
  assert.strictEqual(chips().length, 3);

  // a click on a value suggestion adds it
  input.value = 'status:fin'; fire(input, 'input');
  fire(list.querySelector('li span'), 'click');
  assert.strictEqual(last().searchParams.get('q'), 'status:stopped bogus:x project:oth status:finished');

  // a free word is a text chip
  input.value = 'migration'; fire(input, 'input');
  key(input, 'Enter');
  assert.strictEqual(chips()[chips().length - 1].textContent, 'text: migration×');

  // Backspace on the empty field removes the last chip; with text it does nothing
  input.value = 'x'; const n = assigned.length; key(input, 'Backspace'); assert.strictEqual(assigned.length, n);
  input.value = ''; key(input, 'Backspace');
  assert.strictEqual(last().searchParams.get('q'), 'status:stopped bogus:x project:oth status:finished');

  // a click on a chip leaves its runs out, a second click removes it; the × removes at once
  fire(chips()[0].querySelector('.ov-chip-flip'), 'click');
  assert.strictEqual(last().searchParams.get('q'), '-status:stopped bogus:x project:oth status:finished');
  assert.ok(chips()[0].classList.contains('chip-neg'));
  assert.strictEqual(chips()[0].querySelector('.ov-chip-flip').textContent, 'not status: stopped');
  fire(chips()[0].querySelector('.ov-chip-flip'), 'click');
  assert.strictEqual(last().searchParams.get('q'), 'bogus:x project:oth status:finished');
  fire(chips()[0].querySelector('.ov-chip-x'), 'click');
  assert.strictEqual(last().searchParams.get('q'), 'project:oth status:finished');
  fire(chips()[1].querySelector('.ov-chip-x'), 'click');
  fire(chips()[0].querySelector('.ov-chip-x'), 'click');
  assert.strictEqual(last().searchParams.get('q'), null, 'no chip, no q');

  // Range: a preset through setQuery, without from and to
  const r24 = bar.querySelector('#ov-range a[data-value="24h"]');
  const ev = fire(r24, 'click');
  assert.ok(ev.defaultPrevented);
  assert.strictEqual(last().searchParams.get('range'), '24h');

  // Custom opens the date popover; Show loads the two dates without the preset
  const custom = $('ov-custom');
  assert.ok(custom.hidden, 'the dates are a closed popover');
  fire($('ov-custom-btn'), 'click');
  assert.ok(!custom.hidden);
  assert.strictEqual($('ov-custom-btn').getAttribute('aria-expanded'), 'true');
  assert.ok(doc.activeElement === $('ov-from'), 'the focus is in the dates');
  $('ov-from').value = '2026-11-01'; $('ov-to').value = '2026-11-10';
  fire(custom.querySelector('form'), 'submit');
  assert.strictEqual(last().searchParams.get('from'), '2026-11-01');
  assert.strictEqual(last().searchParams.get('to'), '2026-11-10');
  assert.strictEqual(last().searchParams.get('range'), null);
  fire(doc.activeElement, 'keydown', { key: 'Escape' });
  assert.ok(custom.hidden);

  // Steps
  $('ov-bucket').value = 'week'; fire($('ov-bucket'), 'change');
  assert.strictEqual(last().searchParams.get('bucket'), 'week');
  $('ov-bucket').value = 'auto'; fire($('ov-bucket'), 'change');
  assert.strictEqual(last().searchParams.get('bucket'), null);

  // "?" opens the syntax help
  assert.ok($('ov-filter-help').hidden);
  fire($('ov-help-btn'), 'click');
  assert.ok(!$('ov-filter-help').hidden);
  fire($('ov-help-btn'), 'click');
  assert.ok($('ov-filter-help').hidden);

  // A refresh puts back the server's html for the bar (v2.6 SPEC §1 V1): first inside the kept section (a
  // part that changed), then as a new section (the whole main replaced). After the refresh hooks the bar is
  // the new one again: chips, the live parts shown, the no-script parts and the help hidden.
  const served = () => parse(doc, fs.readFileSync(htmlFile, 'utf8')).querySelector('#ov-bar');
  const wired = what => {
    const b = $('ov-bar');
    assert.ok(b.classList.contains('ov-live'), what + ': the bar is live');
    assert.strictEqual(doc.querySelectorAll('#ov-bar').length, 1, what + ': one bar');
    assert.strictEqual(doc.querySelectorAll('#ov-chipfield').length, 1, what + ': one chip field');
    assert.strictEqual(doc.querySelectorAll('#ov-chip-input').length, 1, what + ': one input');
    assert.deepStrictEqual($('ov-chipfield').querySelectorAll('.chip').map(c => c.querySelector('.ov-chip-flip').textContent),
      ['status: stopped', 'bogus: x'], what + ': the chips');
    b.querySelectorAll('.ov-js').forEach(e => assert.ok(shown(e), what + ': shown ' + e.className));
    b.querySelectorAll('.nojs').forEach(e => assert.ok(!shown(e), what + ': hidden ' + e.className));
    ['ov-filter-help', 'ov-views', 'ov-custom', 'ov-suggest'].forEach(id => assert.ok(!shown($(id)), what + ': shut ' + id));
    fire($('ov-help-btn'), 'click');
    assert.ok(shown($('ov-filter-help')), what + ': "?" opens the help');
    fire($('ov-help-btn'), 'click');
    assert.ok(!shown($('ov-filter-help')), what + ': and shuts it');
  };

  // the section kept, its inside replaced; a word being typed survives with the focus
  const typed = $('ov-chip-input');
  typed.focus(); typed.value = 'mig';
  const kept = $('ov-bar');
  kept.childNodes.slice().forEach(n => kept.removeChild(n));
  served().childNodes.slice().forEach(n => kept.appendChild(n));
  assert.ok(!shown(kept.querySelector('.ov-chips')), 'before the hook the server html is unwired');
  hooks.forEach(fn => fn(doc, {}));
  // elements are compared with === and assert.ok: a failing strictEqual would print the whole circular DOM
  assert.ok($('ov-chip-input') !== typed, 'the field is the new one');
  assert.strictEqual($('ov-chip-input').value, 'mig', 'what was typed is kept');
  assert.ok(doc.activeElement === $('ov-chip-input'), 'the focus is kept');
  key($('ov-chip-input'), 'Escape');
  wired('inside replaced');
  hooks.forEach(fn => fn(doc, {}));
  assert.strictEqual($('ov-chipfield').querySelectorAll('.chip').length, 2, 'a second hook does not wire twice');

  // the section replaced whole: before the hook the CSS alone keeps the no-script parts and the help hidden
  const old = $('ov-bar'), fresh = served();
  old.parentNode.insertBefore(fresh, old);
  old.parentNode.removeChild(old);
  assert.ok(!shown($('ov-filter-help')), 'the unwired help is not inline');
  fresh.querySelectorAll('.nojs').forEach(e => assert.ok(!shown(e), 'unwired, hidden: ' + e.className));
  hooks.forEach(fn => fn(doc, {}));
  wired('section replaced');

  // the new field works: a term goes to the address; a click outside shuts its suggestions
  const input2 = $('ov-chip-input');
  input2.value = 'model:opus'; fire(input2, 'input');
  key(input2, 'Enter');
  assert.strictEqual(last().searchParams.get('q'), 'status:stopped bogus:x model:opus');
  input2.value = 'pro'; fire(input2, 'input');
  assert.ok(!$('ov-suggest').hidden);
  fire(doc.body, 'click');
  assert.ok($('ov-suggest').hidden, 'a click outside shuts the suggestions');

  // v2.7 SPEC §3 F1: wiring the bar again adds no document listener. A popover left open on the old bar
  // goes with it: after the refresh neither Escape nor a click outside reaches it, and it is released.
  input2.value = ''; fire(input2, 'input');
  const opened = { btn: $('ov-help-btn'), panel: $('ov-filter-help') };
  fire(opened.btn, 'click');
  assert.ok(!opened.panel.hidden, 'the old help is open');
  const refresh = () => {
    const b = $('ov-bar');
    b.childNodes.slice().forEach(n => b.removeChild(n));
    served().childNodes.slice().forEach(n => b.appendChild(n));
    hooks.forEach(fn => fn(doc, {}));
  };
  refresh();
  const after1 = listeners();
  assert.deepStrictEqual(after1, wiredOnce, 'the first refresh adds no document listener');
  for (let i = 1; i < 50; i++) { refresh(); }
  assert.deepStrictEqual(listeners(), wiredOnce, '50 refreshes add no document listener');
  assert.strictEqual(doc.__wavegoPops.length, 3, 'only the live popovers are kept: custom, views, help');
  // the refresh kept the focus in the field, which shows its suggestions; Escape there bubbles to the document
  const focusBefore = doc.activeElement;
  key($('ov-chip-input'), 'Escape');
  assert.ok(doc.activeElement === focusBefore, 'Escape gave no focus to the replaced button');
  fire(doc.body, 'click');
  assert.ok(!opened.panel.hidden, 'the replaced panel no longer reacts');
  assert.strictEqual(opened.btn.getAttribute('aria-expanded'), 'true', 'nor its button');
  wired('after 50 refreshes');
  // the live popovers still close: Escape gives the focus back to the button, a click outside closes too
  ['ov-help-btn', 'ov-views-btn', 'ov-custom-btn'].forEach(id => {
    const btn = $(id), panel = $(btn.getAttribute('aria-controls'));
    fire(btn, 'click');
    assert.ok(!panel.hidden, id + ': opens');
    const esc = fire(doc.activeElement, 'keydown', { key: 'Escape' });
    assert.ok(esc.defaultPrevented, id + ': Escape is taken');
    assert.ok(panel.hidden, id + ': Escape closes it');
    assert.ok(doc.activeElement === btn, id + ': the focus is back on the button');
    fire(btn, 'click');
    fire(panel.firstChild && panel.firstChild.nodeType === 1 ? panel.firstChild : panel, 'click');
    assert.ok(!panel.hidden, id + ': a click inside keeps it open');
    fire(doc.body, 'click');
    assert.ok(panel.hidden, id + ': a click outside closes it');
    assert.strictEqual(btn.getAttribute('aria-expanded'), 'false', id + ': and its button says so');
  });
} else {
  // Views lists the saved views, each a link that opens it, and removes and saves with the token
  const panel = $('ov-views');
  assert.ok(panel.hidden);
  fire($('ov-views-btn'), 'click');
  assert.ok(!panel.hidden);
  const links = panel.querySelectorAll('.ov-view a');
  assert.deepStrictEqual(links.map(a => a.textContent), ['all of it', 'mine']);
  assert.strictEqual(new URL(links[0].getAttribute('href'), 'http://x').searchParams.get('range'), 'all');
  assert.strictEqual(new URL(links[1].getAttribute('href'), 'http://x').searchParams.get('range'), '30d');
  fire(panel.querySelector('.ov-view-remove[data-name="mine"]'), 'click');
  assert.deepStrictEqual(posts[0], { path: '/api/views/remove', headers: posts[0].headers, body: { name: 'mine' } });
  assert.strictEqual(posts[0].headers['X-Wavego-Token'], 'tok-1');
  $('ov-view-name').value = 'new one';
  const sub = fire($('ov-save'), 'submit');
  assert.ok(sub.defaultPrevented);
  assert.strictEqual(posts[1].path, '/api/views');
  assert.strictEqual(posts[1].body.name, 'new one');
  assert.strictEqual(posts[1].headers['X-Wavego-Token'], 'tok-1');
  // a name saved already asks first
  $('ov-view-name').value = 'mine';
  fire($('ov-save'), 'submit');
  assert.strictEqual(posts.length, 2);
  assert.ok(panel.querySelector('.ov-save-yes'));
}
setTimeout(() => {
  if (mode === 'views') { assert.strictEqual(loc.reloaded, 2, 'the page reloads after a removal and a save'); }
  console.log('ok');
}, 20);
`
