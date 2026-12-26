// Package graph is the order of a plan whose packages wait on each other: what is ready, what holds what up,
// the longest chain and how long a run would take. It is pure: no clock and no files.
package graph

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Node is one package and the packages it waits on.
type Node struct {
	ID    core.PackageID
	After []core.PackageID
}

// Graph is a checked set of nodes: every id is known and nothing waits on itself, directly or not. Nodes are
// kept by their place in the plan, and every answer that is a list is in that order unless it says otherwise.
type Graph struct {
	ids    []core.PackageID
	index  map[core.PackageID]int
	after  [][]int // what a node waits on
	before [][]int // what waits on a node
	topo   []int   // every node behind all it waits on
}

// CycleError is New's error for packages that wait on each other: each id is followed by one it waits on, and the
// first is named again at the end.
type CycleError struct{ IDs []core.PackageID }

func (e *CycleError) Error() string {
	names := make([]string, len(e.IDs))
	for i, id := range e.IDs {
		names[i] = string(id)
	}
	return "the packages wait on each other in a circle: " + strings.Join(names, " after ")
}

// New checks the nodes and keeps their order. An id used twice, an unknown id, a package after itself and a
// cycle are errors that name the ids. An id repeated in one After counts once.
func New(nodes []Node) (*Graph, error) {
	g := &Graph{
		index:  make(map[core.PackageID]int, len(nodes)),
		after:  make([][]int, len(nodes)),
		before: make([][]int, len(nodes)),
	}
	var bad []string
	for i, n := range nodes {
		if _, ok := g.index[n.ID]; ok {
			bad = append(bad, fmt.Sprintf("package %s is in the plan twice", n.ID))
		} else {
			g.index[n.ID] = i
		}
		g.ids = append(g.ids, n.ID)
	}
	for i, n := range nodes {
		for _, id := range n.After {
			j, ok := g.index[id]
			switch {
			case id == n.ID:
				bad = append(bad, fmt.Sprintf("package %s waits on itself", n.ID))
			case !ok:
				bad = append(bad, fmt.Sprintf("package %s waits on %s, which is not in the plan", n.ID, id))
			case !slices.Contains(g.after[i], j):
				g.after[i] = append(g.after[i], j)
				g.before[j] = append(g.before[j], i)
			}
		}
		slices.Sort(g.after[i])
	}
	if len(bad) > 0 {
		return nil, errors.New(strings.Join(bad, "; "))
	}
	if err := g.sort(); err != nil {
		return nil, err
	}
	return g, nil
}

// FromPlan is the graph of a plan's packages, in file order.
func FromPlan(p *core.Plan) (*Graph, error) {
	nodes := make([]Node, 0, len(p.Packages))
	for _, pk := range p.Packages {
		nodes = append(nodes, Node{ID: pk.ID, After: pk.After})
	}
	return New(nodes)
}

// sort fills topo, or returns a *CycleError.
func (g *Graph) sort() error {
	open := make([]int, len(g.ids)) // how many of its After are not placed yet
	for i := range g.ids {
		open[i] = len(g.after[i])
		if open[i] == 0 {
			g.topo = append(g.topo, i)
		}
	}
	for k := 0; k < len(g.topo); k++ {
		for _, j := range g.before[g.topo[k]] {
			if open[j]--; open[j] == 0 {
				g.topo = append(g.topo, j)
			}
		}
	}
	if len(g.topo) == len(g.ids) {
		return nil
	}
	// Whatever is left waits on something that is left, so following that must come around.
	left := func(i int) bool { return open[i] > 0 }
	at := slices.IndexFunc(open, func(n int) bool { return n > 0 })
	var path []int
	for !slices.Contains(path, at) {
		path = append(path, at)
		at = g.after[at][slices.IndexFunc(g.after[at], left)]
	}
	cycle := path[slices.Index(path, at):]
	first := slices.Index(cycle, slices.Min(cycle))
	var ids []core.PackageID
	for k := range len(cycle) + 1 {
		ids = append(ids, g.ids[cycle[(first+k)%len(cycle)]])
	}
	return &CycleError{IDs: ids}
}

// Ready is what can start: not merged, not started, and everything it waits on is merged.
func (g *Graph) Ready(merged, started map[core.PackageID]bool) []core.PackageID {
	var out []core.PackageID
	for i, id := range g.ids {
		if !merged[id] && !started[id] && g.free(i, merged) {
			out = append(out, id)
		}
	}
	return out
}

// free says whether everything a node waits on is merged.
func (g *Graph) free(i int, merged map[core.PackageID]bool) bool {
	return !slices.ContainsFunc(g.after[i], func(j int) bool { return !merged[g.ids[j]] })
}

// Chain is the score of every package that is not merged: its own estimate and the longest sum of estimates
// along what waits on it. A package without an estimate, or with a negative one, counts as zero.
func (g *Graph) Chain(est map[core.PackageID]time.Duration, merged map[core.PackageID]bool) map[core.PackageID]time.Duration {
	score := make(map[core.PackageID]time.Duration, len(g.ids))
	for _, i := range slices.Backward(g.topo) {
		id := g.ids[i]
		if merged[id] {
			continue
		}
		var behind time.Duration
		for _, j := range g.before[i] {
			behind = max(behind, score[g.ids[j]]) // a merged one has no score: zero
		}
		score[id] = max(est[id], 0) + behind
	}
	return score
}

// Longest is the longest chain of what is not merged, from its first package to its last. Of equal chains it
// takes the package that is first in the plan.
func (g *Graph) Longest(est map[core.PackageID]time.Duration, merged map[core.PackageID]bool) []core.PackageID {
	score := g.Chain(est, merged)
	best := func(from []int, fits func(int) bool) int {
		b := -1
		for _, i := range from {
			if !merged[g.ids[i]] && fits(i) && (b < 0 || score[g.ids[i]] > score[g.ids[b]] ||
				score[g.ids[i]] == score[g.ids[b]] && i < b) {
				b = i
			}
		}
		return b
	}
	var out []core.PackageID
	// Only a package that waits on nothing any more begins a chain, also when what it waits on takes no time.
	at := best(g.topo, func(i int) bool { return g.free(i, merged) })
	for at >= 0 {
		out = append(out, g.ids[at])
		at = best(g.before[at], func(int) bool { return true })
	}
	return out
}

// HeldUp is everything that is not merged and waits on the package, directly or not. A merged package holds
// up nothing.
func (g *Graph) HeldUp(id core.PackageID, merged map[core.PackageID]bool) []core.PackageID {
	if merged[id] {
		return nil
	}
	return g.reach(id, g.before, merged)
}

// Ancestors is everything the package waits on, directly or not.
func (g *Graph) Ancestors(id core.PackageID) []core.PackageID {
	return g.reach(id, g.after, nil)
}

// reach is what the edges lead to from a package, without the package and without going into skip.
func (g *Graph) reach(id core.PackageID, edges [][]int, skip map[core.PackageID]bool) []core.PackageID {
	from, ok := g.index[id]
	if !ok {
		return nil
	}
	seen := make([]bool, len(g.ids))
	todo := []int{from}
	for len(todo) > 0 {
		i := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, j := range edges[i] {
			if !seen[j] && !skip[g.ids[j]] {
				seen[j] = true
				todo = append(todo, j)
			}
		}
	}
	var out []core.PackageID
	for i, s := range seen {
		if s {
			out = append(out, g.ids[i])
		}
	}
	return out
}

// Columns is where each package is drawn: 0 when it waits on nothing, else one right of its deepest.
func (g *Graph) Columns() map[core.PackageID]int {
	col := make(map[core.PackageID]int, len(g.ids))
	for _, i := range g.topo {
		c := 0
		for _, j := range g.after[i] {
			c = max(c, col[g.ids[j]]+1)
		}
		col[g.ids[i]] = c
	}
	return col
}
