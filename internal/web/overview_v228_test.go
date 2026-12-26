package web

import (
	"html"
	"net/http"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func chartsByID(j OverviewJSON) map[string]*ovChart {
	by := map[string]*ovChart{}
	for _, c := range j.Charts {
		by[c.ID] = c
	}
	return by
}

// TestOverviewColoursByMeaning (v2.28 SPEC S4): finished is green and not finished red, models have colours that are
// neither a status nor a project, and a model keeps its colour whatever is ranked before it.
func TestOverviewColoursByMeaning(t *testing.T) {
	css := readStatic(t, "style.css")
	for name, c := range map[string]string{"done": doneColor, "failed": failedColor, "accent": accentColor, "muted": mutedColor} {
		if !strings.Contains(css, "--"+name+": "+c+";") {
			t.Errorf("--%s of style.css is not %s", name, c)
		}
		if cls := dotClass(c); cls != "c-"+name || !strings.Contains(readStatic(t, "overview.css"), ".dot."+cls+" { --c: var(--"+name+"); }") {
			t.Errorf("%s has the class %q", name, cls)
		}
	}
	taken := map[string]bool{otherColor: true}
	for _, c := range Palette() {
		taken[c] = true
	}
	for i, c := range seriesColors {
		if taken[c] || strings.Contains(css, c) {
			t.Errorf("the series colour %s is a status, project or page colour", c)
		}
		taken[c] = true
		if cls := dotClass(c); !strings.Contains(readStatic(t, "overview.css"), ".dot."+cls+" { --c: "+c+"; }") {
			t.Errorf("series colour %d has the class %q", i, cls)
		}
	}
	if seriesColor(len(seriesColors)) != otherColor {
		t.Error("the colours of models repeat")
	}

	q := sampleInsQuery()
	by := chartsByID(apiOK(t, insServer(t, q), "/api/overview"))
	if p := by["packages"].Series; p[0].Color != doneColor || p[1].Color != failedColor {
		t.Errorf("packages %+v", p)
	}
	for _, id := range []string{"tools", "accuracy-cost", "accuracy-duration"} {
		for _, s := range by[id].Series {
			if s.Color != accentColor && s.Color != mutedColor {
				t.Errorf("%s: %s is %s", id, s.Name, s.Color)
			}
		}
	}
	for id, c := range by {
		for _, s := range c.Series {
			if s.Color == "" {
				t.Errorf("%s: %s has no colour of its own and would get a project's", id, s.Name)
			}
		}
	}
	color := func(j OverviewJSON, name string) string {
		for _, s := range chartsByID(j)["tokens"].Series {
			if s.Name == name {
				return s.Color
			}
		}
		return ""
	}
	one := color(apiOK(t, insServer(t, q), "/api/overview"), "claude-sonnet-5-5")
	q.ov.Buckets[0].Tokens = map[string]int64{"claude-sonnet-5-5": 1 << 30} // now ranked first
	if two := color(apiOK(t, insServer(t, q), "/api/overview"), "claude-sonnet-5-5"); one == "" || one != two {
		t.Errorf("a model's colour goes from %s to %s with its rank", one, two)
	}
}

// TestOverviewCardsJudged: only rates and values per unit are better or worse; every other card's change is grey.
func TestOverviewCardsJudged(t *testing.T) {
	q := sampleInsQuery()
	q.ov.Cards.FailureRate, q.ov.Previous.FailureRate = 0.3, 0.1
	q.ov.Cards.PeakBytes, q.ov.Previous.PeakBytes = 1<<30, 2<<30
	body := getOK(t, insServer(t, q), "/overview")
	for id, want := range map[string]string{"failure": "worse", "queue": "worse", "peak": "better"} {
		if b := block(t, body, "card-"+id); !strings.Contains(b, want+"</div>") {
			t.Errorf("%s does not say %s: %s", id, want, b)
		}
	}
	for _, id := range []string{"runs", "packages", "cost", "tokens", "hours", "forecast-error", "rework", "speedup", "cache"} {
		b := block(t, body, "card-"+id)
		for _, w := range []string{" good", " bad", "better", "worse"} {
			if strings.Contains(b, w) {
				t.Errorf("%s shows %q: %s", id, w, b)
			}
		}
	}
}

// TestOverviewExpensiveNote: the packages under the shown ones are a sentence, not a bar, in every ranking.
func TestOverviewExpensiveNote(t *testing.T) {
	for _, c := range []struct {
		by, sum string
		n       int
		want    string
	}{
		{"cost", "$452.00", 209, "The other 209 packages cost $452.00 together."},
		{"duration", "2 h 10 min", 2, "The other 2 packages took 2 h 10 min together."},
		{"tokens", "900 tokens", 1, "The other package used 900 tokens."},
	} {
		if got := othersNote(c.by, c.n, c.sum); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
	s := ovServer(t, sampleQuery())
	c := chartsByID(apiOK(t, s, "/api/overview"))["expensive"]
	if len(c.Labels) != 1 || c.Labels[0] != "1.4 · example-app v1: a demo" || len(c.Series[0].Data) != 1 {
		t.Errorf("expensive %+v", c)
	}
	if b := html.UnescapeString(block(t, getOK(t, s, "/overview"), "chart-expensive")); !strings.Contains(b, "The other 209 packages cost $2.00 together.") {
		t.Errorf("no note: %s", b)
	}
	q := sampleQuery()
	q.other = core.PackageRow{}
	if c := chartsByID(apiOK(t, ovServer(t, q), "/api/overview"))["expensive"]; c.Note != "" {
		t.Errorf("a note with nothing left out: %q", c.Note)
	}
}

// TestOverviewFailedChecksAreNoStop: failed checks are a note under "Why packages stop" and no bar of it, also when
// nothing else stopped a package; the API keeps them.
func TestOverviewFailedChecksAreNoStop(t *testing.T) {
	for _, c := range []struct {
		failed, fixed int
		want          string
	}{
		{0, 0, ""},
		{1, 1, "1 check failed and was fixed in the session."},
		{150, 150, "150 checks failed and were fixed in the session."},
		{3, 0, "3 checks failed in packages that did not finish."},
		{3, 1, "1 check failed and was fixed in the session; 2 more failed in packages that did not finish."},
	} {
		if got := failedChecksNote(c.failed, c.fixed); got != c.want {
			t.Errorf("%d, %d: %q, want %q", c.failed, c.fixed, got, c.want)
		}
	}
	q := sampleInsQuery()
	q.cur.Causes, q.cur.ChecksFixed = []core.CauseStat{{Cause: "check", Count: 150, Cost: 2}}, 150
	s := insServer(t, q)
	j := apiOK(t, s, "/api/overview")
	c := chartsByID(j)["causes"]
	if len(c.Labels) != 0 || c.Empty != "No package stopped in this range." || c.Note != "150 checks failed and were fixed in the session." {
		t.Errorf("causes %+v", c)
	}
	if len(j.Causes) != 1 || j.Causes[0] != (ovCause{Cause: "check", Count: 150, Cost: 2}) {
		t.Errorf("the API's causes %+v", j.Causes)
	}
	if b := block(t, getOK(t, s, "/overview"), "chart-causes"); !strings.Contains(b, "150 checks failed") {
		t.Errorf("no note: %s", b)
	}
}

// TestOverviewIgnoresRemovedRuns: removing a run changes nothing of /api/overview and leaves the run in the table,
// by its title and with no mark.
func TestOverviewIgnoresRemovedRuns(t *testing.T) {
	s, st, clk := v220Server(t)
	id := v220Seed(t, st, clk, storetest.RepoA, v220RunA())
	s.hidden = hidden.Store{Home: st.Home()}
	const path = "/api/overview?range=all"
	before, page := getOK(t, s, path), block(t, getOK(t, s, "/overview?range=all"), "ov-runs")
	if j := apiOK(t, s, path); j.Totals.Runs != 1 || j.Totals.Cost == 0 {
		t.Fatalf("the run is not counted: %+v", j.Totals)
	}
	item := hidden.Item{Kind: hidden.Run, Project: storetest.ProjectA, ID: id}
	rec := actServer{s}.do("POST", "/api/hidden", testToken,
		`{"action":"hide","items":[{"kind":"run","project":"`+item.Project+`","id":"`+id+`"}]}`)
	if rec.Code != http.StatusOK || !s.hiddenSet().Has(item) {
		t.Fatalf("the run was not removed: %d %s", rec.Code, rec.Body)
	}
	if after := getOK(t, s, path); after != before {
		t.Errorf("removing a run changed the overview:\n%s\n%s", before, after)
	}
	if after := block(t, getOK(t, s, "/overview?range=all"), "ov-runs"); after != page || !strings.Contains(after, id) {
		t.Errorf("removing a run changed the runs table:\n%s", after)
	}
	if !strings.Contains(page, `<a class="heading-title" href="/runs/`+id+`">`) || !strings.Contains(page, `<time class="ago"`) {
		t.Errorf("the run has no title or time as on the queue: %s", page)
	}
}

func TestOverviewLinksReports(t *testing.T) {
	if body := getOK(t, ovServer(t, sampleQuery()), "/overview"); strings.Count(body, `<a href="/reports">Progress reports</a>`) != 1 {
		t.Error("the overview does not link to the progress reports once")
	}
}

// TestSettingsSizeBounds: a size with a maximum of its own shows that one, any other the machine's memory.
func TestSettingsSizeBounds(t *testing.T) {
	t.Parallel()
	s, _ := settingsServer(t)
	s.total = 64 << 30
	v, err := s.settingsView()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, g := range v.Groups {
		for _, r := range g.Rows {
			got[r.Key] = r.Bounds
		}
	}
	for key, want := range map[string]string{
		"run.inline_file": "0 bytes to 1 MiB", "run.inline_total": "0 bytes to 4 MiB",
		"memory.reserve": "256 MiB to 64 GiB, the memory of this machine",
	} {
		if got[key] != want {
			t.Errorf("%s takes %q, want %q", key, got[key], want)
		}
	}
	if b := sizeBounds(config.Setting{Min: "256M"}, 0); b != "at least 256 MiB" {
		t.Errorf("with no known memory: %q", b)
	}
}

// TestSettingsNamesAndCards: every key has a name in plain words, no two in one group the same; the groups are cards
// with a jump list, and the last one is closed.
func TestSettingsNamesAndCards(t *testing.T) {
	t.Parallel()
	seen, keys := map[string]string{}, map[string]bool{}
	for _, st := range config.Settings(config.Default()) {
		n := settingNames[st.Key]
		keys[st.Key] = true
		if n == "" || strings.Contains(n, "_") {
			t.Errorf("%s has no name in plain words: %q", st.Key, n)
		}
		if o := seen[n]; o != "" {
			t.Errorf("%s and %s are both %q", st.Key, o, n)
		}
		seen[n] = st.Key
	}
	for k := range settingNames {
		if !keys[k] {
			t.Errorf("%s has a name and is no setting", k)
		}
	}
	s, _ := settingsServer(t)
	page := getOK(t, s, "/settings")
	v, err := s.settingsView()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range v.Groups {
		if !strings.Contains(page, `href="#`+g.ID+`">`+g.Name+`</a>`) || !strings.Contains(page, `<section id="`+g.ID+`" class="panel">`) {
			t.Errorf("%s is no card of the jump list", g.Name)
		}
		if !g.Editable && !strings.Contains(page, `<details class="fold" id="`+g.ID+`-list">`) {
			t.Errorf("%s is not closed", g.Name)
		}
	}
	if !strings.Contains(page, `<label class="setting-name" for="set-run.max">Sessions at once in one run</label><span class="setting-key"><code>run.max</code></span>`) {
		t.Error("a setting does not have its name first and its key under it")
	}
}
