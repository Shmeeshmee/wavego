package core

import "time"

// EstimateItem is one package of a plan as an estimate sees it: its resolved model and effort, its type ("":
// any) and its batch (0-based).
type EstimateItem struct {
	Model, Effort, Type string
	Batch               int
	After               []int // what it waits on, as indexes into PlanShape.Items; for a graph plan (v2.33)
}

// PlanShape is what an estimate needs of a plan (v2.21 SPEC E1).
type PlanShape struct {
	Project string
	Items   []EstimateItem
	Batches int
	Lanes   int  // the session limit
	PRs     int  // pull requests it opens (for a flow's lands)
	Graph   bool // a graph plan: Items wait on each other by After, not by batch (v2.33)
}

// Estimator estimates plans and flows from the history (v2.21 SPEC E1); store.Store implements it.
type Estimator interface {
	EstimatePlan(s PlanShape, at time.Time) Estimate
	// EstimateFlow estimates each plan and the flow. lanes holds, per lane and in order, indexes into plans.
	EstimateFlow(plans []PlanShape, lanes [][]int, at time.Time) (perPlan []Estimate, total Estimate)
}
