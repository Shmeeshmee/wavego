package store

import (
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The keys of RunFilter.Not, as the filter language writes them (SPEC §2). "package" is read as "pkg".
const (
	keyProject = "project"
	keyPlan    = "plan"
	keyModel   = "model"
	keyEffort  = "effort"
	keyStatus  = "status"
	keyKind    = "kind"
	keyPkg     = "pkg"
	keyClass   = "class"
	keyPR      = "pr"
	keyOutcome = "outcome"
	keyType    = "type"
)

// The words of the type filter for what has no type of its own (v1.7): a package of a plan without a type,
// and an integration session.
const (
	TypeNone        = "none"
	TypeIntegration = "integration"
)

// KindIntegration is the kind of a run that has an integration session (SPEC §5 K1): kind:integration selects
// the runs type:integration selects, but as a run-level term it keeps all their packages.
const KindIntegration = TypeIntegration

// hasIntegration reports whether one of the packages is an integration session.
func hasIntegration(ps []HistoryPkg) bool {
	for i := range ps {
		if isIntegration(ps[i].ID) {
			return true
		}
	}
	return false
}

// pkgType is the type of a package as the filter and the insights name it: its own, TypeIntegration for an
// integration session, else "" (none).
func pkgType(p *HistoryPkg) string {
	if isIntegration(p.ID) {
		return TypeIntegration
	}
	return p.Type
}

// matcher applies a RunFilter to the runs and their packages, leaving out its times (the callers place runs by
// their start and packages by their end). Terms of one key are alternatives; keys all apply; a negated value
// excludes. project, plan, status, kind, pr, outcome and free words select runs; model, effort, pkg, class and
// type select packages, and a run whose packages they all leave out is left out (a run without packages stays
// unless a package term is positive).
type matcher struct {
	f    core.RunFilter
	repo string
	not  map[string][]string
	// skip is a key whose terms are left out, to list and count what the filter would show without them
	// (Overview.Projects, Models and Facets); "" applies every key.
	skip string
}

func newMatcher(f core.RunFilter) matcher {
	m := matcher{f: f, repo: f.Repo, not: map[string][]string{}}
	if m.repo != "" {
		if abs, err := filepath.Abs(m.repo); err == nil {
			m.repo = abs
		}
	}
	for k, vs := range f.Not {
		k = strings.ToLower(k)
		if k == "package" {
			k = keyPkg
		}
		m.not[k] = append(m.not[k], vs...)
	}
	return m
}

// anyOf reports whether test holds for one of vs; true when vs is empty.
func anyOf(vs []string, test func(string) bool) bool {
	if len(vs) == 0 {
		return true
	}
	for _, v := range vs {
		if test(v) {
			return true
		}
	}
	return false
}

// noneOf reports whether test holds for none of vs.
func noneOf(vs []string, test func(string) bool) bool {
	for _, v := range vs {
		if test(v) {
			return false
		}
	}
	return true
}

// term applies the positive and the negated values of one key.
func (m matcher) term(key string, pos []string, test func(string) bool) bool {
	if key == m.skip {
		return true
	}
	return anyOf(pos, test) && noneOf(m.not[key], test)
}

func contains(s, sub string) bool { return strings.Contains(strings.ToLower(s), strings.ToLower(sub)) }

// run reports whether the run-level terms (and the fields of before v1.5) keep the run. Times are not looked at.
func (m matcher) run(l *HistoryLine) bool {
	f := m.f
	switch {
	case f.Project != "" && l.Project != f.Project,
		m.repo != "" && l.Repo != m.repo,
		f.Prefix != "" && l.Prefix != f.Prefix,
		f.Status != "" && l.Status != f.Status,
		f.Unread && l.Read:
		return false
	}
	if m.skip != keyProject {
		eq := func(v string) bool { return l.Project == v }
		if !anyOf(f.Projects, eq) || !noneOf(f.NotProjects, eq) || !noneOf(m.not[keyProject], eq) {
			return false
		}
	}
	plan := func(v string) bool {
		return l.Prefix == v || l.Plan == v || filepath.Base(l.Plan) == v || contains(l.Plan, v)
	}
	status := func(v string) bool {
		if v == core.RunRunning {
			return !finished(l.Status)
		}
		return l.Status == v
	}
	kind := func(v string) bool {
		if v == KindIntegration {
			return hasIntegration(l.Packages)
		}
		return l.Kind == v || (l.Kind == "" && core.RunKind(l.Prefix) == v)
	}
	pr := func(v string) bool {
		switch v {
		case "merged":
			return l.Outcome.PRMerged
		case "open":
			return l.Outcome.PRURL != "" && !l.Outcome.PRMerged
		case "none":
			return l.Outcome.PRURL == ""
		}
		return false
	}
	outcome := func(v string) bool { return runOutcome(l, v) }
	if !m.term(keyPlan, f.Plans, plan) || !m.term(keyStatus, f.Statuses, status) || !m.term(keyKind, f.Kinds, kind) ||
		!m.term(keyPR, f.PR, pr) || !m.term(keyOutcome, f.Outcomes, outcome) {
		return false
	}
	for _, w := range f.Text {
		if !contains(l.ID, w) && !contains(l.Plan, w) && !contains(l.Prefix, w) && !contains(l.Feature, w) {
			return false
		}
	}
	return true
}

// runOutcome reports whether a run had an outcome of the filter: resumed, pressure, uncapped, ratelimited.
func runOutcome(l *HistoryLine, v string) bool {
	switch v {
	case "resumed":
		if l.Outcome.Resumes > 0 {
			return true
		}
		for _, p := range l.Packages {
			if p.Resumes > 0 {
				return true
			}
		}
	case "pressure":
		if l.Outcome.PressureStops > 0 {
			return true
		}
		for _, p := range l.Packages {
			if p.Pressure > 0 {
				return true
			}
		}
	case "uncapped":
		return l.Outcome.Uncapped > 0
	case "ratelimited":
		return l.Outcome.RateLimitPauses > 0
	}
	return false
}

// pkgTerms reports whether the filter has package-level terms, and whether one of them is positive.
func (m matcher) pkgTerms() (has, positive bool) {
	f := m.f
	for _, k := range []struct {
		key string
		pos []string
	}{{keyModel, f.Models}, {keyEffort, f.Efforts}, {keyPkg, f.Packages}, {keyClass, f.Classes}, {keyType, f.Types}} {
		if k.key == m.skip {
			continue
		}
		positive = positive || len(k.pos) > 0
		has = has || len(k.pos) > 0 || len(m.not[k.key]) > 0
	}
	return has, positive
}

// pkgClass is the class of a package as the filter and the memory chart name it: bare, stack, svc, or
// unknown for a package queued before v1.4.
func pkgClass(c string) string {
	switch {
	case c == "":
		return "unknown"
	case strings.HasPrefix(c, "svc"):
		return "svc"
	}
	return c
}

// models is every model a package's sessions used: its own and those of its usage.
func pkgModels(p *HistoryPkg) []string {
	var out []string
	if p.Model != "" {
		out = append(out, p.Model)
	}
	for m := range p.Usage.ByModel {
		if m != p.Model {
			out = append(out, m)
		}
	}
	return out
}

// pkg reports whether the package-level terms keep the package.
func (m matcher) pkg(p *HistoryPkg) bool {
	f := m.f
	if m.skip != keyModel {
		ms := pkgModels(p)
		model := func(v string) bool {
			for _, x := range ms {
				if contains(x, v) {
					return true
				}
			}
			return false
		}
		if !m.term(keyModel, f.Models, model) {
			return false
		}
	}
	effort := func(v string) bool { return strings.EqualFold(p.Effort, v) }
	id := func(v string) bool { return string(p.ID) == v }
	class := func(v string) bool { return p.Class == v || pkgClass(p.Class) == v }
	typ := func(v string) bool {
		t := pkgType(p)
		return strings.EqualFold(t, v) || (t == "" && strings.EqualFold(v, TypeNone))
	}
	return m.term(keyEffort, f.Efforts, effort) && m.term(keyPkg, f.Packages, id) && m.term(keyClass, f.Classes, class) &&
		m.term(keyType, f.Types, typ)
}

// apply returns the run with only the packages the filter keeps, and whether the run is kept. The packages are
// a new slice; the line's own stays as it was.
func (m matcher) apply(e entry) (entry, bool) {
	if !m.run(&e.HistoryLine) {
		return e, false
	}
	has, positive := m.pkgTerms()
	if !has {
		return e, true
	}
	var kept []HistoryPkg
	for i := range e.Packages {
		if m.pkg(&e.Packages[i]) {
			kept = append(kept, e.Packages[i])
		}
	}
	if len(kept) == 0 && (positive || len(e.Packages) > 0) {
		return e, false
	}
	e.Packages = kept
	return e, true
}
