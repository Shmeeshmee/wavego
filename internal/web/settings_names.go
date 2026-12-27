package web

import (
	"strings"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// settingNames are the settings in plain words, by key: the Settings page writes the name first and the key as small
// print. A test keeps every key of the config file in it.
var settingNames = map[string]string{
	"memory.max_sessions":     "Sessions at once on this machine",
	"run.max":                 "Sessions at once in one run",
	"memory.reserve":          "Memory kept free",
	"memory.default_estimate": "First guess for a session's memory",
	"memory.bare_estimate":    "First guess without containers",
	"memory.floor":            "Memory at which a session is stopped",
	"run.inline_file":         "Largest file put in a brief",
	"run.inline_total":        "Most file text in one brief",
	"run.cache":               "Lifetime of the prompt cache",
	"memory.require_cap":      "Only start sessions with a memory cap",
	"triage.mode":             "Look into a stopped run",
	"triage.timeout":          "Time for looking into a stopped run",
	"progress.story":          "Story in progress reports",

	"run.model":      "Model",
	"run.effort":     "Effort",
	"models.by_repo": "Models by project",

	"run.timeout":       "Longest session",
	"run.stall_timeout": "Longest silence of a session",

	"run.budget":             "Budget of a run",
	"run.turn_budget_margin": "Turns past the budget before wrapping up",
	"run.turn_too_big":       "Turns at which a package is too big",

	"notify.desktop":   "Desktop notifications",
	"notify.questions": "Notify about questions",

	"serve.refresh_live": "Refresh while something runs",
	"serve.refresh_idle": "Refresh when nothing runs",

	"land.merge":              "How pull requests are merged",
	"land.merge_by_repo":      "Merge method by repository",
	"land.rounds":             "Fix rounds per pull request",
	"land.ci_timeout":         "Wait for pending checks",
	"land.keep_going_billing": "Keep going without GitHub billing",
	"land.copilot_wait":       "Wait for Copilot's review",
	"land.rerun_failed":       "Re-runs of failed jobs",
	"land.base_wait":          "Wait for a failing base branch",
	"land.base_poll":          "How often the base branch is read",
	"land.local_timeout":      "Longest local check of a land",
	"land.delete_branch":      "Delete merged branches",
	"pr.auto_viewed":          "Files marked as viewed",
	"pr.max_lines":            "Largest pull request",

	"check.max":   "Checks at once",
	"check.nice":  "Priority of checks",
	"check.procs": "Cores for Go checks",

	"containers.mode":  "When containers run",
	"containers.max":   "Container stacks at once",
	"containers.wait":  "Longest wait for containers",
	"containers.idle":  "Idle time before containers stop",
	"containers.start": "Time for services to become healthy",

	"flow.shared_ok": "Files that plans may share",

	"mcp.allow_repos":          "Allowed repositories",
	"mcp.allow_parents":        "Allowed folders of repositories",
	"notify.command":           "Command for notifications",
	"purge.transcripts":        "When transcripts are removed",
	"purge.plan":               "Remove the plan after a run",
	"purge.branches":           "Remove merged package branches",
	"purge.claude_transcripts": "Remove Claude Code's own transcripts",
	"land.reviewers":           "Reviewers who count",
	"run.path":                 "Folders added to the PATH",
	"serve.addr":               "Address of this page",
	"memory.cap":               "Cap the memory of sessions",
	"run.mcp":                  "MCP servers in sessions",
	"run.brief_warn":           "Brief size that gives a warning",
	"retention.read_days":      "Days a read run is kept",
	"retention.unread_days":    "Days an unread run is kept",
	"retention.plans":          "How long stored plans are kept",
	"retention.questions":      "How far back questions are read",
	"limits.backoff":           "First pause after a rate limit",
	"limits.backoff_max":       "Longest pause after a rate limit",
	"triage.max_turns":         "Turns for looking into a stopped run",
	"check.memory":             "Memory cap of a check",
	"land.ci_blocked":          "When CI is blocked (older setting)",
	"land.bot_comments":        "Pass on review bots' comments",
	"tickets.repos":            "Repositories with tickets",
	"tickets.label":            "Label of a ticket",
	"tickets.merge_label":      "Label that allows merging",
	"tickets.trusted":          "People whose label counts",
	"tickets.max_lines":        "Largest ticket merged without you",
	"tickets.sensitive":        "Paths that need you",
	"tickets.plan_model":       "Model that plans tickets",
	"tickets.plan_effort":      "Effort that plans tickets",
	"tickets.max_runs":         "Ticket runs at once per repository",
	"tickets.start_retries":    "Retries of a ticket's start",
	"tickets.jira_projects":    "Jira projects",
	"tickets.jira_site":        "Jira site",
	"tickets.jira_email":       "Jira e-mail",
	"tickets.jira_token_file":  "File of the Jira token",
	"tickets.jira_trusted":     "Jira accounts whose label counts",
	"tickets.jira_done":        "Jira step after a merge",
	"deploy.targets":           "Where merges are deployed",
	"deploy.timeout":           "Longest deploy",
	"deploy.rounds":            "Fix sessions per failed deploy",
	"tests.timeout":            "Longest test session of an area",
	"tests.tickets":            "Turn test findings into tickets",
	"tests.max_findings":       "Findings filed per test run",
}

// settingName is the name of a setting in plain words; of a key without one, the key's own words.
func settingName(key string) string {
	if n := settingNames[key]; n != "" {
		return n
	}
	_, k, _ := strings.Cut(key, ".")
	return upFirst(strings.ReplaceAll(k, "_", " "))
}

// sizeBounds are what a size setting takes: its own bounds when it has a maximum, else from its minimum to the
// memory of the machine, total (0: not known).
func sizeBounds(st config.Setting, total int64) string {
	switch {
	case st.Max != "":
		return sizeText(st.Min) + " to " + sizeText(st.Max)
	case total > 0:
		return sizeText(st.Min) + " to " + sizeText(config.FormatSize(total)) + ", the memory of this machine"
	}
	return "at least " + sizeText(st.Min)
}
