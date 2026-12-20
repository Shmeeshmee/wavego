package web

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestRunPageOfHeldRun: a run stopped by a hold shows "on hold before 1.1 (batch 2)" as its reason, its second
// batch and package "held", and no failed badge on them (v2.3 SPEC §3).
func TestRunPageOfHeldRun(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.newRun(t, "h2",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Project: storetest.ProjectA, Repo: storetest.RepoA, Plan: "docs/h2",
			Prefix: "h2", Feature: "feat/h2", PR: core.PRPlan, Max: 2, Batches: [][]core.PackageID{{"0.1"}, {"1.1", "1.2"}}}),
		ev(core.EvBatchStarted, 2, "", core.BatchStartedData{Packages: []core.PackageID{"1.2"}, BaseHead: "bbbb",
			Held: []core.PackageID{"1.1"}}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "on hold: 1.1 of batch 2"}))

	var p RunPage
	f.api(t, "/api/runs/"+r.ID(), &p)
	if p.Run.Status != core.RunStopped || p.Run.Reason != "on hold before 1.1 (batch 2)" || len(p.Batches) != 2 {
		t.Fatalf("run: %+v, %d batches", p.Run, len(p.Batches))
	}
	b := p.Batches[1]
	if b.Status != core.BatchHeld || len(b.Packages) == 0 || b.Packages[0].ID != "1.1" || b.Packages[0].Status != core.PkgHeld {
		t.Fatalf("batch 2: %+v", b)
	}
	body := f.page(t, "/runs/"+r.ID(), "on hold before 1.1 (batch 2)", `Batch 2 <span class="badge badge-waiting">held</span>`)
	if strings.Contains(body, `badge-failed">held`) {
		t.Fatal("a held state shows as failed")
	}
}
