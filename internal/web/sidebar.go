package web

import (
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// ---- the side panel (v2.2 SPEC §3): a group per filter key, each value with its count in the range and the
// other filters (core.Overview.Facets), the active ones marked and those counted 0 dimmed and last.

// sideFirst is how many values a group shows before "Show all".
const sideFirst = 8

// ovGroup is one group of the side panel: its values, the first sideFirst of them shown and the others
// behind "Show all".
type ovGroup struct {
	Title, Key  string
	Active      int // the filter's terms of this key, asking for or leaving out a value
	Picks       []ovPick
	First, More []ovPick
}

// ovPick is one value of a group: checked when the filter selects it; its link toggles that, Only keeps just
// this value of the key. Active and Excluded mark a value the filter asks for or leaves out. Label is what the
// panel shows ("no type" for the type none), Value the filter's word.
type ovPick struct {
	Value, Label, Link, Color, Only string
	Count                           int
	Checked, Excluded               bool
	Active                          bool
}

// ovSide is the top of the side panel: the filter's terms as chips, and the link that clears them all.
type ovSide struct {
	Chips []ovChip
	Clear string
}

// ovChip is one term of the filter, with the link that removes it; Neg marks a term that leaves out.
type ovChip struct {
	Label, Link string
	Neg         bool
}

var panelValues = []struct {
	Title, Key string
	Values     []string
}{
	{"Status", "status", []string{"finished", "stopped", "interrupted", "cancelled", "running"}},
	{"Kind", "kind", []string{"plan", "land", typeIntegration}},
	{"Memory class", "class", []string{"bare", "stack", "svc"}},
	{"Pull request", "pr", []string{"merged", "open", "none"}},
	{"Outcome", "outcome", []string{"resumed", "pressure", "uncapped", "ratelimited"}},
}

func has(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// side is the top of the side panel for the bar's chips.
func (o *ovReq) side(chips []ovLink) ovSide {
	s := ovSide{Clear: o.filterLink("")}
	for _, c := range chips {
		s.Chips = append(s.Chips, ovChip{Label: c.Label, Link: c.Link, Neg: strings.HasPrefix(c.Label, "-")})
	}
	return s
}

// termKey is the key of one term of the filter ("project" for -project:x), or "" for a free word.
func termKey(term string) string {
	term = strings.TrimPrefix(term, "-")
	i := strings.IndexByte(term, ':')
	if i <= 0 || strings.HasPrefix(term, `"`) {
		return ""
	}
	return strings.ToLower(term[:i])
}

// only is the page with every term of key removed and key:value added: just this value.
func (o *ovReq) only(key, value string) string {
	var rest []string
	for _, t := range splitTerms(o.q) {
		if termKey(t) != key {
			rest = append(rest, t)
		}
	}
	return o.filterLink(toggleTerm(strings.Join(rest, " "), key, value, false))
}

func (o *ovReq) panel(ov core.Overview) []ovGroup {
	f := o.f
	projects := ovGroup{Title: "Project", Key: "project"}
	for _, p := range union(ov.Projects, ov.Facets["project"]) {
		pk := ovPick{Value: p, Color: ProjectColor(p)}
		switch {
		case has(f.Projects, p):
			pk.Checked, pk.Active, pk.Link = true, true, o.toggle("project", p, false)
		case has(f.NotProjects, p):
			pk.Excluded, pk.Link = true, o.toggle("project", p, true)
		default:
			pk.Checked, pk.Link = len(f.Projects) == 0, o.toggle("project", p, true)
			if len(f.Projects) > 0 {
				pk.Link = o.toggle("project", p, false)
			}
		}
		projects.Picks = append(projects.Picks, pk)
	}
	projects.Active = len(f.Projects) + len(f.NotProjects)
	out := []ovGroup{o.finishGroup(projects, ov)}
	models := ovGroup{Title: "Model", Key: "model"}
	for _, m := range union(ov.Models, ov.Facets["model"]) {
		models.Picks = append(models.Picks, o.pick("model", m, f.Models))
	}
	models.Active = len(f.Models) + len(f.Not["model"])
	types := o.typeGroup(ov)
	integ := countFold(f.Types, typeIntegration) + countFold(f.Not["type"], typeIntegration) // a saved type:integration, shown under Kind
	types.Active = len(f.Types) + len(f.Not["type"]) - integ
	out = append(out, o.finishGroup(models, ov), o.finishGroup(types, ov))
	lists := map[string][]string{"status": f.Statuses, "kind": f.Kinds, "class": f.Classes, "pr": f.PR, "outcome": f.Outcomes}
	for _, g := range panelValues {
		grp := ovGroup{Title: g.Title, Key: g.Key, Active: len(lists[g.Key]) + len(f.Not[g.Key])}
		for _, v := range union(g.Values, ov.Facets[g.Key]) {
			if g.Key == "kind" && v == typeIntegration { // kind:integration, or a saved view's type:integration
				grp.Picks = append(grp.Picks, o.integrationPick())
				continue
			}
			grp.Picks = append(grp.Picks, o.pick(g.Key, v, lists[g.Key]))
		}
		if g.Key == "kind" {
			grp.Active += integ
		}
		out = append(out, o.finishGroup(grp, ov))
	}
	return out
}

// union is the values of list, then those of the facet it lacks, in the facet's order.
func union(list []string, facet []core.FacetValue) []string {
	out := append([]string(nil), list...)
	for _, v := range facet {
		if v.Value != "" && !has(out, v.Value) {
			out = append(out, v.Value)
		}
	}
	return out
}

// integrationPick is the integration under Kind (SPEC §5 K1): the runs with an integration session, the term
// kind:integration. A filter of before v2.7 that says type:integration (K2) shows it checked or left out
// here too, and its link then removes that term.
func (o *ovReq) integrationPick() ovPick {
	pk := o.pick("kind", typeIntegration, o.f.Kinds)
	switch {
	case pk.Checked || pk.Excluded:
	case has(o.f.Types, typeIntegration):
		pk.Checked, pk.Active, pk.Link = true, true, o.toggle("type", typeIntegration, false)
	case has(o.f.Not["type"], typeIntegration):
		pk.Excluded, pk.Link = true, o.toggle("type", typeIntegration, true)
	}
	return pk
}

// countFold is how many of list are v, in any case.
func countFold(list []string, v string) int {
	n := 0
	for _, x := range list {
		if strings.EqualFold(x, v) {
			n++
		}
	}
	return n
}

// finishGroup gives each value its label, count and "only" link, puts the values most runs first (those
// counted 0 last, the others keeping their order among equals; under Type "no type" after them all) and
// splits off those after the first sideFirst.
func (o *ovReq) finishGroup(g ovGroup, ov core.Overview) ovGroup {
	counts := map[string]map[string]int{}
	count := func(key, v string) int {
		if counts[key] == nil {
			counts[key] = map[string]int{}
			for _, fv := range ov.Facets[key] {
				counts[key][fv.Value] = fv.Count
			}
		}
		return counts[key][v]
	}
	for i := range g.Picks {
		p := &g.Picks[i]
		p.Count = count(g.Key, p.Value)
		p.Only = o.only(g.Key, p.Value)
		if p.Label == "" {
			p.Label = p.Value
		}
		if g.Key == "type" && p.Value == typeNone {
			p.Label = "no type"
		}
	}
	sort.SliceStable(g.Picks, func(i, j int) bool {
		if g.Key == "type" && (g.Picks[i].Value == typeNone) != (g.Picks[j].Value == typeNone) {
			return g.Picks[j].Value == typeNone
		}
		return g.Picks[i].Count > g.Picks[j].Count
	})
	g.First, g.More = g.Picks, nil
	if len(g.Picks) > sideFirst {
		g.First, g.More = g.Picks[:sideFirst], g.Picks[sideFirst:]
	}
	return g
}

// typeWords are the usual package types (SPEC §4), always offered by the Type picker.
var typeWords = []string{"contracts", "feature", "tests", "wiring", "fix", "docs", "cleanup"}

// typeGroup is the Type picker: the usual types, then those the range has and those the filter names; not the
// integration, which the Kind group shows.
func (o *ovReq) typeGroup(ov core.Overview) ovGroup {
	g := ovGroup{Title: "Type", Key: "type"}
	vals := append([]string(nil), typeWords...)
	extra := append(append(append([]string(nil), o.types...), o.f.Types...), o.f.Not["type"]...)
	sort.Strings(extra)
	for _, t := range extra {
		if t != "" && !has(vals, t) {
			vals = append(vals, t)
		}
	}
	for _, t := range union(vals, ov.Facets["type"]) {
		if strings.EqualFold(t, typeIntegration) {
			continue // a kind, not a type: under Kind
		}
		g.Picks = append(g.Picks, o.pick("type", t, o.f.Types))
	}
	return g
}

func (o *ovReq) pick(key, v string, list []string) ovPick {
	if has(o.f.Not[key], v) {
		return ovPick{Value: v, Excluded: true, Link: o.toggle(key, v, true)}
	}
	return ovPick{Value: v, Checked: has(list, v), Active: has(list, v), Link: o.toggle(key, v, false)}
}
