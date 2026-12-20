package store_test

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// handTotals sums the seed's runs as a runs table's total row does (v2.4 SPEC §2).
func handTotals(ws []storetest.WideRun, keep func(storetest.WideRun) bool) core.Totals {
	var t core.Totals
	for _, r := range ws {
		if !keep(r) {
			continue
		}
		t.Rows++
		end := r.Ended
		if end.IsZero() {
			end = wideNow
		}
		t.Wall += end.Sub(r.Started)
		if r.Kind == core.RunKindPlan && r.PRMerged {
			t.MergedPRs++
		}
		for _, p := range r.Packages {
			t.Cost += p.Cost
			t.Tokens.Input += p.Tokens // compared by Total
			t.Session += p.Duration
			t.PeakMax = max(t.PeakMax, p.Peak)
			t.EstimateSum += p.Estimate
			if p.Integration {
				continue
			}
			switch p.Verdict {
			case core.PkgDone, core.PkgMerged:
				t.Done++
			case core.PkgFailed, core.PkgLeft, core.PkgInterrupted:
				t.NotDone++
			case core.PkgHeld:
				t.Held++
			case core.PkgPending, core.PkgQueued, core.PkgRunning, core.PkgWaiting:
				t.Waiting++
			}
		}
	}
	return t
}

func sameTotals(t *testing.T, name string, got, want core.Totals) {
	t.Helper()
	if math.Abs(got.Cost-want.Cost) > 1e-6 || got.Tokens.Total() != want.Tokens.Total() {
		t.Errorf("%s: cost %v tokens %d, want %v and %d", name, got.Cost, got.Tokens.Total(), want.Cost, want.Tokens.Total())
	}
	got.Cost, want.Cost, got.Tokens, want.Tokens = 0, 0, core.Usage{}, core.Usage{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
	}
}

// TestRunsPageTotalsOverEveryRow: the totals of RunsPage sum every run the filter selects, not the page's,
// whatever the page and the sort.
func TestRunsPageTotalsOverEveryRow(t *testing.T) {
	st, ws, _ := openWide(t)
	q := st.Query()
	from := storetest.WideStart.Add(30 * 24 * time.Hour)
	cases := []struct {
		name string
		f    core.RunFilter
		keep func(storetest.WideRun) bool
	}{
		{"project alpha (the land run and the merged pull request)", core.RunFilter{Projects: []string{storetest.ProjectA}},
			func(r storetest.WideRun) bool { return r.Project == storetest.ProjectA }},
		{"started after a month (the running run)", core.RunFilter{From: from},
			func(r storetest.WideRun) bool { return !r.Started.Before(from) }},
	}
	for _, c := range cases {
		want := handTotals(ws, c.keep)
		want.EstimateSum = 0 // not a total of a runs table
		if want.Rows < 8 {
			t.Fatalf("%s: the case selects %d runs; it should span pages", c.name, want.Rows)
		}
		for _, pg := range []struct {
			sort       string
			page, size int
		}{{"", 1, 5}, {"-cost", 2, 5}, {"packages", 100, 5}} {
			rows, tot, err := q.RunsPage(c.f, pg.sort, pg.page, pg.size)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) > pg.size {
				t.Fatalf("%s: %d rows on a page of %d", c.name, len(rows), pg.size)
			}
			sameTotals(t, fmt.Sprintf("%s, page %d by %q", c.name, pg.page, pg.sort), tot, want)
		}
	}
	// The seed's cases have what they should: a merged pull request, a running run, failures.
	if a := handTotals(ws, cases[0].keep); a.MergedPRs != 1 || a.NotDone == 0 {
		t.Fatalf("alpha %+v", a)
	}
	if b := handTotals(ws, cases[1].keep); b.Waiting != 2 {
		t.Fatalf("after a month %+v", b)
	}
}

// emitEv writes one event of a run, failing the test on an error.
func emitEv(t *testing.T, r core.Run, typ string, batch int, pkg core.PackageID, data any) {
	t.Helper()
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	if err := r.Emit(e); err != nil {
		t.Fatal(err)
	}
}

// seedPartial writes a stopped run of three packages: 1.1 done ($1.00, partial, peak 3 GiB), 1.2 failed
// ($0.50, partial, peak 1 GiB), 1.3 done ($0.25, peak 2 GiB); each measured against an estimate of 4 GiB.
func seedPartial(t *testing.T, home string, clk *core.FakeClock) string {
	t.Helper()
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ids := []core.PackageID{"1.1", "1.2", "1.3"}
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/pp", Prefix: "pp", Feature: "feat/pp"})
	if err != nil {
		t.Fatal(err)
	}
	emitEv(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Plan: "docs/pp", Prefix: "pp", Feature: "feat/pp", Max: 3, Batches: [][]core.PackageID{ids}})
	emitEv(t, r, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: ids, BaseHead: "0000"})
	for i, p := range []struct {
		cost    float64
		partial bool
		peak    int64
		verdict string
	}{{1, true, 3 << 30, core.PkgDone}, {0.5, true, 1 << 30, core.PkgFailed}, {0.25, false, 2 << 30, core.PkgDone}} {
		id := ids[i]
		emitEv(t, r, core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", Model: storetest.Model})
		clk.Advance(10 * time.Minute)
		emitEv(t, r, core.EvSessionExited, 1, id, core.SessionExitedData{DurationMS: (10 * time.Minute).Milliseconds(),
			Usage: core.Usage{Input: 1000, Output: 100, CostUSD: p.cost, Partial: p.partial}})
		emitEv(t, r, core.EvMemPeak, 1, id, core.MemPeakData{CgroupBytes: p.peak, Estimate: 4 << 30})
		emitEv(t, r, core.EvPkgFinalized, 1, id, core.PkgFinalizedData{Verdict: p.verdict})
	}
	emitEv(t, r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped})
	return r.ID()
}

// TestRunTotals: the totals of one run's packages: done, not done and held counted apart, the highest peak
// (not the sum), the partial costs counted; from the run's folder and, once gc removed it, from its line.
func TestRunTotals(t *testing.T) {
	home := t.TempDir()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	clk := core.NewFakeClock(at)
	partial := seedPartial(t, home, clk)
	held := storetest.SeedHeld(t, home, at.Add(time.Hour))
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(at.Add(2 * time.Hour)), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	q := st.Query()

	want := core.Totals{Rows: 3, Cost: 1.75, Partial: 2, Tokens: core.Usage{Input: 3000, Output: 300}, Wall: 30 * time.Minute,
		Session: 30 * time.Minute, Done: 2, NotDone: 1, PeakMax: 3 << 30, EstimateSum: 12 << 30}
	got, err := q.RunTotals(partial)
	if err != nil {
		t.Fatal(err)
	}
	sameTotals(t, "the run with partial costs", got, want)

	got, err = q.RunTotals(held)
	if err != nil {
		t.Fatal(err)
	}
	if got.Done != 1 || got.Held != 1 || got.NotDone != 0 || got.Waiting != 1 || got.Cost < 1 || got.Partial != 0 {
		t.Fatalf("the held run: %+v", got)
	}

	// Once the folder is gone, the line of history.jsonl answers the same.
	m, _ := filepath.Glob(filepath.Join(home, "projects", "*", "runs", partial))
	if len(m) != 1 {
		t.Fatalf("folder of %s: %v", partial, m)
	}
	if err := os.RemoveAll(m[0]); err != nil {
		t.Fatal(err)
	}
	got, err = q.RunTotals(partial)
	if err != nil {
		t.Fatal(err)
	}
	sameTotals(t, "the run from its history line", got, want)
	if _, err := q.RunTotals("no-such-run"); err == nil {
		t.Fatal("an unknown run has totals")
	}
}

// TestRunTotalsOfAWideRun: a run of three packages, the last one failed: the peak is the highest, not the sum.
func TestRunTotalsOfAWideRun(t *testing.T) {
	st, ws, _ := openWide(t)
	r := ws[17] // stopped: ran out of memory on its last package (1.3)
	got, err := st.Query().RunTotals(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := handTotals(ws, func(w storetest.WideRun) bool { return w.ID == r.ID })
	want.Rows = len(r.Packages)
	if want.Done != 2 || want.NotDone != 1 || want.PeakMax != 3<<30+17<<20 {
		t.Fatalf("the seed's run 17: %+v", want)
	}
	sameTotals(t, "run 17", got, want)
}

// TestActiveTotals: the totals of the runs active now: the running run only, neither the ended runs nor a
// waiting one; the memory in use is the estimate of the package running.
func TestActiveTotals(t *testing.T) {
	st, ws, home := openWide(t)
	run := ws[storetest.WideRuns-1]
	storetest.SeedWaiting(t, home, wideNow.Add(-time.Hour), run.ID)
	got, err := st.Query().ActiveTotals()
	if err != nil {
		t.Fatal(err)
	}
	done := run.Packages[0]
	want := core.Totals{Rows: 1, Cost: done.Cost, Tokens: core.Usage{Input: done.Tokens}, Wall: wideNow.Sub(run.Started),
		Session: done.Duration, Done: 1, Waiting: 2, PeakMax: done.Peak, EstimateSum: 4 << 30}
	sameTotals(t, "active", got, want)

	// No run active: zero totals.
	empty, err := store.OpenWith(t.TempDir(), store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	if got, err := empty.Query().ActiveTotals(); err != nil || !reflect.DeepEqual(got, core.Totals{}) {
		t.Fatalf("empty store: %+v %v", got, err)
	}
}

// TestTotalsYearIsFast: on a year of history (two thousand runs, folders gone) a runs page with its totals,
// a run's totals and the active totals answer under 300 ms.
func TestTotalsYearIsFast(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	start := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	var buf []byte
	var cost float64
	for i := 0; i < 2000; i++ {
		at := start.Add(time.Duration(i) * 4 * time.Hour)
		l := store.HistoryLine{RunSummary: core.RunSummary{ID: fmt.Sprintf("r%05d", i), Project: "example-app",
			Prefix: "p" + strconv.Itoa(i%50), Kind: core.RunKindPlan, Status: core.RunFinished, Started: at,
			Ended: at.Add(3 * time.Hour), Packages: 4, Done: 4}}
		for j := 0; j < 4; j++ {
			u := core.Usage{Input: 1000, Output: 100, CacheRead: 10000, CostUSD: 0.5, Partial: j == 0 && i%10 == 0,
				ByModel: map[string]core.Usage{storetest.Model: {Input: 1000, Output: 100, CacheRead: 10000, CostUSD: 0.5}}}
			l.Usage = l.Usage.Add(u)
			l.Packages = append(l.Packages, store.HistoryPkg{ID: core.PackageID("1." + strconv.Itoa(j+1)), Batch: 1,
				Model: storetest.Model, Verdict: core.PkgDone, Usage: u, Duration: 30 * time.Minute, Peak: 1 << 30,
				Estimate: 2 << 30, Ended: at.Add(time.Duration(j+1) * 40 * time.Minute)})
		}
		cost += l.Usage.CostUSD
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(append(buf, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(home, "history.jsonl"), buf, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(start.Add(2000 * 4 * time.Hour)), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	q := st.Query()
	best := time.Hour
	var tot core.Totals
	for try := 0; try < 3; try++ {
		t0 := time.Now()
		if _, tot, err = q.RunsPage(core.RunFilter{}, "-cost", 3, 25); err != nil {
			t.Fatal(err)
		}
		if _, err := q.RunTotals("r01000"); err != nil {
			t.Fatal(err)
		}
		if _, err := q.ActiveTotals(); err != nil {
			t.Fatal(err)
		}
		best = min(best, time.Since(t0))
	}
	if tot.Rows != 2000 || math.Abs(tot.Cost-cost) > 1e-6 || tot.Partial != 200 || tot.Done != 8000 ||
		tot.Wall != 2000*3*time.Hour || tot.Session != 8000*30*time.Minute {
		t.Fatalf("totals of a year %+v", tot)
	}
	if best > 300*time.Millisecond {
		t.Fatalf("a year of history took %v to answer", best)
	}
	t.Logf("a year of history (2000 runs) answers the totals in %v", best)
}
