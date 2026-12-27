package storetest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// JoinsCost is what the sessions of SeedJoins cost: up to the stop, and with the resume that finishes the run.
const (
	JoinsCostStopped  = 7.75
	JoinsCostFinished = 13.25
)

// SeedJoins writes a graph run with two join sessions into the store at home and returns its run id (v2.33):
//
//	1.1, 1.2, 1.3 wait on nothing; 2.1 on 1.1 and 1.2; 2.2 on 2.1; 3.1 on 1.3 and 2.2.
//	1.1 is merged in code. 1.2 conflicts: join 1 merges it. 2.1 breaks the merge check: join 2 fails, and the
//	run stops with 2.1 and 1.3 done and not merged, 2.2 and 3.1 not started.
//
// With finish the run is resumed: 2.1 and 1.3 are merged in code, 2.2 and 3.1 run, and a finishing session ends it.
func SeedJoins(t testing.TB, home string, finish bool) string {
	t.Helper()
	clk := core.NewFakeClock(Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Repo: RepoA, PlanDir: "docs/g1", Prefix: "g1", Feature: "feat/g1"})
	if err != nil {
		t.Fatal(err)
	}
	at := func(min int, typ string, pkg core.PackageID, data any) {
		clk.Set(Start.Add(time.Duration(min) * time.Minute))
		e := core.NewEvent(typ, data)
		if e.Pkg = pkg; pkg != "" || typ == core.EvBatchStarted || typ == core.EvBatchFinished {
			e.Batch = 1
		}
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	report := func(dir, text string) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(id core.PackageID) string { return "c0ffee" + strings.ReplaceAll(string(id), ".", "") + "00" }
	session := func(from, to int, pkg core.PackageID, kind string, cost float64) {
		at(from, core.EvSessionStarted, pkg, core.SessionStartedData{Kind: kind, Model: Model, Effort: "medium", SessionID: "s-" + string(pkg), Capped: true})
		at(to, core.EvSessionExited, pkg, core.SessionExitedData{DurationMS: int64(to-from) * 60000, Turns: 5, Usage: usage(1000, 100, cost, Model)})
	}
	pkg := func(from, to int, id core.PackageID, cost float64) {
		at(from, core.EvPkgQueued, id, core.PkgQueuedData{})
		at(from, core.EvPkgAdmitted, id, core.PkgAdmittedData{})
		session(from, to, id, "package", cost)
		at(to, core.EvPkgFinalized, id, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: commit(id)})
		report(filepath.Join(r.Dir(), "packages", string(id)), "PACKAGE: "+string(id)+"\nSTATUS: done\n")
	}
	merged := func(min int, id core.PackageID, head, by string) {
		at(min, core.EvPkgMerged, id, core.PkgMergedData{Commit: commit(id), Head: head, By: by})
	}
	ids := []core.PackageID{"1.1", "1.2", "1.3", "2.1", "2.2", "3.1"}
	started := core.RunStartedData{ID: r.ID(), Project: ProjectA, Repo: RepoA, Plan: "docs/g1", Prefix: "g1", Feature: "feat/g1",
		PR: core.PRPlan, Max: 3, Batches: [][]core.PackageID{ids}, Graph: map[core.PackageID][]core.PackageID{
			"1.1": nil, "1.2": nil, "1.3": nil, "2.1": {"1.1", "1.2"}, "2.2": {"2.1"}, "3.1": {"1.3", "2.2"}}}
	at(0, core.EvRunStarted, "", started)
	at(0, core.EvBatchStarted, "", core.BatchStartedData{Packages: ids, BaseHead: "0000"})
	pkg(0, 10, "1.1", 1)
	merged(11, "1.1", "aaaa1111", core.MergedByCode)
	pkg(11, 15, "1.2", 2)
	at(15, core.EvJoinStarted, "join-1", core.JoinStartedData{K: 1, Packages: []core.PackageID{"1.2"}, Why: core.JoinConflict, PreHead: "aaaa1111"})
	session(15, 20, "join-1", "join", 0.5)
	merged(20, "1.2", "bbbb2222", "join-1")
	at(20, core.EvJoinFinished, "join-1", core.JoinFinishedData{K: 1, OK: true, Head: "bbbb2222"})
	report(core.JoinDir(r.Dir(), 1), "JOIN 1\nSTATUS: done\n")
	pkg(20, 30, "2.1", 3)
	at(30, core.EvJoinStarted, "join-2", core.JoinStartedData{K: 2, Packages: []core.PackageID{"2.1"}, Why: core.JoinCheck, PreHead: "bbbb2222"})
	session(30, 36, "join-2", "join", 0.25)
	report(core.JoinDir(r.Dir(), 2), "JOIN 2\nSTATUS: stopped\nSTOPPED FOR: which of the two names is right\n")
	at(36, core.EvJoinFinished, "join-2", core.JoinFinishedData{K: 2, Reason: "the merge check still fails"})
	pkg(36, 40, "1.3", 1)
	at(41, core.EvBatchFinished, "", core.BatchFinishedData{})
	at(41, core.EvRunFinished, "", core.RunFinishedData{Status: core.RunStopped, Reason: "join 2 failed: the merge check still fails"})
	if !finish {
		return r.ID()
	}
	at(60, core.EvRunStarted, "", started)
	at(60, core.EvBatchStarted, "", core.BatchStartedData{Packages: ids, BaseHead: "0000"})
	merged(61, "2.1", "cccc3333", core.MergedByCode)
	merged(61, "1.3", "cccc3333", core.MergedByCode)
	pkg(61, 70, "2.2", 2)
	merged(71, "2.2", "dddd4444", core.MergedByCode)
	pkg(71, 80, "3.1", 3)
	merged(81, "3.1", "eeee5555", core.MergedByCode)
	at(81, core.EvIntegrationStarted, "batch-1", core.IntegrationStartedData{PreHead: "eeee5555"})
	session(81, 85, "batch-1", "integration", 0.5)
	at(85, core.EvIntegrationFinished, "batch-1", core.IntegrationFinishedData{OK: true, Head: "ffff6666"})
	report(filepath.Join(r.Dir(), "batches", "1"), "BATCH 1\nSTATUS: done\n")
	at(85, core.EvBatchFinished, "", core.BatchFinishedData{OK: true})
	at(86, core.EvRunFinished, "", core.RunFinishedData{Status: core.RunFinished})
	return r.ID()
}
