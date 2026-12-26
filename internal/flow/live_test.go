package flow

import (
	"encoding/json"
	"errors"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// mins is a low, middle and high duration in minutes.
func mins(low, mid, high int) [3]time.Duration {
	return [3]time.Duration{time.Duration(low) * time.Minute, time.Duration(mid) * time.Minute, time.Duration(high) * time.Minute}
}

// spanMins is s in minutes after st0; "-" when it is not known.
func spanMins(s Span) any {
	if s == (Span{}) {
		return "-"
	}
	return mins(int(s.Low.Sub(st0).Minutes()), int(s.Mid.Sub(st0).Minutes()), int(s.High.Sub(st0).Minutes()))
}

func livePlanOf(name, state string, run, land [3]time.Duration, deps ...string) livePlan {
	return livePlan{name: name, state: state, run: run, land: land, deps: deps, started: st0.Add(-time.Hour),
		runCost: [3]float64{1, 2, 3}, landCost: [3]float64{1, 1, 1}}
}

func TestLayLive(t *testing.T) {
	land := mins(5, 10, 20)
	running := func(name string, run [3]time.Duration) livePlan { return livePlanOf(name, PlanRunning, run, land) }
	waiting := func(name string, run [3]time.Duration, deps ...string) livePlan {
		return livePlanOf(name, PlanWaiting, run, land, deps...)
	}
	landing := func(name string, started bool, queued int, land [3]time.Duration) livePlan {
		p := livePlanOf(name, PlanLanding, [3]time.Duration{}, land)
		p.landing, p.queued = started, queued
		return p
	}
	stuck := livePlanOf("a", PlanStuck, [3]time.Duration{}, land)
	stuck.you = true
	unknown := func(name string, deps ...string) livePlan {
		p := waiting(name, mins(0, 0, 0), deps...)
		p.none = "not enough past packages to estimate (2 found)"
		return p
	}
	const no = "-"
	for _, tc := range []struct {
		name     string
		plans    []livePlan
		stopping bool
		finish   any
		plan     []any    // each plan's finish
		why      []string // each plan's Why; nil: none has one
		none     string
		you      bool
		cost     [3]float64 // with 10 spent
	}{
		{name: "one running, two waiting in a row",
			plans:  []livePlan{running("a", mins(10, 20, 30)), waiting("b", mins(30, 40, 60), "a"), waiting("c", mins(10, 20, 30), "b")},
			finish: mins(65, 110, 180), plan: []any{mins(15, 30, 50), mins(50, 80, 130), mins(65, 110, 180)},
			cost: [3]float64{16, 19, 22}},
		{name: "two side by side take the longer",
			plans:  []livePlan{running("a", mins(10, 20, 30)), running("b", mins(60, 90, 120))},
			finish: mins(65, 100, 140), plan: []any{mins(15, 30, 50), mins(65, 100, 140)}, cost: [3]float64{14, 16, 18}},
		{name: "lands go one at a time, the first ready first",
			plans:  []livePlan{running("a", mins(12, 22, 32)), running("b", mins(10, 20, 30))},
			finish: mins(20, 40, 70), plan: []any{mins(20, 40, 70), mins(15, 30, 50)}, cost: [3]float64{14, 16, 18}},
		{name: "a waiting plan follows its dependencies, not its lane",
			plans:  []livePlan{running("a", mins(10, 10, 10)), running("b", mins(100, 100, 100)), waiting("c", mins(1, 1, 1), "a", "b"), waiting("d", mins(1, 1, 1), "a", "gone")},
			finish: mins(111, 121, 141), plan: []any{mins(15, 20, 30), mins(105, 110, 120), mins(111, 121, 141), mins(21, 31, 51)},
			cost: [3]float64{18, 22, 26}},
		{name: "an overdue run moves what is after it", // a forecast in the past leaves a minute
			plans:  []livePlan{livePlanOf("a", PlanRunning, left(mins(-9, -5, -1), 0), land), waiting("b", mins(10, 20, 30), "a")},
			finish: mins(21, 41, 71), plan: []any{mins(6, 11, 21), mins(21, 41, 71)}, cost: [3]float64{14, 16, 18}},
		{name: "a stuck plan and those behind it have no time",
			plans:  []livePlan{stuck, waiting("b", mins(1, 1, 1), "a"), waiting("c", mins(1, 1, 1), "b"), running("d", mins(10, 20, 30))},
			finish: mins(15, 30, 50), plan: []any{no, no, no, mins(15, 30, 50)}, you: true, cost: [3]float64{12, 13, 14},
			why: []string{"waits for you", "waits for a, which waits for you", "waits for a, which waits for you", ""}},
		{name: "only stuck", plans: []livePlan{stuck}, finish: no, plan: []any{no}, why: []string{"waits for you"},
			none: "waits for you", you: true, cost: [3]float64{10, 10, 10}},
		{name: "a land past the usual time leaves a minute",
			plans:  []livePlan{landing("a", true, 1, left(mins(15, 20, 40), time.Hour)), landing("b", false, 2, land)},
			finish: mins(6, 11, 21), plan: []any{mins(1, 1, 1), mins(6, 11, 21)}, cost: [3]float64{12, 12, 12}},
		{name: "queued lands go in the order they were queued",
			plans:  []livePlan{landing("a", false, 9, land), landing("b", false, 4, land)},
			finish: mins(10, 20, 40), plan: []any{mins(10, 20, 40), land}, cost: [3]float64{12, 12, 12}},
		{name: "no history gives a reason, the others keep their time",
			plans:  []livePlan{running("a", mins(10, 20, 30)), unknown("b", "a"), waiting("c", mins(1, 1, 1), "b")},
			finish: no, plan: []any{mins(15, 30, 50), no, no},
			why:  []string{"", "not enough past packages to estimate (2 found)", "waits for b, which has no time"},
			none: "b: not enough past packages to estimate (2 found)"},
		{name: "no history behind a stuck plan does not take the finish of the rest",
			plans:  []livePlan{stuck, unknown("b", "a"), running("c", mins(10, 20, 30))},
			finish: mins(15, 30, 50), plan: []any{no, no, mins(15, 30, 50)}, you: true, cost: [3]float64{12, 13, 14},
			why: []string{"waits for you", "waits for a, which waits for you", ""}},
		{name: "a stopping flow counts only what goes on", stopping: true,
			plans:  []livePlan{landing("a", true, 1, mins(5, 6, 7)), running("b", mins(10, 20, 30)), landing("c", false, 2, land), waiting("d", mins(1, 1, 1), "b"), unknown("e")},
			finish: mins(10, 20, 30), plan: []any{mins(5, 6, 7), mins(10, 20, 30), no, no, no}, cost: [3]float64{12, 13, 14},
			why: []string{"", "", "the flow is stopping", "the flow is stopping", "the flow is stopping"}},
		{name: "a stopping flow does not wait for a stuck plan", stopping: true, plans: []livePlan{stuck},
			finish: no, plan: []any{no}, why: []string{"waits for you"}, none: "the flow is stopping and nothing of it still runs",
			cost: [3]float64{10, 10, 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := layLive(tc.plans, tc.stopping, 10, st0)
			if f := spanMins(got.Finish); f != tc.finish {
				t.Errorf("finish %v, want %v", f, tc.finish)
			}
			if got.None != tc.none || got.You != tc.you || got.Cost != tc.cost {
				t.Errorf("none %q you %v cost %v, want %q %v %v", got.None, got.You, got.Cost, tc.none, tc.you, tc.cost)
			}
			for i, p := range got.Plans {
				why := ""
				if tc.why != nil {
					why = tc.why[i]
				}
				if f := spanMins(p.Finish); p.Plan != tc.plans[i].name || f != tc.plan[i] || p.Why != why {
					t.Errorf("plan %s: finish %v why %q, want %v %q", p.Plan, f, p.Why, tc.plan[i], why)
				}
			}
		})
	}

	got := layLive([]livePlan{running("a", mins(10, 20, 30)), waiting("b", mins(30, 40, 60), "a")}, false, 0, st0)
	if s := got.Plans[0].Start; s.Mid != st0.Add(-time.Hour) || s.Low != s.Mid || s.High != s.Mid {
		t.Errorf("a running plan starts %v, want when it started", s)
	}
	if s := spanMins(got.Plans[1].Start); s != mins(15, 30, 50) {
		t.Errorf("the waiting plan starts %v", s)
	}
}

// TestLayLiveOrdered: low <= mid <= high for every span and the cost, no finish in the past, and none after the
// flow's, whatever the plans; the first case has lands that change places between low and middle.
func TestLayLiveOrdered(t *testing.T) {
	check := func(l LiveFinish) {
		t.Helper()
		ok := func(s Span) bool { return !s.Low.After(s.Mid) && !s.Mid.After(s.High) }
		if !ok(l.Finish) || l.Cost[0] > l.Cost[1] || l.Cost[1] > l.Cost[2] {
			t.Fatalf("finish %v cost %v out of order", l.Finish, l.Cost)
		}
		for _, p := range l.Plans {
			if !ok(p.Start) || !ok(p.Finish) {
				t.Fatalf("plan %+v out of order", p)
			}
			if p.Why == "" && (!p.Finish.Low.After(st0) || p.Start.Mid.After(p.Finish.Mid) || p.Finish.Mid.After(l.Finish.Mid)) {
				t.Fatalf("plan %+v against now and the flow's %v", p, l.Finish)
			}
		}
	}
	check(layLive([]livePlan{livePlanOf("a", PlanRunning, mins(10, 50, 100), mins(30, 30, 30)),
		livePlanOf("b", PlanRunning, mins(11, 12, 50), mins(30, 30, 30))}, false, 0, st0))
	r := rand.New(rand.NewSource(1))
	three := func() [3]time.Duration { return left(mins(r.Intn(90), r.Intn(90), r.Intn(90)), 0) }
	for range 2000 {
		var plans []livePlan
		for i := range 1 + r.Intn(6) {
			p := livePlanOf(string(rune('a'+i)), []string{PlanWaiting, PlanWaiting, PlanRunning, PlanLanding}[r.Intn(4)], three(), three())
			p.queued = r.Intn(5)
			p.runCost = [3]float64{r.Float64(), r.Float64(), r.Float64()}
			for _, q := range plans {
				if r.Intn(3) == 0 {
					p.deps = append(p.deps, q.name)
				}
			}
			plans = append(plans, p)
		}
		check(layLive(plans, false, r.Float64(), st0))
	}
}

func TestLiveLine(t *testing.T) {
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }
	now := at(20, 1, 0)
	for _, tc := range []struct {
		l    LiveFinish
		want string
	}{
		{LiveFinish{Finish: Span{at(20, 1, 50), at(20, 3, 30), at(20, 5, 10)}, Cost: [3]float64{70, 92.4, 120}}, "done about 03:30 (01:50 to 05:10), about $92"},
		{LiveFinish{Finish: Span{at(20, 22, 0), at(20, 23, 0), at(21, 1, 0)}, Cost: [3]float64{1, 2.5, 3}}, "done about 23:00 (22:00 to 21 Dec 01:00), about $2.50"},
		{LiveFinish{Finish: Span{at(20, 23, 0), at(21, 1, 0), at(21, 4, 0)}}, "done about 21 Dec 01:00 (20 Dec 23:00 to 21 Dec 04:00)"},
		{LiveFinish{Finish: Span{at(21, 1, 0), at(21, 2, 0), at(21, 4, 0)}, You: true}, "waits for you; the rest done about 21 Dec 02:00 (01:00 to 04:00)"},
		{LiveFinish{None: waitsForYou, You: true}, "no finish yet: waits for you"},
		{LiveFinish{None: "b: too little", You: true}, "no finish yet: b: too little; waits for you"},
		{LiveFinish{}, "no finish yet: not known"},
	} {
		if got := tc.l.Line(now, time.UTC); got != tc.want {
			t.Errorf("got  %q\nwant %q", got, tc.want)
		}
	}
	l := LiveFinish{Finish: Span{at(20, 22, 0), at(20, 22, 30), at(20, 22, 50)}}
	if got := l.Line(at(20, 21, 0), time.FixedZone("x", 2*3600)); got != "done about 21 Dec 00:30 (00:00 to 00:50)" {
		t.Errorf("in another zone: %q", got)
	}
}

// liveRuns is a run store with forecasts, costs and estimates: a plan takes 30, 40 and 60 minutes and $3,
// $4 and $5, a land 10, 20 and 40 minutes and $1.
type liveRuns struct {
	*fakeRuns
	forecasts map[string]core.Forecast
	costs     map[string]float64
	none      string // why nothing has an estimate
}

// liveQuery answers the run store's questions Live asks.
type liveQuery struct {
	core.Query
	*liveRuns
}

func (l *liveRuns) Query() core.Query { return liveQuery{liveRuns: l} }
func (l liveQuery) Forecast(id string) (core.Forecast, error) {
	if f, ok := l.forecasts[id]; ok {
		return f, nil
	}
	return core.Forecast{}, errors.New("run " + id + " is unknown")
}
func (l liveQuery) RunTotals(id string) (core.Totals, error) {
	if c, ok := l.costs[id]; ok {
		return core.Totals{Cost: c}, nil
	}
	return core.Totals{}, errors.New("no such run")
}
func (l *liveRuns) EstimatePlan(s core.PlanShape, _ time.Time) core.Estimate {
	if l.none != "" {
		return core.Estimate{None: l.none}
	}
	return core.Estimate{Wall: mins(30, 40, 60), Cost: [3]float64{3, 4, 5}, Basis: 12}
}
func (l *liveRuns) EstimateFlow(plans []core.PlanShape, _ [][]int, at time.Time) ([]core.Estimate, core.Estimate) {
	per := make([]core.Estimate, len(plans))
	for i, s := range plans {
		if per[i] = l.EstimatePlan(s, at); per[i].None != "" {
			continue
		}
		for k, d := range mins(10, 20, 40) {
			per[i].Wall[k] += time.Duration(s.PRs) * d
			per[i].Cost[k] += float64(s.PRs)
		}
	}
	return per, core.Estimate{Basis: 12}
}

// TestLive: the parts are read through the deps: the forecast, the estimates, the land's time used, the costs.
func TestLive(t *testing.T) {
	h := newHarness(t)
	for _, n := range []string{"a", "b", "c", "d"} {
		h.plan(n, "p"+n)
	}
	forecast := core.Forecast{Basis: 33, FinishLow: st0.Add(10 * time.Minute), Finish: st0.Add(20 * time.Minute),
		FinishHigh: st0.Add(30 * time.Minute), CostLow: 6, Cost: 8, CostHigh: 10}
	m := Meta{ID: "flow-1", Name: "one", Project: "example-app", Repo: h.root, Plans: []string{"a", "b", "c", "d"}}
	if err := h.fs.Create(m); err != nil {
		t.Fatal(err)
	}
	add := func(ago int, typ, plan string, data any) {
		t.Helper()
		raw, _ := json.Marshal(data)
		if err := h.fs.Append(m.Project, m.ID, Event{Type: typ, Plan: plan, Time: st0.Add(-time.Duration(ago) * time.Minute), Data: raw}); err != nil {
			t.Fatal(err)
		}
	}
	add(300, EventStarted, "a", planData{Run: "run-a"})
	add(200, EventLanding, "a", planData{PR: 1})
	add(190, EventLanding, "a", planData{PR: 1, Land: "land-a", Started: true})
	add(180, EventMerged, "a", planData{Land: "land-a"})
	add(170, EventStarted, "b", planData{Run: "run-b"})
	add(160, EventStarted, "c", planData{Run: "run-c"})
	add(30, EventLanding, "b", planData{PR: 2})
	add(15, EventLanding, "b", planData{PR: 2, Land: "land-b", Started: true})
	h.runs.add("run-c", "pc", core.RunRunning)
	runs := &liveRuns{fakeRuns: h.runs, forecasts: map[string]core.Forecast{"run-c": forecast},
		costs: map[string]float64{"run-a": 5, "land-a": 1, "run-b": 7, "land-b": 0.5, "run-c": 2}}
	d := h.deps()
	d.Runs = runs
	state := func() State {
		t.Helper()
		ev, err := readEvents(h.fs.Dir(m.Project, m.ID))
		if err != nil {
			t.Fatal(err)
		}
		return Fold(m, ev)
	}
	ln := Lanes{Deps: map[string][]string{"d": {"c"}}}

	// b's land has used 15 of 10, 20, 40 minutes: 1, 5, 25 are left. c: 10, 20, 30 and its land. d follows c.
	got := Live(d, state(), ln, st0)
	if len(got.Plans) != 3 || got.None != "" || got.You {
		t.Fatalf("%+v", got)
	}
	for i, want := range [][3]time.Duration{mins(1, 5, 25), mins(20, 40, 70), mins(60, 100, 170)} {
		if f := spanMins(got.Plans[i].Finish); f != want {
			t.Errorf("plan %s: %v, want %v", got.Plans[i].Plan, f, want)
		}
	}
	if s := got.Plans[1].Start.Mid; !s.Equal(st0.Add(-160 * time.Minute)) {
		t.Errorf("c started %v", s)
	}
	// 15.5 spent; left: b's land 0.5, c 4, 6, 8 and 1, d 3, 4, 5 and 1.
	if want := [3]float64{25, 28, 31}; got.Cost != want {
		t.Errorf("cost %v, want %v", got.Cost, want)
	}
	if got.Basis != "from 33 past packages, if nothing else takes the queue" {
		t.Errorf("basis %q", got.Basis)
	}

	// Without recorded dependencies each plan waits for the ones before it, and a run waiting only on the
	// owner's answers waits for you.
	r := h.runs.get("run-c")
	r.st.Questions = 1
	got = Live(d, state(), Lanes{}, st0)
	if !got.You || got.Plans[1].Why != "waits for you" || got.Plans[2].Why != "waits for c, which waits for you" || spanMins(got.Finish) != mins(1, 5, 25) {
		t.Errorf("with a question: %+v", got)
	}
	// In a graph run a question holds up only what waits on it: while anything else goes on, the finish stays.
	graphRun := func(merged bool, joins ...core.JoinState) core.RunState {
		return core.RunState{Status: core.RunRunning, Questions: 1, Graph: map[core.PackageID][]core.PackageID{"1": {}, "2": {}, "3": {"1", "2"}},
			Batches: []core.BatchState{{N: 1, Status: core.BatchRunning, Joins: joins, Packages: []core.PkgState{
				{ID: "1", Status: core.PkgDone, Merged: merged}, {ID: "2", Status: core.PkgQuestion},
				{ID: "3", Status: core.PkgPending, After: []core.PackageID{"1", "2"}}}}}}
	}
	was := r.st
	ready := graphRun(true)
	ready.Batches[0].Packages = append(ready.Batches[0].Packages, core.PkgState{ID: "4", Status: core.PkgPending, After: []core.PackageID{"1"}})
	for _, tc := range []struct {
		name string
		st   core.RunState
		you  bool
	}{
		{"a package waits for its merge", graphRun(false), false},
		{"a join session runs", graphRun(true, core.JoinState{K: 1, Status: core.JoinRunning}), false},
		{"a package is ready", ready, false},
		{"only the question is left", graphRun(true, core.JoinState{K: 1, Status: core.JoinDone}), true},
	} {
		r.st = tc.st
		if got = Live(d, state(), ln, st0); got.You != tc.you || !tc.you && spanMins(got.Plans[1].Finish) != mins(20, 40, 70) {
			t.Errorf("a graph run where %s: %+v", tc.name, got)
		}
	}
	r.st = was
	r.st.Questions = 0

	// What cannot be read is a reason, a cost that cannot be read is told.
	delete(runs.costs, "run-a")
	if got = Live(d, state(), ln, st0); !strings.Contains(got.Basis, "leaves out 1 of") {
		t.Errorf("basis %q", got.Basis)
	}
	d.Plans = func(string, string) (core.PlanSource, error) { return nil, errors.New("gone") }
	if got = Live(d, state(), ln, st0); got.None != "d: the plan cannot be read: gone" || got.Plans[1].Finish.Mid.IsZero() {
		t.Errorf("a plan that cannot be read: %+v", got)
	}
	runs.forecasts = nil
	if got = Live(d, state(), ln, st0); !strings.Contains(got.None, "c: its run has no forecast") {
		t.Errorf("no forecast: %+v", got)
	}
	runs.forecasts = map[string]core.Forecast{"run-c": forecast}
	runs.none = "not enough past packages to estimate (0 found)"
	if got = Live(d, state(), ln, st0); got.None != "b: "+runs.none || got.Finish != (Span{}) {
		t.Errorf("no history: %+v", got)
	}

	// Stopping: c's run and b's land go on; the run's land does not start. Then stopped.
	runs.none = ""
	add(1, EventStopping, "", nil)
	if got = Live(d, state(), ln, st0); spanMins(got.Finish) != mins(10, 20, 30) || got.Plans[2].Why != "the flow is stopping" {
		t.Errorf("stopping: %+v", got)
	}
	add(0, EventStopped, "", nil)
	if got = Live(d, state(), ln, st0); got.None != "the flow is stopped" || got.Finish != (Span{}) || got.Plans != nil {
		t.Errorf("stopped: %+v", got)
	}

	// A store that neither estimates nor is there.
	if got = Live(Deps{Store: d.Store}, Fold(m, nil), ln, st0); got.None == "" {
		t.Errorf("without a run store: %+v", got)
	}
}
