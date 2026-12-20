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
)

// writeHistory writes lines as history.jsonl of home.
func writeHistory(t *testing.T, home string, lines ...store.HistoryLine) {
	t.Helper()
	var buf []byte
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(append(buf, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(home, "history.jsonl"), buf, 0o644); err != nil {
		t.Fatal(err)
	}
}

// pastPkg is an ended package of a history line.
func pastPkg(id core.PackageID, model, effort, class, verdict string, minutes, c float64, ended time.Time) store.HistoryPkg {
	return store.HistoryPkg{ID: id, Batch: 1, Model: model, Effort: effort, Class: class, Verdict: verdict,
		Duration: time.Duration(minutes * float64(time.Minute)), Usage: core.Usage{CostUSD: c}, Ended: ended, Sessions: 1}
}

func pastLine(id, project, prefix string, started time.Time, pkgs ...store.HistoryPkg) store.HistoryLine {
	return store.HistoryLine{RunSummary: core.RunSummary{ID: id, Project: project, Prefix: prefix, Kind: core.RunKind(prefix),
		Status: core.RunFinished, Started: started, Ended: started.Add(3 * time.Hour)}, Packages: pkgs}
}

// forecastHistory is the history the forecast tests rest on, before handT0:
//
//	example-app, 20 days before: bare (model m, medium) packages of 10, 20, 30 and 40 minutes costing 1 to 4
//	dollars, one stack (m2, high) package of 60 minutes and 10 dollars, integrations of 4 and 6 minutes
//	costing 0.10 and 0.30 dollars. Left out: a failed package, a package 100 days old, one that ended 50
//	minutes after handT0 (after the active forecast, before the end), a land run's, and other-app's two packages.
func forecastHistory(t *testing.T, home string) {
	d20 := handT0.Add(-20 * 24 * time.Hour)
	end := d20.Add(time.Hour)
	ok := core.PkgDone
	writeHistory(t, home,
		pastLine("h-old", "example-app", "o", handT0.Add(-100*24*time.Hour),
			pastPkg("1.1", "m", "medium", "bare", ok, 999, 99, handT0.Add(-100*24*time.Hour))),
		pastLine("h-1", "example-app", "h1", d20,
			pastPkg("1.1", "m", "medium", "bare", ok, 10, 1, end), pastPkg("1.2", "m", "medium", "bare", ok, 20, 2, end),
			pastPkg("1.3", "m", "medium", "bare", ok, 30, 3, end), pastPkg("1.4", "m", "medium", "bare", ok, 40, 4, end),
			pastPkg("1.5", "m2", "high", "stack", ok, 60, 10, end),
			pastPkg("1.6", "m", "medium", "bare", core.PkgFailed, 999, 99, end),
			pastPkg("batch-1", "m", "medium", "", ok, 4, 0.1, end), pastPkg("batch-2", "m", "medium", "", ok, 6, 0.3, end)),
		pastLine("h-land", "example-app", core.LandPrefix, d20, pastPkg("pr-1", "m", "medium", "bare", core.PkgMerged, 999, 99, end)),
		pastLine("h-other", "other-app", "x", d20,
			pastPkg("1.1", "m", "medium", "bare", ok, 999, 99, end), pastPkg("1.2", "m", "medium", "bare", ok, 999, 99, end)),
		pastLine("h-later", "example-app", "l", handT0.Add(-time.Hour),
			pastPkg("1.1", "m", "medium", "bare", ok, 999, 99, handT0.Add(50*time.Minute))),
	)
}

func checkForecast(t *testing.T, what string, f core.Forecast, at time.Time, basis, remaining int, mid, low, high float64,
	cost, costLow, costHigh float64) {
	t.Helper()
	m := func(x float64) time.Time { return at.Add(time.Duration(x * float64(time.Minute))) }
	if f.Basis != basis || f.Reason != "" || f.Remaining != remaining || !f.Finish.Equal(m(mid)) || !f.FinishLow.Equal(m(low)) ||
		!f.FinishHigh.Equal(m(high)) || !near(f.Cost, cost) || !near(f.CostLow, costLow) || !near(f.CostHigh, costHigh) {
		t.Fatalf("%s: %+v\nwant basis %d, %d left, finish +%v (+%v to +%v) minutes, $%v ($%v to $%v)", what, f, basis, remaining,
			mid, low, high, cost, costLow, costHigh)
	}
}

// TestForecastByHand: a run of example-app over two lanes: batch 1 holds 1.1 and 1.3 (bare, m, medium) and
// 1.2 (stack, m2, high), batch 2 holds 2.1 (stack). By hand, with quartiles interpolated at q*(n-1):
//
//	bare, m, medium (4 alike: 10 20 30 40 min, $1 2 3 4): 17.5 / 25 / 32.5 min, $1.75 / 2.50 / 3.25
//	stack has 1 alike: the whole project (10 20 30 40 60 min, $1 2 3 4 10): 20 / 30 / 40 min, $2 / 3 / 4
//	integrations (4 6 min, $0.10 0.30): 4.5 / 5 / 5.5 min, $0.15 / 0.20 / 0.25
//	basis: 5 packages and 2 integrations.
func TestForecastByHand(t *testing.T) {
	t.Parallel()
	st, clk, home := openHand(t)
	forecastHistory(t, home)
	q := st.Query()
	h := newHand(t, st, clk, "example-app", "fc", handT0)
	b1 := []core.PackageID{"1.1", "1.2", "1.3"}
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "fc", Max: 2,
		Batches: [][]core.PackageID{b1, {"2.1"}}})
	h.at(0, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: b1})
	start := func(m float64, id core.PackageID, model, effort, class string) {
		h.at(m, core.EvPkgQueued, 1, id, core.PkgQueuedData{Class: class})
		h.at(m, core.EvPkgAdmitted, 1, id, core.PkgAdmittedData{})
		h.at(m, core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", Model: model, Effort: effort})
	}
	end := func(m float64, batch int, id core.PackageID, c float64) {
		h.at(m, core.EvSessionExited, batch, id, core.SessionExitedData{DurationMS: 60000, Usage: core.Usage{CostUSD: c}})
		h.at(m, core.EvPkgFinalized, batch, id, core.PkgFinalizedData{Verdict: core.VerdictDone})
	}
	start(0, "1.1", "m", "medium", "bare")
	start(0, "1.2", "m2", "high", "stack")
	end(25, 1, "1.1", 2)
	start(35, "1.3", "m", "medium", "bare")

	// At 40 minutes: 1.1 done ($2 spent); 1.2 ran 40 minutes, longer than every quartile: a minute each;
	// 1.3 ran 5: 12.5 / 20 / 27.5 left. Batch 1 over two lanes: 20 (12.5, 27.5) + its integration;
	// batch 2: 2.1, of no class yet: the whole project, 30 (20, 40) + its integration.
	now := h.min(40)
	clk.Set(now)
	f, err := q.Forecast(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	checkForecast(t, "active", f, now, 7, 5, 20+5+30+5, 12.5+4.5+20+4.5, 27.5+5.5+40+5.5,
		2+3+2.5+0.2+3+0.2, 2+2+1.75+0.15+2+0.15, 2+4+3.25+0.25+4+0.25)

	end(45, 1, "1.2", 3)
	end(60, 1, "1.3", 2.5)
	h.at(61, core.EvSessionStarted, 1, "batch-1", core.SessionStartedData{Kind: "integration"})
	h.at(66, core.EvSessionExited, 1, "batch-1", core.SessionExitedData{DurationMS: 300000})
	h.at(66, core.EvIntegrationFinished, 1, "batch-1", core.IntegrationFinishedData{OK: true})
	h.at(66, core.EvBatchStarted, 2, "", core.BatchStartedData{Packages: []core.PackageID{"2.1"}})
	h.at(66, core.EvPkgQueued, 2, "2.1", core.PkgQueuedData{Class: "stack"})
	h.at(66, core.EvSessionStarted, 2, "2.1", core.SessionStartedData{Kind: "package", Model: "m2", Effort: "high"})
	end(96, 2, "2.1", 3)
	h.at(97, core.EvSessionStarted, 2, "batch-2", core.SessionStartedData{Kind: "integration"})
	h.at(100, core.EvSessionExited, 2, "batch-2", core.SessionExitedData{DurationMS: 180000})
	h.at(100, core.EvIntegrationFinished, 2, "batch-2", core.IntegrationFinishedData{OK: true})
	h.at(101, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})

	// Ended: the forecast as at its start, from nothing that ended after it (h-later is left out). Batch 1:
	// 30, 25, 25 over two lanes is 50 (35, 65) + 5; batch 2: 30 (20, 40) + 5.
	clk.Set(h.min(500))
	f, err = q.Forecast(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	checkForecast(t, "ended", f, handT0, 7, 6, 50+5+30+5, 35+4.5+20+4.5, 65+5.5+40+5.5,
		2.5+3+2.5+0.2+3+0.2, 1.75+2+1.75+0.15+2+0.15, 3.25+4+3.25+0.25+4+0.25)
	// The run's history line keeps it, and each package's part.
	b, err := os.ReadFile(filepath.Join(home, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var l store.HistoryLine
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &l); err != nil || l.ID != h.r.ID() {
		t.Fatalf("%v %s", err, l.ID)
	}
	if l.Forecast != f {
		t.Fatalf("kept %+v, want %+v", l.Forecast, f)
	}
	want := map[core.PackageID][2]float64{"1.1": {2.5, 25}, "1.2": {3, 30}, "1.3": {2.5, 25}, "2.1": {3, 30}, "batch-1": {0.2, 5}, "batch-2": {0.2, 5}}
	for _, p := range l.Packages {
		w := want[p.ID]
		if !near(p.ForecastCost, w[0]) || p.ForecastDuration != time.Duration(w[1]*float64(time.Minute)) {
			t.Errorf("%s: forecast $%v %v, want $%v %v minutes", p.ID, p.ForecastCost, p.ForecastDuration, w[0], w[1])
		}
	}
}

func TestForecastWithTooLittle(t *testing.T) {
	t.Parallel()
	st, clk, home := openHand(t)
	forecastHistory(t, home)
	h := newHand(t, st, clk, "other-app", "few", handT0)
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "other-app", Prefix: "few", Max: 2, Batches: [][]core.PackageID{{"1.1"}}})
	f, err := st.Query().Forecast(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	if f.Basis != 0 || f.Remaining != 2 || !f.Finish.IsZero() || f.Cost != 0 ||
		!strings.Contains(f.Reason, "only 2 packages of other-app ended in the 90 days before") {
		t.Fatalf("%+v", f)
	}
	h2 := newHand(t, st, clk, "new-app", "none", handT0)
	h2.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "new-app", Prefix: "none", Batches: [][]core.PackageID{{"1.1"}}})
	if f, err := st.Query().Forecast(h2.r.ID()); err != nil || f.Basis != 0 || !strings.Contains(f.Reason, "no package of new-app") {
		t.Fatalf("%v %+v", err, f)
	}
	if _, err := st.Query().Forecast("no-such-run"); err == nil {
		t.Fatal("an unknown run has a forecast")
	}
}
