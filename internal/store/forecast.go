package store

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/graph"
)

// The rules of the forecast (v1.6 SPEC §5, v2.3 SPEC §5).
const (
	forecastWindow = 90 * 24 * time.Hour // how far back the history it rests on goes
	forecastMin    = 3                   // the fewest ended packages a median rests on
	restMin        = time.Minute         // the least a running package still counts
)

// ForecastOverdue is the Reason of an active run's forecast whose finish came out in the past: the finish
// is then now plus a minute (v2.3 SPEC §5). It is the only Reason a forecast with a finish carries.
const ForecastOverdue = "overdue"

// sample is one ended package of the history a forecast rests on.
type sample struct {
	id                   core.PackageID
	ended                time.Time
	model, effort, class string
	project, typ         string // the run's project and the package's type from its plan (v2.21 estimate)
	dur                  time.Duration
	cost                 float64
	graph                bool // of a graph run
}

// est is the first quartile, the median and the third quartile of a package's duration and cost.
type est struct {
	dur  [3]time.Duration
	cost [3]float64
}

// fcItem is one package or integration of a run that has not ended, as the forecast sees it.
type fcItem struct {
	id                   core.PackageID
	batch                int
	integ                bool
	model, effort, class string
	running              bool
	elapsed              time.Duration // since its session started, for a running one
	spent                float64       // what it has cost so far
}

// quantile is the q quantile of sorted values, interpolated between the two nearest ranks: position q*(n-1).
func quantile(sorted []float64, q float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	pos := q * float64(n-1)
	i := int(math.Floor(pos))
	if i+1 >= n {
		return sorted[n-1]
	}
	return sorted[i] + (sorted[i+1]-sorted[i])*(pos-float64(i))
}

// estOf is the quartiles of samples.
func estOf(ss []sample) est {
	ds := make([]float64, len(ss))
	cs := make([]float64, len(ss))
	for i, s := range ss {
		ds[i], cs[i] = float64(s.dur), s.cost
	}
	sort.Float64s(ds)
	sort.Float64s(cs)
	var e est
	for i, q := range []float64{0.25, 0.5, 0.75} {
		e.dur[i] = time.Duration(math.Round(quantile(ds, q)))
		e.cost[i] = quantile(cs, q)
	}
	return e
}

// history samples of a project: its ended packages, integrations and joins (done) in plan runs other than self,
// ended in [at-forecastWindow, at).
func samplesOf(lines []*HistoryLine, self, project string, at time.Time) (pkgs, integs, joins []sample) {
	return endedSamples(lines, self, at, core.RunKindPlan, func(l *HistoryLine) bool { return l.Project == project })
}

// endedSamples is the ended packages, integrations and joins (done) of the runs of kind other than self that keep
// accepts, ended in [at-forecastWindow, at). A land run's pull requests come back as packages,
// and so does a package named "join-<k>" of a run with batches.
func endedSamples(lines []*HistoryLine, self string, at time.Time, kind string, keep func(*HistoryLine) bool) (pkgs, integs, joins []sample) {
	from := at.Add(-forecastWindow)
	for _, l := range lines {
		if l.ID == self || !keep(l) || core.RunKind(l.Prefix) != kind {
			continue
		}
		inGraph := graphOf(l) != nil
		for i := range l.Packages {
			p := &l.Packages[i]
			if !pkgDone(p.Verdict) || p.Duration <= 0 {
				continue
			}
			t := p.Ended
			if t.IsZero() {
				t = l.Ended
			}
			if t.IsZero() || t.Before(from) || !t.Before(at) {
				continue
			}
			s := sample{id: p.ID, ended: t, model: p.Model, effort: p.Effort, class: p.Class, project: l.Project, typ: p.Type,
				dur: p.Duration, cost: p.Usage.CostUSD, graph: inGraph}
			_, join := core.JoinOf(p.ID)
			switch {
			case isIntegration(p.ID):
				integs = append(integs, s)
			case join && inGraph:
				joins = append(joins, s)
			default:
				pkgs = append(pkgs, s)
			}
		}
	}
	return pkgs, integs, joins
}

// graphOf is what each package of a graph run waits on (v2.33); nil for a run with batches.
func graphOf(l *HistoryLine) map[core.PackageID][]core.PackageID {
	g := l.Graph
	if g == nil {
		return nil
	}
	out := make(map[core.PackageID][]core.PackageID, len(g))
	for id, after := range g {
		ids := make([]core.PackageID, len(after))
		for i, a := range after {
			ids[i] = core.PackageID(a)
		}
		out[core.PackageID(id)] = ids
	}
	return out
}

// fcGraph is what the forecast of a graph run needs beyond its items (v2.33); nil for a run with batches.
type fcGraph struct {
	after   map[core.PackageID][]core.PackageID
	waiting []core.PackageID // done and waiting for their merge
	joins   []sample         // the project's past joins
}

// lay is how long items, all packages, take when the ith takes durs[i], and in how many merges.
// The done and the running ones come first: of equal scores the first starts first.
func (g *fcGraph) lay(items []fcItem, durs []time.Duration, lanes int, merge time.Duration) (time.Duration, int, error) {
	var nodes []graph.Node
	est := map[core.PackageID]time.Duration{}
	for _, id := range g.waiting {
		nodes = append(nodes, graph.Node{ID: id})
	}
	for _, running := range []bool{true, false} {
		for i, it := range items {
			if it.running == running {
				nodes = append(nodes, graph.Node{ID: it.id, After: g.after[it.id]})
				est[it.id] = durs[i]
			}
		}
	}
	return layGraph(nodes, est, lanes, merge)
}

// forecastOf is the forecast of items at time at, laid over lanes (0: all of a batch at once), with spent
// already spent. A graph run (g not nil) is laid out by what its packages wait on instead. It also returns each
// item's estimate, in the order of items.
func forecastOf(pkgs, integs []sample, g *fcGraph, project string, at time.Time, items []fcItem, lanes int, spent float64) (core.Forecast, []est) {
	f := core.Forecast{Remaining: len(items), Finish: at, FinishLow: at, FinishHigh: at, Cost: spent, CostLow: spent, CostHigh: spent}
	if len(items) == 0 && (g == nil || len(g.waiting) == 0) {
		return f, nil
	}
	if len(pkgs) < forecastMin {
		f.Finish, f.FinishLow, f.FinishHigh = time.Time{}, time.Time{}, time.Time{}
		f.Cost, f.CostLow, f.CostHigh = 0, 0, 0
		day := at.UTC().Format("2 January 2006")
		switch len(pkgs) {
		case 0:
			f.Reason = fmt.Sprintf("no package of %s ended in the 90 days before %s; a forecast needs at least %d", project, day, forecastMin)
		case 1:
			f.Reason = fmt.Sprintf("only 1 package of %s ended in the 90 days before %s; a forecast needs at least %d", project, day, forecastMin)
		default:
			f.Reason = fmt.Sprintf("only %d packages of %s ended in the 90 days before %s; a forecast needs at least %d", len(pkgs), project, day, forecastMin)
		}
		return f, nil
	}
	used := map[int]bool{}   // indices into pkgs
	usedInteg := len(integs) // every integration sample is used when one is
	all := estOf(pkgs)
	var integ est
	if len(integs) > 0 {
		integ = estOf(integs)
	}
	ests := make([]est, len(items))
	anyInteg := false
	for i, it := range items {
		if it.integ {
			ests[i], anyInteg = integ, true
			continue
		}
		var match []sample
		var idx []int
		for j, s := range pkgs {
			if same(it.model, s.model) && same(it.effort, s.effort) && same(it.class, s.class) {
				match = append(match, s)
				idx = append(idx, j)
			}
		}
		if len(match) >= forecastMin {
			ests[i] = estOf(match)
			for _, j := range idx {
				used[j] = true
			}
			continue
		}
		ests[i] = all
		for j := range pkgs {
			used[j] = true
		}
	}
	f.Basis = len(used)
	if g != nil && len(g.joins) > 0 {
		f.Basis += len(g.joins)
	} else if g != nil && graphPackages(pkgs) == 0 {
		anyInteg = true // a join takes a part of an integration
	}
	if anyInteg {
		f.Basis += usedInteg
	}
	batches := map[int][]int{}
	var order []int
	for i, it := range items {
		if _, ok := batches[it.batch]; !ok {
			order = append(order, it.batch)
		}
		batches[it.batch] = append(batches[it.batch], i)
	}
	sort.Ints(order)
	var join est
	if g != nil {
		order, join = []int{1}, joinOf(g.joins, graphPackages(pkgs), integ) // one batch, also when only merges are left
	}
	var total [3]time.Duration
	var cost [3]float64
	for k := 0; k < 3; k++ {
		for _, b := range order {
			var lane []time.Duration
			var laid []fcItem // whose durations lane has
			var after time.Duration
			for _, i := range batches[b] {
				it, d := items[i], ests[i].dur[k]
				c := ests[i].cost[k]
				if it.running {
					d = rest(ests[i].dur, k, it.elapsed)
					c = max(c-it.spent, 0)
				}
				cost[k] += c
				if it.integ {
					after += d
				} else {
					lane, laid = append(lane, d), append(laid, it)
				}
			}
			if g == nil {
				total[k] += layOut(lane, lanes) + after
				continue
			}
			wall, merges, err := g.lay(laid, lane, lanes, join.dur[k])
			if err != nil {
				return core.Forecast{Remaining: len(items), Reason: "no forecast: " + err.Error()}, nil
			}
			total[k] = wall + after
			cost[k] += float64(merges) * join.cost[k]
			if k > 0 { // longer packages can come out in a luckier order
				total[k] = max(total[k], total[k-1])
			}
		}
	}
	f.Finish, f.FinishLow, f.FinishHigh = at.Add(total[1]), at.Add(total[0]), at.Add(total[2])
	f.Cost, f.CostLow, f.CostHigh = spent+cost[1], spent+cost[0], spent+cost[2]
	return f, ests
}

// rest is what is left of a running package's duration of quartile k (0 low, 1 median, 2 high) after it ran
// elapsed: the quartile minus the time run; once it has run past its median, the third quartile minus the
// time run, for the low and the median alike. Never less than a minute.
func rest(dur [3]time.Duration, k int, elapsed time.Duration) time.Duration {
	d := dur[k]
	if elapsed > dur[1] {
		d = max(d, dur[2])
	}
	return max(d-elapsed, restMin)
}

// notPast keeps an active run's forecast out of the past: a finish not after now becomes now plus a minute
// and the forecast says it is overdue; a low or high not after now becomes now plus a minute too.
func notPast(f core.Forecast, now time.Time) core.Forecast {
	if f.Finish.IsZero() {
		return f
	}
	least := now.Add(restMin)
	if !f.Finish.After(now) {
		f.Finish, f.Reason, f.Overdue = least, ForecastOverdue, true
	}
	if !f.FinishLow.After(now) {
		f.FinishLow = least
	}
	if !f.FinishHigh.After(now) {
		f.FinishHigh = least
	}
	return f
}

// same reports whether a sample's value matches an item's; an item's empty value matches any.
func same(item, s string) bool { return item == "" || item == s }

// layOut is how long durations take over lanes, longest first, each to the lane free first (0 lanes: all at
// once).
func layOut(ds []time.Duration, lanes int) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	if lanes <= 0 || lanes > len(ds) {
		lanes = len(ds)
	}
	sorted := append([]time.Duration(nil), ds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] > sorted[j] })
	load := make([]time.Duration, lanes)
	for _, d := range sorted {
		k := 0
		for i := range load {
			if load[i] < load[k] {
				k = i
			}
		}
		load[k] += d
	}
	var most time.Duration
	for _, v := range load {
		most = max(most, v)
	}
	return most
}

// startItems is everything of a run as at its start: every package not held, and one integration per batch
// of a plan run.
func startItems(l *HistoryLine) []fcItem {
	var items []fcItem
	batches := map[int]bool{}
	for _, p := range l.Packages {
		if isIntegration(p.ID) || p.Verdict == core.PkgHeld {
			continue
		}
		items = append(items, fcItem{id: p.ID, batch: p.Batch, model: p.Model, effort: p.Effort, class: p.Class})
		batches[p.Batch] = true
	}
	if core.RunKind(l.Prefix) == core.RunKindPlan {
		for b := range batches {
			items = append(items, fcItem{id: core.IntegrationPkg(b), batch: b, integ: true})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].batch < items[j].batch })
	return items
}

// nowItems is what of an active run has not ended at now.
func nowItems(l *HistoryLine, now time.Time) []fcItem {
	var items []fcItem
	integ := map[int]*HistoryPkg{}
	batches := map[int]bool{}
	for i := range l.Packages {
		p := &l.Packages[i]
		if isIntegration(p.ID) {
			integ[core.IntegrationBatch(p.ID)] = p
			continue
		}
		batches[p.Batch] = true
		if ended(p.Verdict) {
			continue
		}
		it := fcItem{id: p.ID, batch: p.Batch, model: p.Model, effort: p.Effort, class: p.Class, spent: p.Usage.CostUSD}
		if p.Verdict == core.PkgRunning && !p.Started.IsZero() {
			it.running, it.elapsed = true, now.Sub(p.Started)
		}
		items = append(items, it)
	}
	if core.RunKind(l.Prefix) == core.RunKindPlan {
		for b := range batches {
			it := fcItem{id: core.IntegrationPkg(b), batch: b, integ: true}
			if p := integ[b]; p != nil {
				if ended(p.Verdict) {
					continue
				}
				if !p.Started.IsZero() {
					it.running, it.elapsed, it.spent = true, now.Sub(p.Started), p.Usage.CostUSD
				}
			}
			items = append(items, it)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].batch < items[j].batch })
	return items
}

// graphItems is what of the graph run of l can still run: at its start with st nil, else at now, with the packages
// that wait for their merge. A package that is held, or that ended without being done, does not run and neither
// does what waits on it; the run then ends stopped, without its finishing session (v2.33 SPEC G2).
func graphItems(l *HistoryLine, after map[core.PackageID][]core.PackageID, st *core.RunState, now time.Time) ([]fcItem, []core.PackageID) {
	stuck := map[core.PackageID]bool{}
	var pkgs []*HistoryPkg
	finish := fcItem{id: core.IntegrationPkg(1), batch: 1, integ: true}
	var over bool // the finishing session is
	for i := range l.Packages {
		p := &l.Packages[i]
		if isIntegration(p.ID) {
			if st != nil && !p.Started.IsZero() {
				finish.running, finish.elapsed, finish.spent = true, now.Sub(p.Started), p.Usage.CostUSD
			}
			over = st != nil && ended(p.Verdict)
			continue
		}
		if _, join := core.JoinOf(p.ID); join {
			continue
		}
		pkgs = append(pkgs, p)
		if p.Verdict == core.PkgHeld || st != nil && ended(p.Verdict) && !pkgDone(p.Verdict) {
			stuck[p.ID] = true
		}
	}
	for more := true; more; {
		more = false
		for _, p := range pkgs {
			if !stuck[p.ID] && slices.ContainsFunc(after[p.ID], func(id core.PackageID) bool { return stuck[id] }) {
				stuck[p.ID], more = true, true
			}
		}
	}
	var items []fcItem
	var waiting []core.PackageID
	for _, p := range pkgs {
		if stuck[p.ID] {
			continue
		}
		it := fcItem{id: p.ID, batch: 1, model: p.Model, effort: p.Effort, class: p.Class}
		if st != nil {
			if pkgDone(p.Verdict) {
				if s := st.Pkg(p.ID); s == nil || !s.Merged {
					waiting = append(waiting, p.ID)
				}
				continue
			}
			it.spent = p.Usage.CostUSD
			if p.Verdict == core.PkgRunning && !p.Started.IsZero() {
				it.running, it.elapsed = true, now.Sub(p.Started)
			}
		}
		items = append(items, it)
	}
	if len(stuck) == 0 && !over {
		items = append(items, finish)
	}
	return items, waiting
}

// History is every line of the history, in the order of the file.
func (s *Store) History() ([]HistoryLine, error) {
	h, err := s.readHistory()
	if err != nil {
		return nil, err
	}
	out := make([]HistoryLine, 0, len(h.order))
	for _, id := range h.order {
		out = append(out, h.byID[id])
	}
	return out, nil
}

// historyLines is every line of h, in the order of the file.
func historyLines(h history) []*HistoryLine {
	out := make([]*HistoryLine, 0, len(h.order))
	for _, id := range h.order {
		l := h.byID[id]
		out = append(out, &l)
	}
	return out
}

// forecastAtStart is the forecast of the run of l as at its start, from the history before it.
func forecastAtStart(l *HistoryLine, lines []*HistoryLine) (core.Forecast, []fcItem, []est) {
	pkgs, integs, joins := samplesOf(lines, l.ID, l.Project, l.Started)
	var g *fcGraph
	var items []fcItem
	if after := graphOf(l); after != nil {
		g = &fcGraph{after: after, joins: joins}
		items, _ = graphItems(l, after, nil, l.Started)
	} else {
		items = startItems(l)
	}
	f, ests := forecastOf(pkgs, integs, g, l.Project, l.Started, items, l.Max, 0)
	return f, items, ests
}

// atStart writes into a run's line its forecast as at its start, and each package's part of it.
func atStart(l *HistoryLine, h history) {
	if core.RunKind(l.Prefix) != core.RunKindPlan || l.Started.IsZero() {
		return
	}
	f, items, ests := forecastAtStart(l, historyLines(h))
	l.Forecast = f
	if ests == nil {
		return
	}
	at := map[core.PackageID]est{}
	for i, it := range items {
		at[it.id] = ests[i]
	}
	for i := range l.Packages {
		if e, ok := at[l.Packages[i].ID]; ok {
			l.Packages[i].ForecastCost, l.Packages[i].ForecastDuration = e.cost[1], e.dur[1]
		}
	}
}

// Forecast is the expected finish and cost of a run: now, for an active run; as at its start, for an ended
// one. Both rest only on history that ended before that moment. An active run's finish is now plus what is
// left, never in the past (Reason ForecastOverdue when it would have been).
func (q query) Forecast(id string) (core.Forecast, error) {
	var l HistoryLine
	if dir, _ := q.s.findRun(id); dir != "" {
		var err error
		if l, err = q.s.lineOfFolder(dir); err != nil {
			return core.Forecast{}, fmt.Errorf("forecast of run %s: %w", id, err)
		}
	}
	h, err := q.s.readHistory()
	if err != nil {
		return core.Forecast{}, err
	}
	if l.ID == "" {
		var ok bool
		if l, ok = h.byID[id]; !ok {
			return core.Forecast{}, fmt.Errorf("forecast: run %s is unknown; see `wavego status --all`", id)
		}
	}
	lines := historyLines(h)
	if !l.Ended.IsZero() || finished(l.Status) {
		f, _, _ := forecastAtStart(&l, lines)
		return f, nil
	}
	now := q.s.opt.Clock.Now()
	pkgs, integs, joins := samplesOf(lines, l.ID, l.Project, now)
	var g *fcGraph
	var items []fcItem
	if after := graphOf(&l); after != nil {
		r, err := q.s.OpenRun(id) // its line does not say which packages are merged
		if err != nil {
			return core.Forecast{}, fmt.Errorf("forecast of run %s: %w", id, err)
		}
		st, err := r.State()
		if err != nil {
			return core.Forecast{}, fmt.Errorf("forecast of run %s: %w", id, err)
		}
		g = &fcGraph{after: after, joins: joins}
		items, g.waiting = graphItems(&l, after, &st, now)
	} else {
		items = nowItems(&l, now)
	}
	f, _ := forecastOf(pkgs, integs, g, l.Project, now, items, l.Max, l.Usage.CostUSD)
	return notPast(f, now), nil
}
