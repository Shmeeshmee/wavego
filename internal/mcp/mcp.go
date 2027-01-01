// Package mcp is the MCP server on stdio (SPEC §12): small tools to store plans, start, follow, read and stop runs,
// to land reviewed pull requests, to create, list, show and poll tickets (wave_tickets), to see a page
// (wave_look) and to tidy the board (wave_tidy),
// in the repositories of mcp.allow_repos and those directly inside a folder of mcp.allow_parents. It reads
// the allow list again at the start of every tool call, so a change needs no restart. It starts runs only by executing its own binary with --detach, and
// never waits for a run.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/buildinfo"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/shot"
)

// Tool names, in the order the server lists them.
const (
	ToolProjects = "wave_projects"
	ToolStart    = "wave_start"
	ToolStatus   = "wave_status"
	ToolReport   = "wave_report"
	ToolStop     = "wave_stop"
	ToolResume   = "wave_resume"
	ToolQueue    = "wave_queue"
	ToolLand     = "wave_land"
	ToolFlow     = "wave_flow" // v2.14 SPEC F1
	ToolSync     = "wave_sync" // v2.14 SPEC S1
)

// Tools are the names of every tool the server offers.
var Tools = []string{ToolProjects, ToolStart, ToolPlan, ToolStatus, ToolReport, ToolStop, ToolResume, ToolQueue, ToolLand, ToolAnswer, ToolFlow, ToolSync, ToolTickets, ToolTest, ToolLook, ToolTidy, ToolProgress}

// DefaultWait is how long a tool waits for a command it executes (run, resume, stop) before answering anyway.
const DefaultWait = 1500 * time.Millisecond

// DefaultLandWait is how long wave_land with dry_run waits for `wavego land --dry-run`, which reads the pull
// requests from the forge, before saying it is still reading.
const DefaultLandWait = 30 * time.Second

// LandPrefix is the plan prefix of land runs; their active run is found under it.
const LandPrefix = "land"

// StatusLimit is the most characters wave_status returns.
const StatusLimit = 4000

// ReportLimit is the most characters wave_report returns.
const ReportLimit = 30000

// Deps is what the server reads and runs.
type Deps struct {
	AllowRepos   []string // mcp.allow_repos of the config; used when LoadConfig is nil
	AllowParents []string // mcp.allow_parents of the config; used when LoadConfig is nil
	// LoadConfig reads the [mcp] table again; it is called at the start of every tool call. Nil: the allow
	// lists above stay as given.
	LoadConfig func() (config.MCP, error)
	Store      core.Store                 // the run history; required
	OpenQueue  func() (core.Queue, error) // opens the machine's queue; nil: wave_queue says it is unavailable
	Runner     core.Runner                // executes Self; core.ExecRunner{} outside tests
	Self       string                     // the wavego binary (os.Executable)
	Version    string                     // reported to the client
	// Build is the build of this wavego, answered by wave_projects as wavego_version (v2.1); zero: the
	// running binary's (buildinfo.Get).
	Build    buildinfo.Info
	Wait     time.Duration // 0: DefaultWait
	LandWait time.Duration // wave_land dry_run; 0: DefaultLandWait
	// Plans is the plan store (v1.9); nil: wave_plan says it is unavailable and wave_start takes folders only.
	Plans PlanStore
	// TurnTooBig reads run.turn_too_big for the turn warnings of wave_plan put (v2.20 SPEC B1); it is called
	// at every plan check. Nil, or 0: the default.
	TurnTooBig func() int
	// MaxSessions reads memory.max_sessions for the estimate of wave_plan put (v2.21 SPEC E2); it is called at
	// every put. Nil, or 0: the default.
	MaxSessions func() int
	// Project names the project of a repository; nil: the run store's name for it (as runs are named).
	Project func(repo string) (string, error)
	// ResolvePlan is cli.ResolvePlan for the repository at repo; nil: wave_start takes plan folders only.
	ResolvePlan func(repo, project, arg string) (core.PlanSource, error)
	// Warn receives the server's warnings, such as what the repair of the plan store did; nil: standard error.
	// Never the protocol stream.
	Warn io.Writer
	// Progress gives the last progress of each running package of a run, kept by the run's supervisor (v2.5
	// SPEC §2); nil: only what the run's state carries.
	Progress func(runID string) map[core.PackageID]core.Progress
	// Page starts a page server of its own for a picture, on a free loopback port, and returns its address and
	// its end (v2.28 SPEC S7); nil: wave_look says it is not available.
	Page func(ctx context.Context) (base string, stop func(), err error)
	// Shoot takes the picture; nil: with the browser found on PATH.
	Shoot func(ctx context.Context, base string, p shot.Page) (jpeg []byte, err error)
	// Hidden keeps what the owner removed from the board (hidden.Store, v2.28 SPEC S1); nil: wave_tidy says it
	// is not available.
	Hidden Hidden
	// Now is the clock of "last progress 2 min ago"; nil: time.Now.
	Now func() time.Time
}

// server holds the deps and the normalized allow list.
type server struct {
	d       Deps
	allow   map[string]string // normalized path -> path as configured (allow_repos)
	order   []string          // normalized allow_repos in config order
	parents []string          // normalized allow_parents in config order

	stale *staleWatch // whether another wavego is installed by now

	mu      sync.Mutex
	runRepo map[string]string // run id -> repository, for queue leases
}

// repairPlans puts back what an interrupted put left in the plan store (v2.0 SPEC §2) when Plans can repair
// itself, as *planstore.Store can, and warns about each plan put back and each half-written folder removed.
// Serve calls it once, when the server starts.
func (s *server) repairPlans() {
	r, ok := s.d.Plans.(interface {
		Repair() (restored, removed []string, err error)
	})
	if !ok {
		return
	}
	w := s.d.Warn
	if w == nil {
		w = os.Stderr
	}
	restored, removed, err := r.Repair()
	for _, p := range restored {
		fmt.Fprintf(w, "wavego mcp: warning: the stored plan %s was missing after an interrupted put; its version before (%s.prev) was put back\n", p, path.Base(p))
	}
	for _, p := range removed {
		fmt.Fprintf(w, "wavego mcp: warning: the half-written plan folder %s, left by an interrupted put, was removed\n", p)
	}
	if err != nil {
		fmt.Fprintf(w, "wavego mcp: warning: the plan store could not be repaired: %v; check the permissions of its folders\n", err)
	}
}

// newServer returns the server with the deps filled in and the allow list normalized.
func newServer(d Deps) *server {
	if d.Wait <= 0 {
		d.Wait = DefaultWait
	}
	if d.LandWait <= 0 {
		d.LandWait = DefaultLandWait
	}
	if d.Runner == nil {
		d.Runner = core.ExecRunner{}
	}
	if d.Build == (buildinfo.Info{}) {
		d.Build = buildinfo.Get()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	s := &server{d: d, runRepo: map[string]string{}, stale: newStaleWatch(d.Self, d.Version, d.Now, d.Runner)}
	s.setAllow(config.MCP{AllowRepos: d.AllowRepos, AllowParents: d.AllowParents})
	return s
}

// setAllow replaces the allow list with the one of cfg.
func (s *server) setAllow(cfg config.MCP) {
	s.allow, s.order, s.parents = map[string]string{}, nil, nil
	for _, r := range cfg.AllowRepos {
		n := normRepo(r)
		if n == "" {
			continue
		}
		if _, dup := s.allow[n]; !dup {
			s.allow[n] = r
			s.order = append(s.order, n)
		}
	}
	seen := map[string]bool{}
	for _, p := range cfg.AllowParents {
		n := normRepo(p)
		if n != "" && !seen[n] {
			seen[n] = true
			s.parents = append(s.parents, n)
		}
	}
}

// reload reads the allow list again through d.LoadConfig, when there is one.
func (s *server) reload() error {
	if s.d.LoadConfig == nil {
		return nil
	}
	cfg, err := s.d.LoadConfig()
	if err != nil {
		return fmt.Errorf("read the allow list: %w", err)
	}
	s.setAllow(cfg)
	return nil
}

// ---- inputs ----

// ProjectsIn is the input of wave_projects.
type ProjectsIn struct {
	Repo string `json:"repo,omitempty" jsonschema:"only this repository (absolute path); default every allowed one"`
}

// StartIn is the input of wave_start.
type StartIn struct {
	Repo     string   `json:"repo" jsonschema:"the repository, an absolute path listed in mcp.allow_repos"`
	Plan     string   `json:"plan" jsonschema:"the plan folder relative to the repository, such as docs/demo"`
	Packages []string `json:"packages,omitempty" jsonschema:"packages to run as one batch; empty runs every batch (--all)"`
	PR       string   `json:"pr,omitempty" jsonschema:"pull requests: none, plan or batch; default the plan's"`
	Max      int      `json:"max,omitempty" jsonschema:"sessions of this run at once; default run.max of the config"`
	After    string   `json:"after,omitempty" jsonschema:"start once this run (a run id or a plan folder) finishes; the new run waits until then"`
	Branch   string   `json:"branch,omitempty" jsonschema:"with after: the branch the waiting run works on; default feat/<prefix>"`
	Prepare  bool     `json:"prepare,omitempty" jsonschema:"make the branch feat/<prefix> and commit the plan folder first (--prepare)"`
}

// LandIn is the input of wave_land.
type LandIn struct {
	Repo    string `json:"repo" jsonschema:"the repository, an absolute path listed in mcp.allow_repos"`
	PRs     []int  `json:"prs,omitempty" jsonschema:"pull request numbers; default the open ones wavego recorded for this repository"`
	All     bool   `json:"all,omitempty" jsonschema:"every open pull request of the signed-in user"`
	DryRun  bool   `json:"dry_run,omitempty" jsonschema:"only say what would happen to each pull request"`
	NoMerge bool   `json:"no_merge,omitempty" jsonschema:"do everything except the merge"`
	// Reviewed is the owner's say-so (v1.6 SPEC §9): a pull request with no answer on GitHub counts as
	// reviewed. A chat sets it only when the owner said in the conversation that they reviewed those pull
	// requests.
	Reviewed bool `json:"reviewed,omitempty" jsonschema:"the owner said in this conversation that they reviewed these pull requests"`
	// Note is the owner's own words for every fix session of the land (v2.16 SPEC N1): passed to wavego land
	// as --note. A chat never writes one for the owner.
	Note string `json:"note,omitempty" jsonschema:"the owner's own words from this conversation, given to every fix session of the land"`
}

// StatusIn is the input of wave_status.
type StatusIn struct {
	Run  string `json:"run,omitempty" jsonschema:"a run id; default every active or waiting run"`
	Repo string `json:"repo,omitempty" jsonschema:"only the active or waiting runs of this repository"`
}

// ReportIn is the input of wave_report.
type ReportIn struct {
	Run  string `json:"run" jsonschema:"the run id"`
	Pkg  string `json:"pkg,omitempty" jsonschema:"one package's report (such as 1.2, or batch-1 for an integration); default the run summary"`
	Full bool   `json:"full,omitempty" jsonschema:"the whole run report (RUN-REPORT.md) instead of the summary"`
}

// StopIn is the input of wave_stop.
type StopIn struct {
	Run string `json:"run" jsonschema:"the run id"`
	Now bool   `json:"now,omitempty" jsonschema:"stop the sessions now instead of draining"`
}

// ResumeIn is the input of wave_resume.
type ResumeIn struct {
	Run string `json:"run" jsonschema:"the run id of a stopped run"`
	Max int    `json:"max,omitempty" jsonschema:"sessions at once; default as the run started"`
	// Unhold releases holds (v2.3 SPEC §3): passed to wavego resume as --unhold.
	Unhold []string `json:"unhold,omitempty" jsonschema:"package ids of the run whose hold to release, or all"`
	// ReloadPlan takes the stored plan again (v2.7 SPEC §6): passed to wavego resume as --reload-plan.
	ReloadPlan bool `json:"reload_plan,omitempty" jsonschema:"for a run of a stored plan, take the stored plan again"`
	// Note is the owner's note for every session the resume starts or continues (v2.12 SPEC Q5): passed to
	// wavego resume as --note.
	Note string `json:"note,omitempty" jsonschema:"the owner's own note, given to every session this resume starts or continues"`
	// Mem raises the memory cap of packages for this resume: passed to wavego resume as --mem.
	Mem []string `json:"mem,omitempty" jsonschema:"a higher memory cap for a package, such as 2.1=16G"`
}

// QueueIn is the input of wave_queue.
type QueueIn struct {
	Repo string `json:"repo,omitempty" jsonschema:"only the sessions of this repository's runs"`
}

// ---- allow list ----

// normRepo makes a repository path comparable: ~ expanded, absolute, cleaned, symlinks resolved when it exists.
func normRepo(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

// Norm makes a path comparable the way the allow list compares it: ~ expanded, absolute, cleaned, symlinks
// resolved when it exists.
func Norm(p string) string { return normRepo(p) }

// isRepo reports whether dir is a git repository: a .git entry (folder or file) exists in it.
func isRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// Allowed reports whether repo may be used: it is in allow_repos, or its parent folder is in
// allow_parents and repo is a git repository (a .git entry exists).
func Allowed(cfg config.MCP, repo string) bool {
	n := normRepo(repo)
	if n == "" {
		return false
	}
	for _, r := range cfg.AllowRepos {
		if normRepo(r) == n {
			return true
		}
	}
	return underParent(n, cfg.AllowParents)
}

// underParent reports whether the normalized repo is a git repository directly inside one of parents.
func underParent(n string, parents []string) bool {
	dir := filepath.Dir(n)
	if dir == n {
		return false
	}
	for _, p := range parents {
		if normRepo(p) == dir {
			return isRepo(n)
		}
	}
	return false
}

// ReposUnder returns the git repositories directly inside parent, sorted; nil when there are none or the
// folder cannot be read.
func ReposUnder(parent string) []string {
	n := normRepo(parent)
	if n == "" {
		return nil
	}
	ents, err := os.ReadDir(n)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		p := filepath.Join(n, e.Name())
		if isDir(p) && isRepo(p) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// ok reports whether a normalized repository is allowed by the list the server holds.
func (s *server) ok(n string) bool {
	if n == "" {
		return false
	}
	if _, ok := s.allow[n]; ok {
		return true
	}
	return underParent(n, s.parents)
}

// repos returns every allowed repository: allow_repos in order, then those found under each parent.
func (s *server) repos() []string {
	out := append([]string{}, s.order...)
	seen := map[string]bool{}
	for _, n := range out {
		seen[n] = true
	}
	for _, p := range s.parents {
		for _, r := range ReposUnder(p) {
			if n := normRepo(r); !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// allowed returns the normalized repository, or an error refusing it.
func (s *server) allowed(repo string) (string, error) {
	if strings.TrimSpace(repo) == "" {
		return "", errors.New("give repo, the absolute path of a repository listed in mcp.allow_repos " +
			"or directly inside a folder of mcp.allow_parents")
	}
	n := normRepo(repo)
	if s.ok(n) {
		return n, nil
	}
	return "", fmt.Errorf("refused: %s is not in mcp.allow_repos nor a git repository directly inside a "+
		"folder of mcp.allow_parents; `wavego allow %s` in a terminal adds it, with no restart", repo, repo)
}

// openRun finds a run by id alone across the allowed repositories (v2.3 SPEC §2), opens it and checks that
// its repository is allowed; an id in no allowed repository is refused with findRun's sentence.
func (s *server) openRun(id string) (core.Run, core.RunState, error) {
	id = strings.TrimSpace(id)
	repo, err := s.findRun(id)
	if err != nil {
		return nil, core.RunState{}, err
	}
	r, err := s.d.Store.OpenRun(id)
	if err != nil {
		return nil, core.RunState{}, err
	}
	st, err := r.State()
	if err != nil {
		return nil, core.RunState{}, err
	}
	if st.ID == "" || st.Repo == "" {
		s.fillUnstarted(&st, id, repo)
	}
	if s.d.Progress != nil {
		for pkg, p := range s.d.Progress(st.ID) {
			st.SetProgress(pkg, p)
		}
	}
	if _, err := s.allowed(st.Repo); err != nil {
		return nil, core.RunState{}, fmt.Errorf("run %s: %w", id, err)
	}
	return r, st, nil
}

// fillUnstarted gives a run with no run.started yet (a waiting one) the id, repository, project, plan and
// prefix of its run.json, which its state does not have.
func (s *server) fillUnstarted(st *core.RunState, id, repo string) {
	st.ID = id
	if st.Repo == "" {
		st.Repo = repo
	}
	runs, err := s.d.Store.Runs(core.RunFilter{Repo: repo, Status: st.Status})
	if err != nil {
		return
	}
	for _, rs := range runs {
		if rs.ID != id {
			continue
		}
		if st.Project == "" {
			st.Project = rs.Project
		}
		if st.Plan == "" {
			st.Plan = rs.Plan
		}
		if st.Prefix == "" {
			st.Prefix = rs.Prefix
		}
	}
}

// ---- results ----

func jsonResult(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ---- wave_projects ----

type planOut struct {
	Dir      string    `json:"dir"`
	Prefix   string    `json:"prefix,omitempty"`
	Title    string    `json:"title,omitempty"`
	Packages int       `json:"packages"`
	Active   string    `json:"active,omitempty"`
	Waiting  []waitOut `json:"waiting,omitempty"` // runs of this plan waiting for an earlier run
	Stored   bool      `json:"stored,omitempty"`  // a plan of the plan store; Dir is its name
	Error    string    `json:"error,omitempty"`
}

// waitOut is a waiting run and what it waits for.
type waitOut struct {
	Run    string `json:"run"`
	After  string `json:"after,omitempty"`
	Branch string `json:"branch,omitempty"`
}

type projectOut struct {
	Repo  string    `json:"repo"`
	Plans []planOut `json:"plans"`
	Error string    `json:"error,omitempty"`
	// Version is the line of the wavego that answers (v2.1), on every repository so the list keeps its shape.
	Version string `json:"wavego_version"`
	// Installed is the version installed since this server started, only when it is another one (v2.36 SPEC S4).
	Installed string `json:"wavego_installed,omitempty"`
}

// version is the wavego that answers, as wave_projects gives it: the line of `wavego version` without the
// name.
func (s *server) version() string { return strings.TrimPrefix(s.d.Build.Line(), "wavego ") }

func (s *server) projects(ctx context.Context, in ProjectsIn) (string, error) {
	repos := s.repos()
	if in.Repo != "" {
		n, err := s.allowed(in.Repo)
		if err != nil {
			return "", err
		}
		repos = []string{n}
	}
	if len(repos) == 0 {
		return "no repository is allowed: `wavego allow` in a terminal adds one, or `wavego allow --parent` " +
			"a folder of repositories. wavego_version: " + s.version(), nil
	}
	out := []projectOut{}
	installed := s.stale.installed(ctx)
	for _, repo := range repos {
		p := projectOut{Repo: repo, Plans: []planOut{}, Version: s.version(), Installed: installed}
		files, err := filepath.Glob(filepath.Join(repo, "docs", "*", "RUN.tsv"))
		if err != nil || !isDir(repo) {
			p.Error = "not a folder; `wavego allow --remove` takes it out of mcp.allow_repos"
		}
		sort.Strings(files)
		for _, f := range files {
			dir, _ := filepath.Rel(repo, filepath.Dir(f))
			po := planOut{Dir: filepath.ToSlash(dir)}
			pl, err := plan.Load(plan.RepoDir(repo, po.Dir))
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
			p.Plans = append(p.Plans, po)
		}
		stored, err := s.storedPlans(repo)
		if err != nil && p.Error == "" {
			p.Error = "stored plans: " + oneLine(err.Error(), 200)
		}
		p.Plans = append(p.Plans, stored...)
		out = append(out, p)
	}
	return jsonResult(out)
}

// waitingRuns returns the states of the waiting runs of a repository (normalized) and plan prefix, oldest
// first; prefix "" is every plan.
func (s *server) waitingRuns(repo, prefix string) []core.RunState {
	runs, err := s.d.Store.Runs(core.RunFilter{Status: core.RunWaiting})
	if err != nil {
		return nil
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].Started.Before(runs[j].Started) })
	var out []core.RunState
	for _, rs := range runs {
		if normRepo(rs.Repo) != repo || (prefix != "" && rs.Prefix != prefix) {
			continue
		}
		r, err := s.d.Store.OpenRun(rs.ID)
		if err != nil {
			continue
		}
		if st, err := r.State(); err == nil && st.Status == core.RunWaiting {
			out = append(out, st)
		}
	}
	return out
}

// ---- wave_start ----

// refRe is what after and branch may be: a run id, a plan folder or a branch name, never an option.
var refRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/-]*$`)

var runIDRe = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9._-]*-\d{8}-\d{6}`)

func (s *server) start(ctx context.Context, in StartIn) (string, error) {
	repo, err := s.allowed(in.Repo)
	if err != nil {
		return "", err
	}
	arg := strings.TrimSpace(in.Plan)
	dir := filepath.ToSlash(filepath.Clean(arg))
	if !strings.HasPrefix(arg, StorePrefix) &&
		(in.Plan == "" || filepath.IsAbs(dir) || dir == ".." || strings.HasPrefix(dir, "../") || dir == ".") {
		return "", fmt.Errorf("plan %q: give the plan folder relative to the repository, such as docs/demo, or "+
			"the name of a stored plan; wave_projects lists them", in.Plan)
	}
	folderArg := dir
	if strings.HasPrefix(filepath.ToSlash(arg), "./") && !strings.Contains(dir, "/") {
		folderArg = "./" + dir // ./<name> is the folder even when a stored plan has the same name
	}
	if !strings.HasPrefix(arg, StorePrefix) {
		arg = folderArg
	}
	src, err := s.resolve(repo, arg)
	if err != nil {
		return "", err
	}
	stored := src.Kind() == core.PlanStore
	if stored {
		dir = src.Name()
	} else if _, err := os.Stat(filepath.Join(repo, dir, "RUN.tsv")); err != nil {
		return "", fmt.Errorf("%s has no RUN.tsv in %s; wave_projects lists the plans", dir, repo)
	}
	switch in.PR {
	case "", "none", "plan", "batch":
	default:
		return "", fmt.Errorf("pr %q: give none, plan or batch", in.PR)
	}
	if in.Max < 0 {
		return "", fmt.Errorf("max %d: give 1 or more, or leave it out", in.Max)
	}
	after, branch := strings.TrimSpace(in.After), strings.TrimSpace(in.Branch)
	if after != "" {
		if !refRe.MatchString(after) || strings.Contains(after, "..") {
			return "", fmt.Errorf("after %q: give a run id (wave_status lists them) or a plan folder such as docs/demo",
				in.After)
		}
		if len(in.Packages) > 0 {
			return "", errors.New("after starts a chained run of every batch; leave packages out")
		}
	}
	if branch != "" {
		if after == "" {
			return "", errors.New("branch goes with after: a run without after works on the plan's own branch")
		}
		if !refRe.MatchString(branch) || strings.Contains(branch, "..") || strings.HasSuffix(branch, "/") {
			return "", fmt.Errorf("branch %q is not a branch name, such as feat/demo", in.Branch)
		}
	}
	args := []string{"run", folderArg}
	if stored {
		args[1] = StorePrefix + dir // run resolves the name again; the prefix keeps it the stored plan
	}
	if len(in.Packages) == 0 {
		args = append(args, "--all")
	} else {
		for _, p := range in.Packages {
			p = strings.TrimSpace(p)
			if p == "" || strings.HasPrefix(p, "-") || strings.ContainsAny(p, " /\\") {
				return "", fmt.Errorf("package %q is not a package id; see the plan's RUN.tsv", p)
			}
			args = append(args, p)
		}
	}
	if after != "" {
		args = append(args, "--after", after)
		if branch != "" {
			args = append(args, "--branch", branch)
		}
	}
	args = append(args, "--detach")
	if in.Prepare {
		args = append(args, "--prepare")
	}
	if in.PR != "" {
		args = append(args, "--pr", in.PR)
	}
	if in.Max > 0 {
		args = append(args, "--max", strconv.Itoa(in.Max))
	}
	res := s.exec(ctx, repo, args)
	prepared := ""
	if in.Prepare && res.done && res.exit == 0 && res.err == nil {
		prepared = firstLine(res.stdout)
	}
	id := ""
	if m := runIDRe.FindString(res.stdout); m != "" {
		id = m
	} else if m := runIDRe.FindString(res.stderr); m != "" && res.done && res.exit == 0 {
		id = m
	}
	if res.done && (res.err != nil || res.exit != 0) {
		return "", fmt.Errorf("wavego run failed (exit %d): %s", res.exit, res.message())
	}
	if id == "" {
		if pl, err := plan.Load(src); err == nil {
			if after != "" {
				if w := s.waitingRuns(repo, pl.Prefix); len(w) > 0 {
					id = w[len(w)-1].ID
				}
			} else if r, ok, _ := s.d.Store.Active(repo, pl.Prefix); ok {
				id = r.ID()
			}
		}
	}
	if id == "" {
		if !res.done {
			return fmt.Sprintf("starting %s in %s; the run id is not known yet: call wave_status in a few "+
				"seconds", dir, repo), nil
		}
		return fmt.Sprintf("started %s in %s, but wavego printed no run id: %s; call wave_status",
			dir, repo, res.message()), nil
	}
	if after != "" {
		out := map[string]string{"run": id, "repo": repo, "plan": dir, "status": core.RunWaiting, "after": after,
			"next": "the run waits for " + after + " to finish, then starts; wave_status with this run id"}
		if branch != "" {
			out["branch"] = branch
		}
		if prepared != "" {
			out["prepared"] = prepared
		}
		return jsonResult(out)
	}
	out := map[string]string{"run": id, "repo": repo, "plan": dir,
		"next": "wave_status with this run id; wave_report when it ends"}
	if prepared != "" {
		out["prepared"] = prepared
	}
	return jsonResult(out)
}

// firstLine returns the first non-empty line of s, trimmed.
func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// ---- wave_land ----

func (s *server) land(ctx context.Context, in LandIn) (string, error) {
	repo, err := s.allowed(in.Repo)
	if err != nil {
		return "", err
	}
	if in.All && len(in.PRs) > 0 {
		return "", errors.New("give prs or all, not both: all takes every open pull request of the signed-in user")
	}
	var args []string
	args = append(args, "land")
	seen := map[int]bool{}
	for _, n := range in.PRs {
		if n <= 0 {
			return "", fmt.Errorf("pr %d is not a pull request number", n)
		}
		if !seen[n] {
			seen[n] = true
			args = append(args, "--pr", strconv.Itoa(n))
		}
	}
	if in.All {
		args = append(args, "--all")
	}
	if in.DryRun {
		args = append(args, "--dry-run")
	} else {
		args = append(args, "--detach")
	}
	if in.NoMerge {
		args = append(args, "--no-merge")
	}
	if in.Reviewed {
		args = append(args, "--reviewed")
	}
	// The owner's note (v2.16 SPEC N1), refused here with its length when too long; an empty one is no note.
	note, err := brief.LandNote(in.Note)
	if err != nil {
		return "", err
	}
	if note != "" {
		args = append(args, "--note", note)
	}
	if in.DryRun {
		res := s.execWait(ctx, repo, args, s.d.LandWait)
		if !res.done {
			return fmt.Sprintf("still reading the pull requests of %s after %s; `wavego land --dry-run` in a "+
				"terminal shows the whole answer, or call wave_land with dry_run again later", repo,
				s.d.LandWait.Round(time.Second)), nil
		}
		if res.err != nil || res.exit != 0 {
			return "", fmt.Errorf("wavego land --dry-run failed (exit %d): %s", res.exit, res.message())
		}
		text := strings.TrimSpace(res.stdout)
		if text == "" {
			text = strings.TrimSpace(res.stderr)
		}
		if text == "" {
			text = "no pull request to land"
		}
		return cut(text, ReportLimit), nil
	}
	res := s.exec(ctx, repo, args)
	if res.done && (res.err != nil || res.exit != 0) {
		return "", fmt.Errorf("wavego land failed (exit %d): %s", res.exit, res.message())
	}
	id := runIDRe.FindString(res.stdout)
	if id == "" && res.done && res.exit == 0 {
		id = runIDRe.FindString(res.stderr)
	}
	if id == "" {
		if r, ok, _ := s.d.Store.Active(repo, LandPrefix); ok {
			id = r.ID()
		}
	}
	if id == "" {
		if !res.done {
			return fmt.Sprintf("starting a land in %s; the run id is not known yet: call wave_status in a few "+
				"seconds", repo), nil
		}
		return fmt.Sprintf("started a land in %s, but wavego printed no run id: %s; call wave_status",
			repo, res.message()), nil
	}
	out := map[string]string{"run": id, "repo": repo, "kind": "land",
		"next": "wave_status with this run id; wave_report when it ends"}
	if note != "" {
		out["note"] = "given to every fix session of this land"
	}
	return jsonResult(out)
}

// ---- running commands ----

type execResult struct {
	stdout, stderr string
	exit           int
	err            error
	done           bool // false: still running when the wait ended
}

func (r execResult) message() string {
	m := strings.TrimSpace(r.stderr)
	if m == "" {
		m = strings.TrimSpace(r.stdout)
	}
	if m == "" && r.err != nil {
		m = r.err.Error()
	}
	if m == "" {
		m = "no output"
	}
	lines := strings.Split(m, "\n")
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return oneLine(strings.Join(lines, "; "), 800)
}

// exec runs the wavego binary with args in dir, and waits at most d.Wait for it. A command still going is
// left to finish on its own: it is never killed, since it may be starting a detached run.
func (s *server) exec(ctx context.Context, dir string, args []string) execResult {
	return s.execWait(ctx, dir, args, s.d.Wait)
}

// execWait is exec with its own wait.
func (s *server) execWait(ctx context.Context, dir string, args []string, wait time.Duration) execResult {
	self := s.d.Self
	if self == "" {
		self = "wavego"
	}
	ch := make(chan execResult, 1)
	go func() {
		out, errb, exit, err := s.d.Runner.Run(context.WithoutCancel(ctx), dir, self, args...)
		ch <- execResult{stdout: out, stderr: errb, exit: exit, err: err, done: true}
	}()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case r := <-ch:
		return r
	case <-t.C:
		return execResult{}
	case <-ctx.Done():
		return execResult{}
	}
}

// ---- wave_status ----

type pkgOut struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Stage  string `json:"stage,omitempty"`
	Reason string `json:"reason,omitempty"`
	Queue  int    `json:"queue,omitempty"` // position among the waiting sessions of the machine
	Commit string `json:"commit,omitempty"`
	Todo   string `json:"todo,omitempty"` // a land's pull request waiting on the owner: what to do (report.WaitingText)
	// Progress is, for a running package, "last progress 2 min ago (CPU)" (v2.5 SPEC §2); empty when none
	// is known.
	Progress string `json:"progress,omitempty"`
	// A graph run's package (v2.33 SPEC G5): the packages it still waits on, how many wait on it, directly or
	// not, and whether it is merged; a done one that is not waits for its merge.
	WaitsOn []core.PackageID `json:"waits_on,omitempty"`
	HoldsUp int              `json:"holds_up,omitempty"`
	Merged  bool             `json:"merged,omitempty"`
	// Containers is, for a running package, what its containers do: "waits for containers (db) for 2m10s";
	// ContainersPlace its place among the machine's checks that wait for containers, and ContainersWaitedMS all
	// its waits for them that are over (v2.34 SPEC C6).
	Containers         string `json:"containers,omitempty"`
	ContainersPlace    int    `json:"containers_place,omitempty"`
	ContainersWaitedMS int64  `json:"containers_waited_ms,omitempty"`
}

// joinOut is a join session of a graph run.
type joinOut struct {
	Name   string `json:"name"`   // "join 1"; its report is wave_report's pkg "join-1"
	Status string `json:"status"` // running | done | failed | interrupted
	Why    string `json:"why"`    // conflict | check | notes
	Reason string `json:"reason,omitempty"`
}

type batchOut struct {
	N           int            `json:"n"`
	Status      string         `json:"status"`
	Integration string         `json:"integration"` // pending | running | done | failed | not started (a held batch)
	Packages    []pkgOut       `json:"packages,omitempty"`
	Counts      map[string]int `json:"counts,omitempty"` // when the packages are left out for size
	More        int            `json:"more,omitempty"`   // packages left out
	Joins       []joinOut      `json:"joins,omitempty"`  // a graph run's join sessions
}

type runOut struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"` // what the page calls it (v2.28 SPEC S3)
	Project string `json:"project"`
	Repo    string `json:"repo"`
	Plan    string `json:"plan"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	// StatusText is a land's status line (report.StatusLine), counting the pull requests waiting on the owner,
	// or a held run's: "stopped: on hold before 1.1 (batch 2)".
	StatusText string  `json:"status_text,omitempty"`
	After      string  `json:"after,omitempty"`  // a waiting run: the run it waits for
	Branch     string  `json:"branch,omitempty"` // a waiting run: the branch it will work on
	CostUSD    float64 `json:"cost_usd,omitempty"`
	// An active run (running or draining) has a forecast, or the reason it has none.
	Forecast       *forecastOut `json:"forecast,omitempty"`
	ForecastReason string       `json:"forecast_reason,omitempty"`
	// Shared is what the run's shared services do: "cache, db up for 12m00s, 3 databases made" (v2.35 SPEC H5).
	Shared  string     `json:"shared_services,omitempty"`
	Batches []batchOut `json:"batches"`
}

// forecastOut is the expected finish (RFC 3339, UTC) and cost (dollars) of an active run, and how many past
// packages it rests on.
type forecastOut struct {
	Finish     string  `json:"finish"`
	FinishLow  string  `json:"finish_low"`
	FinishHigh string  `json:"finish_high"`
	Cost       float64 `json:"cost"`
	CostLow    float64 `json:"cost_low"`
	CostHigh   float64 `json:"cost_high"`
	Basis      int     `json:"basis"`
	Overdue    bool    `json:"overdue,omitempty"` // the finish came out in the past and was moved to now plus a minute
}

func (s *server) status(_ context.Context, in StatusIn) (string, error) {
	if in.Repo != "" {
		if _, err := s.allowed(in.Repo); err != nil {
			return "", err
		}
	}
	var states []core.RunState
	if in.Run != "" {
		_, st, err := s.openRun(in.Run)
		if err != nil {
			return "", err
		}
		if in.Repo != "" && normRepo(st.Repo) != normRepo(in.Repo) {
			return "", fmt.Errorf("run %s is a run of %s, not of %s", in.Run, st.Repo, in.Repo)
		}
		states = append(states, st)
	} else {
		for _, status := range []string{core.RunRunning, core.RunDraining, core.RunWaiting} {
			runs, err := s.d.Store.Runs(core.RunFilter{Status: status})
			if err != nil {
				return "", err
			}
			for _, rs := range runs {
				n := normRepo(rs.Repo)
				if !s.ok(n) || (in.Repo != "" && n != normRepo(in.Repo)) {
					continue
				}
				_, st, err := s.openRun(rs.ID)
				if err != nil {
					continue
				}
				states = append(states, st)
			}
		}
		if len(states) == 0 {
			return "no active or waiting run in the allowed repositories; wave_projects lists the plans", nil
		}
	}
	pos := s.queuePositions()
	outs, titles := make([]runOut, len(states)), s.runTitles()
	for i, st := range states {
		outs[i] = statusOut(st, pos, s.d.Now())
		outs[i].Title = titles[st.ID]
		s.forecast(&outs[i], st)
	}
	var v any = &outs[0]
	limit, totals := StatusLimit, ""
	if len(outs) > 1 || in.Run == "" {
		v = outs
	}
	if in.Run == "" { // the totals line ends the list and counts against the limit
		totals = "\n" + s.activeTotals(states)
		limit -= len(totals)
	}
	b, _ := json.Marshal(v)
	for level := 1; len(b) > limit && level <= 3; level++ {
		for i := range outs {
			shrink(&outs[i], level)
		}
		b, _ = json.Marshal(v)
	}
	str := string(b)
	if len(str) > limit {
		str = str[:limit-40] + "... (cut; ask for one run id)"
	}
	str += totals
	return str, nil
}

// activeTotals is the line that ends wave_status with no run (v2.4 SPEC §2): the totals of every active run of
// the machine (core.Query.ActiveTotals), with the sessions running now in the runs listed.
func (s *server) activeTotals(states []core.RunState) string {
	t, err := s.d.Store.Query().ActiveTotals()
	if err != nil {
		return "total: not available (" + oneLine(err.Error(), 200) + ")"
	}
	running, questions := 0, 0
	for _, st := range states {
		running += report.Running(st)
		questions += st.Questions
	}
	return report.ActiveTotalsLine(t, running, questions)
}

// stackKey is the key of queuePositions for a package's request for containers.
func stackKey(run string, pkg core.PackageID) string {
	return core.KindContainers + ":" + run + "/" + string(pkg)
}

// queuePositions maps "<run>/<pkg>" to the position of a waiting session in the machine's queue, and stackKey to
// that of a request for containers among those.
func (s *server) queuePositions() map[string]int {
	pos := map[string]int{}
	leases, _ := s.leases()
	n, stacks := 0, 0
	for _, l := range leases {
		switch {
		case l.State != "queued":
		case l.Kind == core.KindContainers:
			stacks++
			pos[stackKey(l.RunID, l.Pkg)] = stacks
		default:
			n++
			pos[l.RunID+"/"+string(l.Pkg)] = n
		}
	}
	return pos
}

// leases returns the queue's leases, running first, then waiting in the order the queue serves them.
func (s *server) leases() ([]core.Lease, error) {
	q, err := s.openQueue()
	if err != nil {
		return nil, err
	}
	defer q.Close()
	return snapshot(q)
}

// openQueue opens the machine's queue; the caller closes it.
func (s *server) openQueue() (core.Queue, error) {
	if s.d.OpenQueue == nil {
		return nil, errors.New("the queue is not available to this server; run `wavego queue` in a terminal")
	}
	q, err := s.d.OpenQueue()
	if err != nil {
		return nil, fmt.Errorf("open the queue: %w; `wavego queue` shows it in a terminal", err)
	}
	return q, nil
}

// snapshot reads the leases of q, running first, then waiting in the order the queue serves them.
func snapshot(q core.Queue) ([]core.Lease, error) {
	ls, err := q.Snapshot()
	if err != nil {
		return nil, fmt.Errorf("read the queue: %w", err)
	}
	sort.SliceStable(ls, func(i, j int) bool {
		return ls[i].State != "queued" && ls[j].State == "queued"
	})
	return ls, nil
}

// forecast adds the forecast of an active run to o, or the reason there is none; an ended or waiting run
// gets neither.
func (s *server) forecast(o *runOut, st core.RunState) {
	if st.Status != core.RunRunning && st.Status != core.RunDraining {
		return
	}
	q := s.d.Store.Query()
	if q == nil {
		o.ForecastReason = "no forecast: the history cannot be read"
		return
	}
	if r, ok := report.QuestionsForecast(st); ok {
		o.ForecastReason = "no forecast: " + r
		return
	}
	f, err := q.Forecast(st.ID)
	switch {
	case err != nil:
		o.ForecastReason = "no forecast: " + oneLine(err.Error(), 160)
	case f.Basis <= 0 || f.Finish.IsZero():
		o.ForecastReason = oneLine(f.Reason, 200)
		if o.ForecastReason == "" {
			o.ForecastReason = "no finished package of this project to go by yet"
		}
	default:
		ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
		o.Forecast = &forecastOut{Finish: ts(f.Finish), FinishLow: ts(f.FinishLow), FinishHigh: ts(f.FinishHigh),
			Cost: cents(f.Cost), CostLow: cents(f.CostLow), CostHigh: cents(f.CostHigh), Basis: f.Basis,
			Overdue: f.Overdue}
	}
}

// cents rounds dollars to the cent.
func cents(c float64) float64 { return math.Round(c*100) / 100 }

// integrationState is what became of a batch's integration as wave_status says it: pending, running, done,
// failed, or not started for a held batch. An integration an ended run left half done is pending: a resume runs it again.
func integrationState(b core.BatchState, active bool) string {
	switch b.Status {
	case core.BatchHeld:
		return "not started" // a hold stopped the batch before any package ran (v2.3 SPEC §3)
	case core.BatchDone:
		return "done"
	case core.BatchFailed:
		// A batch fails also when a package fails and its integration never starts.
		if b.Integration != nil || b.PreHead != "" {
			return "failed"
		}
		return "pending"
	case core.BatchIntegrating:
		if active {
			return "running"
		}
	}
	return "pending"
}

func statusOut(st core.RunState, pos map[string]int, now time.Time) runOut {
	o := runOut{ID: st.ID, Project: st.Project, Repo: st.Repo, Plan: st.Plan, Status: st.Status,
		Reason: oneLine(st.Reason, 200), After: st.After, Branch: st.AfterBranch, CostUSD: float64(int(st.Usage().CostUSD*100)) / 100, Batches: []batchOut{}}
	land := st.Kind == core.RunKindLand || core.RunKind(st.Prefix) == core.RunKindLand
	if _, held := report.HeldText(st); land || held {
		o.StatusText = report.StatusLine(st)
	}
	if st.Questions > 0 && (st.Status == core.RunRunning || st.Status == core.RunDraining) {
		o.StatusText = report.StatusLine(st) + "; " + report.QuestionsText(st.Questions)
	}
	o.Shared = report.SharedText(st, 0, now, report.Dur)
	holds := report.HoldsUp(st)
	for _, b := range st.Batches {
		active := st.Status == core.RunRunning || st.Status == core.RunDraining
		bo := batchOut{N: b.N, Status: b.Status, Integration: integrationState(b, active)}
		for _, p := range b.Packages {
			po := pkgOut{ID: string(p.ID), Status: p.Status, Stage: p.Stage, Reason: oneLine(p.Reason, 120),
				WaitsOn: report.WaitsOn(st, p), HoldsUp: holds[p.ID], Merged: p.Merged}
			if len(p.Commit) > 12 {
				po.Commit = p.Commit[:12]
			} else {
				po.Commit = p.Commit
			}
			if p.Status == core.PkgQueued {
				po.Queue = pos[st.ID+"/"+string(p.ID)]
			}
			po.ContainersWaitedMS = p.Containers.Waited.Milliseconds()
			if active {
				if po.Containers = report.ContainersNote(p, now); po.Containers != "" && p.Containers.State == core.ContainersWaiting {
					po.ContainersPlace = pos[stackKey(st.ID, p.ID)]
				}
			}
			if p.Status == core.PkgRunning {
				po.Progress = progressText(p.Progress, now)
			}
			if land && p.Status == core.PkgWaiting {
				po.Todo = report.WaitingText(p.Stage, p.Reason)
			}
			bo.Packages = append(bo.Packages, po)
		}
		for _, j := range b.Joins {
			bo.Joins = append(bo.Joins, joinOut{Name: report.SessionName(st, core.JoinPkg(j.K)), Status: report.JoinResult(j, active),
				Why: j.Why, Reason: oneLine(j.Reason, 120)})
		}
		o.Batches = append(o.Batches, bo)
	}
	return o
}

// progressKinds are the words of the kinds of progress.
var progressKinds = map[string]string{core.ProgressOutput: "output", core.ProgressCPU: "CPU",
	core.ProgressFiles: "files", core.ProgressCommit: "commit"}

// progressText is "last progress 2 min ago (CPU)" for p at now: seconds under a minute, minutes under an
// hour, then hours and minutes; "" when p is zero. The package page says the same (web).
func progressText(p core.Progress, now time.Time) string {
	if p.At.IsZero() {
		return ""
	}
	d := max(now.Sub(p.At), 0)
	var ago string
	switch {
	case d < time.Minute:
		ago = fmt.Sprintf("%d s ago", int(d/time.Second))
	case d < time.Hour:
		ago = fmt.Sprintf("%d min ago", int(d/time.Minute))
	default:
		ago = fmt.Sprintf("%d h %d min ago", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	kind := progressKinds[p.Kind]
	if kind == "" {
		kind = p.Kind
	}
	if kind == "" {
		return "last progress " + ago
	}
	return "last progress " + ago + " (" + kind + ")"
}

// shrink makes a status smaller: level 1 drops reasons and commits of finished packages, level 2 replaces
// the packages of batches that are not running by counts, level 3 keeps at most 20 packages per batch.
func shrink(o *runOut, level int) {
	for i := range o.Batches {
		b := &o.Batches[i]
		switch level {
		case 1:
			for j := range b.Packages {
				if b.Packages[j].Status == core.PkgDone {
					b.Packages[j].Reason, b.Packages[j].Commit = "", ""
				}
			}
		case 2:
			if b.Status != core.BatchRunning && b.Status != core.BatchIntegrating && len(b.Packages) > 0 {
				b.Counts = map[string]int{}
				for _, p := range b.Packages {
					b.Counts[p.Status]++
				}
				b.Packages = nil
			}
		case 3:
			if len(b.Packages) > 20 {
				b.More = len(b.Packages) - 20
				b.Packages = b.Packages[:20]
			}
		}
	}
}

// ---- wave_report ----

var pkgIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func (s *server) report(_ context.Context, in ReportIn) (string, error) {
	r, st, err := s.openRun(in.Run)
	if err != nil {
		return "", err
	}
	finished := st.Status != core.RunRunning && st.Status != core.RunDraining && st.Status != core.RunWaiting
	if in.Pkg != "" {
		if !pkgIDRe.MatchString(in.Pkg) {
			return "", fmt.Errorf("pkg %q is not a package id; wave_status lists them", in.Pkg)
		}
		var path string
		if n := core.IntegrationBatch(core.PackageID(in.Pkg)); n > 0 {
			path = filepath.Join(r.Dir(), "batches", strconv.Itoa(n), "report.md")
		} else if j := st.Join(core.PackageID(in.Pkg)); j != nil {
			path = filepath.Join(core.JoinDir(r.Dir(), j.K), "report.md")
		} else {
			if st.Pkg(core.PackageID(in.Pkg)) == nil {
				return "", fmt.Errorf("run %s has no package %s; wave_status lists them", st.ID, in.Pkg)
			}
			path = filepath.Join(r.Dir(), "packages", in.Pkg, "report.md")
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return fmt.Sprintf("%s of run %s has no report yet (%s); it is written when its session ends",
				in.Pkg, st.ID, statusLine(st, core.PackageID(in.Pkg))), nil
		}
		return cut(string(b), ReportLimit), nil
	}
	var body string
	if in.Full {
		path := filepath.Join(r.Dir(), report.FileName)
		b, err := os.ReadFile(path)
		if err != nil {
			sb, _ := json.Marshal(statusOut(st, nil, s.d.Now()))
			body = fmt.Sprintf("run %s is %s and has no RUN-REPORT.md yet (it is written when the run ends). "+
				"State so far:\n%s", st.ID, st.Status, cut(string(sb), StatusLimit))
		} else {
			body = cutReport(string(b), ReportLimit, st.ID, path)
		}
	} else {
		v, err := report.Load(r)
		if err != nil {
			return "", err
		}
		s.prFacts(v)
		body = cut(report.Summary(v, time.Now()), ReportLimit)
	}
	if finished {
		if err := s.d.Store.MarkRead(st.ID); err != nil {
			body += "\n\n(could not mark the run read: " + oneLine(err.Error(), 200) + ")"
		}
	}
	return body, nil
}

func statusLine(st core.RunState, id core.PackageID) string {
	if p := st.Pkg(id); p != nil {
		return "status " + p.Status
	}
	if j := st.Join(id); j != nil {
		return "status " + j.Status
	}
	return "status unknown"
}

// ---- wave_stop and wave_resume ----

func (s *server) stop(ctx context.Context, in StopIn) (string, error) {
	_, st, err := s.openRun(in.Run)
	if err != nil {
		return "", err
	}
	if st.Status != core.RunRunning && st.Status != core.RunDraining && st.Status != core.RunWaiting {
		return fmt.Sprintf("run %s is %s already; nothing to stop", st.ID, st.Status), nil
	}
	args := []string{"stop", st.ID}
	what := "draining: the running sessions finish, no new ones start"
	if st.Status == core.RunWaiting {
		what = "cancelling: the run was waiting for " + st.After + " and starts nothing"
	} else if in.Now {
		args = append(args, "--now")
		what = "stopping now"
	}
	res := s.exec(ctx, normRepo(st.Repo), args)
	if res.done && (res.err != nil || res.exit != 0) {
		return "", fmt.Errorf("wavego stop failed (exit %d): %s", res.exit, res.message())
	}
	return fmt.Sprintf("run %s: %s; follow it with wave_status", st.ID, what), nil
}

func (s *server) resume(ctx context.Context, in ResumeIn) (string, error) {
	r, st, err := s.openRun(in.Run)
	if err != nil {
		return "", err
	}
	if st.Status == core.RunRunning || st.Status == core.RunDraining || st.Status == core.RunWaiting {
		return "", fmt.Errorf("run %s is %s; stop it first, or wait for it to end", st.ID, st.Status)
	}
	if in.Max < 0 {
		return "", fmt.Errorf("max %d: give 1 or more, or leave it out", in.Max)
	}
	args := []string{"resume", st.ID, "--detach"}
	if in.Max > 0 {
		args = append(args, "--max", strconv.Itoa(in.Max))
	}
	// The holds to release (v2.3 SPEC §3): wavego resume checks the ids and refuses an unknown one, named.
	var unhold []string
	for _, id := range in.Unhold {
		if id = strings.TrimSpace(id); id != "" {
			unhold = append(unhold, id)
		}
	}
	if len(unhold) > 0 {
		args = append(args, "--unhold", strings.Join(unhold, ","), "--unhold-by", core.UnheldByChat)
	}
	// The stored plan taken again (v2.7 SPEC §6), the same as wavego resume --reload-plan; a run of a plan
	// folder in the repository reads its folder anyway, so the flag is refused for it, with the reason.
	name := ""
	if in.ReloadPlan {
		kind, n, folder := runPlanSource(r.Dir())
		if kind != core.PlanStore {
			return "", fmt.Errorf("run %s runs the plan folder %s of the repository, not a stored plan; reload_plan is only for a stored plan: "+
				"resume without it, and the run reads its folder as it is now", st.ID, folder)
		}
		name = n
		args = append(args, "--reload-plan")
	}
	// The owner's note (v2.12 SPEC Q5): wavego resume writes it to the run folder for the resumed sessions.
	note := strings.TrimSpace(in.Note)
	if note != "" {
		args = append(args, "--note", note)
	}
	// wavego resume reads and checks the caps, and refuses a bad one by name.
	for _, c := range in.Mem {
		if c = strings.TrimSpace(c); c != "" {
			args = append(args, "--mem", c)
		}
	}
	res := s.exec(ctx, normRepo(st.Repo), args)
	if res.done && (res.err != nil || res.exit != 0) {
		return "", fmt.Errorf("wavego resume failed (exit %d): %s", res.exit, res.message())
	}
	out := map[string]string{"run": st.ID, "resumed": "detached", "next": "wave_status with this run id"}
	if in.ReloadPlan {
		out["plan"] = "the stored plan " + name + " was taken again into the run's copy"
	}
	if note != "" {
		out["note"] = "given to every session this resume starts or continues"
	}
	return jsonResult(out)
}

// runPlanSource reads where a run's plan comes from in its run.json, as wavego resume does: the kind ("repo"
// when it does not say), the stored plan's name, and the plan folder for a repository plan.
func runPlanSource(dir string) (kind, name, folder string) {
	var rf struct {
		PlanDir  string            `json:"plan_dir"`
		PlanKind string            `json:"plan_kind"`
		PlanName string            `json:"plan_name"`
		Options  map[string]string `json:"options"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
		_ = json.Unmarshal(b, &rf)
	}
	kind, name = rf.Options["plan_kind"], rf.Options["plan_name"]
	if kind == "" {
		kind, name = core.RunMeta{PlanKind: rf.PlanKind}.SourceKind(), rf.PlanName
	}
	return kind, name, rf.PlanDir
}

// ---- wave_queue ----

type leaseOut struct {
	Pos        int     `json:"pos,omitempty"`
	Run        string  `json:"run"`
	Pkg        string  `json:"pkg"`
	Project    string  `json:"project"`
	Kind       string  `json:"kind,omitempty"`
	EstimateGB float64 `json:"estimate_gb"`
	Since      string  `json:"since,omitempty"`
	Reason     string  `json:"reason,omitempty"`
}

// stackOut is the containers of one package: up, or waited for.
type stackOut struct {
	Place      int     `json:"place,omitempty"` // of a waiting one, from 1
	Run        string  `json:"run"`
	Pkg        string  `json:"pkg"`
	Shared     string  `json:"shared,omitempty"` // a run's shared services: "shared by 7 packages of <run>" (v2.35)
	Project    string  `json:"project"`
	Services   string  `json:"services"` // "cache, db" | "all"
	State      string  `json:"state"`    // testing | idle | waiting; up for shared services
	EstimateGB float64 `json:"estimate_gb"`
	Since      string  `json:"since,omitempty"`      // up or waiting since
	IdleSince  string  `json:"idle_since,omitempty"` // no check uses it since
	HeldUntil  string  `json:"held_until,omitempty"` // kept up until, for work by hand
	Reason     string  `json:"reason,omitempty"`     // why it waits
}

// containersOut is what the containers of the whole machine use, and those of the runs shown.
type containersOut struct {
	Stacks  int        `json:"stacks"`
	GB      float64    `json:"gb"`
	Waiting int        `json:"waiting"`
	List    []stackOut `json:"list,omitempty"`
}

// sharedLease is what report.SharedLeaseText says of lease l.
func (s *server) sharedLease(l core.Lease) string {
	dir := ""
	if r, err := s.d.Store.OpenRun(l.RunID); err == nil {
		dir = r.Dir()
	}
	return report.SharedLeaseText(l, dir)
}

// stackOf is lease l of containers as wave_queue shows it; place is that of a waiting one, shared what sharedLease
// says of it.
func stackOf(l core.Lease, place int, shared string) stackOut {
	ts := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	services := l.Services
	if names, ok := strings.CutPrefix(l.Class, core.ClassSvc); ok && len(services) == 0 {
		services = strings.Split(names, ",")
	}
	o := stackOut{Run: l.RunID, Pkg: string(l.Pkg), Shared: shared, Project: l.Project, Services: report.ServicesText(services), State: "testing",
		EstimateGB: gb(l.Estimate), Since: ts(l.StartedAt), IdleSince: ts(l.Idle), HeldUntil: ts(l.HoldUntil)}
	switch {
	case l.State == "queued":
		o.Place, o.State, o.Since, o.Reason = place, core.ContainersWaiting, ts(l.EnqueuedAt), oneLine(l.Reason, 160)
	case !l.Idle.IsZero():
		o.State = core.ContainersIdle
	case shared != "":
		o.State = core.ContainersUp
	}
	return o
}

// pauseOut is a pause of the machine's queue: no session starts before Until.
type pauseOut struct {
	Until  string `json:"until"` // RFC 3339, UTC
	Reason string `json:"reason,omitempty"`
}

// estimateOut is the memory estimate the next session of a project and kind would get (as `wavego queue`).
type estimateOut struct {
	Project    string    `json:"project"`
	Kind       string    `json:"kind"`
	Class      string    `json:"class"` // memory class: "bare" | "stack" | "svc:a,b"
	EstimateGB float64   `json:"estimate_gb"`
	Source     string    `json:"source"`             // "learned" | "default"
	PeaksGB    []float64 `json:"peaks_gb,omitempty"` // the peaks it learned from, newest last
}

type queueOut struct {
	Paused *pauseOut `json:"paused,omitempty"`
	// Containers is absent when no containers are up or waited for; Running and Waiting are sessions only.
	Containers   *containersOut `json:"containers,omitempty"`
	Running      []leaseOut     `json:"running"`
	Waiting      []leaseOut     `json:"waiting"`
	OtherRunning int            `json:"other_running,omitempty"` // sessions of repositories not allowed
	OtherWaiting int            `json:"other_waiting,omitempty"`
	// Estimates covers the projects of the allowed repositories (of repo when given).
	Estimates []estimateOut `json:"estimates,omitempty"`
}

func (s *server) queue(_ context.Context, in QueueIn) (string, error) {
	only := ""
	if in.Repo != "" {
		n, err := s.allowed(in.Repo)
		if err != nil {
			return "", err
		}
		only = n
	}
	q, err := s.openQueue()
	if err != nil {
		return "", err
	}
	defer q.Close()
	leases, err := snapshot(q)
	if err != nil {
		return "", err
	}
	out := queueOut{Running: []leaseOut{}, Waiting: []leaseOut{}}
	if until, reason, ok := q.Paused(); ok {
		out.Paused = &pauseOut{Until: until.UTC().Format(time.RFC3339), Reason: oneLine(reason, 160)}
	}
	pos, place, bytes := 0, 0, int64(0)
	for _, l := range leases {
		if l.Kind == core.KindContainers {
			if out.Containers == nil {
				out.Containers = &containersOut{}
			}
			if l.State == "queued" {
				place++
				out.Containers.Waiting++
			} else {
				out.Containers.Stacks++
				bytes += l.Estimate
			}
			if repo := s.repoOfRun(l.RunID); s.ok(repo) && (only == "" || repo == only) {
				out.Containers.List = append(out.Containers.List, stackOf(l, place, s.sharedLease(l)))
			}
			continue
		}
		if l.State == "queued" {
			pos++
		}
		repo := s.repoOfRun(l.RunID)
		if !s.ok(repo) || (only != "" && repo != only) {
			if l.State == "queued" {
				out.OtherWaiting++
			} else {
				out.OtherRunning++
			}
			continue
		}
		lo := leaseOut{Run: l.RunID, Pkg: string(l.Pkg), Project: l.Project, Kind: l.Kind,
			EstimateGB: gb(l.Estimate), Reason: oneLine(l.Reason, 160)}
		if l.State == "queued" {
			lo.Pos = pos
			lo.Since = l.EnqueuedAt.UTC().Format(time.RFC3339)
			out.Waiting = append(out.Waiting, lo)
		} else {
			lo.Since = l.StartedAt.UTC().Format(time.RFC3339)
			out.Running = append(out.Running, lo)
		}
	}
	if out.Containers != nil {
		if cq, ok := queue.ContainersOf(q); ok {
			if use, err := cq.Containers(); err == nil {
				bytes = use.Bytes // measured
			}
		}
		out.Containers.GB = gb(bytes)
	}
	if only != "" {
		out.OtherRunning, out.OtherWaiting = 0, 0
	}
	if rows, err := q.Estimates(); err == nil {
		for _, e := range rows {
			if repo := s.repoOfProject(e.Project); !s.ok(repo) || (only != "" && repo != only) {
				continue
			}
			class := e.Class
			if class == "" {
				class = core.ClassStack
			}
			eo := estimateOut{Project: e.Project, Kind: e.Kind, Class: class, EstimateGB: gb(e.Estimate), Source: e.Source}
			for _, p := range e.Peaks {
				eo.PeaksGB = append(eo.PeaksGB, gb(p))
			}
			out.Estimates = append(out.Estimates, eo)
		}
	}
	return jsonResult(out)
}

// gb is n bytes in GiB, cut to one decimal.
func gb(n int64) float64 { return float64(int(float64(n)/(1<<30)*10)) / 10 }

// repoOfProject returns the normalized repository of the newest run of a project ("" when it has none).
func (s *server) repoOfProject(project string) string {
	rs, err := s.d.Store.Runs(core.RunFilter{Project: project, Limit: 1})
	if err != nil || len(rs) == 0 {
		return ""
	}
	return normRepo(rs[0].Repo)
}

// repoOfRun returns the normalized repository of a run, remembered once looked up ("" when unknown).
func (s *server) repoOfRun(id string) string {
	s.mu.Lock()
	repo, ok := s.runRepo[id]
	s.mu.Unlock()
	if ok {
		return repo
	}
	if r, err := s.d.Store.OpenRun(id); err == nil {
		if st, err := r.State(); err == nil {
			repo = normRepo(st.Repo)
		}
	}
	if repo != "" {
		s.mu.Lock()
		s.runRepo[id] = repo
		s.mu.Unlock()
	}
	return repo
}

// ---- helpers ----

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// oneLine joins lines and cuts s to n characters.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n-3] + "..."
	}
	return s
}

// cutReport keeps the first n characters of a whole run report and, when it cut, says how to get the rest:
// one package's report through pkg, the whole file in the run folder, or `wavego report` in a terminal.
func cutReport(s string, n int, run, path string) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("\n\n... (cut at %d of %d characters. The rest: wave_report with run %s and pkg "+
		"for one package's report (the summary lists them), or read %s, or `wavego report %s` in a terminal)",
		n, len(s), run, path, run)
}

// prFacts sets what a run's events never say: whether its pull request is merged, and the address base of a
// land's pull requests, both from the history.
func (s *server) prFacts(v *report.View) {
	runs, err := s.d.Store.Runs(core.RunFilter{Repo: v.State.Repo})
	if err != nil {
		return
	}
	for _, r := range runs {
		if r.ID == v.ID {
			v.PRMerged = r.Outcome.PRMerged
		}
	}
	if v.IsLand() {
		v.SetPRBase(runs)
	}
}

// cut keeps the first n characters of s and says so when it cut.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n\n... (cut at " + strconv.Itoa(n) + " characters; the whole file is in the run folder)"
}
