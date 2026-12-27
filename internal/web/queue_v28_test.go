package web

import (
	"fmt"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// Forecast: the Overview's fake has no forecast.
func (q *fakeOvQuery) Forecast(string) (core.Forecast, error) { return core.Forecast{}, nil }

func TestQueueWords(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	run := func(prefix string, statuses ...string) core.RunState {
		st := core.RunState{Prefix: prefix}
		for i, s := range statuses {
			st.Batches = append(st.Batches, core.BatchState{N: i + 1, Status: s})
		}
		return st
	}
	in := func(d time.Duration) core.Forecast { return core.Forecast{Basis: 3, Finish: now.Add(d)} }
	for _, c := range []struct{ got, want string }{
		{batchWords(run("ex", core.BatchDone, core.BatchIntegrating, core.BatchPending)), "batch 2 of 3, integrating"},
		{batchWords(run("ex", core.BatchDone, core.BatchRunning)), "batch 2 of 2"},
		{batchWords(run("ex", core.BatchPending)), "batch 1 of 1, not started"},
		{batchWords(run("ex", core.BatchDone, core.BatchPending)), "batch 1 of 2, done"},
		{batchWords(run(core.LandPrefix, core.BatchRunning)), ""},
		{batchWords(run("ex")), ""},
		{finishWords(in(4*time.Hour+20*time.Minute), now, time.UTC), "should finish at 14:20"},
		{finishWords(in(24*time.Hour), now, time.UTC), "should finish on 24 Dec 10:00"},
		{finishWords(core.Forecast{Basis: 3, Finish: now, Overdue: true, Reason: "overdue"}, now, time.UTC), "should finish any minute"},
		{finishWords(core.Forecast{Reason: "no history"}, now, time.UTC), ""},
		{queueLine(nil, 0, 1<<30), "nothing runs"},
		{queueLine([]LeaseRow{{Estimate: 2 << 30}}, 0, 55<<29), "1 session running, 2 GB of 27.5 GB in use"},
		{queueLine([]LeaseRow{{Estimate: 1 << 30}, {Estimate: 1 << 29}}, 0, 0), "2 sessions running, 1.5 GB in use"},
		{queueLine([]LeaseRow{{Estimate: 1 << 30}}, 3<<29, 0), "1 session running, 2.5 GB in use"},
		{queueLine(nil, 1<<30, 0), "0 sessions running, 1 GB in use"},
		{NowCard{Questions: 1}.QuestionsText(), "1 question waits for your answer"},
		{NowCard{Questions: 2}.QuestionsText(), "2 questions wait for your answer"},
		{NowCard{}.QuestionsText(), ""},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

// A card has its run's packages, batch and sessions; a session of no active run is beside the cards.
func TestQueueNowCards(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.q.leases = append(f.q.leases, core.Lease{ID: "L9", State: "running", StartedAt: f.clk.Now(),
		LeaseRequest: core.LeaseRequest{RunID: "issue-12", Project: storetest.ProjectA, Pkg: core.TicketPlanPkg(12),
			Kind: core.KindTicketPlan, Estimate: 1 << 30}})
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if len(p.Now) != 1 || len(p.Others) != 1 || p.Others[0].Pkg != "ticket plan #12" {
		t.Fatalf("now %+v, others %+v", p.Now, p.Others)
	}
	c := p.Now[0]
	if c.Run.ID != f.ids[3] || c.Total != 2 || c.Working != 1 || c.Done != 0 || c.Batch != "batch 1 of 1" ||
		len(c.Sessions) != 1 || c.Sessions[0].Pkg != "3.1" {
		t.Errorf("card %+v", c)
	}
	if p.Line != "2 sessions running, 5 GB in use" {
		t.Errorf("line %q", p.Line)
	}
}

// A stored plan keeps its last run when gc removed the run's folder; plans sort by their numbers.
func TestStoredPlansAfterGC(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.planRun(t, "sp", "v2.2", nil, []core.PackageID{"1.1"},
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished}))
	setRunSource(t, r, core.PlanStore, "v2.2")
	repo := f.planRun(t, "rp", "docs/v2.3", nil, []core.PackageID{"1.1"}) // a plan folder of the repository
	f.srv = plansServer(t, f, fakePlans{storetest.ProjectA: {
		{Project: storetest.ProjectA, Name: "v2.10", Title: "v2.10: due dates (#7)"},
		{Project: storetest.ProjectA, Name: "v2.3"}, {Project: storetest.ProjectA, Name: "v2.2"},
	}})
	for _, when := range []string{"with the folder", "folder gone"} {
		var p QueuePage
		f.api(t, "/api/queue", &p)
		if len(p.StoredPlans) != 1 {
			t.Fatalf("%s: %+v", when, p.StoredPlans)
		}
		g := p.StoredPlans[0]
		var names []string
		for _, r := range g.Plans {
			names = append(names, r.Name)
		}
		if got := strings.Join(names, " "); got != "v2.2 v2.3 v2.10" {
			t.Errorf("%s: order %s", when, got)
		}
		if g.Plans[0].LastRun != r.ID() || g.Plans[0].LastStatus != core.RunFinished || g.Plans[1].LastRun != "" {
			t.Errorf("%s: %+v", when, g.Plans)
		}
		if g.Plans[2].Title != "Due dates" || g.Plans[1].Title != "v2.3" {
			t.Errorf("%s: titles %+v", when, g.Plans)
		}
		if len(g.Finished()) != 1 || len(g.Open()) != 2 {
			t.Errorf("%s: finished %+v, open %+v", when, g.Finished(), g.Open())
		}
		for _, d := range []string{r.Dir(), repo.Dir()} {
			if err := os.RemoveAll(d); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// queueHiddenServer is the fixture's page with a hidden store, and with stored plans.
func queueHiddenServer(t *testing.T, f *fixture, plans planLister) hidden.Store {
	t.Helper()
	h := hidden.Store{Home: t.TempDir()}
	s, err := New(Options{Store: f.st, Queue: f.q, Clock: f.clk, Hidden: h})
	if err != nil {
		t.Fatal(err)
	}
	s.plans = plans
	f.srv = httptest.NewServer(s)
	t.Cleanup(f.srv.Close)
	return h
}

func hide(t *testing.T, h hidden.Store, at time.Time, items ...hidden.Item) {
	t.Helper()
	for _, it := range items {
		if err := h.Hide(at, "page", hidden.Entry{Item: it}); err != nil {
			t.Fatal(err)
		}
	}
}

// What runs now comes first, and Waiting only when something waits.
func TestQueueSectionOrder(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.srv = plansServer(t, f, fakePlans{})
	order := func() string {
		var ids []string
		for _, m := range regexp.MustCompile(`<section id="([^"]+)"`).FindAllStringSubmatch(f.page(t, "/"), -1) {
			ids = append(ids, m[1])
		}
		return strings.Join(ids, " ")
	}
	if got := order(); got != "queue-head now recent stored-plans estimates" {
		t.Errorf("nothing waits: %s", got)
	}
	f.newRun(t, "w2", ev(core.EvRunWaiting, 0, "", core.RunWaitingData{After: f.ids[3]}))
	if got := order(); got != "queue-head now waiting recent stored-plans estimates" {
		t.Errorf("a run waits: %s", got)
	}
}

// A removed run leaves Recent and its total, not the Overview; one that runs shows whatever the file says.
func TestQueueRemovedRuns(t *testing.T) {
	t.Parallel()
	f := setup(t)
	h := queueHiddenServer(t, f, nil)
	cost := func() float64 {
		var o struct {
			Totals core.Cards `json:"totals"`
		}
		f.api(t, "/api/overview?range=all", &o)
		return o.Totals.Cost
	}
	before := cost()
	body := f.page(t, "/", `data-remove="run"`, `data-pick="run"`)
	if strings.Contains(body, `data-id="`+f.ids[3]+`"`) || strings.Contains(body, "/removed?kind=run") {
		t.Error("a running run can be removed, or something counts as removed")
	}
	hide(t, h, f.clk.Now(), hidden.Item{Kind: hidden.Run, ID: f.ids[0]}, hidden.Item{Kind: hidden.Run, ID: f.ids[3]})
	var p QueuePage
	f.api(t, "/api/queue", &p)
	for _, r := range p.Recent {
		if r.ID == f.ids[0] {
			t.Error("the removed run is in Recent")
		}
	}
	if len(p.Recent) != 2 || p.RecentPager.Total != 2 || p.RecentTotal.Label != "Total of 2 runs" || p.RecentRemoved.Count != 1 {
		t.Errorf("recent %d, pager %d, total %+v, removed %+v", len(p.Recent), p.RecentPager.Total, p.RecentTotal, p.RecentRemoved)
	}
	if len(p.Now) != 1 || p.Now[0].Run.ID != f.ids[3] {
		t.Errorf("a removed run that runs is not under Now: %+v", p.Now)
	}
	f.page(t, "/", `<a href="/removed?kind=run">1 removed</a>`)
	if after := cost(); after != before || before == 0 {
		t.Errorf("the Overview's cost went from %v to %v", before, after)
	}
}

// A removed plan leaves the list until it is put again; a plan with an active run always shows, without Remove.
func TestQueueRemovedPlans(t *testing.T) {
	t.Parallel()
	f := setup(t)
	put := f.clk.Now().Add(-time.Hour)
	plans := fakePlans{storetest.ProjectA: {{Project: storetest.ProjectA, Name: "one", PutAt: put},
		{Project: storetest.ProjectA, Name: "demo", PutAt: put}}}
	setRunSource(t, f.planRun(t, "sp", "demo", nil, []core.PackageID{"1.1"}), core.PlanStore, "demo")
	h := queueHiddenServer(t, f, plans)
	hide(t, h, f.clk.Now(), hidden.Item{Kind: hidden.Plan, Project: storetest.ProjectA, ID: "one"},
		hidden.Item{Kind: hidden.Plan, Project: storetest.ProjectA, ID: "demo"})
	names := func() string {
		var p QueuePage
		f.api(t, "/api/queue", &p)
		s := fmt.Sprint(p.PlansRemoved.Count)
		for _, g := range p.StoredPlans {
			for _, r := range g.Plans {
				s += " " + r.Name
			}
		}
		return s
	}
	if got := names(); got != "1 demo" {
		t.Errorf("removed: %s", got)
	}
	if body := f.page(t, "/"); strings.Contains(body, `data-remove="plan"`) {
		t.Error("a plan with an active run has a Remove button")
	}
	plans[storetest.ProjectA][0].PutAt = f.clk.Now().Add(time.Minute)
	if got := names(); got != "0 demo one" {
		t.Errorf("put again: %s", got)
	}
	f.page(t, "/", `data-remove="plan" data-project="`+storetest.ProjectA+`" data-id="one"`)
}
