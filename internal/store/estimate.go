package store

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/graph"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// The rules of the estimate (v2.21 SPEC E1).
const (
	estimateMin = 5 // the fewest matching past packages an item's estimate rests on
	landMin     = 3 // the fewest past lands a land estimate rests on

	joinPart       = 3                // a merge takes this part of an integration while there is no past graph run
	packageDefault = 10 * time.Minute // a package's time when nothing of its plan has a sample (v2.33 SPEC G4)
)

// landDefault is the low, middle and high land duration per pull request with fewer than landMin past lands.
var landDefault = [3]time.Duration{15 * time.Minute, 20 * time.Minute, 40 * time.Minute}

// ShapeOf is the shape of plan p for an estimate (v2.21 SPEC E1): every package with its model and effort (its
// own, else the plan's header; empty matches any) and its type (the type column, else "# type:"), in its
// batch; a plan without "# batch:" lines is one batch of every package. PRs is 1 for "pr: plan", one per
// batch for "pr: batch", 0 otherwise. lanes is the session limit. In a graph plan, which is one batch, each
// package also says what it waits on (v2.33).
func ShapeOf(p *core.Plan, project string, lanes int) core.PlanShape {
	s := core.PlanShape{Project: project, Lanes: lanes}
	if p == nil {
		return s
	}
	batches := p.Batches
	if len(batches) == 0 && len(p.Packages) > 0 {
		all := make([]core.PackageID, len(p.Packages))
		for i, pk := range p.Packages {
			all[i] = pk.ID
		}
		batches = [][]core.PackageID{all}
	}
	for b, ids := range batches {
		for _, id := range ids {
			set := p.Resolve(id, core.Settings{})
			s.Items = append(s.Items, core.EstimateItem{Model: set.Model, Effort: set.Effort, Type: plan.TypeOf(p, id), Batch: b})
		}
	}
	s.Batches = len(batches)
	if p.Graph {
		s.Graph = true
		index := map[core.PackageID]int{}
		for _, ids := range batches {
			for _, id := range ids {
				index[id] = len(index)
			}
		}
		for id, i := range index {
			pk, _ := p.Package(id)
			for _, a := range pk.After {
				if j, ok := index[a]; ok {
					s.Items[i].After = append(s.Items[i].After, j)
				}
			}
		}
	}
	switch p.PR {
	case core.PRPlan:
		s.PRs = 1
	case core.PRBatch:
		s.PRs = s.Batches
	}
	return s
}

// estHistory is the history an estimate at a moment rests on: every project's ended packages, integrations,
// joins and lands of the forecastWindow before it.
type estHistory struct {
	pkgs, integs, joins, lands []sample
	err                        error
}

func (s *Store) estHistory(at time.Time) estHistory {
	h, err := s.readHistory()
	if err != nil {
		return estHistory{err: err}
	}
	lines := historyLines(h)
	all := func(*HistoryLine) bool { return true }
	var e estHistory
	e.pkgs, e.integs, e.joins = endedSamples(lines, "", at, core.RunKindPlan, all)
	e.lands, _, _ = endedSamples(lines, "", at, core.RunKindLand, all)
	return e
}

// planEst is a plan's estimate without its lands, with the indexes into pkgs, integs and joins of the
// samples it rests on.
type planEst struct {
	core.Estimate
	used, usedInteg, usedJoin map[int]bool
}

// plan estimates shape sh (v2.21 SPEC E1). Each package rests on the past packages of its project with the
// same model, effort and type (an empty field matches any); with fewer than estimateMin of them, on those of
// every project with the same model and type, and the estimate is "from all projects"; with fewer there too
// the estimate has no numbers and names the fewest any package found. Every batch adds one integration from
// the project's past integrations (every project's when the project has none, nothing when nobody has).
// A graph plan is laid out by what its packages wait on: every merge takes its part of a join (joinOf), and one integration
// at the end stands for the finishing session (v2.33).
func (e estHistory) plan(sh core.PlanShape) planEst {
	out := planEst{used: map[int]bool{}, usedInteg: map[int]bool{}, usedJoin: map[int]bool{}}
	if e.err != nil {
		out.None = "no estimate: " + e.err.Error()
		return out
	}
	if len(sh.Items) == 0 {
		out.None = "no estimate: the plan has no packages"
		return out
	}
	out.From = core.EstimateFromProject
	ests := make([]est, len(sh.Items))
	fewest := -1
	for i, it := range sh.Items {
		var here, wide []int
		for j, s := range e.pkgs {
			if !same(it.Model, s.model) || !same(it.Type, s.typ) {
				continue
			}
			wide = append(wide, j)
			if s.project == sh.Project && same(it.Effort, s.effort) {
				here = append(here, j)
			}
		}
		idx := here
		if len(here) < estimateMin {
			idx = wide
			out.From = core.EstimateFromAll
		}
		if len(idx) < estimateMin {
			if fewest < 0 || len(idx) < fewest {
				fewest = len(idx)
			}
			continue
		}
		ss := make([]sample, len(idx))
		for k, j := range idx {
			ss[k] = e.pkgs[j]
			out.used[j] = true
		}
		ests[i] = estOf(ss)
	}
	if fewest >= 0 {
		return planEst{Estimate: core.Estimate{None: fmt.Sprintf("not enough past packages to estimate (%d found)", fewest)},
			used: map[int]bool{}, usedInteg: map[int]bool{}, usedJoin: map[int]bool{}}
	}
	integ, integIdx := ofProject(e.integs, sh.Project)
	for _, j := range integIdx {
		out.usedInteg[j] = true
	}
	if sh.Graph {
		// Joins and the packages they were for come from the same runs: the project's graph runs, else everybody's.
		var joins []sample
		packages := graphPackages(ofOne(e.pkgs, sh.Project))
		own := packages > 0 || len(ofOne(e.joins, sh.Project)) > 0
		if !own {
			packages = graphPackages(e.pkgs)
		}
		for j, s := range e.joins {
			if !own || s.project == sh.Project {
				joins = append(joins, s)
				out.usedJoin[j] = true
			}
		}
		if err := out.layGraph(sh, ests, integ, joinOf(joins, packages, integ)); err != nil {
			return planEst{Estimate: core.Estimate{None: "no estimate: " + err.Error()}}
		}
		out.Basis = out.basis()
		return out
	}
	batches := map[int][]int{}
	var order []int
	for i, it := range sh.Items {
		if _, ok := batches[it.Batch]; !ok {
			order = append(order, it.Batch)
		}
		batches[it.Batch] = append(batches[it.Batch], i)
	}
	sort.Ints(order)
	for k := 0; k < 3; k++ {
		for _, b := range order {
			var lane []time.Duration
			for _, i := range batches[b] {
				lane = append(lane, ests[i].dur[k])
				out.Cost[k] += ests[i].cost[k]
			}
			out.Wall[k] += layOut(lane, sh.Lanes) + integ.dur[k]
			out.Cost[k] += integ.cost[k]
		}
	}
	out.Basis = out.basis()
	return out
}

// basis is how many past sessions the estimate rests on.
func (p *planEst) basis() int { return len(p.used) + len(p.usedInteg) + len(p.usedJoin) }

// layGraph fills in the wall time and the cost of a graph shape whose packages take ests.
func (p *planEst) layGraph(sh core.PlanShape, ests []est, integ, join est) error {
	name := func(i int) core.PackageID { return core.PackageID(strconv.Itoa(i)) }
	nodes := make([]graph.Node, len(sh.Items))
	for i, it := range sh.Items {
		nodes[i].ID = name(i)
		for _, j := range it.After {
			nodes[i].After = append(nodes[i].After, name(j))
		}
	}
	for k := range 3 {
		durs := map[core.PackageID]time.Duration{}
		for i := range ests {
			durs[name(i)] = ests[i].dur[k]
			p.Cost[k] += ests[i].cost[k]
		}
		wall, merges, err := layGraph(nodes, durs, sh.Lanes, join.dur[k])
		if err != nil {
			return err
		}
		p.Wall[k] = wall + integ.dur[k]
		p.Cost[k] += float64(merges)*join.cost[k] + integ.cost[k]
		if k > 0 { // longer packages can come out in a luckier order
			p.Wall[k] = max(p.Wall[k], p.Wall[k-1])
		}
	}
	return nil
}

// layGraph is how long the nodes take over lanes when each merge takes merge (graph.Simulate), and how many
// merges that makes. What a node waits on that is not among the nodes is merged already.
func layGraph(nodes []graph.Node, durs map[core.PackageID]time.Duration, lanes int, merge time.Duration) (time.Duration, int, error) {
	in := map[core.PackageID]bool{}
	for _, n := range nodes {
		in[n.ID] = true
	}
	left := make([]graph.Node, len(nodes))
	for i, n := range nodes {
		left[i].ID = n.ID
		for _, id := range n.After {
			if in[id] {
				left[i].After = append(left[i].After, id)
			}
		}
	}
	g, err := graph.New(left)
	if err != nil {
		return 0, 0, err
	}
	total, start := g.Simulate(durs, lanes, merge)
	// A merge takes every package that ended by the time it begins, as Simulate has it.
	ends := make([]time.Duration, 0, len(start))
	for id, at := range start {
		ends = append(ends, at+max(durs[id], 0))
	}
	sort.Slice(ends, func(i, j int) bool { return ends[i] < ends[j] })
	merges := 0
	var free time.Duration // when the merge before is over
	for i := 0; i < len(ends); merges++ {
		begin := max(free, ends[i])
		for i < len(ends) && ends[i] <= begin {
			i++
		}
		free = begin + max(merge, 0)
	}
	return total, merges, nil
}

// ofProject is the quartiles of the samples of project, or of every sample when it has none, with the indexes
// of those used.
func ofProject(ss []sample, project string) (est, []int) {
	var own, all []int
	for j, s := range ss {
		all = append(all, j)
		if s.project == project {
			own = append(own, j)
		}
	}
	if len(own) == 0 {
		own = all
	}
	if len(own) == 0 {
		return est{}, nil
	}
	return estOf(pick(ss, own)), own
}

// pick is the samples at the indexes idx.
func pick(ss []sample, idx []int) []sample {
	out := make([]sample, len(idx))
	for k, j := range idx {
		out[k] = ss[j]
	}
	return out
}

// joinOf is what one merge of a graph run is expected to add. wavego merges in code, which takes next to nothing; only
// some merges need a join session. So it is the quartiles of past joins times how many of them there were for each of
// packages, the packages done in the same past graph runs. No past graph run says how often: then a third of an
// integration stands for it (v2.33).
func joinOf(joins []sample, packages int, integ est) est {
	if len(joins) == 0 && packages > 0 {
		return est{}
	}
	e, share := integ, 1.0/joinPart
	if len(joins) > 0 {
		e, share = estOf(joins), min(1, float64(len(joins))/float64(max(packages, 1)))
	}
	for k := range 3 {
		e.dur[k] = time.Duration(float64(e.dur[k]) * share)
		e.cost[k] *= share
	}
	return e
}

// graphPackages is how many of ss are packages of graph runs.
func graphPackages(ss []sample) int {
	n := 0
	for _, s := range ss {
		if s.graph {
			n++
		}
	}
	return n
}

// ofOne is the samples of project.
func ofOne(ss []sample, project string) []sample {
	var out []sample
	for _, s := range ss {
		if s.project == project {
			out = append(out, s)
		}
	}
	return out
}

// PackageTimes is the median time of every package of plan p, from which a graph run scores what starts first
// (v2.33 SPEC G4). It rests on the history before at and on own, the packages of the run itself, of which those
// that are done count as samples. A package rests on the past packages of its project with the same model,
// effort and type (an empty field matches any); with fewer than forecastMin of them, on those of every project
// with the same model and type; with fewer there too, on what there is, its project's first. One without any
// takes the median of the plan's others, and packageDefault when no package has any.
func (s *Store) PackageTimes(p *core.Plan, project string, own []core.PkgState, at time.Time) map[core.PackageID]time.Duration {
	out := map[core.PackageID]time.Duration{}
	if p == nil {
		return out
	}
	var past []sample
	ends := map[core.PackageID]time.Time{}
	for i := range own {
		o := &own[i]
		d := o.Session.Total(at)
		if !pkgDone(o.Status) || d <= 0 {
			continue
		}
		set := p.Resolve(o.ID, core.Settings{})
		if o.Session.Model != "" {
			set.Model = o.Session.Model
		}
		if o.Session.Effort != "" {
			set.Effort = o.Session.Effort
		}
		past = append(past, sample{id: o.ID, project: project, model: set.Model, effort: set.Effort, typ: plan.TypeOf(p, o.ID), dur: d})
		ends[o.ID] = o.EndedAt
	}
	for _, sm := range s.estHistory(at).pkgs {
		// A resumed run has a history line from its last stop: its packages are not counted twice.
		if e, ok := ends[sm.id]; ok && sm.project == project && !e.IsZero() && e.Equal(sm.ended) {
			continue
		}
		past = append(past, sm)
	}
	var known []time.Duration
	var without []core.PackageID
	for _, pk := range p.Packages {
		set, typ := p.Resolve(pk.ID, core.Settings{}), plan.TypeOf(p, pk.ID)
		var here, wide []sample
		for _, sm := range past {
			if !same(set.Model, sm.model) || !same(typ, sm.typ) {
				continue
			}
			wide = append(wide, sm)
			if sm.project == project && same(set.Effort, sm.effort) {
				here = append(here, sm)
			}
		}
		use := here
		if len(here) < forecastMin && (len(wide) >= forecastMin || len(here) == 0) {
			use = wide
		}
		if len(use) == 0 {
			without = append(without, pk.ID)
			continue
		}
		out[pk.ID] = estOf(use).dur[1]
		known = append(known, out[pk.ID])
	}
	usual := packageDefault
	if len(known) > 0 {
		usual = median(known)
	}
	for _, id := range without {
		out[id] = usual
	}
	return out
}

// land is the low, middle and high duration and cost of one pull request's land in project: the quartiles of
// the project's past lands; landDefault and no cost with fewer than landMin.
func (e estHistory) land(project string) est {
	var ss []sample
	for _, s := range e.lands {
		if s.project == project {
			ss = append(ss, s)
		}
	}
	if len(ss) < landMin {
		return est{dur: landDefault}
	}
	return estOf(ss)
}

// EstimatePlan is the estimate of a plan's shape at time at, from the history that ended in the forecast
// window before it (v2.21 SPEC E1).
func (s *Store) EstimatePlan(sh core.PlanShape, at time.Time) core.Estimate {
	return s.estHistory(at).plan(sh).Estimate
}

// EstimateFlow is the estimate of each plan of a flow and of the flow at time at (v2.21 SPEC E1). Each plan's
// estimate adds its lands: one land per pull request it opens. Plans of a lane add up; the flow's wall time is
// the longest lane or the sum of every land, whichever is larger (lands go one at a time); costs add up. The
// flow has no numbers when one of its plans has none (the first such plan's reason); its basis counts each
// past package once, and it is "from all projects" when one of its plans is.
func (s *Store) EstimateFlow(plans []core.PlanShape, lanes [][]int, at time.Time) ([]core.Estimate, core.Estimate) {
	h := s.estHistory(at)
	per := make([]core.Estimate, len(plans))
	landsOf := make([][3]time.Duration, len(plans))
	var total core.Estimate
	used, usedInteg, usedJoin := map[int]bool{}, map[int]bool{}, map[int]bool{}
	for i, sh := range plans {
		pe := h.plan(sh)
		if pe.None == "" {
			l := h.land(sh.Project)
			for k := 0; k < 3; k++ {
				landsOf[i][k] = time.Duration(sh.PRs) * l.dur[k]
				pe.Wall[k] += landsOf[i][k]
				pe.Cost[k] += float64(sh.PRs) * l.cost[k]
				total.Cost[k] += pe.Cost[k]
			}
			for j := range pe.used {
				used[j] = true
			}
			for j := range pe.usedInteg {
				usedInteg[j] = true
			}
			for j := range pe.usedJoin {
				usedJoin[j] = true
			}
			if pe.From == core.EstimateFromAll || total.From == "" {
				total.From = pe.From
			}
		} else if total.None == "" {
			total.None = pe.None
		}
		per[i] = pe.Estimate
	}
	if total.None != "" {
		return per, core.Estimate{None: total.None}
	}
	if len(plans) == 0 {
		return per, core.Estimate{None: "no estimate: the flow has no plans"}
	}
	for k := 0; k < 3; k++ {
		var lands time.Duration
		for i := range plans {
			lands += landsOf[i][k]
		}
		longest := lands
		for _, lane := range lanes {
			var d time.Duration
			for _, i := range lane {
				if i >= 0 && i < len(per) {
					d += per[i].Wall[k]
				}
			}
			longest = max(longest, d)
		}
		total.Wall[k] = longest
	}
	total.Basis = len(used) + len(usedInteg) + len(usedJoin)
	return per, total
}

var _ core.Estimator = (*Store)(nil)
