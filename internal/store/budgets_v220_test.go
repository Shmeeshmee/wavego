package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

type budgetPkg struct {
	id            core.PackageID
	budget, turns int
	wrapUp        bool
	used, unused  []string
}

// seedBudgetRun writes one finished run of repo with the packages in batch 1.
func seedBudgetRun(t *testing.T, st *store.Store, clk *core.FakeClock, repo, project string, pkgs []budgetPkg) string {
	t.Helper()
	r, err := st.CreateRun(core.RunMeta{Repo: repo, PlanDir: "docs/demo", Prefix: "demo", Feature: "feat/demo"})
	if err != nil {
		t.Fatal(err)
	}
	emit := func(typ string, pkg core.PackageID, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = 1, pkg
		if pkg == "" {
			e.Batch = 0
		}
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Second)
	}
	var ids []core.PackageID
	for _, p := range pkgs {
		ids = append(ids, p.id)
	}
	emit(core.EvRunStarted, "", core.RunStartedData{ID: r.ID(), Project: project, Repo: repo, Plan: "docs/demo",
		Prefix: "demo", Feature: "feat/demo", Max: 2, Batches: [][]core.PackageID{ids}})
	for _, p := range pkgs {
		emit(core.EvPkgQueued, p.id, core.PkgQueuedData{Lease: "l", Estimate: 1, TurnBudget: p.budget, TurnBudgetSource: "estimate"})
		emit(core.EvSessionStarted, p.id, core.SessionStartedData{Kind: "package", Model: storetest.Model, SessionID: "s"})
		if p.wrapUp {
			emit(core.EvPkgWrapUp, p.id, core.PkgWrapUpData{Turns: p.turns, Budget: p.budget})
		}
		emit(core.EvSessionExited, p.id, core.SessionExitedData{DurationMS: 1000, Turns: p.turns, Usage: core.Usage{Input: 1, CostUSD: 0.1}})
		emit(core.EvPkgFinalized, p.id, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1",
			InlinedUsed: p.used, InlinedUnused: p.unused})
	}
	emit(core.EvRunFinished, "", core.RunFinishedData{Status: core.RunFinished})
	return r.ID()
}

type budgetsQuery interface {
	Budgets(f core.RunFilter) (store.Budgets, error)
}

// TestBudgets: the packages over their turn budget, most over first and kept to BudgetTop, the count and the
// packages with a budget; the inlined files never used per project, by unused count, with the project filter
// and the range.
func TestBudgets(t *testing.T) {
	home := t.TempDir()
	clk := core.NewFakeClock(storetest.Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var many []budgetPkg
	for i := 1; i <= store.BudgetTop+2; i++ { // 17 over their budget of 10, by 11..27 turns
		many = append(many, budgetPkg{id: core.PackageID(fmt.Sprintf("1.%d", i)), budget: 10, turns: 10 + i,
			used: []string{"a.go"}, unused: []string{"big.md"}})
	}
	many = append(many, budgetPkg{id: "2.1", budget: 10, turns: 10, used: []string{"big.md"}, unused: []string{"b.go"}},
		budgetPkg{id: "2.2", turns: 90}) // within, and with no budget
	a := seedBudgetRun(t, st, clk, storetest.RepoA, storetest.ProjectA, many)
	mid := clk.Now()
	clk.Advance(time.Hour)
	b := seedBudgetRun(t, st, clk, storetest.RepoB, storetest.ProjectB, []budgetPkg{
		{id: "1.1", budget: 4, turns: 40, wrapUp: true, unused: []string{"big.md", "c.go"}},
	})
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	q := st.Query().(budgetsQuery)

	all, err := q.Budgets(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if all.Budgeted != 19 || all.OverCount != 18 || len(all.Over) != store.BudgetTop {
		t.Fatalf("budgeted %d over %d rows %d", all.Budgeted, all.OverCount, len(all.Over))
	}
	if o := all.Over[0]; o.Run != b || o.Pkg != "1.1" || o.Turns != 40 || o.Budget != 4 || !o.WrappedUp || o.Project != storetest.ProjectB {
		t.Fatalf("first %+v", o)
	}
	if o := all.Over[1]; o.Run != a || o.Pkg != "1.17" || o.Turns != 27 || o.WrappedUp {
		t.Fatalf("second %+v", o)
	}
	want := []store.InlinedRow{
		{Project: storetest.ProjectA, File: "big.md", Inlined: 18, Unused: 17},
		{Project: storetest.ProjectA, File: "b.go", Inlined: 1, Unused: 1},
		{Project: storetest.ProjectB, File: "big.md", Inlined: 1, Unused: 1},
		{Project: storetest.ProjectB, File: "c.go", Inlined: 1, Unused: 1},
	}
	if fmt.Sprint(all.Inlined) != fmt.Sprint(want) {
		t.Fatalf("inlined %+v\nwant %+v", all.Inlined, want)
	}

	pb, err := q.Budgets(core.RunFilter{Projects: []string{storetest.ProjectB}})
	if err != nil {
		t.Fatal(err)
	}
	if pb.Budgeted != 1 || pb.OverCount != 1 || len(pb.Inlined) != 2 || pb.Inlined[0].File != "big.md" || pb.Inlined[1].File != "c.go" {
		t.Fatalf("project %s: %+v", storetest.ProjectB, pb)
	}

	early, err := q.Budgets(core.RunFilter{To: mid})
	if err != nil {
		t.Fatal(err)
	}
	if early.OverCount != 17 || len(early.Inlined) != 2 {
		t.Fatalf("before %s: over %d inlined %+v", mid, early.OverCount, early.Inlined)
	}
}
