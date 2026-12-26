package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/prsize"
)

// Setting is one value of the config file as the Settings page shows it.
type Setting struct {
	Key      string   `json:"key"`
	Group    string   `json:"group"`
	Meaning  string   `json:"meaning"`
	Kind     string   `json:"kind"`              // "int" | "number" | "size" | "duration" | "bool" | "money" | "choice" | "lines" | "text"; read only also "list"
	Choices  []string `json:"choices,omitempty"` // an empty one: the setting can be left unset
	Min      string   `json:"min,omitempty"`
	Max      string   `json:"max,omitempty"`
	Default  string   `json:"default"`
	Value    string   `json:"value"`
	Editable bool     `json:"editable"`
	How      string   `json:"how,omitempty"` // for a read-only setting: the command or file that changes it
}

// The groups of the Settings page, in SPEC §6 order.
const (
	GroupSessions = "Sessions and memory"
	GroupModels   = "Models"
	GroupTimeouts = "Timeouts"
	GroupBudget   = "Budget"
	GroupNotify   = "Notifications"
	GroupPage     = "The page"
	GroupLand     = "Pull requests"
	GroupChecks   = "Checks"
	GroupFlows    = "Flows"
	GroupReadOnly = "Changed elsewhere"
)

// Groups are the group names in the order the page shows them.
var Groups = []string{GroupSessions, GroupModels, GroupTimeouts, GroupBudget, GroupNotify, GroupPage, GroupLand, GroupChecks, GroupFlows, GroupReadOnly}

// Bounds of the changeable settings (SPEC §6).
const (
	minSize     = 256 << 20
	minDuration = time.Second
	maxDuration = 24 * time.Hour
	maxBudget   = 10000.0
)

// settingDef describes one key: how the page shows it and how its value is read from a Config.
type settingDef struct {
	key, group, kind, meaning string
	choices                   []string
	orZero                    bool   // for a number: 0 is allowed below min
	min, max                  string // for int, number, money, and a size or duration with its own bounds; other sizes and durations use the bounds above
	how                       string // set for a read-only key
	get                       func(Config) string
}

func fileHow(key string) string {
	sec, k, _ := strings.Cut(key, ".")
	return "Set " + k + " under [" + sec + "] in the config file, config.toml."
}

func sizeOf(f func(Config) int64) func(Config) string {
	return func(c Config) string { return FormatSize(f(c)) }
}

func durOf(f func(Config) time.Duration) func(Config) string {
	return func(c Config) string { return FormatDuration(f(c)) }
}

func intOf(f func(Config) int) func(Config) string {
	return func(c Config) string { return strconv.Itoa(f(c)) }
}

func boolOf(f func(Config) bool) func(Config) string {
	return func(c Config) string { return strconv.FormatBool(f(c)) }
}

func strOf(f func(Config) string) func(Config) string { return f }

// linesOf writes a list one entry per line, the value of a "lines" setting (a text area on the page).
func linesOf(f func(Config) []string) func(Config) string {
	return func(c Config) string { return strings.Join(f(c), "\n") }
}

// Lines reads the value of a "lines" setting: one entry per line, blank lines left out.
func Lines(v string) []string {
	out := []string{}
	for _, l := range strings.Split(v, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func listOf(f func(Config) []string) func(Config) string {
	return func(c Config) string { return strings.Join(f(c), ", ") }
}

// defs lists every key of the config file, the changeable ones in their groups first, then the read-only ones.
var defs = []settingDef{
	{key: "memory.max_sessions", group: GroupSessions, kind: "int", min: "1", max: strconv.Itoa(MaxSessions),
		meaning: "Sessions of every run on this machine at once.", get: intOf(func(c Config) int { return c.Memory.MaxSessions })},
	{key: "run.max", group: GroupSessions, kind: "int", min: "1", max: strconv.Itoa(MaxSessions),
		meaning: "Sessions of one run at once, when the run is started without --max.", get: intOf(func(c Config) int { return c.Run.Max })},
	{key: "memory.reserve", group: GroupSessions, kind: "size",
		meaning: "Memory kept free for the rest of the machine.", get: sizeOf(func(c Config) int64 { return c.Memory.Reserve })},
	{key: "memory.default_estimate", group: GroupSessions, kind: "size",
		meaning: "Memory a session is expected to use before anything is learned about it.", get: sizeOf(func(c Config) int64 { return c.Memory.DefaultEstimate })},
	{key: "memory.bare_estimate", group: GroupSessions, kind: "size",
		meaning: "The same for a session counted without containers.", get: sizeOf(func(c Config) int64 { return c.Memory.BareEstimate })},
	{key: "memory.floor", group: GroupSessions, kind: "size",
		meaning: "Below this much available memory a running session is stopped.", get: sizeOf(func(c Config) int64 { return c.Memory.Floor })},
	{key: "run.inline_file", group: GroupSessions, kind: "size", min: "0", max: "1M",
		meaning: "Bytes of one file a package reads that go into its brief; 0 puts no file in the brief.", get: sizeOf(func(c Config) int64 { return c.Run.InlineFile })},
	{key: "run.inline_total", group: GroupSessions, kind: "size", min: "0", max: "4M",
		meaning: "Bytes of all the files a package reads that go into its brief together.", get: sizeOf(func(c Config) int64 { return c.Run.InlineTotal })},
	{key: "run.cache", group: GroupSessions, kind: "choice", choices: CacheTTLs,
		meaning: "How long the prompt cache of a session lives; 5m, as sessions work without long pauses and an hour's cache costs more to write; empty: the claude command decides.",
		get:     strOf(func(c Config) string { return c.Run.Cache })},
	{key: "memory.require_cap", group: GroupSessions, kind: "bool",
		meaning: "Refuse to start a session whose memory cannot be capped.", get: boolOf(func(c Config) bool { return c.Memory.RequireCap })},
	{key: "triage.mode", group: GroupSessions, kind: "choice", choices: TriageModes,
		meaning: "Whether a run that ends stopped or interrupted gets one read-only session that says why and what to do next.",
		get:     strOf(func(c Config) string { return c.Triage.Mode })},
	{key: "triage.timeout", group: GroupSessions, kind: "duration",
		meaning: "Longest time that triage session may take.", get: durOf(func(c Config) time.Duration { return c.Triage.Timeout })},
	{key: "progress.story", group: GroupSessions, kind: "bool",
		meaning: "Have one read-only session write the short story of a progress report; off: the report has its numbers and charts only.",
		get:     boolOf(func(c Config) bool { return c.Progress.Story })},
	{key: "run.model", group: GroupModels, kind: "text",
		meaning: "The model of a session where neither its plan nor its project names one; empty: the claude command decides.",
		get:     strOf(func(c Config) string { return c.Run.Model })},
	{key: "run.effort", group: GroupModels, kind: "choice", choices: append([]string{""}, Efforts...),
		meaning: "The effort of a session where neither its plan nor its project names one; empty: the claude command decides.",
		get:     strOf(func(c Config) string { return c.Run.Effort })},
	{key: "models.by_repo", group: GroupModels, kind: "lines",
		meaning: "The model and effort of a repository's sessions, one <absolute repository path>:<use>=<model>/<effort> per line, =<model> or =/<effort> for one of them alone, the use package, integration, fix, test, plan or all; a plan that names a model wins.",
		get:     linesOf(func(c Config) []string { return c.Models.List() })},
	{key: "run.timeout", group: GroupTimeouts, kind: "duration", min: FormatDuration(MinTimeout), max: FormatDuration(MaxTimeout),
		meaning: "Longest time a session may take in all, however it progresses.", get: durOf(func(c Config) time.Duration { return c.Run.Timeout })},
	{key: "run.stall_timeout", group: GroupTimeouts, kind: "duration", min: FormatDuration(MinStallTimeout), max: FormatDuration(MaxStallTimeout),
		meaning: "Longest time a session may go without output, CPU use or a file change before it is stopped.",
		get:     durOf(func(c Config) time.Duration { return c.Run.StallTimeout })},
	{key: "run.budget", group: GroupBudget, kind: "money", min: "0", max: strconv.FormatFloat(maxBudget, 'f', -1, 64),
		meaning: "Dollars a run may spend before it stops starting packages; 0 means no cap.", get: func(c Config) string { return FormatMoney(c.Run.Budget) }},
	{key: "run.turn_budget_margin", group: GroupBudget, kind: "number", orZero: true,
		min: FormatMoney(MinTurnBudgetMargin), max: FormatMoney(MaxTurnBudgetMargin),
		meaning: "How far past its turn budget a package may go before wavego asks it to wrap up, as a factor of the budget; 0 never asks.",
		get:     func(c Config) string { return FormatMoney(c.Run.TurnBudgetMargin) }},
	{key: "run.turn_too_big", group: GroupBudget, kind: "int", min: strconv.Itoa(MinTurnTooBig), max: strconv.Itoa(MaxTurnTooBig),
		meaning: "Estimated turns above which a plan check says a package should be split.", get: intOf(func(c Config) int { return c.Run.TurnTooBig })},
	{key: "notify.desktop", group: GroupNotify, kind: "bool",
		meaning: "Show a desktop notification when a run ends or needs you.", get: boolOf(func(c Config) bool { return c.Notify.Desktop })},
	{key: "notify.questions", group: GroupNotify, kind: "bool",
		meaning: "Notify you when a package or a ticket asks you a question.", get: boolOf(func(c Config) bool { return c.Notify.Questions })},
	{key: "serve.refresh_live", group: GroupPage, kind: "duration",
		meaning: "How often the page refreshes while something runs.", get: durOf(func(c Config) time.Duration { return c.Serve.RefreshLive })},
	{key: "serve.refresh_idle", group: GroupPage, kind: "duration",
		meaning: "How often the page refreshes when nothing runs.", get: durOf(func(c Config) time.Duration { return c.Serve.RefreshIdle })},
	{key: "land.merge", group: GroupLand, kind: "choice", choices: MergeMethods,
		meaning: "How wavego land merges a pull request.", get: strOf(func(c Config) string { return c.Land.Merge })},
	{key: "land.merge_by_repo", group: GroupLand, kind: "lines",
		meaning: "Repositories that merge another way than land.merge, one <absolute repository path>=<method> per line, the method squash, merge or rebase; empty: every repository uses land.merge.",
		get:     linesOf(func(c Config) []string { return mergeByRepoList(c.Land.MergeByRepo) })},
	{key: "land.rounds", group: GroupLand, kind: "int", min: "1", max: "10",
		meaning: "Fix rounds per pull request in one land.", get: intOf(func(c Config) int { return c.Land.Rounds })},
	{key: "land.ci_timeout", group: GroupLand, kind: "duration",
		meaning: "How long land waits for pending checks.", get: durOf(func(c Config) time.Duration { return c.Land.CITimeout })},
	{key: "land.keep_going_billing", group: GroupLand, kind: "bool",
		meaning: "Keep going when GitHub billing is down: run the checks on this machine when CI cannot start, and do not wait for a Copilot blocked by billing; off leaves such pull requests to you.",
		get:     boolOf(func(c Config) bool { return c.Land.KeepGoing() })},
	{key: "land.copilot_wait", group: GroupLand, kind: "duration", min: "0s", max: "2h",
		meaning: "How long a land waits for Copilot's review of a pull request that requested it; 0 does not wait.",
		get:     durOf(func(c Config) time.Duration { return c.Land.CopilotWait })},
	{key: "land.rerun_failed", group: GroupLand, kind: "int", min: "0", max: strconv.Itoa(MaxRerunFailed),
		meaning: "How often a land re-runs the failed jobs of a pull request's head commit before a fix session; 0 does not re-run.",
		get:     intOf(func(c Config) int { return c.Land.RerunFailed })},
	{key: "land.base_wait", group: GroupLand, kind: "duration", min: "0s", max: "24h",
		meaning: "How long a land waits for a failing check of the base branch to pass before it leaves the pull request; 0 does not wait.",
		get:     durOf(func(c Config) time.Duration { return c.Land.BaseWait })},
	{key: "land.base_poll", group: GroupLand, kind: "duration", min: "1m", max: "1h",
		meaning: "How often a land reads the base branch's checks while it waits for them to pass.",
		get:     durOf(func(c Config) time.Duration { return c.Land.BasePoll })},
	{key: "land.local_timeout", group: GroupLand, kind: "duration", min: "1m", max: "4h",
		meaning: "Longest time one local check command of a land may take.", get: durOf(func(c Config) time.Duration { return c.Land.LocalTimeout })},
	{key: "land.delete_branch", group: GroupLand, kind: "bool",
		meaning: "Delete the branch of a pull request after it is merged.", get: boolOf(func(c Config) bool { return c.Land.DeleteBranch })},
	{key: "pr.auto_viewed", group: GroupLand, kind: "lines",
		meaning: "Files wavego marks viewed on the pull requests it opens and lands (tests, docs, lock files), one glob per line: * within a folder, ** across folders, a glob with no / matches the file name in any folder; empty marks none.",
		get:     linesOf(func(c Config) []string { return c.PR.AutoViewed })},
	{key: "pr.max_lines", group: GroupLand, kind: "int", min: "0", max: strconv.Itoa(MaxPRLines),
		meaning: "Most lines of real code (added plus removed, files of pr.auto_viewed left out) one plan pull request may change; a bigger run is split into stacked pull requests by batch. 0 means no limit.",
		get:     intOf(func(c Config) int { return c.PR.MaxLines })},
	{key: "check.max", group: GroupChecks, kind: "int", min: "1", max: "16",
		meaning: "Checks run by wavego check at once on this machine; the others wait for a slot.", get: intOf(func(c Config) int { return c.Check.Max })},
	{key: "check.nice", group: GroupChecks, kind: "int", min: "0", max: "19",
		meaning: "Niceness of a check's command, from 0 (normal priority) to 19 (lowest).", get: intOf(func(c Config) int { return c.Check.Nice })},
	{key: "check.procs", group: GroupChecks, kind: "int", min: "0", max: "64",
		meaning: "Cores the Go commands of a check may use; 0 means half the cores of this machine, at least 2.", get: intOf(func(c Config) int { return c.Check.Procs })},
	{key: "containers.mode", group: GroupChecks, kind: "choice", choices: ContainerModes,
		meaning: "When a package's containers run: check starts them for a check that needs them, session counts them for the whole session.",
		get:     strOf(func(c Config) string { return c.Containers.Mode })},
	{key: "containers.max", group: GroupChecks, kind: "int", min: "0", max: strconv.Itoa(MaxContainers),
		meaning: "Container stacks of checks at once on this machine; 0 lets the free memory alone decide.",
		get:     intOf(func(c Config) int { return c.Containers.Max })},
	{key: "containers.wait", group: GroupChecks, kind: "duration", min: FormatDuration(MinContainersWait), max: FormatDuration(MaxContainersWait),
		meaning: "How long a check waits for room for its containers before it ends and asks to be run again.",
		get:     durOf(func(c Config) time.Duration { return c.Containers.Wait })},
	{key: "containers.idle", group: GroupChecks, kind: "duration", min: FormatDuration(MinContainersIdle), max: FormatDuration(MaxContainersIdle),
		meaning: "How long containers stay up after the last check that used them; they are stopped, not removed.",
		get:     durOf(func(c Config) time.Duration { return c.Containers.Idle })},
	{key: "containers.start", group: GroupChecks, kind: "duration", min: FormatDuration(MinContainersStart), max: FormatDuration(MaxContainersStart),
		meaning: "How long services may take to become healthy before the check that needs them fails.",
		get:     durOf(func(c Config) time.Duration { return c.Containers.Start })},
	{key: "flow.shared_ok", group: GroupFlows, kind: "lines",
		meaning: "Shared files that do not order the plans of a flow (documents, skills), one glob per line: * within a folder, ** across folders, a glob with no / matches the file name in any folder; plans that share only these run side by side and their land keeps both changes. Empty: every shared file orders plans.",
		get:     linesOf(func(c Config) []string { return c.Flow.SharedOK })},

	// Read only: SPEC §6 names these, each with what changes it.
	{key: "mcp.allow_repos", kind: "list", meaning: "Repositories the MCP server may start runs in.",
		how: "Run wavego allow <path> to add one, wavego allow --remove <path> to take one out.", get: listOf(func(c Config) []string { return c.MCP.AllowRepos })},
	{key: "mcp.allow_parents", kind: "list", meaning: "Folders whose repositories the MCP server may start runs in.",
		how: "Run wavego allow --parent <folder> to add one, with --remove to take one out.", get: listOf(func(c Config) []string { return c.MCP.AllowParents })},
	{key: "notify.command", kind: "text", meaning: "A command run when a run ends or needs you.",
		get: strOf(func(c Config) string { return c.Notify.Command })},
	{key: "purge.transcripts", kind: "choice", choices: []string{"finish", "read", "keep"}, meaning: "When the transcripts of a run are removed.",
		get: strOf(func(c Config) string { return c.Purge.Transcripts })},
	{key: "purge.plan", kind: "choice", choices: []string{"finish", "keep"}, meaning: "Whether the plan folder is removed when a run finishes.",
		get: strOf(func(c Config) string { return c.Purge.Plan })},
	{key: "purge.branches", kind: "bool", meaning: "Remove merged package branches after a run.",
		get: boolOf(func(c Config) bool { return c.Purge.Branches })},
	{key: "purge.claude_transcripts", kind: "bool", meaning: "Also remove the transcripts Claude Code kept for a run's sessions.",
		get: boolOf(func(c Config) bool { return c.Purge.ClaudeTranscripts })},
	{key: "land.reviewers", kind: "list", meaning: "People whose review counts for wavego land; when empty, the signed-in user.",
		get: listOf(func(c Config) []string { return c.Land.Reviewers })},
	{key: "run.path", kind: "list", meaning: "Folders put in front of the PATH of every session, check and integration.",
		how: "Run wavego path add <folder> to add one, wavego path remove <folder> to take one out.", get: listOf(func(c Config) []string { return c.Run.Path })},
	{key: "serve.addr", kind: "text", meaning: "The address the page listens on.",
		how: "Start wavego serve --addr <host:port>, or set addr under [serve] in the config file, config.toml.", get: strOf(func(c Config) string { return c.Serve.Addr })},

	// Read only: the rest of the config file, so the page shows every setting.
	{key: "memory.cap", kind: "bool", meaning: "Cap each session's memory with a systemd scope.",
		get: boolOf(func(c Config) bool { return c.Memory.Cap })},
	{key: "run.mcp", kind: "choice", choices: []string{"none", "inherit"}, meaning: "Whether sessions start with your own MCP servers.",
		get: strOf(func(c Config) string { return c.Run.MCP })},
	{key: "run.brief_warn", kind: "size", meaning: "A brief larger than this gives a warning.",
		get: sizeOf(func(c Config) int64 { return c.Run.BriefWarn })},
	{key: "retention.read_days", kind: "int", meaning: "Days wavego gc keeps a run whose report was read.",
		get: intOf(func(c Config) int { return c.Retention.ReadDays })},
	{key: "retention.unread_days", kind: "int", meaning: "Days wavego gc keeps a run whose report was not read.",
		get: intOf(func(c Config) int { return c.Retention.UnreadDays })},
	{key: "retention.plans", kind: "duration", meaning: "How long wavego gc keeps a stored plan after its last run finished; 0 keeps them for ever.",
		get: durOf(func(c Config) time.Duration { return c.Retention.Plans })},
	{key: "retention.questions", kind: "duration", meaning: "How far back the questions inbox reads the reports and stopped runs.",
		get: durOf(func(c Config) time.Duration { return c.Retention.Questions })},
	{key: "limits.backoff", kind: "duration", meaning: "The first pause after a rate limit with no known end.",
		get: durOf(func(c Config) time.Duration { return c.Limits.Backoff })},
	{key: "limits.backoff_max", kind: "duration", meaning: "The longest such pause.",
		get: durOf(func(c Config) time.Duration { return c.Limits.BackoffMax })},
	{key: "triage.max_turns", kind: "int", meaning: "Most turns the triage session may take.",
		get: intOf(func(c Config) int { return c.Triage.MaxTurns })},
	{key: "check.memory", kind: "size", meaning: "Memory cap of each check's command in its own systemd scope; off runs checks uncapped.",
		get: func(c Config) string { return FormatCheckMemory(c.Check.Memory) }},
	{key: "land.ci_blocked", kind: "choice", choices: CIBlockedModes,
		meaning: "The older form of land.keep_going_billing: wait is off when land.keep_going_billing is not set; land.keep_going_billing wins.",
		get:     strOf(func(c Config) string { return c.Land.CIBlocked })},
	{key: "land.bot_comments", kind: "bool", meaning: "Give review bots' comments to a fix session as suggestions.",
		get: boolOf(func(c Config) bool { return c.Land.BotComments })},
	{key: "tickets.repos", kind: "list", meaning: "Repositories whose labelled issues wavego works on; each must also be in mcp.allow_repos. Empty: tickets are off.",
		get: listOf(func(c Config) []string { return c.Tickets.Repos })},
	{key: "tickets.label", kind: "text", meaning: "The label that makes an issue a ticket.",
		get: strOf(func(c Config) string { return c.Tickets.Label })},
	{key: "tickets.merge_label", kind: "text", meaning: "The label that also lets wavego merge the ticket's pull request.",
		get: strOf(func(c Config) string { return c.Tickets.MergeLabel })},
	{key: "tickets.trusted", kind: "list", meaning: "People whose label counts; when empty, the signed-in user.",
		get: listOf(func(c Config) []string { return c.Tickets.Trusted })},
	{key: "tickets.max_lines", kind: "int", meaning: "Most changed lines of a ticket's pull request wavego merges without you.",
		get: intOf(func(c Config) int { return c.Tickets.MaxLines })},
	{key: "tickets.sensitive", kind: "list", meaning: "Paths a ticket's pull request may not touch to be merged without you.",
		get: listOf(func(c Config) []string { return c.Tickets.Sensitive })},
	{key: "tickets.plan_model", kind: "text", meaning: "The model that plans a ticket; when not set, the run's.",
		get: strOf(func(c Config) string { return c.Tickets.PlanModel })},
	{key: "tickets.plan_effort", kind: "choice", choices: Efforts, meaning: "The effort of the session that plans a ticket; when not set, the run's.",
		get: strOf(func(c Config) string { return c.Tickets.PlanEffort })},
	{key: "tickets.max_runs", kind: "int", meaning: "Ticket runs at once per repository.",
		get: intOf(func(c Config) int { return c.Tickets.MaxRuns })},
	{key: "tickets.start_retries", kind: "int", min: "0", meaning: "Polls that try again to start a ticket's stored plan whose run did not start.",
		get: intOf(func(c Config) int { return c.Tickets.StartRetries })},
	{key: "tickets.jira_projects", kind: "list", meaning: "Repositories that take their tickets from a Jira project, as <path>=<project key>; each must also be in tickets.repos.",
		get: listOf(func(c Config) []string { return jiraProjectList(c.Tickets.JiraProjects) })},
	{key: "tickets.jira_site", kind: "text", meaning: "The Jira Cloud site, such as https://example.atlassian.net.",
		get: strOf(func(c Config) string { return c.Tickets.JiraSite })},
	{key: "tickets.jira_email", kind: "text", meaning: "The e-mail of the Jira account the token belongs to.",
		get: strOf(func(c Config) string { return c.Tickets.JiraEmail })},
	{key: "tickets.jira_token_file", kind: "text", meaning: "The file of the Jira API token, read when WAVEGO_JIRA_TOKEN is not set; only you may read it.",
		how: "Set jira_token_file under [tickets] in the config file, config.toml; wavego tickets jira login writes the token there.",
		get: strOf(func(c Config) string { return c.Tickets.JiraTokenFile })},
	{key: "tickets.jira_trusted", kind: "list", meaning: "Jira account ids whose label counts; when empty, the account of the token.",
		get: listOf(func(c Config) []string { return c.Tickets.JiraTrusted })},
	{key: "tickets.jira_done", kind: "text", meaning: "The Jira transition used when a ticket's pull request merges; when not set, the first to a Done status; off moves nothing.",
		get: strOf(func(c Config) string { return c.Tickets.JiraDone })},
	{key: "deploy.targets", kind: "list", meaning: "Repositories wavego deploys to staging after a merge into the default branch, as <path>=<workflow file>@<environment>; each must also be in mcp.allow_repos. Empty: nothing deploys.",
		get: listOf(func(c Config) []string { return DeployTargetList(c.Deploy.Targets) })},
	{key: "deploy.timeout", kind: "duration", meaning: "How long a deploy's workflow run is followed.",
		get: durOf(func(c Config) time.Duration { return c.Deploy.Timeout })},
	{key: "deploy.rounds", kind: "int", min: "0", max: strconv.Itoa(MaxDeployRounds), meaning: "Fix sessions per failed deploy of one commit.",
		get: intOf(func(c Config) int { return c.Deploy.Rounds })},
	{key: "tests.timeout", kind: "duration", min: "1m", max: "24h", meaning: "How long one area's session of a test run may take.",
		get: durOf(func(c Config) time.Duration { return c.Tests.Timeout })},
	{key: "tests.tickets", kind: "bool", meaning: "Give the issues a test run files the ticket label, so ticket mode works on them.",
		get: boolOf(func(c Config) bool { return c.Tests.Tickets })},
	{key: "tests.max_findings", kind: "int", min: "0", max: strconv.Itoa(MaxTestFindings), meaning: "Findings a test run files as issues; the rest are listed on the page only.",
		get: intOf(func(c Config) int { return c.Tests.MaxFindings })},
}

// DeployTargetList writes deploy.targets back as its sorted <path>=<workflow file>@<environment> entries.
func DeployTargetList(m map[string]Target) []string {
	out := make([]string, 0, len(m))
	for repo, t := range m {
		out = append(out, repo+"="+t.Workflow+"@"+t.Environment)
	}
	slices.Sort(out)
	return out
}

// mergeByRepoList writes land.merge_by_repo back as its sorted <path>=<method> entries.
func mergeByRepoList(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for repo, method := range m {
		out = append(out, repo+"="+method)
	}
	slices.Sort(out)
	return out
}

// jiraProjectList writes tickets.jira_projects back as its sorted <path>=<key> entries.
func jiraProjectList(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for repo, key := range m {
		out = append(out, repo+"="+key)
	}
	slices.Sort(out)
	return out
}

func defOf(key string) (settingDef, bool) {
	for _, d := range defs {
		if d.key == key {
			return d, true
		}
	}
	return settingDef{}, false
}

// Settings lists every setting, grouped in SPEC §6 order.
func Settings(c Config) []Setting {
	dflt := Default()
	out := make([]Setting, 0, len(defs))
	for _, d := range defs {
		s := Setting{Key: d.key, Group: d.group, Meaning: d.meaning, Kind: d.kind, Choices: d.choices, Min: d.min, Max: d.max,
			Default: d.get(dflt), Value: d.get(c), Editable: d.group != ""}
		switch {
		case s.Editable && d.kind == "size" && d.min == "":
			s.Min = FormatSize(minSize)
		case s.Editable && d.kind == "duration" && d.min == "":
			s.Min, s.Max = FormatDuration(minDuration), FormatDuration(maxDuration)
		}
		if !s.Editable {
			s.Group, s.Min, s.Max = GroupReadOnly, "", ""
			s.How = d.how
			if s.How == "" {
				s.How = fileHow(d.key)
			}
		}
		out = append(out, s)
	}
	return out
}

// Validate checks one value for a changeable key; totalMem bounds the sizes (0: no upper bound). The error is
// a sentence that says what to write instead.
func Validate(key, value string, totalMem int64) error {
	d, ok := defOf(key)
	if !ok && slices.Contains(StallAliases, key) {
		return fmt.Errorf("%s is an old name of run.stall_timeout; set run.stall_timeout instead.", key)
	}
	if !ok {
		return fmt.Errorf("%s is not a setting of wavego.", key)
	}
	if d.group == "" {
		how := d.how
		if how == "" {
			how = fileHow(key)
		}
		return fmt.Errorf("%s cannot be changed on this page. %s", key, how)
	}
	v := strings.TrimSpace(value)
	switch d.kind {
	case "int":
		lo, _ := strconv.Atoi(d.min)
		hi, _ := strconv.Atoi(d.max)
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			return fmt.Errorf("%s takes a whole number from %d to %d, not %q.", key, lo, hi, value)
		}
	case "size":
		n, err := ParseSize(v)
		if err != nil {
			return fmt.Errorf("%s takes a size such as 6G or 512M, not %q.", key, value)
		}
		if d.min != "" {
			lo, _ := ParseSize(d.min)
			hi, _ := ParseSize(d.max)
			if n < lo || n > hi {
				return fmt.Errorf("%s takes a size from %s to %s, such as 12K; %s is outside.", key, d.min, d.max, v)
			}
			return nil
		}
		if n < minSize {
			return fmt.Errorf("%s must be at least %s; %s is less.", key, FormatSize(minSize), v)
		}
		if totalMem > 0 && n > totalMem {
			return fmt.Errorf("%s can be at most %s, the memory of this machine; %s is more.", key, FormatSize(totalMem), v)
		}
	case "duration":
		n, err := ParseDuration(v)
		if err != nil {
			return fmt.Errorf("%s takes a duration such as 90m, 2h or 1h30m, not %q.", key, value)
		}
		lo, hi := minDuration, maxDuration
		if d.min != "" {
			lo, _ = ParseDuration(d.min)
			hi, _ = ParseDuration(d.max)
		}
		if n < lo || n > hi {
			return fmt.Errorf("%s takes a duration from %s to %s; %s is outside.", key, FormatDuration(lo), FormatDuration(hi), v)
		}
	case "number":
		lo, _ := strconv.ParseFloat(d.min, 64)
		hi, _ := strconv.ParseFloat(d.max, 64)
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || ((f < lo || f > hi) && !(d.orZero && f == 0)) {
			if d.orZero {
				return fmt.Errorf("%s takes 0 or a number from %s to %s, such as 1.5, not %q.", key, d.min, d.max, value)
			}
			return fmt.Errorf("%s takes a number from %s to %s, such as 1.5, not %q.", key, d.min, d.max, value)
		}
	case "money":
		f, err := strconv.ParseFloat(strings.TrimPrefix(v, "$"), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > maxBudget {
			return fmt.Errorf("%s takes dollars from 0 (no cap) to %s, not %q.", key, d.max, value)
		}
	case "bool":
		if v != "true" && v != "false" {
			return fmt.Errorf("%s takes true or false, not %q.", key, value)
		}
	case "choice":
		for _, c := range d.choices {
			if v == c {
				return nil
			}
		}
		names := slices.DeleteFunc(slices.Clone(d.choices), func(c string) bool { return c == "" })
		return fmt.Errorf("%s takes one of %s, not %q.", key, strings.Join(names, ", "), value)
	case "text":
		if strings.ContainsAny(v, " \t\r\n") {
			return fmt.Errorf("%s takes one name without spaces, not %q.", key, value)
		}
	case "lines":
		if key == "land.merge_by_repo" {
			if _, errs := ParseMergeByRepo(Lines(v)); len(errs) > 0 {
				return fmt.Errorf("%v.", errs[0])
			}
			return nil
		}
		if key == "models.by_repo" {
			if _, errs := ParseModels(Lines(v)); len(errs) > 0 {
				return fmt.Errorf("%v.", errs[0])
			}
			return nil
		}
		for _, g := range Lines(v) {
			if why := prsize.BadGlob(g); why != "" {
				return fmt.Errorf("%s takes one glob per line, such as *_test.go or docs/**; %q cannot be used: %s.", key, g, why)
			}
		}
	}
	return nil
}

// FormatDuration writes a duration the way ParseDuration reads it, without zero parts: "90m" is "1h30m",
// 3 seconds is "3s".
func FormatDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// FormatMoney writes dollars as a plain number: "0", "25", "12.5".
func FormatMoney(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// ErrWouldNotLoad is wrapped by Set's error when the changed file would not load; the file is left alone.
var ErrWouldNotLoad = errors.New("the config file would not load after this change")

// unsetWhenEmpty are the keys an empty value takes out of the file, since the file refuses them empty.
var unsetWhenEmpty = []string{"run.model", "run.effort"}

// tomlValue writes a value for key as a TOML literal of the type the key takes; "" says to take the key out.
func tomlValue(key, v string) (string, error) {
	var f file
	fd, ok := f.fields()[key]
	if !ok {
		return "", fmt.Errorf("%s is not a setting of wavego", key)
	}
	v = strings.TrimSpace(v)
	if d, ok := defOf(key); ok && d.kind == "lines" && fd.kind == kStrings {
		return ListValue(Lines(v)), nil
	}
	if v == "" && slices.Contains(unsetWhenEmpty, key) {
		return "", nil
	}
	switch fd.kind {
	case kInt:
		n, err := strconv.Atoi(v)
		if err != nil {
			return "", fmt.Errorf("%s takes a whole number, not %q", key, v)
		}
		return strconv.Itoa(n), nil
	case kBool:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return "", fmt.Errorf("%s takes true or false, not %q", key, v)
		}
		return strconv.FormatBool(b), nil
	case kFloat:
		n, err := strconv.ParseFloat(strings.TrimPrefix(v, "$"), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return "", fmt.Errorf("%s takes a number, not %q", key, v)
		}
		return FormatMoney(n), nil
	case kString:
		return tomlString(v), nil
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		return v, nil // Set loads the whole file before writing it, so a wrong list is refused there
	}
	return "", fmt.Errorf("%s is a list; change it with its own command", key)
}

// ListValue writes ss as the value Set takes for a list key: a TOML array of strings on one line.
func ListValue(ss []string) string {
	parts := make([]string, len(ss))
	for i, x := range ss {
		parts[i] = tomlString(x)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// Set changes the given keys in the file at path and nothing else. An empty run.model or run.effort is taken
// out of the file. It creates missing tables and keys, keeps comments and every other byte, loads the result
// before replacing the file, and is atomic.
//
// Writers are serialised by an flock on the file's folder, so two writers at once both land.
func Set(path string, values map[string]string) error {
	if path == "" {
		return errors.New("no config file: set WAVEGO_CONFIG")
	}
	lits := map[string]string{}
	for k, v := range values {
		lit, err := tomlValue(k, v)
		if err != nil {
			return err
		}
		lits[k] = lit
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // replace the file a link points to, not the link
	}
	unlock, err := lockDir(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer unlock()
	var text string
	mode := os.FileMode(0o644)
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read config %s: %w", path, err)
	default:
		text = string(b)
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
	}
	out, err := setText(text, lits)
	if err != nil {
		return fmt.Errorf("config %s: %w; fix the file first", path, err)
	}
	c := Default()
	if err := Parse(&c, out); err != nil {
		return fmt.Errorf("%w: %v; nothing was written", ErrWouldNotLoad, err)
	}
	if out == text && b != nil {
		return nil
	}
	return writeAtomic(path, []byte(out), mode)
}

// lockDir takes an exclusive flock on dir, creating it, and returns its release.
func lockDir(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", dir, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock %s: %w", dir, err)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// setText returns text with each "section.key" of lits set to its TOML literal. A key that is there gets its
// value replaced where it stands (a comment after it stays); a missing key goes after the last key of its
// table; a missing table goes at the end of the text. A key whose literal is "" is taken out; a comment after
// it stays, on its own line.
func setText(text string, lits map[string]string) (string, error) {
	spans, err := scanTOML(text)
	if err != nil {
		return "", err
	}
	bySection := map[string][]string{}
	for k := range lits {
		sec, key, _ := strings.Cut(k, ".")
		bySection[sec] = append(bySection[sec], key)
	}
	secs := make([]string, 0, len(bySection))
	for s, keys := range bySection {
		sort.Strings(keys)
		secs = append(secs, s)
	}
	sort.Strings(secs)
	type edit struct {
		start, end int
		with       string
	}
	var edits []edit
	tail := ""
	for _, sec := range secs {
		keys := bySection[sec]
		head := -1
		for i, sp := range spans {
			if sp.header && sp.section == sec {
				head = i
				break
			}
		}
		if head < 0 {
			keys = slices.DeleteFunc(keys, func(k string) bool { return lits[sec+"."+k] == "" })
			if len(keys) == 0 {
				continue
			}
			tail += "\n[" + sec + "]\n"
			for _, k := range keys {
				tail += k + " = " + lits[sec+"."+k] + "\n"
			}
			continue
		}
		insertAt := spans[head].end
		seen := map[string]bool{}
		for _, sp := range spans[head+1:] {
			if sp.header {
				break
			}
			insertAt = sp.end
			if lit, ok := lits[sec+"."+sp.key]; ok && !seen[sp.key] {
				seen[sp.key] = true
				if lit == "" {
					end := sp.end
					if rest := strings.TrimLeft(text[sp.valEnd:sp.end], " \t"); strings.HasPrefix(rest, "#") {
						end = sp.end - len(rest)
					}
					edits = append(edits, edit{sp.start, end, ""})
					continue
				}
				edits = append(edits, edit{sp.valStart, sp.valEnd, lit})
			}
		}
		add := ""
		for _, k := range keys {
			if !seen[k] && lits[sec+"."+k] != "" {
				add += k + " = " + lits[sec+"."+k] + "\n"
			}
		}
		if add != "" {
			if insertAt > 0 && text[insertAt-1] != '\n' {
				add = "\n" + add
			}
			edits = append(edits, edit{insertAt, insertAt, add})
		}
	}
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var b strings.Builder
	pos := 0
	for _, e := range edits {
		b.WriteString(text[pos:e.start])
		b.WriteString(e.with)
		pos = e.end
	}
	b.WriteString(text[pos:])
	if tail != "" {
		switch {
		case text == "":
			tail = strings.TrimPrefix(tail, "\n")
		case !strings.HasSuffix(text, "\n"):
			tail = "\n" + tail
		}
		b.WriteString(tail)
	}
	return b.String(), nil
}
