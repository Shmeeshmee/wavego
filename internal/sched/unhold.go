package sched

import (
	"fmt"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// UnholdAll in Options.UnholdPkgs releases every hold of the run (v2.3 SPEC §3).
const UnholdAll = "all"

// resolveUnhold turns Options.UnholdPkgs into the packages whose hold a resume releases (v2.3 SPEC §3): ids
// of the run's batches, or "all" for every package of them that is held, in the run's state or in RUN.tsv,
// and not released yet. An id that is no package of the run is refused, named. The plan's files are not
// touched: the release is the pkg.unheld event alone.
func (r *runner) resolveUnhold(st *core.RunState, names []string) ([]core.PackageID, error) {
	if len(names) == 0 {
		return nil, nil
	}
	inRun := map[core.PackageID]bool{}
	var order []core.PackageID
	for _, b := range r.batches {
		for _, id := range b {
			if !inRun[id] {
				inRun[id] = true
				order = append(order, id)
			}
		}
	}
	want := map[core.PackageID]bool{}
	all := false
	var unknown []string
	for _, n := range names {
		for _, f := range strings.FieldsFunc(n, func(c rune) bool { return c == ',' || c == ' ' }) {
			switch id := core.PackageID(f); {
			case strings.EqualFold(f, UnholdAll):
				all = true
			case inRun[id]:
				want[id] = true
			default:
				unknown = append(unknown, f)
			}
		}
	}
	if len(unknown) > 0 {
		return nil, core.UsageErr(fmt.Errorf("unhold: %s %s no package of run %s; give package ids of its batches (%s), or all",
			strings.Join(unknown, ", "), isAre(len(unknown)), r.id, joinIDs(order)))
	}
	unheld := unheldIn(st)
	var out []core.PackageID
	for _, id := range order {
		if unheld[id] {
			continue
		}
		if want[id] {
			out = append(out, id)
			continue
		}
		if all {
			pk, _ := r.plan.Package(id)
			if p := st.Pkg(id); pk.Hold || (p != nil && p.Held) {
				out = append(out, id)
			}
		}
	}
	return out, nil
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// unheldIn returns the packages of a run whose hold pkg.unheld released.
func unheldIn(st *core.RunState) map[core.PackageID]bool {
	out := map[core.PackageID]bool{}
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			if p.Unheld {
				out[p.ID] = true
			}
		}
	}
	return out
}

// released returns the packages this run no longer holds: those released by an earlier resume, and those
// this resume releases. They stay released after a reload of the plan.
func (r *runner) released() map[core.PackageID]bool {
	st := r.state()
	out := unheldIn(&st)
	for _, id := range r.unhold {
		out[id] = true
	}
	return out
}

// emitUnheld writes pkg.unheld for each hold this resume releases, once.
func (r *runner) emitUnheld() {
	by := r.o.UnholdBy
	if by != core.UnheldByChat {
		by = core.UnheldByCLI
	}
	for _, id := range r.unhold {
		r.emitData(core.EvPkgUnheld, 0, id, core.PkgUnheldData{Pkg: id, By: by})
	}
	if len(r.unhold) > 0 {
		r.say("released the hold of %s", joinIDs(r.unhold))
	}
}

func idStrings(ids []core.PackageID) []string {
	s := make([]string, len(ids))
	for i, id := range ids {
		s[i] = string(id)
	}
	return s
}
