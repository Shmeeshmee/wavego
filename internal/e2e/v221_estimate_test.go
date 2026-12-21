package e2e

// The end-to-end tests of v2.21 (an estimate of a plan's and a flow's wall time and cost from the history),
// with the real binary over a seeded history.jsonl: `wavego run --dry-run` prints the estimate line, wave_plan
// put answers the estimate object, and a flow's dry run of two plans answers each plan's estimate and the
// flow's, through wave_flow and `wavego flow create --dry-run` (SPEC E1, E2).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// estProject is the project the store names the harness's repository by: its folder's name.
const estProject = "repo"

// seedEstimateHistory writes the store's history.jsonl: one past plan run of the harness's project with five
// finished packages of 10, 20, 30, 40 and 50 minutes costing 1 to 5 dollars (quartiles 20, 30, 40 minutes and
// 2, 3, 4 dollars) and two integrations of 4 and 6 minutes costing 0.10 and 0.30 dollars (quartiles 4.5, 5,
// 5.5 minutes and 0.15, 0.20, 0.25 dollars); left out of every estimate: a failed package and another
// project's package. Everything ended two days ago, inside the history window of the estimate.
func seedEstimateHistory(t *testing.T, h *Harness) {
	t.Helper()
	ended := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	pkg := func(id core.PackageID, verdict string, minutes, cost float64) store.HistoryPkg {
		return store.HistoryPkg{ID: id, Batch: 1, Verdict: verdict, Duration: time.Duration(minutes * float64(time.Minute)),
			Usage: core.Usage{CostUSD: cost}, Ended: ended, Sessions: 1}
	}
	line := func(id, project string, pkgs ...store.HistoryPkg) store.HistoryLine {
		return store.HistoryLine{RunSummary: core.RunSummary{ID: id, Project: project, Prefix: "past", Kind: core.RunKindPlan,
			Status: core.RunFinished, Started: ended.Add(-3 * time.Hour), Ended: ended}, Packages: pkgs}
	}
	lines := []store.HistoryLine{
		line("past-1", estProject,
			pkg("1.1", core.PkgDone, 10, 1), pkg("1.2", core.PkgDone, 20, 2), pkg("1.3", core.PkgDone, 30, 3),
			pkg("1.4", core.PkgDone, 40, 4), pkg("1.5", core.PkgDone, 50, 5), pkg("1.6", core.PkgFailed, 999, 99),
			pkg("batch-1", core.PkgDone, 4, 0.1), pkg("batch-2", core.PkgDone, 6, 0.3)),
		line("past-other", "other-project", pkg("1.1", core.PkgDone, 999, 99)),
	}
	var buf []byte
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(append(buf, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(h.Home, "history.jsonl"), buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

// The estimate of the harness's plan (two batches: 1.1 and 1.2 side by side under max_sessions 4, then 2.1;
// an integration after each): wall 2×(20+4.5), 2×(30+5), 2×(40+5.5) minutes; cost 3 packages and 2
// integrations; basis 5 packages and 2 integrations.
const harnessPlanLine = "estimate: 1h10m (49m to 1h31m), $9.40 ($6.30 to $12.50), from 7 past packages of this project"

var harnessPlanEstimate = mcp.FlowEstimate{Wall: []string{"49m", "1h10m", "1h31m"}, Cost: []float64{6.3, 9.4, 12.5},
	Basis: 7, From: core.EstimateFromProject}

// TestE2EV221DryRunEstimate: with the seeded history, `wavego run <plan> --dry-run` prints the plan's estimate
// line and starts nothing (SPEC E2).
func TestE2EV221DryRunEstimate(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	seedEstimateHistory(t, h)
	dry := mustRun(t, h, 0, "run", Plan, "--all", "--dry-run")
	if !strings.Contains(dry, "\n"+harnessPlanLine+"\n") {
		t.Errorf("the dry run does not print %q on a line of its own:\n%s", harnessPlanLine, dry)
	}
	if len(runDirs(h)) != 0 {
		t.Errorf("the dry run started a run")
	}
}

// TestE2EV221PlanPutEstimate: wave_plan put of the harness's plan answers its estimate object; in a store with
// no history it answers why it has none (SPEC E2).
func TestE2EV221PlanPutEstimate(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	mustRun(t, h, 0, "allow")
	mcpc := startMCP(t, h)
	put := func() *mcp.FlowEstimate {
		t.Helper()
		out := mcpc.tool("wave_plan", map[string]any{"action": "put", "repo": h.Repo, "name": storedName, "files": storedPlanFiles()})
		var res struct {
			Stored   bool              `json:"stored"`
			Estimate *mcp.FlowEstimate `json:"estimate"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil || !res.Stored {
			t.Fatalf("wave_plan put answered %s (%v), want the plan stored", out, err)
		}
		if res.Estimate == nil {
			t.Fatalf("wave_plan put answered no estimate: %s", out)
		}
		return res.Estimate
	}

	if got := put(); got.None != "not enough past packages to estimate (0 found)" || len(got.Wall) != 0 {
		t.Errorf("with no history, wave_plan put's estimate is %+v, want none with 0 found", got)
	}

	seedEstimateHistory(t, h)
	if got := put(); !reflect.DeepEqual(*got, harnessPlanEstimate) {
		t.Errorf("wave_plan put's estimate is %+v, want %+v", *got, harnessPlanEstimate)
	} else if got.Line() != harnessPlanLine {
		t.Errorf("its line is %q, want %q", got.Line(), harnessPlanLine)
	}
}

// TestE2EV221FlowDryRunEstimate: a flow dry run of two stored plans of one package each, both opening one pull
// request (pr: plan) and writing the same file, so they are one lane. Each plan is a package (20, 30, 40
// minutes), an integration (4.5, 5, 5.5) and a land of the default 15, 20, 40 minutes, the project having no
// past lands: 39.5, 55, 85.5 minutes, costing 2.15, 3.20, 4.25 dollars (lands cost nothing then). The flow is
// the one lane, both plans one after the other; costs add up; its basis counts each past package once.
// wave_flow's dry run answers these, and `wavego flow create --dry-run` prints them as lines (SPEC E1, E2).
func TestE2EV221FlowDryRunEstimate(t *testing.T) {
	fullSet(t)
	t.Parallel()
	alpha := flowPlan{name: "alpha", prefix: "ea", title: "Plan alpha", pkg: "3.1", file: "shared/e.txt"}
	beta := flowPlan{name: "beta", prefix: "eb", title: "Plan beta", pkg: "3.2", file: "shared/e.txt"}
	h, _ := flowHarness(t, nil)
	for _, p := range []flowPlan{alpha, beta} {
		files := p.files()
		files["RUN.tsv"] = strings.Replace(files["RUN.tsv"], "# stack: no\n", "# stack: no\n# pr: plan\n", 1)
		putStored(t, h, p.name, files)
	}
	seedEstimateHistory(t, h)

	perPlan := mcp.FlowEstimate{Wall: []string{"40m", "55m", "1h26m"}, Cost: []float64{2.15, 3.2, 4.25}, Basis: 7,
		From: core.EstimateFromProject}
	total := mcp.FlowEstimate{Wall: []string{"1h19m", "1h50m", "2h51m"}, Cost: []float64{4.3, 6.4, 8.5}, Basis: 7,
		From: core.EstimateFromProject}

	mustRun(t, h, 0, "allow")
	mcpc := startMCP(t, h)
	out := mcpc.tool("wave_flow", map[string]any{"action": "create", "repo": h.Repo, "plans": []string{alpha.name, beta.name},
		"dry_run": true})
	var res mcp.FlowCreateOut
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("wave_flow create answered %s: %v", out, err)
	}
	if !res.DryRun || len(res.Lanes) != 1 || len(res.Plans) != 2 {
		t.Fatalf("wave_flow create dry run: %s; want a dry run of alpha and beta in one lane", out)
	}
	for _, p := range res.Plans {
		if p.Estimate == nil || !reflect.DeepEqual(*p.Estimate, perPlan) {
			t.Errorf("plan %s's estimate is %+v, want %+v", p.Plan, p.Estimate, perPlan)
		}
	}
	if res.Estimate == nil || !reflect.DeepEqual(*res.Estimate, total) {
		t.Errorf("the flow's estimate is %+v, want %+v", res.Estimate, total)
	}

	dry := mustRun(t, h, 0, "flow", "create", alpha.name, beta.name, "--dry-run")
	for _, want := range []string{
		"  alpha: " + perPlan.Line() + "\n",
		"  beta: " + perPlan.Line() + "\n",
		"  the flow: estimate: 1h50m (1h19m to 2h51m), $6.40 ($4.30 to $8.50), from 7 past packages of this project\n",
	} {
		if !strings.Contains(dry, want) {
			t.Errorf("flow create --dry-run does not print %q:\n%s", want, dry)
		}
	}
	if perPlan.Line() != "estimate: 55m (40m to 1h26m), $3.20 ($2.15 to $4.25), from 7 past packages of this project" {
		t.Errorf("a plan's line is %q", perPlan.Line())
	}
}
