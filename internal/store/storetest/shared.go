package storetest

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// SeedShared writes a run whose packages share a database server into the store at home and returns its run id
// (v2.35). The shared services are cache and db, up since minute 2:
//
//	1.1 has db and cache; its database was made at minute 2 and again at minute 7, and dropped when it was done at 15.
//	1.2 has all; its create failed at minute 4 and went well at 5. 1.3 has own:db, 1.4 none.
//
// Without finish the run is running. With finish the services stop at minute 19 and the run ends at 20.
func SeedShared(t testing.TB, home string, finish bool) string {
	t.Helper()
	clk := core.NewFakeClock(Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	pkgs := []core.PackageID{"1.1", "1.2", "1.3", "1.4"}
	plan := &core.Plan{Prefix: "s1", Packages: []core.Package{
		{ID: "1.1", Title: "One", Services: []string{"db", "cache"}}, {ID: "1.2", Title: "Two", Services: []string{core.ServicesAll}},
		{ID: "1.3", Title: "Three", Services: []string{"own:db"}}, {ID: "1.4", Title: "Four", Services: []string{core.ServicesNone}}}}
	r, err := st.CreateRun(core.RunMeta{Repo: RepoA, PlanDir: "docs/s1", Prefix: "s1", Feature: "feat/s1", Plan: plan})
	if err != nil {
		t.Fatal(err)
	}
	at := func(min int, typ string, pkg core.PackageID, data any) {
		clk.Set(Start.Add(time.Duration(min) * time.Minute))
		e := core.NewEvent(typ, data)
		if e.Pkg = pkg; typ != core.EvRunStarted && typ != core.EvRunFinished && typ != core.EvShared {
			e.Batch = 1
		}
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	shared := func(min int, d core.SharedData) { at(min, core.EvShared, "", d) }
	done := func(min int, p core.PackageID) {
		at(min, core.EvSessionExited, p, core.SessionExitedData{DurationMS: int64(min) * 60000, Turns: 5, Usage: usage(1000, 100, 1, Model)})
		at(min, core.EvPkgFinalized, p, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "c0ffee"})
	}
	at(0, core.EvRunStarted, "", core.RunStartedData{ID: r.ID(), Project: ProjectA, Repo: RepoA, Plan: "docs/s1", Prefix: "s1",
		Feature: "feat/s1", PR: core.PRPlan, Max: 4, Batches: [][]core.PackageID{pkgs}})
	at(0, core.EvBatchStarted, "", core.BatchStartedData{Packages: pkgs, BaseHead: "0000"})
	for _, p := range pkgs {
		at(0, core.EvSessionStarted, p, core.SessionStartedData{Kind: "package", Model: Model, Effort: "medium", SessionID: "s-" + string(p), Capped: true})
	}
	shared(2, core.SharedData{State: core.SharedUp, Services: []string{"cache", "db"}, Project: "wavego-alpha-s1", TookMS: 1500})
	shared(2, core.SharedData{State: core.SharedCreated, Package: "1.1"})
	shared(4, core.SharedData{State: core.SharedFailed, Package: "1.2", Why: "exit status 1\nrole app does not exist"})
	shared(5, core.SharedData{State: core.SharedCreated, Package: "1.2"})
	shared(7, core.SharedData{State: core.SharedCreated, Package: "1.1"})
	done(15, "1.1")
	shared(15, core.SharedData{State: core.SharedDropped, Package: "1.1"})
	if finish {
		shared(19, core.SharedData{State: core.SharedStopped, Why: "no package needs them"})
		for _, p := range pkgs[1:] {
			done(20, p)
		}
		at(20, core.EvBatchFinished, "", core.BatchFinishedData{OK: true})
		at(20, core.EvRunFinished, "", core.RunFinishedData{Status: core.RunFinished})
	}
	return r.ID()
}
