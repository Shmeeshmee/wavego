package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// The phone layout of v2.19 (SPEC P3): every page has the viewport meta tag, and style.css has the rules of a
// narrow screen in one block below 700px, so nothing changes above it.

const viewportTag = `<meta name="viewport" content="width=device-width, initial-scale=1">`

// TestEveryPageHasTheViewport: every page the server renders, the six of SPEC P3 among them, carries the
// viewport meta tag once inside <head>, an error page as well.
func TestEveryPageHasTheViewport(t *testing.T) {
	t.Parallel()
	f := setup(t)
	pages := map[string]string{
		"queue":     "/",
		"run":       "/runs/" + f.ids[0],
		"package":   "/runs/" + f.ids[0] + "/1.1",
		"questions": "/questions",
		"flows":     "/flows",
		"overview":  "/overview",
		"tickets":   "/tickets",
		"settings":  "/settings",
		"compare":   "/compare?a=" + f.ids[0] + "&b=" + f.ids[2],
	}
	check := func(name, body string) {
		t.Helper()
		end := strings.Index(body, "</head>")
		if end < 0 {
			t.Errorf("%s: no </head>", name)
			return
		}
		if n := strings.Count(body[:end], viewportTag); n != 1 {
			t.Errorf("%s: the viewport tag is %d times in <head>, want once", name, n)
		}
		if strings.Count(body, `name="viewport"`) != 1 {
			t.Errorf("%s: another viewport tag in the page", name)
		}
	}
	for name, path := range pages {
		check(name, f.page(t, path))
	}
	code, _, body := f.get(t, "/runs/no-such-run")
	if code != http.StatusNotFound {
		t.Fatalf("an unknown run: %d", code)
	}
	check("error", body)
}

// phoneBlock is the @media block of the phone layout in style.css and what comes before it.
func phoneBlock(t *testing.T) (before, block string) {
	t.Helper()
	css := readStatic(t, "style.css")
	const open = "@media not all and (min-width: 700px) {"
	at := strings.Index(css, open)
	if at < 0 {
		t.Fatalf("style.css has no %q", open)
	}
	if strings.Count(css, open) != 1 {
		t.Fatal("style.css has more than one phone block")
	}
	depth, end := 0, -1
	for i := at; i < len(css); i++ {
		switch css[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 && end < 0 {
				end = i + 1
			}
		}
	}
	if end < 0 {
		t.Fatal("the phone block is not closed")
	}
	if rest := strings.TrimSpace(css[end:]); rest != "" {
		t.Fatalf("rules after the phone block, outside it: %q", rest)
	}
	return css[:at], css[at+len(open) : end-1]
}

// TestPhoneRules: below 700px the navigation scrolls sideways, tables scroll sideways with their first column
// kept in view, main drops its least width, charts take the full width, and buttons and fields are 44px high.
func TestPhoneRules(t *testing.T) {
	t.Parallel()
	_, block := phoneBlock(t)
	rules := map[string]string{}
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(block, -1) {
		rules[strings.TrimSpace(m[1])] += m[2]
	}
	has := func(selector string, decls ...string) {
		t.Helper()
		var body string
		for sel, d := range rules {
			for _, s := range strings.Split(sel, ",") {
				if strings.TrimSpace(s) == selector {
					body += d
				}
			}
		}
		if body == "" {
			t.Errorf("the phone block has no rule for %s", selector)
			return
		}
		for _, d := range decls {
			if !strings.Contains(body, d) {
				t.Errorf("the phone block's %s lacks %q: %s", selector, d, body)
			}
		}
	}
	has("nav.top", "overflow-x: auto", "white-space: nowrap")
	has("nav.top > *", "flex: none")
	has("nav.top a", "min-height: 44px")
	has("main", "min-width: 0")
	has("table.data-table", "display: block", "overflow-x: auto")
	has(".data-table > tbody > tr > :first-child", "position: sticky", "left: 0", "background: var(--bg)")
	has(".grid-charts", "grid-template-columns: minmax(0, 1fr)")
	has(".grid.charts", "grid-template-columns: minmax(0, 1fr)")
	for _, s := range []string{"button", ".btn", "select", "textarea", `input:not([type="checkbox"]):not([type="radio"]):not([type="hidden"])`} {
		has(s, "min-height: 44px")
	}
	if strings.Contains(block, "px;") && regexp.MustCompile(`\b(?:min-)?width:\s*\d+px`).MatchString(block) {
		t.Error("the phone block sets a fixed width")
	}
}

// TestWideLayoutKeptAbovePhone: the wide layout's rules are where they were: main keeps the full width with
// --content-min as its least, outside any media block, so a screen of 700px or more is laid out as before.
func TestWideLayoutKeptAbovePhone(t *testing.T) {
	t.Parallel()
	before, _ := phoneBlock(t)
	if !regexp.MustCompile(`(?m)^main \{ padding: 1\.2em var\(--gutter\) 3em; width: 100%; min-width: var\(--content-min\); \}$`).MatchString(before) {
		t.Error("the wide rule of main changed")
	}
	if !strings.Contains(before, "--content-min: 640px;") {
		t.Error("--content-min changed")
	}
	if !strings.Contains(before, "nav.top { display: flex; gap: 1.4em; align-items: baseline; padding: .8em var(--gutter);") {
		t.Error("the wide rule of the navigation changed")
	}
}
