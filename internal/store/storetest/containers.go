package storetest

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// SeedContainers writes a run whose packages use containers into the store at home and returns its run id (v2.34):
//
//	1.1 waited 2m for db and cache, had them up for 10m (idle for the last 3m, then stopped at 1.5 GiB) and is done.
//	1.2 waited 30s for the whole compose file, which is up and idle since minute 14.
//	1.3 waits for db since minute 16. 1.4 runs and uses none.
//
// Without finish the run is running. With finish 1.2 and 1.3 are done at minute 20, 1.3 without having got its
// containers, and so is the run.
func SeedContainers(t testing.TB, home string, finish bool) string {
	t.Helper()
	clk := core.NewFakeClock(Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Repo: RepoA, PlanDir: "docs/c1", Prefix: "c1", Feature: "feat/c1"})
	if err != nil {
		t.Fatal(err)
	}
	at := func(min int, typ string, pkg core.PackageID, data any) {
		clk.Set(Start.Add(time.Duration(min) * time.Minute))
		e := core.NewEvent(typ, data)
		if e.Pkg = pkg; typ != core.EvRunStarted && typ != core.EvRunFinished {
			e.Batch = 1
		}
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	pkgs := []core.PackageID{"1.1", "1.2", "1.3", "1.4"}
	at(0, core.EvRunStarted, "", core.RunStartedData{ID: r.ID(), Project: ProjectA, Repo: RepoA, Plan: "docs/c1", Prefix: "c1",
		Feature: "feat/c1", PR: core.PRPlan, Max: 4, Batches: [][]core.PackageID{pkgs}})
	at(0, core.EvBatchStarted, "", core.BatchStartedData{Packages: pkgs, BaseHead: "0000"})
	for _, p := range pkgs {
		at(0, core.EvPkgQueued, p, core.PkgQueuedData{Estimate: 1 << 30, Class: core.ClassBare})
		at(0, core.EvPkgAdmitted, p, core.PkgAdmittedData{})
		at(0, core.EvSessionStarted, p, core.SessionStartedData{Kind: "package", Model: Model, Effort: "medium", SessionID: "s-" + string(p), Capped: true})
	}
	done := func(min int, p core.PackageID) {
		at(min, core.EvSessionExited, p, core.SessionExitedData{DurationMS: int64(min) * 60000, Turns: 5, Usage: usage(1000, 100, 1, Model)})
		at(min, core.EvPkgFinalized, p, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "c0ffee"})
	}
	two := []string{"cache", "db"}
	at(1, core.EvContainers, "1.1", core.ContainersData{State: core.ContainersWaiting, Services: two, Place: 1})
	at(3, core.EvContainers, "1.1", core.ContainersData{State: core.ContainersUp, Services: two, WaitedMS: 120000})
	at(10, core.EvContainers, "1.1", core.ContainersData{State: core.ContainersIdle, Services: two})
	at(12, core.EvContainers, "1.2", core.ContainersData{State: core.ContainersUp, WaitedMS: 30000})
	at(13, core.EvContainers, "1.1", core.ContainersData{State: core.ContainersStopped, Services: two, Why: core.ContainersWhyIdle, Bytes: 3 << 29})
	at(14, core.EvContainers, "1.2", core.ContainersData{State: core.ContainersIdle})
	done(15, "1.1")
	at(16, core.EvContainers, "1.3", core.ContainersData{State: core.ContainersWaiting, Services: []string{"db"}, Place: 1})
	if finish {
		at(19, core.EvContainers, "1.2", core.ContainersData{State: core.ContainersStopped, Why: core.ContainersWhyEnded, Bytes: 2 << 30})
		for _, p := range pkgs[1:] {
			done(20, p)
		}
		at(20, core.EvBatchFinished, "", core.BatchFinishedData{OK: true})
		at(20, core.EvRunFinished, "", core.RunFinishedData{Status: core.RunFinished})
	}
	return r.ID()
}
