package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

var estAt = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// estPkg is an ended package of an estimate's history: minutes long, costing c, ended ten days before estAt.
func estPkg(id core.PackageID, model, effort, typ, verdict string, minutes, c float64) store.HistoryPkg {
	return store.HistoryPkg{ID: id, Batch: 1, Model: model, Effort: effort, Type: typ, Verdict: verdict,
		Duration: time.Duration(minutes * float64(time.Minute)), Usage: core.Usage{CostUSD: c},
		Ended: estAt.Add(-10 * 24 * time.Hour)}
}

func estLine(id, project, prefix string, pkgs ...store.HistoryPkg) store.HistoryLine {
	started := estAt.Add(-10*24*time.Hour - 3*time.Hour)
	return store.HistoryLine{RunSummary: core.RunSummary{ID: id, Project: project, Prefix: prefix, Kind: core.RunKind(prefix),
		Status: core.RunFinished, Started: started, Ended: started.Add(3 * time.Hour)}, Packages: pkgs}
}

// estStore opens a store over a temporary home holding lines as its history.
func estStore(t *testing.T, lines ...store.HistoryLine) *store.Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	writeHistory(t, home, lines...)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// appHistory: example-app has five backend packages (m, medium) of 10 to 50 minutes costing 1 to 5 dollars
// and integrations of 4 and 6 minutes costing 0.10 and 0.30 dollars. Left out of a backend m medium
// estimate: another model's package, a failed one, one 100 days old, and other-app's packages.
func appHistory() []store.HistoryLine {
	ok := core.PkgDone
	old := estPkg("1.9", "m", "medium", "backend", ok, 999, 99)
	old.Ended = estAt.Add(-100 * 24 * time.Hour)
	return []store.HistoryLine{
		estLine("h-1", "example-app", "h1",
			estPkg("1.1", "m", "medium", "backend", ok, 10, 1), estPkg("1.2", "m", "medium", "backend", ok, 20, 2),
			estPkg("1.3", "m", "medium", "backend", ok, 30, 3), estPkg("1.4", "m", "medium", "backend", core.PkgMerged, 40, 4),
			estPkg("1.5", "m", "medium", "backend", ok, 50, 5),
			estPkg("1.6", "m2", "medium", "backend", ok, 999, 99),
			estPkg("1.7", "m", "medium", "backend", core.PkgFailed, 999, 99), old,
			estPkg("batch-1", "", "", "", ok, 4, 0.1), estPkg("batch-2", "", "", "", ok, 6, 0.3)),
		estLine("h-other", "other-app", "x",
			estPkg("1.1", "m", "medium", "backend", ok, 999, 99), estPkg("batch-1", "", "", "", ok, 999, 99)),
	}
}

func mins(x float64) time.Duration { return time.Duration(x * float64(time.Minute)) }

func checkEstimate(t *testing.T, what string, e core.Estimate, from string, basis int, wall [3]float64, cost [3]float64) {
	t.Helper()
	ok := e.None == "" && e.From == from && e.Basis == basis
	for k := 0; k < 3; k++ {
		ok = ok && e.Wall[k] == mins(wall[k]) && near(e.Cost[k], cost[k])
	}
	if !ok {
		t.Fatalf("%s: %+v\nwant from %q, basis %d, wall %v minutes, cost %v", what, e, from, basis, wall, cost)
	}
}

func backend(batch int) core.EstimateItem {
	return core.EstimateItem{Model: "m", Effort: "medium", Type: "backend", Batch: batch}
}

// TestEstimatePlanByHand: packages are 20, 30 and 40 minutes (2, 3 and 4 dollars), an integration 4.5, 5 and
// 5.5 minutes (0.15, 0.20, 0.25 dollars). Batch 0 lays three packages over two lanes (two packages one after
// the other), batch 1 has one package whose type is empty (matches any).
func TestEstimatePlanByHand(t *testing.T) {
	st := estStore(t, appHistory()...)
	any := core.EstimateItem{Model: "m", Effort: "medium", Batch: 1}
	sh := core.PlanShape{Project: "example-app", Items: []core.EstimateItem{backend(0), backend(0), backend(0), any}, Batches: 2, Lanes: 2}
	got := st.EstimatePlan(sh, estAt)
	checkEstimate(t, "plan", got, core.EstimateFromProject, 7,
		[3]float64{2*20 + 4.5 + 20 + 4.5, 2*30 + 5 + 30 + 5, 2*40 + 5.5 + 40 + 5.5},
		[3]float64{4*2 + 2*0.15, 4*3 + 2*0.2, 4*4 + 2*0.25})
	if line := got.Line(); line != "estimate: 1h40m (1h9m to 2h11m), $12.40 ($8.30 to $16.50), from 7 past packages of this project" {
		t.Fatalf("line = %q", line)
	}
	// No session limit: every package of a batch at once.
	sh.Lanes = 0
	if got := st.EstimatePlan(sh, estAt); got.Wall[1] != mins(30+5+30+5) {
		t.Fatalf("no limit: wall %v", got.Wall)
	}
}

// TestEstimatePlanAllProjects: new-app has two matching packages; with example-app's five of the same model and
// type (any effort) the estimate is from all projects, and new-app having no integration, every project's
// integrations count.
func TestEstimatePlanAllProjects(t *testing.T) {
	lines := append(appHistory(), estLine("h-new", "new-app", "n",
		estPkg("1.1", "m", "high", "backend", core.PkgDone, 30, 3), estPkg("1.2", "m", "high", "backend", core.PkgDone, 30, 3)))
	st := estStore(t, lines...)
	sh := core.PlanShape{Project: "new-app", Items: []core.EstimateItem{{Model: "m", Effort: "high", Type: "backend"}}, Batches: 1}
	got := st.EstimatePlan(sh, estAt)
	// 7 packages: 10, 20, 30, 30, 30, 40, 50 minutes (quartiles 25, 30, 35; costs 2.5, 3, 3.5); other-app's 999
	// minute package matches too: 8 packages, quartiles 27.5, 30, 42.5 minutes. Integrations 4, 6, 999 minutes.
	if got.None != "" || got.From != core.EstimateFromAll || got.Basis != 8+3 {
		t.Fatalf("all projects: %+v", got)
	}
	if want := "of all projects"; got.Line()[len(got.Line())-len(want):] != want {
		t.Fatalf("line = %q", got.Line())
	}
}

func TestEstimatePlanTooFew(t *testing.T) {
	ok := core.PkgDone
	st := estStore(t, estLine("h-1", "example-app", "h1",
		estPkg("1.1", "m", "medium", "backend", ok, 10, 1), estPkg("1.2", "m", "medium", "backend", ok, 20, 2),
		estPkg("1.3", "m", "low", "backend", ok, 30, 3), estPkg("1.4", "m", "medium", "ui", ok, 30, 3)))
	sh := core.PlanShape{Project: "example-app", Items: []core.EstimateItem{backend(0)}, Batches: 1}
	got := st.EstimatePlan(sh, estAt)
	if got != (core.Estimate{None: "not enough past packages to estimate (3 found)"}) {
		t.Fatalf("too few: %+v", got)
	}
	if got := st.EstimatePlan(sh, estAt); got.Line() != "estimate: not enough past packages to estimate (3 found)" {
		t.Fatalf("line = %q", got.Line())
	}
}

func landLine(id, project string, minutes ...float64) store.HistoryLine {
	var pkgs []store.HistoryPkg
	for i, m := range minutes {
		pkgs = append(pkgs, estPkg(core.PackageID(fmt.Sprintf("pr-%d", i+1)), "", "", "", core.PkgMerged, m, m/20))
	}
	return estLine(id, project, core.LandPrefix, pkgs...)
}

// one is a plan of one backend package: 24.5, 35 and 45.5 minutes with its integration, 2.15, 3.20 and 4.25 dollars.
func one(prs int) core.PlanShape {
	return core.PlanShape{Project: "example-app", Items: []core.EstimateItem{backend(0)}, Batches: 1, Lanes: 2, PRs: prs}
}

// TestEstimateFlowLongestLane: example-app has two past lands only, so a land is 15, 20 and 40 minutes and costs
// nothing. Lane 0 runs two plans one after the other, lane 1 one: the longer lane is the flow's wall time.
func TestEstimateFlowLongestLane(t *testing.T) {
	st := estStore(t, append(appHistory(), landLine("land-1", "example-app", 5, 6))...)
	per, total := st.EstimateFlow([]core.PlanShape{one(1), one(1), one(1)}, [][]int{{0, 1}, {2}}, estAt)
	for i, e := range per {
		checkEstimate(t, fmt.Sprintf("plan %d", i), e, core.EstimateFromProject, 7,
			[3]float64{24.5 + 15, 35 + 20, 45.5 + 40}, [3]float64{2.15, 3.2, 4.25})
	}
	checkEstimate(t, "flow", total, core.EstimateFromProject, 7,
		[3]float64{2 * 39.5, 2 * 55, 2 * 85.5}, [3]float64{3 * 2.15, 3 * 3.2, 3 * 4.25})
}

// TestEstimateFlowLandsBound: example-app's lands of 10, 20 and 30 minutes (0.50 to 1.50 dollars) make a land
// 15, 20 and 25 minutes, 0.75, 1 and 1.25 dollars. Two lanes of one plan each, three pull requests a plan:
// the six lands one at a time take longer than either lane.
func TestEstimateFlowLandsBound(t *testing.T) {
	st := estStore(t, append(appHistory(), landLine("land-1", "example-app", 10, 20, 30), landLine("land-2", "other-app", 999, 999, 999))...)
	per, total := st.EstimateFlow([]core.PlanShape{one(3), one(3)}, [][]int{{0}, {1}}, estAt)
	checkEstimate(t, "plan", per[0], core.EstimateFromProject, 7,
		[3]float64{24.5 + 45, 35 + 60, 45.5 + 75}, [3]float64{2.15 + 2.25, 3.2 + 3, 4.25 + 3.75})
	checkEstimate(t, "flow", total, core.EstimateFromProject, 7,
		[3]float64{90, 120, 150}, [3]float64{2 * 4.4, 2 * 6.2, 2 * 8})
}

// TestEstimateFlowNone: a plan with no numbers leaves the flow with none; the other plan keeps its estimate.
func TestEstimateFlowNone(t *testing.T) {
	st := estStore(t, appHistory()...)
	rare := core.PlanShape{Project: "example-app", Items: []core.EstimateItem{{Model: "rare"}}, Batches: 1}
	per, total := st.EstimateFlow([]core.PlanShape{one(1), rare}, [][]int{{0}, {1}}, estAt)
	want := "not enough past packages to estimate (0 found)"
	if per[0].None != "" || per[1].None != want || total != (core.Estimate{None: want}) {
		t.Fatalf("flow with a plan without numbers: %+v, %+v", per, total)
	}
}
