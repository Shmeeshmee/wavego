package store

import (
	"fmt"
	"sort"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// The rules of the estimate (v2.21 SPEC E1).
const (
	estimateMin = 5 // the fewest matching past packages an item's estimate rests on
	landMin     = 3 // the fewest past lands a land estimate rests on
)

// landDefault is the low, middle and high land duration per pull request with fewer than landMin past lands.
var landDefault = [3]time.Duration{15 * time.Minute, 20 * time.Minute, 40 * time.Minute}

// ShapeOf is the shape of plan p for an estimate (v2.21 SPEC E1): every package with its model and effort (its
// own, else the plan's header; empty matches any) and its type (the type column, else "# type:"), in its
// batch; a plan without "# batch:" lines is one batch of every package. PRs is 1 for "pr: plan", one per
// batch for "pr: batch", 0 otherwise. lanes is the session limit.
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
	switch p.PR {
	case core.PRPlan:
		s.PRs = 1
	case core.PRBatch:
		s.PRs = s.Batches
	}
	return s
}

// estHistory is the history an estimate at a moment rests on: every project's ended packages, integrations
// and lands of the forecastWindow before it.
type estHistory struct {
	pkgs, integs, lands []sample
	err                 error
}

func (s *Store) estHistory(at time.Time) estHistory {
	h, err := s.readHistory()
	if err != nil {
		return estHistory{err: err}
	}
	lines := historyLines(h)
	all := func(*HistoryLine) bool { return true }
	var e estHistory
	e.pkgs, e.integs = endedSamples(lines, "", at, core.RunKindPlan, all)
	e.lands, _ = endedSamples(lines, "", at, core.RunKindLand, all)
	return e
}

// planEst is a plan's estimate without its lands, with the indexes into pkgs and integs of the samples it
// rests on.
type planEst struct {
	core.Estimate
	used, usedInteg map[int]bool
}

// plan estimates shape sh (v2.21 SPEC E1). Each package rests on the past packages of its project with the
// same model, effort and type (an empty field matches any); with fewer than estimateMin of them, on those of
// every project with the same model and type, and the estimate is "from all projects"; with fewer there too
// the estimate has no numbers and names the fewest any package found. Every batch adds one integration from
// the project's past integrations (every project's when the project has none, nothing when nobody has).
func (e estHistory) plan(sh core.PlanShape) planEst {
	out := planEst{used: map[int]bool{}, usedInteg: map[int]bool{}}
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
			used: map[int]bool{}, usedInteg: map[int]bool{}}
	}
	var integ est
	var integIdx []int
	for j, s := range e.integs {
		if s.project == sh.Project {
			integIdx = append(integIdx, j)
		}
	}
	if len(integIdx) == 0 {
		for j := range e.integs {
			integIdx = append(integIdx, j)
		}
	}
	if len(integIdx) > 0 {
		ss := make([]sample, len(integIdx))
		for k, j := range integIdx {
			ss[k] = e.integs[j]
			out.usedInteg[j] = true
		}
		integ = estOf(ss)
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
	out.Basis = len(out.used) + len(out.usedInteg)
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
	used, usedInteg := map[int]bool{}, map[int]bool{}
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
	total.Basis = len(used) + len(usedInteg)
	return per, total
}

var _ core.Estimator = (*Store)(nil)
