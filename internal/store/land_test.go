package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// seedLand seeds the four runs of storetest.Seed and a land run after them that merges run 0's pull request.
func seedLand(t *testing.T) (home string, ids []string, land string) {
	t.Helper()
	home = t.TempDir()
	ids = storetest.Seed(t, home)
	land = storetest.SeedLand(t, home, storetest.Start.Add(9*24*time.Hour+time.Hour))
	return home, ids, land
}

func openSeeded(t *testing.T, home string) *store.Store {
	t.Helper()
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(storetest.Start.Add(10 * 24 * time.Hour)), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func summaryOf(t *testing.T, st *store.Store, id string) core.RunSummary {
	t.Helper()
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("run %s is not listed", id)
	return core.RunSummary{}
}

func TestLandRunKindAndCounts(t *testing.T) {
	t.Parallel()
	home, ids, land := seedLand(t)
	st := openSeeded(t, home)
	l := summaryOf(t, st, land)
	if l.Kind != core.RunKindLand || l.Prefix != core.LandPrefix || l.Status != core.RunFinished {
		t.Fatalf("land summary: %+v", l)
	}
	if l.Packages != 3 || l.Done != 1 || l.Failed != 0 {
		t.Fatalf("land counts: %d packages, %d done, %d failed", l.Packages, l.Done, l.Failed)
	}
	if want := storetest.LandCost1 + 2*storetest.LandCost2; l.Usage.CostUSD != want {
		t.Fatalf("land cost %v, want %v", l.Usage.CostUSD, want)
	}
	for _, id := range ids {
		if k := summaryOf(t, st, id).Kind; k != core.RunKindPlan {
			t.Fatalf("run %s kind %q", id, k)
		}
	}
}

func TestLandMergeMarksThePlanRun(t *testing.T) {
	t.Parallel()
	home, ids, land := seedLand(t)

	// The land.merged itself wrote run 0's history line again, merged, before the land run finished.
	var marked bool
	for _, l := range historyLines(t, home) {
		if l.ID == ids[0] && l.Outcome.PRMerged {
			marked = true
		}
	}
	if !marked {
		t.Fatal("history.jsonl has no merged line of run 0 after land.merged")
	}

	st := openSeeded(t, home)
	check := func(when string) {
		t.Helper()
		if !summaryOf(t, st, ids[0]).Outcome.PRMerged {
			t.Fatalf("%s: run 0's pull request is not merged", when)
		}
		for _, id := range ids[1:] {
			if summaryOf(t, st, id).Outcome.PRMerged {
				t.Fatalf("%s: run %s marked merged", when, id)
			}
		}
		if summaryOf(t, st, land).Outcome.PRMerged {
			t.Fatalf("%s: the land run itself marked merged", when)
		}
	}
	check("after the land")
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	check("after a reindex")

	// Without any history the land run's events still say it: a reindex from the folders alone keeps the mark.
	if err := os.Remove(filepath.Join(home, "history.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	check("after a reindex from the folders alone")

	// Once the land run's folder is gone, its history line (pr-1 merged) keeps the mark through a reindex.
	r, err := st.OpenRun(land)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(r.Dir()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	check("after the land run's folder went")
}

func TestLandMergeOnlyInItsRepository(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clk := core.NewFakeClock(storetest.Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	// A plan run of another repository whose pull request has the same number.
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoB, PlanDir: "docs/b9", Prefix: "b9", Feature: "feat/b9"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Project: storetest.ProjectB, Repo: storetest.RepoB,
			Plan: "docs/b9", Prefix: "b9", Feature: "feat/b9", Batches: [][]core.PackageID{{"1.1"}}}),
		core.NewEvent(core.EvPROpened, core.PROpenedData{URL: "https://github.com/seed/beta/pull/1"}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished}),
	} {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	storetest.SeedLand(t, home, storetest.Start.Add(time.Hour))
	if summaryOf(t, st, r.ID()).Outcome.PRMerged {
		t.Fatal("a land of RepoA marked a pull request of RepoB merged")
	}
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	if summaryOf(t, st, r.ID()).Outcome.PRMerged {
		t.Fatal("after a reindex: a land of RepoA marked a pull request of RepoB merged")
	}
}

func TestOldHistoryLineGetsAKind(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	line := `{"run":{"ID":"old-20261101-090000","Project":"alpha","Repo":"/seed/alpha","Prefix":"old","Status":"finished",` +
		`"Started":"2026-11-01T09:00:00Z","Ended":"2026-11-01T10:00:00Z"}}` + "\n"
	if err := os.WriteFile(filepath.Join(home, "history.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	st := openSeeded(t, home)
	if k := summaryOf(t, st, "old-20261101-090000").Kind; k != core.RunKindPlan {
		t.Fatalf("kind %q", k)
	}
	if !strings.Contains(line, `"Prefix":"old"`) {
		t.Fatal("bad fixture")
	}
}
