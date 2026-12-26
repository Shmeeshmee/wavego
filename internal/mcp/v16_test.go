package mcp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// forecastStore is a store whose query answers Forecast with a fixed forecast or error.
type forecastStore struct {
	core.Store
	f   core.Forecast
	err error
}

func (s forecastStore) Query() core.Query { return forecastQuery{s.Store.Query(), s} }

type forecastQuery struct {
	core.Query
	s forecastStore
}

func (q forecastQuery) Forecast(string) (core.Forecast, error) { return q.s.f, q.s.err }

var finish = time.Date(2026, 12, 5, 18, 30, 0, 0, time.UTC)

// withForecast is setup with the store's Forecast answering f and err.
func withForecast(t *testing.T, f core.Forecast, err error) *env {
	return setupWith(t, 0, func(d *Deps) { d.Store = forecastStore{Store: d.Store, f: f, err: err} })
}

func evAt(typ string, batch int, pkg core.PackageID, data any) core.Event {
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	return e
}

// fourBatches creates a run of the allowed beta repository with batch 1 integrated, batch 2's integration
// failed, batch 3 integrating and batch 4 not started. ended adds a run.finished.
func (e *env) fourBatches(ended bool) string {
	e.t.Helper()
	r, err := e.st.CreateRun(core.RunMeta{Project: storetest.ProjectB, Repo: storetest.RepoB, PlanDir: "docs/f4",
		Prefix: "f4", Feature: "feat/f4"})
	if err != nil {
		e.t.Fatal(err)
	}
	evs := []core.Event{evAt(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectB,
		Repo: storetest.RepoB, Plan: "docs/f4", Prefix: "f4", Feature: "feat/f4", Max: 2,
		Batches: [][]core.PackageID{{"1.1"}, {"2.1"}, {"3.1"}, {"4.1"}}})}
	for n := 1; n <= 3; n++ {
		id := core.PackageID(string(rune('0'+n)) + ".1")
		evs = append(evs, evAt(core.EvBatchStarted, n, "", core.BatchStartedData{Packages: []core.PackageID{id}}),
			evAt(core.EvPkgFinalized, n, id, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "abc"}),
			evAt(core.EvIntegrationStarted, n, "", core.IntegrationStartedData{PreHead: "0000"}),
			evAt(core.EvSessionStarted, n, core.IntegrationPkg(n), core.SessionStartedData{Kind: "integration"}))
		switch n {
		case 1:
			evs = append(evs, evAt(core.EvIntegrationFinished, n, "", core.IntegrationFinishedData{OK: true, Head: "1111"}),
				evAt(core.EvBatchFinished, n, "", core.BatchFinishedData{OK: true}))
		case 2:
			evs = append(evs, evAt(core.EvIntegrationFinished, n, "", core.IntegrationFinishedData{Stage: "check", Reason: "go test"}),
				evAt(core.EvBatchFinished, n, "", core.BatchFinishedData{}))
		}
	}
	if ended {
		evs = append(evs, evAt(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "stopped"}))
	}
	for _, ev := range evs {
		if err := r.Emit(ev); err != nil {
			e.t.Fatal(err)
		}
	}
	return r.ID()
}

type statusJSON struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	ForecastReason string `json:"forecast_reason"`
	Forecast       *struct {
		Finish, FinishLow, FinishHigh string
		Cost, CostLow, CostHigh       float64
		Basis                         int
	} `json:"forecast"`
	Batches []struct {
		N           int    `json:"n"`
		Integration string `json:"integration"`
	} `json:"batches"`
}

func (e *env) statusOf(id string) (statusJSON, string) {
	e.t.Helper()
	out, isErr := e.call(ToolStatus, map[string]any{"run": id})
	if isErr {
		e.t.Fatalf("status: %s", out)
	}
	var s statusJSON
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		e.t.Fatalf("%v: %s", err, out)
	}
	return s, out
}

func TestStatusIntegrationAndForecast(t *testing.T) {
	f := core.Forecast{Basis: 14, Remaining: 3, Finish: finish, FinishLow: finish.Add(-time.Hour),
		FinishHigh: finish.Add(2 * time.Hour), Cost: 12.345, CostLow: 9.1, CostHigh: 17.999}
	e := withForecast(t, f, nil)
	s, out := e.statusOf(e.fourBatches(false))
	want := []string{"done", "failed", "running", "pending"}
	if len(s.Batches) != 4 {
		t.Fatalf("batches: %s", out)
	}
	for i, b := range s.Batches {
		if b.Integration != want[i] {
			t.Errorf("batch %d integration %q, want %q", b.N, b.Integration, want[i])
		}
	}
	for _, w := range []string{`"finish":"2026-12-05T18:30:00Z"`, `"finish_low":"2026-12-05T17:30:00Z"`,
		`"finish_high":"2026-12-05T20:30:00Z"`, `"cost":12.35`, `"cost_low":9.1`, `"cost_high":18`, `"basis":14`} {
		if !strings.Contains(out, w) {
			t.Errorf("status lacks %s: %s", w, out)
		}
	}
	if strings.Contains(out, "forecast_reason") {
		t.Errorf("forecast and its reason both: %s", out)
	}

	// An ended run has neither; its interrupted integration is pending.
	s, out = e.statusOf(e.fourBatches(true))
	if strings.Contains(out, "forecast") {
		t.Errorf("an ended run has a forecast: %s", out)
	}
	if s.Batches[2].Integration != "pending" || s.Batches[1].Integration != "failed" {
		t.Errorf("ended run's integrations: %s", out)
	}
}

func TestStatusForecastReason(t *testing.T) {
	e := withForecast(t, core.Forecast{Reason: "no finished run of this project yet"}, nil)
	s, out := e.statusOf(e.fourBatches(false))
	if s.Forecast != nil || s.ForecastReason != "no finished run of this project yet" {
		t.Fatalf("status: %s", out)
	}
	e = withForecast(t, core.Forecast{}, errors.New("history unreadable"))
	s, out = e.statusOf(e.fourBatches(false))
	if s.Forecast != nil || !strings.Contains(s.ForecastReason, "history unreadable") {
		t.Fatalf("status: %s", out)
	}
	// Every active run in the list also carries it.
	out, _ = e.call(ToolStatus, map[string]any{})
	if !strings.Contains(out, `"forecast_reason"`) || !strings.Contains(out, `"integration":"pending"`) {
		t.Fatalf("list: %s", out)
	}
}

func TestQueueEstimatesCarryClass(t *testing.T) {
	e := setup(t, 0)
	e.queue.estimates = []core.EstimateRow{
		{Project: storetest.ProjectB, Kind: core.KindPackage, Class: core.ClassBare, Estimate: 2 << 30, Source: core.EstimateLearned},
		{Project: storetest.ProjectB, Kind: core.KindIntegration, Estimate: 4 << 30, Source: core.EstimateDefault},
	}
	out, isErr := e.call(ToolQueue, nil)
	if isErr {
		t.Fatal(out)
	}
	var q struct {
		Estimates []struct{ Kind, Class string } `json:"estimates"`
	}
	if err := json.Unmarshal([]byte(out), &q); err != nil || len(q.Estimates) != 2 {
		t.Fatalf("%v: %s", err, out)
	}
	if q.Estimates[0].Class != "bare" || q.Estimates[1].Class != "stack" {
		t.Fatalf("classes: %s", out)
	}
}

func TestReportSummaryFullAndCut(t *testing.T) {
	e := setup(t, 0)
	id := e.ids[2] // beta, finished
	r, err := e.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(r.PkgDir("1.1"), "report.md"),
		[]byte("PACKAGE: 1.1\nSTATUS: done\nQUESTIONS FOR A PERSON: keep the old flag?\n"), 0o644)
	whole := "# Run report\n" + strings.Repeat("x", ReportLimit+500) + "\nTHE-END\n"
	os.WriteFile(filepath.Join(r.Dir(), "RUN-REPORT.md"), []byte(whole), 0o644)

	out, isErr := e.call(ToolReport, map[string]any{"run": id})
	if isErr {
		t.Fatal(out)
	}
	for _, w := range []string{"# Run summary: " + id, "## Outcome", "## Packages", "## Totals", "## Warnings",
		"## Questions for a person", ":1.1:1 (1.1): keep the old flag?", "## Left to do"} {
		if !strings.Contains(out, w) {
			t.Errorf("summary lacks %q:\n%s", w, out)
		}
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if last := lines[len(lines)-1]; last != "Reports: 1.1" {
		t.Errorf("summary ends with %q", last)
	}
	if strings.Contains(out, "xxxx") {
		t.Error("summary carries the whole report")
	}

	out, isErr = e.call(ToolReport, map[string]any{"run": id, "full": true})
	if isErr || !strings.HasPrefix(out, "# Run report") || strings.Contains(out, "THE-END") {
		t.Fatalf("full: %v %.200s", isErr, out)
	}
	tail := out[len(out)-400:]
	for _, w := range []string{"cut at 30000 of", "wave_report with run " + id + " and pkg", "RUN-REPORT.md",
		"`wavego report " + id + "`"} {
		if !strings.Contains(tail, w) {
			t.Errorf("a cut report does not say how to get the rest (%q): %s", w, tail)
		}
	}

	// pkg is as before.
	out, _ = e.call(ToolReport, map[string]any{"run": id, "pkg": "1.1"})
	if out != "PACKAGE: 1.1\nSTATUS: done\nQUESTIONS FOR A PERSON: keep the old flag?\n" {
		t.Fatalf("pkg: %q", out)
	}
}

func TestToolSchemasHaveFullAndReviewed(t *testing.T) {
	schema := map[string]string{}
	for _, d := range toolDefs {
		schema[d.Name] = string(d.InputSchema)
		var v map[string]any
		if err := json.Unmarshal(d.InputSchema, &v); err != nil {
			t.Fatalf("%s: %v", d.Name, err)
		}
	}
	if !strings.Contains(schema[ToolReport], `"full":{"type":"boolean"`) {
		t.Errorf("wave_report schema: %s", schema[ToolReport])
	}
	if !strings.Contains(schema[ToolLand], `"reviewed":{"type":"boolean"`) {
		t.Errorf("wave_land schema: %s", schema[ToolLand])
	}
	for _, d := range toolDefs {
		if d.Name == ToolLand && !strings.Contains(d.Description, "The owner's word to land is enough: set reviewed then") {
			t.Errorf("wave_land does not say when reviewed may be set: %s", d.Description)
		}
	}
}

func TestLandPassesReviewed(t *testing.T) {
	e := setup(t, 0)
	e.runner.On("/bin/wavego land", core.Response{Stdout: "started land-20261205-101500 in the background\n"})
	if out, isErr := e.call(ToolLand, map[string]any{"repo": e.repo, "prs": []int{7}, "reviewed": true}); isErr {
		t.Fatal(out)
	}
	if got, want := e.runner.Calls()[0].Line(), "/bin/wavego land --pr 7 --detach --reviewed"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}
	e.runner.On("/bin/wavego land", core.Response{Stdout: "#7 answer: reviewed (say-so)\n"})
	out, _ := e.call(ToolLand, map[string]any{"repo": e.repo, "dry_run": true, "reviewed": true})
	if got := e.runner.Calls()[1].Line(); got != "/bin/wavego land --dry-run --reviewed" || !strings.Contains(out, "say-so") {
		t.Fatalf("dry run ran %q: %s", got, out)
	}
	// Without it, no --reviewed.
	e.call(ToolLand, map[string]any{"repo": e.repo})
	if got := e.runner.Calls()[2].Line(); strings.Contains(got, "--reviewed") {
		t.Fatalf("reviewed without asking: %s", got)
	}
}
