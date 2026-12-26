package progress

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// seeded is a store with the runs of storetest.Seed, seen ten days after the first one started.
func seeded(t *testing.T) (core.Store, time.Time) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	storetest.Seed(t, home)
	now := storetest.Start.Add(10 * 24 * time.Hour)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(now), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, now
}

func fact(t *testing.T, d Data, key string) Fact {
	t.Helper()
	i := slices.IndexFunc(d.Facts, func(f Fact) bool { return f.Key == key })
	if i < 0 {
		t.Fatalf("no fact %q in %+v", key, d.Facts)
	}
	return d.Facts[i]
}

func TestGatherFacts(t *testing.T) {
	st, now := seeded(t)
	// alpha: run a2 (one package, $3.00, and an integration, $0.10) in the range, run a1 (two packages, $4.00,
	// and an integration) in the six days before.
	d, err := Gather(st, nil, nil, Ask{Project: storetest.ProjectA, From: now.AddDate(0, 0, -6)}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		key, text   string
		value, prev float64
	}{
		{"cost", "$3.10", 3.1, 4.1}, {"done", "1", 1, 2}, {"not_done", "0", 0, 0}, {"merged", "0", 0, 0},
		{"plans", "1", 1, 1}, {"flows", "0", 0, 0}, {"plan_cost", "$3.10", 3.1, 4.1},
	} {
		f := fact(t, d, c.key)
		if f.Text != c.text || !near(f.Value, c.value) || !near(f.Before, c.prev) {
			t.Errorf("%s: got %+v, want %+v", c.key, f, c)
		}
	}
	if f := fact(t, d, "plan_time"); f.Value <= 0 || f.Before <= 0 {
		t.Errorf("time per plan: %+v", f)
	}
	if len(d.Plans) != 1 || d.Plans[0].Done != 1 || d.Plans[0].Packages != 1 || d.Plans[0].Status != core.RunFinished ||
		!near(d.Plans[0].Cost, 3.1) || d.Plans[0].Title == "" {
		t.Errorf("plans: %+v", d.Plans)
	}
	if len(d.Running) != 0 {
		t.Errorf("running: %q", d.Running)
	}
	var cost, done float64
	for _, s := range d.Series {
		for _, p := range s.Points {
			switch s.Name {
			case SeriesCost:
				cost += p.Value
			case SeriesDone:
				done += p.Value
			}
		}
	}
	if !near(cost, 3.1) || done != 1 {
		t.Errorf("the days add up to $%.2f and %v packages", cost, done)
	}
}

func near(a, b float64) bool { return a-b < 0.001 && b-a < 0.001 }

func TestGatherRunningWaitingMerged(t *testing.T) {
	st, now := seeded(t)
	flows := []flow.State{
		{Meta: flow.Meta{ID: "f1", Name: "Exports", Project: storetest.ProjectB, Created: now.AddDate(0, 0, -2)}, Status: flow.FlowRunning,
			Plans: []flow.PlanState{{Name: "a", State: flow.PlanMerged}, {Name: "b", State: flow.PlanRunning}}},
		{Meta: flow.Meta{ID: "f2", Name: "Reports", Project: storetest.ProjectB, Created: now.AddDate(0, 0, -9)}, Status: flow.FlowStopped,
			Plans: []flow.PlanState{{Name: "c", State: flow.PlanStuck}}},
		{Meta: flow.Meta{ID: "f3", Name: "Other", Project: storetest.ProjectA, Created: now}, Status: flow.FlowRunning},
	}
	qs := []core.Question{
		{Kind: core.QuestionTicket, Project: storetest.ProjectB, Issue: 42, Text: "Which\nformat?", Asked: now},
		{Kind: core.QuestionDefault, Project: storetest.ProjectB, Text: "a"},
		{Kind: core.QuestionDefault, Project: storetest.ProjectB, Text: "b"},
		{Kind: core.QuestionTicket, Project: storetest.ProjectA, Issue: 7, Text: "not mine"},
	}
	d, err := Gather(st, flows, qs, Ask{Project: storetest.ProjectB}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.To.Sub(d.From); got != DefaultDays*24*time.Hour {
		t.Errorf("the default range is %s", got)
	}
	if len(d.Running) != 2 || !strings.Contains(d.Running[0], "is running since 2 Dec 09:00: 0 of 2 packages done") ||
		d.Running[1] != `The flow "Exports" is running: 1 of 2 plans merged.` {
		t.Errorf("running: %q", d.Running)
	}
	want := []string{`The flow "Reports" is stopped: 0 of 1 plan merged.`, "Ticket #42 asks: Which format?", "2 defaults wait to be confirmed."}
	if !slices.Equal(d.Waiting, want) {
		t.Errorf("waiting: %q, want %q", d.Waiting, want)
	}
	if f := fact(t, d, "flows"); f.Value != 1 || f.Before != 1 {
		t.Errorf("flows: %+v", f)
	}
	// Whatever wavego says itself passes the check of the story.
	s := Check(Story{Moved: d.Running, Stuck: d.Waiting}, d)
	if s.Left != 0 {
		t.Errorf("%d of wavego's own sentences were left out: kept %+v", s.Left, s)
	}
}

// mergedQuery says that every run's pull request was merged, as the store does once a forge told it.
type mergedStore struct{ core.Store }
type mergedQuery struct{ core.Query }

func (s mergedStore) Query() core.Query { return mergedQuery{s.Store.Query()} }
func (q mergedQuery) RunsPage(f core.RunFilter, sort string, page, size int) ([]core.RunSummary, core.Totals, error) {
	rows, tot, err := q.Query.RunsPage(f, sort, page, size)
	for i := range rows {
		rows[i].Outcome.PRMerged = rows[i].Outcome.PRURL != ""
	}
	return rows, tot, err
}

func TestGatherMerged(t *testing.T) {
	st, now := seeded(t)
	d, err := Gather(mergedStore{st}, nil, nil, Ask{Project: storetest.ProjectA, From: now.AddDate(0, 0, -11)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Merged) != 1 || !strings.HasSuffix(d.Merged[0], "was merged as pull request #1.") || len(d.Plans) != 2 ||
		d.Plans[1].PR != 1 || d.Plans[0].Run < d.Plans[1].Run {
		t.Errorf("merged %q, plans %+v", d.Merged, d.Plans)
	}
}

func TestGatherRefuses(t *testing.T) {
	st, now := seeded(t)
	if _, err := Gather(st, nil, nil, Ask{}, now); err == nil {
		t.Error("no project was accepted")
	}
	if _, err := Gather(st, nil, nil, Ask{Project: "x", From: now, To: now.Add(-time.Hour)}, now); err == nil {
		t.Error("a range that ends before it starts was accepted")
	}
}

func TestEmptyProject(t *testing.T) {
	st, now := seeded(t)
	d, err := Gather(st, nil, nil, Ask{Project: "example-app"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if p := string(Page(Report{ID: "20261203-090000", Data: d})); !strings.Contains(p, "Nothing ran in example-app") || strings.Contains(p, "<svg") {
		t.Errorf("the page of an empty project:\n%s", p[strings.Index(p, "<body>"):])
	}
}

func TestLongRangeIsByWeek(t *testing.T) {
	st, now := seeded(t)
	d, err := Gather(st, nil, nil, Ask{Project: storetest.ProjectA, From: now.AddDate(0, -6, 0)}, now)
	if err != nil {
		t.Fatal(err)
	}
	if d.Series[0].Name != "Cost per week" || len(d.Series[0].Points) > 30 {
		t.Errorf("%s has %d points", d.Series[0].Name, len(d.Series[0].Points))
	}
	if p := string(Page(Report{Data: d})); !strings.Contains(p, "not done per week") {
		t.Error("the page has no chart by week")
	}
}

func TestHomeOfReports(t *testing.T) {
	if got := (Store{Home: "/h"}).HTML("example-app", "20261203-090000"); got != filepath.FromSlash("/h/projects/example-app/reports/20261203-090000.html") {
		t.Error(got)
	}
}
