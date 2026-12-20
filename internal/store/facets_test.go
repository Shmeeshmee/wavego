package store_test

import (
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// facetVals is what the test computes by hand from the seed's facts for one key of one run: the values it
// has, reading only the packages kept and counting in [from, to) for a package-level key.
func facetVals(key string, r storetest.WideRun, pkgs []storetest.WidePkg, from, to time.Time) []string {
	set := map[string]bool{}
	switch key {
	case "project":
		set[r.Project] = true
	case "status":
		set[r.Status] = true
	case "kind":
		set[r.Kind] = true
		for _, p := range pkgs {
			if p.Integration {
				set["integration"] = true // kind:integration (v2.7 SPEC §5)
			}
		}
	case "pr":
		switch {
		case r.PRMerged:
			set["merged"] = true
		case r.PRURL != "":
			set["open"] = true
		default:
			set["none"] = true
		}
	case "outcome":
		for _, p := range r.Packages {
			if p.Pressure > 0 {
				set["pressure"] = true
			}
			if p.RateLimits > 0 {
				set["ratelimited"] = true
			}
		}
		if r.Resumes > 0 {
			set["resumed"] = true
		}
		for _, p := range r.Packages {
			if p.Sessions > 0 { // the seed's sessions report no memory cap
				set["uncapped"] = true
			}
		}
	default:
		for _, p := range pkgs {
			if !in(pkgAt(r, p), from, to) {
				continue
			}
			switch key {
			case "model":
				if p.Model != "" && p.Sessions > 0 || p.Integration {
					set[p.Model] = true
				}
			case "type":
				switch {
				case p.Integration: // a kind, not a type (v2.7 SPEC §5 K2)
				case p.Type == "":
					set["none"] = true
				default:
					set[p.Type] = true
				}
			case "class":
				switch {
				case p.Class == "":
					set["unknown"] = true
				case strings.HasPrefix(p.Class, "svc"):
					set["svc"] = true
				default:
					set[p.Class] = true
				}
			}
		}
	}
	var out []string
	for v := range set {
		out = append(out, v)
	}
	return out
}

// TestOverviewFacets shows the counts of every facet on the wide seed, computed by hand: each key under every
// term but its own, so with one project ticked the other projects are still counted, and with -class:svc the
// svc packages are still counted under Memory class. Values the filter names are marked, the fixed words no
// run has are counted 0, and values come most runs first with those at 0 last.
func TestOverviewFacets(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	for _, ticked := range []string{storetest.ProjectA, storetest.ProjectC} {
		t.Run(ticked, func(t *testing.T) { checkFacets(t, st, ws, ticked) })
	}
}

// checkFacets checks the facets of the range of days 10 to 50 with the filter project:ticked -class:svc.
func checkFacets(t *testing.T, st *store.Store, ws []storetest.WideRun, ticked string) {
	from, to := storetest.WideStart.Add(10*24*time.Hour), storetest.WideStart.Add(50*24*time.Hour)
	f := core.RunFilter{From: from, To: to, Projects: []string{ticked}, Not: map[string][]string{"class": {"svc"}}}
	o, err := st.Query().Overview(f, "day")
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Facets) != len(core.FacetKeys) {
		t.Fatalf("facets %v", o.Facets)
	}
	svc := func(p storetest.WidePkg) bool { return strings.HasPrefix(p.Class, "svc") }
	for _, key := range core.FacetKeys {
		want := map[string]int{}
		for _, r := range ws {
			if key != "project" && r.Project != ticked {
				continue
			}
			pkgs := r.Packages
			if key != "class" {
				pkgs = nil
				for _, p := range r.Packages {
					if !svc(p) {
						pkgs = append(pkgs, p)
					}
				}
				if len(pkgs) == 0 && len(r.Packages) > 0 {
					continue
				}
			}
			counts := in(r.Started, from, to)
			for _, p := range pkgs {
				counts = counts || in(pkgAt(r, p), from, to)
			}
			if !counts {
				continue
			}
			for _, v := range facetVals(key, r, pkgs, from, to) {
				want[v]++
			}
		}
		got := map[string]int{}
		var counts []int
		for i, v := range o.Facets[key] {
			got[v.Value] = v.Count
			if key == "type" && v.Value == store.TypeNone {
				if i != len(o.Facets[key])-1 {
					t.Errorf("type: none (no type) should come last: %v", o.Facets[key])
				}
				continue
			}
			counts = append(counts, v.Count)
		}
		for v, n := range want {
			if got[v] != n {
				t.Errorf("%s:%s counts %d runs, want %d (%v)", key, v, got[v], n, o.Facets[key])
			}
		}
		for v, n := range got {
			if n != want[v] {
				t.Errorf("%s:%s counts %d runs, want %d", key, v, n, want[v])
			}
		}
		if !sort.SliceIsSorted(counts, func(i, j int) bool { return counts[i] > counts[j] }) {
			t.Errorf("%s: not most runs first: %v", key, o.Facets[key])
		}
	}
	// one project ticked: the others still counted, the ticked one marked
	pv := map[string]core.FacetValue{}
	for _, v := range o.Facets["project"] {
		pv[v.Value] = v
	}
	for _, p := range []string{storetest.ProjectA, storetest.ProjectB, storetest.ProjectC} {
		if pv[p].Count == 0 || pv[p].Active != (p == ticked) || pv[p].Negated {
			t.Errorf("project facet %v", o.Facets["project"])
		}
	}
	// the negated class marked, and still counted
	for _, v := range o.Facets["class"] {
		if (v.Value == "svc") != v.Negated || v.Active {
			t.Errorf("class %+v", v)
		}
		if v.Value == "svc" && v.Count == 0 && ticked == storetest.ProjectC {
			t.Error("the negated class is not counted")
		}
	}
	// a fixed word no run has: counted 0, last
	st2 := o.Facets["status"]
	if last := st2[len(st2)-1]; last.Count != 0 {
		t.Errorf("status %v: a word at 0 should come last", st2)
	}
	found := false
	for _, v := range st2 {
		found = found || (v.Value == core.RunCancelled && v.Count == 0)
	}
	if !found {
		t.Errorf("status %v lacks cancelled at 0", st2)
	}
}

// TestOverviewFacetNamedValue shows a value the filter names that no run has exactly is listed and counted
// the way the filter reads it: model:sonnet counts the runs of a model whose name holds it.
func TestOverviewFacetNamedValue(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	o, err := st.Query().Overview(core.RunFilter{Models: []string{"sonnet"}, Not: map[string][]string{"model": {"opus"}}}, "auto")
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, r := range ws {
		for _, p := range r.Packages {
			if p.Model == storetest.ModelB {
				want++
				break
			}
		}
	}
	var sonnet, opus *core.FacetValue
	for i, v := range o.Facets["model"] {
		switch v.Value {
		case "sonnet":
			sonnet = &o.Facets["model"][i]
		case "opus":
			opus = &o.Facets["model"][i]
		}
	}
	if sonnet == nil || !sonnet.Active || sonnet.Count != want {
		t.Errorf("sonnet %+v, want %d runs, active", sonnet, want)
	}
	if opus == nil || !opus.Negated || opus.Count == 0 {
		t.Errorf("opus %+v, want negated and counted", opus)
	}
}
