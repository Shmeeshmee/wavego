package e2e

// The end-to-end checks of docs/v2.2 (the page's layout): after a seeded run every page loads with the
// shared classes and loads nothing from another host; every control of the Overview has a name a screen
// reader reads and is reached by the keyboard; with the script off (the HTML alone) the filter, the range,
// the steps, the saved views and the panel's links still change what the page shows; the README describes
// the bar, the side panel and the chart cards.

import (
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// seededPage runs the harness's plan to the end with costs, and with second a second plan after it, saves one
// view and serves the page. It returns the harness, the page's address and the ids of the runs.
func seededPage(t *testing.T, second bool) (*Harness, string, []string) {
	t.Helper()
	h := New(t)
	for _, b := range Batches {
		for _, p := range b {
			h.Script(p, costedPkg(p))
		}
	}
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	st, _ := state(t, h)
	ids := []string{st.ID}
	if second {
		ids = append(ids, secondRun(t, h, st.ID))
	}
	base := h.Serve()
	view := `{"name": "` + v22View + `", "query": "status:finished", "range": "30d"}`
	if code, body := postPage(t, base+"/api/views", token(t, base), view); code != http.StatusOK {
		t.Fatalf("saving a view: %d %s", code, body)
	}
	return h, base, ids
}

const v22View = "finished-month"

var (
	startTag  = regexp.MustCompile(`(?is)<([a-z][a-z0-9]*)\b((?:[^>"']|"[^"]*"|'[^']*')*)>`)
	attrPair  = regexp.MustCompile(`(?is)([a-z][a-z0-9_:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?`)
	anyTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	classWord = regexp.MustCompile(`\S+`)
)

// tag is one start tag of a page: its name, its attributes, where it starts and where it ends.
type tag struct {
	name       string
	attrs      map[string]string
	start, end int
}

// tags returns every start tag of body, with its attributes unescaped.
func tags(body string) []tag {
	var out []tag
	for _, m := range startTag.FindAllStringSubmatchIndex(body, -1) {
		tg := tag{name: strings.ToLower(body[m[2]:m[3]]), attrs: map[string]string{}, start: m[0], end: m[1]}
		for _, a := range attrPair.FindAllStringSubmatch(body[m[4]:m[5]], -1) {
			v := a[2] + a[3] + a[4]
			tg.attrs[strings.ToLower(a[1])] = html.UnescapeString(v)
		}
		out = append(out, tg)
	}
	return out
}

// has reports whether the tag has the attribute.
func (tg tag) has(a string) bool { _, ok := tg.attrs[a]; return ok }

// hasClass reports whether the tag's class attribute holds the class c.
func (tg tag) hasClass(c string) bool {
	for _, w := range classWord.FindAllString(tg.attrs["class"], -1) {
		if w == c {
			return true
		}
	}
	return false
}

// inner returns the text of an element without nesting of its own kind (a, button, label, summary): from the
// end of its start tag to its closing tag, tags left out.
func inner(body string, tg tag) string {
	rest := body[tg.end:]
	i := strings.Index(strings.ToLower(rest), "</"+tg.name+">")
	if i < 0 {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(anyTag.ReplaceAllString(rest[:i], " ")))
}

// classesOf returns every class named on the page.
func classesOf(body string) map[string]bool {
	out := map[string]bool{}
	for _, tg := range tags(body) {
		for _, w := range classWord.FindAllString(tg.attrs["class"], -1) {
			out[w] = true
		}
	}
	return out
}

// TestE2EPagesV22: every page loads, loads nothing from another host, links the shared stylesheet and the
// small script, marks its place in the navigation, and has the classes of the new layout.
func TestE2EPagesV22(t *testing.T) {
	fullSet(t)
	t.Parallel()
	_, base, ids := seededPage(t, true)
	id := ids[0]
	pages := map[string][]string{
		"/":                                 {"data-table", "num"},
		"/overview?range=all":               {"toolbar", "seg", "chipfield", "popover", "facet", "facet-value", "facet-count", "grid-cards", "card-label", "card-value", "grid-charts", "chart-card", "data-table"},
		"/runs/" + id:                       {"grid-cards", "run-cards", "data-table", "badge"},
		"/runs/" + id + "/1.1":              {"grid-cards", "data-table", "report-column"},
		"/compare?a=" + id + "&b=" + ids[1]: {"data-table"},
		"/settings":                         {"data-table"},
		"/runs/" + id + "/1.1/containers":   nil,
		"/overview?range=all&q=status:bad":  {"toolbar", "problems"},
	}
	var paths []string
	for p := range pages {
		paths = append(paths, p)
	}
	checkPages(t, base, paths)
	nav := map[string]string{"/": "Queue", "/overview?range=all": "Overview", "/settings": "Settings"}
	for p, want := range pages {
		code, resp, body := Get(t, base+p)
		if code != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%s: %d %s", p, code, resp.Header.Get("Content-Type"))
			continue
		}
		if strings.HasSuffix(p, "/containers") {
			continue // a fragment, put into the run and package pages
		}
		for _, link := range []string{`href="/static/style.css"`, `src="/static/ui.js"`} {
			if !strings.Contains(body, link) {
				t.Errorf("%s has no %s", p, link)
			}
		}
		if p != "/overview?range=all" && !strings.HasPrefix(p, "/overview") && !strings.Contains(body, `href="/static/pages.css"`) {
			t.Errorf("%s does not link /static/pages.css", p)
		}
		if label, ok := nav[p]; ok && !regexp.MustCompile(`aria-current="page">`+label+`</a>`).MatchString(body) {
			t.Errorf("%s does not mark %s as the current page in the navigation", p, label)
		}
		have := classesOf(body)
		for _, c := range want {
			if !have[c] {
				t.Errorf("%s has no element of the class %q", p, c)
			}
		}
	}
	// Every stylesheet and script the pages name is served, and none loads from another host.
	for _, a := range []string{"style.css", "pages.css", "filterbar.css", "sidebar.css", "overview.css", "ui.js", "filterbar.js", "sidebar.js", "overview.js", "views.js"} {
		code, _, body := Get(t, base+"/static/"+a)
		if code != http.StatusOK {
			t.Errorf("/static/%s: %d", a, code)
		}
		for _, bad := range []string{"url(http", "url(//", "@import", "https://", "http://"} {
			if strings.Contains(body, bad) {
				t.Errorf("/static/%s contains %q", a, bad)
			}
		}
	}
}

// TestE2EOverviewLabels: every control of the Overview, shown or hidden until the script runs, has a name a
// screen reader reads (a label, aria-label or aria-labelledby, or its own text), and the keyboard reaches it:
// no positive tabindex, and a control taken out of the tab order is hidden from a screen reader too.
func TestE2EOverviewLabels(t *testing.T) {
	fullSet(t)
	t.Parallel()
	_, base, _ := seededPage(t, false)
	for _, p := range []string{"/overview?range=all", "/overview?range=all&q=" + url.QueryEscape("status:finished -project:other-app")} {
		_, _, body := Get(t, base+p)
		all := tags(body)
		labelled, ids := map[string]bool{}, map[string]bool{}
		for _, tg := range all {
			if tg.name == "label" && tg.attrs["for"] != "" && inner(body, tg) != "" {
				labelled[tg.attrs["for"]] = true
			}
			if tg.attrs["id"] != "" {
				ids[tg.attrs["id"]] = true
			}
		}
		controls := 0
		for _, tg := range all {
			switch tg.name {
			case "a", "button", "input", "select", "textarea", "summary":
			default:
				if tg.attrs["role"] == "" || tg.attrs["role"] == "img" || tg.attrs["role"] == "group" || tg.attrs["role"] == "note" ||
					tg.attrs["role"] == "listbox" || tg.attrs["role"] == "status" {
					continue
				}
			}
			if tg.name == "input" && tg.attrs["type"] == "hidden" {
				continue
			}
			where := body[tg.start:tg.end]
			if n := tg.attrs["tabindex"]; n != "" && n != "0" && n != "-1" {
				t.Errorf("%s: %s has a tabindex of %s", p, where, n)
			}
			if tg.attrs["tabindex"] == "-1" && tg.attrs["aria-hidden"] != "true" {
				t.Errorf("%s: %s is out of the tab order but not hidden from a screen reader", p, where)
			}
			if tg.attrs["aria-hidden"] == "true" {
				continue
			}
			controls++
			named := strings.TrimSpace(tg.attrs["aria-label"]) != ""
			if lb := tg.attrs["aria-labelledby"]; lb != "" {
				named = true
				for _, ref := range strings.Fields(lb) {
					named = named && ids[ref]
				}
			}
			if labelled[tg.attrs["id"]] {
				named = true
			}
			switch tg.name {
			case "a", "button", "summary":
				named = named || inner(body, tg) != ""
			case "input", "select", "textarea":
				// a field needs a label or aria-label; its title or placeholder alone is not one
			}
			if !named {
				t.Errorf("%s: %s has no name a screen reader reads", p, where)
			}
			if tg.name == "a" && (tg.attrs["href"] == "" || tg.attrs["href"] == "#" || strings.HasPrefix(tg.attrs["href"], "javascript:")) {
				t.Errorf("%s: the link %s leads nowhere without the script", p, where)
			}
		}
		if controls < 30 {
			t.Errorf("%s: only %d controls found; the test reads the page wrongly", p, controls)
		}
		for _, id := range []string{"ov-chip-input", "ov-bucket", "ov-from", "ov-to", "ov-view-name", "ov-q"} {
			if !labelled[id] {
				t.Errorf("%s: no <label for=%q>", p, id)
			}
		}
	}
}

// plainLinks returns the links under the element whose start tag matches open, up to the end mark.
func plainLinks(t *testing.T, body, open, end string) []tag {
	t.Helper()
	i := strings.Index(body, open)
	if i < 0 {
		t.Fatalf("the page has no %s", open)
	}
	part := body[i:]
	if j := strings.Index(part, end); j >= 0 {
		part = part[:j]
	}
	var out []tag
	for _, tg := range tags(part) {
		if tg.name == "a" {
			tg.start, tg.end = tg.start+i, tg.end+i
			out = append(out, tg)
		}
	}
	return out
}

// formURL is the address a plain GET form goes to: its action and its fields, with set replacing a field's value.
func formURL(t *testing.T, body, open string, set map[string]string) string {
	t.Helper()
	i := strings.Index(body, open)
	if i < 0 {
		t.Fatalf("the page has no %s", open)
	}
	part := body[i:]
	part = part[:strings.Index(part, "</form>")]
	all := tags(part)
	if all[0].attrs["method"] != "get" {
		t.Fatalf("%s is not a GET form", open)
	}
	q := url.Values{}
	for _, tg := range all {
		if tg.name == "input" && tg.attrs["name"] != "" {
			v := tg.attrs["value"]
			if s, ok := set[tg.attrs["name"]]; ok {
				v = s
			}
			q.Set(tg.attrs["name"], v)
		}
	}
	return all[0].attrs["action"] + "?" + q.Encode()
}

// TestE2EOverviewWithoutScript: the HTML alone, with no script run, keeps every filter, range, step and view
// working: the plain filter form, the range and step links, the custom dates, the saved views' links, the side
// panel's values and "only" links, the chips that remove a term, the trail back and the charts' Top links. The parts the script
// shows are hidden in the HTML, and the plain ones are not.
func TestE2EOverviewWithoutScript(t *testing.T) {
	fullSet(t)
	t.Parallel()
	_, base, _ := seededPage(t, false)
	get := func(u string) string {
		t.Helper()
		if !strings.HasPrefix(u, "/overview") {
			t.Fatalf("the link %q does not lead to the Overview", u)
		}
		code, _, body := Get(t, base+u)
		if code != http.StatusOK || !strings.Contains(body, "<h1>Overview</h1>") {
			t.Fatalf("GET %s: %d\n%s", u, code, body)
		}
		return body
	}
	body := get("/overview?range=all")

	// The script's parts are hidden in the HTML; the plain parts are not.
	for _, tg := range tags(body) {
		if tg.hasClass("ov-js") && !tg.has("hidden") {
			t.Errorf("%s is shown without the script", body[tg.start:tg.end])
		}
		if tg.hasClass("ov-plain") && tg.has("hidden") {
			t.Errorf("%s is hidden without the script", body[tg.start:tg.end])
		}
	}

	// Range and steps: each link shows its range or step marked.
	ranges := plainLinks(t, body, `<p class="tabs ranges">`, "</p>")
	buckets := plainLinks(t, body, `<p class="tabs buckets">`, "</p>")
	if len(ranges) < 4 || len(buckets) < 3 {
		t.Fatalf("range links %d, step links %d, want 4 and 3 (the current one is not a link)", len(ranges), len(buckets))
	}
	for _, a := range append(ranges, buckets...) {
		label := inner(body, a)
		if got := get(a.attrs["href"]); !strings.Contains(got, "<strong>"+html.EscapeString(label)+"</strong>") {
			t.Errorf("the link %q to %s does not show %q as the current one", label, a.attrs["href"], label)
		}
	}

	// The filter form: a term typed and applied becomes a chip that removes it, and the trail leads back.
	filtered := get(formURL(t, body, `<form class="ov-filter"`, map[string]string{"q": "status:finished"}))
	chips := plainLinks(t, filtered, `<p class="chips">`, "</p>")
	if len(chips) != 1 || !strings.Contains(inner(filtered, chips[0]), "status") {
		t.Fatalf("the plain filter gave the chips %v", chips)
	}
	if !strings.Contains(get(chips[0].attrs["href"]), `<input class="field" id="ov-q" type="search" name="q" value=""`) {
		t.Errorf("the chip's link %s does not clear the filter", chips[0].attrs["href"])
	}
	// The custom dates: a plain GET form whose days show again in its fields.
	from, to := time.Now().AddDate(0, 0, -3).Format("2006-01-02"), time.Now().Format("2006-01-02")
	dated := get(formURL(t, body, `<form class="ov-dates"`, map[string]string{"from": from, "to": to}))
	if !strings.Contains(dated, `value="`+from+`"`) || !strings.Contains(dated, `value="`+to+`"`) {
		t.Errorf("the custom range %s to %s does not show its days", from, to)
	}
	trail := plainLinks(t, dated, `<p class="trail">`, "</p>")
	if len(trail) == 0 || inner(dated, trail[0]) != "all time" {
		t.Errorf("a custom range has no trail back to all time: %v", trail)
	}
	for _, a := range trail {
		get(a.attrs["href"])
	}

	// Saved views: the view's link opens it, marked as the current one.
	views := plainLinks(t, body, `<ul class="ov-views-list">`, "</ul>")
	var opened bool
	for _, a := range views {
		if inner(body, a) == v22View {
			opened = strings.Contains(get(a.attrs["href"]), `<strong aria-current="page">`+v22View+`</strong>`)
		}
	}
	if !opened {
		t.Errorf("the saved view %q has no link that opens it; views %v", v22View, views)
	}

	// The side panel: each value adds its term, shown as a chip there; "only" keeps just that value.
	side := plainLinks(t, body, `<aside id="ov-panel"`, "</aside>")
	var picks, onlys int
	for _, a := range side {
		switch {
		case a.hasClass("pick"):
			picks++
			if got := get(a.attrs["href"]); !strings.Contains(got, `<p class="side-chips">`) {
				t.Errorf("the value link %s shows no active filter in the panel", a.attrs["href"])
			}
		case a.hasClass("facet-only"):
			onlys++
			get(a.attrs["href"])
		}
	}
	if picks == 0 || onlys != picks {
		t.Errorf("the panel has %d value links and %d only links, want some and as many", picks, onlys)
	}

	// The charts' Top and rank links are plain links that change the address.
	for _, a := range tags(body) {
		if a.name == "a" && strings.Contains(a.attrs["href"], "top_") {
			if u, err := url.Parse(a.attrs["href"]); err != nil || u.Path != "/overview" {
				t.Errorf("the Top link %q is not an Overview address", a.attrs["href"])
			} else {
				get(a.attrs["href"])
			}
		}
	}
}

// TestDocsV22: docs/PAGE.md describes the filter bar, the side panel and the chart cards.
func TestDocsV22(t *testing.T) {
	fullSet(t)
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(moduleRoot(), "docs", "PAGE.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(b)), " ")
	for _, want := range []string{"**Filter bar**", "**Side panel**", "**Chart cards**", "Chart | Table", "Top 5 | 10 | 25",
		"Backspace", "Custom", "Views", "Save current view…", "280 px", "1100 px", "Clear all", "Show all", "only",
		"three to a row", "with the script off"} {
		if !strings.Contains(text, want) {
			t.Errorf("docs/PAGE.md does not say %q", want)
		}
	}
	if strings.Contains(text, "Saved views are a row of links under the bar") {
		t.Errorf("docs/PAGE.md still describes the saved views as a row of links")
	}
}
