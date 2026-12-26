// Package startorder says how a plan whose packages wait on each other would run, before it runs: each
// package's estimate and score, the order they start in, the longest chain, how many can run at once, and what
// its owner should change (v2.33 SPEC G4, G5).
package startorder

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/graph"
	"github.com/Shmeeshmee/wavego/internal/models"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/store"
)

const (
	window     = 90 * 24 * time.Hour // how far back the history goes, as for forecasts
	largeTimes = 2                   // a package is large from this many times the median of the others
)

// Default is the estimate of a package when no package of the plan has past packages to estimate from.
const Default = 10 * time.Minute

// Order is a graph plan as it would run.
type Order struct {
	Graph    *graph.Graph
	Packages []core.Package // the run's, in the plan's order
	Est      map[core.PackageID]time.Duration
	Sampled  map[core.PackageID]bool // the estimate rests on past packages, not on the plan's others
	Score    map[core.PackageID]time.Duration
	Longest  []core.PackageID
	AtOnce   int // the most packages of which none waits on another
}

// Of is the order of the packages ids (nil: all) of graph plan p, estimated from the history lines runs as of at.
func Of(p *core.Plan, ids []core.PackageID, project string, runs []store.HistoryLine, at time.Time) (*Order, error) {
	sub := *p
	if ids != nil {
		sub.Packages = nil
		for _, pk := range p.Packages {
			if slices.Contains(ids, pk.ID) {
				sub.Packages = append(sub.Packages, pk)
			}
		}
	}
	g, err := graph.FromPlan(&sub)
	if err != nil {
		return nil, err
	}
	o := &Order{Graph: g, Packages: sub.Packages}
	o.Est, o.Sampled = estimates(&sub, project, runs, at)
	o.Score = g.Chain(o.Est, nil)
	o.Longest = g.Longest(o.Est, nil)
	o.AtOnce = o.widest()
	return o, nil
}

// estimates is how long each package takes: the median of the project's past packages with its model, effort and
// type (an empty one matches any); without any, of every project's with its model and type; without those too, the
// median of the plan's other estimates, else Default. One past package is enough, so that what ended in the run
// itself can change the order of the rest.
func estimates(p *core.Plan, project string, runs []store.HistoryLine, at time.Time) (map[core.PackageID]time.Duration, map[core.PackageID]bool) {
	est, sampled := map[core.PackageID]time.Duration{}, map[core.PackageID]bool{}
	same := func(want, got string) bool { return want == "" || want == got }
	past := ended(runs, at)
	var known []time.Duration
	for _, pk := range p.Packages {
		set, typ := p.Resolve(pk.ID, core.Settings{}), plan.TypeOf(p, pk.ID)
		var here, wide []time.Duration
		for _, s := range past {
			if !sameModel(set.Model, s.Model) || !same(typ, s.Type) {
				continue
			}
			wide = append(wide, s.Duration)
			if s.project == project && same(set.Effort, s.Effort) {
				here = append(here, s.Duration)
			}
		}
		if len(here) == 0 {
			here = wide
		}
		if len(here) > 0 {
			est[pk.ID], sampled[pk.ID] = median(here), true
			known = append(known, est[pk.ID])
		}
	}
	rest := Default
	if len(known) > 0 {
		rest = median(known)
	}
	for _, pk := range p.Packages {
		if !sampled[pk.ID] {
			est[pk.ID] = rest
		}
	}
	return est, sampled
}

// sameModel reports whether a session that ran on model ran counts for a package that asks for want: the same name,
// or the alias of the version that ran ("opus" for "claude-opus-5-5"). An empty want matches any.
func sameModel(want, ran string) bool {
	if want == "" || want == ran {
		return true
	}
	bare := func(name string) string { name, _, _ = strings.Cut(name, "["); return name }
	alias, _ := models.Pinned(bare(ran))
	return bare(want) == bare(ran) || bare(want) == alias
}

// WithRun is runs with the packages of the run of st, a run of plan p that goes on, that ended done until at, in the
// place of the line its last stop may have left.
func WithRun(runs []store.HistoryLine, st core.RunState, p *core.Plan, project string, at time.Time) []store.HistoryLine {
	own := store.HistoryLine{RunSummary: core.RunSummary{ID: st.ID, Project: project, Prefix: p.Prefix}}
	for _, b := range st.Batches {
		for _, pk := range b.Packages {
			if took := pk.Session.Total(at); pk.Status == core.PkgDone && took > 0 {
				own.Packages = append(own.Packages, store.HistoryPkg{ID: pk.ID, Model: pk.Session.Model, Effort: pk.Session.Effort,
					Type: plan.TypeOf(p, pk.ID), Verdict: core.PkgDone, Duration: took, Ended: at})
			}
		}
	}
	out := slices.DeleteFunc(slices.Clone(runs), func(l store.HistoryLine) bool { return l.ID == st.ID })
	return append(out, own)
}

type pastPkg struct {
	store.HistoryPkg
	project string
}

// ended is the packages of plan runs that ended well in the window before at, without wavego's own sessions.
func ended(runs []store.HistoryLine, at time.Time) []pastPkg {
	var out []pastPkg
	for _, l := range runs {
		if core.RunKind(l.Prefix) != core.RunKindPlan {
			continue
		}
		for _, p := range l.Packages {
			_, join := core.JoinOf(p.ID)
			if join || core.IntegrationBatch(p.ID) > 0 || p.Duration <= 0 || p.Verdict != core.PkgDone && p.Verdict != core.PkgMerged {
				continue
			}
			t := p.Ended
			if t.IsZero() {
				t = l.Ended
			}
			if !t.IsZero() && !t.Before(at.Add(-window)) && !t.After(at) {
				out = append(out, pastPkg{HistoryPkg: p, project: l.Project})
			}
		}
	}
	return out
}

// median of values, the mean of the two middle ones for an even count; 0 for none.
func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(ds))
	n := len(s)
	return (s[(n-1)/2] + s[n/2]) / 2
}

// widest is the size of the largest set of packages none of which waits on another. By Dilworth's theorem that is
// the fewest chains that cover the graph: the packages minus a maximum matching of each with one behind it.
func (o *Order) widest() int {
	behind := map[core.PackageID][]core.PackageID{}
	for _, pk := range o.Packages {
		behind[pk.ID] = o.Graph.HeldUp(pk.ID, nil)
	}
	prev := map[core.PackageID]core.PackageID{}
	var match func(id core.PackageID, seen map[core.PackageID]bool) bool
	match = func(id core.PackageID, seen map[core.PackageID]bool) bool {
		for _, b := range behind[id] {
			if seen[b] {
				continue
			}
			seen[b] = true
			if p, taken := prev[b]; !taken || match(p, seen) {
				prev[b] = id
				return true
			}
		}
		return false
	}
	n := len(o.Packages)
	for _, pk := range o.Packages {
		if match(pk.ID, map[core.PackageID]bool{}) {
			n--
		}
	}
	return n
}

// LongestTime is how long the longest chain takes.
func (o *Order) LongestTime() time.Duration {
	if len(o.Longest) == 0 {
		return 0
	}
	return o.Score[o.Longest[0]]
}

// Lines is the start order with lanes sessions at once, each package's score, the longest chain with its time,
// and the time the whole takes. Merges and their checks are not counted: the history has no times for them.
func (o *Order) Lines(lanes int) []string {
	total, start := o.Graph.Simulate(o.Est, lanes, 0)
	pks := slices.Clone(o.Packages)
	slices.SortStableFunc(pks, func(a, b core.Package) int {
		return cmp.Or(cmp.Compare(start[a.ID], start[b.ID]), cmp.Compare(o.Score[b.ID], o.Score[a.ID]))
	})
	out := []string{fmt.Sprintf("start order with at most %d session(s) at once, the highest score first:", lanes)}
	for _, pk := range pks {
		line := fmt.Sprintf("  %-8s at %s, score %s, estimate %s", pk.ID, core.EstimateDuration(start[pk.ID]),
			core.EstimateDuration(o.Score[pk.ID]), core.EstimateDuration(o.Est[pk.ID]))
		if len(pk.After) > 0 {
			line += ", after " + join(pk.After, " ")
		}
		out = append(out, line)
	}
	out = append(out, o.ChainLine(), o.AtOnceLine(),
		fmt.Sprintf("time with %d session(s) at once: %s, without the merges", lanes, core.EstimateDuration(total)))
	switch n := len(o.Sampled); {
	case n == 0:
		out = append(out, fmt.Sprintf("no past packages to estimate from: every package counts as %s", core.EstimateDuration(Default)))
	case n < len(o.Packages):
		out = append(out, fmt.Sprintf("%d of %d packages have no past packages: they count as the median of the others",
			len(o.Packages)-n, len(o.Packages)))
	}
	return out
}

// ChainLine is "longest chain: 0.1 > 1.1 > 2.1, 40m".
func (o *Order) ChainLine() string {
	return fmt.Sprintf("longest chain: %s, %s", join(o.Longest, " > "), core.EstimateDuration(o.LongestTime()))
}

// AtOnceLine is "at most 2 package(s) can run at once".
func (o *Order) AtOnceLine() string {
	return fmt.Sprintf("at most %d package(s) can run at once", o.AtOnce)
}

// Warnings are what the plan's owner could do better: a large package that every other one waits on, and an after
// that another one of the same package already implies. The missing "# merge-check:" is plan.Warnings'.
func (o *Order) Warnings() []string {
	var out []string
	for _, pk := range o.Packages {
		if len(o.Packages) > 2 && o.Sampled[pk.ID] && len(o.Graph.HeldUp(pk.ID, nil)) == len(o.Packages)-1 {
			var others []time.Duration
			for _, q := range o.Packages {
				if q.ID != pk.ID {
					others = append(others, o.Est[q.ID])
				}
			}
			if m := median(others); o.Est[pk.ID] >= largeTimes*m {
				out = append(out, fmt.Sprintf("package %s: every other package waits on it, and it is estimated at %s against %s for "+
					"the others; split it", pk.ID, core.EstimateDuration(o.Est[pk.ID]), core.EstimateDuration(m)))
			}
		}
	}
	for _, pk := range o.Packages {
		for _, id := range pk.After {
			by := slices.IndexFunc(pk.After, func(b core.PackageID) bool { return slices.Contains(o.Graph.Ancestors(b), id) })
			if by >= 0 {
				out = append(out, fmt.Sprintf("package %s is after %s, which %s already waits on; remove %s from its after column",
					pk.ID, id, pk.After[by], id))
			}
		}
	}
	return out
}

func join(ids []core.PackageID, sep string) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return strings.Join(s, sep)
}
