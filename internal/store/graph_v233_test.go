package store

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

var graphT0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func gMin(x float64) time.Duration { return time.Duration(x * float64(time.Minute)) }

// graphPast is an ended package of a past run: minutes long, a dollar for ten minutes.
func graphPast(id core.PackageID, model, typ string, minutes float64) HistoryPkg {
	return HistoryPkg{ID: id, Batch: 1, Model: model, Effort: "medium", Type: typ, Verdict: core.PkgDone, Duration: gMin(minutes),
		Usage: core.Usage{CostUSD: minutes / 10}, Ended: graphT0.Add(-48 * time.Hour)}
}

func graphPastRun(id, project string, pkgs ...HistoryPkg) HistoryLine {
	return HistoryLine{RunSummary: core.RunSummary{ID: id, Project: project, Prefix: "old", Kind: core.RunKindPlan, Status: core.RunFinished,
		Started: graphT0.Add(-50 * time.Hour), Ended: graphT0.Add(-47 * time.Hour)}, Packages: pkgs}
}

// diamondPast is a past run with batches: five packages of 30 minutes and an integration of 6, so that a join
// takes 2. Its package "join-1" is a package like any other.
func diamondPast(t *testing.T) HistoryLine {
	var pkgs []HistoryPkg
	for _, id := range []core.PackageID{"1", "2", "3", "4", "join-1"} {
		pkgs = append(pkgs, graphPast(id, "m", "backend", 30))
	}
	return graphPastRun(t.Name()+"-batches", "example-app", append(pkgs, graphPast("batch-1", "m", "", 6))...)
}

// joinsPast is a past graph run with two joins of 10 minutes.
func joinsPast(t *testing.T) HistoryLine {
	return withGraph(graphPastRun(t.Name()+"-graph", "example-app", graphPast("join-1", "m", "", 10), graphPast("join-2", "m", "", 10)),
		map[string][]string{"1": {}})
}

// withGraph makes l the line of a graph run.
func withGraph(l HistoryLine, g map[string][]string) HistoryLine {
	l.Graph = g
	return l
}

func graphStore(t *testing.T, lines ...HistoryLine) (*Store, *core.FakeClock) {
	t.Helper()
	home := t.TempDir()
	var buf []byte
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(append(buf, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(home, historyFile), buf, 0o644); err != nil {
		t.Fatal(err)
	}
	clk := core.NewFakeClock(graphT0)
	st, err := OpenWith(home, Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, clk
}

// diamond is a shape: 1 and 2 wait on 0, 3 on both.
func diamond(lanes int) core.PlanShape {
	it := func(after ...int) core.EstimateItem {
		return core.EstimateItem{Model: "m", Effort: "medium", Type: "backend", After: after}
	}
	return core.PlanShape{Project: "example-app", Graph: true, Batches: 1, Lanes: lanes,
		Items: []core.EstimateItem{it(), it(0), it(0), it(1, 2)}}
}

func TestEstimateDiamond(t *testing.T) {
	t.Parallel()
	st, _ := graphStore(t, diamondPast(t))
	got := st.EstimatePlan(diamond(2), graphT0)
	// 30 each for 0, then 1 and 2 at once, then 3; three merges of 2; the finishing session's 6.
	if got.None != "" || got.Wall[1] != gMin(3*30+3*2+6) || got.Basis != 6 || got.Cost[1] < 13.19 || got.Cost[1] > 13.21 {
		t.Fatalf("two lanes: %+v", got)
	}
	if chain, sum := gMin(3*30), gMin(4*30); got.Wall[1] <= chain || got.Wall[1] >= sum {
		t.Fatalf("%v is not between the longest chain %v and the sum %v", got.Wall[1], chain, sum)
	}
	// One lane: 1 is merged while 2 runs.
	if got := st.EstimatePlan(diamond(1), graphT0); got.Wall[1] != gMin(4*30+3*2+6) {
		t.Fatalf("one lane: %+v", got)
	}
	// The same packages as one batch.
	sh := diamond(2)
	sh.Graph = false
	if got := st.EstimatePlan(sh, graphT0); got.Wall[1] != gMin(2*30+6) || got.Basis != 6 {
		t.Fatalf("one batch: %+v", got)
	}
	// A shape that waits on itself has no numbers.
	sh = diamond(2)
	sh.Items[0].After = []int{3}
	if got := st.EstimatePlan(sh, graphT0); !strings.Contains(got.None, "in a circle") {
		t.Fatalf("a circle: %+v", got)
	}
}

func TestEstimateGraphWithPastJoins(t *testing.T) {
	t.Parallel()
	st, _ := graphStore(t, diamondPast(t), joinsPast(t))
	got := st.EstimatePlan(diamond(2), graphT0)
	if got.Wall[1] != gMin(3*30+3*10+6) || got.Basis != 5+1+2 {
		t.Fatalf("%+v", got)
	}
	if _, total := st.EstimateFlow([]core.PlanShape{diamond(2), diamond(2)}, [][]int{{0, 1}}, graphT0); total.Basis != 8 || total.Wall[1] != 2*got.Wall[1] {
		t.Fatalf("flow: %+v", total)
	}
	// The joins are no packages of a batch estimate.
	sh := diamond(2)
	sh.Graph = false
	sh.Items = append(sh.Items, core.EstimateItem{})
	if got := st.EstimatePlan(sh, graphT0); got.Basis != 6 {
		t.Fatalf("one batch: %+v", got)
	}
}

// TestEstimateGraphCountsJoinsByHowOftenTheyHappened: most merges are made in code, so a merge adds a join only as often
// as past graph runs needed one.
func TestEstimateGraphCountsJoinsByHowOftenTheyHappened(t *testing.T) {
	t.Parallel()
	past := func(joins ...HistoryPkg) HistoryLine {
		g, pkgs := map[string][]string{}, joins
		for _, id := range []string{"1", "2", "3", "4"} {
			g[id] = nil
			pkgs = append(pkgs, graphPast(core.PackageID(id), "m", "backend", 30))
		}
		return withGraph(graphPastRun(t.Name()+"-graph", "example-app", pkgs...), g)
	}
	for _, c := range []struct {
		name  string
		line  HistoryLine
		merge float64 // minutes one merge adds
		joins int
	}{
		{"no join in four packages", past(), 0, 0},
		{"one join of 10 minutes in four packages", past(graphPast("join-1", "m", "", 10)), 2.5, 1},
	} {
		st, _ := graphStore(t, diamondPast(t), c.line)
		got := st.EstimatePlan(diamond(2), graphT0)
		if want := gMin(3*30 + 3*c.merge + 6); got.Wall[1] != want || got.Basis != 9+1+c.joins {
			t.Errorf("%s: %+v, want %v", c.name, got, want)
		}
		if want := 4*3 + 3*c.merge/10 + 0.6; got.Cost[1] < want-0.001 || got.Cost[1] > want+0.001 {
			t.Errorf("%s: cost %v, want %v", c.name, got.Cost[1], want)
		}
	}
}

// graphRun is a run of the diamond 1; 2 and 3 after 1; 4 after 2 and 3, written event by event.
type graphRun struct {
	t   *testing.T
	st  *Store
	clk *core.FakeClock
	r   core.Run
}

func newGraphRun(t *testing.T, st *Store, clk *core.FakeClock) *graphRun {
	t.Helper()
	r, err := st.CreateRun(core.RunMeta{Project: "example-app", Repo: "/seed/example-app", PlanDir: "docs/g", Prefix: "g", Feature: "feat/g"})
	if err != nil {
		t.Fatal(err)
	}
	g := &graphRun{t, st, clk, r}
	ids := []core.PackageID{"1", "2", "3", "4"}
	g.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "g", Max: 2, Batches: [][]core.PackageID{ids},
		Graph: map[core.PackageID][]core.PackageID{"1": {}, "2": {"1"}, "3": {"1"}, "4": {"2", "3"}}})
	g.at(0, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: ids})
	return g
}

func (g *graphRun) at(m float64, typ string, batch int, pkg core.PackageID, data any) {
	g.t.Helper()
	g.clk.Set(graphT0.Add(gMin(m)))
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	if err := g.r.Emit(e); err != nil {
		g.t.Fatal(err)
	}
}

func (g *graphRun) start(m float64, id core.PackageID) {
	g.t.Helper()
	g.at(m, core.EvPkgQueued, 1, id, core.PkgQueuedData{})
	g.at(m, core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", Model: "m", Effort: "medium"})
}

func (g *graphRun) end(m float64, id core.PackageID, verdict string, took float64) {
	g.t.Helper()
	g.at(m, core.EvSessionExited, 1, id, core.SessionExitedData{DurationMS: gMin(took).Milliseconds(), Usage: core.Usage{CostUSD: 1}})
	g.at(m, core.EvPkgFinalized, 1, id, core.PkgFinalizedData{Verdict: verdict})
}

// want checks the forecast at minute m: what is left, in packages (the finishing session is one) and in minutes.
func (g *graphRun) want(m float64, remaining int, left float64) core.Forecast {
	g.t.Helper()
	g.clk.Set(graphT0.Add(gMin(m)))
	f, err := g.st.Query().Forecast(g.r.ID())
	if err != nil {
		g.t.Fatal(err)
	}
	if d := f.Finish.Sub(graphT0.Add(gMin(m))); f.Remaining != remaining || d != gMin(left) {
		g.t.Fatalf("at minute %v: %d left for %v, want %d for %v minutes; %+v", m, f.Remaining, d, remaining, left, f)
	}
	return f
}

// TestForecastInAGraphRun: every package is expected to take 30 minutes, a join 2 and the finishing session 6.
func TestForecastInAGraphRun(t *testing.T) {
	t.Parallel()
	st, clk := graphStore(t, diamondPast(t))
	g := newGraphRun(t, st, clk)
	g.start(0, "1")
	g.want(0, 5, 3*30+3*2+6)
	g.want(10, 5, 20+2*30+3*2+6) // 10 of 1's 30 minutes are over
	// 1 took 15 minutes only and waits for its merge.
	g.end(15, "1", core.VerdictDone, 15)
	g.want(15, 4, 2+30+2+30+2+6)
	g.at(16, core.EvPkgMerged, 1, "1", core.PkgMergedData{Commit: "c1", Head: "h1", By: "code"})
	g.want(16, 4, 30+2+30+2+6)
	g.start(16, "2")
	g.start(21, "3")
	// 2 has 5 minutes left, 3 has 10: 2 is merged on its own before 3 ends.
	f := g.want(41, 4, 10+2+30+2+6)
	if f.Cost < 1+3*3+3*0.2+0.6-0.001 || f.Cost > 1+3*3+3*0.2+0.6+0.001 || f.Basis != 6 {
		t.Fatalf("cost or basis: %+v", f)
	}
	// A join session is no package: with it at work the same is left as while its packages wait.
	g.end(46, "2", core.VerdictDone, 30)
	g.end(46, "3", core.VerdictDone, 25)
	g.at(46, core.EvJoinStarted, 1, core.JoinPkg(1), core.JoinStartedData{K: 1, Packages: []core.PackageID{"2", "3"}, Why: core.JoinConflict})
	g.at(46, core.EvSessionStarted, 1, core.JoinPkg(1), core.SessionStartedData{Kind: core.KindIntegration, Model: "m"})
	g.want(46, 2, 2+30+2+6)
	g.at(48, core.EvPkgMerged, 1, "2", core.PkgMergedData{By: "join-1"})
	g.at(48, core.EvPkgMerged, 1, "3", core.PkgMergedData{By: "join-1"})
	g.at(48, core.EvJoinFinished, 1, core.JoinPkg(1), core.JoinFinishedData{K: 1, OK: true})
	g.start(48, "4")
	g.end(78, "4", core.VerdictDone, 30)
	g.want(78, 1, 2+6)
	g.at(80, core.EvPkgMerged, 1, "4", core.PkgMergedData{By: "code"})
	g.at(80, core.EvSessionStarted, 1, "batch-1", core.SessionStartedData{Kind: core.KindIntegration})
	g.want(82, 1, 4)
	g.at(86, core.EvSessionExited, 1, "batch-1", core.SessionExitedData{DurationMS: gMin(6).Milliseconds()})
	g.at(86, core.EvIntegrationFinished, 1, "batch-1", core.IntegrationFinishedData{OK: true})
	g.at(86, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})

	// Ended: as at its start, and so it is kept in the history.
	f, err := st.Query().Forecast(g.r.ID())
	if err != nil || f.Finish.Sub(graphT0) != gMin(3*30+3*2+6) || f.Remaining != 5 {
		t.Fatalf("ended: %v %+v", err, f)
	}
	h, err := st.readHistory()
	if err != nil || h.byID[g.r.ID()].Forecast != f {
		t.Fatalf("kept: %v %+v", err, h.byID[g.r.ID()].Forecast)
	}
}

// TestForecastOfAStuckGraph: 2 failed, so 4 does not run and the run ends without its finishing session.
func TestForecastOfAStuckGraph(t *testing.T) {
	t.Parallel()
	st, clk := graphStore(t, diamondPast(t))
	g := newGraphRun(t, st, clk)
	g.start(0, "1")
	g.end(30, "1", core.VerdictDone, 30)
	g.at(32, core.EvPkgMerged, 1, "1", core.PkgMergedData{By: "code"})
	g.start(32, "2")
	g.start(32, "3")
	g.end(42, "2", core.VerdictFailed, 10)
	g.want(42, 1, 20+2)
	g.end(62, "3", core.VerdictDone, 30)
	g.want(62, 0, 2)
}

func TestPackageTimes(t *testing.T) {
	t.Parallel()
	p, err := plan.Parse([]byte("# prefix: pt\n# model: m\n# effort: medium\n# type: backend\n# package\ttitle\tmodel\ttype\tafter\n" +
		"1\tA\t-\t-\t-\n2\tB\t-\tui\t1\n3\tC\t-\tdocs\t1\n4\tD\trare\t-\t2 3\n"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(what string, got map[core.PackageID]time.Duration, a, b, c, d float64) {
		t.Helper()
		if want := (map[core.PackageID]time.Duration{"1": gMin(a), "2": gMin(b), "3": gMin(c), "4": gMin(d)}); !maps.Equal(got, want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	empty, _ := graphStore(t)
	check("no history", empty.PackageTimes(p, "example-app", nil, graphT0), 10, 10, 10, 10)

	// backend: this project's three; ui: one here, but three in all; docs: the one there is; rare: none, so
	// the median of the other three.
	st, _ := graphStore(t,
		graphPastRun("here", "example-app", graphPast("1", "m", "backend", 20), graphPast("2", "m", "backend", 30),
			graphPast("3", "m", "backend", 40), graphPast("4", "m", "ui", 5), graphPast("5", "m", "docs", 90)),
		graphPastRun("there", "other-app", graphPast("1", "m", "backend", 999), graphPast("2", "m", "ui", 50), graphPast("3", "m", "ui", 60)))
	check("history", st.PackageTimes(p, "example-app", nil, graphT0), 30, 50, 90, 50)

	// The run's own: 1 and 4 are done, 2 failed. 1's own 50 minutes make 20 30 40 50; the rare model has 4's.
	own := func(id core.PackageID, status, model string, minutes float64) core.PkgState {
		return core.PkgState{ID: id, Status: status, EndedAt: graphT0.Add(-time.Hour),
			Session: core.SessionState{Model: model, Effort: "medium", Duration: gMin(minutes)}}
	}
	mine := []core.PkgState{own("1", core.PkgDone, "m", 50), own("2", core.PkgFailed, "m", 1), {ID: "3", Status: core.PkgRunning}, own("4", core.PkgDone, "rare", 7)}
	check("own packages", st.PackageTimes(p, "example-app", mine, graphT0), 35, 50, 90, 7)

	// Resumed: the run's line from its last stop has 1 as well, which counts once.
	again := graphPast("1", "m", "backend", 50)
	again.Ended = graphT0.Add(-time.Hour)
	st, _ = graphStore(t, graphPastRun("before", "example-app", again))
	check("resumed", st.PackageTimes(p, "example-app", []core.PkgState{own("1", core.PkgDone, "m", 40)}, graphT0), 40, 40, 40, 40)
}
