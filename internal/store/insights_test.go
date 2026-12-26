package store_test

import (
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// wantInsights is what the insights of the runs keep selects in [from, to) must be, from the seed's facts.
type wantIns struct {
	causes            map[string]core.CauseStat
	rework, known     float64
	reworkSessions    int
	checksFixed       int
	byProject         map[string]float64
	parallel          map[string]core.ParallelRow
	accuracy          map[string]storetest.WideRun
	cacheIn, cacheAll float64
}

// basisAt is how many ended packages of project the seed has in the 90 days before at, outside run self.
func basisAt(ws []storetest.WideRun, self, project string, at time.Time) int {
	n := 0
	for _, r := range ws {
		if r.ID == self || r.Project != project || r.Kind != core.RunKindPlan {
			continue
		}
		for _, p := range r.Packages {
			if !p.Integration && p.Verdict == core.PkgDone && !p.Ended.IsZero() && !p.Ended.Before(at.Add(-90*24*time.Hour)) && p.Ended.Before(at) {
				n++
			}
		}
	}
	return n
}

func wantInsightsOf(ws []storetest.WideRun, keep func(storetest.WideRun) bool, from, to time.Time) wantIns {
	w := wantIns{causes: map[string]core.CauseStat{}, byProject: map[string]float64{}, parallel: map[string]core.ParallelRow{},
		accuracy: map[string]storetest.WideRun{}}
	add := func(c string, n int, cost float64, d time.Duration) {
		s := w.causes[c]
		s.Cause = c
		s.Count += n
		s.Cost += cost
		s.Time += d
		w.causes[c] = s
	}
	for _, r := range ws {
		if !keep(r) {
			continue
		}
		if within(r.Started, from, to) && !r.Ended.IsZero() {
			wall := r.Ended.Sub(r.Started)
			switch {
			case r.StopBy == "budget":
				add(store.CauseBudget, 1, r.Cost(), wall)
			case r.StopBy == "stop":
				add(store.CauseStopped, 1, r.Cost(), wall)
			case r.Status == core.RunInterrupted:
				add(store.CauseInterrupted, 1, r.Cost(), wall)
			}
			if r.Kind == core.RunKindPlan {
				var sessions, queue time.Duration
				for _, p := range r.Packages {
					sessions += p.Duration
					queue += p.QueueWait
				}
				w.parallel[r.ID] = core.ParallelRow{Run: r.ID, Project: r.Project, Started: r.Started, Wall: wall, Sessions: sessions,
					QueueWait: queue, Mean: float64(sessions) / float64(wall), Max: 1} // the seed runs one session at a time
				if r.Status == core.RunFinished && basisAt(ws, r.ID, r.Project, r.Started) >= 3 {
					w.accuracy[r.ID] = r
				}
			}
		}
		for _, p := range r.Packages {
			if !within(pkgAt(r, p), from, to) {
				continue
			}
			for _, c := range p.Checks {
				if !c.OK {
					add(store.CauseCheck, 1, 0, c.Duration+c.Wait)
					if p.Verdict == core.PkgDone {
						w.checksFixed++
					}
				}
			}
			switch {
			case p.Integration && p.Verdict == core.PkgFailed:
				add(store.CauseIntegration, 1, p.Cost, p.Duration)
			case p.Stage == core.StageVerify:
				add(store.CauseVerify, 1, p.Cost, p.Duration)
			case p.Stage == core.StageTimeout:
				add(store.CauseTimeout, 1, p.Cost, p.Duration)
			case p.Stage == core.StageOOM:
				add(store.CauseOOM, 1, p.Cost, p.Duration)
			}
			if p.Pressure > 0 {
				add(store.CausePressure, p.Pressure, p.PressureCost, p.PressureTime)
			}
			if p.RateLimits > 0 {
				add(store.CauseRateLimit, p.RateLimits, 0, p.Paused)
			}
			if p.Sessions > 0 {
				w.known += p.Cost
				w.rework += p.ReworkCost
				n := p.Sessions - 1
				if p.Verdict == core.PkgFailed {
					n++
				}
				w.reworkSessions += n
				if p.ReworkCost != 0 {
					w.byProject[r.Project] += p.ReworkCost
				}
			}
		}
	}
	return w
}

func within(t, from, to time.Time) bool {
	return (from.IsZero() || !t.Before(from)) && (to.IsZero() || t.Before(to))
}

func medianF(vs []float64) float64 {
	sort.Float64s(vs)
	n := len(vs)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return vs[n/2]
	}
	return (vs[n/2-1] + vs[n/2]) / 2
}

func checkInsights(t *testing.T, name string, q core.Query, ws []storetest.WideRun, in core.Insights, w wantIns) {
	t.Helper()
	if len(in.Causes) != len(store.Causes) {
		t.Fatalf("%s: causes %+v", name, in.Causes)
	}
	for i, c := range in.Causes {
		want := w.causes[store.Causes[i]]
		if c.Cause != store.Causes[i] || c.Count != want.Count || !near(c.Cost, want.Cost) || c.Time != want.Time {
			t.Errorf("%s: cause %+v, want %+v", name, c, want)
		}
	}
	if in.ChecksFixed != w.checksFixed || (name == "all" && w.checksFixed == 0) {
		t.Errorf("%s: %d failed checks fixed, want %d", name, in.ChecksFixed, w.checksFixed)
	}
	rw := in.Rework
	if !near(rw.Cost, w.rework) || rw.Sessions != w.reworkSessions || rw.Unknown != 0 || !near(rw.Share, w.rework/w.known) ||
		len(rw.ByProject) != len(w.byProject) {
		t.Errorf("%s: rework %+v, want $%v in %d sessions of $%v, %v", name, rw, w.rework, w.reworkSessions, w.known, w.byProject)
	}
	for p, c := range w.byProject {
		if !near(rw.ByProject[p], c) {
			t.Errorf("%s: rework of %s $%v, want $%v", name, p, rw.ByProject[p], c)
		}
	}
	if len(in.Parallel) != len(w.parallel) {
		t.Fatalf("%s: %d parallel rows, want %d", name, len(in.Parallel), len(w.parallel))
	}
	var speedup float64
	for i, r := range in.Parallel {
		want := w.parallel[r.Run]
		if r.Run != want.Run || r.Wall != want.Wall || r.Sessions != want.Sessions || r.QueueWait != want.QueueWait ||
			r.Max != want.Max || !near(r.Mean, want.Mean) || !r.Started.Equal(want.Started) {
			t.Errorf("%s: parallel %+v, want %+v", name, r, want)
		}
		if i > 0 && r.Started.After(in.Parallel[i-1].Started) {
			t.Errorf("%s: parallel rows not newest first", name)
		}
		speedup += want.Mean
	}
	if len(in.Parallel) > 0 && !near(in.SpeedupMean, speedup/float64(len(in.Parallel))) {
		t.Errorf("%s: speed-up %v", name, in.SpeedupMean)
	}
	if len(in.Accuracy) != len(w.accuracy) {
		t.Fatalf("%s: %d accuracy rows, want %d", name, len(in.Accuracy), len(w.accuracy))
	}
	var costErrs, durErrs []float64
	for i, a := range in.Accuracy {
		r, ok := w.accuracy[a.Run]
		if !ok {
			t.Fatalf("%s: accuracy row of %s", name, a.Run)
		}
		f, err := q.Forecast(a.Run)
		if err != nil {
			t.Fatal(err)
		}
		var est, peak int64
		for _, p := range r.Packages {
			est, peak = max(est, p.Estimate), max(peak, p.Peak)
		}
		if a.Project != r.Project || !near(a.Cost, r.Cost()) || a.Duration != r.Ended.Sub(r.Started) || a.Basis != f.Basis ||
			a.Basis < 3 || !near(a.ForecastCost, f.Cost) || a.ForecastDuration != f.Finish.Sub(r.Started) || a.Estimate != est ||
			a.Peak != peak {
			t.Errorf("%s: accuracy %+v; forecast %+v", name, a, f)
		}
		if i > 0 && a.Started.After(in.Accuracy[i-1].Started) {
			t.Errorf("%s: accuracy rows not newest first", name)
		}
		costErrs = append(costErrs, math.Abs(a.ForecastCost-a.Cost)/a.Cost*100)
		durErrs = append(durErrs, math.Abs(float64(a.ForecastDuration-a.Duration))/float64(a.Duration)*100)
	}
	if !near(in.CostErrMedian, medianF(costErrs)) || !near(in.DurationErrMedian, medianF(durErrs)) {
		t.Errorf("%s: median errors %v %v, want %v %v", name, in.CostErrMedian, in.DurationErrMedian, medianF(costErrs), medianF(durErrs))
	}
}

func TestInsightsOfTheSeed(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	q := st.Query()
	all := func(storetest.WideRun) bool { return true }
	in, err := q.Insights(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	w := wantInsightsOf(ws, all, time.Time{}, wideNow)
	for _, c := range store.Causes { // every cause happens in the seed
		if w.causes[c].Count == 0 {
			t.Fatalf("the seed has no %s", c)
		}
	}
	if len(w.accuracy) == 0 || w.rework == 0 || len(w.byProject) != 3 {
		t.Fatalf("the seed gives no accuracy or rework: %d %v", len(w.accuracy), w.byProject)
	}
	checkInsights(t, "all", q, ws, in, w)
	// The seed's tokens are a tenth input, a twelfth cache write, the rest cache read.
	if !near(in.CacheShare, 10.0/12) || in.CacheSharePrevious != 0 {
		t.Fatalf("cache %v %v", in.CacheShare, in.CacheSharePrevious)
	}
	// The filter and the range: alpha's runs between day 10 and day 60.
	from, to := storetest.WideStart.Add(10*24*time.Hour), storetest.WideStart.Add(60*24*time.Hour)
	f := core.RunFilter{Projects: []string{storetest.ProjectA}, From: from, To: to}
	in, err = q.Insights(f)
	if err != nil {
		t.Fatal(err)
	}
	wa := wantInsightsOf(ws, func(r storetest.WideRun) bool { return r.Project == storetest.ProjectA }, from, to)
	checkInsights(t, "alpha", q, ws, in, wa)
	if len(in.Parallel) >= len(w.parallel) || len(in.Rework.ByProject) != 1 {
		t.Fatalf("the filter does not narrow: %d parallel rows, %v", len(in.Parallel), in.Rework.ByProject)
	}
	if !near(in.CacheShare, 10.0/12) || !near(in.CacheSharePrevious, 10.0/12) {
		t.Fatalf("cache %v %v", in.CacheShare, in.CacheSharePrevious)
	}
	// A range with nothing in it.
	in, err = q.Insights(core.RunFilter{From: wideNow, To: wideNow.Add(time.Hour)})
	if err != nil || len(in.Parallel)+len(in.Accuracy) != 0 || in.Rework.Cost != 0 || in.CacheShare != 0 || in.Causes[0].Count != 0 {
		t.Fatalf("%v %+v", err, in)
	}
	if _, err := q.Insights(core.RunFilter{From: wideNow, To: storetest.WideStart}); err == nil {
		t.Fatal("a range that ends before it starts is accepted")
	}
}

// TestInsightsSeedTimeline: the seed's shapes as the timeline draws them.
func TestInsightsSeedTimeline(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	q := st.Query()
	r := ws[1] // a rate limit on 1.1, a check that waited for its slot
	tl, err := q.Timeline(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]int{}
	for _, row := range tl.Rows {
		for _, s := range row.Spans {
			states[s.State]++
		}
	}
	if len(tl.Rows) != 3 || states[core.SpanQueued] != 2 || states[core.SpanRunning] != 4 || states[core.SpanChecking] != 2 ||
		states[core.SpanPaused] != 1 || tl.MaxAtOnce != 1 || tl.Wall != r.Ended.Sub(r.Started) {
		t.Fatalf("%v %+v", states, tl)
	}
	var running []core.Span
	var check core.Span
	for _, s := range tl.Rows[0].Spans {
		switch s.State {
		case core.SpanRunning:
			running = append(running, s)
		case core.SpanChecking:
			check = s
		}
	}
	if len(running) != 2 || running[1].Label != "session 2" || check.Start.Before(running[0].Start) || check.End.After(running[0].End) ||
		check.End.Sub(check.Start) != r.Packages[0].Checks[0].Duration+r.Packages[0].Checks[0].Wait {
		t.Fatalf("1.1 %+v", tl.Rows[0].Spans)
	}
	// The run still going ends at now, its second package still running.
	last := ws[storetest.WideRuns-1]
	tl, err = q.Timeline(last.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !tl.Active || !tl.End.Equal(wideNow) || tl.Rows[1].Verdict != "" || tl.Rows[2].Verdict != "" || len(tl.Rows[2].Spans) != 0 {
		t.Fatalf("%+v", tl)
	}
	f, err := q.Forecast(last.ID)
	if err != nil || f.Remaining != 3 || f.Basis == 0 {
		t.Fatalf("%v %+v", err, f)
	}
}

func TestInsightsSameAfterReindex(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	q := st.Query()
	f := core.RunFilter{From: storetest.WideStart.Add(10 * 24 * time.Hour), To: wideNow, Models: []string{"opus"}}
	type answers struct {
		all, some core.Insights
		fc        []core.Forecast
		tl        core.Timeline
	}
	ask := func() answers {
		var a answers
		var err error
		if a.all, err = q.Insights(core.RunFilter{}); err != nil {
			t.Fatal(err)
		}
		if a.some, err = q.Insights(f); err != nil {
			t.Fatal(err)
		}
		for _, r := range ws {
			fc, err := q.Forecast(r.ID)
			if err != nil {
				t.Fatal(err)
			}
			a.fc = append(a.fc, fc)
		}
		if a.tl, err = q.Timeline(ws[7].ID); err != nil {
			t.Fatal(err)
		}
		return a
	}
	before := ask()
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	if after := ask(); !reflect.DeepEqual(before, after) {
		t.Fatalf("a reindex changed the answers:\n%+v\n%+v", before.all, after.all)
	}
}

// TestInsightsOlderLines: a package of a line written before v1.6 is left out of the rework and counted as
// unknown; the run has no accuracy row (no forecast kept) and its most sessions at once come from its times.
func TestInsightsOlderLines(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	day := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	old := pastLine("old-1", "example-app", "o1", day,
		store.HistoryPkg{ID: "1.1", Batch: 1, Verdict: core.PkgDone, Usage: core.Usage{Input: 10, CostUSD: 2}, Duration: time.Hour,
			Started: day, Ended: day.Add(time.Hour)},
		store.HistoryPkg{ID: "1.2", Batch: 1, Verdict: core.PkgDone, Usage: core.Usage{Input: 10, CostUSD: 1}, Duration: time.Hour,
			Started: day.Add(30 * time.Minute), Ended: day.Add(90 * time.Minute)})
	newer := pastLine("new-1", "other-app", "n1", day.Add(5*time.Hour),
		store.HistoryPkg{ID: "1.1", Batch: 1, Verdict: core.PkgDone, Usage: core.Usage{Input: 10, CacheRead: 30, CostUSD: 3},
			Duration: time.Hour, Sessions: 2, ReworkCost: 1, Ended: day.Add(6 * time.Hour)})
	newer.MaxAtOnce = 1
	writeHistory(t, home, old, newer)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(day.Add(72 * time.Hour)), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	in, err := st.Query().Insights(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if in.Rework.Unknown != 2 || in.Rework.Cost != 1 || in.Rework.Sessions != 1 || !near(in.Rework.Share, 1.0/3) ||
		!reflect.DeepEqual(in.Rework.ByProject, map[string]float64{"other-app": 1}) || len(in.Accuracy) != 0 {
		t.Fatalf("%+v", in)
	}
	if len(in.Parallel) != 2 || in.Parallel[1].Run != "old-1" || in.Parallel[1].Max != 2 || in.Parallel[0].Max != 1 {
		t.Fatalf("%+v", in.Parallel)
	}
	if !near(in.CacheShare, 30.0/60) { // cache read 30 of 30 input and 30 cache read
		t.Fatalf("cache %v", in.CacheShare)
	}
}

// TestInsightsYearIsFast generates a year of v1.6 history (two thousand runs, folders gone) and times the
// three questions of v1.6.
func TestInsightsYearIsFast(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("generates and reads a year of history; runs in the full set")
	}
	home := t.TempDir()
	start := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	projects := []string{"example-app", "other-app", "third-app"}
	var lines []store.HistoryLine
	for i := 0; i < 2000; i++ {
		at := start.Add(time.Duration(i) * 4 * time.Hour)
		l := pastLine(fmt.Sprintf("r%05d", i), projects[i%3], "p"+strconv.Itoa(i%50), at)
		l.Max, l.MaxAtOnce = 2, 2
		l.Forecast = core.Forecast{Basis: 12, Remaining: 5, Finish: at.Add(2 * time.Hour), Cost: 2.5}
		for j := 0; j < 4; j++ {
			u := core.Usage{Input: 1000, Output: 100, CacheRead: 10000, CacheWrite: 1000, CostUSD: 0.5}
			l.Usage = l.Usage.Add(u)
			l.Packages = append(l.Packages, store.HistoryPkg{ID: core.PackageID("1." + strconv.Itoa(j+1)), Batch: 1,
				Model: storetest.Model, Effort: "medium", Class: "bare", Verdict: core.PkgDone, Usage: u, Duration: 30 * time.Minute,
				Started: at.Add(time.Minute), Ended: at.Add(time.Duration(j+1) * 40 * time.Minute), Sessions: 1 + j%2,
				ReworkCost: float64(j%2) * 0.2, ForecastCost: 0.5, ForecastDuration: 30 * time.Minute,
				Checks: []core.CheckRow{{Name: "go test", OK: j != 2, Duration: 4 * time.Second}}})
		}
		lines = append(lines, l)
	}
	writeHistory(t, home, lines...)
	now := start.Add(2000 * 4 * time.Hour)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(now), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	q := st.Query()
	best := time.Hour
	for try := 0; try < 3; try++ {
		t0 := time.Now()
		in, err := q.Insights(core.RunFilter{From: now.Add(-365 * 24 * time.Hour), NotProjects: []string{"third-app"}})
		if err != nil || len(in.Accuracy) == 0 || in.Rework.Cost == 0 {
			t.Fatalf("%v %d", err, len(in.Accuracy))
		}
		if f, err := q.Forecast("r01999"); err != nil || f.Basis == 0 {
			t.Fatalf("%v %+v", err, f)
		}
		if tl, err := q.Timeline("r01999"); err != nil || len(tl.Rows) != 4 {
			t.Fatalf("%v %+v", err, tl)
		}
		best = min(best, time.Since(t0))
	}
	if best > 300*time.Millisecond {
		t.Fatalf("a year of history took %v to answer", best)
	}
	t.Logf("a year of history (2000 runs) answers the insights, a forecast and a timeline in %v", best)
}
