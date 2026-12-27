package cli

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// v2.33 SPEC G5: watch says what a package of a graph run waits on, that a done one waits for its merge, and
// names the joins.
func TestWatchScreenGraph(t *testing.T) {
	after := map[core.PackageID][]core.PackageID{"1.1": nil, "1.2": nil, "2.1": {"1.1"}, "2.2": {"1.2", "2.1"}}
	v := &report.View{ID: "20260105-100000-demo", Started: watchStart, State: core.RunState{ID: "20260105-100000-demo",
		Project: "example-app", Prefix: "demo", Feature: "feat/demo", Status: core.RunRunning, Graph: after,
		Batches: []core.BatchState{{N: 1, Status: core.BatchRunning, Packages: []core.PkgState{
			{ID: "1.1", Status: core.PkgDone, Merged: true, MergedAt: watchNow},
			{ID: "1.2", Status: core.PkgDone},
			{ID: "2.1", Status: core.PkgRunning, After: after["2.1"], StartedAt: watchStart},
			{ID: "2.2", Status: core.PkgPending, After: after["2.2"]},
		}, Joins: []core.JoinState{{K: 1, Status: core.JoinRunning, Why: core.JoinConflict, Packages: []core.PackageID{"1.2"},
			Session: core.SessionState{Started: watchStart, Usage: core.Usage{Input: 1000, CostUSD: 0.5}}}}}}}}
	got := watchScreen(watchSnap{Now: watchNow, Runs: []watchRun{{View: v}}}, 120, false)
	fits(t, got, 120)
	golden(t, "watch-graph.golden", got)
}
