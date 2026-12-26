package plan

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// afterIDs reads an after cell (v2.33 SPEC G1): package ids separated by spaces, each kept once.
func afterIDs(val string) []core.PackageID {
	var ids []core.PackageID
	for _, f := range strings.Fields(val) {
		if id := core.PackageID(f); f != "-" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// checkGraph refuses a graph plan that cannot run (v2.33 SPEC G1): "# pr: batch", an id that wavego uses for a
// session of its own, a package after an unknown one or after itself, and a cycle. row has the line of each
// package's row, prLine that of "# pr:".
func checkGraph(p *core.Plan, row map[core.PackageID]int, prLine int) error {
	if p.PR == core.PRBatch {
		return fmt.Errorf("line %d: \"# pr: batch\" does not work with an after column: such a plan has no batches; "+
			"use \"# pr: plan\" or \"# pr: none\"", prLine)
	}
	for _, pk := range p.Packages {
		if _, join := core.JoinOf(pk.ID); join || core.IntegrationBatch(pk.ID) > 0 {
			return fmt.Errorf("line %d: package id %s is the name of a session wavego starts itself in a plan with an "+
				"after column; give the package another id", row[pk.ID], pk.ID)
		}
		var unknown []core.PackageID
		for _, id := range pk.After {
			if id == pk.ID {
				return fmt.Errorf("line %d: package %s is after itself; remove %s from its after column", row[pk.ID], pk.ID, id)
			}
			if _, ok := row[id]; !ok {
				unknown = append(unknown, id)
			}
		}
		if len(unknown) > 0 {
			has, them := "has no row; add its row", "it"
			if len(unknown) > 1 {
				has, them = "have no row; add their rows", "them"
			}
			return fmt.Errorf("line %d: package %s is after %s, which %s or remove %s from the after column",
				row[pk.ID], pk.ID, joinIDs(unknown, ", "), has, them)
		}
	}
	if c := cycle(p); c != nil {
		return fmt.Errorf("line %d: these packages wait on each other in a circle: %s; remove one of them from an after column",
			row[c[0]], joinIDs(c, " after "))
	}
	return nil
}

// cycle returns the first cycle of the plan's after columns, each package followed by one it is after and the
// first named again at the end; nil when there is none.
func cycle(p *core.Plan) []core.PackageID {
	after := map[core.PackageID][]core.PackageID{}
	for _, pk := range p.Packages {
		after[pk.ID] = pk.After
	}
	done := map[core.PackageID]bool{} // no cycle is reached from it
	var path []core.PackageID
	var walk func(id core.PackageID) []core.PackageID
	walk = func(id core.PackageID) []core.PackageID {
		if done[id] {
			return nil
		}
		if i := slices.Index(path, id); i >= 0 {
			return append(slices.Clone(path[i:]), id)
		}
		path = append(path, id)
		for _, a := range after[id] {
			if c := walk(a); c != nil {
				return c
			}
		}
		path = path[:len(path)-1]
		done[id] = true
		return nil
	}
	for _, pk := range p.Packages {
		if c := walk(pk.ID); c != nil {
			return c
		}
	}
	return nil
}

// CheckSubset refuses a run of the packages ids of a graph plan when one of them is after a package that is not
// among them (v2.33 SPEC G1). The error names every id to add, also those the added ones are after. A plan with
// batches has nothing to refuse.
func CheckSubset(p *core.Plan, ids []core.PackageID) error {
	if !p.Graph {
		return nil
	}
	in := map[core.PackageID]bool{}
	for _, id := range ids {
		in[id] = true
	}
	var first, missing core.PackageID // the first package refused and what it is after
	add := map[core.PackageID]bool{}
	for next := slices.Clone(ids); len(next) > 0; next = next[1:] {
		pk, _ := p.Package(next[0])
		for _, id := range pk.After {
			if in[id] || add[id] {
				continue
			}
			if first == "" {
				first, missing = pk.ID, id
			}
			add[id] = true
			next = append(next, id)
		}
	}
	if first == "" {
		return nil
	}
	var list []core.PackageID // in the plan's order
	for _, id := range packageIDs(p) {
		if add[id] {
			list = append(list, id)
		}
	}
	return fmt.Errorf("package %s is after %s, which is not among the packages of this run; add %s, or run the whole plan with --all",
		first, missing, joinIDs(list, " "))
}

// Warnings are what a plan is accepted with but its owner should know: a graph plan without "# merge-check:"
// (v2.33 SPEC G1).
func Warnings(p *core.Plan) []string {
	if p.Graph && p.MergeCheck == "" {
		return []string{"no \"# merge-check:\" line: broken merges are found only at the end of the run; " +
			"add one such as \"# merge-check: make check\""}
	}
	return nil
}

// packageIDs returns the ids of the plan's packages, in file order.
func packageIDs(p *core.Plan) []core.PackageID {
	var ids []core.PackageID
	for _, pk := range p.Packages {
		ids = append(ids, pk.ID)
	}
	return ids
}

func joinIDs(ids []core.PackageID, sep string) string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return strings.Join(s, sep)
}
