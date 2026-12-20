package web

import (
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// sideQuery is the sample Overview with twelve projects (app-00 to app-11, app-k counted 12-k runs but app-11
// none) and the status facet counted.
func sideQuery() *fakeOvQuery {
	q := sampleQuery()
	q.ov.Projects = nil
	q.ov.Facets = core.EmptyFacets()
	for k := 0; k < 12; k++ {
		p := fmt.Sprintf("app-%02d", k)
		n := 12 - k
		if k == 11 {
			n = 0
		}
		if k != 11 {
			q.ov.Projects = append(q.ov.Projects, p)
		}
		q.ov.Facets["project"] = append(q.ov.Facets["project"], core.FacetValue{Value: p, Count: n, Active: k == 3})
	}
	q.ov.Facets["status"] = []core.FacetValue{{Value: "finished", Count: 9}, {Value: "stopped", Count: 2, Negated: true},
		{Value: "running", Count: 1}}
	return q
}

// sideGroup is the markup of one group of the side panel.
func sideGroup(t *testing.T, body, key string) string {
	t.Helper()
	g := regexp.MustCompile(`<div class="pickers" data-key="` + key + `">[\s\S]*?</div>`).FindString(body)
	if g == "" {
		t.Fatalf("no group %s", key)
	}
	return g
}

// sideValues are the values of a part of a group, in their order, each with its line.
func sideValues(part string) (names []string, lines map[string]string) {
	lines = map[string]string{}
	for _, m := range regexp.MustCompile(`<li class="facet-value[^"]*">.*data-value="([^"]*)".*</li>`).FindAllStringSubmatch(part, -1) {
		names = append(names, m[1])
		lines[m[1]] = m[0]
	}
	return names, lines
}

// TestSidebarFacets shows the side panel on its facets: each value with its count, most first and those at 0
// dimmed and last; the active and the left-out values marked; a group over 8 values showing 8, then "Show
// all" with the others and a search field; each group's number of active values; "only" and "Clear all"
// giving the right address; the filter's terms as chips.
func TestSidebarFacets(t *testing.T) {
	s := ovServer(t, sideQuery())
	parseFilter, toggleTerm = filterq.Parse, filterq.Toggle // the real language; ovServer restores the stand-ins' originals
	body := getOK(t, s, "/overview?range=30d&q="+url.QueryEscape("project:app-03 -status:stopped"))

	g := sideGroup(t, body, "project")
	if !strings.Contains(g, `<summary><h3>Project</h3> <span class="facet-count" title="active values">1</span></summary>`) {
		t.Errorf("the project group should say one value is active:\n%s", g)
	}
	cut := strings.Index(g, `<details class="facet-more">`)
	if cut < 0 || !strings.Contains(g[cut:], "<summary>Show all 12</summary>") {
		t.Fatalf("a group of 12 should end with Show all:\n%s", g)
	}
	first, lines := sideValues(g[:cut])
	more, moreLines := sideValues(g[cut:])
	want := []string{"app-00", "app-01", "app-02", "app-03", "app-04", "app-05", "app-06", "app-07"}
	if strings.Join(first, " ") != strings.Join(want, " ") || strings.Join(more, " ") != "app-08 app-09 app-10 app-11" {
		t.Fatalf("shown %v, then %v", first, more)
	}
	if !regexp.MustCompile(`<input class="field facet-search" type="search" aria-label="Search the Project values"[^>]* hidden>`).MatchString(g) {
		t.Error("a long group has a labelled search field, hidden until the script shows it")
	}
	for k, v := range append(first, more...) {
		line := lines[v] + moreLines[v]
		n := 12 - k
		if k == 11 {
			n = 0
		}
		if !strings.Contains(line, fmt.Sprintf(`<span class="facet-count">%d</span>`, n)) {
			t.Errorf("%s should count %d: %s", v, n, line)
		}
		if strings.Contains(line, "is-zero") != (n == 0) || strings.Contains(line, "is-active") != (v == "app-03") {
			t.Errorf("%s marks: %s", v, line)
		}
		if strings.Contains(line, " checked") != (v == "app-03") {
			t.Errorf("%s checked: %s", v, line)
		}
	}
	// only: just this project, the other terms kept
	m := regexp.MustCompile(`<a class="facet-only" href="([^"]*)" aria-label="only app-05">only</a>`).FindStringSubmatch(lines["app-05"])
	if m == nil {
		t.Fatalf("no only link: %s", lines["app-05"])
	}
	u, _ := url.Parse(html.UnescapeString(m[1]))
	if u.Path != "/overview" || u.Query().Get("q") != "-status:stopped project:app-05" || u.Query().Get("range") != "30d" {
		t.Errorf("only app-05: %s", u)
	}
	// a group of up to 8: all shown, no Show all, no search
	st := sideGroup(t, body, "status")
	if strings.Contains(st, "facet-more") || strings.Contains(st, "facet-search") {
		t.Errorf("a short group needs no Show all:\n%s", st)
	}
	names, sl := sideValues(st)
	if strings.Join(names, " ") != "finished stopped running interrupted cancelled" {
		t.Errorf("status order %v: most first, those at 0 last in their usual order", names)
	}
	if !strings.Contains(sl["stopped"], "is-negated") || !strings.Contains(sl["stopped"], "(left out)") ||
		!strings.Contains(sl["cancelled"], "is-zero") || strings.Contains(sl["running"], "is-zero") {
		t.Errorf("status marks:\n%s", st)
	}
	if !strings.Contains(st, `<h3>Status</h3> <span class="facet-count" title="active values">1</span>`) {
		t.Error("the status group should say one value is active")
	}
	m = regexp.MustCompile(`aria-label="only finished">`).FindStringSubmatch(sl["finished"])
	if m == nil {
		t.Fatal("no only link on finished")
	}
	fm := regexp.MustCompile(`<a class="facet-only" href="([^"]*)"`).FindStringSubmatch(sl["finished"])
	if u, _ := url.Parse(html.UnescapeString(fm[1])); u.Query().Get("q") != "project:app-03 status:finished" {
		t.Errorf("only finished: %s", u)
	}
	// the top: chips and Clear all
	side := body[strings.Index(body, `<aside id="ov-panel"`):strings.Index(body, `</aside>`)]
	if !strings.Contains(side, `<a class="chip chip-neg" href="`) || !strings.Contains(side, `-status:stopped ×</a>`) {
		t.Errorf("the left-out term should be a chip-neg:\n%s", side[:min(len(side), 800)])
	}
	cm := regexp.MustCompile(`<a class="side-clear" href="([^"]*)">Clear all</a>`).FindStringSubmatch(side)
	if cm == nil {
		t.Fatal("no Clear all")
	}
	if u, _ := url.Parse(html.UnescapeString(cm[1])); u.Path != "/overview" || u.Query().Has("q") || u.Query().Get("range") != "30d" {
		t.Errorf("Clear all: %s", u)
	}
	// no filter: no chips, no Clear all, no active numbers
	body = getOK(t, s, "/overview")
	side = body[strings.Index(body, `<aside id="ov-panel"`):strings.Index(body, `</aside>`)]
	if strings.Contains(side, "Clear all") || strings.Contains(side, "active values") {
		t.Error("without a filter the panel has no chips, Clear all or active numbers")
	}
}

// TestSidebarOnlyOtherKeys shows "only" removes every term of its key, asked for or left out, and keeps the
// others and the free words.
func TestSidebarOnlyOtherKeys(t *testing.T) {
	s := ovServer(t, sideQuery())
	parseFilter, toggleTerm = filterq.Parse, filterq.Toggle
	body := getOK(t, s, "/overview?q="+url.QueryEscape("-project:app-01 -project:app-02 model:opus demo"))
	_, lines := sideValues(sideGroup(t, body, "project"))
	m := regexp.MustCompile(`<a class="facet-only" href="([^"]*)"`).FindStringSubmatch(lines["app-04"])
	if u, _ := url.Parse(html.UnescapeString(m[1])); u.Query().Get("q") != "model:opus demo project:app-04" {
		t.Errorf("only app-04: %s", u)
	}
	if termKey(`"a:b"`) != "" || termKey("-Project:x") != "project" || termKey("word") != "" {
		t.Error("termKey")
	}
}

// TestSidebarLook shows the side panel's styles and script: 280px, sticky with its own scroll on a wide
// window, a drawer below 1100px (a media rule and the script's same query), the open state kept with
// wavego.ui.remember, the "only" link reachable by the keyboard, and everything built from the tokens.
func TestSidebarLook(t *testing.T) {
	css := readStatic(t, "sidebar.css")
	for _, re := range []string{
		`#ov-body > \.ov-side \{ flex: 0 0 280px; width: 280px;`,
		`@media \(min-width: 1100px\) \{\s*#ov-body > \.ov-side \{ position: sticky;[^}]*overflow: auto;`,
		`@media \(max-width: 1099px\) \{[^@]*\.ov-side\.drawer \{ position: fixed;`,
		`\.facet-value\.is-zero[^{]*\{ color: var\(--muted\); \}`,
		`\.facet-value:focus-within \.facet-only \{ opacity: 1; \}`,
	} {
		if !regexp.MustCompile(re).MatchString(css) {
			t.Errorf("sidebar.css lacks %s", re)
		}
	}
	if regexp.MustCompile(`#[0-9a-fA-F]{3,6}\b`).MatchString(css) {
		t.Error("sidebar.css should take its colours from the variables of style.css")
	}
	js := readStatic(t, "sidebar.js")
	for _, w := range []string{"'(max-width: 1099px)'", "classList.add('drawer')", "ui.remember", "'Escape'", "wavego.onRefresh",
		"ov-panel-toggle", ".facet-search"} {
		if !strings.Contains(js, w) {
			t.Errorf("sidebar.js lacks %s", w)
		}
	}
	tpl := readTemplate(t, "ov_side.html")
	for _, w := range []string{`id="ov-side-close" aria-label=`, `class="facet-only"`, `class="facet-count"`, `<details class="facet" open>`} {
		if !strings.Contains(tpl, w) {
			t.Errorf("ov_side.html lacks %s", w)
		}
	}
}

// TestSidebarScript drives sidebar.js with ui.js on a small fake document with node: the panel hidden and
// shown by the bar's button and remembered, a narrow window's drawer closed at first and by Escape, a group's
// open state remembered, the search narrowing a long group.
func TestSidebarScript(t *testing.T) {
	ui, _ := filepath.Abs(filepath.Join("static", "ui.js"))
	side, _ := filepath.Abs(filepath.Join("static", "sidebar.js"))
	f := filepath.Join(t.TempDir(), "side_test.js")
	if err := os.WriteFile(f, []byte(sideNodeTest), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", f, ui, side)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const sideNodeTest = `
const assert = require('assert');
const store = {};
Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
  getItem: k => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = String(v); }, removeItem: k => { delete store[k]; } } });
const ui = require(process.argv[2]);
const side = require(process.argv[3]);

function el(tag, attrs, kids) {
  const e = { tagName: tag.toUpperCase(), attrs: {}, children: [], parent: null, listeners: {}, hidden: false, open: false,
    value: '', text: '', style: { props: {}, setProperty(k, v) { this.props[k] = v; } } };
  Object.keys(attrs || {}).forEach(k => {
    if (k === 'hidden' || k === 'open') { e[k] = attrs[k]; } else if (k === 'text') { e.text = attrs[k]; } else { e.attrs[k] = attrs[k]; }
  });
  e.classList = {
    has: c => (e.attrs.class || '').split(/\s+/).includes(c),
    contains(c) { return this.has(c); },
    add: c => { if (!e.classList.has(c)) { e.attrs.class = ((e.attrs.class || '') + ' ' + c).trim(); } },
    remove: c => { e.attrs.class = (e.attrs.class || '').split(/\s+/).filter(x => x && x !== c).join(' '); }
  };
  e.getAttribute = k => (k in e.attrs ? e.attrs[k] : null);
  e.setAttribute = (k, v) => { e.attrs[k] = String(v); };
  e.removeAttribute = k => { delete e.attrs[k]; };
  e.hasAttribute = k => k in e.attrs;
  e.addEventListener = (t, fn) => { (e.listeners[t] = e.listeners[t] || []).push(fn); };
  e.fire = (t, ev) => { ev = Object.assign({ type: t, target: e, preventDefault() {}, stopPropagation() { this.stopped = true; } }, ev || {});
    (e.listeners[t] || []).forEach(fn => fn(ev)); return ev; };
  e.focus = () => { focused = e; };
  e.contains = x => { for (; x; x = x.parent) { if (x === e) { return true; } } return false; };
  e.closest = sel => { for (let x = e; x; x = x.parent) { if (matches(x, sel)) { return x; } } return null; };
  e.all = () => { const out = []; const walk = n => n.children.forEach(c => { out.push(c); walk(c); }); walk(e); return out; };
  e.querySelectorAll = sel => e.all().filter(x => matches(x, sel));
  e.querySelector = sel => e.querySelectorAll(sel)[0] || null;
  Object.defineProperty(e, 'textContent', { get: () => e.text + e.children.map(c => c.textContent).join('') });
  (kids || []).forEach(k => { k.parent = e; e.children.push(k); });
  return e;
}
function matches(x, sel) {
  return sel.split(',').some(one => {
    one = one.trim();
    const notHidden = one.includes(':not([hidden])');
    const m = one.replace(/:not\(\[hidden\]\)/, '').replace(/\[[^\]]*\]/g, '').match(/^([a-z]*)((?:\.[a-z-]+)*)$/);
    if (!m) { return false; }
    if (m[1] && x.tagName !== m[1].toUpperCase()) { return false; }
    if (m[2] && !m[2].split('.').filter(Boolean).every(c => x.classList.has(c))) { return false; }
    if (one.includes('[href]') && !('href' in x.attrs)) { return false; }
    if (notHidden && x.hidden) { return false; }
    return true;
  });
}
let focused = null;
function li(name) { return el('li', { class: 'facet-value' }, [el('a', { class: 'pick', href: '/overview?q=x' }, [el('span', { class: 'facet-name', text: name })])]); }
function page() {
  const toggle = el('button', { id: 'ov-panel-toggle', hidden: true });
  const close = el('button', { id: 'ov-side-close', hidden: true });
  const search = el('input', { class: 'field facet-search', hidden: true });
  const more = el('details', { class: 'facet-more', open: false }, [el('ul', { class: 'facet-values' }, [li('beta-app'), li('gamma')])]);
  const group = el('details', { class: 'facet', open: true }, [el('summary', {}, [el('h3', { text: 'Project' })]), search,
    el('ul', { class: 'facet-values' }, [li('alpha'), li('beta')]), more]);
  const panel = el('aside', { id: 'ov-panel', class: 'panel ov-side' }, [el('div', { class: 'side-head' }, [close]),
    el('div', { class: 'pickers', 'data-key': 'project' }, [group])]);
  const outside = el('p', {});
  const root = el('body', {}, [el('section', { id: 'ov-bar' }, [toggle]), panel, outside]);
  const doc = { listeners: {}, addEventListener(t, fn) { (this.listeners[t] = this.listeners[t] || []).push(fn); },
    fire(t, ev) { (this.listeners[t] || []).forEach(fn => fn(Object.assign({ preventDefault() {} }, ev))); },
    getElementById: id => [root].concat(root.all()).find(x => x.attrs.id === id) || null };
  return { doc, toggle, close, search, more, group, panel, outside };
}
function win(narrow) { return { matchMedia: () => ({ matches: narrow, addEventListener() {} }), getComputedStyle: () => ({ position: 'static' }) }; }

// wide: shown, the button shown; a click hides it and remembers
let p = page();
side.init(p.doc, win(false), ui);
assert.strictEqual(p.panel.hidden, false);
assert.strictEqual(p.toggle.hidden, false);
assert.strictEqual(p.toggle.getAttribute('aria-expanded'), 'true');
assert.strictEqual(p.close.hidden, true);
assert.ok(!p.panel.classList.has('drawer'));
assert.strictEqual(p.search.hidden, false, 'the search field is shown');
p.toggle.fire('click');
assert.strictEqual(p.panel.hidden, true);
assert.strictEqual(store[side.KEY], 'closed');
assert.strictEqual(p.toggle.getAttribute('aria-expanded'), 'false');

// a new page keeps it hidden; a click shows it and forgets
p = page();
side.init(p.doc, win(false), ui);
assert.strictEqual(p.panel.hidden, true, 'remembered closed');
p.toggle.fire('click');
assert.strictEqual(p.panel.hidden, false);
assert.ok(!(side.KEY in store));

// a group closed is remembered
p.group.open = false;
p.group.fire('toggle');
assert.strictEqual(store[side.GROUP + 'project'], 'closed');
p = page();
side.init(p.doc, win(false), ui);
assert.strictEqual(p.group.open, false, 'the group stays closed');
p.group.open = true;
p.group.fire('toggle');
assert.ok(!((side.GROUP + 'project') in store));

// search: only the values that hold the words, Show all opened while searching
const names = () => p.panel.querySelectorAll('.facet-value').filter(x => !x.hidden).map(x => x.textContent);
p.search.value = 'BETA';
p.search.fire('input');
assert.deepStrictEqual(names(), ['beta', 'beta-app']);
assert.strictEqual(p.more.open, true);
p.search.value = '';
p.search.fire('input');
assert.deepStrictEqual(names(), ['alpha', 'beta', 'beta-app', 'gamma']);
assert.strictEqual(p.more.open, false);

// narrow: a drawer, closed at first whatever was remembered, opened by the button, closed by Escape
store[side.KEY] = 'closed';
p = page();
side.init(p.doc, win(true), ui);
assert.ok(p.panel.classList.has('drawer'));
assert.strictEqual(p.panel.hidden, true);
assert.strictEqual(p.close.hidden, false);
p.toggle.fire('click');
assert.strictEqual(p.panel.hidden, false, 'the drawer opens');
assert.ok(p.panel.contains(focused), 'the focus moves into the drawer');
assert.strictEqual(store[side.KEY], 'closed', 'the drawer does not change what the wide window remembers');
p.doc.fire('keydown', { key: 'Escape' });
assert.strictEqual(p.panel.hidden, true, 'Escape closes the drawer');
assert.strictEqual(focused, p.toggle, 'the focus goes back to the button');
p.toggle.fire('click');
p.doc.fire('click', { target: p.outside });
assert.strictEqual(p.panel.hidden, true, 'a click outside closes the drawer');
p.toggle.fire('click');
p.close.fire('click');
assert.strictEqual(p.panel.hidden, true, 'the close button closes the drawer');
console.log('ok');
`
