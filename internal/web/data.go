package web

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/title"
)

// The data of every page is also its JSON under /api/; the field names below are that JSON.

// RunRow is one run in a list.
type RunRow struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"` // what it is about, without the project; never empty
	Kind     string  `json:"kind"`  // "plan" | "land"; a land's Done counts its merged pull requests
	Project  string  `json:"project"`
	Prefix   string  `json:"prefix"`
	Feature  string  `json:"feature"`
	Status   string  `json:"status"`
	Reason   string  `json:"reason,omitempty"`
	After    string  `json:"after,omitempty"`  // a waiting (or cancelled) run: the run it waits for
	Branch   string  `json:"branch,omitempty"` // and the branch it then runs on
	Started  string  `json:"started"`
	Ended    string  `json:"ended,omitempty"`
	Duration string  `json:"duration"`
	Packages int     `json:"packages"`
	Done     int     `json:"done"`
	Failed   int     `json:"failed"`
	Tokens   int64   `json:"tokens"`
	CostUSD  float64 `json:"cost_usd"`
	Budget   float64 `json:"budget,omitempty"` // dollars; 0: no cap
	Read     bool    `json:"read"`
	// When is when it ended, or started while it goes on; Remove its Remove button on a list that has them. Both
	// are for the templates alone.
	When   Ago        `json:"-"`
	Remove *Removable `json:"-"`
}

// Heading is the run's title with its id as small print.
func (r RunRow) Heading() Heading {
	return Heading{Project: r.Project, Title: r.Title, Sub: r.ID, URL: "/runs/" + r.ID}
}

// LeaseRow is one session in the machine's queue.
type LeaseRow struct {
	ID       string `json:"id"`
	Run      string `json:"run"`
	Project  string `json:"project"`
	Pkg      string `json:"pkg"`
	Kind     string `json:"kind"`
	Estimate int64  `json:"estimate"`
	PID      int    `json:"pid"`
	For      string `json:"for"` // running for, or waiting for
	Why      string `json:"why,omitempty"`
	// Uncapped: the running session is not in a memory-capped scope; its memory is the sum of its processes.
	Uncapped bool `json:"uncapped,omitempty"`
}

// EstimateView is the estimate the queue uses for one project and kind of session.
type EstimateView struct {
	Project  string  `json:"project"`
	Kind     string  `json:"kind"`
	Estimate int64   `json:"estimate"`
	Source   string  `json:"source"`      // "learned" | "default"
	SourceTx string  `json:"source_text"` // "learned from 3 sessions"
	Class    string  `json:"class"`       // the memory class: "bare", "stack" or "svc:a,b"
	Peaks    []int64 `json:"peaks"`       // newest last, at most ten
}

// PauseView is the queue's pause after a rate limit: until when and why.
type PauseView struct {
	Until  string `json:"until"`
	For    string `json:"for"` // how long it still lasts
	Reason string `json:"reason,omitempty"`
}

// QueuePage is the data of /. Active holds the runs that run or drain, WaitingRuns those that wait for an
// earlier run (v2.3 SPEC §2: under their own heading, with what they wait for).
type QueuePage struct {
	QueueError string     `json:"queue_error,omitempty"`
	Paused     *PauseView `json:"paused,omitempty"`
	Running    []LeaseRow `json:"running"`
	Waiting    []LeaseRow `json:"waiting"`
	Active     []RunRow   `json:"active"`
	// Now is a card per active run of the page shown, Others the running sessions of no active run (a ticket's
	// planning, a triage), Line the heading's small print (v2.28).
	Now         []NowCard  `json:"now"`
	Others      []LeaseRow `json:"other_sessions"`
	Line        string     `json:"line"`
	WaitingRuns []RunRow   `json:"waiting_runs"`
	// Containers are the stacks of containers of this machine and who waits for one; nil when there is none
	// (v2.34 SPEC C6). They are not among Running and Waiting, which are sessions.
	Containers *ContainersNow `json:"containers,omitempty"`
	Recent     []RunRow       `json:"recent"`
	// Q is the filter of the recent runs (?q=), Problems the terms of it that were not applied, and
	// RecentPager their page (?page=, RecentPage runs a page).
	Q           string          `json:"q"`
	Problems    []FilterProblem `json:"problems"`
	RecentPager Pager           `json:"recent_pager"`
	// RecentRemoved and PlansRemoved count what the owner removed from those lists (v2.28 SPEC S1); an active
	// run, and a plan with one, always shows.
	RecentRemoved Removed `json:"recent_removed"`
	PlansRemoved  Removed `json:"plans_removed"`
	// The pagers of the other tables (?running_page=, ?waiting_page=, ?estimates_page=, ?active_page=).
	RunningPager   Pager `json:"running_pager"`
	WaitingPager   Pager `json:"waiting_pager"`
	EstimatesPager Pager `json:"estimates_pager"`
	ActivePager    Pager `json:"active_pager"`
	// The total rows of the run tables (v2.4 SPEC §2); nil for an empty table. RunningTotal ends the running
	// sessions: how many, their estimates summed against the memory the queue may use (v2.6 SPEC §1 V10).
	RunningTotal     *TotalRow `json:"running_total,omitempty"`
	ActiveTotal      *TotalRow `json:"active_total,omitempty"`
	WaitingRunsTotal *TotalRow `json:"waiting_runs_total,omitempty"`
	RecentTotal      *TotalRow `json:"recent_total,omitempty"`
	// Estimates is the memory estimate per project and kind, every one; EstimatesError says why it is missing.
	// EstimatesQ is the filter of the estimates table (?est=, a project or memory class), EstimatesShown the
	// estimates it keeps, sorted by project, which EstimatesPager pages (v2.4 SPEC §4).
	Estimates      []EstimateView `json:"estimates"`
	EstimatesQ     string         `json:"est"`
	EstimatesShown []EstimateView `json:"estimates_shown"`
	EstimatesError string         `json:"estimates_error,omitempty"`
	Live           bool           `json:"live"` // something runs or waits: the page refreshes fast
	// StoredPlans are the stored plans per project (v1.9); StoredPlansShown is false when the page has no plan
	// store, StoredPlansError says why some could not be read.
	StoredPlans      []StoredPlans `json:"stored_plans"`
	StoredPlansShown bool          `json:"stored_plans_shown"`
	StoredPlansError string        `json:"stored_plans_error,omitempty"`
	// estimateGroups are EstimatesShown by project, which EstimatesPager pages.
	estimateGroups []EstimateGroup
}

func (p QueuePage) head() (string, string, bool) { return "Queue", "queue", p.Live }

// PkgRow is one package (or integration) of a run.
type PkgRow struct {
	// Title is the package's title in the plan the run keeps; empty when it keeps none (v2.28).
	Title      string  `json:"title,omitempty"`
	ID         string  `json:"id"`
	Status     string  `json:"status"`
	Stage      string  `json:"stage,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	Commit     string  `json:"commit,omitempty"`
	Model      string  `json:"model,omitempty"`
	Effort     string  `json:"effort,omitempty"`
	Duration   string  `json:"duration"`
	DurationMS int64   `json:"duration_ms"`
	Tokens     int64   `json:"tokens"`
	CostUSD    float64 `json:"cost_usd"`
	Peak       int64   `json:"peak_bytes"`
	PeakCapped bool    `json:"peak_capped,omitempty"` // it hit its memory cap: the peak is at least this
	Exit       int     `json:"exit"`
	Timeout    string  `json:"timeout,omitempty"`
	OOM        bool    `json:"oom,omitempty"`
	// RateLimited counts the package's sessions that ended on a rate limit.
	RateLimited int `json:"rate_limited,omitempty"`
	// Pressure counts the package's sessions the memory pressure guard stopped.
	Pressure int `json:"pressure,omitempty"`
	// Uncapped: the package's last session ran outside a memory-capped scope; Measured says how its memory
	// was measured ("cgroup" | "tree").
	Uncapped bool   `json:"uncapped,omitempty"`
	Measured string `json:"measured,omitempty"`
	// Services and Class come from the package's last pkg.queued: Services is "none", "all" or the names joined
	// by ", "; Class is "bare", "stack" or "svc". Both are empty in runs before v1.4, as Model and Effort are
	// when the session.started events lack them.
	Services string `json:"services,omitempty"`
	Class    string `json:"class,omitempty"`
	// Estimate is the memory the queue reserved for the package (bytes), from the same pkg.queued.
	Estimate int64 `json:"estimate,omitempty"`
	// Section is the address of the package's section of the plan in the run folder's plan/ (v1.9); empty
	// when the run has no copy of the plan or the plan has no section for it.
	Section string `json:"section,omitempty"`
	// Progress is, for a running package, its last progress: "last progress 2 min ago (CPU)" (v2.5 SPEC §2);
	// empty when none is known.
	Progress string `json:"progress,omitempty"`
	// Turns is the package's main-thread turns, its running session's included, and TurnBudget its turn
	// budget (0: none); OverBudget is true past the budget times run.turn_budget_margin, WrappedUp when wavego
	// wrapped the package up (v2.20 SPEC B3).
	Turns      int  `json:"turns,omitempty"`
	TurnBudget int  `json:"turn_budget,omitempty"`
	OverBudget bool `json:"over_budget,omitempty"`
	WrappedUp  bool `json:"wrapped_up,omitempty"`
	// ModelFrom says where the model came from (core.FromRow and the others) and Asked is the name passed to
	// claude, when it is not Model (v2.30 SPEC S2); both are empty in older runs.
	ModelFrom string `json:"model_from,omitempty"`
	Asked     string `json:"asked,omitempty"`
	// WaitsOn are the packages it waits on that are not merged yet, MergedAfter those that are, and Merged says
	// that it is merged itself; only in a graph run (v2.33 SPEC G5).
	WaitsOn     []string `json:"waits_on,omitempty"`
	MergedAfter []string `json:"merged_after,omitempty"`
	Merged      bool     `json:"merged,omitempty"`
	// Label is what the page calls a session of a graph run that is no package: "join 2", "finish".
	Label string `json:"label,omitempty"`
	// WaitsFor says that a check of the package waits for containers: "waits for containers (db, cache)" (v2.34).
	WaitsFor string `json:"waits_for,omitempty"`
	inGraph  bool
}

// modelSources says for a person where a session's model came from.
var modelSources = map[string]string{
	core.FromRow:     "from the package's row",
	core.FromPlan:    "from the plan's header",
	core.FromProject: "from the project's setting",
	core.FromMachine: "from the machine's setting",
	core.FromClaude:  "chosen by the claude command",
}

// ModelNote is the small print beside the model: "asked for opus, from the project's setting"; without the
// name when it is the model that ran, and empty when the run does not say.
func (r PkgRow) ModelNote() string {
	from := modelSources[r.ModelFrom]
	switch {
	case r.Asked == "":
		return from
	case from == "":
		return "asked for " + r.Asked
	}
	return "asked for " + r.Asked + ", " + from
}

// BatchRow is one batch of a run.
type BatchRow struct {
	N           int      `json:"n"`
	Status      string   `json:"status"`
	Packages    []PkgRow `json:"packages"`
	Integration *PkgRow  `json:"integration,omitempty"`
	// Graph is true for the one batch of a graph run, and Joins are its join sessions (v2.33).
	Graph bool     `json:"graph,omitempty"`
	Joins []PkgRow `json:"joins,omitempty"`
	// Pager pages Packages when the batch has more than TablePage of them (?b<n>_page=).
	Pager Pager `json:"pager"`
	// Total is the batch's total row, over all its packages and its integration (v2.4 SPEC §2).
	Total *TotalRow `json:"total,omitempty"`
	// Carried are the notes carried from this batch to the later ones: the wiring lines of its package reports,
	// each "<pkg>: <text>" (v1.9).
	Carried []string `json:"carried,omitempty"`
	// CacheShare is the cache read input tokens over all input tokens of the batch's package sessions, as a
	// percentage ("73.5%"); "" when they had no input (v2.20 SPEC C1).
	CacheShare string `json:"cache_share,omitempty"`
}

// EventRow is one event of the run.
type EventRow struct {
	Seq   int64  `json:"seq"`
	Time  string `json:"time"`
	Type  string `json:"type"`
	Batch int    `json:"batch,omitempty"`
	Pkg   string `json:"pkg,omitempty"`
	Data  string `json:"data,omitempty"`
}

// RunPage is the data of /runs/<id>.
type RunPage struct {
	Run     RunRow     `json:"run"`
	Repo    string     `json:"repo"`
	Plan    string     `json:"plan"`
	Batches []BatchRow `json:"batches"`
	// PullRequests is a land run's table, one row per pull request; empty for a plan run.
	PullRequests []LandPRRow `json:"pull_requests"`
	// Note is a land run's note from the owner (v2.16 SPEC N1), "" for none.
	Note string `json:"note,omitempty"`
	// PullRequestsTotal ends the land's table; RunTotal sums the packages of every batch, for a run of more
	// than one batch (v2.4 SPEC §2).
	PullRequestsTotal *TotalRow `json:"pull_requests_total,omitempty"`
	RunTotal          *TotalRow `json:"run_total,omitempty"`
	// Events is one page of at most EventsPage events, newest first: from the event at index EventsFrom (in
	// the order of the run's events, 0 the first) down. EventsCount is how many the run has; EventsOlder and
	// EventsNewer are the EventsFrom of the pages before and after, -1 when there is none.
	Events      []EventRow  `json:"events"`
	EventsCount int         `json:"events_count"`
	EventsFrom  int         `json:"events_from"`
	EventsOlder int         `json:"events_older"`
	EventsNewer int         `json:"events_newer"`
	Report      string      `json:"report,omitempty"` // RUN-REPORT.md
	Purge       *PurgeView  `json:"purge,omitempty"`  // the last purge.done
	Outcome     OutcomeView `json:"outcome"`
	Live        bool        `json:"live"`
	// Sort is the order of the package tables (?sort=): "" the plan's, or cost, duration, "-" first for the
	// largest first.
	Sort string `json:"sort"`
	// BranchesPager pages the purge's branches (?branches_page=).
	BranchesPager Pager `json:"branches_pager"`
	// Zone names the zone every time of the page is written in, once, in the header (v1.8 SPEC §6).
	Zone string `json:"zone"`
	// RepoName is the repository's folder name; Repo, its path, is its title.
	RepoName string `json:"repo_name"`
	// Checkout is the folder the run works in, its run checkout or the main checkout (shared), from the last
	// run.checkout; a run from before v2.11 reads as the main checkout, shared (v2.11 SPEC R1).
	Checkout CheckoutView `json:"checkout"`
	// ReportParts is Report cut at its headings, for the closed "Full report (text)" section.
	ReportParts []ReportPart `json:"-"`
	// PlanView is the Plan section: where the plan came from and the files of the run folder's plan/ (v1.9).
	PlanView PlanView `json:"plan_view"`
	// Actions are the run's buttons by its status: drain and stop now, resume, or cancel (v2.0 SPEC §6).
	Actions []RunAction `json:"actions,omitempty"`
	// SharedServices is what the services its packages share do or did: "cache, db up for 12 min, 3 databases
	// made"; "" for a run without any (v2.35 SPEC H5).
	SharedServices string `json:"shared_services,omitempty"`
	// Triage is the triage of the run's last end; nil when it had none (v2.0 SPEC §4).
	Triage *TriageView `json:"triage,omitempty"`
	// UnusedInlined is the size of the inlined files the run's package sessions never used, summed, and
	// UnusedInlinedFiles how many they are; UnusedKnown is false when no package of the run counted them
	// (v2.20 SPEC U1).
	UnusedInlined      int64 `json:"unused_inlined_bytes"`
	UnusedInlinedFiles int   `json:"unused_inlined_files"`
	UnusedKnown        bool  `json:"unused_known"`
	// UnusedInlinedText is UnusedInlined for a person: "12.5 KB".
	UnusedInlinedText string  `json:"-"`
	view              runView // what only the page draws (runpage.go)
}

// CheckoutView is the folder a run works in and whether it is the main checkout (the owner's folder).
type CheckoutView struct {
	Path   string `json:"path"`
	Shared bool   `json:"shared"`
}

// ReportPart is one part of a report: its heading (empty for the text before the first) and its text, its
// lines kept.
type ReportPart struct {
	Heading string
	Level   int // 1 for "#", 2 for "##", ...
	Text    string
}

// reportParts cuts a Markdown report at its headings.
func reportParts(md string) []ReportPart {
	var out []ReportPart
	cur := ReportPart{}
	var body []string
	flush := func() {
		cur.Text = strings.Trim(strings.Join(body, "\n"), "\n")
		if cur.Heading != "" || cur.Text != "" {
			out = append(out, cur)
		}
		body = nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		if lvl := headingLevel(line); lvl > 0 {
			flush()
			cur = ReportPart{Heading: strings.TrimSpace(line[lvl:]), Level: lvl}
			continue
		}
		body = append(body, line)
	}
	flush()
	return out
}

// headingLevel is the level of a Markdown heading line ("## x" is 2), or 0 when it is not one.
func headingLevel(line string) int {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n > 6 || n >= len(line) || line[n] != ' ' {
		return 0
	}
	return n
}

// zoneText names the zone of loc at t: "CET (UTC+01:00)", or "UTC+05:30" when the zone has no name.
func zoneText(loc *time.Location, t time.Time) string {
	name, off := t.In(loc).Zone()
	utc := "UTC"
	if off != 0 {
		sign := "+"
		if off < 0 {
			sign, off = "-", -off
		}
		utc = fmt.Sprintf("UTC%s%02d:%02d", sign, off/3600, off%3600/60)
	}
	if name == "" || name == "UTC" || strings.HasPrefix(name, "+") || strings.HasPrefix(name, "-") || name == utc {
		return utc
	}
	return name + " (" + utc + ")"
}

// EventsPage is how many events the run page shows at once (SPEC v1.4 §7b).
const EventsPage = 50

// LandPRRow is one pull request of a land run: what was read, done and came of it, and where it is.
type LandPRRow struct {
	Pkg      string  `json:"pkg"`
	Number   int     `json:"number"`
	Answer   string  `json:"answer"` // as a person reads it: "approved", "/land", "changes requested", ...
	Action   string  `json:"action"` // "merge", "fix, merge", "fix, wait", "skip"
	Result   string  `json:"result"`
	Reason   string  `json:"reason,omitempty"`
	CI       string  `json:"ci,omitempty"`
	Sessions int     `json:"sessions"`
	Tokens   int64   `json:"tokens"`
	CostUSD  float64 `json:"cost_usd"`
	Address  string  `json:"address"`  // the pull request's address, "#<number>" when unknown
	Linkable bool    `json:"linkable"` // Address is a web address

	partial bool // its cost includes a partial figure
}

// OutcomeView is what happened to a run on the way.
type OutcomeView struct {
	Resumes            int    `json:"resumes"`
	FailedIntegrations int    `json:"failed_integrations"`
	RateLimitPauses    int    `json:"rate_limit_pauses"`
	PressureStops      int    `json:"pressure_stops"`
	Uncapped           int    `json:"uncapped"`
	PRURL              string `json:"pr_url,omitempty"`
	PRMerged           bool   `json:"pr_merged"`
	// Land: the run is a land, which has no integrations and opens no pull request, so the page leaves
	// those rows out (v1.8 SPEC §6).
	Land bool `json:"land"`
}

// PurgeView is what the purge after a run removed (the event purge.done).
type PurgeView struct {
	Time        string   `json:"time"`
	PlanCommit  string   `json:"plan_commit,omitempty"`
	PlanArchive string   `json:"plan_archive,omitempty"`
	Branches    []string `json:"branches"`
	Files       int      `json:"files"`
	Bytes       int64    `json:"bytes"`
	Warnings    []string `json:"warnings"`
}

// lastPurge is the last purge.done of the events with its time, or nil when the run was not purged.
func lastPurge(evs []core.Event, loc *time.Location) *PurgeView {
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		if e.Type != core.EvPurgeDone {
			continue
		}
		var d core.PurgeDoneData
		_ = json.Unmarshal(e.Data, &d) // a bad body still says when the purge ran
		v := &PurgeView{Time: fmtTimeIn(e.Time, loc), PlanCommit: d.PlanCommit, PlanArchive: d.PlanArchive,
			Branches: d.Branches, Files: d.Files, Bytes: d.Bytes, Warnings: d.Warnings}
		if v.Branches == nil {
			v.Branches = []string{}
		}
		if v.Warnings == nil {
			v.Warnings = []string{}
		}
		return v
	}
	return nil
}

func (p RunPage) head() (string, string, bool) { return "Run " + p.Run.ID, "", p.Live }

// ToolRow is one tool call of a session.
type ToolRow struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Summary    string  `json:"summary"`
	Parent     string  `json:"parent_tool,omitempty"`
	Agent      string  `json:"agent_id,omitempty"`
	Start      string  `json:"start"`
	StartS     float64 `json:"start_s"`
	Duration   string  `json:"duration"`
	DurationMS int64   `json:"duration_ms"`
	OK         bool    `json:"ok"`
	Finished   bool    `json:"finished"`
}

// CheckView is one `wavego check` of a package.
type CheckView struct {
	Time       string `json:"time"`
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	Exit       int    `json:"exit"`
	Duration   string `json:"duration"`
	DurationMS int64  `json:"duration_ms"`
	Log        string `json:"log,omitempty"`
	LogURL     string `json:"log_url,omitempty"`
	OOM        bool   `json:"oom,omitempty"` // killed at its memory cap
}

// MemPoint is one memory sample of a session, in seconds from the first.
type MemPoint struct {
	T     float64 `json:"t"`
	Time  string  `json:"time"`
	Bytes int64   `json:"bytes"`
}

// PkgPage is the data of /runs/<id>/<pkg>.
type PkgPage struct {
	RunID      string      `json:"run_id"`
	Project    string      `json:"project"`
	RunStatus  string      `json:"run_status"`
	Pkg        PkgRow      `json:"pkg"`
	Report     string      `json:"report,omitempty"`
	Tools      []ToolRow   `json:"tools"`
	Checks     []CheckView `json:"checks"`
	Memory     []MemPoint  `json:"memory"`
	Transcript []Entry     `json:"transcript"` // one page of PageSize entries
	// TranscriptFrom is the index of the page's first entry; TranscriptPrev and TranscriptNext are the
	// first entries of the pages before and after it, -1 when there is none.
	TranscriptFrom int `json:"transcript_from"`
	TranscriptPrev int `json:"transcript_prev"`
	TranscriptNext int `json:"transcript_next"`
	// Purged is the time of the purge that removed the transcript; empty while the transcript is there.
	Purged string `json:"purged,omitempty"`
	Live   bool   `json:"live"`
	// Class and Services are the package's lease class and allowed services from its last pkg.queued; Class
	// is empty in runs before v1.4. ServicesText says the same for a person: the names, "none" or "all".
	Class        string   `json:"class,omitempty"`
	Services     []string `json:"services,omitempty"`
	ServicesText string   `json:"services_text,omitempty"`
	// ToolsPager, ChecksPager and MemoryPager page the tables of the page (?tools_page=, ?checks_page=,
	// ?memory_page=); Tools, Checks and Memory stay whole, for the charts.
	ToolsPager  Pager `json:"tools_pager"`
	ChecksPager Pager `json:"checks_pager"`
	MemoryPager Pager `json:"memory_pager"`
	// Numbers is the block of the package's turns, context and brief (v1.8 SPEC §6).
	Numbers PkgNumbers `json:"numbers"`
	view    runView    // what only the page draws (runpage.go)
}

// PkgNumbers is what a package's sessions and brief came to: the turns of all its sessions, the context of
// a turn (cache read and input tokens over the turns), the brief's size without and with the files of its
// Reads line put in, and those files: inlined whole, or given as an outline.
type PkgNumbers struct {
	Known             bool     `json:"known"` // false for a package older than these numbers (before v1.7)
	Turns             int      `json:"turns"`
	ContextPerTurn    int64    `json:"context_per_turn"` // tokens; 0 while no session has ended
	BriefBytes        int      `json:"brief_bytes"`
	BriefInlinedBytes int      `json:"brief_inlined_bytes"`
	Inlined           []string `json:"inlined"`
	Outlined          []string `json:"outlined"`
	Note              string   `json:"note,omitempty"` // the sentence when Known is false
	// TurnBudget is the package's turn budget (0: none), BudgetSource where it came from, WrapUp the time
	// wavego wrapped it up ("" when it did not), OverBudget whether its turns passed the budget times the
	// margin (v2.20 SPEC B3).
	TurnBudget   int    `json:"turn_budget,omitempty"`
	BudgetSource string `json:"budget_source,omitempty"`
	WrapUp       string `json:"wrap_up,omitempty"`
	OverBudget   bool   `json:"over_budget,omitempty"`
	// Unused are the inlined files the package's sessions never used, with their sizes; UnusedKnown is false
	// when the package did not count them (v2.20 SPEC U1).
	Unused      []UnusedFile `json:"unused"`
	UnusedKnown bool         `json:"unused_known"`
}

// noteOlder is the sentence of the numbers block for a package older than the numbers.
const noteOlder = "This package ran before wavego kept its turns and the sizes of its brief (v1.7), so they cannot be shown."

// pkgNumbers sums the package's session.exited events and reads its last pkg.queued that gave the brief's
// sizes; the file lists come from that event when it carries them, else from the brief in the package folder.
func pkgNumbers(evs []core.Event, pkg core.PackageID, dir string) PkgNumbers {
	n := PkgNumbers{Inlined: []string{}, Outlined: []string{}, Unused: []UnusedFile{}}
	var context int64
	var listed bool
	for _, e := range evs {
		if e.Pkg != pkg {
			continue
		}
		switch e.Type {
		case core.EvSessionExited:
			var d core.SessionExitedData
			if e.Decode(&d) == nil {
				n.Turns += d.Turns
				context += d.Usage.CacheRead + d.Usage.Input
			}
		case core.EvPkgWorktree:
			var d core.PkgWorktreeData
			if e.Decode(&d) == nil && d.Brief != nil {
				n.BriefBytes, n.BriefInlinedBytes, listed = d.Brief.Bytes, d.Brief.InlinedBytes, true
				n.Inlined, n.Outlined = append([]string{}, d.Brief.Inlined...), append([]string{}, d.Brief.Outlined...)
			}
		case core.EvPkgQueued:
			var d struct {
				core.PkgQueuedData
				Inlined  []string `json:"inlined"`
				Outlined []string `json:"outlined"`
			}
			if e.Decode(&d) != nil || (d.BriefBytes == 0 && d.BriefInlinedBytes == 0) {
				continue
			}
			n.BriefBytes, n.BriefInlinedBytes = d.BriefBytes, d.BriefInlinedBytes
			if d.Inlined != nil || d.Outlined != nil {
				listed = true
				n.Inlined, n.Outlined = append([]string{}, d.Inlined...), append([]string{}, d.Outlined...)
			}
		}
	}
	if n.Turns > 0 {
		n.ContextPerTurn = context / int64(n.Turns)
	}
	n.Known = n.Turns > 0 || n.BriefBytes > 0 || n.BriefInlinedBytes > 0
	if !n.Known {
		n.Note = noteOlder
		return n
	}
	if !listed {
		if b, err := os.ReadFile(filepath.Join(dir, "brief.md")); err == nil {
			n.Inlined, n.Outlined = briefFiles(string(b))
		}
	}
	return n
}

// The sentences of a brief that list the files of its Reads line (internal/brief).
const (
	briefInlinedLead  = "These are in this brief. Do not read them again: "
	briefOutlinedLead = "These are given as an outline with line numbers; read only the ranges you need: "
)

// briefFiles reads the inlined and outlined files from a brief's sentences that list them.
func briefFiles(brief string) (inlined, outlined []string) {
	inlined, outlined = []string{}, []string{}
	for _, line := range strings.Split(brief, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, briefInlinedLead):
			inlined = append(inlined, tickedNames(strings.TrimPrefix(line, briefInlinedLead))...)
		case strings.HasPrefix(line, briefOutlinedLead):
			outlined = append(outlined, tickedNames(strings.TrimPrefix(line, briefOutlinedLead))...)
		}
	}
	return inlined, outlined
}

// tickedNames is the names between backticks of a list such as "`a`, `b`.".
func tickedNames(s string) []string {
	var out []string
	parts := strings.Split(s, "`")
	for i := 1; i < len(parts); i += 2 {
		if name := strings.TrimSpace(parts[i]); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// noteQueued fills the page's class and services from the package's last pkg.queued.
func (p *PkgPage) noteQueued(evs []core.Event, pkg core.PackageID) {
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		if e.Type != core.EvPkgQueued || e.Pkg != pkg {
			continue
		}
		var d core.PkgQueuedData
		if e.Decode(&d) != nil || d.Class == "" {
			return
		}
		p.Class, p.Services = d.Class, d.Services
		p.ServicesText = servicesText(d)
		return
	}
}

// servicesText is what a package may start, for a person: the names, "none" or "all".
func servicesText(d core.PkgQueuedData) string {
	switch {
	case len(d.Services) > 0:
		return strings.Join(d.Services, ", ")
	case d.Class == core.ClassBare:
		return "none"
	}
	return "all"
}

// classKind is the kind of a lease class: "bare", "stack" or "svc" (the names of "svc:a,b" are the services).
func classKind(class string) string {
	if strings.HasPrefix(class, core.ClassSvc) {
		return "svc"
	}
	return class
}

// queuedOf is the last pkg.queued of every package of the events; one without a class (a run before v1.4)
// gives only its estimate.
func queuedOf(evs []core.Event) map[core.PackageID]core.PkgQueuedData {
	out := map[core.PackageID]core.PkgQueuedData{}
	for _, e := range evs {
		if e.Type != core.EvPkgQueued || e.Pkg == "" {
			continue
		}
		var d core.PkgQueuedData
		if e.Decode(&d) != nil {
			continue
		}
		out[e.Pkg] = d
	}
	return out
}

// noteQueued fills the row's services, class and estimate from the package's pkg.queued.
func (r *PkgRow) noteQueued(q map[core.PackageID]core.PkgQueuedData) {
	d, ok := q[core.PackageID(r.ID)]
	if !ok {
		return
	}
	r.Estimate = d.Estimate
	if d.Class != "" {
		r.Class, r.Services = classKind(d.Class), servicesText(d)
	}
}

func (p PkgPage) head() (string, string, bool) {
	return p.Pkg.ID + " of " + p.RunID, "", p.Live
}

// ---- builders

func (s *Server) runRow(r core.RunSummary) RunRow {
	kind := r.Kind
	if kind == "" {
		kind = core.RunKind(r.Prefix)
	}
	row := RunRow{ID: r.ID, Title: runTitle(r), Kind: kind, Project: r.Project, Prefix: r.Prefix, Feature: r.Feature, Status: r.Status, Reason: r.Reason,
		Started: fmtTimeIn(r.Started, s.loc), Ended: fmtTimeIn(r.Ended, s.loc), Packages: r.Packages, Done: r.Done, Failed: r.Failed,
		Tokens: r.Usage.Total(), CostUSD: r.Usage.CostUSD, Budget: r.Budget, After: r.After, Read: r.Read}
	end := r.Ended
	if end.IsZero() {
		end = s.clk.Now()
	}
	if !r.Started.IsZero() {
		row.Duration = fmtDur(end.Sub(r.Started))
	}
	if row.When = s.ago(r.Ended); r.Ended.IsZero() {
		row.When = s.ago(r.Started)
	}
	// The branch a waiting run then runs on is only in its events; so is the cap of a running run whose
	// history line does not carry it.
	if r.Status == core.RunWaiting || r.Status == core.RunCancelled || (row.Budget == 0 && active(r.Status)) {
		if run, err := s.st.OpenRun(r.ID); err == nil {
			if st, err := run.State(); err == nil {
				if row.After == "" {
					row.After = st.After
				}
				row.Branch = st.AfterBranch
				if row.Budget == 0 {
					row.Budget = st.Budget
				}
			}
		}
	}
	return row
}

// runTitle is the title of a run: the store's, else the name of its plan, else what else names it.
func runTitle(r core.RunSummary) string {
	return cmp.Or(r.Title, title.Plan(r.Project, r.Plan, ""), r.Feature, r.Prefix, r.ID)
}

// active reports whether a run status is one of a run not ended: waiting, running or draining.
func active(status string) bool {
	return status == core.RunRunning || status == core.RunDraining || status == core.RunWaiting
}

func (s *Server) queueData(r *http.Request) (any, error) {
	p := QueuePage{Running: []LeaseRow{}, Waiting: []LeaseRow{}, Active: []RunRow{}, WaitingRuns: []RunRow{}, Recent: []RunRow{},
		Estimates: []EstimateView{}, Problems: []FilterProblem{}, EstimatesQ: strings.TrimSpace(r.URL.Query().Get("est"))}
	now := s.clk.Now()
	if s.q != nil {
		if until, reason, ok := s.q.Paused(); ok {
			p.Paused = &PauseView{Until: fmtTime(until), For: since(until, now), Reason: reason}
		}
	}
	if s.q == nil {
		p.QueueError = "the queue is not open"
	} else if leases, err := s.q.Snapshot(); err != nil {
		p.QueueError = err.Error()
	} else {
		states := map[string]*core.RunState{}
		var stacks []core.Lease
		for _, l := range leases {
			row := LeaseRow{ID: l.ID, Run: l.RunID, Project: l.Project, Pkg: string(l.Pkg), Kind: l.Kind, Estimate: l.Estimate,
				PID: l.OwnerPID, Why: l.Reason}
			if l.Kind == core.KindTicketPlan {
				row.Pkg = core.TicketPlanLabel(l.Pkg)
			}
			if l.Kind == core.KindProgress {
				row.Pkg = core.ProgressLabel
			}
			if l.Kind == core.KindContainers {
				stacks = append(stacks, l)
			} else if l.State == "running" {
				row.For = since(now, l.StartedAt)
				row.Uncapped = s.uncapped(states, l.RunID, l.Pkg)
				p.Running = append(p.Running, row)
			} else {
				row.For = since(now, l.EnqueuedAt)
				if row.Why == "" {
					row.Why = "not tried yet"
				}
				p.Waiting = append(p.Waiting, row)
			}
		}
		p.Containers = s.containersNow(stacks, now)
	}
	runs, err := s.st.Runs(core.RunFilter{})
	if err != nil {
		return nil, err
	}
	p.Q = strings.TrimSpace(r.URL.Query().Get("q"))
	f, probs := filterq.Parse(p.Q)
	for _, pr := range probs {
		p.Problems = append(p.Problems, FilterProblem{Term: pr.Term, Message: pr.Message})
	}
	m := s.newMatcher(f)
	var recent, activeRuns []core.RunSummary
	set, removed := s.hiddenSet(), 0
	for _, row := range runs {
		if row.Status == core.RunWaiting {
			p.WaitingRuns = append(p.WaitingRuns, s.runRow(row))
		} else if active(row.Status) {
			p.Active = append(p.Active, s.runRow(row))
			activeRuns = append(activeRuns, row)
		} else if m.match(row) {
			if set.HidesRun(row.ID, row.Status) {
				removed++
				continue
			}
			recent = append(recent, row)
		}
	}
	p.RecentRemoved = removedOf(hidden.Run, removed)
	p.RecentPager = NewPager(r, "recent", RecentPage, len(recent))
	for _, row := range recent[p.RecentPager.From:p.RecentPager.To] {
		rr := s.runRow(row)
		rr.Remove = s.removable(hidden.Run, rr.Project, rr.ID, rr.Title)
		p.Recent = append(p.Recent, rr)
	}
	q := s.st.Query()
	if len(recent) > 0 {
		p.RecentTotal = recentTotal(len(recent), len(p.Recent), sumRuns(recent, now, q.RunTotals))
	}
	if len(p.WaitingRuns) > 0 {
		p.WaitingRunsTotal = waitingTotal(p.WaitingRuns)
	}
	if s.q == nil {
		p.EstimatesError = "the queue is not open"
	} else if rows, err := s.q.Estimates(); err != nil {
		p.EstimatesError = err.Error()
	} else {
		for _, e := range rows {
			p.Estimates = append(p.Estimates, estimateView(e))
		}
	}
	p.EstimatesShown = filterEstimates(p.Estimates, p.EstimatesQ)
	p.estimateGroups = groupEstimates(p.EstimatesShown)
	p.Live = len(p.Running) > 0 || len(p.Waiting) > 0 || len(p.Active) > 0 || len(p.WaitingRuns) > 0 || p.Containers != nil
	p.StoredPlansShown = s.plans != nil
	p.StoredPlans, removed, p.StoredPlansError = s.storedPlans(runs, set)
	p.PlansRemoved = removedOf(hidden.Plan, removed)
	if p.StoredPlans == nil {
		p.StoredPlans = []StoredPlans{}
	}
	p.RunningPager = NewPager(r, "running", TablePage, len(p.Running))
	p.WaitingPager = NewPager(r, "waiting", TablePage, len(p.Waiting))
	p.EstimatesPager = NewPager(r, "estimates", 10, len(p.estimateGroups)) // ten projects a page
	limit, total, reserve := s.queueMemory()
	p.Line = queueLine(p.Running, p.Containers.bytes(), limit)
	if len(p.Running) > 0 {
		p.RunningTotal = runningTotal(p.Running, p.RunningPager.To-p.RunningPager.From, limit, total, reserve)
	}
	p.ActivePager = NewPager(r, "active", TablePage, len(p.Active))
	p.Now, p.Others = []NowCard{}, otherSessions(p.Running, p.Active)
	for _, row := range p.Active[p.ActivePager.From:p.ActivePager.To] {
		p.Now = append(p.Now, s.nowCard(row, p.Running))
	}
	if len(p.Active) > 0 {
		t, err := q.ActiveTotals()
		if err != nil { // the sums the summaries give
			t = sumRuns(activeRuns, now, nil)
		}
		p.ActiveTotal = activeTotal(len(p.Active), p.ActivePager.To-p.ActivePager.From, t, p.Running)
	}
	return p, nil
}

func estimateView(e core.EstimateRow) EstimateView {
	v := EstimateView{Project: e.Project, Kind: e.Kind, Estimate: e.Estimate, Source: e.Source, SourceTx: e.Source, Peaks: e.Peaks,
		Class: e.Class}
	if v.Peaks == nil {
		v.Peaks = []int64{}
	}
	if e.Source == core.EstimateLearned && len(e.Peaks) > 0 {
		one, many := "session", "sessions"
		if e.Kind == core.KindContainers {
			one, many = "stack", "stacks"
		}
		v.SourceTx = "learned from " + countWords(len(e.Peaks), one, many)
	}
	return v
}

// uncapped reports whether the package's running session is not memory-capped; states caches the runs' states.
func (s *Server) uncapped(states map[string]*core.RunState, runID string, pkg core.PackageID) bool {
	st, ok := states[runID]
	if !ok {
		if run, err := s.st.OpenRun(runID); err == nil {
			if rs, err := run.State(); err == nil {
				st = &rs
			}
		}
		states[runID] = st
	}
	if st == nil {
		return false
	}
	if ps := st.Pkg(pkg); ps != nil {
		return pkgUncapped(*ps)
	}
	return false
}

// pkgUncapped reports whether the package's last session started outside a memory-capped scope.
func pkgUncapped(p core.PkgState) bool {
	return !p.Capped && (p.Measured != "" || p.Session.SessionID != "")
}

// progressKinds are the words of the kinds of progress.
var progressKinds = map[string]string{core.ProgressOutput: "output", core.ProgressCPU: "CPU",
	core.ProgressFiles: "files", core.ProgressCommit: "commit"}

// progressText is "last progress 2 min ago (CPU)" for p at now: seconds under a minute, minutes under an
// hour, then hours and minutes; "" when p is zero.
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

func since(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return fmtDur(now.Sub(t))
}

// summary returns the run's history row, or one made from its state when the index lacks it.
func (s *Server) summary(st core.RunState) core.RunSummary {
	if rows, err := s.st.Runs(core.RunFilter{Repo: st.Repo, Prefix: st.Prefix}); err == nil {
		for _, r := range rows {
			if r.ID == st.ID {
				return r
			}
		}
	}
	return core.RunSummary{ID: st.ID, Project: st.Project, Repo: st.Repo, Plan: st.Plan, Prefix: st.Prefix,
		Feature: st.Feature, Status: st.Status, Reason: st.Reason, Usage: st.Usage()}
}

func (s *Server) openRun(id string) (core.Run, core.RunState, []core.Event, error) {
	run, err := s.st.OpenRun(id)
	if err != nil {
		return nil, core.RunState{}, nil, errNotFound(err.Error())
	}
	evs, err := run.Events()
	if err != nil {
		return nil, core.RunState{}, nil, err
	}
	st := core.Fold(evs)
	if st.ID == "" {
		st.ID = id
	}
	if s.prog != nil {
		for pkg, p := range s.prog(st.ID) {
			st.SetProgress(pkg, p)
		}
	}
	return run, st, evs, nil
}

func (s *Server) pkgRow(p core.PkgState) PkgRow {
	row := s.sessionRow(string(p.ID), p.Status, p.Session)
	row.Stage, row.Reason, row.Commit, row.RateLimited = p.Stage, p.Reason, p.Commit, p.RateLimited
	row.Pressure, row.Uncapped, row.Measured = p.Pressure, pkgUncapped(p), p.Measured
	if p.Status == core.PkgRunning {
		row.Progress = progressText(p.Progress, s.clk.Now())
		row.WaitsFor = waitsForContainers(p)
	}
	if row.DurationMS == 0 && !p.StartedAt.IsZero() { // no session yet, or one that kept no time
		end := p.EndedAt
		if end.IsZero() {
			end = s.clk.Now()
		}
		row.DurationMS = end.Sub(p.StartedAt).Milliseconds()
		row.Duration = fmtDur(end.Sub(p.StartedAt))
	}
	return row
}

func (s *Server) sessionRow(id, status string, ss core.SessionState) PkgRow {
	took := ss.Total(s.clk.Now())
	return PkgRow{ID: id, Status: status, Model: ss.Model, Effort: ss.Effort, Duration: fmtDur(took),
		DurationMS: took.Milliseconds(), Tokens: ss.Usage.Total(), CostUSD: ss.Usage.CostUSD, Peak: ss.PeakBytes, PeakCapped: ss.PeakCapped,
		Exit: ss.Exit, Timeout: ss.Timeout, OOM: ss.OOM, ModelFrom: ss.ModelFrom, Asked: ss.Asked}
}

// runPageMarkRead is the run page; opening it marks the run's report read once the run has ended (and its
// supervisor has exited, report.Ended).
func (s *Server) runPageMarkRead(r *http.Request) (any, error) {
	d, err := s.runData(r)
	if err != nil {
		return nil, err
	}
	p := d.(RunPage)
	if !p.Live && !p.Run.Read {
		if err := s.st.MarkRead(p.Run.ID); err == nil {
			p.Run.Read = true
		}
	}
	return p, nil
}

func (s *Server) runData(r *http.Request) (any, error) {
	run, st, evs, err := s.openRun(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	from, err := eventsFrom(r, len(evs))
	if err != nil {
		return nil, err
	}
	order, err := sortParam(r)
	if err != nil {
		return nil, err
	}
	queued, titles := queuedOf(evs), map[core.PackageID]string{}
	pl := planOfRun(run.Dir())
	if pl != nil {
		for _, pk := range pl.Packages {
			titles[pk.ID] = pk.Title
		}
	}
	sum := s.summary(st)
	p := RunPage{Run: s.runRow(sum), Repo: st.Repo, Plan: st.Plan, Batches: []BatchRow{},
		PullRequests: []LandPRRow{}, Events: []EventRow{}, Live: !report.EndedEvents(evs), Sort: order}
	if st.Kind == core.RunKindLand {
		p.Run.Kind = core.RunKindLand
		p.PullRequests = s.landRows(run, st, evs)
		p.Note = report.RunNote(run.Dir())
		if len(p.PullRequests) > 0 {
			p.PullRequestsTotal = landTotal(p.PullRequests)
		}
	}
	p.RepoName = filepath.Base(st.Repo)
	if st.Repo == "" {
		p.RepoName = ""
	}
	p.Checkout = CheckoutView{Path: st.Checkout.Path, Shared: st.Checkout.Shared}
	zoneAt := s.clk.Now()
	if len(evs) > 0 {
		zoneAt = evs[0].Time
	}
	p.Zone = zoneText(s.loc, zoneAt)
	p.Run.Status, p.Run.Reason, p.Run.After, p.Run.Branch = st.Status, st.Reason, st.After, st.AfterBranch
	if held, ok := report.HeldText(st); ok {
		p.Run.Reason = held // "on hold before 1.1 (batch 2)" (v2.3 SPEC §3)
	}
	if st.Budget > 0 {
		p.Run.Budget = st.Budget
	}
	p.Actions = runActions(p.Run.ID, p.Run.Status, st.Kind, st.After)
	p.Triage = triageView(st.Triage, run.Dir())
	p.SharedServices = report.SharedText(st, store.SharedUseOf(evs, s.clk.Now()).Up, s.clk.Now(), tookWords)
	p.view = s.runView(p.Run, sum)
	p.view.graph = runGraph(st, titles, s.chainEstimates(st, pl))
	merged := runMerged(st)
	o := st.Outcome
	p.Outcome = OutcomeView{Resumes: o.Resumes, FailedIntegrations: o.FailedIntegrations, RateLimitPauses: o.RateLimitPauses,
		PressureStops: o.PressureStops, Uncapped: o.Uncapped, PRURL: o.PRURL, PRMerged: sum.Outcome.PRMerged,
		Land: st.Kind == core.RunKindLand}
	if p.Outcome.PRURL == "" {
		p.Outcome.PRURL = sum.Outcome.PRURL
	}
	if st.Kind != core.RunKindLand {
		p.PlanView = planView(p.Run.ID, run.Dir(), st.Repo, st.Plan)
	}
	var planMD []byte
	if st.Kind != core.RunKindLand {
		planMD, _ = readPlanFile(filepath.Join(run.Dir(), PlanDirName), implementationPlan)
	}
	carried := carriedByBatch(evs)
	budgets, margin := s.budgetsOf(evs), s.turnMargin()
	var all pkgSum
	for _, b := range st.Batches {
		br := BatchRow{N: b.N, Status: b.Status, Packages: []PkgRow{}, Carried: carried[b.N], Graph: st.Graph != nil}
		sum := pkgSum{graph: br.Graph}
		var use core.Usage
		for _, ps := range b.Packages {
			row := s.pkgRow(ps)
			row.Title = titles[ps.ID]
			row.noteQueued(queued)
			row.noteBudget(budgets[ps.ID], ps, margin)
			if br.Graph {
				row.noteGraph(ps, merged)
			}
			use = use.Add(ps.Session.Usage)
			if pb := budgets[ps.ID]; pb != nil && pb.counted {
				p.UnusedKnown = true
				for _, f := range unusedFiles(pb.unused, readBrief(run.Dir(), ps.ID), st.Repo) {
					p.UnusedInlined += f.Size
					p.UnusedInlinedFiles++
				}
			}
			row.Section = sectionLink(p.Run.ID, planMD, row.ID)
			br.Packages = append(br.Packages, row)
			sum.addPkg(ps, row)
		}
		for _, j := range b.Joins {
			jr := s.joinRow(st, j)
			br.Joins = append(br.Joins, jr)
			sum.joins++
			sum.addSession(j.Session, jr)
		}
		if b.Integration != nil {
			ir := s.sessionRow(string(core.IntegrationPkg(b.N)), b.Status, *b.Integration)
			if br.Graph {
				ir.Label, ir.inGraph = finishName, true
			}
			br.Integration = &ir
			sum.integrations++
			sum.addSession(*b.Integration, ir)
		}
		br.CacheShare = cacheShareText(use)
		sortPkgs(br.Packages, order)
		br.Pager = NewPager(r, "b"+strconv.Itoa(b.N), TablePage, len(br.Packages))
		if len(br.Packages) > 0 || len(br.Joins) > 0 || br.Integration != nil {
			br.Total = sum.row(br.Pager.To - br.Pager.From)
		}
		all.merge(sum)
		p.Batches = append(p.Batches, br)
	}
	p.UnusedInlinedText = fmtKB(p.UnusedInlined)
	if len(st.Batches) > 1 && all.pkgs > 0 {
		p.RunTotal = all.row(all.pkgs)
	}
	p.EventsCount, p.EventsFrom, p.EventsOlder, p.EventsNewer = len(evs), from, -1, -1
	for i := from; i >= 0 && i > from-EventsPage; i-- {
		e := evs[i]
		er := EventRow{Seq: e.Seq, Time: fmtTimeIn(e.Time, s.loc), Type: e.Type, Batch: e.Batch, Pkg: string(e.Pkg)}
		if len(e.Data) > 0 && string(e.Data) != "null" {
			er.Data = clip(string(e.Data), 300)
		}
		p.Events = append(p.Events, er)
	}
	if from-EventsPage >= 0 {
		p.EventsOlder = from - EventsPage
	}
	if from < len(evs)-1 {
		p.EventsNewer = min(from+EventsPage, len(evs)-1)
	}
	if b, err := os.ReadFile(filepath.Join(run.Dir(), "RUN-REPORT.md")); err == nil {
		p.Report = string(b)
		p.ReportParts = reportParts(p.Report)
	}
	p.Purge = lastPurge(evs, s.loc)
	n := 0
	if p.Purge != nil {
		n = len(p.Purge.Branches)
	}
	p.BranchesPager = NewPager(r, "branches", TablePage, n)
	return p, nil
}

// openPkg opens a run and finds one of its packages, or a batch's integration (batch-<n>), and its folder.
func (s *Server) openPkg(id string, pkg core.PackageID) (core.RunState, PkgRow, string, error) {
	_, st, row, dir, err := s.openPkgEvents(id, pkg)
	return st, row, dir, err
}

// openPkgEvents is openPkg that also gives the run's events.
func (s *Server) openPkgEvents(id string, pkg core.PackageID) ([]core.Event, core.RunState, PkgRow, string, error) {
	run, st, evs, err := s.openRun(id)
	if err != nil {
		return nil, st, PkgRow{}, "", err
	}
	if n := core.IntegrationBatch(pkg); n > 0 {
		for _, b := range st.Batches {
			if b.N == n && b.Integration != nil {
				row := s.sessionRow(string(pkg), b.Status, *b.Integration)
				if st.Graph != nil {
					row.Label = finishName
				}
				return evs, st, row,
					filepath.Join(run.Dir(), "batches", strconv.Itoa(n)), nil
			}
		}
	} else if ps := st.Pkg(pkg); ps != nil {
		// Not run.PkgDir: that creates the folder, and the page only reads.
		row := s.pkgRow(*ps)
		if st.Graph != nil {
			row.noteGraph(*ps, runMerged(st))
		}
		return evs, st, row, filepath.Join(run.Dir(), "packages", string(pkg)), nil
	} else if j := st.Join(pkg); j != nil {
		return evs, st, s.joinRow(st, *j), core.JoinDir(run.Dir(), j.K), nil
	}
	return nil, st, PkgRow{}, "", errNotFound(fmt.Sprintf("run %s has no package %s; see /runs/%s", id, pkg, id))
}

func (s *Server) pkgData(r *http.Request) (any, error) {
	id, pkg := r.PathValue("id"), core.PackageID(r.PathValue("pkg"))
	from, err := pageFrom(r)
	if err != nil {
		return nil, err
	}
	evs, st, row, dir, err := s.openPkgEvents(id, pkg)
	if err != nil {
		return nil, err
	}
	p := PkgPage{RunID: st.ID, Project: st.Project, RunStatus: st.Status, Pkg: row, Tools: []ToolRow{}, Checks: []CheckView{},
		Memory: []MemPoint{}, Transcript: []Entry{}, TranscriptFrom: from, TranscriptPrev: -1, TranscriptNext: -1, Live: active(st.Status) && !finalStatus(row.Status)}
	p.view = s.pkgView(st, pkg, filepath.Dir(filepath.Dir(dir)))
	p.noteQueued(evs, pkg)
	p.Pkg.noteQueued(queuedOf(evs))
	p.Numbers = pkgNumbers(evs, pkg, dir)
	if b := s.budgetsOf(evs)[pkg]; b != nil {
		n := &p.Numbers
		n.TurnBudget, n.BudgetSource, n.WrapUp = b.budget, b.source, b.wrapUpAt
		if ps := st.Pkg(pkg); ps != nil {
			p.Pkg.noteBudget(b, *ps, s.turnMargin())
			n.OverBudget = p.Pkg.OverBudget
		}
		if b.counted {
			n.UnusedKnown = true
			brief, _ := os.ReadFile(filepath.Join(dir, "brief.md"))
			n.Unused = unusedFiles(b.unused, string(brief), st.Repo)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "report.md")); err == nil {
		p.Report = string(b)
	}
	q := s.st.Query()
	tools, err := q.Tools(st.ID, pkg)
	if err != nil {
		return nil, err
	}
	var t0 time.Time
	if len(tools) > 0 {
		t0 = tools[0].Start
	}
	for _, t := range tools {
		tr := ToolRow{ID: t.ID, Name: t.Name, Summary: t.Summary, Parent: t.ParentTool, Agent: t.Agent, Start: fmtTime(t.Start),
			StartS: t.Start.Sub(t0).Seconds(), OK: t.OK, Finished: t.Finished}
		if t.Finished {
			tr.Duration, tr.DurationMS = fmtDur(t.Duration), t.Duration.Milliseconds()
		} else {
			tr.Duration = "running"
		}
		p.Tools = append(p.Tools, tr)
	}
	checks, err := q.Checks(st.ID, pkg)
	if err != nil {
		return nil, err
	}
	for _, c := range checks {
		cv := CheckView{Time: fmtTime(c.Time), Name: c.Name, OK: c.OK, Exit: c.Exit, Duration: fmtDur(c.Duration),
			DurationMS: c.Duration.Milliseconds(), Log: c.Log, OOM: c.OOM}
		if c.Log != "" {
			cv.LogURL = "/runs/" + st.ID + "/" + string(pkg) + "/checks/" + filepath.Base(c.Log)
		}
		p.Checks = append(p.Checks, cv)
	}
	p.Memory = readMem(filepath.Join(dir, "mem.jsonl"))
	p.ToolsPager = NewPager(r, "tools", TablePage, len(p.Tools))
	p.ChecksPager = NewPager(r, "checks", TablePage, len(p.Checks))
	p.MemoryPager = NewPager(r, "memory", TablePage, len(p.Memory))
	pg, err := readTranscriptPage(filepath.Join(dir, "stream.jsonl"), from, PageSize)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Without a transcript the tool calls above, from the events, are the record of the session.
		if pv := lastPurge(evs, s.loc); pv != nil {
			p.Purged = pv.Time
		}
	case err != nil:
		return nil, err
	default:
		p.Transcript, p.TranscriptNext = pg.Entries, pg.Next
		if from > 0 {
			p.TranscriptPrev = max(0, from-PageSize)
		}
	}
	return p, nil
}

// eventsFrom reads ?events_from=, the index of the newest event the run page shows; without it, or past the
// end, the newest event of the n.
func eventsFrom(r *http.Request, n int) (int, error) {
	v := r.URL.Query().Get("events_from")
	if v == "" {
		return n - 1, nil
	}
	i, err := strconv.Atoi(v)
	if err != nil || i < 0 {
		return 0, badRequest{fmt.Sprintf("events_from=%q is not an event number; the run has %d events, numbered from 0", v, n)}
	}
	return min(i, n-1), nil
}

// landRows is the table of a land run's pull requests, their addresses made from the history of its
// repository when its events do not give them.
func (s *Server) landRows(run core.Run, st core.RunState, evs []core.Event) []LandPRRow {
	v := report.FromEvents(st.ID, run.Dir(), evs)
	if runs, err := s.st.Runs(core.RunFilter{Repo: st.Repo}); err == nil {
		v.SetPRBase(runs)
	}
	out := []LandPRRow{}
	for _, r := range v.LandRows() {
		out = append(out, LandPRRow{Pkg: string(r.Pkg), Number: r.Number, Answer: report.AnswerText(r.Answer),
			Action: report.ActionText(r.Action), Result: r.Result, Reason: r.Reason, CI: r.CI, Sessions: r.Sessions,
			Tokens: r.Usage.Total(), CostUSD: r.Usage.CostUSD, Address: r.Address,
			Linkable: strings.HasPrefix(r.Address, "https://") || strings.HasPrefix(r.Address, "http://"),
			partial:  r.Usage.Partial})
	}
	return out
}

// pageFrom reads ?from=, the index of the first transcript entry to show; 0 without it.
func pageFrom(r *http.Request) (int, error) {
	v := r.URL.Query().Get("from")
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, badRequest{fmt.Sprintf("from=%q is not an entry number; use ?from=0, ?from=%d, ...", v, PageSize)}
	}
	return n, nil
}

func finalStatus(s string) bool {
	switch s {
	case core.PkgDone, core.PkgLeft, core.PkgFailed, core.PkgInterrupted, core.PkgMerged, core.PkgWaiting, core.PkgSkipped:
		return true
	}
	return false
}

// ---- formatting

func fmtTime(t time.Time) string { return fmtTimeIn(t, time.Local) }

// fmtTimeIn writes t in the zone loc; "" for the zero time.
func fmtTimeIn(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	return t.In(loc).Format("2006-01-02 15:04:05")
}

func fmtDur(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

// fmtInt writes n with thousands separators: 12,200.
func fmtInt(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

func fmtBytes(n int64) string {
	if n <= 0 {
		return "-"
	}
	return config.FormatSize(n)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && cut < len(s) && s[cut]&0xC0 == 0x80 { // do not cut a UTF-8 sequence
		cut--
	}
	return s[:cut] + fmt.Sprintf(" ... (%d more bytes)", len(s)-cut)
}

// ---- paging, sorting and the filter of the recent runs

// TablePage is how many rows a table shows at once; a table with more is paged (SPEC v1.5 §5). RecentPage is
// how many recent runs the queue page shows at once.
const (
	TablePage  = 50
	RecentPage = 25
)

// pkgSorts are the orders of the run page's package tables (?sort=).
var pkgSorts = map[string]bool{"": true, "cost": true, "-cost": true, "duration": true, "-duration": true}

// sortParam reads ?sort= of the run page.
func sortParam(r *http.Request) (string, error) {
	v := r.URL.Query().Get("sort")
	if !pkgSorts[v] {
		return "", badRequest{fmt.Sprintf("sort=%q is not an order of the packages; use cost or duration, with a - first for the largest first", v)}
	}
	return v, nil
}

// sortPkgs puts the rows in the order; "" keeps the plan's.
func sortPkgs(rows []PkgRow, order string) {
	if order == "" {
		return
	}
	desc := strings.HasPrefix(order, "-")
	key := func(r PkgRow) float64 {
		if strings.TrimPrefix(order, "-") == "cost" {
			return r.CostUSD
		}
		return float64(r.DurationMS)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if desc {
			return key(rows[i]) > key(rows[j])
		}
		return key(rows[i]) < key(rows[j])
	})
}

// FilterProblem is a term of the filter box that was not applied, and why.
type FilterProblem struct {
	Term    string `json:"term"`
	Message string `json:"message"`
}

// runMatcher decides which runs a filter keeps, reading a run's events only for the keys its summary cannot
// answer (model, effort, pkg, class, outcome).
type runMatcher struct {
	s   *Server
	f   core.RunFilter
	pos map[string][]string
	neg map[string][]string
}

func (s *Server) newMatcher(f core.RunFilter) runMatcher {
	m := runMatcher{s: s, f: f, neg: map[string][]string{}, pos: map[string][]string{
		"project": f.Projects, "plan": f.Plans, "model": f.Models, "effort": f.Efforts, "status": f.Statuses,
		"kind": f.Kinds, "pkg": f.Packages, "class": f.Classes, "pr": f.PR, "outcome": f.Outcomes,
		"type": f.Types}}
	if f.Project != "" {
		m.pos["project"] = append(m.pos["project"], f.Project)
	}
	for k, v := range f.Not {
		m.neg[k] = append(m.neg[k], v...)
	}
	m.neg["project"] = append(m.neg["project"], f.NotProjects...)
	return m
}

// match reports whether the filter keeps the run: inside the time range, one of the values of every key given,
// none of the negated ones, and every free word somewhere in its id, plan or feature.
func (m runMatcher) match(r core.RunSummary) bool {
	if (!m.f.From.IsZero() && r.Started.Before(m.f.From)) || (!m.f.To.IsZero() && !r.Started.Before(m.f.To)) {
		return false
	}
	if m.f.Status != "" && r.Status != m.f.Status {
		return false
	}
	hay := strings.ToLower(r.ID + " " + r.Plan + " " + r.Prefix + " " + r.Feature)
	for _, w := range m.f.Text {
		if !strings.Contains(hay, strings.ToLower(w)) {
			return false
		}
	}
	var info *runInfo
	loaded := false
	state := func() *runInfo {
		if !loaded {
			loaded = true
			if run, err := m.s.st.OpenRun(r.ID); err == nil {
				if evs, err := run.Events(); err == nil {
					info = &runInfo{st: core.Fold(evs), classes: map[string]bool{}}
					for _, d := range queuedOf(evs) {
						info.classes[classKind(d.Class)] = true
					}
					info.plan = runPlan(run.Dir())
				}
			}
		}
		return info
	}
	for key, vals := range m.pos {
		if len(vals) == 0 {
			continue
		}
		ok := false
		for _, v := range vals {
			if runHas(r, state, key, v) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	for key, vals := range m.neg {
		for _, v := range vals {
			if runHas(r, state, key, v) {
				return false
			}
		}
	}
	return true
}

// runInfo is what a run's events say beyond its summary: its state and the class kinds of its packages.
type runInfo struct {
	st      core.RunState
	classes map[string]bool
	plan    *core.Plan // the plan frozen in run.json, for the packages' types; nil when it has none
}

// runPlan reads the plan frozen in a run's run.json; nil when there is none or the file cannot be read.
func runPlan(dir string) *core.Plan {
	b, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		return nil
	}
	var rf struct {
		Plan *core.Plan `json:"plan"`
	}
	if json.Unmarshal(b, &rf) != nil {
		return nil
	}
	return rf.Plan
}

// The words of the type filter for a package without a type and for an integration, as the store names them.
const (
	typeNone        = "none"
	typeIntegration = "integration"
)

// runHas reports whether the run has the value for the key of the filter language.
func runHas(r core.RunSummary, state func() *runInfo, key, v string) bool {
	lv := strings.ToLower(v)
	kind := r.Kind
	if kind == "" {
		kind = core.RunKind(r.Prefix)
	}
	switch key {
	case "project":
		return r.Project == v
	case "plan":
		return r.Prefix == v || (lv != "" && strings.Contains(strings.ToLower(r.Plan), lv))
	case "status":
		return r.Status == v
	case "kind":
		if strings.EqualFold(v, typeIntegration) {
			if in := state(); in != nil {
				for _, b := range in.st.Batches {
					if b.Integration != nil {
						return true
					}
				}
			}
			return false
		}
		return kind == v
	case "pr":
		o := r.Outcome
		if in := state(); in != nil && o.PRURL == "" {
			o.PRURL = in.st.Outcome.PRURL
		}
		switch v {
		case "merged":
			return o.PRMerged
		case "open":
			return o.PRURL != "" && !o.PRMerged
		case "none":
			return o.PRURL == ""
		}
		return false
	case "outcome":
		o := r.Outcome
		if in := state(); in != nil {
			o = in.st.Outcome
		}
		switch v {
		case "resumed":
			return o.Resumes > 0
		case "pressure":
			return o.PressureStops > 0
		case "uncapped":
			return o.Uncapped > 0
		case "ratelimited":
			return o.RateLimitPauses > 0
		}
		return false
	case "model", "effort", "pkg", "class", "type":
		in := state()
		if in == nil {
			return false
		}
		if key == "class" {
			return in.classes[v]
		}
		if key == "type" {
			for _, b := range in.st.Batches {
				for _, p := range b.Packages {
					if t := plan.TypeOf(in.plan, p.ID); strings.EqualFold(t, v) || (t == "" && strings.EqualFold(v, typeNone)) {
						return true
					}
				}
				if b.Integration != nil && strings.EqualFold(v, typeIntegration) {
					return true
				}
			}
			return false
		}
		for _, b := range in.st.Batches {
			for _, p := range b.Packages {
				switch {
				case key == "model" && lv != "" && strings.Contains(strings.ToLower(p.Session.Model), lv),
					key == "effort" && p.Session.Effort == v,
					key == "pkg" && string(p.ID) == v:
					return true
				}
			}
			if ig := b.Integration; ig != nil && ((key == "model" && lv != "" && strings.Contains(strings.ToLower(ig.Model), lv)) ||
				(key == "effort" && ig.Effort == v)) {
				return true
			}
		}
	}
	return false
}

// ---- total rows (v2.4 SPEC §2) and the memory estimates (v2.4 SPEC §4)

// TotalRow is the row that ends a table: the sums over every row the table's filter matches, not only the
// rows of the page shown. Label is the first cell ("Total of 37 runs"), spanning Span columns; Page says how
// many rows the page shows when that is fewer ("this page: 25"); Cells are the other cells, in the order of
// the table's columns.
type TotalRow struct {
	Label string      `json:"label"`
	Page  string      `json:"page,omitempty"`
	Span  int         `json:"-"`
	Cells []TotalCell `json:"cells"`
}

// TotalCell is one cell of a total row. Title is the exact figure of a shortened one; Span the columns it
// spans (0 or 1: one).
type TotalCell struct {
	Text  string `json:"text"`
	Title string `json:"title,omitempty"`
	Num   bool   `json:"num,omitempty"`
	Span  int    `json:"-"`
	Opt   bool   `json:"-"` // its column is left out of a narrow page
}

// newTotal is a total row over n rows (one and many name them), shown of which the page shows; the label
// spans span columns.
func newTotal(n, shown int, one, many string, span int) *TotalRow {
	t := &TotalRow{Label: "Total of " + countWords(n, one, many), Span: span}
	if shown != n {
		t.Page = "this page: " + fmtInt(int64(shown))
	}
	return t
}

// add appends cells to the row and returns it.
func (t *TotalRow) add(cells ...TotalCell) *TotalRow {
	t.Cells = append(t.Cells, cells...)
	return t
}

// textCell is a cell of words; numCell one of a figure; blankCell empty columns.
func textCell(s string) TotalCell        { return TotalCell{Text: s} }
func numCell(s string) TotalCell         { return TotalCell{Text: s, Num: true} }
func blankCell(span int) TotalCell       { return TotalCell{Span: span} }
func spanCell(s string, n int) TotalCell { return TotalCell{Text: s, Span: n} }

// costCell is a total cost with 2 decimals, saying how many of its figures are partial: "$41.20 (2 partial)".
func costCell(usd float64, partial int) TotalCell {
	c := TotalCell{Text: fmt.Sprintf("$%.2f", usd), Num: true}
	if partial > 0 {
		c.Text += fmt.Sprintf(" (%d partial)", partial)
		c.Title = "includes " + countWords(partial, "partial figure", "partial figures") +
			": sessions that gave no final result, counted from the messages seen"
	}
	return c
}

// tokensCell is a token count shortened (29.4M), the exact figure in its title.
func tokensCell(n int64) TotalCell {
	return TotalCell{Text: shortInt(n), Title: fmtInt(n) + " tokens", Num: true}
}

// tokensSplit is the tokens in, out, cache read and cache write, shortened, the exact figures in the title.
func tokensSplit(u core.Usage, span int) TotalCell {
	return TotalCell{Span: span,
		Text: fmt.Sprintf("in %s, out %s, cache read %s, cache write %s",
			shortInt(u.Input), shortInt(u.Output), shortInt(u.CacheRead), shortInt(u.CacheWrite)),
		Title: fmt.Sprintf("in %s, out %s, cache read %s, cache write %s tokens",
			fmtInt(u.Input), fmtInt(u.Output), fmtInt(u.CacheRead), fmtInt(u.CacheWrite))}
}

// activeTotal is the total row of the active runs: runs; cost so far; tokens; sessions running now; packages
// done of all; memory in use (the estimates of the running sessions, summed). t comes from ActiveTotals.
func activeTotal(n, shown int, t core.Totals, running []LeaseRow) *TotalRow {
	var mem int64
	for _, l := range running {
		mem += l.Estimate
	}
	now := countWords(len(running), "session", "sessions") + " running now"
	if mem > 0 {
		now += ", " + fmtBytes(mem) + " in use"
	}
	all := t.Done + t.NotDone + t.Held + t.Waiting
	return newTotal(n, shown, "run", "runs", 4).add(
		TotalCell{Text: now, Title: fmtInt(mem) + " bytes of memory in use: the estimates of the running sessions, summed"},
		blankCell(1),
		numCell(fmtInt(int64(all))), TotalCell{Text: fmt.Sprintf("%d of %d done", t.Done, all), Num: true}, blankCell(1),
		tokensCell(t.Tokens.Total()), costCell(t.Cost, t.Partial), blankCell(1))
}

// recentTotal is the total row of recent runs, under the columns Run, Status and When, Took, Packages, Cost,
// Tokens and Remove: runs; merged pull requests and session time; wall time (summed); packages done; cost; tokens.
func recentTotal(n, shown int, t core.Totals) *TotalRow {
	wall, tok := textCell(tookWords(t.Wall)), tokensCell(t.Tokens.Total())
	wall.Num, wall.Opt, tok.Opt = true, true, true
	wall.Title = "wall time summed over the runs"
	return newTotal(n, shown, "run", "runs", 1).add(
		spanCell(countWords(t.MergedPRs, "pull request", "pull requests")+" merged, "+tookWords(t.Session)+" in sessions", 2),
		wall, TotalCell{Text: fmt.Sprintf("%s of %s", fmtInt(int64(t.Done)), fmtInt(int64(t.Done+t.NotDone))), Num: true,
			Title: "packages done"},
		costCell(t.Cost, t.Partial), tok, blankCell(1))
}

// sumRuns adds up the runs' summaries: cost, tokens, wall time (to now for a run not ended), packages done
// and not done, merged pull requests. Session time and partial figures come from runTotal, per run.
func sumRuns(rows []core.RunSummary, now time.Time, runTotal func(id string) (core.Totals, error)) core.Totals {
	t := core.Totals{Rows: len(rows)}
	for _, r := range rows {
		t.Cost += r.Usage.CostUSD
		t.Tokens = t.Tokens.Add(r.Usage)
		if !r.Started.IsZero() {
			end := r.Ended
			if end.IsZero() {
				end = now
			}
			t.Wall += end.Sub(r.Started)
		}
		t.Done += r.Done
		t.NotDone += max(r.Packages-r.Done, 0)
		if r.Outcome.PRMerged {
			t.MergedPRs++
		}
		if runTotal != nil {
			if rt, err := runTotal(r.ID); err == nil {
				t.Session += rt.Session
				t.Partial += rt.Partial
			}
		}
	}
	return t
}

// waitingTotal is the total row of the waiting runs: runs; the packages they will run.
func waitingTotal(rows []RunRow) *TotalRow {
	pkgs := 0
	for _, r := range rows {
		pkgs += r.Packages
	}
	return newTotal(len(rows), len(rows), "run", "runs", 3).add(
		spanCell(countWords(pkgs, "package", "packages")+" to run", 3))
}

// ovRunsTotal is the total row of the Overview's runs (Run, Project, Status, Started, Duration,
// Packages, Cost): the same as the recent runs of the queue, for the range and filter, times in hours.
func ovRunsTotal(shown int, t core.Totals) *TotalRow {
	tok := tokensCell(t.Tokens.Total())
	tok.Text, tok.Num = tok.Text+" tokens", false
	return newTotal(t.Rows, shown, "run", "runs", 2).add(
		textCell(countWords(t.MergedPRs, "pull request", "pull requests")+" merged"),
		tok,
		TotalCell{Text: fmtSecs(t.Wall.Seconds()) + " wall, " + fmtSecs(t.Session.Seconds()) + " in sessions", Num: true,
			Title: "wall time summed over the runs; session time summed over their sessions"},
		numCell(fmt.Sprintf("%d done, %d not done", t.Done, t.NotDone)),
		costCell(t.Cost, t.Partial))
}

// pkgSum adds up the packages (and integrations) of a run page's table.
type pkgSum struct {
	pkgs, done, notDone, held, integrations, partial int
	graph                                            bool // the table of a graph run: a column "Waits on" after State
	joins                                            int
	usage                                            core.Usage
	session                                          time.Duration
	peak                                             int64
}

// addPkg counts a package of state ps whose row is row.
func (a *pkgSum) addPkg(ps core.PkgState, row PkgRow) {
	a.pkgs++
	switch ps.Status {
	case core.PkgDone:
		a.done++
	case core.PkgHeld:
		a.held++
	default:
		a.notDone++
	}
	a.addSession(ps.Session, row)
}

// addSession adds a session's figures: its usage, its time (as its row shows it), its peak (the highest).
func (a *pkgSum) addSession(ss core.SessionState, row PkgRow) {
	a.usage = a.usage.Add(ss.Usage)
	if ss.Usage.Partial {
		a.partial++
	}
	a.session += time.Duration(row.DurationMS) * time.Millisecond
	a.peak = max(a.peak, ss.PeakBytes, row.Peak)
}

// merge adds the sums of another table.
func (a *pkgSum) merge(o pkgSum) {
	a.pkgs, a.done, a.notDone, a.held = a.pkgs+o.pkgs, a.done+o.done, a.notDone+o.notDone, a.held+o.held
	a.integrations, a.partial = a.integrations+o.integrations, a.partial+o.partial
	a.usage, a.session, a.peak = a.usage.Add(o.usage), a.session+o.session, max(a.peak, o.peak)
}

// row is the total row of a package table (Package, State, Model, Effort, Services, Class, Duration, Tokens,
// Cost, Peak memory, Failure stage, Reason, Commit): cost; tokens in, out, cache read, cache write; session
// time; done, not done, held; the highest peak. shown is how many packages the page shows.
func (a pkgSum) row(shown int) *TotalRow {
	t := newTotal(a.pkgs, shown, "package", "packages", 1)
	switch {
	case a.graph:
		var more []string
		if a.joins > 0 {
			more = append(more, countWords(a.joins, "join", "joins"))
		}
		if a.integrations > 0 {
			more = append(more, "the "+finishName)
		}
		if len(more) > 0 {
			t.Label += " and " + strings.Join(more, " and ")
		}
	case a.integrations == 0:
	case a.integrations == 1:
		t.Label += " and the integration"
	default:
		t.Label += " and " + countWords(a.integrations, "integration", "integrations")
	}
	peak := TotalCell{Num: true}
	if a.peak > 0 {
		peak.Text, peak.Title = fmtBytes(a.peak), "the highest peak of a session, not a sum"
	}
	t.add(textCell(fmt.Sprintf("%d done, %d not done, %d held", a.done, a.notDone, a.held)))
	if a.graph {
		t.add(blankCell(1))
	}
	return t.add(tokensSplit(a.usage, 4), numCell(tookWords(a.session)), tokensCell(a.usage.Total()), costCell(a.usage.CostUSD, a.partial),
		peak, blankCell(3))
}

// landTotal is the total row of a land's pull requests (Pull request, Answer, Action, Result, Reason,
// Sessions, Cost, Address): merged, waiting on you, left, failed; sessions; cost.
func landTotal(rows []LandPRRow) *TotalRow {
	var merged, waiting, left, failed, sessions, partial int
	var cost float64
	for _, r := range rows {
		switch r.Result {
		case core.PkgMerged:
			merged++
		case core.PkgWaiting:
			waiting++
		case core.PkgLeft:
			left++
		case core.PkgFailed:
			failed++
		}
		sessions += r.Sessions
		cost += r.CostUSD
		if r.partial {
			partial++
		}
	}
	return newTotal(len(rows), len(rows), "pull request", "pull requests", 3).add(
		spanCell(fmt.Sprintf("%d merged, %d waiting on you, %d left, %d failed", merged, waiting, left, failed), 2),
		numCell(fmtInt(int64(sessions))), costCell(cost, partial), blankCell(1))
}

// Total is the total row of a compare page's "only in" table: cost; duration.
func (o compareOnly) Total() *TotalRow {
	if len(o.Pkgs) == 0 {
		return nil
	}
	var ms int64
	var cost float64
	for _, p := range o.Pkgs {
		if s := cmp.Or(p.A, p.B); s != nil {
			ms += s.DurationMS
			cost += s.CostUSD
		}
	}
	span := 3 // the id, model and effort
	if o.Titles {
		span++
	}
	return newTotal(len(o.Pkgs), len(o.Pkgs), o.Noun, o.Nouns, span).add(numCell(fmtMS(ms)), costCell(cost, 0), blankCell(1))
}

// lastPeaks is how many of an estimate's peaks the table shows; the others are in the cell's title.
const lastPeaks = 5

// EstimateGroup is the estimates of one project, a section closed at first whose heading gives how many and
// the highest (v2.6 SPEC §1 V9).
type EstimateGroup struct {
	Project string
	Rows    []EstimateView
	Highest int64
}

// Note is the heading's count and highest estimate: "3 estimates, highest 6G".
func (g EstimateGroup) Note() string {
	return countWords(len(g.Rows), "estimate", "estimates") + ", highest " + fmtBytes(g.Highest)
}

// EstimateGroups is the page of projects whose estimates the queue shows.
func (p QueuePage) EstimateGroups() []EstimateGroup {
	if p.EstimatesPager.To > len(p.estimateGroups) {
		return nil
	}
	return p.estimateGroups[p.EstimatesPager.From:p.EstimatesPager.To]
}

// groupEstimates groups estimates sorted by project, one group per project.
func groupEstimates(rows []EstimateView) []EstimateGroup {
	var out []EstimateGroup
	for _, e := range rows {
		if len(out) == 0 || out[len(out)-1].Project != e.Project {
			out = append(out, EstimateGroup{Project: e.Project})
		}
		g := &out[len(out)-1]
		g.Rows = append(g.Rows, e)
		g.Highest = max(g.Highest, e.Estimate)
	}
	return out
}

// queueMemory is the memory the queue may use: the machine's total less the reserve of the config file (else
// the default one); 0 when the total is not known.
func (s *Server) queueMemory() (limit, total, reserve int64) {
	if s.total <= 0 {
		return 0, 0, 0
	}
	reserve = config.Default().Memory.Reserve
	if s.cfg != "" {
		if c, err := config.LoadFile(s.cfg); err == nil {
			reserve = c.Memory.Reserve
		}
	}
	return max(s.total-reserve, 0), s.total, reserve
}

// runningTotal is the total row of the running sessions: how many; their estimates summed, against the memory
// the queue may use when it is known ("6.0G of 24.5G").
func runningTotal(rows []LeaseRow, shown int, limit, total, reserve int64) *TotalRow {
	var sum int64
	for _, l := range rows {
		sum += l.Estimate
	}
	c := TotalCell{Text: sizeOne(sum), Num: true, Title: fmtInt(sum) + " bytes: the estimates of the running sessions, summed"}
	if limit > 0 {
		c.Text += " of " + sizeOne(limit)
		c.Title += fmt.Sprintf(", against the %s the queue may use (this machine's %s less the %s reserve)",
			sizeOne(limit), sizeOne(total), sizeOne(reserve))
	}
	return newTotal(len(rows), shown, "session", "sessions", 5).add(c, blankCell(2))
}

// sizeOne is a size with one decimal kept, so a sum and its limit read alike: "6.0G", "24.5G", "512.0M".
func sizeOne(n int64) string {
	for _, u := range []struct {
		s string
		v int64
	}{{"T", 1 << 40}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}} {
		if n >= u.v {
			return fmt.Sprintf("%.1f%s", float64(n)/float64(u.v), u.s)
		}
	}
	return strconv.FormatInt(n, 10)
}

// PeaksText is the last peaks, newest last; "" when there is none.
func (e EstimateView) PeaksText() string {
	peaks := e.Peaks[max(len(e.Peaks)-lastPeaks, 0):]
	if len(peaks) == 0 {
		return ""
	}
	s := peaksList(peaks)
	if len(e.Peaks) > len(peaks) {
		s = "… " + s
	}
	return s
}

// PeaksTitle is every peak, newest last, when the cell shows only the last ones; "" otherwise.
func (e EstimateView) PeaksTitle() string {
	if len(e.Peaks) <= lastPeaks {
		return ""
	}
	return fmt.Sprintf("all %d peaks, newest last: %s", len(e.Peaks), peaksList(e.Peaks))
}

func peaksList(peaks []int64) string {
	parts := make([]string, len(peaks))
	for i, p := range peaks {
		parts[i] = fmtBytes(p)
	}
	return strings.Join(parts, ", ")
}

// filterEstimates keeps the estimates whose project or memory class contains q (any case), sorted by project,
// their order otherwise kept.
func filterEstimates(rows []EstimateView, q string) []EstimateView {
	q = strings.ToLower(strings.TrimSpace(q))
	out := []EstimateView{}
	for _, e := range rows {
		if q == "" || strings.Contains(strings.ToLower(e.Project), q) || strings.Contains(strings.ToLower(e.Class), q) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out
}
