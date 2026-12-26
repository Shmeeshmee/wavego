package e2e

// The end-to-end tests of v2.28's board, with the real binary: a run removed from the board and restored while
// every number stays (SPEC S1), a run whose folder gc removed that keeps its title and its plan's last run (S3),
// and every page of the navigation with its one heading (S4).

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
)

// boardPlan is the small stored plan of these tests, and boardTitle its title as the page shows it: without the
// project, the version and the pull request.
var boardPlan = flowPlan{name: "greeting", prefix: "gr", title: "repo v2.28: greets people by name (#12)", pkg: "1.1", file: "greeting.txt"}

const boardTitle = "Greets people by name"

// boardRun runs boardPlan to its end and returns the id and the folder of the run.
func boardRun(t *testing.T, h *Harness) (id, dir string) {
	t.Helper()
	noPlanInRepo(h)
	boardPlan.store(t, h)
	mustRun(t, h, 0, "run", boardPlan.name, "--all", "--prepare")
	st, _ := state(t, h)
	if st.Status != core.RunFinished {
		t.Fatalf("run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, h))
	}
	return st.ID, onlyRun(t, h)
}

// pageOf is the body of a page that must answer 200.
func pageOf(t *testing.T, u string) string {
	t.Helper()
	code, _, body := Get(t, u)
	if code != http.StatusOK {
		t.Fatalf("GET %s: %d\n%s", u, code, body)
	}
	return body
}

// sectionOf is the section id of a page's body.
func sectionOf(t *testing.T, body, id string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, `<section id="`+id+`"`)
	if !ok {
		t.Fatalf("the page has no section %q:\n%s", id, body)
	}
	sec, _, _ := strings.Cut(rest, "</section>")
	return sec
}

// runHeading is how a list names a run: its title as the link, its id as small print.
func runHeading(id string) string {
	return `<a class="heading-title" href="/runs/` + id + `">` + boardTitle + `</a></span> <span class="heading-sub">` + id + `</span>`
}

// changeHidden posts one item to /api/hidden and checks that it was done, not refused.
func changeHidden(t *testing.T, base, tok, action string, it hidden.Item) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"action": action, "items": []hidden.Item{it}})
	if err != nil {
		t.Fatal(err)
	}
	code, answer := postPage(t, base+"/api/hidden", tok, string(body))
	var a struct {
		Done    []hidden.Item     `json:"done"`
		Refused []json.RawMessage `json:"refused"`
	}
	if err := json.Unmarshal([]byte(answer), &a); err != nil || code != http.StatusOK || len(a.Refused) != 0 ||
		len(a.Done) != 1 || a.Done[0].Kind != it.Kind || a.Done[0].ID != it.ID {
		t.Fatalf("%s %s %s: %d, want it done\n%s", action, it.Kind, it.ID, code, answer)
	}
}

// removedIDs are the ids of the removed things of a kind, by /api/removed.
func removedIDs(t *testing.T, base string, kind hidden.Kind) []string {
	t.Helper()
	var p struct {
		Rows []hidden.Item `json:"rows"`
	}
	getJSON(t, base+"/api/removed?kind="+string(kind), &p)
	ids := []string{}
	for _, r := range p.Rows {
		ids = append(ids, r.ID)
	}
	return ids
}

// TestE2EV228RemoveRestore: a finished run removed through POST /api/hidden leaves the Queue and is on /removed,
// while /api/overview answers the same bytes, the run's page still opens and its folder is untouched; restored,
// it is back on the Queue and off /removed.
func TestE2EV228RemoveRestore(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	id, dir := boardRun(t, h)
	base := h.Serve()
	tok := token(t, base)
	run := hidden.Item{Kind: hidden.Run, ID: id}

	// A range that does not move with the clock, so that the answers compare byte for byte.
	day := time.Now()
	overview := base + "/api/overview?from=" + day.AddDate(0, 0, -1).Format(time.DateOnly) + "&to=" + day.AddDate(0, 0, 1).Format(time.DateOnly)
	var ov struct {
		Totals core.Cards `json:"totals"`
	}
	before := getJSON(t, overview, &ov)
	if ov.Totals.Runs != 1 || ov.Totals.PackagesDone != 1 {
		t.Fatalf("the Overview counts %+v, want the one run and its package\n%s", ov.Totals, before)
	}
	same := func(when string) {
		t.Helper()
		if after := pageOf(t, overview); after != before {
			t.Errorf("/api/overview changed %s:\nbefore %s\nafter  %s", when, before, after)
		}
	}
	onBoard := func(when string, want bool) {
		t.Helper()
		recent := sectionOf(t, pageOf(t, base+"/"), "recent")
		if got := strings.Contains(recent, runHeading(id)); got != want || strings.Contains(recent, id) != want {
			t.Errorf("%s: the Queue lists the run as %q: %v, want %v\n%s", when, boardTitle, got, want, recent)
		}
		if note := strings.Contains(recent, ">1 removed</a>"); note == want {
			t.Errorf("%s: the Queue says that 1 run is removed: %v, want %v", when, note, !want)
		}
		ids := removedIDs(t, base, hidden.Run)
		listed := strings.Contains(pageOf(t, base+"/removed"), runHeading(id))
		if slices.Contains(ids, id) == want || listed == want {
			t.Errorf("%s: /api/removed lists %q and /removed shows the run: %v, want %v", when, ids, listed, !want)
		}
	}
	onBoard("before", true)

	changeHidden(t, base, tok, "hide", run)
	onBoard("removed", false)
	same("when the run was removed")
	if _, err := os.Stat(filepath.Join(dir, "events.jsonl")); err != nil {
		t.Errorf("removing a run touched its folder: %v", err)
	}

	changeHidden(t, base, tok, "restore", run)
	onBoard("restored", true)
	same("when the run was restored")

	// A direct link opens a removed run (last: opening a run marks it read).
	changeHidden(t, base, tok, "hide", run)
	if body := pageOf(t, base+"/runs/"+id); !strings.Contains(body, boardTitle) {
		t.Errorf("the page of the removed run does not name it %q", boardTitle)
	}
	checkNavigation(t, base, "/runs/"+id, "/runs/"+id+"/"+boardPlan.pkg)
}

var stamp = regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[^"]*"`)

// ageRun moves every time in a finished run's files back by d, as if it had run that long ago.
func ageRun(t *testing.T, dir string, d time.Duration) {
	t.Helper()
	for _, name := range []string{"events.jsonl", "run.json"} {
		path := filepath.Join(dir, name)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		b = stamp.ReplaceAllFunc(b, func(q []byte) []byte {
			at, err := time.Parse(time.RFC3339Nano, strings.Trim(string(q), `"`))
			if err != nil || at.IsZero() {
				return q
			}
			return []byte(at.Add(-d).Format(`"` + time.RFC3339Nano + `"`))
		})
		if err := os.WriteFile(path, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// TestE2EV228GCKeepsTitle: once gc removed a run's folder, the Queue still shows the run by its plan's title, and
// the stored plan with that run as its last, not as never run.
func TestE2EV228GCKeepsTitle(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	boardPlan.store(t, h)
	base := h.Serve()
	if plans := sectionOf(t, pageOf(t, base+"/"), "stored-plans"); !strings.Contains(plans, "never run") {
		t.Fatalf("a stored plan before its first run is not \"never run\":\n%s", plans)
	}
	mustRun(t, h, 0, "run", boardPlan.name, "--all", "--prepare")
	dir := onlyRun(t, h)
	id := filepath.Base(dir)
	ageRun(t, dir, 8*24*time.Hour) // gc keeps a read run 7 days
	mustRun(t, h, 0, "report", id, "--mark-read")
	mustRun(t, h, 0, "gc")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("gc left the folder of the read run (%v)", err)
	}

	body := pageOf(t, base+"/")
	if recent := sectionOf(t, body, "recent"); !strings.Contains(recent, runHeading(id)) {
		t.Errorf("the Queue does not show the run without a folder as %q:\n%s", boardTitle, recent)
	}
	plans := sectionOf(t, body, "stored-plans")
	if strings.Contains(plans, "never run") || !strings.Contains(plans, `<a href="/runs/`+id+`"`) {
		t.Errorf("the stored plan does not show %s as its last run:\n%s", id, plans)
	}
	if !strings.Contains(plans, `<span class="heading-title">`+boardTitle+`</span>`) {
		t.Errorf("the stored plan is not called %q:\n%s", boardTitle, plans)
	}
}

// TestE2EV228NavigationEmpty: every page of the navigation of a board with nothing on it yet.
func TestE2EV228NavigationEmpty(t *testing.T) {
	fullSet(t)
	t.Parallel()
	checkNavigation(t, New(t).Serve())
}

var (
	navLink  = regexp.MustCompile(`<a href="([^"]+)"`)
	mainHead = regexp.MustCompile(`<h1[ >]`)
)

// checkNavigation opens every page the navigation links to, the pages it leaves to other links, and more: each
// answers 200 with one h1, and a page of the navigation is marked there as the one that is open.
func checkNavigation(t *testing.T, base string, more ...string) {
	t.Helper()
	nav := func(body string) string {
		_, rest, _ := strings.Cut(body, `<nav class="top"`)
		top, _, _ := strings.Cut(rest, "</nav>")
		return top
	}
	var linked []string
	for _, m := range navLink.FindAllStringSubmatch(nav(pageOf(t, base+"/")), -1) {
		linked = append(linked, m[1])
	}
	for _, p := range []string{"/", "/flows", "/questions", "/tickets", "/tests", "/overview", "/settings"} {
		if !slices.Contains(linked, p) {
			t.Errorf("the navigation has no link to %s: %q", p, linked)
		}
	}
	for _, p := range slices.Concat(linked, []string{"/removed", "/reports"}, more) {
		code, _, body := Get(t, base+p)
		if n := len(mainHead.FindAllString(body, -1)); code != http.StatusOK || n != 1 {
			t.Errorf("GET %s: %d with %d h1, want 200 with one", p, code, n)
		}
		if slices.Contains(linked, p) && !strings.Contains(nav(body), `<a href="`+p+`" class="here" aria-current="page"`) {
			t.Errorf("GET %s: the navigation does not mark it as the open page", p)
		}
	}
}
