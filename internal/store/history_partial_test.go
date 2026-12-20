package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestHistoryKeepsPartialUsage: the partial flag of session.exited travels to the package's usage in the
// history (v2.1 SPEC §4); a package whose sessions all gave a result is not partial.
func TestHistoryKeepsPartialUsage(t *testing.T) {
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
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		emit(core.EvSessionStarted, id, core.SessionStartedData{Kind: "package", Model: storetest.Model, SessionID: "s-" + string(id)})
	}
	emit(core.EvSessionExited, "1.1", core.SessionExitedData{DurationMS: 1000, Turns: 5, Usage: core.Usage{Input: 100, CostUSD: 1}})
	emit(core.EvPkgFinalized, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111"})
	emit(core.EvSessionExited, "1.2", core.SessionExitedData{Signal: "killed", DurationMS: 1000, Turns: 3,
		Usage: core.Usage{Input: 30, CostUSD: 0.25, Partial: true}})
	emit(core.EvPkgFinalized, "1.2", core.PkgFinalizedData{Verdict: core.VerdictFailed, Stage: core.StageSession, Reason: "killed"})
	emit(core.EvRunFinished, "", core.RunFinishedData{Status: core.RunStopped, Reason: "1.2 failed"})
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
	got := map[core.PackageID]core.Usage{}
	for _, p := range l.Packages {
		got[p.ID] = p.Usage
	}
	if u := got["1.2"]; !u.Partial || u.CostUSD != 0.25 {
		t.Fatalf("1.2 usage = %+v, want partial $0.25", u)
	}
	if u := got["1.1"]; u.Partial || u.CostUSD != 1 {
		t.Fatalf("1.1 usage = %+v, want $1.00, not partial", u)
	}
	if !strings.Contains(string(b), `"partial":true`) {
		t.Fatalf("history.jsonl has no partial flag:\n%s", b)
	}
}

// TestOlderHistoryLineIsNotPartial: a line written before v2.1 has no partial flag and reads as not partial.
func TestOlderHistoryLineIsNotPartial(t *testing.T) {
	old := `{"run":{"ID":"old-1"},"packages":[{"ID":"1.1","Batch":1,"Usage":{"input":10,"output":5,"cache_read":0,` +
		`"cache_write":0,"cost_usd":0.5,"by_model":{"claude-opus-5-5":{"input":10,"output":5,"cache_read":0,"cache_write":0,"cost_usd":0.5}}}}]}`
	var l store.HistoryLine
	if err := json.Unmarshal([]byte(old), &l); err != nil {
		t.Fatal(err)
	}
	if len(l.Packages) != 1 || l.Packages[0].Usage.Partial || l.Packages[0].Usage.CostUSD != 0.5 ||
		l.Packages[0].Usage.ByModel["claude-opus-5-5"].Partial {
		t.Fatalf("packages = %+v, want one, not partial", l.Packages)
	}
}
