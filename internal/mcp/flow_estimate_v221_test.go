package mcp

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

// testEstimates are the estimates of testLanes' plans: a, b and c with numbers, the flow too.
func testEstimates() *flow.Estimates {
	est := func(lo, mid, hi time.Duration, c0, c1, c2 float64, basis int) core.Estimate {
		return core.Estimate{Wall: [3]time.Duration{lo, mid, hi}, Cost: [3]float64{c0, c1, c2}, Basis: basis, From: core.EstimateFromProject}
	}
	return &flow.Estimates{
		Plans: []flow.PlanEstimate{
			{Plan: "a", Estimate: est(40*time.Minute, time.Hour, 90*time.Minute, 8, 10.5, 14, 20)},
			{Plan: "b", Estimate: core.Estimate{None: "not enough past packages to estimate (3 found)"}},
			{Plan: "c", Estimate: est(30*time.Minute, 45*time.Minute, time.Hour, 5, 6.25, 9, 21)},
		},
		Total: est(70*time.Minute, 95*time.Minute, 140*time.Minute, 18.4, 24.9, 33, 41),
	}
}

// TestFlowCreateDryRunAnswersEstimates: a two-lane dry run answers each plan's estimate and the flow's, in
// the shape of SPEC E2.
func TestFlowCreateDryRunAnswersEstimates(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	f.out = testLanes()
	f.out.Estimates = testEstimates()
	out, isErr := e.call(ToolFlow, map[string]any{"action": "create", "repo": e.repo, "plans": []string{"a", "b", "c"},
		"dry_run": true})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var got struct {
		Lanes    [][]string                   `json:"lanes"`
		Estimate map[string]any               `json:"estimate"`
		Plans    []map[string]json.RawMessage `json:"plans"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err, out)
	}
	if len(got.Lanes) != 2 {
		t.Fatalf("lanes %v", got.Lanes)
	}
	want := map[string]any{"wall": []any{"1h10m", "1h35m", "2h20m"}, "cost": []any{18.4, 24.9, 33.0}, "basis": 41.0, "from": "this project"}
	if !reflect.DeepEqual(got.Estimate, want) {
		t.Errorf("flow estimate %v, want %v", got.Estimate, want)
	}
	wantPlans := map[string]string{
		"a": `{"wall":["40m","1h","1h30m"],"cost":[8,10.5,14],"basis":20,"from":"this project"}`,
		"b": `{"none":"not enough past packages to estimate (3 found)"}`,
		"c": `{"wall":["30m","45m","1h"],"cost":[5,6.25,9],"basis":21,"from":"this project"}`,
	}
	for _, p := range got.Plans {
		var name string
		_ = json.Unmarshal(p["plan"], &name)
		if string(p["estimate"]) != wantPlans[name] {
			t.Errorf("plan %s: estimate %s, want %s", name, p["estimate"], wantPlans[name])
		}
	}
	if len(got.Plans) != 3 {
		t.Errorf("plans %v", got.Plans)
	}
}

// TestFlowCreateWithoutEstimatesHasNone: no estimate field when Create gave none (a real create).
func TestFlowCreateWithoutEstimatesHasNone(t *testing.T) {
	res := CreateResult("/r", []string{"a", "b", "c"}, testLanes(), false)
	if res.Estimate != nil || res.Plans[0].Estimate != nil {
		t.Errorf("estimates without any: %+v", res)
	}
}

// TestFlowEstimateLine: the answer's estimate says the line of SPEC E2 back.
func TestFlowEstimateLine(t *testing.T) {
	e := FlowEstimateOf(testEstimates().Total)
	if got, want := e.Line(), "estimate: 1h35m (1h10m to 2h20m), $24.90 ($18.40 to $33.00), from 41 past packages of this project"; got != want {
		t.Errorf("line %q, want %q", got, want)
	}
	if got := FlowEstimateOf(core.Estimate{None: "not enough past packages to estimate (3 found)"}).Line(); got != "estimate: not enough past packages to estimate (3 found)" {
		t.Errorf("line %q", got)
	}
}
