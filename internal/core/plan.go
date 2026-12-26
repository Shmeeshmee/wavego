// Package core holds the types and interfaces every wavego package shares (docs/DESIGN.md).
package core

import (
	"sort"
	"strings"
	"time"
)

// PackageID names a package of a plan, such as "1.3". Ids are strings: "1.10" is not "1.1".
type PackageID string

// PRMode says when pull requests are opened: "" (config default), "none", "plan" or "batch".
type PRMode string

// The pull request modes.
const (
	PRDefault PRMode = ""
	PRNone    PRMode = "none"
	PRPlan    PRMode = "plan"
	PRBatch   PRMode = "batch"
)

// Valid reports whether m is one of the known modes.
func (m PRMode) Valid() bool {
	switch m {
	case PRDefault, PRNone, PRPlan, PRBatch:
		return true
	}
	return false
}

// Settings are the model and effort of a session; empty fields mean the next default.
type Settings struct{ Model, Effort string }

// Where a session's model or effort came from.
const (
	FromRow     = "row"     // the package's row
	FromPlan    = "plan"    // the plan's header
	FromProject = "project" // the project's setting
	FromMachine = "machine" // the machine's setting
	FromClaude  = "claude"  // named nowhere: the claude command decides
)

// Sourced is a model and an effort, each with where it came from.
type Sourced struct {
	Settings
	ModelFrom, EffortFrom string
}

// over puts the values s names, which came from from, above below.
func (s Settings) over(below Sourced, from string) Sourced {
	if s.Model != "" {
		below.Model, below.ModelFrom = s.Model, from
	}
	if s.Effort != "" {
		below.Effort, below.EffortFrom = s.Effort, from
	}
	return below
}

// orClaude says that the claude command decides what is named nowhere.
func (s Sourced) orClaude() Sourced {
	if s.Model == "" {
		s.ModelFrom = FromClaude
	}
	if s.Effort == "" {
		s.EffortFrom = FromClaude
	}
	return s
}

// Package is one row of RUN.tsv.
type Package struct {
	ID       PackageID
	Tickets  []string
	Title    string
	Hold     bool
	Settings // empty fields mean: the plan default
	// Services are the compose services the package may start: nil for the plan's default, {"none"},
	// {"all"}, or service names (v1.4 SPEC §6).
	Services []string
	// Type is the package's kind of work from the type column, such as "contracts" or "ui" (v1.7); "":
	// the plan's DefaultType.
	Type string
	// Turns is the package's turn budget from the turns column (v2.20 SPEC B1); 0: unset.
	Turns int
	// After are the packages it waits on, from the after column, once each (v2.33 SPEC G1); nil: none.
	After []PackageID
}

// Plan is a parsed plan folder: the RUN.tsv header and rows.
type Plan struct {
	Dir         string // relative to the repo root, no trailing slash
	Prefix      string
	Title, Base string        // Base defaults to "main"
	Defaults    Settings      // "# model:", "# effort:"
	Integrate   Settings      // "# integrate-model:", "# integrate-effort:"
	Timeout     time.Duration // 0: config default
	IdleTimeout time.Duration
	MemEstimate int64  // bytes; 0: learned
	CheckMem    string // "# check-mem:" as written ("6G", "off"); "": the config's check.memory (v2.7)
	PR          PRMode
	MCP         string        // "", "none", "inherit": from "# mcp:"
	Purge       string        // "", "plan", "keep": from "# purge:"
	Budget      float64       // dollars, from "# budget: 25" or "# budget: $25"; 0: none
	Batches     [][]PackageID // from "# batch:" lines, may be empty
	// Services is the plan's default from "# services:"; nil: the plan does not use the setting. plan.Load
	// sets it to {"none"} for a plan that has the services column but not the header.
	Services []string
	// IntegrateServices is "# integrate-services:"; nil: Services.
	IntegrateServices []string
	DefaultType       string    // "# type:"; "" when the plan has none
	DefaultTurns      int       // "# turns:", the turn budget of a package without its own (v2.20); 0: none
	Packages          []Package // file order
	// Graph is true for a plan with the after column (v2.33 SPEC G1): its packages start when what they wait on
	// is merged, and Batches is one batch of every package, in file order.
	Graph bool
	// MergeCheck is "# merge-check:" as written: the command wavego runs after merging in a graph run; "": none.
	MergeCheck string
}

// Package returns the row with the given id.
func (p *Plan) Package(id PackageID) (Package, bool) {
	for _, pk := range p.Packages {
		if pk.ID == id {
			return pk, true
		}
	}
	return Package{}, false
}

// Resolve returns the settings of a package: the package's own, then the plan default, then cfg.
func (p *Plan) Resolve(id PackageID, cfg Settings) Settings {
	s := Settings{}
	if pk, ok := p.Package(id); ok {
		s = pk.Settings
	}
	if s.Model == "" {
		s.Model = p.Defaults.Model
	}
	if s.Effort == "" {
		s.Effort = p.Defaults.Effort
	}
	if s.Model == "" {
		s.Model = cfg.Model
	}
	if s.Effort == "" {
		s.Effort = cfg.Effort
	}
	return s
}

// ResolveFrom returns the settings of a package and where each came from: the package's row, then the plan's
// header, then below (the project's and the machine's settings).
func (p *Plan) ResolveFrom(id PackageID, below Sourced) Sourced {
	s := p.Defaults.over(below, FromPlan)
	if pk, ok := p.Package(id); ok {
		s = pk.Settings.over(s, FromRow)
	}
	return s.orClaude()
}

// ResolveIntegration returns the settings of the plan's integrations and where each came from: the header's
// integrate-model and integrate-effort, then its model and effort, then below.
func (p *Plan) ResolveIntegration(below Sourced) Sourced {
	return p.Integrate.over(p.Defaults.over(below, FromPlan), FromPlan).orClaude()
}

// The words of a services value.
const (
	ServicesNone = "none"
	ServicesAll  = "all"
)

// OwnPrefix before a service of a services value, as in "own:db", gives the package a server of its own where
// the run would share one (v2.35 SPEC H3).
const OwnPrefix = "own:"

// OwnService returns the service that a word of a services value names, and whether it asks for the package's own.
func OwnService(word string) (service string, own bool) { return strings.CutPrefix(word, OwnPrefix) }

// The memory classes of a lease (v1.4 SPEC §6).
const (
	ClassBare  = "bare"
	ClassStack = "stack"
	ClassSvc   = "svc:" // followed by the sorted service names, joined by commas
)

// usesServices reports whether the plan uses the services setting: the header or any package's value.
func (p *Plan) usesServices() bool {
	if p.Services != nil || p.IntegrateServices != nil {
		return true
	}
	for _, pk := range p.Packages {
		if pk.Services != nil {
			return true
		}
	}
	return false
}

// ServicesFor returns the services package id may start: its own value, else the plan's default, else
// {"none"}. set is false for a plan that does not use the setting (its sessions start what they like).
func (p *Plan) ServicesFor(id PackageID) (services []string, set bool) {
	if !p.usesServices() {
		return nil, false
	}
	if pk, ok := p.Package(id); ok && pk.Services != nil {
		return pk.Services, true
	}
	if p.Services != nil {
		return p.Services, true
	}
	return []string{ServicesNone}, true
}

// ServiceClass returns the memory class of a lease: "stack" for a plan without the setting or for "all",
// "bare" for "none" (or nothing), else "svc:" and the sorted names, such as "svc:db,redis". "own:db" counts as db.
func ServiceClass(services []string, set bool) string {
	if !set {
		return ClassStack
	}
	var names []string
	seen := map[string]bool{}
	for _, s := range services {
		s, _ = OwnService(strings.TrimSpace(s))
		switch {
		case s == ServicesAll:
			return ClassStack
		case s == "" || s == ServicesNone || seen[s]:
			continue
		}
		seen[s] = true
		names = append(names, s)
	}
	if len(names) == 0 {
		return ClassBare
	}
	sort.Strings(names)
	return ClassSvc + strings.Join(names, ",")
}
