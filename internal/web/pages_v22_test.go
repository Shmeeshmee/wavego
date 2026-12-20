package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// The other pages of v2.2 (SPEC §5): one table style, numbers in num cells, long ids cut with a title, status
// words as badges, the run page's header cards, the package page's number cards and report column, the queue
// page's two tables with counts.

// otherPages renders every page of SPEC §5 with the seeded runs: Queue, a plan run, a land run, a package,
// Compare and Settings.
func otherPages(t *testing.T) map[string]string {
	t.Helper()
	f := setup(t)
	land := storetest.SeedLand(t, f.st.Home(), f.clk.Now())
	r, err := f.st.OpenRun(f.ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir(), "packages", "1.1", "report.md"), []byte("PACKAGE: 1.1 Parser\nSTATUS: done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pages := map[string]string{}
	for name, path := range map[string]string{
		"queue":    "/",
		"run":      "/runs/" + f.ids[0],
		"land":     "/runs/" + land,
		"pkg":      "/runs/" + f.ids[0] + "/1.1",
		"compare":  "/compare?a=" + f.ids[0] + "&b=" + f.ids[2],
		"settings": "/settings",
	} {
		pages[name] = f.page(t, path)
	}
	return pages
}

var tableTag = regexp.MustCompile(`<table[^>]*>`)

func TestEveryTableIsADataTable(t *testing.T) {
	t.Parallel()
	for name, body := range otherPages(t) {
		tags := tableTag.FindAllString(body, -1)
		if len(tags) == 0 {
			t.Errorf("%s: no table", name)
		}
		for _, tag := range tags {
			if !regexp.MustCompile(`class="[^"]*\bdata-table\b`).MatchString(tag) {
				t.Errorf("%s: %s is not a data-table", name, tag)
			}
		}
	}
	for _, tmpl := range []string{"containers.html", "run.html", "pkg.html", "queue.html", "compare.html", "settings.html"} {
		for _, tag := range tableTag.FindAllString(readTemplate(t, tmpl), -1) {
			if !strings.Contains(tag, "data-table") {
				t.Errorf("%s: %s is not a data-table", tmpl, tag)
			}
		}
	}
}

// TestNumbersInNumCells: a cell holding only a number, a size, a duration or a cost is a num cell, and the
// older n class is gone.
func TestNumbersInNumCells(t *testing.T) {
	t.Parallel()
	cell := regexp.MustCompile(`<td([^>]*)>([^<]*)</td>`)
	number := regexp.MustCompile(`^(\$[\d,]+(\.\d+)?|[\d,]+[KMGT]?|[\d.]+ ?(s|m|h)( ?\d+ ?s)?|\d+m\d+s|\d+(\.\d+)?s)$`)
	for name, body := range otherPages(t) {
		if name == "settings" { // its values are settings, not measures
			continue
		}
		if strings.Contains(body, `class="n"`) {
			t.Errorf("%s: a cell still has the class n", name)
		}
		for _, m := range cell.FindAllStringSubmatch(body, -1) {
			if number.MatchString(strings.TrimSpace(m[2])) && !strings.Contains(m[1], "num") {
				t.Errorf("%s: %s is a number outside a num cell", name, m[0])
			}
		}
	}
}

func TestLongIDsCutWithTitle(t *testing.T) {
	t.Parallel()
	p := otherPages(t)
	for name, re := range map[string]string{
		"queue": `<td class="cut-id" title="([^"]+)"><a href="/runs/([^"]+)">`,
		"run":   `<code class="cut" title="([^"]+)">([^<]+)</code>`,
	} {
		ms := regexp.MustCompile(re).FindAllStringSubmatch(p[name], -1)
		if len(ms) == 0 {
			t.Errorf("%s: no id cut with a title", name)
		}
		for _, m := range ms {
			if m[1] != m[2] {
				t.Errorf("%s: the title %q is not the whole id %q", name, m[1], m[2])
			}
		}
	}
	if !regexp.MustCompile(`<td><span class="cut" title="lease-run">lease-run</span></td>`).MatchString(p["queue"]) {
		t.Error("queue: a lease id is not cut with a title")
	}
	css := readStatic(t, "pages.css")
	for _, w := range []string{".cut, .cut-id > a:first-child {", "text-overflow: ellipsis", "white-space: nowrap", "overflow: hidden"} {
		if !strings.Contains(css, w) {
			t.Errorf("pages.css has no %q", w)
		}
	}
}

func TestStatusWordsAreBadges(t *testing.T) {
	t.Parallel()
	p := otherPages(t)
	for name, body := range p {
		if strings.Contains(body, `class="st `) {
			t.Errorf("%s: a status is shown without a badge", name)
		}
	}
	if !strings.Contains(p["land"], `<span class="badge badge-done">merged</span>`) {
		t.Error("land: the pull request's result is not a badge")
	}
	if !strings.Contains(p["pkg"], `<p class="meta"><span class="badge `) {
		t.Error("pkg: the package's status is not a badge")
	}
}

func TestRunPageHeaderCards(t *testing.T) {
	t.Parallel()
	p := otherPages(t)
	body := p["run"]
	at, timeline := strings.Index(body, `<dl class="grid-cards run-cards">`), strings.Index(body, `<section id="timeline"`)
	if at < 0 || at > timeline {
		t.Fatalf("no header cards above the timeline (%d, %d)", at, timeline)
	}
	cards := body[at : strings.Index(body[at:], "</dl>")+at]
	for _, w := range []string{
		`data-card="status"><dt>Status</dt><dd><span class="badge `,
		`data-card="cost"><dt>Cost</dt><dd class="num">$`,
		`data-card="wall"><dt>Wall time</dt><dd class="num">`,
		`data-card="done"><dt>Packages done</dt><dd class="num">2 of 2</dd>`,
	} {
		if !strings.Contains(cards, w) {
			t.Errorf("no %q in the cards:\n%s", w, cards)
		}
	}
	if n := strings.Count(cards, `<div class="card run-card"`); n != 4 {
		t.Errorf("%d cards, want 4", n)
	}
	if !strings.Contains(p["land"], `<dt>Pull requests merged</dt>`) {
		t.Error("land: the done card does not count pull requests")
	}
	// The meta line keeps what the cards do not show.
	meta := body[strings.Index(body, `<p class="meta">`):]
	meta = meta[:strings.Index(meta, "</p>")]
	for _, w := range []string{"started ", " tokens", "times in "} {
		if !strings.Contains(meta, w) {
			t.Errorf("the meta line lost %q:\n%s", w, meta)
		}
	}
}

func TestPackagePageCardsAndReportColumn(t *testing.T) {
	t.Parallel()
	tmpl := readTemplate(t, "pkg.html")
	for _, w := range []string{`<dl class="grid-cards numbers">`, `<div class="card"><dt>Turns</dt>`, `<div class="card"><dt>Context per turn</dt>`,
		`<div class="card"><dt>Brief</dt>`, `<div class="card"><dt>Brief with the inlined files</dt>`} {
		if !strings.Contains(tmpl, w) {
			t.Errorf("pkg.html: no %q", w)
		}
	}
	body := otherPages(t)["pkg"]
	if !strings.Contains(body, `<div class="report-column"><pre class="report">PACKAGE: 1.1 Parser`) {
		t.Error("the report is not in its column")
	}
	if !regexp.MustCompile(`\.report-column \{ max-width: 100ch; \}`).MatchString(readStatic(t, "pages.css")) {
		t.Error("the report column is not 100 characters wide at most")
	}
}

func TestQueuePageTwoTablesWithCounts(t *testing.T) {
	t.Parallel()
	body := otherPages(t)["queue"]
	for _, w := range []string{
		"<section id=\"running\">\n<h2>Running (1)</h2>\n<table class=\"table data-table leases\">",
		"<section id=\"waiting\">\n<h2>Waiting (1, first come first served)</h2>\n<table class=\"table data-table leases\">",
	} {
		if !strings.Contains(body, w) {
			t.Errorf("no %q", w)
		}
	}
}

// TestOtherPagesLinkPagesCSS: each page of SPEC §5 loads pages.css in its head, after its own stylesheet.
func TestOtherPagesLinkPagesCSS(t *testing.T) {
	t.Parallel()
	link := `<link rel="stylesheet" href="/static/pages.css">`
	for name, body := range otherPages(t) {
		head := headOf(t, body)
		if !strings.Contains(head, link) || strings.Count(body, link) != 1 {
			t.Errorf("%s: pages.css is not linked once in the head", name)
		}
	}
	css := readStatic(t, "pages.css")
	if regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(rgba?|hsla?)\(|\d+px`).MatchString(css) {
		t.Error("pages.css uses a colour or a size outside the tokens")
	}
}
