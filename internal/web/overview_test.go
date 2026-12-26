package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// ---- fakes of the filter language and the store's overview queries

// fakeParse reads key:value and -key:value terms with one value each; an unknown key is a Problem.
func fakeParse(q string) (core.RunFilter, []filterq.Problem) {
	var f core.RunFilter
	var probs []filterq.Problem
	for _, t := range strings.Fields(q) {
		neg := strings.HasPrefix(t, "-")
		k, v, ok := strings.Cut(strings.TrimPrefix(t, "-"), ":")
		if !ok {
			f.Text = append(f.Text, t)
			continue
		}
		if neg && k != "project" {
			if f.Not == nil {
				f.Not = map[string][]string{}
			}
			f.Not[k] = append(f.Not[k], v)
			continue
		}
		switch k {
		case "project":
			if neg {
				f.NotProjects = append(f.NotProjects, v)
			} else {
				f.Projects = append(f.Projects, v)
			}
		case "model":
			f.Models = append(f.Models, v)
		case "status":
			f.Statuses = append(f.Statuses, v)
		case "pkg":
			f.Packages = append(f.Packages, v)
		case "class":
			f.Classes = append(f.Classes, v)
		default:
			probs = append(probs, filterq.Problem{Term: t, Message: "There is no key " + k + "."})
		}
	}
	return f, probs
}

func fakeToggle(q, key, value string, negate bool) string {
	term := key + ":" + value
	if negate {
		term = "-" + term
	}
	var out []string
	found := false
	for _, t := range strings.Fields(q) {
		if t == term {
			found = true
			continue
		}
		out = append(out, t)
	}
	if !found {
		out = append(out, term)
	}
	return strings.Join(out, " ")
}

type rangeCall struct{ rng, from, to, bucket string }

var lastRange rangeCall

func fakeRange(now time.Time, loc *time.Location, rng, from, to, bucket string) (time.Time, time.Time, string, error) {
	lastRange = rangeCall{rng, from, to, bucket}
	parse := func(name, s string) (time.Time, error) {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.In(loc), nil
		}
		if t, err := time.ParseInLocation("2006-01-02", s, loc); err == nil {
			return t, nil
		}
		return time.Time{}, fmt.Errorf("%s=%q is neither a date nor an RFC 3339 time", name, s)
	}
	size := bucket
	if from != "" || to != "" {
		s, err := parse("from", from)
		if err != nil {
			return time.Time{}, time.Time{}, "", err
		}
		e, err := parse("to", to)
		if err != nil {
			return time.Time{}, time.Time{}, "", err
		}
		if size == "" || size == "auto" {
			size = "hour"
		}
		return s, e, size, nil
	}
	if size == "" || size == "auto" {
		size = "day"
	}
	switch rng {
	case "all":
		return time.Time{}, now, "week", nil
	case "7d":
		return now.AddDate(0, 0, -7), now, size, nil
	case "30d":
		return now.AddDate(0, 0, -30), now, size, nil
	}
	return time.Time{}, time.Time{}, "", errors.New("unknown range")
}

// fakeOvQuery answers the overview queries from fixed data and records what it was asked.
type fakeOvQuery struct {
	core.Query
	ov    core.Overview
	runs  []core.RunSummary
	top   []core.PackageRow
	other core.PackageRow
	// totals is what RunsPage gives beside its page (Rows is always the number of runs); runTotals and
	// activeTotals what RunTotals and ActiveTotals give (v2.4).
	totals, runTotals, activeTotals core.Totals

	f             core.RunFilter
	bucket, sort  string
	page, size, n int
	by            string
}

func (q *fakeOvQuery) Overview(f core.RunFilter, bucket string) (core.Overview, error) {
	q.f, q.bucket = f, bucket
	return q.ov, nil
}

func (q *fakeOvQuery) RunsPage(f core.RunFilter, sort string, page, size int) ([]core.RunSummary, core.Totals, error) {
	q.sort, q.page, q.size = sort, page, size
	lo, hi := (page-1)*size, page*size
	if lo > len(q.runs) {
		lo = len(q.runs)
	}
	if hi > len(q.runs) {
		hi = len(q.runs)
	}
	t := q.totals
	t.Rows = len(q.runs)
	return q.runs[lo:hi], t, nil
}

func (q *fakeOvQuery) RunTotals(run string) (core.Totals, error) { return q.runTotals, nil }

func (q *fakeOvQuery) ActiveTotals() (core.Totals, error) { return q.activeTotals, nil }

func (q *fakeOvQuery) TopPackages(f core.RunFilter, by string, n int) ([]core.PackageRow, core.PackageRow, error) {
	q.by, q.n = by, n
	rows := q.top
	if len(rows) > n {
		rows = rows[:n]
	}
	return rows, q.other, nil
}

type ovStore struct {
	core.Store
	q *fakeOvQuery
}

func (s ovStore) Query() core.Query { return s.q }

var ovNow = time.Date(2026, 12, 5, 12, 0, 0, 0, time.Local)

func ovServer(t *testing.T, q *fakeOvQuery) *Server {
	t.Helper()
	parseFilter, toggleTerm, resolveRange = fakeParse, fakeToggle, fakeRange
	t.Cleanup(func() { parseFilter, toggleTerm, resolveRange = filterq.Parse, filterq.Toggle, filterq.Range })
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: ovStore{Store: st, q: q}, Token: testToken, Clock: core.NewFakeClock(ovNow)})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func day(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.Local) }

// sampleOverview is a week of two projects, two models and some of everything.
func sampleOverview() core.Overview {
	ov := core.Overview{From: day(28).AddDate(0, -1, 0), To: ovNow, Bucket: "day",
		Cards: core.Cards{Runs: 12, PackagesDone: 30, PackagesNotDone: 3, FailureRate: 0.1, Cost: 30,
			Tokens: core.Usage{Input: 1000, Output: 2000, CacheRead: 3000, CacheWrite: 4000}, SessionHours: 6.5,
			MergedPRs: 3, CostPerMergedPR: 10, QueueWaitMedian: 90 * time.Second, PeakBytes: 3 << 30},
		Previous: core.Cards{Runs: 8, PackagesDone: 30, PackagesNotDone: 0, FailureRate: 0.05, Cost: 40,
			Tokens: core.Usage{Input: 10000}, SessionHours: 6.5, MergedPRs: 2, CostPerMergedPR: 20,
			QueueWaitMedian: 60 * time.Second, PeakBytes: 2 << 30},
		Tools:         []core.NamedDur{{Name: "Bash", Total: 3 * time.Minute, Count: 4}, {Name: "check", Total: 10 * time.Minute, Count: 2}, {Name: "Read", Total: time.Minute, Count: 9}},
		ChecksSlow:    []core.CheckStat{{Name: "make test", Runs: 4, Failed: 1, Mean: 50 * time.Second, Max: 70 * time.Second}},
		ChecksFailing: []core.CheckStat{{Name: "make test", Runs: 4, Failed: 1, Mean: 50 * time.Second, Max: 70 * time.Second}},
		Memory:        []core.MemStat{{Project: "example-app", Class: "stack", Sessions: 3, Estimate: 2 << 30, MeanPeak: 1 << 30, MaxPeak: 3 << 30}},
		Outcomes:      map[string]int{"finished": 9, "stopped": 3},
		Projects:      []string{"example-app", "other-app"},
		Models:        []string{"claude-opus-5-5", "claude-sonnet-5-5"},
	}
	for d := 29; d <= 30; d++ {
		ov.Buckets = append(ov.Buckets, core.Bucket{Start: time.Date(2026, 11, d, 0, 0, 0, 0, time.Local)})
	}
	ov.Buckets = append(ov.Buckets,
		core.Bucket{Start: day(1), Cost: map[string]float64{"example-app": 1.5, "other-app": 2.25}, Done: 4, NotDone: 1,
			Tokens: map[string]int64{"claude-opus-5-5": 5000, "claude-sonnet-5-5": 700}, QueueWaitMean: 2 * time.Minute},
		core.Bucket{Start: day(2), Cost: map[string]float64{"example-app": 4}, Done: 2,
			Tokens: map[string]int64{"claude-opus-5-5": 300}})
	return ov
}

func sampleQuery() *fakeOvQuery {
	q := &fakeOvQuery{ov: sampleOverview(),
		top: []core.PackageRow{{Run: "wgo-20261201-090000", Project: "example-app", Pkg: "1.4", Model: "claude-opus-5-5", Effort: "high",
			Title: "example-app v1: a demo",
			Cost:  7.5, Duration: 20 * time.Minute, Tokens: 9000}},
		other: core.PackageRow{Cost: 2, Packages: 209}}
	for i := 0; i < 60; i++ {
		q.runs = append(q.runs, core.RunSummary{ID: fmt.Sprintf("wgo-202612%02d-%06d", 1+i%4, i), Project: "example-app",
			Plan: "docs/demo", Status: core.RunFinished, Started: day(1).Add(time.Duration(i) * time.Minute),
			Ended: day(1).Add(time.Duration(i)*time.Minute + 30*time.Minute), Packages: 3, Done: 3, Usage: core.Usage{CostUSD: 1.25}})
	}
	return q
}

func get(t *testing.T, s *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "http://127.0.0.1:7878"+path, nil))
	return rec
}

func getOK(t *testing.T, s *Server, path string) string {
	t.Helper()
	rec := get(t, s, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func apiOK(t *testing.T, s *Server, path string) OverviewJSON {
	t.Helper()
	var j OverviewJSON
	if err := json.Unmarshal([]byte(getOK(t, s, path)), &j); err != nil {
		t.Fatal(err)
	}
	return j
}

var hrefRe = regexp.MustCompile(`href="([^"]*)"`)

// links are the addresses of the links in body whose text matches, parsed.
func linksTo(t *testing.T, body string) []*url.URL {
	t.Helper()
	var out []*url.URL
	for _, m := range hrefRe.FindAllStringSubmatch(body, -1) {
		u, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil {
			t.Fatalf("bad link %q: %v", m[1], err)
		}
		out = append(out, u)
	}
	return out
}

// linkWith is the first link of body with the given text, parsed.
func linkWith(t *testing.T, body, text string) *url.URL {
	t.Helper()
	re := regexp.MustCompile(`<a [^>]*href="([^"]*)"[^>]*>(?:<[^>]+>|\s)*` + regexp.QuoteMeta(text) + `\s*<`)
	m := re.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no link with the text %q", text)
	}
	u, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// block is the html of the element with the given id up to the next element with an id of the same kind.
func block(t *testing.T, body, id string) string {
	t.Helper()
	i := strings.Index(body, `id="`+id+`"`)
	if i < 0 {
		t.Fatalf("no element %s", id)
	}
	rest := body[i:]
	if j := strings.Index(rest[1:], `<div class="ov-chart" id=`); j >= 0 && strings.HasPrefix(id, "chart-") {
		rest = rest[:j+1]
	}
	if j := strings.Index(rest[1:], `<div class="card" id=`); j >= 0 && strings.HasPrefix(id, "card-") {
		rest = rest[:j+1]
	}
	return rest
}

// ---- the tests

// TestOverviewDefaultRange shows the page and its JSON for the default range: 7 days, the query asked for it.
func TestOverviewDefaultRange(t *testing.T) {
	q := sampleQuery()
	s := ovServer(t, q)
	body := getOK(t, s, "/overview")
	if lastRange.rng != "7d" {
		t.Fatalf("range %+v", lastRange)
	}
	if !q.f.From.Equal(ovNow.AddDate(0, 0, -7)) || !q.f.To.Equal(ovNow) || q.bucket != "day" {
		t.Fatalf("asked %v %v %s", q.f.From, q.f.To, q.bucket)
	}
	for _, want := range []string{"<h1>Overview</h1>", "<strong>last 7 days</strong>", `data-api="/api/overview"`, `src="/static/overview.js"`,
		`<aside id="ov-panel" class="panel ov-side"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	j := apiOK(t, s, "/api/overview")
	if j.Bucket != "day" || len(j.Cards) != 9 || len(j.Charts) != 10 || j.Totals.Runs != 12 || j.Previous == nil || j.Previous.Runs != 8 {
		t.Fatalf("%+v", j)
	}
	if q.sort != "-start" || q.page != 1 || q.size != 25 || q.by != "cost" || q.n != 10 {
		t.Fatalf("runs %s %d %d top %s %d", q.sort, q.page, q.size, q.by, q.n)
	}
}

// TestOverviewCards shows each card with its value and its change against the period before, and none with
// range=all.
func TestOverviewCards(t *testing.T) {
	s := ovServer(t, sampleQuery())
	body := getOK(t, s, "/overview")
	for id, want := range map[string][]string{
		"card-runs":     {"Runs", ">12<", "+50% against the period before", "card-delta up"},
		"card-packages": {"Packages finished", ">30<", "the same as the period before", "3 not finished"},
		"card-failure":  {"Failure rate", ">10.0%<", "+5.0 points against the period before"},
		"card-cost":     {"Cost", ">$30.00<", "-25% against the period before", "card-delta down"},
		"card-tokens":   {"Tokens", ">10,000<", "1,000 in, 2,000 out, 3,000 cache read, 4,000 cache write", "+0% against"},
		"card-hours":    {"Session hours", ">6.5 h<", "the same as the period before"},
		"card-per_pr":   {"Cost per merged pull request", ">$10.00<", "-50% against the period before", "3 merged"},
		"card-queue":    {"Median queue wait", ">1 min 30 s<", "+50% against the period before"},
		"card-peak":     {"Highest memory peak", ">3.0 GiB<", "+50% against the period before"},
	} {
		b := html.UnescapeString(block(t, body, id))
		for _, w := range want {
			if w == "+0% against" {
				if strings.Contains(b, w) {
					t.Errorf("%s shows %q", id, w)
				}
				continue
			}
			if !strings.Contains(b, w) {
				t.Errorf("%s lacks %q in %s", id, w, b)
			}
		}
	}
	j := apiOK(t, s, "/api/overview")
	if j.Cards[3].ID != "cost" || j.Cards[3].Value != "$30.00" || j.Cards[3].Delta != "-25% against the period before" || j.Cards[3].Trend != "down" {
		t.Fatalf("%+v", j.Cards[3])
	}
	all := getOK(t, s, "/overview?range=all")
	if strings.Contains(all, "card-delta") || strings.Contains(all, "against the period before") {
		t.Fatal("range=all shows a change")
	}
	if j := apiOK(t, s, "/api/overview?range=all"); j.Previous != nil || j.Cards[0].Delta != "" {
		t.Fatalf("range=all: %+v", j.Cards[0])
	}
}

// TestOverviewNoMergedPR shows the cost per merged pull request says so when nothing was merged.
func TestOverviewNoMergedPR(t *testing.T) {
	q := sampleQuery()
	q.ov.Cards.MergedPRs, q.ov.Cards.CostPerMergedPR = 0, 0
	b := block(t, getOK(t, ovServer(t, q), "/overview"), "card-per_pr")
	if !strings.Contains(b, "none merged") || !strings.Contains(b, "No pull request of this range is merged yet.") {
		t.Fatal(b)
	}
}

// TestOverviewChartsDataAndTables shows each chart's data in the JSON and its numbers in a table in the HTML.
func TestOverviewChartsDataAndTables(t *testing.T) {
	s := ovServer(t, sampleQuery())
	j := apiOK(t, s, "/api/overview")
	by := map[string]*ovChart{}
	for _, c := range j.Charts {
		by[c.ID] = c
	}
	ids := []string{"cost", "packages", "tokens", "tools", "checks_slow", "checks_failing", "expensive", "memory", "queue", "outcomes"}
	for _, id := range ids {
		c := by[id]
		if c == nil || c.Empty != "" || len(c.Series) == 0 || len(c.Labels) == 0 {
			t.Fatalf("chart %s: %+v", id, c)
		}
		for _, s := range c.Series {
			if len(s.Data) != len(c.Labels) {
				t.Fatalf("chart %s series %s: %d values for %d labels", id, s.Name, len(s.Data), len(c.Labels))
			}
		}
	}
	cost := by["cost"]
	if cost.Kind != "stacked" || cost.Unit != "usd" || len(cost.Labels) != 4 || cost.Series[0].Name != "example-app" ||
		cost.Series[0].Data[3] != 4 || cost.Series[1].Name != "other-app" || cost.Series[1].Data[2] != 2.25 || cost.Series[0].Color != ProjectColor("example-app") {
		t.Fatalf("cost %+v", cost)
	}
	if p := by["packages"]; p.Series[0].Name != "finished" || p.Series[0].Data[2] != 4 || p.Series[1].Data[2] != 1 {
		t.Fatalf("packages %+v", p)
	}
	if tk := by["tokens"]; tk.Series[0].Name != "claude-opus-5-5" || tk.Series[0].Data[2] != 5000 {
		t.Fatalf("tokens %+v", tk)
	}
	if tl := by["tools"]; strings.Join(tl.Labels, ",") != "Bash,Read,checks (wavego check)" || tl.Series[1].Data[2] != 600 || tl.Series[0].Data[0] != 180 {
		t.Fatalf("tools %+v", tl)
	}
	if e := by["expensive"]; e.Series[0].Data[0] != 7.5 || len(e.Labels) != 1 || e.Note != "The other 209 packages cost $2.00 together." {
		t.Fatalf("expensive %+v", e)
	}
	if m := by["memory"]; m.Labels[0] != "example-app · stack" || m.Series[2].Data[0] != float64(3<<30) {
		t.Fatalf("memory %+v", m)
	}
	if q := by["queue"]; q.Kind != "line" || q.Series[0].Data[2] != 120 {
		t.Fatalf("queue %+v", q)
	}
	if o := by["outcomes"]; o.Labels[0] != "finished" || o.Series[0].Data[0] != 9 || o.Series[0].Data[1] != 3 {
		t.Fatalf("outcomes %+v", o)
	}

	body := getOK(t, s, "/overview")
	for _, id := range ids {
		b := block(t, body, "chart-"+id)
		if !strings.Contains(b, `data-ov-chart="`+id+`"`) || !strings.Contains(b, `<details id="table-`+id+`"`) || !strings.Contains(b, "<summary>table</summary>") {
			t.Errorf("chart %s lacks its canvas or table: %s", id, b)
		}
	}
	for id, want := range map[string][]string{
		"chart-cost":           {"$1.50", "$2.25", "$3.75", "$4.00", "Tue 1 Dec"},
		"chart-packages":       {">4<", ">1<"},
		"chart-tokens":         {"5,000 tokens", "700 tokens"},
		"chart-tools":          {"3 min 0 s", "10 min 0 s"},
		"chart-checks_slow":    {"make test", "50 s", "1 min 10 s"},
		"chart-checks_failing": {"make test", ">1<", ">3<"},
		"chart-expensive":      {"1.4 · example-app v1: a demo", "claude-opus-5-5, high", "$7.50", "$2.00"},
		"chart-memory":         {"2.0 GiB", "1.0 GiB", "3.0 GiB"},
		"chart-queue":          {"2 min 0 s"},
		"chart-outcomes":       {"finished", ">9<", "stopped"},
	} {
		b := block(t, body, id)
		for _, w := range want {
			if !strings.Contains(b, w) {
				t.Errorf("%s lacks %q", id, w)
			}
		}
	}
	if n := strings.Count(body, `class="panel chart-panel chart-card"`); n != 9 {
		t.Errorf("%d chart panels, want 9", n)
	}
}

// TestOverviewFilterBoxAndPanel shows the box prefilled from q with its Problems under it, the chips, and the
// panel's pickers checked to match q.
func TestOverviewFilterBoxAndPanel(t *testing.T) {
	q := sampleQuery()
	s := ovServer(t, q)
	body := getOK(t, s, "/overview?q="+url.QueryEscape("-project:other-app status:stopped model:claude-opus-5-5 -class:svc bogus:x"))
	if !strings.Contains(body, `name="q" value="-project:other-app status:stopped model:claude-opus-5-5 -class:svc bogus:x"`) {
		t.Fatal("box not prefilled")
	}
	if !strings.Contains(body, `<ul class="problems"><li class="log-error"><code>bogus:x</code>: There is no key bogus.</li></ul>`) {
		t.Fatal("problem not shown under the box")
	}
	if len(q.f.NotProjects) != 1 || q.f.NotProjects[0] != "other-app" || !q.f.From.Equal(ovNow.AddDate(0, 0, -7)) {
		t.Fatalf("filter %+v", q.f)
	}
	pick := func(key, value string) string {
		re := regexp.MustCompile(`<div class="pickers" data-key="` + key + `">[\s\S]*?</div>`)
		g := re.FindString(body)
		re2 := regexp.MustCompile(`<a class="pick" href="[^"]*" data-value="` + regexp.QuoteMeta(value) + `"[^>]*>[^\n]*`)
		return re2.FindString(g)
	}
	for _, c := range []struct {
		key, value string
		checked    bool
	}{
		{"project", "example-app", true}, {"project", "other-app", false},
		{"model", "claude-opus-5-5", true}, {"model", "claude-sonnet-5-5", false},
		{"status", "stopped", true}, {"status", "finished", false},
		{"class", "svc", false}, {"class", "bare", false},
	} {
		p := pick(c.key, c.value)
		if p == "" {
			t.Fatalf("no picker %s %s", c.key, c.value)
		}
		if strings.Contains(p, " checked") != c.checked {
			t.Errorf("picker %s %s checked=%v: %s", c.key, c.value, !c.checked, p)
		}
	}
	if p := pick("project", "other-app"); !strings.Contains(p, "(left out)") {
		t.Error(p)
	}
	// A picker's link toggles its term; the chips remove theirs.
	for _, c := range []struct{ key, value, wantQ string }{
		{"project", "example-app", "-project:other-app status:stopped model:claude-opus-5-5 -class:svc bogus:x -project:example-app"},
		{"project", "other-app", "status:stopped model:claude-opus-5-5 -class:svc bogus:x"},
		{"status", "stopped", "-project:other-app model:claude-opus-5-5 -class:svc bogus:x"},
		{"status", "finished", "-project:other-app status:stopped model:claude-opus-5-5 -class:svc bogus:x status:finished"},
	} {
		m := regexp.MustCompile(`<a class="pick" href="([^"]*)" data-value="`+regexp.QuoteMeta(c.value)+`"`).FindAllStringSubmatch(
			regexp.MustCompile(`<div class="pickers" data-key="`+c.key+`">[\s\S]*?</div>`).FindString(body), 1)
		u, _ := url.Parse(html.UnescapeString(m[0][1]))
		if u.Path != "/overview" || u.Query().Get("q") != c.wantQ {
			t.Errorf("%s %s: %s", c.key, c.value, u)
		}
	}
	if u := linkWith(t, body, "status:stopped ×"); u.Query().Get("q") != "-project:other-app model:claude-opus-5-5 -class:svc bogus:x" {
		t.Errorf("chip %s", u)
	}
}

// TestOverviewDrillLinks shows every bucket, project, model and package link carrying the right from, to,
// bucket or toggled q.
func TestOverviewDrillLinks(t *testing.T) {
	s := ovServer(t, sampleQuery())
	j := apiOK(t, s, "/api/overview?q=status:stopped")
	by := map[string]*ovChart{}
	for _, c := range j.Charts {
		by[c.ID] = c
	}
	parse := func(l string) url.Values {
		u, err := url.Parse(l)
		if err != nil || u.Path != "/overview" {
			t.Fatalf("link %q", l)
		}
		return u.Query()
	}
	// A day bucket narrows the range to that day in hours, keeping the filter.
	b := parse(by["cost"].Links[2])
	if b.Get("from") != day(1).Format(time.RFC3339) || b.Get("to") != day(2).Format(time.RFC3339) || b.Get("bucket") != "hour" ||
		b.Get("q") != "status:stopped" || b.Get("range") != "" {
		t.Fatalf("bucket link %v", b)
	}
	// The last bucket ends one bucket size later.
	if b := parse(by["queue"].Links[3]); b.Get("to") != day(3).Format(time.RFC3339) {
		t.Fatalf("last bucket %v", b)
	}
	if v := parse(by["cost"].Series[0].Link); v.Get("q") != "status:stopped project:example-app" {
		t.Fatalf("project link %v", v)
	}
	if v := parse(by["cost"].Series[0].Off); v.Get("q") != "status:stopped -project:example-app" {
		t.Fatalf("legend link %v", v)
	}
	if v := parse(by["tokens"].Series[0].Link); v.Get("q") != "status:stopped model:claude-opus-5-5" {
		t.Fatalf("model link %v", v)
	}
	if v := parse(by["expensive"].Links[0]); v.Get("q") != "status:stopped pkg:1.4" {
		t.Fatalf("package link %v", v)
	}
	if by["expensive"].Open[0] != "/runs/wgo-20261201-090000/1.4" {
		t.Fatalf("package page %v", by["expensive"].Open)
	}
	if v := parse(by["outcomes"].Links[1]); v.Get("q") != "" {
		t.Fatalf("outcome link %v", v)
	}
	if v := parse(by["memory"].Links[0]); v.Get("q") != "status:stopped project:example-app" {
		t.Fatalf("memory link %v", v)
	}
	// A week bucket drills into days.
	q := sampleQuery()
	q.ov.Bucket = "week"
	s2 := ovServer(t, q)
	j2 := apiOK(t, s2, "/api/overview?range=all")
	if v := parse(j2.Charts[0].Links[0]); v.Get("bucket") != "day" {
		t.Fatalf("week drill %v", v)
	}
	// The same links are in the page: the table's period and series headers, the runs' rows.
	body := getOK(t, s, "/overview?q=status:stopped")
	if u := linkWith(t, block(t, body, "chart-cost"), "Tue 1 Dec"); u.Query().Get("bucket") != "hour" || u.Query().Get("from") != day(1).Format(time.RFC3339) {
		t.Fatalf("table bucket link %s", u)
	}
	if u := linkWith(t, block(t, body, "chart-tokens"), "claude-opus-5-5"); u.Query().Get("q") != "status:stopped model:claude-opus-5-5" {
		t.Fatalf("table model link %s", u)
	}
	if u := linkWith(t, block(t, body, "chart-expensive"), "open"); u.Path != "/runs/wgo-20261201-090000/1.4" {
		t.Fatalf("package page link %s", u)
	}
	runs := block(t, body, "ov-runs")
	if u := linkWith(t, runs, "demo"); u.Path != "/runs/wgo-20261201-000000" {
		t.Fatalf("run link %s", u)
	}
	if u := linkWith(t, runs, "example-app"); u.Query().Get("q") != "status:stopped project:example-app" {
		t.Fatalf("run project link %s", u)
	}
}

// TestOverviewTrail shows the trail of a drilled range and its way back.
func TestOverviewTrail(t *testing.T) {
	s := ovServer(t, sampleQuery())
	from, to := day(3).Format(time.RFC3339), day(4).Format(time.RFC3339)
	body := getOK(t, s, "/overview?q=status:stopped&from="+url.QueryEscape(from)+"&to="+url.QueryEscape(to)+"&bucket=hour")
	trail := regexp.MustCompile(`<p class="trail">.*</p>`).FindString(body)
	if !strings.Contains(trail, "<strong>3 Dec</strong>") {
		t.Fatalf("trail %s", trail)
	}
	all := linkWith(t, trail, "all time")
	if all.Query().Get("range") != "all" || all.Query().Get("from") != "" || all.Query().Get("q") != "status:stopped" {
		t.Fatalf("all time %s", all)
	}
	week := linkWith(t, trail, "week 49")
	wq := week.Query()
	if wq.Get("from") != day(30).AddDate(0, -1, 0).Format(time.RFC3339) || wq.Get("to") != day(7).Format(time.RFC3339) || wq.Get("bucket") != "day" || wq.Get("q") != "status:stopped" {
		t.Fatalf("week %s", week)
	}
	// The week itself: all time › week 49.
	body = getOK(t, s, week.String())
	trail = regexp.MustCompile(`<p class="trail">.*</p>`).FindString(body)
	if !strings.Contains(trail, "<strong>week 49</strong>") || !strings.Contains(trail, ">all time</a>") {
		t.Fatalf("week trail %s", trail)
	}
	// An hour inside the day: all time › week 49 › 3 Dec › 14:00 to 15:00.
	body = getOK(t, s, "/overview?from="+url.QueryEscape(day(3).Add(14*time.Hour).Format(time.RFC3339))+"&to="+url.QueryEscape(day(3).Add(15*time.Hour).Format(time.RFC3339)))
	trail = regexp.MustCompile(`<p class="trail">.*</p>`).FindString(body)
	if d := linkWith(t, trail, "3 Dec"); d.Query().Get("from") != from || d.Query().Get("to") != to || d.Query().Get("bucket") != "hour" {
		t.Fatalf("day %s", d)
	}
	if !strings.Contains(trail, "<strong>14:00 to 15:00</strong>") {
		t.Fatalf("hour trail %s", trail)
	}
	// A preset: all time › last 7 days; with all: all time alone.
	if trail := regexp.MustCompile(`<p class="trail">.*</p>`).FindString(getOK(t, s, "/overview")); !strings.Contains(trail, "<strong>last 7 days</strong>") {
		t.Fatal(trail)
	}
	if trail := regexp.MustCompile(`<p class="trail">.*</p>`).FindString(getOK(t, s, "/overview?range=all")); trail != `<p class="trail"><strong>all time</strong></p>` {
		t.Fatal(trail)
	}
}

// TestOverviewRunsPagingAndSorting shows the runs table paged by 25 and sorted by its headers.
func TestOverviewRunsPagingAndSorting(t *testing.T) {
	q := sampleQuery()
	s := ovServer(t, q)
	body := getOK(t, s, "/overview?page=2&q=status:finished")
	if q.page != 2 || q.sort != "-start" || q.size != 25 {
		t.Fatalf("asked page %d sort %s size %d", q.page, q.sort, q.size)
	}
	runs := block(t, body, "ov-runs")
	if n := strings.Count(runs, `<span class="badge badge-done">finished</span>`); n != 25 {
		t.Fatalf("%d rows", n)
	}
	if !strings.Contains(runs, "26–50 of 60") || !strings.Contains(runs, "wgo-20261202-000025") {
		t.Fatal(runs)
	}
	if u := linkWith(t, runs, "&larr; previous"); u.Query().Get("page") != "" || u.Query().Get("q") != "status:finished" {
		t.Fatal(u)
	}
	if u := linkWith(t, runs, "next &rarr;"); u.Query().Get("page") != "3" {
		t.Fatal(u)
	}
	if u := linkWith(t, runs, "Cost"); u.Query().Get("sort") != "-cost" || u.Query().Get("page") != "" {
		t.Fatal(u)
	}
	if u := linkWith(t, runs, "Started ↓"); u.Query().Get("sort") != "start" {
		t.Fatal(u)
	}
	body = getOK(t, s, "/overview?sort=-cost")
	if q.sort != "-cost" {
		t.Fatal(q.sort)
	}
	runs = block(t, body, "ov-runs")
	if u := linkWith(t, runs, "Cost ↓"); u.Query().Get("sort") != "cost" {
		t.Fatal(u)
	}
	for _, sort := range []string{"packages", "-duration", "start"} {
		getOK(t, s, "/overview?sort="+sort)
		if q.sort != sort {
			t.Fatalf("%s: %s", sort, q.sort)
		}
	}
	// A page past the end shows the last one.
	getOK(t, s, "/overview?page=9")
	if q.page != 3 {
		t.Fatalf("page %d", q.page)
	}
	for _, bad := range []string{"/overview?sort=name", "/overview?page=0", "/overview?page=x"} {
		if rec := get(t, s, bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	// A duration has its unit.
	if !strings.Contains(runs, "30 min 0 s") || !strings.Contains(runs, "3 of 3 done") || !strings.Contains(runs, "$1.25") {
		t.Fatal(runs)
	}
}

// TestOverviewTopN shows "top 5 / 10 / 25": the chosen number of series or rows, the rest summed as "other".
func TestOverviewTopN(t *testing.T) {
	q := sampleQuery()
	for i := 0; i < 8; i++ {
		q.ov.Buckets[2].Cost[fmt.Sprintf("app-%d", i)] = float64(i + 1)
	}
	s := ovServer(t, q)
	j := apiOK(t, s, "/api/overview?top_cost=5")
	c := j.Charts[0]
	if c.ID != "cost" || c.Top != 5 || len(c.Series) != 6 || c.Series[5].Name != "other" {
		t.Fatalf("%+v", c)
	}
	want := 0.0
	for _, s := range c.Series[:5] {
		want += s.Data[2]
	}
	total := 0.0
	for _, v := range q.ov.Buckets[2].Cost {
		total += v
	}
	if c.Series[5].Data[2] != total-want {
		t.Fatalf("other %v, want %v", c.Series[5].Data[2], total-want)
	}
	if j := apiOK(t, s, "/api/overview"); len(j.Charts[0].Series) != 10 || j.Charts[0].Series[9].Name == "other" {
		t.Fatalf("default top: %d series", len(j.Charts[0].Series))
	}
	body := getOK(t, s, "/overview?top_cost=25")
	b := block(t, body, "chart-cost")
	if !strings.Contains(b, ">Top<") || !strings.Contains(b, `aria-current="true">25</a>`) {
		t.Fatal(b)
	}
	if u := linkWith(t, b, "5"); u.Query().Get("top_cost") != "5" {
		t.Fatal(u)
	}
	if u := linkWith(t, b, "10"); u.Query().Get("top_cost") != "10" {
		t.Fatal(u)
	}
	// The most expensive packages ask the store for N, and can be ranked by duration or tokens.
	getOK(t, s, "/overview?top_expensive=25&by=tokens")
	if q.n != 25 || q.by != "tokens" {
		t.Fatalf("top packages %d %s", q.n, q.by)
	}
	if rec := get(t, s, "/overview?top_cost=7"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "top 5, 10 or 25") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

// TestOverviewEmpty shows a range with no data: every chart says so in words and nothing is drawn.
func TestOverviewEmpty(t *testing.T) {
	q := &fakeOvQuery{ov: core.Overview{Bucket: "day"}}
	s := ovServer(t, q)
	body := getOK(t, s, "/overview")
	if strings.Contains(body, "<canvas") || strings.Contains(body, "<summary>table</summary>") {
		t.Fatal("an empty range draws a chart")
	}
	for _, w := range []string{"No run started in this range with this filter.", "No run cost anything in this range.",
		"No package ended in this range.", "No tokens were used in this range.", "No tool call was recorded in this range.",
		"No check ran in this range.", "No check failed in this range.", "No memory was measured in this range.",
		"No package waited in the queue in this range.", "No run ended in this range.", "None in this range."} {
		if !strings.Contains(body, w) {
			t.Errorf("lacks %q", w)
		}
	}
	j := apiOK(t, s, "/api/overview")
	for _, c := range j.Charts {
		if c.Empty == "" || len(c.Series) != 0 || len(c.Labels) != 0 {
			t.Errorf("chart %s: %+v", c.ID, c)
		}
	}
	if j.Empty == "" {
		t.Error("no empty sentence in the JSON")
	}
}

// TestOverviewBadRange shows a bad from answers 400 with a sentence, as a page and as JSON.
func TestOverviewBadRange(t *testing.T) {
	s := ovServer(t, sampleQuery())
	rec := get(t, s, "/overview?from=yesterday")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "This range cannot be shown: from=&#34;yesterday&#34; is neither a date nor an RFC 3339 time.") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	rec = get(t, s, "/api/overview?from=yesterday")
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusBadRequest ||
		body["error"] != `This range cannot be shown: from="yesterday" is neither a date nor an RFC 3339 time.` {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

// TestOverviewRangeBar shows the presets, the date fields and the bucket choices keep the filter.
func TestOverviewRangeBar(t *testing.T) {
	s := ovServer(t, sampleQuery())
	body := getOK(t, s, "/overview?q=status:stopped&range=30d&page=2")
	bar := block(t, body, "ov-bar")
	if u := linkWith(t, bar, "last 7 days"); u.Query().Get("range") != "7d" || u.Query().Get("q") != "status:stopped" || u.Query().Get("page") != "" {
		t.Fatal(u)
	}
	if !strings.Contains(bar, "<strong>last 30 days</strong>") {
		t.Fatal(bar)
	}
	if u := linkWith(t, bar, "hours"); u.Query().Get("bucket") != "hour" || u.Query().Get("range") != "30d" {
		t.Fatal(u)
	}
	if !strings.Contains(bar, `<input type="hidden" name="range" value="30d">`) || !strings.Contains(bar, `<input type="hidden" name="q" value="status:stopped">`) {
		t.Fatal(bar)
	}
	if !strings.Contains(bar, `name="from" value="2026-11-05"`) || !strings.Contains(bar, `name="to" value="2026-12-05"`) {
		t.Fatal(bar)
	}
	// Every link of the page is a page of the site.
	for _, u := range linksTo(t, body) {
		if u.Host != "" || !strings.HasPrefix(u.Path, "/") {
			t.Errorf("link %s", u)
		}
	}
}

// TestOverviewScript shows overview.js turns a chart of the JSON into a Chart.js configuration and follows the
// server's links, with Node.
func TestOverviewScript(t *testing.T) {
	path, err := filepath.Abs("static/overview.js")
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	code := string(src)
	for _, w := range []string{"wavego.chart", "wavego.onRefresh", "wavego.getJSON", "/api/overview", "data-ov-chart", "location.assign"} { // the side panel is sidebar.js's since v2.2
		if !strings.Contains(code, w) {
			t.Errorf("overview.js lacks %q", w)
		}
	}
	if strings.Contains(code, "http://") || strings.Contains(code, "https://") {
		t.Error("overview.js loads something from another host")
	}
	script := `
const o = require(process.argv[1]);
const c = {id: 'cost', kind: 'stacked', unit: 'usd', labels: ['a', 'b'], links: ['/overview?from=x', ''],
  series: [{name: 'example-app', color: '#112233', link: '/overview?q=project%3Aexample-app', off: '/overview?q=-project%3Aexample-app', data: [1.5, 2]},
           {name: 'other', data: [0, 1]}]};
const cfg = o.config(c);
const out = {type: cfg.type, stacked: cfg.options.scales.y.stacked, sets: cfg.data.datasets.length, color: cfg.data.datasets[0].backgroundColor,
  tick: cfg.options.scales.y.ticks.callback(1.5), link0: o.linkAt(c, 0), link1: o.linkAt(c, 1), off0: o.legendLink(c, 0), off1: o.legendLink(c, 1),
  hbar: o.config({kind: 'hbar', unit: 'seconds', labels: ['x'], series: [{name: 's', data: [75]}]}).options.indexAxis,
  line: o.config({kind: 'line', unit: 'count', labels: ['x'], series: [{name: 's', data: [1]}]}).type,
  secs: o.secs(75), bytes: o.formatter('bytes')(3 * 1024 * 1024 * 1024)};
console.log(JSON.stringify(out));`
	out, err := nodetest.Run(t, "", "-e", script, path)
	if err != nil {
		t.Fatalf("node: %v %s", err, out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	want := map[string]any{"type": "bar", "stacked": true, "sets": 2.0, "color": "#112233", "tick": "1.5",
		"link0": "/overview?from=x", "link1": "", "off0": "/overview?q=-project%3Aexample-app", "off1": "",
		"hbar": "y", "line": "line", "secs": "1 min 15 s", "bytes": "3.0 GiB"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

// ---- the insights (v1.6)

// Insights answers nothing for the existing tests' fake: their pages show the insights' empty state.
func (q *fakeOvQuery) Insights(f core.RunFilter) (core.Insights, error) { return core.Insights{}, nil }

// insQuery is the overview fake with insights: cur for the range asked, prev for the period before it.
type insQuery struct {
	*fakeOvQuery
	cur, prev core.Insights
	err       error
	calls     []core.RunFilter
}

func (q *insQuery) Insights(f core.RunFilter) (core.Insights, error) {
	q.calls = append(q.calls, f)
	if !f.To.Equal(ovNow) { // every range of fakeRange ends now; the period before ends earlier
		return q.prev, q.err
	}
	return q.cur, q.err
}

type insStore struct {
	core.Store
	q *insQuery
}

func (s insStore) Query() core.Query { return s.q }

func insServer(t *testing.T, q *insQuery) *Server {
	t.Helper()
	base := ovServer(t, q.fakeOvQuery)
	s, err := New(Options{Store: insStore{Store: base.st, q: q}, Token: testToken, Clock: core.NewFakeClock(ovNow)})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sampleInsights() core.Insights {
	return core.Insights{
		Accuracy: []core.AccuracyRow{
			{Run: "wgo-20261204-090000", Project: "example-app", Started: day(4), ForecastCost: 10, Cost: 12,
				ForecastDuration: time.Hour, Duration: 90 * time.Minute, Estimate: 2 << 30, Peak: 3 << 30, Basis: 14},
			{Run: "wgo-20261202-090000", Project: "other-app", Started: day(2), Cost: 4, Duration: 20 * time.Minute},
		},
		CostErrMedian: 20, DurationErrMedian: 50, ChecksFixed: 2,
		Causes: []core.CauseStat{{Cause: "check", Count: 3, Cost: 2.5, Time: 10 * time.Minute},
			{Cause: "pressure", Count: 5, Cost: 1, Time: 2 * time.Minute}},
		Rework: core.Rework{Cost: 6, Share: 0.2, Sessions: 4, Unknown: 2,
			ByProject: map[string]float64{"example-app": 5, "other-app": 1}},
		Parallel: []core.ParallelRow{{Run: "wgo-20261204-090000", Project: "example-app", Started: day(4), Wall: time.Hour,
			Sessions: 3 * time.Hour, QueueWait: 5 * time.Minute, Mean: 3, Max: 4}},
		SpeedupMean: 3, CacheShare: 0.6, CacheSharePrevious: 0.5,
	}
}

func sampleInsQuery() *insQuery {
	prev := core.Insights{Accuracy: []core.AccuracyRow{{Run: "wgo-20261126-090000", ForecastCost: 1, Cost: 1, Basis: 3}},
		CostErrMedian: 25, DurationErrMedian: 40, Rework: core.Rework{Cost: 4},
		Parallel: []core.ParallelRow{{Run: "wgo-20261126-090000", Wall: time.Hour, Sessions: 2 * time.Hour}}, SpeedupMean: 2}
	return &insQuery{fakeOvQuery: sampleQuery(), cur: sampleInsights(), prev: prev}
}

var insightCharts = []string{"accuracy-cost", "accuracy-duration", "causes", "rework", "parallel"}

// TestOverviewInsightsCharts: each new chart's data is in /api/overview and its table in the HTML, under the
// Insights heading below the existing charts.
func TestOverviewInsightsCharts(t *testing.T) {
	s := insServer(t, sampleInsQuery())
	j := apiOK(t, s, "/api/overview")
	by := map[string]*ovChart{}
	for _, c := range j.Charts {
		by[c.ID] = c
	}
	for _, id := range insightCharts {
		c := by[id]
		if c == nil || c.Empty != "" || len(c.Labels) == 0 || len(c.Series) == 0 {
			t.Fatalf("chart %s: %+v", id, c)
		}
		for _, sr := range c.Series {
			if len(sr.Data) != len(c.Labels) {
				t.Fatalf("chart %s series %s: %d values for %d labels", id, sr.Name, len(sr.Data), len(c.Labels))
			}
		}
	}
	if c := by["accuracy-cost"]; c.Unit != "usd" || c.Labels[0] != "wgo-20261204-090000" || c.Series[0].Data[0] != 10 || c.Series[1].Data[0] != 12 {
		t.Fatalf("accuracy-cost %+v", c)
	}
	if c := by["accuracy-duration"]; c.Unit != "seconds" || c.Series[0].Data[0] != 3600 || c.Series[1].Data[0] != 5400 {
		t.Fatalf("accuracy-duration %+v", c)
	}
	if c := by["causes"]; c.Labels[0] != "memory pressure stop" || c.Series[0].Data[0] != 5 || has(c.Labels, "failed check") {
		t.Fatalf("causes %+v", c)
	}
	if c := by["rework"]; c.Unit != "usd" || c.Labels[0] != "example-app" || c.Series[0].Data[0] != 5 {
		t.Fatalf("rework %+v", c)
	}
	if c := by["parallel"]; c.Series[0].Data[0] != 3600 || c.Series[1].Data[0] != 10800 || c.Series[2].Data[0] != 300 {
		t.Fatalf("parallel %+v", c)
	}

	body := getOK(t, s, "/overview")
	at := strings.Index(body, "<h2>Insights</h2>")
	if at < 0 || at < strings.Index(body, `id="chart-outcomes"`) || at > strings.Index(body, `id="ov-runs"`) {
		t.Fatalf("the Insights heading is not between the charts and the runs (%d)", at)
	}
	for _, id := range insightCharts {
		b := block(t, body, "chart-"+id)
		if !strings.Contains(b, `data-ov-chart="`+id+`"`) || !strings.Contains(b, `<details id="table-`+id+`"`) {
			t.Errorf("chart %s lacks its canvas or table: %s", id, b)
		}
	}
	for id, want := range map[string][]string{
		"chart-accuracy-cost":     {"$10.00", "$12.00", "+20%", "2.0 GiB", "3.0 GiB", "14 packages", "no forecast", "memory estimate"},
		"chart-accuracy-duration": {"1 h 0 min", "1 h 30 min", "+50%"},
		"chart-causes": {"memory pressure stop", ">5<", "$1.00", "2 min 0 s",
			"2 checks failed and were fixed in the session; 1 more failed in packages that did not finish."},
		"chart-rework":   {"$5.00", "$1.00", "$6.00 in all, 20.0% of all cost, over 4 sessions."},
		"chart-parallel": {"1 h 0 min", "3 h 0 min", "5 min 0 s", "3.0 sessions", "4 sessions"},
	} {
		b := html.UnescapeString(block(t, body, id))
		for _, w := range want {
			if !strings.Contains(b, w) {
				t.Errorf("%s lacks %q", id, w)
			}
		}
	}
	// The top-N control of a new chart keeps its own parameter.
	j = apiOK(t, s, "/api/overview?top_causes=5&top_accuracy-cost=5")
	for _, c := range j.Charts {
		if (c.ID == "causes" || c.ID == "accuracy-cost") && c.Top != 5 {
			t.Fatalf("%s top %d", c.ID, c.Top)
		}
	}
	b := block(t, getOK(t, s, "/overview?top_accuracy-cost=25"), "chart-accuracy-cost")
	if !strings.Contains(b, `aria-current="true">25</a>`) || linkWith(t, b, "5").Query().Get("top_accuracy-cost") != "5" {
		t.Fatal(b)
	}
}

// TestOverviewInsightsTopN: causes beyond the top N are summed as "other"; runs beyond it are left out.
func TestOverviewInsightsTopN(t *testing.T) {
	q := sampleInsQuery()
	q.cur.Causes = nil
	for i, c := range causeWords {
		q.cur.Causes = append(q.cur.Causes, core.CauseStat{Cause: c.Key, Count: 20 - i, Cost: 1})
	}
	q.cur.Accuracy = nil
	for i := 0; i < 12; i++ {
		q.cur.Accuracy = append(q.cur.Accuracy, core.AccuracyRow{Run: fmt.Sprintf("wgo-202612%02d-000000", 12-i), Cost: 1})
	}
	s := insServer(t, q)
	j := apiOK(t, s, "/api/overview?top_causes=5&top_accuracy-cost=5")
	for _, c := range j.Charts {
		switch c.ID {
		case "causes":
			if len(c.Labels) != 6 || c.Labels[5] != "other" || c.Series[0].Data[5] != 14+13+12+11 {
				t.Fatalf("causes %+v", c)
			}
		case "accuracy-cost":
			if len(c.Labels) != 5 || c.Labels[0] != "wgo-20261212-000000" {
				t.Fatalf("accuracy %+v", c)
			}
		case "accuracy-duration":
			if len(c.Labels) != 0 && len(c.Labels) != 10 {
				t.Fatalf("accuracy-duration %+v", c)
			}
		}
	}
}

// TestOverviewInsightsCards: each card with its value and change; no change with range=all.
func TestOverviewInsightsCards(t *testing.T) {
	q := sampleInsQuery()
	s := insServer(t, q)
	body := getOK(t, s, "/overview")
	for id, want := range map[string][]string{
		"card-forecast-error": {"Forecast error, median", ">20% on cost<", "50% on duration, over 1 run", "-5 points on cost, +10 on duration against the period before", "card-delta down"},
		"card-rework":         {"Cost of rework", ">$6.00<", "20.0% of all cost, 4 sessions", "+50% against the period before"},
		"card-speedup":        {"Mean speed-up", ">3.0 times<", "session time over wall time", "+50% against the period before"},
		"card-cache":          {"Input read from cache", ">60.0%<", "+10.0 points against the period before", "card-delta up"},
	} {
		b := html.UnescapeString(block(t, body, id))
		for _, w := range want {
			if !strings.Contains(b, w) {
				t.Errorf("%s lacks %q in %s", id, w, b)
			}
		}
	}
	j := apiOK(t, s, "/api/overview")
	got := map[string]ovCard{}
	for _, c := range j.Cards {
		got[c.ID] = c
	}
	for _, id := range []string{"forecast-error", "rework", "speedup", "cache"} {
		if c, ok := got[id]; !ok || c.Value == "" || c.Delta == "" {
			t.Errorf("card %s: %+v", id, c)
		}
	}
	if j.Cards[3].ID != "cost" {
		t.Fatalf("the existing cards moved: %+v", j.Cards[3])
	}

	q.calls = nil
	all := getOK(t, s, "/overview?range=all")
	if strings.Contains(all, "card-delta") || strings.Contains(all, "against the period before") {
		t.Fatal("range=all shows a change")
	}
	if len(q.calls) != 1 {
		t.Fatalf("range=all asked the store %d times", len(q.calls))
	}
	for _, c := range apiOK(t, s, "/api/overview?range=all").Cards {
		if c.Delta != "" {
			t.Fatalf("range=all: %+v", c)
		}
	}
}

// TestOverviewInsightsFilter: the filter and range reach Insights unchanged; the period before is the same
// filter over the span before.
func TestOverviewInsightsFilter(t *testing.T) {
	q := sampleInsQuery()
	s := insServer(t, q)
	q.calls = nil
	getOK(t, s, "/overview?q=project:example-app+status:stopped&range=30d")
	if len(q.calls) != 2 {
		t.Fatalf("%d calls", len(q.calls))
	}
	f := q.calls[0]
	if !f.From.Equal(ovNow.AddDate(0, 0, -30)) || !f.To.Equal(ovNow) || strings.Join(f.Projects, ",") != "example-app" ||
		strings.Join(f.Statuses, ",") != "stopped" {
		t.Fatalf("asked %+v", f)
	}
	if f.From != q.f.From || f.To != q.f.To || strings.Join(f.Projects, ",") != strings.Join(q.f.Projects, ",") {
		t.Fatalf("Insights got %+v, Overview %+v", f, q.f)
	}
	p := q.calls[1]
	if !p.To.Equal(f.From) || !p.From.Equal(f.From.Add(-30*24*time.Hour)) || strings.Join(p.Projects, ",") != "example-app" {
		t.Fatalf("the period before %+v", p)
	}
}

// TestOverviewInsightsRunLinks: a row of the accuracy and parallel charts leads to its run.
func TestOverviewInsightsRunLinks(t *testing.T) {
	s := insServer(t, sampleInsQuery())
	j := apiOK(t, s, "/api/overview")
	for _, c := range j.Charts {
		if c.ID == "accuracy-cost" || c.ID == "accuracy-duration" || c.ID == "parallel" {
			if c.Links[0] != "/runs/wgo-20261204-090000" {
				t.Errorf("%s links %v", c.ID, c.Links)
			}
		}
	}
	body := getOK(t, s, "/overview")
	for _, id := range []string{"chart-accuracy-cost", "chart-parallel"} {
		if u := linkWith(t, block(t, body, id), "wgo-20261204-090000"); u.Path != "/runs/wgo-20261204-090000" {
			t.Errorf("%s: %s", id, u)
		}
	}
	if u := linkWith(t, block(t, body, "chart-rework"), "example-app"); u.Query().Get("q") != "project:example-app" {
		t.Errorf("rework: %s", u)
	}
}

// TestOverviewInsightsUnknownRework: packages of older history without a cost per session are said in words.
func TestOverviewInsightsUnknownRework(t *testing.T) {
	q := sampleInsQuery()
	s := insServer(t, q)
	body := getOK(t, s, "/overview")
	want := "2 packages are unknown: older history has no cost per session for them, so they are left out"
	if b := block(t, body, "card-rework"); !strings.Contains(b, want) {
		t.Errorf("card: %s", b)
	}
	if b := block(t, body, "chart-rework"); !strings.Contains(b, "2 packages are unknown") {
		t.Errorf("chart: %s", b)
	}
	// Only unknown packages: the chart is empty and still says so.
	q.cur.Rework = core.Rework{Unknown: 1}
	b := block(t, getOK(t, s, "/overview"), "chart-rework")
	if !strings.Contains(b, "No session was spent again on a package in this range.") || !strings.Contains(b, "1 package is unknown") ||
		strings.Contains(b, "<canvas") {
		t.Errorf("only unknown: %s", b)
	}
}

// TestOverviewInsightsEmpty: nothing to learn from, or no answer from the store: a sentence and no chart markup.
func TestOverviewInsightsEmpty(t *testing.T) {
	for name, q := range map[string]*insQuery{
		"nothing": {fakeOvQuery: sampleQuery()},
		"error":   {fakeOvQuery: sampleQuery(), err: errors.New("not built yet")},
	} {
		s := insServer(t, q)
		body := getOK(t, s, "/overview")
		i := strings.Index(body, `<section id="ov-insights">`)
		sec := body[i:strings.Index(body, `id="ov-runs"`)]
		if strings.Contains(sec, "<canvas") || strings.Contains(sec, "<summary>table</summary>") || strings.Contains(sec, `class="card"`) ||
			strings.Contains(sec, "ov-chart") {
			t.Errorf("%s: chart markup: %s", name, sec)
		}
		want := map[string]string{"nothing": "No run finished in this range with this filter, so there is nothing to learn from yet.",
			"error": "The insights cannot be shown now: not built yet."}[name]
		if !strings.Contains(sec, want) {
			t.Errorf("%s: %s", name, sec)
		}
		j := apiOK(t, s, "/api/overview")
		if !strings.HasPrefix(j.InsightsEmpty, want) {
			t.Errorf("%s: %q", name, j.InsightsEmpty)
		}
		for _, c := range j.Charts {
			if has(insightCharts, c.ID) {
				t.Errorf("%s: chart %+v", name, c)
			}
		}
		if len(j.Cards) != 9 || len(j.Charts) != 10 {
			t.Errorf("%s: %d cards", name, len(j.Cards))
		}
	}
}

// TestOverviewNoInlineStyle: the page's template has no style attribute; dots take their colour from a class.
func TestOverviewNoInlineStyle(t *testing.T) {
	src, err := templateFS.ReadFile("templates/overview.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "style=") {
		t.Fatal("overview.html has a style attribute")
	}
	body := getOK(t, insServer(t, sampleInsQuery()), "/overview")
	if strings.Contains(body, "style=") {
		t.Fatal("the page has a style attribute")
	}
	if !strings.Contains(body, `<link rel="stylesheet" href="/static/overview.css">`) {
		t.Fatal("the page does not load overview.css")
	}
	css := readStatic(t, "overview.css")
	for i, c := range Palette() {
		cls := dotClass(c)
		if cls != fmt.Sprintf("p%d", i) || !strings.Contains(css, ".dot."+cls+" { --c: var(--p"+strconv.Itoa(i)+"); }") {
			t.Errorf("colour %s: class %s", c, cls)
		}
	}
	if dotClass(otherColor) != "po" || dotClass("#123456") != "po" || !strings.Contains(css, ".dot.po { --c: "+otherColor+"; }") {
		t.Error("the other colour has no class")
	}
	if want := `class="dot ` + dotClass(ProjectColor("example-app")) + `"`; !strings.Contains(body, want) {
		t.Errorf("no %s", want)
	}
}
