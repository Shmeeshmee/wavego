package e2e

// The end-to-end checks of docs/v2.6 (the page after the screenshots, the version): after a seeded run the
// Overview carries the enhanced bar and marks its plain controls nojs, both as a first load and as the page a
// refresh fetches and swaps into <main>; the two charts that showed empty cards (time by tool, the most
// expensive packages) have data in /api/overview; `make build` in a clone with a tag makes a binary whose
// `wavego version` reads the tag; the README says to tag after a merge.

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// toolPkg is costedPkg with a tool call of 40 ms, so the time-by-tool chart has a tool to draw.
func toolPkg(pkg string) []Step {
	steps := costedPkg(pkg)
	return append([]Step{{"tool": "Bash", "summary": "go test ./...", "ms": 40}}, steps...)
}

// mainOf returns the <main id="main"> element of a page: the part the refresh swaps (app.js).
func mainOf(t *testing.T, page string) string {
	t.Helper()
	i := strings.Index(page, `<main id="main">`)
	j := strings.LastIndex(page, "</main>")
	if i < 0 || j < i {
		t.Fatalf("the page has no <main id=\"main\">:\n%s", page)
	}
	return page[i : j+len("</main>")]
}

// assertEnhancedBar checks that html holds the enhanced filter bar (chips, the "?" help button and the help
// in its popover), and that every plain control of the bar is marked nojs, so style.css hides it while the
// script runs instead of the script removing it (SPEC §1 V1).
func assertEnhancedBar(t *testing.T, what, html string) {
	t.Helper()
	for _, want := range []string{`id="ov-bar"`, `id="ov-chipfield"`, `id="ov-chip-input"`, `id="ov-help-btn"`, `id="ov-views-btn"`} {
		if !strings.Contains(html, want) {
			t.Errorf("%s lacks the enhanced bar's %s", what, want)
		}
	}
	plain, help := 0, 0
	for _, tg := range tags(html) {
		if tg.hasClass("ov-plain") {
			plain++
			if !tg.hasClass("nojs") {
				t.Errorf("%s: the plain controls %s are not marked nojs", what, html[tg.start:tg.end])
			}
		}
		if tg.attrs["id"] == "ov-filter-help" {
			help++
			if !tg.hasClass("popover") {
				t.Errorf("%s: the syntax help %s is not in a popover, so it shows inline", what, html[tg.start:tg.end])
			}
		}
	}
	if plain == 0 || help != 1 {
		t.Errorf("%s: %d plain parts and %d syntax helps, want at least one and exactly one", what, plain, help)
	}
	// The plain filter form lives inside the nojs part, never beside it.
	if i, j := strings.Index(html, `class="ov-plain`), strings.Index(html, `class="ov-filter"`); i < 0 || j < i {
		t.Errorf("%s: the plain filter form is not inside the nojs part", what)
	}
}

// TestE2EV26OverviewBarSurvivesRefresh: the first load of the Overview marks <html> with js before the first
// paint and carries the enhanced bar; after a second run changes /api/overview, the page the refresh fetches
// carries the same bar in the <main> it swaps, with the plain controls still nojs (SPEC §1 V1).
func TestE2EV26OverviewBarSurvivesRefresh(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, base, ids := seededPage(t, false)
	const u = "/overview?range=all"
	code, _, first := Get(t, base+u)
	if code != http.StatusOK || !strings.Contains(first, "<h1>Overview</h1>") {
		t.Fatalf("GET %s: %d\n%s", u, code, first)
	}
	head, _, _ := strings.Cut(first, "</head>")
	if !strings.Contains(head, `document.documentElement.classList.add("js")`) {
		t.Errorf("the <head> does not mark <html> with js before the first paint:\n%s", head)
	}
	assertEnhancedBar(t, "the first load", first)

	before := getJSON(t, base+"/api/overview?range=all", &struct{}{})
	secondRun(t, h, ids[0])
	if after := getJSON(t, base+"/api/overview?range=all", &struct{}{}); after == before {
		t.Fatalf("/api/overview did not change after a second run, so no refresh would swap the page")
	}
	_, _, again := Get(t, base+u)
	assertEnhancedBar(t, "the refreshed <main>", mainOf(t, again))
}

// TestE2EV26ChartsHaveData: after a run whose sessions call a tool and run a check, the two charts that showed
// an empty card in the screenshots have labels and a non-zero series in /api/overview, and no empty sentence
// (SPEC §1 V4).
func TestE2EV26ChartsHaveData(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	checkingSessions(h)
	for _, b := range Batches {
		for _, p := range b {
			h.Script(p, toolPkg(p))
		}
	}
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	base := h.Serve()
	var ov struct {
		Charts []struct {
			ID     string   `json:"id"`
			Labels []string `json:"labels"`
			Series []struct {
				Name string    `json:"name"`
				Data []float64 `json:"data"`
			} `json:"series"`
		} `json:"charts"`
	}
	raw := getJSON(t, base+"/api/overview?range=all", &ov)
	for _, id := range []string{"tools", "expensive"} {
		found := false
		for _, c := range ov.Charts {
			if c.ID != id {
				continue
			}
			found = true
			sum := 0.0
			for _, s := range c.Series {
				if len(s.Data) != len(c.Labels) {
					t.Errorf("chart %s: series %s has %d values for %d labels", id, s.Name, len(s.Data), len(c.Labels))
				}
				for _, v := range s.Data {
					sum += v
				}
			}
			if len(c.Labels) == 0 || sum <= 0 {
				t.Errorf("chart %s has no data: labels %q\n%s", id, c.Labels, raw)
			}
		}
		if !found {
			t.Errorf("/api/overview has no chart %s\n%s", id, raw)
		}
	}
	_, _, page := Get(t, base+"/overview?range=all")
	for _, empty := range []string{"No tool call was recorded in this range.", "No package ended in this range."} {
		if strings.Contains(page, empty) {
			t.Errorf("the Overview says %q after a run with tool calls and packages", empty)
		}
	}
}

// TestE2EV26VersionFromTag: `make build` in a clone of this repository with a tag on its head makes a binary
// whose `wavego version` reads the tag, not "dev" (SPEC §2).
func TestE2EV26VersionFromTag(t *testing.T) {
	fullSet(t)
	t.Parallel()
	for _, tool := range []string{"git", "make"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s on PATH", tool)
		}
	}
	src := moduleRoot()
	if err := exec.Command("git", "-C", src, "rev-parse", "--git-dir").Run(); err != nil {
		t.Skip("the source is not a git checkout")
	}
	// The environment of the build: no GIT_ variable of the caller, so the clone's own repository answers.
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "WAVEGO_") {
			env = append(env, kv)
		}
	}
	env = append(env, "GIT_CONFIG_NOSYSTEM=1", "WAVEGO_HOME="+t.TempDir())
	clone := filepath.Join(t.TempDir(), "wavego")
	run := func(dir string, name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run(filepath.Dir(clone), "git", "clone", "-q", "--no-tags", src, clone)
	const tagName = "v9.26"
	run(clone, "git", "tag", tagName)
	run(clone, "make", "build")
	out := run(clone, filepath.Join(clone, "bin", "wavego"), "version")
	if !strings.Contains(out, tagName) || strings.Contains(out, "+") || strings.HasPrefix(out, "wavego dev") {
		t.Errorf("wavego version from a build on the tag %s: %q, want the tag", tagName, out)
	}
}

// TestE2EV26ReadmeTagging: the README's install section says to tag after merging a plan into main.
func TestE2EV26ReadmeTagging(t *testing.T) {
	fullSet(t)
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(moduleRoot(), "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	install, _, _ := strings.Cut(string(b), "\n## Quick start")
	if !strings.Contains(install, "After merging a plan into main, tag it (`git tag v") {
		t.Errorf("the README's install section does not say to tag after a merge")
	}
}
