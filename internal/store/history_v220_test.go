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

// TestHistoryV220Fields: the turn budget of pkg.queued and pkg.wrapup travel to the package's history line;
// a package without them has none, and the new fields round-trip through a line.
func TestHistoryV220Fields(t *testing.T) {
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
		if typ == core.EvRunStarted || typ == core.EvRunFinished {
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
	emit(core.EvPkgQueued, "1.1", core.PkgQueuedData{Lease: "l-1", Estimate: 1, TurnBudget: 40, TurnBudgetSource: "estimate"})
	emit(core.EvPkgQueued, "1.2", core.PkgQueuedData{Lease: "l-2", Estimate: 1})
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		emit(core.EvSessionStarted, id, core.SessionStartedData{Kind: "package", Model: storetest.Model, SessionID: "s-" + string(id)})
	}
	emit(core.EvPkgWrapUp, "1.1", core.PkgWrapUpData{Turns: 61, Budget: 40})
	emit(core.EvSessionExited, "1.1", core.SessionExitedData{DurationMS: 1000, Turns: 63, Usage: core.Usage{Input: 100, CostUSD: 1}})
	emit(core.EvPkgFinalized, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111"})
	emit(core.EvSessionExited, "1.2", core.SessionExitedData{DurationMS: 1000, Turns: 3, Usage: core.Usage{Input: 30, CostUSD: 0.25}})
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
	if p := got["1.1"]; p.TurnBudget != 40 || !p.WrappedUp || p.Turns != 63 {
		t.Fatalf("1.1: budget %d wrapped up %v turns %d, want 40 true 63", p.TurnBudget, p.WrappedUp, p.Turns)
	}
	if p := got["1.2"]; p.TurnBudget != 0 || p.WrappedUp {
		t.Fatalf("1.2: budget %d wrapped up %v, want none", p.TurnBudget, p.WrappedUp)
	}

	in := store.HistoryLine{Packages: []store.HistoryPkg{{ID: "1.1", TurnBudget: 40, WrappedUp: true,
		InlinedUsed: []string{"a.go"}, InlinedUnused: []string{"b.go", "c.go"}}}}
	in.ID = "r-1"
	enc, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out store.HistoryLine
	if err := json.Unmarshal(enc, &out); err != nil {
		t.Fatal(err)
	}
	if p := out.Packages[0]; p.TurnBudget != 40 || !p.WrappedUp || !slices.Equal(p.InlinedUsed, []string{"a.go"}) ||
		!slices.Equal(p.InlinedUnused, []string{"b.go", "c.go"}) {
		t.Fatalf("round trip: %+v from %s", p, enc)
	}
}

// TestOlderHistoryLineHasNoBudget: a line written before v2.20 still reads, with no budget, no wrap-up and no
// inlined lists; a package without them writes none of the new keys.
func TestOlderHistoryLineHasNoBudget(t *testing.T) {
	old := `{"run":{"ID":"old-1"},"packages":[{"ID":"1.1","Batch":1,"Turns":12,"Type":"feature","BriefBytes":900,` +
		`"Usage":{"input":10,"output":5,"cache_read":0,"cache_write":0,"cost_usd":0.5}}]}`
	var l store.HistoryLine
	if err := json.Unmarshal([]byte(old), &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Packages) != 1 {
		t.Fatalf("packages = %+v", l.Packages)
	}
	if p := l.Packages[0]; p.Turns != 12 || p.Type != "feature" || p.BriefBytes != 900 || p.TurnBudget != 0 || p.WrappedUp ||
		p.InlinedUsed != nil || p.InlinedUnused != nil {
		t.Fatalf("old line: %+v", p)
	}
	enc, _ := json.Marshal(l)
	for _, k := range []string{"TurnBudget", "WrappedUp", "InlinedUsed", "InlinedUnused"} {
		if strings.Contains(string(enc), k) {
			t.Errorf("%s written for a package without it: %s", k, enc)
		}
	}
}
