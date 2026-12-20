package store

import (
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// estimateNotBuilt is the reason of the stub estimates, until the estimator is built (v2.21).
const estimateNotBuilt = "not built yet"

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

// EstimatePlan is the estimate of a plan's shape at time at. Stub until the estimator is built.
func (s *Store) EstimatePlan(sh core.PlanShape, at time.Time) core.Estimate {
	return core.Estimate{None: estimateNotBuilt}
}

// EstimateFlow is the estimate of each plan of a flow and of the flow at time at. Stub until the estimator is
// built.
func (s *Store) EstimateFlow(plans []core.PlanShape, lanes [][]int, at time.Time) ([]core.Estimate, core.Estimate) {
	per := make([]core.Estimate, len(plans))
	for i := range per {
		per[i] = core.Estimate{None: estimateNotBuilt}
	}
	return per, core.Estimate{None: estimateNotBuilt}
}

var _ core.Estimator = (*Store)(nil)
