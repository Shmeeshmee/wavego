package e2e

// The end-to-end tests of v2.3 (SPEC §2, §3, §4): a stored plan with a hold stops with the held wording and no
// triage, and `wavego resume <id> --unhold <pkg>` finishes it; through `wavego mcp`, wave_status finds a waiting
// run chained with --after by its id alone and wave_stop cancels it; wave_plan put of a plan whose packages run
// on the plan's own default model gives no warning.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// heldStoredFiles is the harness plan as a stored plan with 2.1 marked hold in RUN.tsv.
func heldStoredFiles(t *testing.T) map[string]string {
	t.Helper()
	files := storedPlanFiles()
	row := "2.1\t-\tPackage 2.1\t\n"
	if !strings.Contains(files["RUN.tsv"], row) {
		t.Fatalf("RUN.tsv has no row %q:\n%s", row, files["RUN.tsv"])
	}
	files["RUN.tsv"] = strings.Replace(files["RUN.tsv"], row, "2.1\t-\tPackage 2.1\thold\n", 1)
	return files
}

// TestE2EHeldStoredPlanUnhold: a stored plan whose 2.1 is on hold stops before batch 2 with "on hold before 2.1
// (batch 2)" and the release in "Left to do", starts no triage, and `wavego resume <id> --unhold 2.1` finishes
// it with a pkg.unheld by the cli (v2.3 SPEC §3).
func TestE2EHeldStoredPlanUnhold(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	putStored(t, h, storedName, heldStoredFiles(t))

	mustRun(t, h, 1, "run", storedName, "--all")
	st, _ := state(t, h)
	if st.Status != core.RunStopped {
		t.Fatalf("run %s (%s), want stopped by the hold\n%s", st.Status, st.Reason, dump(t, h))
	}
	if p := pkgState(st, "2.1"); p == nil || p.Status != core.PkgHeld {
		t.Errorf("2.1: %+v, want held", p)
	}
	if c := callsOf(h, "2.1"); len(c) != 0 {
		t.Errorf("the held package 2.1 ran %d time(s), want none", len(c))
	}
	if c := callsOf(h, "triage"); len(c) != 0 {
		t.Errorf("%d triage session(s) for a run stopped by a hold, want none", len(c))
	}
	const held = "stopped: on hold before 2.1 (batch 2)"
	sum := mustRun(t, h, 0, "report", st.ID, "--summary")
	if !strings.Contains(sum, held) {
		t.Errorf("the summary does not read %q:\n%s", held, sum)
	}
	if !strings.Contains(sum, "| 2 | integration | not started |") {
		t.Errorf("the summary does not give the held batch's integration as not started:\n%s", sum)
	}
	release := "`wavego resume " + st.ID + " --unhold 2.1`"
	if !strings.Contains(sum, release) || !strings.Contains(sum, "`unhold: [\"2.1\"]`") {
		t.Errorf("the summary's Left to do gives no release (%s, or wave_resume with unhold):\n%s", release, sum)
	}

	mustRun(t, h, 0, "resume", st.ID, "--unhold", "2.1")
	assertFinished(t, h)
	_, evs := state(t, h)
	var by []string
	for _, e := range evs {
		var d core.PkgUnheldData
		if e.Type == core.EvPkgUnheld && e.Decode(&d) == nil {
			by = append(by, string(d.Pkg)+" by "+d.By)
		}
	}
	if len(by) != 1 || by[0] != "2.1 by "+core.UnheldByCLI {
		t.Errorf("pkg.unheld events %v, want one: 2.1 by %s", by, core.UnheldByCLI)
	}
	if c := callsOf(h, "2.1"); len(c) != 1 {
		t.Errorf("2.1 ran %d time(s) after the release, want once", len(c))
	}
	if c := callsOf(h, "triage"); len(c) != 0 {
		t.Errorf("%d triage session(s), want none", len(c))
	}
}

// TestE2EWaitingRunThroughMCP: a run chained with --after waits; wave_status given its id alone finds it
// (a waiting run names no repository yet), with "waiting", "after" and "branch"; wave_status with no argument
// lists it too; wave_stop cancels it, and the run it waited for still finishes (v2.3 SPEC §2).
func TestE2EWaitingRunThroughMCP(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	addChainedPlan(h)
	mustRun(t, h, 0, "allow")
	h.Script("1.1", donePkg("1.1", Step{"sleep_ms": 4000}))
	first, _ := background(t, h, "run", Plan, "--all", "--detach")
	second, _ := background(t, h, "run", chainPlan, "--all", "--after", first, "--branch", chainBranch)
	mcp := startMCP(t, h)

	var one struct {
		ID      string           `json:"id"`
		Status  string           `json:"status"`
		After   string           `json:"after"`
		Branch  string           `json:"branch"`
		Batches []map[string]any `json:"batches"`
	}
	out := mcp.tool("wave_status", map[string]any{"run": second})
	if err := json.Unmarshal([]byte(out), &one); err != nil {
		t.Fatalf("wave_status %s answered %s: %v", second, out, err)
	}
	if one.ID != second || one.Status != core.RunWaiting || one.After != first || one.Branch != chainBranch {
		t.Errorf("wave_status %s: %+v; want status %q, after %s, branch %s", second, one, core.RunWaiting, first, chainBranch)
	}
	for _, b := range one.Batches {
		if b["status"] != "pending" && b["status"] != nil {
			t.Errorf("the waiting run has a batch started: %v", b)
		}
	}
	if all := mcp.tool("wave_status", map[string]any{}); !strings.Contains(all, second) || !strings.Contains(all, `"waiting"`) {
		t.Errorf("wave_status with no argument does not list the waiting run %s:\n%s", second, all)
	}

	out = mcp.tool("wave_stop", map[string]any{"run": second})
	if !strings.Contains(out, "cancelling") || !strings.Contains(out, first) {
		t.Errorf("wave_stop of the waiting run answered:\n%s", out)
	}
	st := core.Fold(waitRun(t, h, second, "the cancel", ended(core.EvRunCancelled, core.EvRunFinished)))
	if st.Status != core.RunCancelled {
		t.Errorf("the waiting run is %s (%s) after wave_stop, want cancelled\n%s", st.Status, st.Reason, dump(t, h))
	}
	if c := callsOf(h, "3.1"); len(c) != 0 {
		t.Errorf("the cancelled run started 3.1 %d time(s)", len(c))
	}
	if fs := core.Fold(waitRun(t, h, first, "the end", ended(core.EvRunFinished))); fs.Status != core.RunFinished {
		t.Errorf("the first run is %s (%s), want finished\n%s", fs.Status, fs.Reason, dump(t, h))
	}
}

// TestE2EPlanPutOwnModelNoWarning: wave_plan put of a plan whose model column names the plan's own default
// model (or nothing) answers with no warning; a package on another model is the one warning (v2.3 SPEC §4).
func TestE2EPlanPutOwnModelNoWarning(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	mustRun(t, h, 0, "allow")
	mcp := startMCP(t, h)

	modelled := func(m12 string) map[string]string {
		files := storedPlanFiles()
		tsv := strings.Replace(files["RUN.tsv"], "# package\ttickets\ttitle\thold\n",
			"# model: model-a\n# package\ttickets\ttitle\thold\tmodel\n", 1)
		for p, m := range map[string]string{"1.1": "model-a", "1.2": m12, "2.1": ""} {
			tsv = strings.Replace(tsv, p+"\t-\tPackage "+p+"\t\n", p+"\t-\tPackage "+p+"\t\t"+m+"\n", 1)
		}
		files["RUN.tsv"] = tsv
		return files
	}
	type putOut struct {
		Stored   bool     `json:"stored"`
		Warnings []string `json:"warnings"`
	}

	var own putOut
	out := mcp.tool("wave_plan", map[string]any{"action": "put", "repo": h.Repo, "name": storedName, "files": modelled("model-a")})
	if err := json.Unmarshal([]byte(out), &own); err != nil || !own.Stored {
		t.Fatalf("wave_plan put answered %s (%v)", out, err)
	}
	if len(own.Warnings) != 0 || strings.Contains(out, "warning") {
		t.Errorf("a plan on its own default model got warnings: %s", out)
	}

	var other putOut
	out = mcp.tool("wave_plan", map[string]any{"action": "put", "repo": h.Repo, "name": "other", "files": modelled("model-b")})
	if err := json.Unmarshal([]byte(out), &other); err != nil || !other.Stored {
		t.Fatalf("wave_plan put answered %s (%v)", out, err)
	}
	if len(other.Warnings) != 1 || !strings.Contains(other.Warnings[0], "package 1.2 runs on the model model-b, not the plan's model-a") {
		t.Errorf("a package on another model: warnings %q, want the one of 1.2", other.Warnings)
	}
}
