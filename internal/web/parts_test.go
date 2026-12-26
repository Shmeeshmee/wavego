package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// partsServer is a page server over an empty store with the runs of these projects, and a hidden store.
func partsServer(t *testing.T, projects ...string) *Server {
	t.Helper()
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: runsOf{Store: st, projects: projects}, Token: testToken, Hidden: hidden.Store{Home: home}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// runsOf is a store whose history has one run of each project.
type runsOf struct {
	core.Store
	projects []string
}

func (r runsOf) Runs(core.RunFilter) ([]core.RunSummary, error) {
	var out []core.RunSummary
	for _, p := range r.projects {
		out = append(out, core.RunSummary{ID: "r-" + p, Project: p})
	}
	return out, nil
}

// part draws one part of templates/parts.html with the templates of a page.
func part(t *testing.T, s *Server, name string, data any) string {
	t.Helper()
	tm, err := s.pageTemplate(nil, "templates/error.html")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tm.ExecuteTemplate(&b, name, data); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return b.String()
}

const hostile = `<b>"x'&`

// TestParts shows the HTML of each part, that it is empty where there is nothing to show, and that every text
// is escaped.
func TestParts(t *testing.T) {
	t.Parallel()
	s := partsServer(t, "example-app")
	cls := dotClass(ProjectColor("example-app"))
	esc := func(v string) string { return template.HTMLEscapeString(v) }
	for _, c := range []struct {
		part string
		data any
		want string
	}{
		{"heading", Heading{Project: "example-app", Title: "A merge method", Sub: "v2.27", URL: "/runs/r1"},
			`<span class="heading"><span class="heading-main"><span class="heading-project ` + cls + `"><span class="dot"></span>example-app</span> ` +
				`<a class="heading-title" href="/runs/r1">A merge method</a></span> <span class="heading-sub">v2.27</span></span>`},
		{"heading", Heading{Title: hostile}, `<span class="heading"><span class="heading-main"><span class="heading-title">` + esc(hostile) + `</span></span></span>`},
		{"heading", Heading{Title: "x", URL: "javascript:alert(1)"}, `<span class="heading"><span class="heading-main"><a class="heading-title" href="#ZgotmplZ">x</a></span></span>`},
		{"tabs", []Tab{{Label: "Active", Count: 2, URL: "/flows", Here: true}, {Label: hostile, Count: 1234, URL: "/flows?tab=finished"}, {Label: "All", URL: "/f", NoCount: true}},
			`<nav class="tabs" aria-label="Tabs"><a href="/flows" class="here" aria-current="page">Active <span class="tally">2</span></a>` +
				`<a href="/flows?tab=finished">` + esc(hostile) + ` <span class="tally">1,234</span></a><a href="/f">All</a></nav>`},
		{"tabs", []Tab(nil), ""},
		{"progress", Progress{Done: 6, Running: 2, Failed: 1, Total: 12},
			`<span class="progress-bar" role="img" aria-label="6 of 12 done, 2 running, 1 failed" title="6 of 12 done, 2 running, 1 failed"><svg viewBox="0 0 100 1" preserveAspectRatio="none" aria-hidden="true">` +
				`<rect class="seg-done" x="0.00" y="0" width="50.00" height="1"/><rect class="seg-failed" x="50.00" y="0" width="8.33" height="1"/>` +
				`<rect class="seg-running" x="58.33" y="0" width="16.67" height="1"/></svg></span>`},
		{"progress", Progress{}, ""},
		{"ago", Ago{Text: "2 h ago", Exact: "2026-12-26 12:00:00", At: "2026-12-26T12:00:00Z"},
			`<time class="ago" datetime="2026-12-26T12:00:00Z" title="2026-12-26 12:00:00">2 h ago</time>`},
		{"ago", Ago{}, ""},
		{"status", "finished", `<span class="badge badge-done">finished</span>`},
		{"status", hostile, `<span class="badge badge-muted">` + esc(hostile) + `</span>`},
		{"status", "", ""},
		{"remove", s.removable(hidden.Plan, "example-app", "v1", hostile),
			`<button class="btn btn-quiet btn-small remove js-only" type="button" data-remove="plan" data-project="example-app" data-id="v1" data-title="` + esc(hostile) +
				`" aria-label="Remove ` + esc(hostile) + ` from the board" title="Take it off the board; nothing is deleted">Remove</button>`},
		{"remove", (*Removable)(nil), ""},
		{"remove", nil, ""},
		{"pick", s.removable(hidden.Run, "example-app", "r1", ""),
			`<input class="row-pick js-only" type="checkbox" autocomplete="off" data-pick="run" data-project="example-app" data-id="r1" data-title="r1" aria-label="Pick r1">`},
		{"pick", (*Removable)(nil), ""},
		{"removed", removedOf(hidden.Flow, 4), `<p class="removed-note"><a href="/removed?kind=flow">4 removed</a></p>`},
		{"removed", removedOf(hidden.Flow, 0), ""},
	} {
		if got := part(t, s, c.part, c.data); got != c.want {
			t.Errorf("%s %+v:\n%s\nwant\n%s", c.part, c.data, got, c.want)
		}
	}
	if s := (&Server{}).removable(hidden.Run, "p", "r1", "x"); s != nil {
		t.Errorf("a page that cannot remove things gives a button: %+v", s)
	}
}

// TestPartsKeepTheirNames: no page's own template takes the name of a part, which would replace it.
func TestPartsKeepTheirNames(t *testing.T) {
	t.Parallel()
	files, err := templateFS.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Name() == "parts.html" {
			continue
		}
		src := readTemplate(t, f.Name())
		for _, p := range []string{"heading", "tabs", "progress", "ago", "status", "remove", "removed", "pick"} {
			if strings.Contains(src, `{{define "`+p+`"}}`) {
				t.Errorf("%s defines %q, a shared part of parts.html", f.Name(), p)
			}
		}
	}
	if strings.Contains(readTemplate(t, "parts.html"), "style=\"") {
		t.Error("a part has a style attribute")
	}
}

// TestProgressStaysInItsBar: counts past the total are cut at the end of the bar.
func TestProgressStaysInItsBar(t *testing.T) {
	t.Parallel()
	got := Progress{Done: 3, Running: 9, Failed: 9, Total: 4}.Parts()
	want := []barPart{{"done", "0.00", "75.00"}, {"failed", "75.00", "25.00"}}
	if !slices.Equal(got, want) {
		t.Errorf("parts %v, want %v", got, want)
	}
}

// TestAgo shows the words of a time at each distance, in the page's zone, and that the JSON has no words.
func TestAgo(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("test", 2*3600)
	now := time.Date(2026, 12, 26, 15, 30, 0, 0, loc)
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Time{}, ""},
		{now, "just now"}, {now.Add(20 * time.Second), "just now"}, {now.Add(-59 * time.Second), "just now"},
		{now.Add(-3 * time.Minute), "3 min ago"}, {now.Add(-59*time.Minute - 59*time.Second), "59 min ago"},
		{now.Add(-2 * time.Hour), "2 h ago"}, {now.Add(-15 * time.Hour), "15 h ago"},
		{time.Date(2026, 12, 25, 14, 5, 0, 0, loc), "yesterday 14:05"},
		{time.Date(2026, 12, 24, 23, 59, 0, 0, loc), "24 Dec"},
		{time.Date(2025, 12, 24, 1, 0, 0, 0, loc), "24 Dec 2025"},
		{now.Add(2 * time.Hour), "26 Dec 17:30"},
	} {
		if got := agoAt(c.at.UTC(), now.UTC(), loc); got.Text != c.want && !(c.at.IsZero() && got == (Ago{})) {
			t.Errorf("%v: %q, want %q", c.at, got.Text, c.want)
		}
	}
	// just past midnight, two hours ago is still "2 h ago"
	if got := agoAt(time.Date(2026, 12, 25, 23, 0, 0, 0, loc), time.Date(2026, 12, 26, 1, 0, 0, 0, loc), loc); got.Text != "2 h ago" {
		t.Errorf("over midnight: %q", got.Text)
	}
	b, _ := json.Marshal(agoAt(now.Add(-time.Hour), now, loc))
	if string(b) != `{"exact":"2026-12-26 14:30:00","at":"2026-12-26T14:30:00+02:00"}` {
		t.Errorf("JSON %s", b)
	}
}

// collidingNames are seven project names, the first four of one hashed colour.
func collidingNames(t *testing.T) []string {
	t.Helper()
	want := ProjectColor("example-app")
	names := []string{"example-app"}
	for i := 0; len(names) < 4; i++ {
		if n := fmt.Sprintf("app-%d", i); ProjectColor(n) == want {
			names = append(names, n)
		}
	}
	for i := 0; len(names) < 7; i++ {
		if n := fmt.Sprintf("other-%d", i); ProjectColor(n) != want {
			names = append(names, n)
		}
	}
	return names
}

// TestProjectColorsNeverShared: seven projects, four of which collide by hash, get seven colours, whatever their
// order; past twelve they repeat; the pages, the meta tag and the script all give the same ones.
func TestProjectColorsNeverShared(t *testing.T) {
	t.Parallel()
	names := collidingNames(t)
	got := ProjectColors(names)
	used := map[string]bool{}
	for _, n := range names {
		used[got[n]] = true
	}
	if len(got) != 7 || len(used) != 7 || used[""] {
		t.Fatalf("seven projects get %d colours: %v", len(used), got)
	}
	back := slices.Clone(names)
	slices.Reverse(back)
	if again := ProjectColors(append(back, names[0])); fmt.Sprint(again) != fmt.Sprint(got) {
		t.Errorf("another order gives other colours: %v and %v", again, got)
	}
	if one := ProjectColors([]string{"example-app"}); one["example-app"] != ProjectColor("example-app") {
		t.Errorf("a lone project does not keep its hashed colour: %v", one)
	}
	per := map[string]int{}
	for _, c := range ProjectColors(lookNames()[:24]) {
		per[c]++
	}
	for c, n := range per {
		if n != 2 || len(per) != 12 {
			t.Errorf("24 projects: %s is used %d times, of %d colours", c, n, len(per))
		}
	}

	s := partsServer(t, names...)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/removed", nil))
	_, meta, _ := strings.Cut(rec.Body.String(), `<meta name="wavego-colors" content="`)
	meta, _, _ = strings.Cut(meta, `"`)
	meta = strings.NewReplacer("&#34;", `"`, "&amp;", "&").Replace(meta)
	var want []string
	for _, n := range append(slices.Clone(names), "unknown-app") {
		c := s.color(n)
		want = append(want, c)
		if n != "unknown-app" && c != got[n] {
			t.Errorf("%s: the server's colour %s, want %s", n, c, got[n])
		}
		if h := part(t, s, "heading", Heading{Project: n, Title: "x"}); !strings.Contains(h, `heading-project `+dotClass(c)+`"`) {
			t.Errorf("%s: the heading has another colour: %s", n, h)
		}
	}
	out := runNode(t, `const { wavego, setColors } = require(process.argv[2]);
setColors(process.argv[3]);
console.log(JSON.parse(process.argv[4]).map(n => wavego.color(n)).join(','));
setColors('not json');
if (!/^#/.test(wavego.color('constructor'))) { throw new Error('no colour'); }`, meta, mustJSON(t, append(slices.Clone(names), "unknown-app")))
	if out != strings.Join(want, ",") {
		t.Errorf("the script's colours\n%s\nwant\n%s\nfrom %s", out, strings.Join(want, ","), meta)
	}
}

// TestScriptKeepsTimes: the script moves the words of the times with the clock, and a refresh does not replace a
// section for them.
func TestScriptKeepsTimes(t *testing.T) {
	t.Parallel()
	out := runNode(t, `const assert = require('assert');
const { agoText, keepTimes, swapParts, remember } = require(process.argv[2]);
const now = Date.parse('2026-12-26T15:30:00Z'), at = m => now - m * 60000;
assert.strictEqual(agoText(at(0), now, ''), 'just now');
assert.strictEqual(agoText(at(3), now, ''), '3 min ago');
assert.strictEqual(agoText(at(125), now, ''), '2 h ago');
assert.strictEqual(agoText(at(1500), now, '2026-12-25 14:30:00'), '2026-12-25');
const el = (m, text) => ({ textContent: text, getAttribute: k => k === 'datetime' ? new Date(at(m)).toISOString() : '2026-12-01 10:00:00' });
const els = [el(5, '3 min ago'), el(5000, '24 Dec'), el(1, 'just now')];
keepTimes({ querySelectorAll: () => els }, now);
assert.deepStrictEqual(els.map(e => e.textContent), ['5 min ago', '24 Dec', '1 min ago']);
const time = (w, rest) => '<p><time class="ago" datetime="x" title="y">' + w + '</time>' + rest + '</p>';
const main = html => ({ children: [{ id: 'a', innerHTML: html, querySelectorAll: () => [] }] });
const cur = main(time('3 min ago', 'one')), served = {};
remember(cur, served);
assert.strictEqual(swapParts(cur, main(time('4 min ago', 'one')), served).length, 0);
assert.strictEqual(swapParts(cur, main(time('4 min ago', 'two')), served).length, 1);
console.log('ok');`)
	if out != "ok" {
		t.Fatal(out)
	}
}

// brokenHidden is a hidden store that does not read.
type brokenHidden struct{ Hidden }

func (brokenHidden) Load() (hidden.Set, error) { return hidden.Set{}, fmt.Errorf("no such disk") }

// TestHiddenSet: what the store has; empty without a store and when it does not read.
func TestHiddenSet(t *testing.T) {
	t.Parallel()
	s := partsServer(t)
	it := hidden.Item{Kind: hidden.Run, ID: "r1"}
	if err := s.hidden.Hide(time.Now(), "page", hidden.Entry{Item: it, Title: hostile}); err != nil {
		t.Fatal(err)
	}
	if !s.hiddenSet().Has(it) {
		t.Error("the removed run is not in the set")
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/removed", nil))
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, template.HTMLEscapeString(hostile)) || strings.Contains(body, hostile) {
		t.Errorf("/removed: %d\n%s", rec.Code, body)
	}
	for _, h := range []Hidden{nil, brokenHidden{}} {
		s.hidden = h
		if s.hiddenSet().Has(it) || len(s.hiddenSet().List()) != 0 {
			t.Errorf("%T: the set is not empty", h)
		}
	}
}

// TestV28Routes: every route of v2.28 is registered; its writes need the page's token.
func TestV28Routes(t *testing.T) {
	t.Parallel()
	s := partsServer(t)
	for _, p := range []string{"GET /removed", "GET /api/removed", "POST /api/hidden", "POST /api/questions/confirm",
		"GET /reports", "GET /reports/{project}/{id}", "GET /api/reports"} {
		if !slices.Contains(s.routes, p) {
			t.Errorf("no route %s", p)
		}
		method, path, _ := strings.Cut(p, " ")
		if method == http.MethodPost {
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, httptest.NewRequest(method, "http://127.0.0.1:7878"+path, strings.NewReader("{}")))
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s without the token: %d", p, rec.Code)
			}
		}
	}
	for path, css := range map[string]string{"/": "queue.css", "/flows": "flows.css"} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if head, _, _ := strings.Cut(rec.Body.String(), "</head>"); !strings.Contains(head, `href="/static/`+css+`"`) {
			t.Errorf("%s does not load %s", path, css)
		}
	}
}

// TestPageWidth: the Overview asks for the full width, a reading page does not, and the stylesheet caps the
// children of main at --page, but for a section with the class wide.
func TestPageWidth(t *testing.T) {
	t.Parallel()
	s := partsServer(t)
	for path, wide := range map[string]bool{"/overview": true, "/": false, "/settings": false} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if got := strings.Contains(rec.Body.String(), " data-wide>"); got != wide {
			t.Errorf("%s: full width %v, want %v", path, got, wide)
		}
	}
	if !strings.Contains(readStatic(t, "style.css"), "body:not([data-wide]) main > :not(.wide) { width: min(100%, var(--page)); margin-left: auto; margin-right: auto; }") {
		t.Error("style.css does not cap a reading page at --page")
	}
}
