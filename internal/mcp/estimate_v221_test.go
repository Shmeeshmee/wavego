package mcp

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// estStore is a run store that also estimates, as *store.Store does, with a fixed answer; it keeps the shape
// it was asked about.
type estStore struct {
	core.Store
	est core.Estimate

	mu    sync.Mutex
	shape core.PlanShape
	at    time.Time
}

func (s *estStore) EstimatePlan(sh core.PlanShape, at time.Time) core.Estimate {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shape, s.at = sh, at
	return s.est
}

func (s *estStore) EstimateFlow(plans []core.PlanShape, lanes [][]int, at time.Time) ([]core.Estimate, core.Estimate) {
	return make([]core.Estimate, len(plans)), s.est
}

// putEstimate puts the stored test plan with a store that answers est and returns the put answer's raw
// estimate and the store.
func putEstimate(t *testing.T, est core.Estimate) (json.RawMessage, *estStore) {
	t.Helper()
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	var es *estStore
	fp := newFakePlans()
	e := setupWith(t, 0, func(d *Deps) {
		es = &estStore{Store: d.Store, est: est}
		d.Store = es
		d.Plans = fp
		d.Project = func(string) (string, error) { return "example-app", nil }
		d.Now = func() time.Time { return at }
	})
	out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	if isErr {
		t.Fatal(out)
	}
	var res struct {
		Stored   bool
		Estimate json.RawMessage
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !res.Stored {
		t.Fatalf("not stored: %s", out)
	}
	es.mu.Lock()
	defer es.mu.Unlock()
	if es.shape.Project != "example-app" || es.shape.Batches != 2 || len(es.shape.Items) != 2 || es.shape.Lanes <= 0 {
		t.Errorf("shape %+v", es.shape)
	}
	if !es.at.Equal(at) {
		t.Errorf("estimated at %v, want %v", es.at, at)
	}
	return res.Estimate, es
}

// v2.21 SPEC E2: wave_plan put answers the estimate with its numbers.
func TestPlanPutEstimate(t *testing.T) {
	raw, _ := putEstimate(t, core.Estimate{Wall: [3]time.Duration{70 * time.Minute, 95 * time.Minute, 140 * time.Minute},
		Cost: [3]float64{18.4, 24.9, 33}, Basis: 41, From: core.EstimateFromProject})
	want := `{"wall":["1h10m","1h35m","2h20m"],"cost":[18.4,24.9,33],"basis":41,"from":"this project"}`
	if string(raw) != want {
		t.Errorf("estimate %s, want %s", raw, want)
	}
}

// v2.21 SPEC E2: with too few past packages the estimate is only the reason.
func TestPlanPutEstimateNone(t *testing.T) {
	raw, _ := putEstimate(t, core.Estimate{None: "not enough past packages to estimate (3 found)"})
	want := `{"none":"not enough past packages to estimate (3 found)"}`
	if string(raw) != want {
		t.Errorf("estimate %s, want %s", raw, want)
	}
}

// A put that stores nothing answers no estimate.
func TestPlanPutEstimateNotOnProblems(t *testing.T) {
	fp := newFakePlans()
	e := setupWith(t, 0, func(d *Deps) {
		d.Store = &estStore{Store: d.Store, est: core.Estimate{None: "x"}}
		d.Plans = fp
		d.Project = func(string) (string, error) { return "example-app", nil }
	})
	out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo",
		"files": map[string]any{"RUN.tsv": storedTSV}})
	if isErr {
		t.Fatal(out)
	}
	if strings.Contains(out, `"estimate"`) || !strings.Contains(out, `"stored":false`) {
		t.Errorf("answer %s", out)
	}
}

// The put estimate lays the plan over memory.max_sessions as Deps.MaxSessions reads it.
func TestPlanPutEstimateMaxSessions(t *testing.T) {
	var es *estStore
	fp := newFakePlans()
	e := setupWith(t, 0, func(d *Deps) {
		es = &estStore{Store: d.Store, est: core.Estimate{None: "x"}}
		d.Store = es
		d.Plans = fp
		d.Project = func(string) (string, error) { return "example-app", nil }
		d.MaxSessions = func() int { return 7 }
	})
	if out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()}); isErr {
		t.Fatal(out)
	}
	es.mu.Lock()
	defer es.mu.Unlock()
	if es.shape.Lanes != 7 {
		t.Errorf("lanes %d, want 7", es.shape.Lanes)
	}
}
