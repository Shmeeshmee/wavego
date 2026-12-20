package store

import (
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// facetWords are the values a facet always offers, counted 0 when no run has them: the fixed words of the
// filter language for its run-level keys (SPEC §2).
var facetWords = map[string][]string{
	keyStatus:  {core.RunFinished, core.RunStopped, core.RunInterrupted, core.RunCancelled, core.RunRunning},
	keyKind:    {core.RunKindPlan, core.RunKindLand, KindIntegration},
	keyClass:   {"bare", "stack", "svc"},
	keyPR:      {"merged", "open", "none"},
	keyOutcome: {"resumed", "pressure", "uncapped", "ratelimited"},
}

// pkgFacet reports whether a facet key is one of the package-level keys, whose values come from a run's
// packages.
func pkgFacet(key string) bool { return key == keyModel || key == keyType || key == keyClass }

// facetOf is the values one run has for a facet key, without repeats. A package-level key reads only the
// packages that count in [from, to); a run-level key reads the run.
func facetOf(key string, l *HistoryLine, from, to time.Time) []string {
	var out []string
	add := func(v string) {
		for _, x := range out {
			if x == v {
				return
			}
		}
		out = append(out, v)
	}
	if pkgFacet(key) {
		for j := range l.Packages {
			p := &l.Packages[j]
			if !within(pkgTime(l, p), from, to) {
				continue
			}
			switch key {
			case keyModel:
				for _, m := range pkgModels(p) {
					add(m)
				}
			case keyType:
				if isIntegration(p.ID) {
					continue // a kind, not a type: kind:integration (SPEC §5 K2)
				}
				if t := pkgType(p); t != "" {
					add(t)
				} else {
					add(TypeNone)
				}
			case keyClass:
				add(pkgClass(p.Class))
			}
		}
		return out
	}
	switch key {
	case keyProject:
		add(l.Project)
	case keyStatus:
		if finished(l.Status) {
			add(l.Status)
		} else {
			add(core.RunRunning)
		}
	case keyKind:
		if l.Kind != "" {
			add(l.Kind)
		} else {
			add(core.RunKind(l.Prefix))
		}
		if hasIntegration(l.Packages) {
			add(KindIntegration)
		}
	case keyPR:
		switch {
		case l.Outcome.PRMerged:
			add("merged")
		case l.Outcome.PRURL != "":
			add("open")
		default:
			add("none")
		}
	case keyOutcome:
		for _, v := range facetWords[keyOutcome] {
			if runOutcome(l, v) {
				add(v)
			}
		}
	}
	return out
}

// facetHas reports whether a run with the values have answers the filter term key:v, as the matcher reads it:
// a model by a part of its name, a type in any case, the rest exactly.
func facetHas(key string, have []string, v string) bool {
	for _, h := range have {
		switch {
		case h == v,
			key == keyModel && contains(h, v),
			key == keyType && strings.EqualFold(h, v):
			return true
		}
	}
	return false
}

// inRange reports whether a run counts in [from, to): it started there, or one of its packages ends there.
func inRange(l *HistoryLine, from, to time.Time) bool {
	if within(l.Started, from, to) {
		return true
	}
	for j := range l.Packages {
		if within(pkgTime(l, &l.Packages[j]), from, to) {
			return true
		}
	}
	return false
}

// facetTerms are the values the filter asks for (pos) and leaves out (neg) under one facet key.
func facetTerms(f core.RunFilter, m matcher, key string) (pos, neg []string) {
	switch key {
	case keyProject:
		return f.Projects, append(append([]string(nil), f.NotProjects...), m.not[keyProject]...)
	case keyModel:
		pos = f.Models
	case keyType:
		pos = f.Types
	case keyStatus:
		pos = f.Statuses
	case keyKind:
		pos = f.Kinds
	case keyClass:
		pos = f.Classes
	case keyPR:
		pos = f.PR
	case keyOutcome:
		pos = f.Outcomes
	}
	return pos, m.not[key]
}

// facets counts, for every key of core.FacetKeys, the runs of [from, to) that have each value, under every
// term of the filter except those of that key: ticking one project still counts the others. A value is
// listed when a run of the range has it whatever the filter, when the filter names it, or when it is a fixed
// word of its key (facetWords); one no run has is counted 0. Values come most runs first, then by name, so
// those counted 0 come last; under type, TypeNone comes after every other value. An integration is a kind,
// kind:integration (SPEC §5): the type facet never lists it, even for a filter that names type:integration.
func facets(all []entry, f core.RunFilter, from, to time.Time) map[string][]core.FacetValue {
	out := core.EmptyFacets()
	// what the range holds whatever the filter
	seen := make(map[string]map[string]bool, len(core.FacetKeys))
	for _, k := range core.FacetKeys {
		seen[k] = map[string]bool{}
	}
	for i := range all {
		l := &all[i].HistoryLine
		if !inRange(l, from, to) {
			continue
		}
		for _, k := range core.FacetKeys {
			for _, v := range facetOf(k, l, from, to) {
				seen[k][v] = true
			}
		}
	}
	base := newMatcher(f)
	for _, k := range core.FacetKeys {
		m := newMatcher(f)
		m.skip = k
		var runs [][]string // the values of each run the filter without k keeps in the range
		count := map[string]int{}
		for _, e := range kept(all, m) {
			l := &e.HistoryLine
			if !inRange(l, from, to) {
				continue
			}
			vs := facetOf(k, l, from, to)
			runs = append(runs, vs)
			for _, v := range vs {
				count[v]++
			}
		}
		pos, neg := facetTerms(f, base, k)
		vals := map[string]bool{}
		for v := range seen[k] {
			vals[v] = true
		}
		for _, v := range facetWords[k] {
			vals[v] = true
		}
		for _, v := range append(append([]string(nil), pos...), neg...) {
			if v == "" || vals[v] || (k == keyType && strings.EqualFold(v, TypeIntegration)) {
				continue
			}
			vals[v] = true
			for _, vs := range runs {
				if facetHas(k, vs, v) {
					count[v]++
				}
			}
		}
		named := func(list []string, v string) bool {
			for _, x := range list {
				if x == v || (k != keyProject && strings.EqualFold(x, v)) {
					return true
				}
			}
			return false
		}
		list := make([]core.FacetValue, 0, len(vals))
		for v := range vals {
			list = append(list, core.FacetValue{Value: v, Count: count[v], Active: named(pos, v), Negated: named(neg, v)})
		}
		sort.Slice(list, func(i, j int) bool {
			if k == keyType && (list[i].Value == TypeNone) != (list[j].Value == TypeNone) {
				return list[j].Value == TypeNone // "no type" last (v2.6 SPEC §1 V6)
			}
			if list[i].Count != list[j].Count {
				return list[i].Count > list[j].Count
			}
			return list[i].Value < list[j].Value
		})
		out[k] = list
	}
	return out
}
