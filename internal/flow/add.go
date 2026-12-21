package flow

import (
	"context"
	"fmt"
	"strings"
)

// AddIn is what Add is asked to add to a flow (SPEC G2).
type AddIn struct {
	Plans  []string
	DryRun bool
}

// addedData is the data of plan.added: the plans of the flow the added plan waits for, one reason each.
type addedData struct {
	Deps []string `json:"deps"`
	Why  []string `json:"why,omitempty"`
}

// Add adds stored plans to the end of a flow that has not ended (SPEC G2). Each added plan waits for every plan
// of the flow it overlaps that has not merged or been skipped, computed with Plan as at creation. Refusals are
// in CreateOut.Problems, one per reason; nothing is written when there is any, or with in.DryRun. Otherwise one
// plan.added event per plan is appended, which the supervisor picks up on its next poll. CreateOut.Lanes are
// the whole flow's lanes after the add.
func Add(ctx context.Context, d Deps, project, id string, in AddIn) (CreateOut, error) {
	d = withDefaults(d)
	fs, err := storeOf(d)
	if err != nil {
		return CreateOut{}, err
	}
	f, _, err := load(fs, project, id)
	if err != nil {
		return CreateOut{}, err
	}
	root := f.meta.Repo
	if root == "" && d.Repo != nil {
		root = d.Repo.Root()
	}
	out := CreateOut{ID: id, Target: f.meta.Target}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	switch f.status {
	case FlowFinished, FlowStopped:
		add("flow %s has %s: start a new flow", id, f.status)
	}
	if len(in.Plans) == 0 {
		add("no plans: give the stored plans to add, in order")
	}

	// The plans of the flow: their footprints and prefixes.
	prints := map[string]Footprint{}
	prefixes := map[string]string{} // prefix -> the first plan with it
	for _, n := range f.meta.Plans {
		if d.Plans == nil {
			break
		}
		src, err := d.Plans(root, n)
		if err != nil {
			continue // no footprint: Plan takes it as everything
		}
		prints[n] = footprintOf(src)
		if pl, err := loadPlan(src); err == nil {
			if _, ok := prefixes[pl.Prefix]; !ok {
				prefixes[pl.Prefix] = n
			}
		}
	}

	// The plans to add, checked as Create checks them.
	var names []string
	seen := map[string]bool{}
	for _, raw := range in.Plans {
		n := strings.TrimPrefix(strings.TrimSpace(raw), storePrefix)
		if seen[n] {
			add("plan %s is named twice", n)
			continue
		}
		seen[n] = true
		if f.byName[n] != nil {
			add("plan %s is already in flow %s", n, id)
			continue
		}
		names = append(names, n)
		if folderPlan(root, n) {
			add("plan %s is a plan folder in the repository, not a stored plan: store it with wave_plan put", n)
			continue
		}
		if d.Plans == nil {
			add("plan %s: the plan store is not available", n)
			continue
		}
		src, err := d.Plans(root, n)
		if err != nil {
			add("plan %s is not a stored plan (%v): store it with wave_plan put", n, err)
			continue
		}
		pl, err := loadPlan(src)
		if err != nil {
			add("plan %s does not load: %v", n, err)
			continue
		}
		prints[n] = footprintOf(src)
		if first, ok := prefixes[pl.Prefix]; ok {
			add("plans %s and %s have the same prefix %s", first, n, pl.Prefix)
		} else {
			prefixes[pl.Prefix] = n
		}
		if d.Runs != nil {
			if r, ok, err := d.Runs.Active(root, pl.Prefix); err == nil && ok {
				status := ""
				if st, err := r.State(); err == nil {
					status = st.Status
				}
				if !runEnded(status) {
					add("plan %s has an unfinished run %s (%s): let it finish or stop it first", n, r.ID(), orUnknown(status))
				}
			}
		}
	}
	if len(problems) > 0 {
		out.Problems = problems
		return out, nil
	}

	// The dependencies: Plan over the whole flow, then for an added plan only the plans not merged or skipped.
	all := append(append([]string(nil), f.meta.Plans...), names...)
	computed := planLanesWith(all, prints, d.Cfg.Flow.SharedOK)
	view := &supervisor{f: f}
	deps := map[string][]string{}
	why := map[string][]string{}
	for _, n := range f.meta.Plans {
		deps[n] = view.depsOf(n)
		if w, ok := f.why[n]; ok && len(w) == len(deps[n]) {
			why[n] = w
		}
	}
	for _, n := range names {
		ds, ws := []string{}, []string{}
		for i, dep := range computed.Deps[n] {
			if p := f.byName[dep]; p != nil && (p.state == PlanMerged || p.state == PlanSkipped) {
				continue
			}
			ds = append(ds, dep)
			if i < len(computed.Why[n]) {
				ws = append(ws, computed.Why[n][i])
			}
		}
		deps[n], why[n] = ds, ws
	}
	out.Lanes = Lanes{Deps: deps, Why: why, Lanes: lanesOf(all, deps), Shared: computed.Shared}
	out.Skipped = skippedOf(names, prints)
	if in.DryRun {
		return out, nil
	}
	for _, n := range names {
		if err := emit(d, fs, project, id, EventAdded, n, addedData{Deps: deps[n], Why: why[n]}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// lanesOf are the display lanes of names in order, as Plan makes them: a plan with no dependency opens a lane,
// another goes into the lane of its last dependency.
func lanesOf(names []string, deps map[string][]string) [][]string {
	var lanes [][]string
	lane := map[string]int{}
	for _, n := range names {
		k, ok := -1, false
		if ds := deps[n]; len(ds) > 0 {
			k, ok = lane[ds[len(ds)-1]]
		}
		if !ok {
			k = len(lanes)
			lanes = append(lanes, nil)
		}
		lane[n] = k
		lanes[k] = append(lanes[k], n)
	}
	return lanes
}

// skippedOf are the skipped tokens of the footprints of names (v2.26 SPEC S2); nil when none has any.
func skippedOf(names []string, prints map[string]Footprint) map[string][]string {
	var out map[string][]string
	for _, n := range names {
		if s := prints[n].Skipped; len(s) > 0 {
			if out == nil {
				out = map[string][]string{}
			}
			out[n] = s
		}
	}
	return out
}
