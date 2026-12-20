package store

import (
	"math"
	"sort"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// FewPackages is the fewest packages a row of Insights.Models needs not to be marked few (v1.7 SPEC §5).
const FewPackages = 5

// ContextTop is the most rows Insights.Context keeps, the most expensive first; the medians count every row.
const ContextTop = 50

// endedVerdict reports whether a package's verdict is final: done, failed, left or interrupted.
func endedVerdict(v string) bool {
	switch v {
	case core.PkgDone, core.PkgFailed, core.PkgLeft, core.PkgInterrupted:
		return true
	}
	return false
}

// firstTime reports whether a package finished on its first session (v1.7 SPEC §5): one session (no resume, no
// second start), no failed check, verdict done. An integration session finished first time when its first
// session ended done (SPEC §8): one session and verdict done; its checks do not count.
func firstTime(p *HistoryPkg) bool {
	if p.Sessions != 1 || p.Verdict != core.PkgDone {
		return false
	}
	if isIntegration(p.ID) {
		return true
	}
	for _, c := range p.Checks {
		if !c.OK {
			return false
		}
	}
	return true
}

// perTurn is the context a package's sessions carried per turn: (cache read + input) / turns.
func perTurn(p *HistoryPkg) int64 {
	if p.Turns <= 0 {
		return 0
	}
	return (p.Usage.CacheRead + p.Usage.Input) / int64(p.Turns)
}

// modelKey groups Insights.Models.
type modelKey struct{ model, typ string }

// modelAcc collects one row of Insights.Models.
type modelAcc struct {
	n, first int
	costs    []float64
	dur      time.Duration
	turns    int
}

// judge adds to in what v1.7 SPEC §5 asks to judge models and context by: Models (the packages of plan runs
// that ended in [from, to) with turns, integrations included, by model and type), Context (every package
// placed in the range with turns, the most expensive ContextTop), both medians, and ContextUnknown (the
// packages placed in the range that ran and ended without turns: lines older than v1.7). A package is placed by its
// end, like the other package insights.
func judge(in *core.Insights, es []entry, from, to time.Time) {
	acc := map[modelKey]*modelAcc{}
	var ctx []core.ContextRow
	for i := range es {
		l := &es[i].HistoryLine
		for j := range l.Packages {
			p := &l.Packages[j]
			if !within(pkgTime(l, p), from, to) {
				continue
			}
			if p.Turns <= 0 {
				ran := p.Sessions > 0 || p.Usage.CostUSD != 0 || p.Duration != 0
				if ran && (endedVerdict(p.Verdict) || !p.Ended.IsZero()) { // not one whose first session still runs
					in.ContextUnknown++
				}
				continue
			}
			typ := pkgType(p)
			ctx = append(ctx, core.ContextRow{Run: l.ID, Project: l.Project, Pkg: p.ID, Model: p.Model, Type: typ,
				Turns: p.Turns, PerTurn: perTurn(p), Cost: p.Usage.CostUSD})
			if l.Kind != core.RunKindPlan || !endedVerdict(p.Verdict) {
				continue
			}
			k := modelKey{p.Model, typ}
			a := acc[k]
			if a == nil {
				a = &modelAcc{}
				acc[k] = a
			}
			a.n++
			if firstTime(p) {
				a.first++
			}
			a.costs = append(a.costs, p.Usage.CostUSD)
			a.dur += p.Duration
			a.turns += p.Turns
		}
	}
	for k, a := range acc {
		var sum float64
		for _, c := range a.costs {
			sum += c
		}
		n := float64(a.n)
		in.Models = append(in.Models, core.ModelStat{Model: k.model, Type: k.typ, Packages: a.n,
			FirstTime: float64(a.first) / n, CostMean: sum / n, CostMedian: medianOf(a.costs),
			DurationMean: a.dur / time.Duration(a.n), TurnsMean: float64(a.turns) / n, Few: a.n < FewPackages})
	}
	sort.Slice(in.Models, func(i, j int) bool {
		a, b := in.Models[i], in.Models[j]
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		if (a.Type == "") != (b.Type == "") { // "no type" last
			return b.Type == ""
		}
		return a.Type < b.Type
	})
	if len(ctx) == 0 {
		return
	}
	per, turns := make([]float64, len(ctx)), make([]float64, len(ctx))
	for i, r := range ctx {
		per[i], turns[i] = float64(r.PerTurn), float64(r.Turns)
	}
	in.ContextMedian = int64(math.Round(medianOf(per)))
	in.TurnsMedian = int(math.Round(medianOf(turns)))
	sort.SliceStable(ctx, func(i, j int) bool {
		a, b := ctx[i], ctx[j]
		if a.Cost != b.Cost {
			return a.Cost > b.Cost
		}
		if a.Run != b.Run {
			return a.Run > b.Run
		}
		return a.Pkg < b.Pkg
	})
	if len(ctx) > ContextTop {
		ctx = ctx[:ContextTop]
	}
	in.Context = ctx
}
