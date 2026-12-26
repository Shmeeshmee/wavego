package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/models"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	sharedsvc "github.com/Shmeeshmee/wavego/internal/shared"
	"github.com/Shmeeshmee/wavego/internal/startorder"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The plan store as the tools see it (v1.9 SPEC §5, INTERFACES §6).

// ToolPlan is the tool that stores, reads, lists and removes stored plans.
const ToolPlan = "wave_plan"

// StorePrefix forces a plan argument to name a stored plan: "store:<name>".
const StorePrefix = "store:"

// PlanStore is what the tools need of the plan store; *planstore.Store has it, tests use a fake.
type PlanStore interface {
	Put(project, name string, files map[string][]byte, check func(core.PlanSource) []planstore.Problem) (planstore.Info, []planstore.Problem, error)
	Get(project, name string) (core.PlanSource, planstore.Info, error)
	List(project string) ([]planstore.Info, error)
	Remove(project, name string) error
}

// PlanIn is the input of wave_plan.
type PlanIn struct {
	Action string            `json:"action"`
	Repo   string            `json:"repo"`
	Name   string            `json:"name,omitempty"`
	Files  map[string]string `json:"files,omitempty"`
	File   string            `json:"file,omitempty"`
}

// planDef is wave_plan as tools/list gives it.
var planDef = toolDef{ToolPlan, "Store, read, list or remove a plan kept outside the repository, in wavego's plan store. " +
	"put checks the files and stores them (nothing is written into the repository) and answers with the packages, " +
	"the batches (for a plan with an after column its longest chain and how many packages can run at once) " +
	"and any warnings, or every problem and stores nothing; get lists a stored plan's files, or with " +
	"file returns one file's text; list gives the stored plans with their last run; remove deletes one that no run " +
	"is using. Start a stored plan with wave_start and its name.",
	[]byte(`{"type":"object","properties":{` +
		`"action":{"type":"string","enum":["put","get","list","remove"],"description":"put, get, list or remove"},` +
		`"repo":{"type":"string","description":"the repository the plan belongs to, an absolute path listed in mcp.allow_repos"},` +
		`"name":{"type":"string","description":"the plan's name: lowercase letters, digits, '.', '-' and '_', such as v1.9; not for list"},` +
		`"files":{"type":"object","additionalProperties":{"type":"string"},"description":"put: file name to text, such as RUN.tsv, IMPLEMENTATION_PLAN.md, SPEC.md"},` +
		`"file":{"type":"string","description":"get: one file of the plan to return"}` +
		`},"required":["action","repo"],"additionalProperties":false}`)}

// PlanHistory is what a plan check estimates turn budgets from (v2.20 SPEC B1): the project, the repository
// whose files the briefs inline, the history samples and run.turn_too_big (0: its default). Runs, the
// history's lines, give the warnings about Reads entries inlined and never used (SPEC U1).
type PlanHistory struct {
	Project, Repo string
	Samples       []budget.Sample
	TooBig        int
	Runs          []store.HistoryLine
}

// CheckPlan checks a plan before it is stored: the errors that stop it from running, and warnings that do
// not (a package section that makes its brief bigger than the size warning, a package off the plan's own model or effort,
// a model pinned to a version).
// Given a PlanHistory, it also warns about every package whose turn budget is over run.turn_too_big, and
// about every Reads entry inlined and never used in the project's last three runs that inlined it, and about every
// "own:" service that the repository does not share.
func CheckPlan(src core.PlanSource, h ...PlanHistory) (problems []planstore.Problem, warnings []string) {
	var hp *PlanHistory
	if len(h) > 0 {
		hp = &h[0]
	}
	problems, warnings, _ = checkPlan(src, hp)
	return problems, warnings
}

// checkPlan is CheckPlan that also returns, with a history, each package's turn budget line.
func checkPlan(src core.PlanSource, h *PlanHistory) (problems []planstore.Problem, warnings, turns []string) {
	p, err := plan.Load(src)
	if err != nil {
		msg := err.Error()
		// Name the file, not the place the store reads it from.
		if i := strings.Index(msg, plan.RunFile+": "); i >= 0 {
			msg = msg[i+len(plan.RunFile)+2:]
		}
		return []planstore.Problem{{File: plan.RunFile, Message: msg}}, nil, nil
	}
	const impl = "IMPLEMENTATION_PLAN.md"
	md, err := src.ReadFile(impl)
	if err != nil {
		return []planstore.Problem{{File: impl, Message: "missing; every plan needs one, with a section for each package"}}, nil, nil
	}
	warn := config.Default().Run.BriefWarn
	for _, pk := range p.Packages {
		sec, err := plan.Section(md, pk.ID)
		if err != nil || strings.TrimSpace(sec) == "" {
			problems = append(problems, planstore.Problem{File: impl,
				Message: fmt.Sprintf("package %s has no section; add a heading that starts with %q", pk.ID, string(pk.ID)+" ")})
			continue
		}
		if int64(len(sec)) > warn {
			warnings = append(warnings, fmt.Sprintf("package %s: its section alone is %d KB, so its brief will be over "+
				"the %d KB size warning", pk.ID, (len(sec)+1023)/1024, warn>>10))
		}
		// Compared with the plan's own "# model:" and "# effort:" (v2.3 SPEC §4): an empty column never warns.
		if m := pk.Model; m != "" && m != p.Defaults.Model {
			warnings = append(warnings, fmt.Sprintf("package %s runs on the model %s, not the plan's %s", pk.ID, m, orNone(p.Defaults.Model)))
		}
		if e := pk.Effort; e != "" && e != p.Defaults.Effort {
			warnings = append(warnings, fmt.Sprintf("package %s runs at the effort %s, not the plan's %s", pk.ID, e, orNone(p.Defaults.Effort)))
		}
		if h != nil {
			line, w := h.turns(src, p, pk, sec)
			turns = append(turns, line)
			if w != "" {
				warnings = append(warnings, w)
			}
		}
	}
	warnings = append(warnings, pinnedModels(p)...)
	warnings = append(warnings, plan.Warnings(p)...)
	if h != nil {
		warnings = append(warnings, ownServices(p, h.Repo)...)
		warnings = append(warnings, budget.UnusedWarnings(src, p, h.Project, h.Runs)...)
	}
	return problems, warnings, turns
}

// ownServices warns about each "own:" of p that changes nothing in the repository at repo (v2.35 SPEC H3). A
// services.conf that cannot be read says nothing here: doctor and the dry run name its error.
func ownServices(p *core.Plan, repo string) []string {
	if !filepath.IsAbs(repo) {
		return nil
	}
	if _, err := os.Stat(repo); err != nil {
		return nil
	}
	var f *sharedsvc.File
	data, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(sharedsvc.Path)))
	if err == nil {
		f, err = sharedsvc.Parse(data, nil)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return brief.OwnWarnings(p, f, nil)
}

// pinnedModels warns about the full model versions p names in its header, its integrate-model and its rows: one
// line per version, however many places name it (v2.30 SPEC S1).
func pinnedModels(p *core.Plan) []string {
	type pin struct {
		name             string
		places, packages []string
	}
	var pins []*pin
	find := func(name string) *pin {
		if _, pinned := models.Pinned(name); !pinned {
			return nil
		}
		for _, x := range pins {
			if strings.EqualFold(x.name, name) {
				return x
			}
		}
		x := &pin{name: name}
		pins = append(pins, x)
		return x
	}
	if x := find(p.Defaults.Model); x != nil {
		x.places = append(x.places, "model")
	}
	if x := find(p.Integrate.Model); x != nil {
		x.places = append(x.places, "integrate-model")
	}
	for _, pk := range p.Packages {
		if x := find(pk.Model); x != nil {
			x.packages = append(x.packages, string(pk.ID))
		}
	}
	var out []string
	for _, x := range pins {
		places := x.places
		switch len(x.packages) {
		case 0:
		case 1:
			places = append(places, "package "+x.packages[0])
		default:
			places = append(places, "packages "+strings.Join(x.packages, " "))
		}
		where := "the plan (" + strings.Join(places, ", ") + ")"
		if len(x.places) == 0 && len(x.packages) == 1 {
			where = places[0]
		}
		out = append(out, models.Warning(where, x.name))
	}
	return out
}

// turns is a package's turn budget line and its too-big warning ("" for none), from the size of its brief
// with the inlined reads (its section's size when the brief cannot be built).
func (h *PlanHistory) turns(src core.PlanSource, p *core.Plan, pk core.Package, sec string) (line, warning string) {
	cfg := config.Default().Run
	tooBig := h.TooBig
	if tooBig <= 0 {
		tooBig = cfg.TurnTooBig
	}
	root := h.Repo
	if !filepath.IsAbs(root) {
		root = string(filepath.Separator) + "repo"
	}
	dir := filepath.Join(root, ".wavego-check", string(pk.ID))
	size := len(sec)
	out, err := brief.Package(brief.PackageInput{Plan: p, Pkg: pk, RepoRoot: root, Worktree: dir, Branch: "check",
		ReportPath: filepath.Join(dir, "report.md"), BriefPath: filepath.Join(dir, "brief.md"),
		InlineFile: cfg.InlineFile, InlineTotal: cfg.InlineTotal, Source: src, NoProgress: src.Kind() == core.PlanStore})
	if err == nil {
		size = max(out.BytesWithInlined, out.Bytes)
	}
	typ := plan.TypeOf(p, pk.ID)
	b := budget.Estimate(pk, p, h.Project, size, h.Samples)
	return budget.Line(pk.ID, typ, b), budget.TooBig(pk.ID, typ, b, tooBig, budget.Typical(h.Project, typ, h.Samples))
}

// orNone names a plan header's value, or says the plan has none.
func orNone(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

// planFileName checks the name of a file of a plan: relative, in slash form, inside the plan.
func planFileName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("a file needs a name, such as RUN.tsv")
	}
	clean := path.Clean(name)
	if strings.Contains(name, "\\") || path.IsAbs(name) || clean != name || clean == "." || clean == ".." ||
		strings.HasPrefix(clean, "../") {
		return fmt.Errorf("the file name %q is not a file inside the plan; use a relative name such as RUN.tsv or notes/a.md", name)
	}
	return nil
}

// planHistory is what wave_plan put estimates turn budgets from: the history samples of the run store (none
// when the store keeps no history file it can name).
func (s *server) planHistory(repo, project string) PlanHistory {
	h := PlanHistory{Project: project, Repo: repo}
	if s.d.TurnTooBig != nil {
		h.TooBig = s.d.TurnTooBig()
	}
	if st, ok := s.d.Store.(interface{ Home() string }); ok {
		h.Samples, _ = budget.ReadHistory(st.Home())
		h.Runs, _ = budget.ReadRuns(st.Home())
	}
	return h
}

// project returns the project of a normalized repository: Deps.Project, else the store's name for it.
func (s *server) project(repo string) (string, error) {
	if s.d.Project != nil {
		return s.d.Project(repo)
	}
	if p, ok := s.d.Store.(interface {
		ProjectName(string) (string, error)
	}); ok {
		return p.ProjectName(repo)
	}
	return filepath.Base(repo), nil
}

// planResult types (INTERFACES §6).
type putOut struct {
	Name     string              `json:"name,omitempty"`
	Packages int                 `json:"packages,omitempty"`
	Batches  [][]string          `json:"batches,omitempty"`
	Turns    []string            `json:"turns,omitempty"` // each package's turn budget (v2.20 SPEC B1)
	Warnings []string            `json:"warnings,omitempty"`
	Graph    *PlanGraph          `json:"graph,omitempty"`    // a graph plan's longest chain (v2.33 SPEC G5)
	Estimate *FlowEstimate       `json:"estimate,omitempty"` // the plan's wall time and cost (v2.21 SPEC E2)
	Stored   bool                `json:"stored"`
	Problems []planstore.Problem `json:"problems,omitempty"`
}

// PlanGraph is what a put answers about a plan whose packages wait on each other.
type PlanGraph struct {
	LongestChain []string `json:"longest_chain"`
	LongestTime  string   `json:"longest_time"` // "1h35m"
	AtOnce       int      `json:"at_once"`      // how many packages can run at once
}

// OrderOf is how a graph plan would run, estimated from the project's history; nil for a plan with batches or one
// that cannot be read.
func OrderOf(src core.PlanSource, project string, runs []store.HistoryLine, at time.Time) *startorder.Order {
	if src == nil {
		return nil
	}
	p, err := plan.Load(src)
	if err != nil || !p.Graph {
		return nil
	}
	o, err := startorder.Of(p, nil, project, runs, at)
	if err != nil {
		return nil
	}
	return o
}

// planEstimate estimates a stored plan through the run store when it is a core.Estimator (*store.Store is),
// nil when it is not or the plan cannot be read. The session limit is memory.max_sessions, read through
// Deps.MaxSessions (the default when it is nil or gives 0). The answer has wave_flow's estimate shape.
func (s *server) planEstimate(src core.PlanSource, project string) *FlowEstimate {
	est, ok := s.d.Store.(core.Estimator)
	if !ok || src == nil {
		return nil
	}
	p, err := plan.Load(src)
	if err != nil {
		return nil
	}
	lanes := config.Default().Memory.MaxSessions
	if s.d.MaxSessions != nil {
		if n := s.d.MaxSessions(); n > 0 {
			lanes = n
		}
	}
	return FlowEstimateOf(est.EstimatePlan(store.ShapeOf(p, project, lanes), s.d.Now()))
}

type fileOut struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
}

type storedOut struct {
	Name       string    `json:"name"`
	Packages   int       `json:"packages"`
	PutAt      time.Time `json:"put_at"`
	LastRun    string    `json:"last_run,omitempty"`
	LastStatus string    `json:"last_status,omitempty"`
}

func (s *server) plan(_ context.Context, in PlanIn) (string, error) {
	repo, err := s.allowed(in.Repo)
	if err != nil {
		return "", err
	}
	switch in.Action {
	case "put", "get", "list", "remove":
	default:
		return "", fmt.Errorf("action %q: give put, get, list or remove", in.Action)
	}
	if s.d.Plans == nil {
		return "", errors.New("the plan store is not available in this server; restart it with a wavego that has one")
	}
	project, err := s.project(repo)
	if err != nil {
		return "", err
	}
	if in.Action == "list" {
		return s.planList(repo, project)
	}
	name := strings.TrimSpace(in.Name)
	if err := planstore.ValidName(name); err != nil {
		return "", err
	}
	switch in.Action {
	case "put":
		return s.planPut(repo, project, name, in.Files)
	case "get":
		return s.planGet(project, name, in.File)
	default:
		return s.planRemove(repo, project, name)
	}
}

func (s *server) planPut(repo, project, name string, files map[string]string) (string, error) {
	if len(files) == 0 {
		return "", errors.New("give files: the plan's files by name, at least RUN.tsv and IMPLEMENTATION_PLAN.md")
	}
	var bad []planstore.Problem
	data := map[string][]byte{}
	for n, text := range files {
		if err := planFileName(n); err != nil {
			bad = append(bad, planstore.Problem{File: n, Message: err.Error()})
			continue
		}
		data[n] = []byte(text)
	}
	if len(bad) > 0 {
		sort.Slice(bad, func(i, j int) bool { return bad[i].File < bad[j].File })
		return jsonResult(putOut{Stored: false, Problems: bad})
	}
	var warnings, turns []string
	var checked core.PlanSource
	hist := s.planHistory(repo, project)
	check := func(src core.PlanSource) []planstore.Problem {
		p, w, tl := checkPlan(src, &hist)
		warnings, turns, checked = w, tl, src
		return p
	}
	info, problems, err := s.d.Plans.Put(project, name, data, check)
	if err != nil {
		return "", err
	}
	if len(problems) > 0 {
		return jsonResult(putOut{Stored: false, Problems: problems})
	}
	var pg *PlanGraph
	if o := OrderOf(checked, project, hist.Runs, s.d.Now()); o != nil {
		pg = &PlanGraph{LongestTime: core.EstimateDuration(o.LongestTime()), AtOnce: o.AtOnce}
		for _, id := range o.Longest {
			pg.LongestChain = append(pg.LongestChain, string(id))
		}
		warnings = append(warnings, o.Warnings()...)
	}
	if id := s.activeOfStored(repo, project, name); id != "" {
		warnings = append(warnings, fmt.Sprintf("run %s of this plan is active; it keeps the version it started with", id))
	}
	return jsonResult(putOut{Name: name, Packages: info.Packages, Batches: info.Batches, Turns: turns, Warnings: warnings,
		Graph: pg, Estimate: s.planEstimate(checked, project), Stored: true})
}

func (s *server) planGet(project, name, file string) (string, error) {
	src, info, err := s.d.Plans.Get(project, name)
	if err != nil {
		return "", storeErr(err, project, name)
	}
	if file == "" {
		out := struct {
			Name  string    `json:"name"`
			Files []fileOut `json:"files"`
		}{Name: name, Files: []fileOut{}}
		for _, f := range info.Files {
			out.Files = append(out.Files, fileOut{Name: f.Name, Bytes: f.Bytes})
		}
		return jsonResult(out)
	}
	if err := planFileName(file); err != nil {
		return "", err
	}
	names, err := src.Files()
	if err != nil {
		return "", err
	}
	if !containsString(names, file) {
		return "", fmt.Errorf("the stored plan %s has no file %s; get without file lists its files", name, file)
	}
	b, err := src.ReadFile(file)
	if err != nil {
		return "", err
	}
	return jsonResult(map[string]string{"name": name, "file": file, "text": string(b)})
}

func (s *server) planList(repo, project string) (string, error) {
	infos, err := s.d.Plans.List(project)
	if err != nil {
		return "", err
	}
	out := struct {
		Plans []storedOut `json:"plans"`
		Note  string      `json:"note,omitempty"`
	}{Plans: []storedOut{}}
	for _, in := range infos {
		o := storedOut{Name: in.Name, Packages: in.Packages, PutAt: in.PutAt}
		if r, ok := s.lastRunOf(repo, project, in.Name); ok {
			o.LastRun, o.LastStatus = r.ID, r.Status
		}
		out.Plans = append(out.Plans, o)
	}
	if len(out.Plans) == 0 {
		out.Note = "no plan is stored for " + repo + "; wave_plan with action put stores one"
	}
	return jsonResult(out)
}

func (s *server) planRemove(repo, project, name string) (string, error) {
	if _, _, err := s.d.Plans.Get(project, name); err != nil {
		return "", storeErr(err, project, name)
	}
	if id := s.activeOfStored(repo, project, name); id != "" {
		return "", fmt.Errorf("refused: run %s of the stored plan %s is active or waiting; stop it first (wave_stop)", id, name)
	}
	if err := s.d.Plans.Remove(project, name); err != nil {
		return "", storeErr(err, project, name)
	}
	return jsonResult(map[string]bool{"removed": true})
}

// storeErr says what a store error means to the chat.
func storeErr(err error, project, name string) error {
	switch {
	case errors.Is(err, planstore.ErrNotFound):
		return fmt.Errorf("no stored plan %s in project %s; wave_plan with action list lists them", name, project)
	case errors.Is(err, planstore.ErrInUse):
		return fmt.Errorf("refused: a run of the stored plan %s is active or waiting; stop it first (wave_stop)", name)
	}
	return err
}

// prefixOf returns the prefix of a stored plan, "" when it cannot be read.
func (s *server) prefixOf(project, name string) string {
	src, _, err := s.d.Plans.Get(project, name)
	if err != nil {
		return ""
	}
	p, err := plan.Load(src)
	if err != nil {
		return ""
	}
	return p.Prefix
}

// activeOfStored returns the active or waiting run of a stored plan's prefix in repo, "" when there is none.
func (s *server) activeOfStored(repo, project, name string) string {
	prefix := s.prefixOf(project, name)
	if prefix == "" {
		return ""
	}
	if r, ok, _ := s.d.Store.Active(repo, prefix); ok {
		return r.ID()
	}
	if w := s.waitingRuns(repo, prefix); len(w) > 0 {
		return w[len(w)-1].ID
	}
	return ""
}

// lastRunOf returns the newest run of a stored plan in repo: a run that names the plan, else one of its
// prefix.
func (s *server) lastRunOf(repo, project, name string) (core.RunSummary, bool) {
	runs, err := s.d.Store.Runs(core.RunFilter{})
	if err != nil {
		return core.RunSummary{}, false
	}
	prefix := s.prefixOf(project, name)
	var best core.RunSummary
	found := false
	for _, r := range runs {
		if normRepo(r.Repo) != repo {
			continue
		}
		if r.Plan != name && r.Plan != StorePrefix+name && (prefix == "" || r.Prefix != prefix) {
			continue
		}
		if !found || r.Started.After(best.Started) {
			best, found = r, true
		}
	}
	return best, found
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// storedPlans returns the stored plans of a repository as wave_projects lists them, each marked stored.
func (s *server) storedPlans(repo string) ([]planOut, error) {
	if s.d.Plans == nil {
		return nil, nil
	}
	project, err := s.project(repo)
	if err != nil {
		return nil, err
	}
	infos, err := s.d.Plans.List(project)
	if err != nil {
		return nil, err
	}
	var out []planOut
	for _, in := range infos {
		po := planOut{Dir: in.Name, Packages: in.Packages, Stored: true}
		src, _, err := s.d.Plans.Get(project, in.Name)
		var pl *core.Plan
		if err == nil {
			pl, err = plan.Load(src)
		}
		if err != nil {
			po.Error = oneLine(err.Error(), 200)
		} else {
			po.Prefix, po.Title, po.Packages = pl.Prefix, pl.Title, len(pl.Packages)
			if r, ok, _ := s.d.Store.Active(repo, pl.Prefix); ok {
				po.Active = r.ID()
			}
			for _, st := range s.waitingRuns(repo, pl.Prefix) {
				po.Waiting = append(po.Waiting, waitOut{Run: st.ID, After: st.After, Branch: st.AfterBranch})
			}
		}
		out = append(out, po)
	}
	return out, nil
}

// resolve finds the plan wave_start names (SPEC §5): through Deps.ResolvePlan when it is set, else as a
// folder of the repository, as before v1.9.
func (s *server) resolve(repo, arg string) (core.PlanSource, error) {
	if s.d.ResolvePlan != nil && s.d.Plans != nil {
		project, err := s.project(repo)
		if err != nil {
			return nil, err
		}
		return s.d.ResolvePlan(repo, project, arg)
	}
	if strings.HasPrefix(arg, StorePrefix) {
		return nil, errors.New("the plan store is not available in this server; give the plan folder relative to the repository")
	}
	return plan.RepoDir(repo, arg), nil
}
