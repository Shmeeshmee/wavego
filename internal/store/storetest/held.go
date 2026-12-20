package storetest

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The facts of SeedHeld's run (v2.3).
const (
	HeldPrefix = "h1"  // the plan prefix of SeedHeld's run
	HeldPkg    = "1.1" // the held package, first of batch 2
	HeldBatch  = 2     // the batch the hold stopped
)

// SeedHeld writes a run of RepoA created at at and stopped by a hold, as the scheduler leaves one, and returns
// its id: batch 1 = 0.1, done and integrated; batch 2 = 1.1 (held) and 1.2, started with 1.1 in its held list,
// then run.finished stopped "on hold" before any package of batch 2 ran.
func SeedHeld(t testing.TB, home string, at time.Time) string {
	t.Helper()
	clk := core.NewFakeClock(at)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatalf("storetest.SeedHeld: %v", err)
	}
	defer st.Close()
	plan := "docs/" + HeldPrefix
	r, err := st.CreateRun(core.RunMeta{Repo: RepoA, PlanDir: plan, Prefix: HeldPrefix, Feature: "feat/" + HeldPrefix})
	if err != nil {
		t.Fatalf("storetest.SeedHeld: %v", err)
	}
	s := &seeder{t: t, clk: clk, r: r}
	batches := [][]core.PackageID{{"0.1"}, {HeldPkg, "1.2"}}
	s.emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: ProjectA, Repo: RepoA, Plan: plan,
		Prefix: HeldPrefix, Feature: "feat/" + HeldPrefix, PR: core.PRPlan, Max: 3, Argv: []string{"wavego", "run"},
		Batches: batches})
	s.emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: batches[0], BaseHead: "0000"})
	s.pkg(1, "0.1", 0, []string{"Edit"}, []bool{true}, usage(1000, 200, 1.0, Model), 2<<30)
	s.integrate(1)
	s.emit(core.EvBatchStarted, HeldBatch, "", core.BatchStartedData{Packages: []core.PackageID{"1.2"}, BaseHead: "bbbb",
		Held: []core.PackageID{HeldPkg}})
	// No batch.finished for the held batch: the scheduler emits none (internal/sched/loop.go), so it folds as held.
	s.emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped,
		Reason: "on hold: 1.1 of batch 2; take hold off in RUN.tsv and resume, or run with --unhold"})
	return r.ID()
}

// The facts of SeedWaiting's run (v2.3).
const WaitingPrefix = "w1" // the plan prefix of SeedWaiting's run

// SeedWaiting writes a run of RepoB created at at that waits for run after (wavego run --after), as the
// scheduler leaves one: run.json and one run.waiting event, no run.started. It returns its id.
func SeedWaiting(t testing.TB, home string, at time.Time, after string) string {
	t.Helper()
	clk := core.NewFakeClock(at)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatalf("storetest.SeedWaiting: %v", err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Repo: RepoB, PlanDir: "docs/" + WaitingPrefix, Prefix: WaitingPrefix,
		Feature: "feat/" + WaitingPrefix})
	if err != nil {
		t.Fatalf("storetest.SeedWaiting: %v", err)
	}
	s := &seeder{t: t, clk: clk, r: r}
	s.emit(core.EvRunWaiting, 0, "", core.RunWaitingData{After: after, Branch: "feat/" + WaitingPrefix})
	return r.ID()
}
