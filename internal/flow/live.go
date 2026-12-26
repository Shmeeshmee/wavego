package flow

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// leftMin is the least that is left of a run or a land that has not ended (v2.29 SPEC S1).
const leftMin = time.Minute

// What a plan without a time says (v2.29 SPEC S1).
const (
	waitsForYou  = "waits for you"
	flowStopping = "the flow is stopping"
)

// Span is a moment to come with its low and high value; all zero: not known.
type Span struct{ Low, Mid, High time.Time }

// PlanFinish is when a plan of a running flow is expected to start and to be merged. A running or landing
// plan's Start is when it started.
type PlanFinish struct {
	Plan          string
	Start, Finish Span
	Why           string // why it has no time; empty when it has one
}

// LiveFinish is when a running flow will be done and what it will have cost (v2.29 SPEC S1). A stuck plan and
// the plans behind it are in neither Finish nor what is left of Cost: both are of the rest.
type LiveFinish struct {
	Finish Span
	Cost   [3]float64   // low, mid, high: spent so far plus what is left; zero when a plan has too little history
	Plans  []PlanFinish // in the flow's order, merged and skipped ones left out
	Basis  string       // "from 33 past packages, if nothing else takes the queue"
	None   string       // why there is no finish; empty when there is one
	You    bool         // a stuck plan waits for the owner
}

// Line is the finish in one line: "done about 03:30 (01:50 to 05:10), about $92", with the day of a time that
// is not today; "waits for you; the rest done about …" when a plan is stuck; "no finish yet: " and why. A nil
// loc is the local time zone.
func (l LiveFinish) Line(now time.Time, loc *time.Location) string {
	if l.None != "" || l.Finish.Mid.IsZero() {
		why := l.None
		switch {
		case why == "":
			why = "not known"
		case l.You && why != waitsForYou:
			why += "; " + waitsForYou
		}
		return "no finish yet: " + why
	}
	if loc == nil {
		loc = time.Local
	}
	day := now.In(loc).Format(time.DateOnly) // the day the reader has in mind
	at := func(t time.Time) string {
		t = t.In(loc)
		if d := t.Format(time.DateOnly); d != day {
			day = d
			return t.Format("2 Jan 15:04")
		}
		return t.Format("15:04")
	}
	line := "done about " + at(l.Finish.Mid)
	line += " (" + at(l.Finish.Low) + " to " + at(l.Finish.High) + ")"
	if l.You {
		line = waitsForYou + "; the rest " + line
	}
	switch c := l.Cost[1]; {
	case c >= 10:
		line += fmt.Sprintf(", about $%.0f", c)
	case c > 0:
		line += fmt.Sprintf(", about $%.2f", c)
	}
	return line
}

// livePlan is a plan of a flow that is not merged or skipped, as the layout sees it. Each array is the low,
// middle and high value.
type livePlan struct {
	name, state string
	deps        []string  // the plans it waits for; one not among the open plans is done
	started     time.Time // when its run started, for a running or landing plan
	run         [3]time.Duration
	land        [3]time.Duration
	runCost     [3]float64 // what is left to spend, as run and land are what is left to do
	landCost    [3]float64
	landing     bool   // its land has started, not only queued
	queued      int    // the order of the queued lands
	you         bool   // it waits for the owner: stuck, or its run waits only on answers
	none        string // why it has no numbers
}

// goes says whether p still goes on in a stopping flow: what runs carries on, nothing new starts.
func (p livePlan) goes() bool { return p.state == PlanRunning || (p.state == PlanLanding && p.landing) }

// ordered is v with low <= mid <= high.
func ordered[T time.Duration | float64](v [3]T) [3]T {
	slices.Sort(v[:])
	return v
}

// left is what is left of a usual duration after used, never under leftMin.
func left(usual [3]time.Duration, used time.Duration) [3]time.Duration {
	for k := range usual {
		usual[k] = max(usual[k]-max(used, 0), leftMin)
	}
	return ordered(usual)
}

func spanAt(now time.Time, d [3]time.Duration) Span {
	return Span{Low: now.Add(d[0]), Mid: now.Add(d[1]), High: now.Add(d[2])}
}

// layLive lays the open plans of a flow out from now: a plan starts when every plan it waits for is done, and
// the lands go one at a time by the time they become ready. plans are in the flow's order, in which a plan
// waits only for earlier ones. spent is what the flow has cost so far. Basis is the caller's.
func layLive(plans []livePlan, stopping bool, spent float64, now time.Time) LiveFinish {
	out := LiveFinish{Cost: [3]float64{spent, spent, spent}, Plans: make([]PlanFinish, len(plans))}
	index := make(map[string]int, len(plans))
	root := make([]int, len(plans)) // the plan that keeps this one from having a time: itself or one before it
	deps := make([][]int, len(plans))
	var in []int // the plans with a time
	for i, p := range plans {
		out.Plans[i].Plan = p.name
		root[i] = -1
		for _, name := range p.deps {
			if j, ok := index[name]; ok && p.state == PlanWaiting {
				deps[i] = append(deps[i], j)
			}
		}
		index[p.name] = i
		why := ""
		switch {
		case p.you:
			why, root[i] = waitsForYou, i
			out.You = out.You || !stopping || p.goes()
		case stopping && !p.goes():
			why, root[i] = flowStopping, i
		default:
			// Behind a plan without a time; one that waits for the owner is named first.
			for _, j := range deps[i] {
				if r := root[j]; r >= 0 && (root[i] < 0 || (plans[r].you && !plans[root[i]].you)) {
					root[i] = r
				}
			}
			switch {
			case root[i] >= 0 && plans[root[i]].you:
				why = "waits for " + plans[root[i]].name + ", which " + waitsForYou
			case p.none != "":
				why, root[i] = p.none, i
				if out.None == "" {
					out.None = p.name + ": " + p.none
				}
			case root[i] >= 0:
				why = "waits for " + plans[root[i]].name + ", which has no time"
			}
		}
		if out.Plans[i].Why = why; why == "" {
			in = append(in, i)
		}
	}

	start := make([][3]time.Duration, len(plans))
	end := make([][3]time.Duration, len(plans))
	for k := range 3 {
		done := make([]bool, len(plans))
		var free time.Duration // when the lands before are through
		for range in {
			// The land ready first is next: a plan whose start is not known yet waits for one of these, so it is ready later.
			next, first := -1, time.Duration(0)
			for _, i := range in {
				if done[i] {
					continue
				}
				var from time.Duration
				known := true
				for _, j := range deps[i] {
					known = known && done[j]
					from = max(from, end[j][k])
				}
				if !known {
					continue
				}
				start[i][k] = from
				ready := from
				switch p := plans[i]; {
				case p.landing:
					ready = -1 // it has the queue already
				case p.state != PlanLanding:
					ready += p.run[k]
				}
				if next < 0 || ready < first || (ready == first && plans[i].queued < plans[next].queued) {
					next, first = i, ready
				}
			}
			done[next] = true
			first = max(first, 0)
			if stopping && !plans[next].landing {
				end[next][k] = first // its land will not start
				continue
			}
			free = max(free, first) + plans[next].land[k]
			end[next][k] = free
		}
	}

	var finish [3]time.Duration
	for _, i := range in {
		p := plans[i]
		// Shorter runs can change the order of the lands and so end a plan later: the three are put in order.
		s, e := ordered(start[i]), ordered(end[i])
		runCost, landCost := ordered(p.runCost), ordered(p.landCost)
		for k := range 3 {
			finish[k] = max(finish[k], e[k])
			if p.state != PlanLanding {
				out.Cost[k] += runCost[k]
			}
			if !stopping || p.landing {
				out.Cost[k] += landCost[k]
			}
		}
		out.Plans[i].Start, out.Plans[i].Finish = spanAt(now, s), spanAt(now, e)
		if p.state != PlanWaiting {
			out.Plans[i].Start = Span{Low: p.started, Mid: p.started, High: p.started}
		}
	}
	switch {
	case out.None != "":
		out.Cost = [3]float64{}
	case len(in) > 0:
		out.Finish = spanAt(now, finish)
	case out.You:
		out.None = waitsForYou
	case stopping:
		out.None = flowStopping + " and nothing of it still runs"
	default:
		out.None = "no plan is left to run"
	}
	return out
}

// Live is when the flow st will be done and what it will have cost, as of now (v2.29 SPEC S1). ln are its
// lanes (Store.Lanes); without dependencies in them each plan waits for every earlier one, as the supervisor
// does. A part that cannot be read is the reason of its plan. A stopped or finished flow has no finish.
func Live(d Deps, st State, ln Lanes, now time.Time) LiveFinish {
	switch {
	case st.Status == FlowStopped || st.Status == FlowFinished:
		return LiveFinish{None: "the flow is " + st.Status}
	case d.Runs == nil:
		return LiveFinish{None: "the run store is not available"}
	}
	fs, err := storeOf(d)
	if err != nil {
		return LiveFinish{None: "the flow store cannot be read: " + firstLine(err.Error())}
	}
	events, err := readEvents(fs.Dir(st.Project, st.ID))
	if err != nil {
		return LiveFinish{None: "the flow's events cannot be read: " + firstLine(err.Error())}
	}
	v := &liveReader{d: d, st: st, q: d.Runs.Query(), rows: replay(st.Meta, events).byName, now: now, cost: map[string]float64{}}
	v.est, _ = d.Runs.(core.Estimator)
	spent := v.spend(events)
	v.usualLand()
	var plans []livePlan
	for i, p := range st.Plans {
		if p.State == PlanMerged || p.State == PlanSkipped {
			continue
		}
		deps := ln.Deps[p.Name]
		if ln.Deps == nil {
			for _, q := range st.Plans[:i] {
				deps = append(deps, q.Name)
			}
		}
		lp := v.plan(p, len(events))
		lp.deps = deps
		plans = append(plans, lp)
	}
	out := layLive(plans, st.Status == FlowStopping, spent, now)
	out.Basis = v.basis(out)
	return out
}

// liveReader gathers what Live lays out.
type liveReader struct {
	d         Deps
	st        State
	q         core.Query
	est       core.Estimator // nil: the run store does not estimate
	rows      map[string]*planRow
	now       time.Time
	cost      map[string]float64 // what each run and land of the flow has cost
	unread    int                // runs and lands whose cost cannot be read
	land      core.Estimate      // a usual land; None: why it is not known
	shapes    map[string]core.PlanShape
	forecasts map[string]int // the past packages each running plan's forecast rests on
}

// spend is what every run and land the events name has cost, each counted once.
func (v *liveReader) spend(events []Event) float64 {
	ids := map[string]bool{}
	for _, e := range events {
		var d planData
		if e.Plan == "" || len(e.Data) == 0 || json.Unmarshal(e.Data, &d) != nil {
			continue
		}
		ids[d.Run], ids[d.Land] = true, true
	}
	for _, p := range v.st.Plans {
		ids[p.Run], ids[p.Land] = true, true
	}
	delete(ids, "")
	names := make([]string, 0, len(ids))
	for id := range ids {
		names = append(names, id)
	}
	sort.Strings(names) // a sum of floats depends on its order
	var sum float64
	for _, id := range names {
		t, err := v.q.RunTotals(id)
		if err != nil {
			v.unread++
			continue
		}
		v.cost[id] = t.Cost
		sum += t.Cost
	}
	return sum
}

// usualLand reads a usual land of the project: what EstimateFlow adds to a plan with one pull request over
// EstimatePlan. The plan asked about is one package of any model, effort and type, so that a plan with too
// little history of its own still has its land.
func (v *liveReader) usualLand() {
	if v.est == nil {
		v.land.None = "the run store does not estimate"
		return
	}
	sh := core.PlanShape{Project: v.st.Project, Items: []core.EstimateItem{{}}, Batches: 1, Lanes: 1, PRs: 1}
	alone := v.est.EstimatePlan(sh, v.now)
	per, _ := v.est.EstimateFlow([]core.PlanShape{sh}, [][]int{{0}}, v.now)
	switch {
	case alone.None != "":
		v.land.None = alone.None
	case len(per) != 1:
		v.land.None = "a land has no estimate"
	case per[0].None != "":
		v.land.None = per[0].None
	default:
		for k := range 3 {
			v.land.Wall[k] = max(per[0].Wall[k]-alone.Wall[k], 0)
			v.land.Cost[k] = max(per[0].Cost[k]-alone.Cost[k], 0)
		}
	}
}

// plan reads what is left of p; events is how many the flow has.
func (v *liveReader) plan(p PlanState, events int) livePlan {
	out := livePlan{name: p.Name, state: p.State, queued: events, you: p.State == PlanStuck}
	row := v.rows[p.Name]
	if row == nil {
		row = &planRow{}
	}
	if p.State != PlanWaiting {
		out.started = row.startedAt
	}
	var used time.Duration // of the land
	if p.State == PlanLanding && row.state == PlanLanding {
		out.queued, out.landing = row.queued, row.landStarted
		if row.landStarted {
			used = v.now.Sub(row.landAt)
			out.landCost = less(v.land.Cost, v.cost[p.Land])
		}
	}
	if !out.landing {
		out.landCost = v.land.Cost
	}
	out.land = left(v.land.Wall, used)
	switch p.State {
	case PlanRunning:
		v.running(p, row, &out)
	case PlanWaiting:
		e := v.alone(p.Name)
		out.run, out.runCost, out.none = left(e.Wall, 0), e.Cost, e.None
	}
	// In a stopping flow a run's land does not start, so it need not be known.
	if out.none == "" && (v.st.Status != FlowStopping || p.State == PlanLanding) {
		out.none = v.land.None
	}
	return out
}

// running reads what is left of p's run: its forecast, or the plan's estimate while the run is not known yet.
func (v *liveReader) running(p PlanState, row *planRow, out *livePlan) {
	if p.Run == "" {
		e := v.alone(p.Name)
		var used time.Duration
		if !row.startedAt.IsZero() {
			used = v.now.Sub(row.startedAt)
		}
		out.run, out.runCost, out.none = left(e.Wall, used), e.Cost, e.None
		return
	}
	if r, err := v.d.Runs.OpenRun(p.Run); err == nil {
		if st, err := r.State(); err == nil {
			switch {
			case st.Status == core.RunFinished: // the supervisor has not seen it yet
				out.run = left(out.run, 0)
				return
			case runEnded(st.Status) || report.WaitingOnQuestions(st) && !graphGoesOn(st):
				out.you = true
				return
			}
		}
	}
	f, err := v.q.Forecast(p.Run)
	switch {
	case err != nil:
		out.none = "its run has no forecast: " + firstLine(err.Error())
	case f.Finish.IsZero():
		if out.none = f.Reason; out.none == "" {
			out.none = "its run has no forecast"
		}
	default:
		out.run = left([3]time.Duration{f.FinishLow.Sub(v.now), f.Finish.Sub(v.now), f.FinishHigh.Sub(v.now)}, 0)
		out.runCost = less([3]float64{f.CostLow, f.Cost, f.CostHigh}, v.cost[p.Run])
		if v.forecasts == nil {
			v.forecasts = map[string]int{}
		}
		v.forecasts[p.Name] = f.Basis
	}
}

// graphGoesOn reports whether a graph run has work besides its questions: a question holds up only what waits on it
// (v2.33 SPEC G2), so a join session, a package waiting for its merge and one that is ready go on.
func graphGoesOn(st core.RunState) bool {
	if st.Graph == nil {
		return false
	}
	for _, b := range st.Batches {
		for _, j := range b.Joins {
			if j.Status == core.JoinRunning {
				return true
			}
		}
		for _, p := range b.Packages {
			switch p.Status {
			case core.PkgDone:
				if !p.Merged {
					return true
				}
			case core.PkgPending:
				if st.Status == core.RunRunning && !slices.ContainsFunc(p.After, func(id core.PackageID) bool {
					a := st.Pkg(id)
					return a == nil || !a.Merged
				}) {
					return true
				}
			}
		}
	}
	return false
}

// alone is the estimate of the stored plan name without its land.
func (v *liveReader) alone(name string) core.Estimate {
	if v.est == nil {
		return core.Estimate{None: "the run store does not estimate"}
	}
	if v.d.Plans == nil {
		return core.Estimate{None: "the plan store is not available"}
	}
	src, err := v.d.Plans(v.st.Repo, name)
	if err != nil {
		return core.Estimate{None: "the plan cannot be read: " + firstLine(err.Error())}
	}
	pl, err := loadPlan(src)
	if err != nil {
		return core.Estimate{None: "the plan does not load: " + firstLine(err.Error())}
	}
	sh := shapeOf(pl, v.st.Project, v.d.Cfg.Memory.MaxSessions)
	sh.PRs = 1 // as in estimates: a flow runs every plan with "--pr plan"
	if v.shapes == nil {
		v.shapes = map[string]core.PlanShape{}
	}
	v.shapes[name] = sh
	return v.est.EstimatePlan(sh, v.now)
}

// basis says what the finish rests on. The plans with an estimate count each past package once; a forecast
// does not say which ones it used, so the largest number stands for them all.
func (v *liveReader) basis(l LiveFinish) string {
	if l.Finish.Mid.IsZero() {
		return ""
	}
	n := 0
	var shapes []core.PlanShape
	var lanes [][]int
	for _, p := range l.Plans {
		if p.Why != "" {
			continue
		}
		n = max(n, v.forecasts[p.Plan])
		if sh, ok := v.shapes[p.Plan]; ok {
			lanes = append(lanes, []int{len(shapes)})
			shapes = append(shapes, sh)
		}
	}
	if len(shapes) > 0 {
		_, total := v.est.EstimateFlow(shapes, lanes, v.now)
		n = max(n, total.Basis)
	}
	text := "from the usual time of a land"
	if n == 1 {
		text = "from 1 past package"
	} else if n > 1 {
		text = fmt.Sprintf("from %d past packages", n)
	}
	text += ", if nothing else takes the queue"
	if v.unread > 0 {
		text += fmt.Sprintf("; the cost leaves out %d of the flow's runs and lands, which cannot be read", v.unread)
	}
	return text
}

// less is cost without what is spent of it, never under zero.
func less(cost [3]float64, spent float64) [3]float64 {
	for k := range cost {
		cost[k] = max(cost[k]-spent, 0)
	}
	return cost
}
