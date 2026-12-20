package web

import (
	"html/template"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// The pager of v2.4 (SPEC §3): the sizes with the current one marked, "1–25 of 37", the page links keeping
// the address's other parameters, no pager when every row fits the smallest size, and pager.js applying the
// remembered size.

func renderPager(t *testing.T, p Pager) string {
	t.Helper()
	tp := template.Must(template.New("t").Funcs(funcs).ParseFS(templateFS, "templates/pager.html"))
	var b strings.Builder
	if err := tp.ExecuteTemplate(&b, "pager", p); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

var pagerHref = regexp.MustCompile(`<a href="([^"]*)"[^>]*>([^<]*)</a>`)

// pagerLinks are the pager's links by their text, their addresses unescaped and parsed.
func pagerLinks(t *testing.T, html string) map[string]url.Values {
	t.Helper()
	m := map[string]url.Values{}
	for _, s := range pagerHref.FindAllStringSubmatch(html, -1) {
		href := strings.ReplaceAll(s[1], "&amp;", "&")
		if !strings.HasPrefix(href, "?") {
			t.Fatalf("link %q is not an address of the page", href)
		}
		v, err := url.ParseQuery(href[1:])
		if err != nil {
			t.Fatal(err)
		}
		m[s[2]] = v
	}
	return m
}

// TestPagerSized shows the pager for 37 rows at 10 and at 25 a page: the sizes with the current one marked,
// the range, the page links, and every link keeping the address's other parameters and the other tables'
// per_ and page_.
func TestPagerSized(t *testing.T) {
	const others = "sort=cost&q=status%3Afinished&per_tools=50&page_tools=2&page_memory=3"
	keep := func(t *testing.T, name string, v url.Values) {
		t.Helper()
		for k, want := range map[string]string{"sort": "cost", "q": "status:finished", "per_tools": "50", "page_tools": "2", "page_memory": "3"} {
			if v.Get(k) != want {
				t.Errorf("link %s: %s=%q, want %q (%s)", name, k, v.Get(k), want, v.Encode())
			}
		}
	}

	// 37 rows at 10 a page, the second page.
	p := newPagerAt(t, "/runs/x?"+others+"&per_checks=10&page_checks=2", "checks", 25, 37)
	html := renderPager(t, p)
	for _, w := range []string{
		`data-per-param="per_checks"`, `data-page-param="page_checks"`, `data-per="10"`, `data-from="10"`,
		`Rows: <strong aria-current="true">10</strong> · <a href=`,
		`<span>11–20 of 37</span>`,
		`<strong aria-current="page">2</strong>`,
		`&larr; previous</a>`, `next &rarr;</a>`,
	} {
		if !strings.Contains(html, w) {
			t.Errorf("37 rows at 10: lacks %s\n%s", w, html)
		}
	}
	links := pagerLinks(t, html)
	for name, want := range map[string]map[string]string{
		"25":              {"per_checks": "", "page_checks": ""},
		"50":              {"per_checks": "50", "page_checks": ""},
		"100":             {"per_checks": "100", "page_checks": ""},
		"1":               {"per_checks": "10", "page_checks": ""},
		"3":               {"per_checks": "10", "page_checks": "3"},
		"4":               {"per_checks": "10", "page_checks": "4"},
		"&larr; previous": {"per_checks": "10", "page_checks": ""},
		"next &rarr;":     {"per_checks": "10", "page_checks": "3"},
	} {
		v, ok := links[name]
		if !ok {
			t.Errorf("37 rows at 10: no link %q in\n%s", name, html)
			continue
		}
		keep(t, name, v)
		for k, w := range want {
			if v.Get(k) != w {
				t.Errorf("link %s: %s=%q, want %q", name, k, v.Get(k), w)
			}
		}
	}
	if _, ok := links["10"]; ok {
		t.Errorf("the current size is a link:\n%s", html)
	}
	if _, ok := links["2"]; ok {
		t.Errorf("the current page is a link:\n%s", html)
	}

	// 37 rows at 25, the default: the first page.
	p = newPagerAt(t, "/runs/x?"+others, "checks", 25, 37)
	html = renderPager(t, p)
	for _, w := range []string{`Rows: <a href=`, `<strong aria-current="true">25</strong>`, `<span>1–25 of 37</span>`, `<strong aria-current="page">1</strong>`, `next &rarr;</a>`} {
		if !strings.Contains(html, w) {
			t.Errorf("37 rows at 25: lacks %s\n%s", w, html)
		}
	}
	if strings.Contains(html, "previous") {
		t.Errorf("the first page links a previous one:\n%s", html)
	}
	links = pagerLinks(t, html)
	for name, want := range map[string]map[string]string{
		"10": {"per_checks": "10", "page_checks": ""},
		"50": {"per_checks": "50", "page_checks": ""},
		"2":  {"per_checks": "", "page_checks": "2"},
	} {
		keep(t, name, links[name])
		for k, w := range want {
			if links[name].Get(k) != w {
				t.Errorf("link %s: %s=%q, want %q", name, k, links[name].Get(k), w)
			}
		}
	}

	// A page with one table: per and page.
	html = renderPager(t, newPagerAt(t, "/?per=10&page=4&sort=cost", "", 25, 37))
	for _, w := range []string{`data-per-param="per"`, `data-page-param="page"`, `<span>31–37 of 37</span>`, `href="?page=3&amp;per=10&amp;sort=cost"`} {
		if !strings.Contains(html, w) {
			t.Errorf("one table: lacks %s\n%s", w, html)
		}
	}

	// Every row on one page at the size chosen: the sizes and the range, no page links.
	html = renderPager(t, newPagerAt(t, "/", "runs", 25, 20))
	if !strings.Contains(html, "<span>1–20 of 20</span>") || strings.Contains(html, "next") || strings.Contains(html, `aria-current="page"`) {
		t.Errorf("20 rows at 25:\n%s", html)
	}
	// Thousands: the range and the total grouped.
	html = renderPager(t, newPagerAt(t, "/?per_runs=100&page_runs=12", "runs", 25, 1234))
	if !strings.Contains(html, "<span>1,101–1,200 of 1,234</span>") {
		t.Errorf("1234 rows:\n%s", html)
	}
}

// TestPagerSizedNone shows no pager when every row fits the smallest size, whatever the size chosen.
func TestPagerSizedNone(t *testing.T) {
	for _, c := range []struct {
		target string
		total  int
	}{{"/?per_runs=10", 8}, {"/", 8}, {"/?per_runs=100", 10}, {"/", 0}} {
		if html := renderPager(t, newPagerAt(t, c.target, "runs", 25, c.total)); html != "" {
			t.Errorf("%d rows at %s: %q", c.total, c.target, html)
		}
	}
	if html := renderPager(t, newPagerAt(t, "/", "runs", 25, 11)); !strings.Contains(html, "1–11 of 11") {
		t.Errorf("11 rows: %q", html)
	}
}

// TestPagerPageLinks shows the page links of a long table: the first, the last and the ones beside the
// current, a gap where pages are left out.
func TestPagerPageLinks(t *testing.T) {
	text := func(p Pager) string {
		var s []string
		for _, l := range p.PageLinks() {
			if l.Current {
				s = append(s, "["+l.Text+"]")
			} else {
				s = append(s, l.Text)
			}
		}
		return strings.Join(s, " ")
	}
	for _, c := range []struct {
		target string
		total  int
		want   string
	}{
		{"/?per=10&page=2", 37, "1 [2] 3 4"},
		{"/?per=10&page=1", 70, "[1] 2 3 4 5 6 7"},
		{"/?per=10&page=1", 200, "[1] 2 … 20"},
		{"/?per=10&page=10", 200, "1 … 9 [10] 11 … 20"},
		{"/?per=10&page=3", 200, "1 2 [3] 4 … 20"},
		{"/?per=10&page=20", 200, "1 … 19 [20]"},
		{"/?per=10", 10, ""},
	} {
		if got := text(newPagerAt(t, c.target, "", 25, c.total)); got != c.want {
			t.Errorf("%s of %d: %q, want %q", c.target, c.total, got, c.want)
		}
	}
}

// TestPagerScript drives pager.js with ui.js on a small fake document with node: a remembered size applied
// once when the address has none, every table at once; the address winning when it has one; a remembered
// size equal to the one shown, or not a size, changing nothing; a click on a size link remembering it.
func TestPagerScript(t *testing.T) {
	ui, _ := filepath.Abs(filepath.Join("static", "ui.js"))
	pg, _ := filepath.Abs(filepath.Join("static", "pager.js"))
	f := filepath.Join(t.TempDir(), "pager_test.js")
	if err := os.WriteFile(f, []byte(pagerNodeTest), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", f, ui, pg)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const pagerNodeTest = `
const assert = require('assert');
let store = {};
Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: {
  getItem: k => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = String(v); }, removeItem: k => { delete store[k]; } } });
const loads = [];
globalThis.location = { href: '', pathname: '/', assign: a => loads.push(a) };
const ui = require(process.argv[2]);
const pager = require(process.argv[3]);

function el(attrs) {
  return { getAttribute: k => (k in attrs ? attrs[k] : null), closest: () => null };
}
function doc(els) { return { querySelectorAll: () => els }; }
function at(href) {
  const u = new URL(href, 'http://127.0.0.1:7878');
  location.href = u.href; location.pathname = u.pathname;
  loads.length = 0;
}
const tools = el({ 'data-table': 'tools', 'data-per-param': 'per_tools', 'data-page-param': 'page_tools', 'data-per': '25', 'data-from': '50' });
const checks = el({ 'data-table': 'checks', 'data-per-param': 'per_checks', 'data-page-param': 'page_checks', 'data-per': '25', 'data-from': '0' });

// Nothing remembered: nothing happens.
at('/runs/x/1.1?sort=cost');
assert.strictEqual(pager.apply(doc([tools, checks]), location, ui), null);
assert.deepStrictEqual(loads, []);

// Remembered sizes, the address with none: applied once for both tables, the first row kept in view.
store = { 'wavego.pager.per.tools': '10', 'wavego.pager.per.checks': '50' };
at('/runs/x/1.1?sort=cost&page_tools=3');
pager.apply(doc([tools, checks]), location, ui);
assert.strictEqual(loads.length, 1, 'one load: ' + loads);
const u = new URL(loads[0], 'http://127.0.0.1:7878');
assert.strictEqual(u.pathname, '/runs/x/1.1');
assert.strictEqual(u.searchParams.get('sort'), 'cost');
assert.strictEqual(u.searchParams.get('per_tools'), '10');
assert.strictEqual(u.searchParams.get('page_tools'), '6');
assert.strictEqual(u.searchParams.get('per_checks'), '50');
assert.strictEqual(u.searchParams.has('page_checks'), false);

// The address has the size: it wins, for that table only.
at('/runs/x/1.1?per_tools=100&sort=cost');
const tools100 = el({ 'data-table': 'tools', 'data-per-param': 'per_tools', 'data-page-param': 'page_tools', 'data-per': '100', 'data-from': '0' });
pager.apply(doc([tools100, checks]), location, ui);
assert.strictEqual(loads.length, 1);
const w = new URL(loads[0], 'http://127.0.0.1:7878');
assert.strictEqual(w.searchParams.get('per_tools'), '100');
assert.strictEqual(w.searchParams.get('per_checks'), '50');
at('/runs/x/1.1?per_tools=100&per_checks=10');
assert.strictEqual(pager.apply(doc([tools100, checks]), location, ui), null);
assert.deepStrictEqual(loads, []);

// After the load the address has the sizes: nothing more happens.
at('/runs/x/1.1?sort=cost&per_tools=10&page_tools=6&per_checks=50');
const tools10 = el({ 'data-table': 'tools', 'data-per-param': 'per_tools', 'data-page-param': 'page_tools', 'data-per': '10', 'data-from': '50' });
const checks50 = el({ 'data-table': 'checks', 'data-per-param': 'per_checks', 'data-page-param': 'page_checks', 'data-per': '50', 'data-from': '0' });
assert.strictEqual(pager.apply(doc([tools10, checks50]), location, ui), null);

// A remembered size equal to the one shown, or not a size: nothing.
store = { 'wavego.pager.per.tools': '25', 'wavego.pager.per.checks': '7' };
at('/runs/x/1.1');
assert.strictEqual(pager.apply(doc([tools, checks]), location, ui), null);
assert.deepStrictEqual(loads, []);

// A page with one table remembers by its path.
const one = el({ 'data-table': '', 'data-per-param': 'per', 'data-page-param': 'page', 'data-per': '25', 'data-from': '0' });
at('/compare?runs=a,b');
assert.strictEqual(pager.key(one, location), 'wavego.pager.per./compare');
store = { 'wavego.pager.per./compare': '100' };
pager.apply(doc([one]), location, ui);
assert.strictEqual(loads.length, 1);
assert.strictEqual(new URL(loads[0], 'http://127.0.0.1:7878').searchParams.get('per'), '100');

// A click on a size link remembers it.
store = {};
at('/runs/x/1.1');
const link = { getAttribute: k => (k === 'data-size' ? '50' : null), closest: s => (s === 'a[data-size]' ? link : tools) };
pager.onClick({ target: link }, location, ui);
assert.strictEqual(store['wavego.pager.per.tools'], '50');
pager.onClick({ target: { closest: () => null } }, location, ui);
assert.deepStrictEqual(Object.keys(store), ['wavego.pager.per.tools']);
console.log('ok');
`
