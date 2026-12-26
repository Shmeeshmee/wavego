package core

import "time"

// RunMeta is what a run is created with; it is frozen in run.json.
type RunMeta struct {
	Project, Repo, PlanDir, Prefix, Feature string
	Plan                                    *Plan
	Options                                 map[string]string
	// PlanKind is where the plan comes from: "repo" or "store" (v1.9); empty in older runs means "repo".
	PlanKind string
	// PlanName is the plan's folder relative to the repository, or the stored plan's name.
	PlanName string
}

// Store holds every run's folder, events and the run history (history.jsonl) under $WAVEGO_HOME.
type Store interface {
	CreateRun(RunMeta) (Run, error)
	OpenRun(id string) (Run, error)
	Active(repo, prefix string) (Run, bool, error) // through <repo>/.git/wavego/<prefix>/active
	SetActive(repo, prefix, id string) error
	ClearActive(repo, prefix string) error
	Runs(RunFilter) ([]RunSummary, error)
	MarkRead(id string) error
	GC(now time.Time, dryRun bool) ([]string, error)
	Query() Query
	Close() error
}

// Run is one run's folder and event log.
type Run interface {
	ID() string
	Dir() string
	PkgDir(PackageID) string // created on first call
	BatchDir(n int) string
	Emit(Event) error // sets Seq and Time, appends, syncs, indexes
	Events() ([]Event, error)
	State() (RunState, error)
}

// Query answers the history questions of the page, the MCP server and the text output.
type Query interface {
	Tools(run string, pkg PackageID) ([]ToolSpan, error)
	Checks(run string, pkg PackageID) ([]CheckRow, error)
	// Overview sums the runs the filter selects for the Overview page, in buckets of the given size.
	Overview(f RunFilter, bucket string) (Overview, error)
	// RunsPage is one page of the runs the filter selects. sort: start|duration|cost|packages; a "-" prefix
	// descends. page counts from 1. totals sum every run the filter selects, not only the page's (v2.4);
	// totals.Rows is how many there are.
	RunsPage(f RunFilter, sort string, page, size int) (rows []RunSummary, totals Totals, err error)
	// RunTotals sums the packages of one run (v2.4).
	RunTotals(run string) (Totals, error)
	// ActiveTotals sums the runs that are active now (v2.4).
	ActiveTotals() (Totals, error)
	// TopPackages is the n most expensive packages by cost|duration|tokens, the rest summed in other.
	TopPackages(f RunFilter, by string, n int) (rows []PackageRow, other PackageRow, err error)
	// Timeline is the shape of one run: a row per package and integration with its queued, running,
	// checking and paused spans.
	Timeline(run string) (Timeline, error)
	// Forecast is the expected finish and cost of a run: now, for an active run; as at its start, for an
	// ended one.
	Forecast(run string) (Forecast, error)
	// Insights sums what the finished runs the filter selects teach (forecast accuracy, causes of stops,
	// rework, parallelism, cache share).
	Insights(f RunFilter) (Insights, error)
	// Views are the saved views of the Overview, by name (v2.0 SPEC §5).
	Views() ([]View, error)
	// SaveView keeps v, replacing a view of the same name; it refuses one past MaxViews.
	SaveView(v View) error
	// RemoveView forgets the view of that name.
	RemoveView(name string) error
	// FindRun finds a run by id across every project of the store (v2.3 SPEC §2): its repository and project.
	// ok is false for an id no project has; whether the repository is allowed is the caller's question.
	FindRun(id string) (repo, project string, ok bool, err error)
}

// Totals is the total row of a table (v2.4 SPEC §2): sums over every row the filter matches, not only the
// rows of the page shown.
type Totals struct {
	Rows                         int     // rows the filter matches
	Cost                         float64 // dollars
	Partial                      int     // how many costs are partial
	Tokens                       Usage
	Wall, Session                time.Duration
	Done, NotDone, Held, Waiting int
	MergedPRs                    int
	PeakMax                      int64 // bytes
	EstimateSum                  int64 // bytes
}

// RunFilter selects runs; zero fields select everything.
type RunFilter struct {
	Project string
	Repo    string
	Prefix  string
	Status  string    // a run status
	Since   time.Time // runs started at or after
	Until   time.Time // runs started before
	Unread  bool      // only runs not marked read
	Limit   int       // 0: no limit; newest first

	// The filter of the Overview (v1.5); all optional, empty means any.
	From, To                                                                 time.Time
	Projects, NotProjects                                                    []string
	Plans, Models, Efforts, Statuses, Kinds, Packages, Classes, PR, Outcomes []string
	Types                                                                    []string            // package types (v1.7); "type" is also a key of Not
	Not                                                                      map[string][]string // negated values per key, for every key but project
	Text                                                                     []string            // free words
}

// RunSummary is one row of the run history.
type RunSummary struct {
	ID, Project, Repo, Plan, Prefix, Feature string
	Kind                                     string // "plan" | "land" (RunKind of the prefix)
	Status, Reason                           string
	Started, Ended                           time.Time // Ended is zero while running
	Read                                     bool
	Packages, Done, Failed                   int
	Usage                                    Usage
	After                                    string  // the run it waited for (--after)
	Outcome                                  Outcome // resumes, failures, pauses, pull request
	Budget                                   float64 // dollars; 0: no cap
	// Title is what the run is about, without its project (internal/title). The store fills it for every run
	// it lists, those with a line written before v2.28 included.
	Title string `json:"title,omitempty"`
}

// ToolSpan is one tool call of a session.
type ToolSpan struct {
	Run                                  string
	Pkg                                  PackageID
	ID, Name, Summary, ParentTool, Agent string
	Start                                time.Time
	Duration                             time.Duration // 0 while running
	OK, Finished                         bool
}

// CheckRow is one `wavego check` of a package.
type CheckRow struct {
	Run      string
	Pkg      PackageID
	Time     time.Time
	Name     string
	OK       bool
	Exit     int
	Duration time.Duration
	Log      string
	Wait     time.Duration // time waited for a check slot
	OOM      bool          // killed at its memory cap (v2.7)
}

// DurRow is time spent per key (a tool name, a project).
type DurRow struct {
	Key        string
	Count      int
	Total, Max time.Duration
}
