package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestHistoryInlinedUse: the inlined lists of a package's last pkg.finalized travel to its history line; a
// package finalized without them has none.
func TestHistoryInlinedUse(t *testing.T) {
	home := t.TempDir()
	clk := core.NewFakeClock(storetest.Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/demo", Prefix: "demo", Feature: "feat/demo"})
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
	emit(core.EvRunStarted, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Plan: "docs/demo", Prefix: "demo", Feature: "feat/demo", Max: 2, Batches: [][]core.PackageID{{"1.1", "1.2"}}})
	emit(core.EvBatchStarted, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}, BaseHead: "0000"})
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		emit(core.EvPkgQueued, id, core.PkgQueuedData{Lease: "l-" + string(id), Estimate: 1, Inlined: []string{"a.go", "b.go", "c.go"}})
		emit(core.EvSessionStarted, id, core.SessionStartedData{Kind: "package", Model: storetest.Model, SessionID: "s-" + string(id)})
		emit(core.EvSessionExited, id, core.SessionExitedData{DurationMS: 1000, Turns: 3, Usage: core.Usage{Input: 10, CostUSD: 0.1}})
	}
	// 1.1 asked first (an earlier count), then ended done with the final one.
	emit(core.EvPkgFinalized, "1.1", core.PkgFinalizedData{Verdict: core.VerdictLeft, InlinedUnused: []string{"a.go", "b.go", "c.go"}})
	emit(core.EvPkgFinalized, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111",
		InlinedUsed: []string{"a.go"}, InlinedUnused: []string{"b.go", "c.go"}})
	emit(core.EvPkgFinalized, "1.2", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "2222"})
	emit(core.EvRunFinished, "", core.RunFinishedData{Status: core.RunFinished})
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var l store.HistoryLine
	for _, s := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if err := json.Unmarshal([]byte(s), &l); err != nil {
			t.Fatal(err)
		}
		if l.ID == r.ID() {
			break
		}
	}
	got := map[core.PackageID]store.HistoryPkg{}
	for _, p := range l.Packages {
		got[p.ID] = p
	}
	if p := got["1.1"]; !slices.Equal(p.InlinedUsed, []string{"a.go"}) || !slices.Equal(p.InlinedUnused, []string{"b.go", "c.go"}) {
		t.Fatalf("1.1: used %q unused %q, want [a.go] and [b.go c.go]", p.InlinedUsed, p.InlinedUnused)
	}
	if p := got["1.2"]; p.InlinedUsed != nil || p.InlinedUnused != nil {
		t.Fatalf("1.2: used %q unused %q, want none", p.InlinedUsed, p.InlinedUnused)
	}
}
