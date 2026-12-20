package web

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
)

// v17InsQuery is the insights fake with models by type and context per turn, in the range and the period before.
func v17InsQuery() *insQuery {
	q := sampleInsQuery()
	q.cur.Models = []core.ModelStat{
		{Model: "claude-sonnet-5-5", Type: "docs", Packages: 2, FirstTime: 0.5, CostMean: 1.5, CostMedian: 1.25,
			DurationMean: 10 * time.Minute, TurnsMean: 30, Few: true},
		{Model: "claude-opus-5-5", Type: "feature", Packages: 12, FirstTime: 0.75, CostMean: 6, CostMedian: 5,
			DurationMean: time.Hour, TurnsMean: 80.5},
		{Model: "claude-opus-5-5", Type: "", Packages: 7, FirstTime: 1, CostMean: 3, CostMedian: 2.5,
			DurationMean: 20 * time.Minute, TurnsMean: 40},
	}
	q.cur.Context = []core.ContextRow{
		{Run: "wgo-20261204-090000", Project: "example-app", Pkg: "1.2", Model: "claude-opus-5-5", Type: "feature",
			Turns: 90, PerTurn: 42000, Cost: 7.5},
		{Run: "wgo-20261204-090000", Project: "example-app", Pkg: "2.1", Model: "claude-sonnet-5-5", Type: "release-notes",
			Turns: 20, PerTurn: 18000, Cost: 0.8},
		{Run: "wgo-20261202-090000", Project: "other-app", Pkg: "1.1", Model: "claude-opus-5-5", Type: "",
			Turns: 60, PerTurn: 30000, Cost: 9},
	}
	q.cur.ContextMedian, q.cur.TurnsMedian, q.cur.ContextUnknown = 30000, 60, 4
	q.prev.Context = []core.ContextRow{{Run: "wgo-20261126-090000", Pkg: "1.1", Turns: 40, PerTurn: 20000, Cost: 2}}
	q.prev.ContextMedian, q.prev.TurnsMedian = 20000, 40
	return q
}

// TestOverviewModelsAndContextCharts: both charts' data in /api/overview, their tables in the HTML, "few" on
// thin rows, the unknown packages counted in words, top N choices.
func TestOverviewModelsAndContextCharts(t *testing.T) {
	s := insServer(t, v17InsQuery())
	j := apiOK(t, s, "/api/overview")
	by := map[string]*ovChart{}
	for _, c := range j.Charts {
		by[c.ID] = c
	}
	m := by["models"]
	if m == nil || m.Empty != "" || m.Unit != "usd" || len(m.Labels) != 3 || len(m.Series) != 2 || m.Top != defaultTop {
		t.Fatalf("models %+v", m)
	}
	// most packages first; the empty type is "no type"; thin rows say so
	if m.Labels[0] != "claude-opus-5-5, feature" || m.Labels[1] != "claude-opus-5-5, no type" ||
		m.Labels[2] != "claude-sonnet-5-5, docs (few)" || m.Series[0].Data[0] != 6 || m.Series[1].Data[2] != 1.25 {
		t.Fatalf("models %+v", m)
	}
	c := by["context"]
	if c == nil || c.Empty != "" || c.Unit != "tokens" || len(c.Labels) != 3 || len(c.Open) != 3 {
		t.Fatalf("context %+v", c)
	}
	// the most expensive first
	if c.Labels[0] != "1.1 of wgo-20261202-090000" || c.Series[0].Data[0] != 30000 || c.Labels[1] != "1.2 of wgo-20261204-090000" ||
		c.Open[1] != "/runs/wgo-20261204-090000/1.2" {
		t.Fatalf("context %+v", c)
	}
	if !strings.Contains(c.Note, "4 packages are unknown: older history has no turns for them") ||
		!strings.Contains(m.Note, "4 packages are unknown") {
		t.Fatalf("unknown not in words: %q / %q", c.Note, m.Note)
	}

	body := getOK(t, s, "/overview")
	for id, want := range map[string][]string{
		"chart-models": {"claude-sonnet-5-5, docs (few)", "few: under 5 packages, read with care", "enough", "12 packages",
			"75.0%", "$6.00", "$5.00", "1 h 0 min", "80.5 turns", "finished on the first session", "no type", "top"},
		"chart-context": {"1.2 of wgo-20261204-090000", "42,000 tokens", "90 turns", "$7.50", "release-notes", "no type",
			"4 packages are unknown", "Median 30,000 tokens per turn and 60 turns per package, over 3 packages"},
	} {
		b := html.UnescapeString(block(t, body, id))
		if !strings.Contains(b, `<details id="table-`+strings.TrimPrefix(id, "chart-")+`"`) {
			t.Errorf("%s has no table", id)
		}
		for _, w := range want {
			if !strings.Contains(b, w) {
				t.Errorf("%s lacks %q in %s", id, w, b)
			}
		}
	}

	// top 5 keeps the five most expensive and says what it leaves out
	q := v17InsQuery()
	for i := 0; i < 6; i++ {
		q.cur.Models = append(q.cur.Models, core.ModelStat{Model: "claude-haiku-5-5", Type: "t" + string(rune('a'+i)), Packages: 1, CostMean: 0.1})
	}
	s = insServer(t, q)
	for _, ch := range apiOK(t, s, "/api/overview?top_models=5").Charts {
		if ch.ID == "models" && (len(ch.Labels) != 5 || !strings.Contains(ch.Note, "4 more rows with fewer packages are not shown")) {
			t.Fatalf("top 5: %+v", ch)
		}
	}
}

// TestOverviewContextCards: the two cards with their value and change; nothing recorded is said in words.
func TestOverviewContextCards(t *testing.T) {
	s := insServer(t, v17InsQuery())
	body := getOK(t, s, "/overview")
	for id, want := range map[string][]string{
		"card-context-per-turn": {"Context per turn, median", ">30,000 tokens<", "over 3 packages", "+50% against the period before",
			"card-delta up", "4 packages are unknown"},
		"card-turns": {"Turns per package, median", ">60 turns<", "+50% against the period before"},
	} {
		b := html.UnescapeString(block(t, body, id))
		for _, w := range want {
			if !strings.Contains(b, w) {
				t.Errorf("%s lacks %q in %s", id, w, b)
			}
		}
	}
	got := map[string]ovCard{}
	for _, c := range apiOK(t, s, "/api/overview").Cards {
		got[c.ID] = c
	}
	if got["context-per-turn"].Delta == "" || got["turns"].Value != "60 turns" {
		t.Fatalf("cards %+v", got)
	}

	q := v17InsQuery()
	q.prev.Context = nil
	s = insServer(t, q)
	for _, c := range apiOK(t, s, "/api/overview").Cards {
		if c.ID == "turns" && c.Delta != "no turns recorded in the period before" {
			t.Errorf("no turns before: %+v", c)
		}
	}
	for _, c := range apiOK(t, s, "/api/overview?range=all").Cards {
		if (c.ID == "turns" || c.ID == "context-per-turn") && c.Delta != "" {
			t.Errorf("range=all has a change: %+v", c)
		}
	}

	// older history only: no turns at all, the unknown packages counted
	q = sampleInsQuery()
	q.cur.ContextUnknown = 1
	s = insServer(t, q)
	b := html.UnescapeString(block(t, getOK(t, s, "/overview"), "card-context-per-turn"))
	if !strings.Contains(b, ">no turns yet<") || !strings.Contains(b, "1 package is unknown: older history has no turns for it") {
		t.Errorf("no turns: %s", b)
	}
	if strings.Contains(b, "card-delta") {
		t.Errorf("a change without turns: %s", b)
	}
}

// TestOverviewInsightsOnlyContext: a range with nothing but unknown packages still shows the insights.
func TestOverviewInsightsOnlyContext(t *testing.T) {
	if insightsEmpty(core.Insights{ContextUnknown: 2}) || insightsEmpty(core.Insights{Models: []core.ModelStat{{Model: "m"}}}) {
		t.Fatal("models or unknown packages count as nothing")
	}
}

// TestOverviewTypePicker: the Type picker offers the usual types and those of the range, checked to match q,
// and its links toggle the type term.
func TestOverviewTypePicker(t *testing.T) {
	q := v17InsQuery()
	s := insServer(t, q)
	parseFilter, toggleTerm = filterq.Parse, filterq.Toggle // the real language, not the stand-in insServer puts; it restores them
	body := getOK(t, s, "/overview?q="+url.QueryEscape("type:docs -type:tests"))
	g := regexp.MustCompile(`<div class="pickers" data-key="type">[\s\S]*?</div>`).FindString(body)
	if g == "" || !strings.Contains(g, "<h3>Type</h3>") {
		t.Fatalf("no Type picker in %s", body)
	}
	pick := func(v string) string {
		return regexp.MustCompile(`<a class="pick" href="[^"]*" data-value="` + regexp.QuoteMeta(v) + `"[^>]*>[^\n]*`).FindString(g)
	}
	for _, c := range []struct {
		value    string
		checked  bool
		excluded bool
		wantQ    string
	}{
		{"docs", true, false, "-type:tests"},
		{"tests", false, true, "type:docs"},
		{"feature", false, false, "type:docs -type:tests type:feature"},
		{"release-notes", false, false, "type:docs -type:tests type:release-notes"}, // from the range
	} {
		p := pick(c.value)
		if p == "" {
			t.Fatalf("no picker %s in %s", c.value, g)
		}
		if strings.Contains(p, " checked") != c.checked || strings.Contains(p, "(left out)") != c.excluded {
			t.Errorf("picker %s: %s", c.value, p)
		}
		h := regexp.MustCompile(`href="([^"]*)"`).FindStringSubmatch(p)[1]
		u, _ := url.Parse(html.UnescapeString(h))
		if u.Query().Get("q") != c.wantQ {
			t.Errorf("picker %s links to %s", c.value, u)
		}
	}
	if n := strings.Count(g, `data-value="feature"`); n != 1 {
		t.Errorf("feature offered %d times", n)
	}
	if f := q.f; len(f.Types) != 1 || f.Types[0] != "docs" || f.Not["type"][0] != "tests" {
		t.Errorf("the store got %+v", f)
	}
}

// TestOverviewStylesheetInHead: the page's stylesheet is linked inside <head>, after the main one, and not in the body.
func TestOverviewStylesheetInHead(t *testing.T) {
	body := getOK(t, ovServer(t, sampleQuery()), "/overview")
	link := `<link rel="stylesheet" href="/static/overview.css">`
	i := strings.Index(body, "</head>")
	if i < 0 || strings.Count(body, link) != 1 || !strings.Contains(body[:i], `href="/static/style.css">`+"\n"+link) {
		t.Fatalf("overview.css is not once inside <head> after style.css:\n%s", body[:max(i, 0)])
	}
	if strings.Contains(body[i:], "overview.css") {
		t.Fatal("overview.css is linked in the body")
	}
}
