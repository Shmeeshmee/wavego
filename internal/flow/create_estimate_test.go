package flow

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// estimatingRuns is the run store that also estimates (store.Store's EstimateFlow): it records what it was
// asked and gives fixed estimates.
type estimatingRuns struct {
	*fakeRuns
	plans []core.PlanShape
	lanes [][]int
	at    time.Time
}

func (e *estimatingRuns) EstimatePlan(core.PlanShape, time.Time) core.Estimate {
	return core.Estimate{}
}

func (e *estimatingRuns) EstimateFlow(plans []core.PlanShape, lanes [][]int, at time.Time) ([]core.Estimate, core.Estimate) {
	e.plans, e.lanes, e.at = plans, lanes, at
	per := make([]core.Estimate, len(plans))
	for i := range per {
		per[i] = core.Estimate{Wall: [3]time.Duration{time.Duration(i+1) * time.Hour, 0, 0}, Basis: 10 + i, From: core.EstimateFromProject}
	}
	return per, core.Estimate{Wall: [3]time.Duration{3 * time.Hour}, Basis: 21, From: core.EstimateFromProject}
}

// TestCreateDryRunEstimates: a two-lane dry run gives each plan's estimate in order and the flow's, from the
// lanes it found, the session limit of the config and the clock's time; a real create gives none.
func TestCreateDryRunEstimates(t *testing.T) {
	h := newHarness(t)
	planLanes, planLanesWith = Plan, PlanWith
	h.plan("a", "pa", "internal/a/")
	h.plan("b", "pb", "internal/b/")
	h.plan("c", "pc", "internal/a/")
	runs := &estimatingRuns{fakeRuns: h.runs}
	d := h.deps()
	d.Runs = runs
	d.Cfg.Memory.MaxSessions = 3
	out, err := Create(context.Background(), d, CreateIn{Repo: h.root, Plans: []string{"a", "b", "c"}, DryRun: true})
	if err != nil || len(out.Problems) > 0 {
		t.Fatal(err, out.Problems)
	}
	if want := [][]string{{"a", "c"}, {"b"}}; !reflect.DeepEqual(out.Lanes.Lanes, want) {
		t.Fatalf("lanes %v, want %v", out.Lanes.Lanes, want)
	}
	if want := [][]int{{0, 2}, {1}}; !reflect.DeepEqual(runs.lanes, want) {
		t.Errorf("estimator lanes %v, want %v", runs.lanes, want)
	}
	if len(runs.plans) != 3 || runs.plans[0].Lanes != 3 || len(runs.plans[0].Items) != 1 || runs.plans[0].Batches != 1 {
		t.Errorf("shapes %+v", runs.plans)
	}
	for i, s := range runs.plans {
		if s.PRs != 1 { // the plans have no "pr:" header; a flow runs each with "--pr plan"
			t.Errorf("shape %d: PRs %d, want 1", i, s.PRs)
		}
	}
	if !runs.at.Equal(st0) {
		t.Errorf("estimated at %v, want %v", runs.at, st0)
	}
	if out.Estimates == nil {
		t.Fatal("no estimates in a dry run")
	}
	var names []string
	for i, p := range out.Estimates.Plans {
		names = append(names, p.Plan)
		if p.Estimate.Basis != 10+i {
			t.Errorf("plan %s: estimate %+v", p.Plan, p.Estimate)
		}
	}
	if !reflect.DeepEqual(names, []string{"a", "b", "c"}) {
		t.Errorf("plans %v", names)
	}
	if out.Estimates.Total.Basis != 21 || out.Estimates.Total.Wall[0] != 3*time.Hour {
		t.Errorf("total %+v", out.Estimates.Total)
	}
	assertNothingWritten(t, h, "")

	// Without an estimating store, or without dry run, there are none.
	if out, err := Create(context.Background(), h.deps(), CreateIn{Repo: h.root, Plans: []string{"a", "b"}, DryRun: true}); err != nil || out.Estimates != nil {
		t.Errorf("estimates without an estimator: %+v %v", out.Estimates, err)
	}
}
