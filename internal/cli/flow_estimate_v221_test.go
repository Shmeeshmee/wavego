package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

// TestFlowCreateDryRunPrintsEstimates: a two-lane dry run prints each plan's estimate line and the flow's.
func TestFlowCreateDryRunPrintsEstimates(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.out = testCreateOut()
	f.out.Estimates = &flow.Estimates{
		Plans: []flow.PlanEstimate{
			{Plan: "a", Estimate: core.Estimate{Wall: [3]time.Duration{40 * time.Minute, time.Hour, 90 * time.Minute}, Cost: [3]float64{8, 10.5, 14}, Basis: 20, From: core.EstimateFromProject}},
			{Plan: "b", Estimate: core.Estimate{None: "not enough past packages to estimate (3 found)"}},
			{Plan: "c", Estimate: core.Estimate{Wall: [3]time.Duration{30 * time.Minute, 45 * time.Minute, time.Hour}, Cost: [3]float64{5, 6.25, 9}, Basis: 6, From: core.EstimateFromAll}},
		},
		Total: core.Estimate{Wall: [3]time.Duration{70 * time.Minute, 95 * time.Minute, 140 * time.Minute}, Cost: [3]float64{18.4, 24.9, 33}, Basis: 41, From: core.EstimateFromProject},
	}
	out, err := flowCmd(t, "flow", "create", "a", "b", "c", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  lane 1: a, b\n",
		"  lane 2: c\n",
		"  a: estimate: 1h (40m to 1h30m), $10.50 ($8.00 to $14.00), from 20 past packages of this project\n",
		"  b: estimate: not enough past packages to estimate (3 found)\n",
		"  c: estimate: 45m (30m to 1h), $6.25 ($5.00 to $9.00), from 6 past packages of all projects\n",
		"  the flow: estimate: 1h35m (1h10m to 2h20m), $24.90 ($18.40 to $33.00), from 41 past packages of this project\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "the flow: estimate") > strings.Index(out, "next:") {
		t.Errorf("the estimate comes after next:\n%s", out)
	}
}

// TestFlowCreateWithoutEstimatesPrintsNone: no estimate line when Create gave none.
func TestFlowCreateWithoutEstimatesPrintsNone(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.out = testCreateOut()
	out, err := flowCmd(t, "flow", "create", "a", "b", "c", "--dry-run")
	if err != nil || strings.Contains(out, "estimate") {
		t.Fatalf("%v\n%s", err, out)
	}
}
