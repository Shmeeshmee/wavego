package web

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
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
		{queueLine(nil, 1<<30), "nothing runs"},
		{queueLine([]LeaseRow{{Estimate: 2 << 30}}, 55<<29), "1 session running, 2 GB of 27.5 GB in use"},
		{queueLine([]LeaseRow{{Estimate: 1 << 30}, {Estimate: 1 << 29}}, 0), "2 sessions running, 1.5 GB in use"},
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
