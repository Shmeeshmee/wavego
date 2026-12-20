package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// headOf is the part of a page inside <head>.
func headOf(t *testing.T, body string) string {
	t.Helper()
	from, to := strings.Index(body, "<head>"), strings.Index(body, "</head>")
	if from < 0 || to < from {
		t.Fatalf("no <head> in the page:\n%s", body)
	}
	return body[from:to]
}

// TestPageStylesInHead: Compare's and the run page's own stylesheets load inside <head>, after the main one,
// and nowhere in the body.
func TestPageStylesInHead(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for path, css := range map[string]string{
		"/runs/" + f.ids[0]: "/static/timeline.css",
		"/compare":          "/static/compare.css",
	} {
		body := f.page(t, path)
		link := `<link rel="stylesheet" href="` + css + `">`
		head := headOf(t, body)
		if !strings.Contains(head, `<link rel="stylesheet" href="/static/style.css">`+"\n"+link) {
			t.Errorf("%s: %s is not in <head> after the main stylesheet:\n%s", path, css, head)
		}
		if strings.Count(body, link) != 1 {
			t.Errorf("%s: %s is linked %d times", path, css, strings.Count(body, link))
		}
	}
}

// TestRunPageHasNoPackageTimes: the old package-times chart, table and data are gone from the run page and
// its JSON; the timeline section stays where v1.6 put it (TestRunPageHasTimelineAndCompare).
func TestRunPageHasNoPackageTimes(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[0]
	body := f.page(t, "/runs/"+id, `<section id="timeline" data-run="`+id+`"></section>`)
	for _, no := range []string{"package-times", "Package times", `data-chart="timeline"`, `class="table timeline"`, "timeline_page"} {
		if strings.Contains(body, no) {
			t.Errorf("the run page still has %q", no)
		}
	}
	var p RunPage
	m := f.api(t, "/api/runs/"+id, &p)
	for _, no := range []string{"timeline", "timeline_pager", "package_times"} {
		if _, ok := m[no]; ok {
			t.Errorf("the run JSON still has %q", no)
		}
	}
	if js := string(mustStatic(t, "app.js")); strings.Contains(js, "timeline:") || strings.Contains(js, "queued_s") {
		t.Error("app.js still draws the old package-times chart")
	}
}

// TestPageTestsTakeTheirFolder reads the page's test sources: none sets the store folder through the
// environment, and the dead not-built error is gone from the sources.
func TestPageTestsTakeTheirFolder(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	setenv := regexp.MustCompile(`Setenv\("WAVEGO_HOME"`)
	for _, name := range files {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		if strings.HasSuffix(name, "_test.go") && setenv.MatchString(src) {
			t.Errorf("%s sets the store folder through the environment", name)
		}
		if !strings.HasSuffix(name, "_test.go") && (strings.Contains(src, "notBuilt") || strings.Contains(src, "StatusNotImplemented")) {
			t.Errorf("%s still has the not-built error", name)
		}
	}
}
