// Package config reads ~/.config/wavego/config.toml and $WAVEGO_HOME, with the defaults of SPEC §16.
package config

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/prsize"
)

// Config is wavego's whole configuration.
type Config struct {
	Home      string // $WAVEGO_HOME, default ~/.local/share/wavego
	Claude    string // $WAVE_CLAUDE, default "claude"
	Memory    Memory
	Run       Run
	Serve     Serve
	Retention Retention
	MCP       MCP
	Purge     Purge
	Limits    Limits
	Notify    Notify
	Land      Land
	Check     Check
	// Containers is when the compose services of a package run (v2.34).
	Containers Containers
	Triage     Triage
	Progress   Progress
	Tickets    Tickets
	Deploy     Deploy
	Tests      Tests
	PR         PR
	Flow       Flow
	Models     Models // models.by_repo (v2.30); read it through ChoiceFor
	// Warnings are what Parse noticed without refusing the file: keys read as aliases of newer ones (v2.5).
	// Whoever loads the config shows them.
	Warnings []string
}

// Memory is the [memory] table: admission by memory.
type Memory struct {
	Reserve         int64 // bytes kept free for the machine
	DefaultEstimate int64 // bytes per session before anything is learned
	MaxSessions     int   // sessions of every run on this machine at once
	Cap             bool  // cap each session's memory with a systemd scope
	Floor           int64 // bytes; below this much available memory the pressure guard stops a session
	RequireCap      bool  // refuse to start a session that cannot be capped
	BareEstimate    int64 // bytes per session of class "bare" before anything is learned
}

// Containers is the [containers] table (v2.34): the compose services of a package run only while a check needs them.
type Containers struct {
	Mode  string        // one of ContainerModes
	Max   int           // stacks at once on this machine; 0: memory alone decides
	Wait  time.Duration // how long a check waits for room before it gives its turn back
	Idle  time.Duration // how long a stack no check uses stays up
	Start time.Duration // how long services may take to become healthy
}

// ContainerModes are the values of containers.mode: containers are held by a check, or by the whole session as
// before v2.34.
var ContainerModes = []string{"check", "session"}

// The bounds of the [containers] table. The default wait, 4 minutes, is below the 5 minutes a session's prompt
// cache lives by default, so that a waiting session comes back in time; a longer one suits run.cache = "1h".
const (
	MaxContainers      = 16
	MinContainersWait  = 30 * time.Second
	MaxContainersWait  = 9 * time.Minute
	MinContainersIdle  = 10 * time.Second
	MaxContainersIdle  = 30 * time.Minute
	MinContainersStart = 10 * time.Second
	MaxContainersStart = 30 * time.Minute
)

// Run is the [run] table: defaults of a run.
type Run struct {
	Max int
	// Timeout is the ceiling of a session's time, against runaway cost (v2.5: default 4h).
	Timeout time.Duration
	// StallTimeout is how long a session may go without progress of any kind (output, CPU, a file change)
	// before it is stopped (v2.5 SPEC §2).
	StallTimeout time.Duration
	// IdleTimeout and IdleToolLimit are the idle clock of v2.1, replaced by StallTimeout in v2.5. They are
	// still read from run.idle_timeout and run.idle_tool_limit, which are now aliases of run.stall_timeout.
	IdleTimeout time.Duration
	// IdleToolLimit is how long a tool may stay in progress before the idle clock runs again (v2.1).
	IdleToolLimit time.Duration
	Model         string
	Effort        string
	MCP           string  // "none" | "inherit": whether sessions start with the user's MCP servers
	BriefWarn     int64   // bytes; a brief above this gives a warning
	Budget        float64 // dollars a run may spend before it drains; 0: no cap
	// InlineFile and InlineTotal are the bytes of a package's reads that go into its brief: per file and in
	// all (v1.7). InlineFile 0 turns inlining off.
	InlineFile, InlineTotal int64
	// TurnBudgetMargin is how far past its turn budget a package session may go before wavego wraps it up:
	// the wrap-up starts when its turns pass budget × margin; 0 turns the wrap-up off (v2.20 SPEC B1, B2).
	TurnBudgetMargin float64
	// TurnTooBig is the estimated turns above which a plan check warns that a package should be split.
	TurnTooBig int
	Path       []string // absolute folders put in front of the PATH of sessions
	// Cache is how long the prompt cache of headless sessions lives, one of CacheTTLs; "": claude decides (v2.32).
	Cache string
}

// MaxSessions is the most memory.max_sessions and run.max take (v2.32 SPEC S6).
const MaxSessions = 64

// CacheTTLs are the values of run.cache.
var CacheTTLs = []string{"", "5m", "1h"}

// DefaultCache is run.cache without a setting: sessions work without long pauses, and an hour's cache costs more
// to write.
const DefaultCache = "5m"

// Serve is the [serve] table.
type Serve struct {
	Addr        string
	RefreshLive time.Duration // how often the page refreshes while something runs
	RefreshIdle time.Duration // how often it refreshes otherwise
}

// Retention is the [retention] table: when `gc` removes run folders.
type Retention struct {
	ReadDays   int
	UnreadDays int
	// Plans is how long after its last run finished a stored plan is kept (v1.9 SPEC §2); 0: never removed.
	Plans time.Duration
	// Questions is how far back the inbox reads the reports and stopped runs of finished, stopped and active
	// runs (v2.12 SPEC Q4); default 336h (14 days). Package and ticket questions are listed whatever their age.
	Questions time.Duration
}

// MCP is the [mcp] table.
type MCP struct {
	AllowRepos   []string // repositories the MCP server may start runs in
	AllowParents []string // folders whose repositories (directly inside) the MCP server may start runs in
}

// Purge is the [purge] table: what is removed after a run.
type Purge struct {
	Transcripts string // "finish" | "read" | "keep"
	Plan        string // "finish" | "keep"
	Branches    bool   // remove merged package branches
	// ClaudeTranscripts also removes the transcripts Claude Code itself kept for the run's sessions.
	ClaudeTranscripts bool
}

// Limits is the [limits] table: how the queue pauses on a rate limit whose reset time is unknown.
type Limits struct {
	Backoff    time.Duration // the first pause
	BackoffMax time.Duration // the longest pause
}

// Notify is the [notify] table: how a person is told that a run ended or needs them.
type Notify struct {
	Desktop bool   // show a desktop notification when one can be shown
	Command string // run this command too; "" for none
	// Questions sends the notifications above when a package or a ticket asks the owner (v2.12 SPEC Q8).
	Questions bool
}

// Land is the [land] table: how `wavego land` treats pull requests (v1.4).
type Land struct {
	Reviewers    []string      // logins whose review counts; empty: the signed-in user
	Merge        string        // "squash" | "merge" | "rebase"
	DeleteBranch bool          // delete the head branch after the merge
	CITimeout    time.Duration // how long to wait for pending checks
	Rounds       int           // fix rounds per pull request in one land
	BotComments  bool          // give review bots' comments to a fix session as suggestions
	CIBlocked    string        // "local" | "wait": what a land does when the forge's checks cannot run (v1.8)
	LocalTimeout time.Duration // how long one local check command may take (v1.8)
	// KeepGoingBilling is land.keep_going_billing (v2.14 SPEC B1); nil when the file does not set it, and
	// then KeepGoing derives it from CIBlocked. Read it through KeepGoing.
	KeepGoingBilling *bool
	// CopilotWait is land.copilot_wait: how long a land waits for Copilot's review; 0 does not wait (v2.14 C1).
	CopilotWait time.Duration
	// RerunFailed is land.rerun_failed: how often a land re-runs a pull request's failed jobs per head commit
	// before a fix session; 0 does not re-run (v2.25 SPEC L2).
	RerunFailed int
	// BaseWait is land.base_wait: how long a land waits for a red base branch to turn green; 0 does not wait
	// (v2.25 SPEC L3).
	BaseWait time.Duration
	// BasePoll is land.base_poll: how often a land reads the base branch's checks while it waits (v2.25 SPEC L3).
	BasePoll time.Duration
	// MergeByRepo is land.merge_by_repo: repository path -> merge method, for the repositories whose method is
	// not land.merge (v2.27 SPEC M1); empty: none. Read it through MergeFor.
	MergeByRepo map[string]string
}

// MergeFor returns the merge method of a land in repo (v2.27 SPEC M1): the one land.merge_by_repo lists for
// it, else land.merge, else "squash".
func (l Land) MergeFor(repo string) string {
	if m := l.MergeByRepo[filepath.Clean(repo)]; m != "" && repo != "" {
		return m
	}
	if l.Merge != "" {
		return l.Merge
	}
	return "squash"
}

// MergeListed reports whether land.merge_by_repo lists repo, so its method comes from there and not from
// land.merge.
func (l Land) MergeListed(repo string) bool {
	return repo != "" && l.MergeByRepo[filepath.Clean(repo)] != ""
}

// KeepGoing reports whether a land keeps going when GitHub billing is down (v2.14 SPEC B1): CI that cannot
// start is replaced by the local checks and a Copilot blocked by billing is not waited for. land.keep_going_billing
// wins when set; without it, land.ci_blocked = "wait" means off; the default is on.
func (l Land) KeepGoing() bool {
	if l.KeepGoingBilling != nil {
		return *l.KeepGoingBilling
	}
	return l.CIBlocked != "wait"
}

// Check is the [check] table: how `wavego check` spares the machine (v1.6).
type Check struct {
	Max   int // checks at once on the machine, 1 to 16
	Nice  int // niceness of a check's command, 0 to 19
	Procs int // cores a check's Go commands may use, 0 to 64; 0: half the cores, at least 2
	// Memory is the memory cap of a check's command in bytes, in its own systemd user scope; 0: no cap (v2.7).
	Memory int64
}

// Tickets is the [tickets] table: which repositories' labelled issues wavego works on, and how (v2.8).
type Tickets struct {
	Repos      []string // absolute paths, each also in mcp.allow_repos; empty: tickets are off
	Trusted    []string // logins whose label counts; empty: the login gh is signed in as
	Sensitive  []string // globs of paths a pull request may not touch to be merged without a person
	Label      string   // the label that makes an issue a ticket
	MergeLabel string   // the label that also lets wavego merge the pull request
	PlanModel  string   // the model of the planning session; "": the run's
	PlanEffort string   // the effort of the planning session; "": the run's
	MaxLines   int      // most added+removed lines of a pull request merged without a person
	MaxRuns    int      // ticket runs at once per repository
	// StartRetries is how many later polls try again to start a ticket's stored plan whose run did not start
	// (v2.11 R6); 0: none, the ticket stays blocked with its comment at once.
	StartRetries int
	// Jira (v2.15 J1): the repositories listed in JiraProjects take their tickets from a Jira Cloud project.
	JiraProjects  map[string]string // repository path -> project key, from tickets.jira_projects; empty: none
	JiraSite      string            // https://<name>.atlassian.net, without a trailing slash
	JiraEmail     string            // the e-mail of the account the token belongs to
	JiraTokenFile string            // the token's file when WAVEGO_JIRA_TOKEN is not set; default <config folder>/jira-token
	JiraTrusted   []string          // Jira account ids whose label counts; empty: the token's account
	JiraDone      string            // the transition used when the pull request merges; "": the first to Done; "off": none
}

// JiraProject returns the Jira project key of a repository of tickets.jira_projects, "" when the repository
// takes its tickets from GitHub.
func (t Tickets) JiraProject(repo string) string {
	if repo = strings.TrimSpace(repo); repo == "" {
		return ""
	}
	return t.JiraProjects[filepath.Clean(repo)]
}

// PR is the [pr] table: what wavego does to the pull requests it opens (v2.22).
type PR struct {
	AutoViewed []string // globs of the low-risk files marked viewed; empty: none is marked
	MaxLines   int      // most real-code lines (added plus removed) of one plan pull request; 0: no limit
}

// DefaultAutoViewed is pr.auto_viewed when the config file does not set it: tests, docs, lock files, images.
var DefaultAutoViewed = []string{
	"*_test.go", "**/test/**", "**/tests/**", "*.test.*", "*.spec.*", "**/testdata/**", "*.md", "docs/**", "go.sum",
	"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "*.golden", "*.png", "*.jpg", "*.jpeg", "*.gif", "*.svg", "*.webp",
}

// Flow is the [flow] table: how a flow orders its plans (v2.26).
type Flow struct {
	SharedOK []string // flow.shared_ok: globs of the shared files that do not order plans; empty: every shared path orders
}

// DefaultSharedOK is flow.shared_ok when the config file does not set it: documents and skills.
var DefaultSharedOK = []string{"docs/**", "*.md", "skills/**"}

// MaxPRLines is the most pr.max_lines takes.
const MaxPRLines = 1000000

// Deploy is the [deploy] table: which repositories wavego deploys to staging after a merge, through their own
// GitHub Actions workflow, and how long and how often it tries (v2.18 D1).
type Deploy struct {
	Targets map[string]Target // repository path -> target, from deploy.targets; empty: nothing deploys
	Timeout time.Duration     // how long a deploy's workflow run is followed; default 30m
	Rounds  int               // fix sessions per failed deploy of one commit; default 2
}

// Target is where one repository deploys: the workflow file under .github/workflows and its environment.
type Target struct{ Workflow, Environment string }

// DefaultEnvironment is a target's environment when its entry names none.
const DefaultEnvironment = "staging"

// MaxDeployRounds is the most deploy.rounds takes.
const MaxDeployRounds = 10

// TargetOf returns the target of a repository of deploy.targets; false when the repository does not deploy.
func (d Deploy) TargetOf(repo string) (Target, bool) {
	if repo = strings.TrimSpace(repo); repo == "" {
		return Target{}, false
	}
	t, ok := d.Targets[filepath.Clean(repo)]
	return t, ok
}

// Tests is the [tests] table: how test runs of a repository's .wavego/TESTS.md go (v2.23 T2, T3).
type Tests struct {
	Timeout     time.Duration // tests.timeout: how long one area's session may take; default 30m
	Tickets     bool          // tests.tickets: findings get the ticket label, so ticket mode picks them up; default false
	MaxFindings int           // tests.max_findings: findings filed per run, the rest only listed on the page; default 10
}

// MaxTestFindings is the most tests.max_findings takes.
const MaxTestFindings = 100

// JiraDoneOff is the tickets.jira_done value that moves no ticket when its pull request merges.
const JiraDoneOff = "off"

// DefaultJiraTokenFile is tickets.jira_token_file when the config file does not set it: jira-token in the
// folder of the config file; "" when there is no such folder.
func DefaultJiraTokenFile() string {
	p := Path()
	if p == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(p), "jira-token")
}

// DefaultSensitive is tickets.sensitive when the config file does not set it.
var DefaultSensitive = []string{
	"**/migrations/**", "**/*migration*", "**/*.sql", ".github/**", "**/auth/**", "**/*auth*.go", "**/*secret*",
	"**/.env*", "**/Dockerfile*", "**/docker-compose*", "go.mod", "go.sum", "package.json", "package-lock.json",
	"pubspec.yaml",
}

// DefaultCheckMemory is check.memory when the config file does not set it.
const DefaultCheckMemory = 4 << 30

// Progress is the [progress] table: the progress reports of a project (v2.28 SPEC S8).
type Progress struct {
	Story bool // one read-only session writes the story of a report; off: the numbers and charts alone
}

// Triage is the [triage] table: the read-only session that diagnoses a run that ended badly (v2.0 SPEC §4).
type Triage struct {
	Mode     string        // "on" | "off"
	Timeout  time.Duration // how long the session may take
	MaxTurns int           // the session's most turns
}

// TriageModes are the values of triage.mode.
var TriageModes = []string{"on", "off"}

// The bounds of triage.max_turns.
const (
	MinTriageTurns = 1
	MaxTriageTurns = 200
)

// The defaults and bounds of run.turn_budget_margin and run.turn_too_big (v2.20 SPEC B1). The margin is 0 (no
// wrap-up) or from MinTurnBudgetMargin to MaxTurnBudgetMargin.
const (
	DefaultTurnBudgetMargin = 1.5
	MinTurnBudgetMargin     = 1.1
	MaxTurnBudgetMargin     = 5.0
	DefaultTurnTooBig       = 60
	MinTurnTooBig           = 10
	MaxTurnTooBig           = 500
)

// CheckTurnBudgetMargin says what is wrong with a run.turn_budget_margin, or nil.
func CheckTurnBudgetMargin(m float64) error {
	if m == 0 || (m >= MinTurnBudgetMargin && m <= MaxTurnBudgetMargin) {
		return nil
	}
	return fmt.Errorf("must be 0 (no wrap-up) or from %v to %v", MinTurnBudgetMargin, MaxTurnBudgetMargin)
}

// DefaultCopilotWait is the default of land.copilot_wait (v2.14 SPEC C1).
const DefaultCopilotWait = 15 * time.Minute

// MaxCopilotWait is the longest land.copilot_wait.
const MaxCopilotWait = 2 * time.Hour

// The defaults and bounds of land.rerun_failed, land.base_wait and land.base_poll (v2.25 SPEC Settings).
const (
	DefaultRerunFailed = 1
	MaxRerunFailed     = 3
	DefaultBaseWait    = 2 * time.Hour
	MaxBaseWait        = 24 * time.Hour
	DefaultBasePoll    = 5 * time.Minute
	MinBasePoll        = time.Minute
	MaxBasePoll        = time.Hour
)

// CIBlockedModes are the values of land.ci_blocked: run the checks on this machine, or wait for a person.
var CIBlockedModes = []string{"local", "wait"}

// MinIdleToolLimit and MaxIdleToolLimit bound run.idle_tool_limit (v2.1).
const (
	MinIdleToolLimit = 10 * time.Minute
	MaxIdleToolLimit = 12 * time.Hour
)

// The bounds of run.stall_timeout and run.timeout on the Settings page (v2.5 SPEC §2). The config file
// takes any duration above 0 for both, so that a test can make them short.
const (
	MinStallTimeout = time.Minute
	MaxStallTimeout = 2 * time.Hour
	MinTimeout      = 10 * time.Minute
	MaxTimeout      = 24 * time.Hour
)

// StallAliases are the keys of v2.1 read as run.stall_timeout, in the order they give way to one another:
// run.stall_timeout first, then run.idle_timeout, then run.idle_tool_limit (v2.5).
var StallAliases = []string{"run.idle_timeout", "run.idle_tool_limit"}

// The bounds of land.local_timeout.
const (
	MinLocalTimeout = time.Minute
	MaxLocalTimeout = 4 * time.Hour
)

// MergeMethods are the values of land.merge.
var MergeMethods = []string{"squash", "merge", "rebase"}

// Efforts are the effort levels the claude command accepts.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}

// Default returns the defaults of SPEC §16, with Home and Claude from the environment. There is no default
// model or effort: without a setting the claude command decides (v1.2 SPEC F7).
func Default() Config {
	c := Config{
		Memory: Memory{Reserve: 6 << 30, DefaultEstimate: 6 << 30, MaxSessions: 4, Cap: true, Floor: 2 << 30, BareEstimate: 1 << 30},
		Run: Run{Max: 3, Timeout: 4 * time.Hour, StallTimeout: 15 * time.Minute, IdleTimeout: 20 * time.Minute, IdleToolLimit: 90 * time.Minute, MCP: "none", BriefWarn: 24 << 10,
			InlineFile: 12 << 10, InlineTotal: 60 << 10, Path: []string{}, TurnBudgetMargin: DefaultTurnBudgetMargin, TurnTooBig: DefaultTurnTooBig, Cache: DefaultCache},
		Serve:     Serve{Addr: "127.0.0.1:7878", RefreshLive: 3 * time.Second, RefreshIdle: 15 * time.Second},
		Retention: Retention{ReadDays: 7, UnreadDays: 30, Plans: 720 * time.Hour, Questions: 336 * time.Hour},
		MCP:       MCP{AllowRepos: []string{}, AllowParents: []string{}},
		Purge:     Purge{Transcripts: "finish", Plan: "finish", Branches: true, ClaudeTranscripts: true},
		Limits:    Limits{Backoff: 15 * time.Minute, BackoffMax: time.Hour},
		Notify:    Notify{Desktop: true, Questions: true},
		Land: Land{Reviewers: []string{}, Merge: "squash", DeleteBranch: true, CITimeout: 30 * time.Minute, Rounds: 2, BotComments: true,
			CIBlocked: "local", LocalTimeout: 30 * time.Minute, CopilotWait: DefaultCopilotWait,
			RerunFailed: DefaultRerunFailed, BaseWait: DefaultBaseWait, BasePoll: DefaultBasePoll, MergeByRepo: map[string]string{}},
		Check:      Check{Max: 2, Nice: 10, Procs: 0, Memory: DefaultCheckMemory},
		Containers: Containers{Mode: "check", Wait: 4 * time.Minute, Idle: 3 * time.Minute, Start: 2 * time.Minute},
		Progress:   Progress{Story: true},
		Triage:     Triage{Mode: "on", Timeout: 10 * time.Minute, MaxTurns: 25},
		Tickets: Tickets{Repos: []string{}, Trusted: []string{}, Sensitive: append([]string{}, DefaultSensitive...),
			Label: "wavego", MergeLabel: "wavego:merge", MaxLines: 400, MaxRuns: 3, StartRetries: 3,
			JiraProjects: map[string]string{}, JiraTokenFile: DefaultJiraTokenFile(), JiraTrusted: []string{}},
		Deploy: Deploy{Targets: map[string]Target{}, Timeout: 30 * time.Minute, Rounds: 2},
		Tests:  Tests{Timeout: 30 * time.Minute, MaxFindings: 10},
		PR:     PR{AutoViewed: append([]string{}, DefaultAutoViewed...)},
		Flow:   Flow{SharedOK: append([]string{}, DefaultSharedOK...)},
		Models: Models{ByRepo: map[string]map[Use]ModelEntry{}},
	}
	c.Home, _ = Home()
	c.Claude = Claude()
	return c
}

// Home returns $WAVEGO_HOME, else ~/.local/share/wavego.
func Home() (string, error) {
	if h := os.Getenv("WAVEGO_HOME"); h != "" {
		return h, nil
	}
	u, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home directory: set WAVEGO_HOME: %w", err)
	}
	return filepath.Join(u, ".local", "share", "wavego"), nil
}

// Claude returns the claude command: $WAVE_CLAUDE, else "claude".
func Claude() string {
	if c := os.Getenv("WAVE_CLAUDE"); c != "" {
		return c
	}
	return "claude"
}

// Path returns the config file: $WAVEGO_CONFIG, else <user config dir>/wavego/config.toml.
func Path() string {
	if p := os.Getenv("WAVEGO_CONFIG"); p != "" {
		return p
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "wavego", "config.toml")
}

// Load reads the config file at Path; a missing file gives the defaults.
func Load() (Config, error) { return LoadFile(Path()) }

// file is config.toml as written: sizes and durations are strings; nil is a key the file does not set.
type file struct {
	Memory struct {
		Reserve         *string
		DefaultEstimate *string
		MaxSessions     *int
		Cap             *bool
		Floor           *string
		RequireCap      *bool
		BareEstimate    *string
	}
	Run struct {
		Max              *int
		Timeout          *string
		StallTimeout     *string
		IdleTimeout      *string
		IdleToolLimit    *string
		Model            *string
		Effort           *string
		MCP              *string
		BriefWarn        *string
		Budget           *float64
		InlineFile       *string
		InlineTotal      *string
		Path             *[]string
		TurnBudgetMargin *float64
		TurnTooBig       *int
		Cache            *string
	}
	Serve struct {
		Addr        *string
		RefreshLive *string
		RefreshIdle *string
	}
	Retention struct {
		ReadDays   *int
		UnreadDays *int
		Plans      *string
		Questions  *string
	}
	MCP struct {
		AllowRepos   *[]string
		AllowParents *[]string
	}
	Purge struct {
		Transcripts       *string
		Plan              *string
		Branches          *bool
		ClaudeTranscripts *bool
	}
	Limits struct {
		Backoff    *string
		BackoffMax *string
	}
	Notify struct {
		Desktop   *bool
		Command   *string
		Questions *bool
	}
	Land struct {
		Reviewers    *[]string
		Merge        *string
		DeleteBranch *bool
		CITimeout    *string
		Rounds       *int
		BotComments  *bool
		CIBlocked    *string
		LocalTimeout *string
		// KeepGoing is land.keep_going_billing (v2.14).
		KeepGoing   *bool
		CopilotWait *string
		// RerunFailed, BaseWait and BasePoll are v2.25.
		RerunFailed *int
		BaseWait    *string
		BasePoll    *string
		// MergeByRepo is land.merge_by_repo (v2.27).
		MergeByRepo *[]string
	}
	Check struct {
		Max    *int
		Nice   *int
		Procs  *int
		Memory *string
	}
	Progress struct {
		Story *bool
	}
	Triage struct {
		Mode     *string
		Timeout  *string
		MaxTurns *int
	}
	Tickets struct {
		Repos         *[]string
		Label         *string
		MergeLabel    *string
		Trusted       *[]string
		MaxLines      *int
		Sensitive     *[]string
		PlanModel     *string
		PlanEffort    *string
		MaxRuns       *int
		StartRetries  *int
		JiraProjects  *[]string
		JiraSite      *string
		JiraEmail     *string
		JiraTokenFile *string
		JiraTrusted   *[]string
		JiraDone      *string
	}
	Containers struct {
		Mode  *string
		Max   *int
		Wait  *string
		Idle  *string
		Start *string
	}
	Deploy struct {
		Targets *[]string
		Timeout *string
		Rounds  *int
	}
	Tests struct {
		Timeout     *string
		Tickets     *bool
		MaxFindings *int
	}
	PR struct {
		AutoViewed *[]string
		MaxLines   *int
	}
	Flow struct {
		SharedOK *[]string
	}
	Models struct {
		ByRepo *[]string
	}
}

// fields maps each "section.key" of config.toml to the type it takes and where it goes in f.
func (f *file) fields() map[string]struct {
	kind kind
	set  func(value)
} {
	type field = struct {
		kind kind
		set  func(value)
	}
	str := func(dst **string) field { return field{kString, func(v value) { *dst = &v.s }} }
	num := func(dst **int) field { return field{kInt, func(v value) { *dst = &v.i }} }
	flag := func(dst **bool) field { return field{kBool, func(v value) { *dst = &v.b }} }
	list := func(dst **[]string) field { return field{kStrings, func(v value) { *dst = &v.ss }} }
	number := func(dst **float64) field { return field{kFloat, func(v value) { *dst = &v.f }} }
	return map[string]field{
		"memory.reserve":           str(&f.Memory.Reserve),
		"memory.default_estimate":  str(&f.Memory.DefaultEstimate),
		"memory.max_sessions":      num(&f.Memory.MaxSessions),
		"memory.cap":               flag(&f.Memory.Cap),
		"memory.floor":             str(&f.Memory.Floor),
		"memory.require_cap":       flag(&f.Memory.RequireCap),
		"memory.bare_estimate":     str(&f.Memory.BareEstimate),
		"run.max":                  num(&f.Run.Max),
		"run.timeout":              str(&f.Run.Timeout),
		"run.stall_timeout":        str(&f.Run.StallTimeout),
		"run.idle_timeout":         str(&f.Run.IdleTimeout),
		"run.idle_tool_limit":      str(&f.Run.IdleToolLimit),
		"run.model":                str(&f.Run.Model),
		"run.effort":               str(&f.Run.Effort),
		"run.mcp":                  str(&f.Run.MCP),
		"run.brief_warn":           str(&f.Run.BriefWarn),
		"run.budget":               number(&f.Run.Budget),
		"run.inline_file":          str(&f.Run.InlineFile),
		"run.inline_total":         str(&f.Run.InlineTotal),
		"run.path":                 list(&f.Run.Path),
		"run.turn_budget_margin":   number(&f.Run.TurnBudgetMargin),
		"run.turn_too_big":         num(&f.Run.TurnTooBig),
		"run.cache":                str(&f.Run.Cache),
		"serve.addr":               str(&f.Serve.Addr),
		"serve.refresh_live":       str(&f.Serve.RefreshLive),
		"serve.refresh_idle":       str(&f.Serve.RefreshIdle),
		"retention.read_days":      num(&f.Retention.ReadDays),
		"retention.unread_days":    num(&f.Retention.UnreadDays),
		"retention.plans":          str(&f.Retention.Plans),
		"retention.questions":      str(&f.Retention.Questions),
		"mcp.allow_repos":          list(&f.MCP.AllowRepos),
		"mcp.allow_parents":        list(&f.MCP.AllowParents),
		"purge.transcripts":        str(&f.Purge.Transcripts),
		"purge.plan":               str(&f.Purge.Plan),
		"purge.branches":           flag(&f.Purge.Branches),
		"purge.claude_transcripts": flag(&f.Purge.ClaudeTranscripts),
		"limits.backoff":           str(&f.Limits.Backoff),
		"limits.backoff_max":       str(&f.Limits.BackoffMax),
		"notify.desktop":           flag(&f.Notify.Desktop),
		"notify.command":           str(&f.Notify.Command),
		"notify.questions":         flag(&f.Notify.Questions),
		"land.reviewers":           list(&f.Land.Reviewers),
		"land.merge":               str(&f.Land.Merge),
		"land.delete_branch":       flag(&f.Land.DeleteBranch),
		"land.ci_timeout":          str(&f.Land.CITimeout),
		"land.rounds":              num(&f.Land.Rounds),
		"land.bot_comments":        flag(&f.Land.BotComments),
		"land.ci_blocked":          str(&f.Land.CIBlocked),
		"land.local_timeout":       str(&f.Land.LocalTimeout),
		"land.keep_going_billing":  flag(&f.Land.KeepGoing),
		"land.copilot_wait":        str(&f.Land.CopilotWait),
		"land.rerun_failed":        num(&f.Land.RerunFailed),
		"land.base_wait":           str(&f.Land.BaseWait),
		"land.base_poll":           str(&f.Land.BasePoll),
		"land.merge_by_repo":       list(&f.Land.MergeByRepo),
		"check.max":                num(&f.Check.Max),
		"check.nice":               num(&f.Check.Nice),
		"check.procs":              num(&f.Check.Procs),
		"check.memory":             str(&f.Check.Memory),
		"progress.story":           flag(&f.Progress.Story),
		"triage.mode":              str(&f.Triage.Mode),
		"triage.timeout":           str(&f.Triage.Timeout),
		"triage.max_turns":         num(&f.Triage.MaxTurns),
		"tickets.repos":            list(&f.Tickets.Repos),
		"tickets.label":            str(&f.Tickets.Label),
		"tickets.merge_label":      str(&f.Tickets.MergeLabel),
		"tickets.trusted":          list(&f.Tickets.Trusted),
		"tickets.max_lines":        num(&f.Tickets.MaxLines),
		"tickets.sensitive":        list(&f.Tickets.Sensitive),
		"tickets.plan_model":       str(&f.Tickets.PlanModel),
		"tickets.plan_effort":      str(&f.Tickets.PlanEffort),
		"tickets.max_runs":         num(&f.Tickets.MaxRuns),
		"tickets.start_retries":    num(&f.Tickets.StartRetries),
		"tickets.jira_projects":    list(&f.Tickets.JiraProjects),
		"tickets.jira_site":        str(&f.Tickets.JiraSite),
		"tickets.jira_email":       str(&f.Tickets.JiraEmail),
		"tickets.jira_token_file":  str(&f.Tickets.JiraTokenFile),
		"tickets.jira_trusted":     list(&f.Tickets.JiraTrusted),
		"tickets.jira_done":        str(&f.Tickets.JiraDone),
		"containers.mode":          str(&f.Containers.Mode),
		"containers.max":           num(&f.Containers.Max),
		"containers.wait":          str(&f.Containers.Wait),
		"containers.idle":          str(&f.Containers.Idle),
		"containers.start":         str(&f.Containers.Start),
		"deploy.targets":           list(&f.Deploy.Targets),
		"deploy.timeout":           str(&f.Deploy.Timeout),
		"deploy.rounds":            num(&f.Deploy.Rounds),
		"tests.timeout":            str(&f.Tests.Timeout),
		"tests.tickets":            flag(&f.Tests.Tickets),
		"tests.max_findings":       num(&f.Tests.MaxFindings),
		"pr.auto_viewed":           list(&f.PR.AutoViewed),
		"pr.max_lines":             num(&f.PR.MaxLines),
		"flow.shared_ok":           list(&f.Flow.SharedOK),
		"models.by_repo":           list(&f.Models.ByRepo),
	}
}

// decode reads the TOML text into f. A syntax error stops at its line; unknown keys and values of the wrong
// type are all reported, each with its line.
func decode(text string, f *file) error {
	fields := f.fields()
	sections := map[string]bool{}
	for k := range fields {
		sections[k[:strings.IndexByte(k, '.')]] = true
	}
	entries, err := parseTOML(text, sections)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		key := e.section + "." + e.key
		fd, ok := fields[key]
		if e.section == "" {
			key = e.key
		}
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("line %d: unknown key %s", e.line, key))
		case fd.kind == kFloat && e.val.kind == kInt:
			fd.set(value{kind: kFloat, f: float64(e.val.i)})
		case e.val.kind == kFloat && fd.kind != kFloat:
			errs = append(errs, fmt.Errorf("line %d: a float (%s) is not supported for %s; it takes %s", e.line, e.val.tok, key, fd.kind))
		case fd.kind != e.val.kind:
			errs = append(errs, fmt.Errorf("line %d: %s takes %s, not %s", e.line, key, fd.kind, e.val.kind))
		default:
			fd.set(e.val)
		}
	}
	return errors.Join(errs...)
}

// LoadFile reads the config file at path over the defaults; a missing file (or path "") gives the defaults.
func LoadFile(path string) (Config, error) {
	c := Default()
	if path == "" {
		return c, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := Parse(&c, string(b)); err != nil {
		return c, fmt.Errorf("config %s: %w; fix or remove the file", path, err)
	}
	return c, nil
}

// Parse applies the TOML text over c and checks every value.
func Parse(c *Config, text string) error {
	var f file
	if err := decode(text, &f); err != nil {
		return err
	}
	var errs []error
	size := func(key string, s *string, dst *int64) {
		if s == nil {
			return
		}
		v, err := ParseSize(*s)
		if err == nil && v <= 0 {
			err = fmt.Errorf("must be more than 0")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s = %q: %w", key, *s, err))
			return
		}
		*dst = v
	}
	dur := func(key string, s *string, dst *time.Duration) {
		if s == nil {
			return
		}
		v, err := ParseDuration(*s)
		if err == nil && v <= 0 {
			err = fmt.Errorf("must be more than 0")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s = %q: %w", key, *s, err))
			return
		}
		*dst = v
	}
	atLeast := func(key string, v *int, min int, dst *int) {
		if v == nil {
			return
		}
		if *v < min {
			errs = append(errs, fmt.Errorf("%s = %d: must be at least %d", key, *v, min))
			return
		}
		*dst = *v
	}
	size("memory.reserve", f.Memory.Reserve, &c.Memory.Reserve)
	size("memory.default_estimate", f.Memory.DefaultEstimate, &c.Memory.DefaultEstimate)
	atLeast("memory.max_sessions", f.Memory.MaxSessions, 1, &c.Memory.MaxSessions)
	if f.Memory.Cap != nil {
		c.Memory.Cap = *f.Memory.Cap
	}
	size("memory.floor", f.Memory.Floor, &c.Memory.Floor)
	if f.Memory.RequireCap != nil {
		c.Memory.RequireCap = *f.Memory.RequireCap
	}
	size("memory.bare_estimate", f.Memory.BareEstimate, &c.Memory.BareEstimate)
	atLeast("run.max", f.Run.Max, 1, &c.Run.Max)
	dur("run.timeout", f.Run.Timeout, &c.Run.Timeout)
	dur("run.idle_timeout", f.Run.IdleTimeout, &c.Run.IdleTimeout)
	if f.Run.IdleToolLimit != nil {
		if v, err := ParseDuration(*f.Run.IdleToolLimit); err == nil && (v < MinIdleToolLimit || v > MaxIdleToolLimit) {
			errs = append(errs, fmt.Errorf("run.idle_tool_limit = %q: use a duration from %s to %s", *f.Run.IdleToolLimit,
				FormatDuration(MinIdleToolLimit), FormatDuration(MaxIdleToolLimit)))
		} else {
			dur("run.idle_tool_limit", f.Run.IdleToolLimit, &c.Run.IdleToolLimit)
		}
	}
	// run.stall_timeout, or else one of its aliases of v2.1, each of which gives a warning (v2.5).
	stall := map[string]*string{"run.idle_timeout": f.Run.IdleTimeout, "run.idle_tool_limit": f.Run.IdleToolLimit}
	from := "run.stall_timeout"
	if f.Run.StallTimeout == nil {
		for _, k := range StallAliases {
			if stall[k] != nil {
				f.Run.StallTimeout, from = stall[k], k
				break
			}
		}
	}
	for _, k := range StallAliases {
		if stall[k] != nil {
			c.Warnings = append(c.Warnings, aliasWarning(k, from == k))
		}
	}
	if from == "run.stall_timeout" {
		dur(from, f.Run.StallTimeout, &c.Run.StallTimeout)
	} else if v, err := ParseDuration(*f.Run.StallTimeout); err == nil && v > 0 {
		c.Run.StallTimeout = v // an alias: its own error, if any, is given above under its own name
	}
	if f.Run.Model != nil {
		if strings.TrimSpace(*f.Run.Model) == "" {
			errs = append(errs, fmt.Errorf("run.model is empty: name a model"))
		} else {
			c.Run.Model = *f.Run.Model
		}
	}
	if f.Run.Effort != nil {
		if err := CheckEffort(*f.Run.Effort); err != nil {
			errs = append(errs, fmt.Errorf("run.effort: %w", err))
		} else {
			c.Run.Effort = *f.Run.Effort
		}
	}
	if f.Models.ByRepo != nil {
		m, mErrs := ParseModels(*f.Models.ByRepo)
		c.Models = m
		errs = append(errs, mErrs...)
	}
	oneOf := func(key string, s *string, dst *string, values ...string) {
		if s == nil {
			return
		}
		for _, v := range values {
			if *s == v {
				*dst = v
				return
			}
		}
		errs = append(errs, fmt.Errorf("%s = %q: use %s", key, *s, strings.Join(values, ", ")))
	}
	oneOf("run.mcp", f.Run.MCP, &c.Run.MCP, "none", "inherit")
	if v := f.Run.Cache; v != nil {
		if slices.Contains(CacheTTLs, *v) {
			c.Run.Cache = *v
		} else {
			errs = append(errs, fmt.Errorf(`run.cache = %q: use "5m", "1h", or "" to leave it to claude`, *v))
		}
	}
	size("run.brief_warn", f.Run.BriefWarn, &c.Run.BriefWarn)
	if f.Run.Budget != nil {
		if b := *f.Run.Budget; b < 0 || math.IsNaN(b) || math.IsInf(b, 0) {
			errs = append(errs, fmt.Errorf("run.budget = %v: must be 0 (no cap) or more dollars", b))
		} else {
			c.Run.Budget = b
		}
	}
	sizeOrZero := func(key string, s *string, dst *int64) {
		if s == nil {
			return
		}
		v, err := ParseSize(*s)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s = %q: %w", key, *s, err))
			return
		}
		*dst = v
	}
	sizeOrZero("run.inline_file", f.Run.InlineFile, &c.Run.InlineFile)
	sizeOrZero("run.inline_total", f.Run.InlineTotal, &c.Run.InlineTotal)
	if v := f.Run.TurnBudgetMargin; v != nil {
		if err := CheckTurnBudgetMargin(*v); err != nil {
			errs = append(errs, fmt.Errorf("run.turn_budget_margin = %v: %w", *v, err))
		} else {
			c.Run.TurnBudgetMargin = *v
		}
	}
	if v := f.Run.TurnTooBig; v != nil {
		if *v < MinTurnTooBig || *v > MaxTurnTooBig {
			errs = append(errs, fmt.Errorf("run.turn_too_big = %d: must be from %d to %d", *v, MinTurnTooBig, MaxTurnTooBig))
		} else {
			c.Run.TurnTooBig = *v
		}
	}
	if f.Run.Path != nil {
		c.Run.Path = []string{}
		for _, d := range *f.Run.Path {
			switch d = strings.TrimSpace(d); {
			case d == "":
			case !filepath.IsAbs(d):
				errs = append(errs, fmt.Errorf("run.path: %q is not an absolute folder; write it from /", d))
			default:
				c.Run.Path = append(c.Run.Path, filepath.Clean(d))
			}
		}
	}
	oneOf("purge.transcripts", f.Purge.Transcripts, &c.Purge.Transcripts, "finish", "read", "keep")
	oneOf("purge.plan", f.Purge.Plan, &c.Purge.Plan, "finish", "keep")
	if f.Purge.Branches != nil {
		c.Purge.Branches = *f.Purge.Branches
	}
	if f.Purge.ClaudeTranscripts != nil {
		c.Purge.ClaudeTranscripts = *f.Purge.ClaudeTranscripts
	}
	dur("limits.backoff", f.Limits.Backoff, &c.Limits.Backoff)
	dur("limits.backoff_max", f.Limits.BackoffMax, &c.Limits.BackoffMax)
	if c.Limits.BackoffMax < c.Limits.Backoff {
		errs = append(errs, fmt.Errorf("limits.backoff_max (%s) is below limits.backoff (%s): raise it", c.Limits.BackoffMax, c.Limits.Backoff))
	}
	if f.Serve.Addr != nil {
		if !strings.Contains(*f.Serve.Addr, ":") {
			errs = append(errs, fmt.Errorf("serve.addr = %q: want host:port", *f.Serve.Addr))
		} else {
			c.Serve.Addr = *f.Serve.Addr
		}
	}
	dur("serve.refresh_live", f.Serve.RefreshLive, &c.Serve.RefreshLive)
	dur("serve.refresh_idle", f.Serve.RefreshIdle, &c.Serve.RefreshIdle)
	atLeast("retention.read_days", f.Retention.ReadDays, 0, &c.Retention.ReadDays)
	atLeast("retention.unread_days", f.Retention.UnreadDays, 0, &c.Retention.UnreadDays)
	if s := f.Retention.Plans; s != nil { // 0 is allowed: stored plans are never removed
		if v, err := ParseDuration(*s); err != nil {
			errs = append(errs, fmt.Errorf("retention.plans = %q: %w", *s, err))
		} else {
			c.Retention.Plans = v
		}
	}
	if s := f.Retention.Questions; s != nil {
		if v, err := ParseDuration(*s); err != nil || v <= 0 {
			if err == nil {
				err = errors.New("want a duration above 0, such as 14d")
			}
			errs = append(errs, fmt.Errorf("retention.questions = %q: %w", *s, err))
		} else {
			c.Retention.Questions = v
		}
	}
	if f.MCP.AllowRepos != nil {
		c.MCP.AllowRepos = append([]string{}, (*f.MCP.AllowRepos)...)
	}
	if f.MCP.AllowParents != nil {
		c.MCP.AllowParents = append([]string{}, (*f.MCP.AllowParents)...)
	}
	if f.Notify.Desktop != nil {
		c.Notify.Desktop = *f.Notify.Desktop
	}
	if f.Notify.Command != nil {
		c.Notify.Command = *f.Notify.Command
	}
	if f.Notify.Questions != nil {
		c.Notify.Questions = *f.Notify.Questions
	}
	if f.Progress.Story != nil {
		c.Progress.Story = *f.Progress.Story
	}
	if f.Land.Reviewers != nil {
		c.Land.Reviewers = []string{}
		for _, r := range *f.Land.Reviewers {
			if r = strings.TrimPrefix(strings.TrimSpace(r), "@"); r != "" {
				c.Land.Reviewers = append(c.Land.Reviewers, r)
			}
		}
	}
	oneOf("land.merge", f.Land.Merge, &c.Land.Merge, MergeMethods...)
	if f.Land.MergeByRepo != nil {
		m, mErrs := ParseMergeByRepo(*f.Land.MergeByRepo)
		c.Land.MergeByRepo = m
		errs = append(errs, mErrs...)
	}
	if f.Land.DeleteBranch != nil {
		c.Land.DeleteBranch = *f.Land.DeleteBranch
	}
	dur("land.ci_timeout", f.Land.CITimeout, &c.Land.CITimeout)
	atLeast("land.rounds", f.Land.Rounds, 1, &c.Land.Rounds)
	if f.Land.BotComments != nil {
		c.Land.BotComments = *f.Land.BotComments
	}
	oneOf("land.ci_blocked", f.Land.CIBlocked, &c.Land.CIBlocked, CIBlockedModes...)
	if f.Land.LocalTimeout != nil {
		if v, err := ParseDuration(*f.Land.LocalTimeout); err == nil && (v < MinLocalTimeout || v > MaxLocalTimeout) {
			errs = append(errs, fmt.Errorf("land.local_timeout = %q: use a duration from %s to %s", *f.Land.LocalTimeout,
				FormatDuration(MinLocalTimeout), FormatDuration(MaxLocalTimeout)))
		} else {
			dur("land.local_timeout", f.Land.LocalTimeout, &c.Land.LocalTimeout)
		}
	}
	if f.Land.KeepGoing != nil {
		v := *f.Land.KeepGoing
		c.Land.KeepGoingBilling = &v
	}
	if f.Land.CopilotWait != nil {
		if v, err := ParseDuration(*f.Land.CopilotWait); err != nil || v > MaxCopilotWait {
			errs = append(errs, fmt.Errorf("land.copilot_wait = %q: use a duration from 0 (no wait) to %s", *f.Land.CopilotWait,
				FormatDuration(MaxCopilotWait)))
		} else {
			c.Land.CopilotWait = v
		}
	}
	if f.Land.BaseWait != nil {
		if v, err := ParseDuration(*f.Land.BaseWait); err != nil || v > MaxBaseWait {
			errs = append(errs, fmt.Errorf("land.base_wait = %q: use a duration from 0 (no wait) to %s", *f.Land.BaseWait,
				FormatDuration(MaxBaseWait)))
		} else {
			c.Land.BaseWait = v
		}
	}
	if f.Land.BasePoll != nil {
		if v, err := ParseDuration(*f.Land.BasePoll); err != nil || v < MinBasePoll || v > MaxBasePoll {
			errs = append(errs, fmt.Errorf("land.base_poll = %q: use a duration from %s to %s", *f.Land.BasePoll,
				FormatDuration(MinBasePoll), FormatDuration(MaxBasePoll)))
		} else {
			c.Land.BasePoll = v
		}
	}
	between := func(key string, v *int, min, max int, dst *int) {
		if v == nil {
			return
		}
		if *v < min || *v > max {
			errs = append(errs, fmt.Errorf("%s = %d: must be from %d to %d", key, *v, min, max))
			return
		}
		*dst = *v
	}
	between("check.max", f.Check.Max, 1, 16, &c.Check.Max)
	oneOf("containers.mode", f.Containers.Mode, &c.Containers.Mode, ContainerModes...)
	between("containers.max", f.Containers.Max, 0, MaxContainers, &c.Containers.Max)
	durBetween := func(key string, s *string, min, max time.Duration, dst *time.Duration) {
		if s == nil {
			return
		}
		v, err := ParseDuration(*s)
		if err != nil || v < min || v > max {
			errs = append(errs, fmt.Errorf("%s = %q: use a duration from %s to %s", key, *s, FormatDuration(min), FormatDuration(max)))
			return
		}
		*dst = v
	}
	durBetween("containers.wait", f.Containers.Wait, MinContainersWait, MaxContainersWait, &c.Containers.Wait)
	durBetween("containers.idle", f.Containers.Idle, MinContainersIdle, MaxContainersIdle, &c.Containers.Idle)
	durBetween("containers.start", f.Containers.Start, MinContainersStart, MaxContainersStart, &c.Containers.Start)
	between("land.rerun_failed", f.Land.RerunFailed, 0, MaxRerunFailed, &c.Land.RerunFailed)
	between("check.nice", f.Check.Nice, 0, 19, &c.Check.Nice)
	between("check.procs", f.Check.Procs, 0, 64, &c.Check.Procs)
	if s := f.Check.Memory; s != nil {
		if v, err := ParseCheckMemory(*s); err != nil {
			errs = append(errs, fmt.Errorf("check.memory = %q: %w", *s, err))
		} else {
			c.Check.Memory = v
		}
	}
	oneOf("triage.mode", f.Triage.Mode, &c.Triage.Mode, TriageModes...)
	dur("triage.timeout", f.Triage.Timeout, &c.Triage.Timeout)
	between("triage.max_turns", f.Triage.MaxTurns, MinTriageTurns, MaxTriageTurns, &c.Triage.MaxTurns)
	errs = append(errs, parseTickets(c, &f)...)
	errs = append(errs, parseDeploy(c, &f)...)
	errs = append(errs, parseTests(c, &f)...)
	errs = append(errs, parsePR(c, &f)...)
	if g, bad := parseGlobs("flow.shared_ok", f.Flow.SharedOK); g != nil {
		c.Flow.SharedOK = g
		errs = append(errs, bad...)
	}
	return errors.Join(errs...)
}

// parseGlobs reads a list of globs set in the file (nil when it is not): blank ones left out, the ones that
// cannot be used refused. An empty list stays empty, not nil.
func parseGlobs(key string, list *[]string) ([]string, []error) {
	if list == nil {
		return nil, nil
	}
	out, errs := []string{}, []error(nil)
	for _, x := range *list {
		if x = strings.TrimSpace(x); x == "" {
			continue
		}
		if why := prsize.BadGlob(x); why != "" {
			errs = append(errs, fmt.Errorf("%s: %q cannot be used: %s", key, x, why))
			continue
		}
		out = append(out, x)
	}
	return out, errs
}

// parsePR applies the [pr] table over c.PR and checks it (v2.22). An empty pr.auto_viewed turns marking off.
func parsePR(c *Config, f *file) []error {
	var errs []error
	if g := f.PR.AutoViewed; g != nil {
		c.PR.AutoViewed = []string{}
		for _, x := range *g {
			if x = strings.TrimSpace(x); x == "" {
				continue
			}
			if why := prsize.BadGlob(x); why != "" {
				errs = append(errs, fmt.Errorf("pr.auto_viewed: %q cannot be used: %s", x, why))
				continue
			}
			c.PR.AutoViewed = append(c.PR.AutoViewed, x)
		}
	}
	if v := f.PR.MaxLines; v != nil {
		if *v < 0 || *v > MaxPRLines {
			errs = append(errs, fmt.Errorf("pr.max_lines = %d: must be from 0 (no limit) to %d", *v, MaxPRLines))
		} else {
			c.PR.MaxLines = *v
		}
	}
	return errs
}

// parseTests applies the [tests] table over c.Tests and checks it (v2.23 T2, T3).
func parseTests(c *Config, f *file) []error {
	var errs []error
	t := f.Tests
	if s := t.Timeout; s != nil {
		v, err := ParseDuration(*s)
		if err == nil && (v < time.Minute || v > MaxTimeout) {
			err = fmt.Errorf("must be from 1m to %s", MaxTimeout)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("tests.timeout = %q: %w", *s, err))
		} else {
			c.Tests.Timeout = v
		}
	}
	if v := t.Tickets; v != nil {
		c.Tests.Tickets = *v
	}
	if v := t.MaxFindings; v != nil {
		if *v < 0 || *v > MaxTestFindings {
			errs = append(errs, fmt.Errorf("tests.max_findings = %d: must be from 0 (file none) to %d", *v, MaxTestFindings))
		} else {
			c.Tests.MaxFindings = *v
		}
	}
	return errs
}

// parseDeploy applies the [deploy] table over c.Deploy and checks it (v2.18 D1); c.MCP is already read. A
// repository of deploy.targets must also be in mcp.allow_repos.
func parseDeploy(c *Config, f *file) []error {
	var errs []error
	d := f.Deploy
	if d.Targets != nil {
		c.Deploy.Targets = map[string]Target{}
		allowed := map[string]bool{}
		for _, r := range c.MCP.AllowRepos {
			allowed[filepath.Clean(strings.TrimSpace(r))] = true
		}
		for _, e := range *d.Targets {
			if strings.TrimSpace(e) == "" {
				continue
			}
			repo, t, err := ParseDeployTarget(e)
			_, twice := c.Deploy.Targets[repo]
			switch {
			case err != nil:
				errs = append(errs, fmt.Errorf("deploy.targets: %w", err))
			case twice:
				errs = append(errs, fmt.Errorf("deploy.targets: %q lists %s a second time; give each repository one workflow", e, repo))
			case !allowed[repo]:
				errs = append(errs, fmt.Errorf("deploy.targets: %s is not in mcp.allow_repos; run wavego allow %s, or take it out of deploy.targets", repo, repo))
			default:
				c.Deploy.Targets[repo] = t
			}
		}
	}
	if s := d.Timeout; s != nil {
		v, err := ParseDuration(*s)
		if err == nil && v <= 0 {
			err = fmt.Errorf("must be more than 0")
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("deploy.timeout = %q: %w", *s, err))
		} else {
			c.Deploy.Timeout = v
		}
	}
	if v := d.Rounds; v != nil {
		if *v < 0 || *v > MaxDeployRounds {
			errs = append(errs, fmt.Errorf("deploy.rounds = %d: must be from 0 to %d", *v, MaxDeployRounds))
		} else {
			c.Deploy.Rounds = *v
		}
	}
	return errs
}

// ParseDeployTarget reads one entry of deploy.targets, `<absolute repository path>=<workflow file>` with an
// optional `@<environment>` (default staging); the workflow file is a file name under .github/workflows
// ending .yml or .yaml. The error names the entry.
func ParseDeployTarget(entry string) (repo string, t Target, err error) {
	const like = "write it like /home/user/src/app=deploy-staging.yml"
	e := strings.TrimSpace(entry)
	i := strings.LastIndex(e, "=")
	if i < 0 {
		return "", Target{}, fmt.Errorf("%q: no =; %s", entry, like)
	}
	repo, wf := strings.TrimSpace(e[:i]), strings.TrimSpace(e[i+1:])
	if !filepath.IsAbs(repo) {
		return "", Target{}, fmt.Errorf("%q: the repository is not an absolute path; %s", entry, like)
	}
	t.Environment = DefaultEnvironment
	if j := strings.LastIndex(wf, "@"); j >= 0 {
		env := strings.TrimSpace(wf[j+1:])
		if !isEnvironment(env) {
			return "", Target{}, fmt.Errorf("%q: %q is not an environment name; write it like deploy-staging.yml@staging, or leave out the @", entry, env)
		}
		wf, t.Environment = strings.TrimSpace(wf[:j]), env
	}
	base := strings.TrimSuffix(strings.TrimSuffix(wf, ".yml"), ".yaml")
	if base == wf || base == "" || strings.ContainsAny(wf, "/\\ ") {
		return "", Target{}, fmt.Errorf("%q: %q is not a workflow file name ending .yml or .yaml; %s", entry, wf, like)
	}
	t.Workflow = wf
	return filepath.Clean(repo), t, nil
}

// isEnvironment tells a GitHub environment name as deploy.targets takes it: letters, digits, '-', '_' and '.'.
func isEnvironment(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// parseTickets applies the [tickets] table over c.Tickets and checks it; c.MCP is already read. A repository
// of tickets.repos must also be in mcp.allow_repos.
func parseTickets(c *Config, f *file) []error {
	var errs []error
	t := f.Tickets
	if t.Repos != nil {
		c.Tickets.Repos = []string{}
		for _, r := range *t.Repos {
			switch r = strings.TrimSpace(r); {
			case r == "":
			case !filepath.IsAbs(r):
				errs = append(errs, fmt.Errorf("tickets.repos: %q is not an absolute path; write it from /", r))
			default:
				c.Tickets.Repos = append(c.Tickets.Repos, filepath.Clean(r))
			}
		}
	}
	allowed := map[string]bool{}
	for _, r := range c.MCP.AllowRepos {
		allowed[filepath.Clean(strings.TrimSpace(r))] = true
	}
	for _, r := range c.Tickets.Repos {
		if !allowed[r] {
			errs = append(errs, fmt.Errorf("tickets.repos: %s is not in mcp.allow_repos; run wavego allow %s, or take it out of tickets.repos", r, r))
		}
	}
	label := func(key string, s *string, dst *string) {
		if s == nil {
			return
		}
		if v := strings.TrimSpace(*s); v == "" {
			errs = append(errs, fmt.Errorf("%s is empty: name a label", key))
		} else {
			*dst = v
		}
	}
	label("tickets.label", t.Label, &c.Tickets.Label)
	label("tickets.merge_label", t.MergeLabel, &c.Tickets.MergeLabel)
	if c.Tickets.Label == c.Tickets.MergeLabel {
		errs = append(errs, fmt.Errorf("tickets.label and tickets.merge_label are both %q: give them different names", c.Tickets.Label))
	}
	if t.Trusted != nil {
		c.Tickets.Trusted = []string{}
		for _, l := range *t.Trusted {
			if l = strings.TrimPrefix(strings.TrimSpace(l), "@"); l != "" {
				c.Tickets.Trusted = append(c.Tickets.Trusted, l)
			}
		}
	}
	if t.Sensitive != nil {
		c.Tickets.Sensitive = []string{}
		for _, g := range *t.Sensitive {
			if g = strings.TrimSpace(g); g != "" {
				c.Tickets.Sensitive = append(c.Tickets.Sensitive, g)
			}
		}
	}
	atLeastOne := func(key string, v *int, dst *int) {
		if v == nil {
			return
		}
		if *v < 1 {
			errs = append(errs, fmt.Errorf("%s = %d: must be at least 1", key, *v))
			return
		}
		*dst = *v
	}
	atLeastOne("tickets.max_lines", t.MaxLines, &c.Tickets.MaxLines)
	atLeastOne("tickets.max_runs", t.MaxRuns, &c.Tickets.MaxRuns)
	if v := t.StartRetries; v != nil {
		if *v < 0 {
			errs = append(errs, fmt.Errorf("tickets.start_retries = %d: must be 0 or more", *v))
		} else {
			c.Tickets.StartRetries = *v
		}
	}
	if t.PlanModel != nil {
		if strings.TrimSpace(*t.PlanModel) == "" {
			errs = append(errs, fmt.Errorf("tickets.plan_model is empty: name a model, or remove the key to use the run's"))
		} else {
			c.Tickets.PlanModel = *t.PlanModel
		}
	}
	if t.PlanEffort != nil {
		if err := CheckEffort(*t.PlanEffort); err != nil {
			errs = append(errs, fmt.Errorf("tickets.plan_effort: %w", err))
		} else {
			c.Tickets.PlanEffort = *t.PlanEffort
		}
	}
	return append(errs, parseJira(c, f)...)
}

// parseJira applies the Jira keys of [tickets] (v2.15 J1); c.Tickets.Repos is already read. A repository of
// tickets.jira_projects must also be in tickets.repos, and listing one needs the site and the e-mail.
func parseJira(c *Config, f *file) []error {
	var errs []error
	t := f.Tickets
	if t.JiraProjects != nil {
		c.Tickets.JiraProjects = map[string]string{}
		inRepos := map[string]bool{}
		for _, r := range c.Tickets.Repos {
			inRepos[r] = true
		}
		for _, e := range *t.JiraProjects {
			e = strings.TrimSpace(e)
			if e == "" {
				continue
			}
			repo, key, err := ParseJiraProject(e)
			switch {
			case err != nil:
				errs = append(errs, fmt.Errorf("tickets.jira_projects: %w", err))
			case c.Tickets.JiraProjects[repo] != "":
				errs = append(errs, fmt.Errorf("tickets.jira_projects: %q lists %s a second time; give each repository one project", e, repo))
			case !inRepos[repo]:
				errs = append(errs, fmt.Errorf("tickets.jira_projects: %q names %s, which is not in tickets.repos; add it there, or take the entry out", e, repo))
			default:
				c.Tickets.JiraProjects[repo] = key
			}
		}
	}
	if t.JiraSite != nil {
		if v, err := ParseJiraSite(*t.JiraSite); err != nil {
			errs = append(errs, fmt.Errorf("tickets.jira_site: %w", err))
		} else {
			c.Tickets.JiraSite = v
		}
	}
	if t.JiraEmail != nil {
		if v := strings.TrimSpace(*t.JiraEmail); !strings.Contains(v, "@") {
			errs = append(errs, fmt.Errorf("tickets.jira_email = %q: write the e-mail of the Jira account, like name@example.com", *t.JiraEmail))
		} else {
			c.Tickets.JiraEmail = v
		}
	}
	if t.JiraTokenFile != nil {
		v := strings.TrimSpace(*t.JiraTokenFile)
		if rest, ok := strings.CutPrefix(v, "~/"); ok {
			if home, err := os.UserHomeDir(); err == nil {
				v = filepath.Join(home, rest)
			}
		}
		if !filepath.IsAbs(v) {
			errs = append(errs, fmt.Errorf("tickets.jira_token_file = %q: write an absolute path, or one from ~/", *t.JiraTokenFile))
		} else {
			c.Tickets.JiraTokenFile = filepath.Clean(v)
		}
	}
	if t.JiraTrusted != nil {
		c.Tickets.JiraTrusted = []string{}
		for _, id := range *t.JiraTrusted {
			if id = strings.TrimSpace(id); id != "" {
				c.Tickets.JiraTrusted = append(c.Tickets.JiraTrusted, id)
			}
		}
	}
	if t.JiraDone != nil {
		c.Tickets.JiraDone = strings.TrimSpace(*t.JiraDone)
		if strings.EqualFold(c.Tickets.JiraDone, JiraDoneOff) {
			c.Tickets.JiraDone = JiraDoneOff
		}
	}
	if len(c.Tickets.JiraProjects) > 0 {
		if c.Tickets.JiraSite == "" {
			errs = append(errs, fmt.Errorf("tickets.jira_projects is set but tickets.jira_site is not: write it like https://example.atlassian.net"))
		}
		if c.Tickets.JiraEmail == "" {
			errs = append(errs, fmt.Errorf("tickets.jira_projects is set but tickets.jira_email is not: write the e-mail of the Jira account"))
		}
	}
	return errs
}

// ParseMergeByRepo reads the entries of land.merge_by_repo (v2.27 SPEC M1), blank ones left out. Each error
// names its entry: not `<path>=<method>`, a path that is not absolute, an unknown method, a repository listed
// twice. Paths are cleaned.
func ParseMergeByRepo(entries []string) (map[string]string, []error) {
	out := map[string]string{}
	var errs []error
	for _, e := range entries {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		repo, method, err := ParseMergeEntry(e)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("land.merge_by_repo: %w", err))
		case out[repo] != "":
			errs = append(errs, fmt.Errorf("land.merge_by_repo: %q lists %s a second time; give each repository one method", e, repo))
		default:
			out[repo] = method
		}
	}
	return out, errs
}

// ParseMergeEntry reads one entry of land.merge_by_repo, `<absolute repository path>=<method>`, the method
// one of MergeMethods. The error names the entry.
func ParseMergeEntry(entry string) (repo, method string, err error) {
	e := strings.TrimSpace(entry)
	i := strings.LastIndex(e, "=")
	if i < 0 {
		return "", "", fmt.Errorf("%q: write it like /home/user/src/app=merge", entry)
	}
	repo, method = strings.TrimSpace(e[:i]), strings.TrimSpace(e[i+1:])
	if !filepath.IsAbs(repo) {
		return "", "", fmt.Errorf("%q: the repository is not an absolute path; write it like /home/user/src/app=merge", entry)
	}
	ok := false
	for _, m := range MergeMethods {
		ok = ok || m == method
	}
	if !ok {
		return "", "", fmt.Errorf("%q: %q is not a merge method; use one of %s", entry, method, strings.Join(MergeMethods, ", "))
	}
	return filepath.Clean(repo), method, nil
}

// ParseJiraProject reads one entry of tickets.jira_projects, `<absolute repository path>=<project key>`; the
// key is upper case: a letter, then letters, digits or underscores. The error names the entry.
func ParseJiraProject(entry string) (repo, key string, err error) {
	e := strings.TrimSpace(entry)
	i := strings.LastIndex(e, "=")
	if i < 0 {
		return "", "", fmt.Errorf("%q: write it like /home/user/src/app=APP", entry)
	}
	repo, key = strings.TrimSpace(e[:i]), strings.TrimSpace(e[i+1:])
	if !filepath.IsAbs(repo) {
		return "", "", fmt.Errorf("%q: the repository is not an absolute path; write it like /home/user/src/app=APP", entry)
	}
	if !isJiraKey(key) {
		return "", "", fmt.Errorf("%q: %q is not a Jira project key; write it in upper case, like APP", entry, key)
	}
	return filepath.Clean(repo), key, nil
}

func isJiraKey(k string) bool {
	if k == "" || k[0] < 'A' || k[0] > 'Z' {
		return false
	}
	for i := 1; i < len(k); i++ {
		if c := k[i]; !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// ParseJiraSite reads tickets.jira_site: an https URL of a Jira Cloud site (a host under .atlassian.net) with
// no path, query or credentials, returned without a trailing slash; any https or http host only for 127.0.0.1
// and localhost, as tests use. The API token goes to this host, so no other host is taken.
func ParseJiraSite(s string) (string, error) {
	v := strings.TrimRight(strings.TrimSpace(s), "/")
	u, err := url.Parse(v)
	bad := fmt.Errorf("%q: write it like https://example.atlassian.net", s)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", bad
	}
	h := strings.ToLower(u.Hostname())
	loopback := h == "127.0.0.1" || h == "localhost"
	switch {
	case u.Scheme == "https" && (loopback || strings.HasSuffix(h, ".atlassian.net") && h != ".atlassian.net"):
	case u.Scheme == "http" && loopback:
	default:
		return "", bad
	}
	return v, nil
}

// aliasWarning is the warning of a key of v2.1 read as run.stall_timeout; used says whether its value was
// taken, which it is not when run.stall_timeout or an earlier alias is set too.
func aliasWarning(key string, used bool) string {
	if used {
		return key + " is an old name: its value is read as run.stall_timeout, the time a session may make no " +
			"progress; rename it to stall_timeout under [run] in config.toml"
	}
	return key + " is an old name of run.stall_timeout and is ignored, as stall_timeout or another old name " +
		"is set too; remove it from config.toml"
}

// CheckEffort returns an error unless e is one of Efforts.
func CheckEffort(e string) error {
	for _, x := range Efforts {
		if e == x {
			return nil
		}
	}
	return fmt.Errorf("%q is not an effort; use one of %s", e, strings.Join(Efforts, ", "))
}

// ParseSize reads a size such as "6G", "512M", "1.5GiB", "4096" (bytes). Units are binary: K, M, G, T.
func ParseSize(s string) (int64, error) {
	t := strings.TrimSpace(s)
	if t == "" {
		return 0, fmt.Errorf("empty size; write it like 6G or 512M")
	}
	u := strings.ToUpper(t)
	u = strings.TrimSuffix(u, "B")
	u = strings.TrimSuffix(u, "I")
	mult := int64(1)
	if n := len(u); n > 0 {
		switch u[n-1] {
		case 'K':
			mult = 1 << 10
		case 'M':
			mult = 1 << 20
		case 'G':
			mult = 1 << 30
		case 'T':
			mult = 1 << 40
		}
		if mult > 1 {
			u = u[:n-1]
		}
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(u), 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("bad size %q; write it like 6G or 512M", s)
	}
	v := f * float64(mult)
	if v > math.MaxInt64/2 {
		return 0, fmt.Errorf("size %q is too large", s)
	}
	return int64(v), nil
}

// ParseCheckMemory reads the memory cap of a check: a size such as "4G" or "512M", or "0" or "off" for no
// cap, which gives 0.
func ParseCheckMemory(s string) (int64, error) {
	if strings.EqualFold(strings.TrimSpace(s), "off") {
		return 0, nil
	}
	v, err := ParseSize(s)
	if err != nil {
		return 0, fmt.Errorf("%w, or 0 or off for no cap", err)
	}
	return v, nil
}

// FormatCheckMemory writes a check's memory cap the way ParseCheckMemory reads it: "off" for 0.
func FormatCheckMemory(n int64) string {
	if n <= 0 {
		return "off"
	}
	return FormatSize(n)
}

// FormatSize writes bytes the way ParseSize reads them, rounded to one decimal: "6G", "1.5G", "512M".
func FormatSize(n int64) string {
	for _, u := range []struct {
		s string
		v int64
	}{{"T", 1 << 40}, {"G", 1 << 30}, {"M", 1 << 20}, {"K", 1 << 10}} {
		if n >= u.v {
			return strings.TrimSuffix(strconv.FormatFloat(float64(n)/float64(u.v), 'f', 1, 64), ".0") + u.s
		}
	}
	return strconv.FormatInt(n, 10)
}

// ParseDuration reads a duration such as "90m", "2h", "1h30m" or "1d" (24 hours).
func ParseDuration(s string) (time.Duration, error) {
	t := strings.TrimSpace(s)
	if d, ok := strings.CutSuffix(t, "d"); ok {
		n, err := strconv.ParseFloat(d, 64)
		if err == nil && n >= 0 {
			return time.Duration(n * float64(24*time.Hour)), nil
		}
	}
	v, err := time.ParseDuration(t)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("bad duration %q; write it like 90m, 2h or 1h30m", s)
	}
	return v, nil
}
