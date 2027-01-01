# Where things live, settings, cost

Nothing wavego writes lives in the checkout. Every run has a folder in the store, `$WAVEGO_HOME` (default
`~/.local/share/wavego`), under `projects/<project>/runs/<run-id>/`: the run's events, every brief, prompt,
transcript and report, check logs and memory samples. The store is plain files (`history.jsonl`,
`projects.json`, the run folders, the stored plans under `projects/<project>/plans/`, the saved views in
`views.json`, one locked `queue.json` shared by every run on the machine); there is no database. A run that had
triage keeps `triage.md`, with its brief and transcript, in its folder.

When a run finishes with every batch integrated, wavego purges at once (step 1 only for a repository plan
folder):

1. With `purge.plan = "finish"` (and no `# purge: keep` in RUN.tsv) the plan folder is copied to `plan/` in the
   run folder and removed from the feature branch in one commit, before the final push and pull request.
2. With `purge.branches = true` every `wt/<prefix>/<pkg>` branch the feature branch contains is deleted.
3. The session files of the run folder go (transcripts, briefs, prompts, memory samples, logs of passed checks);
   reports, failed check logs, events and the run report stay until retention removes the folder. With
   `purge.claude_transcripts = true` the transcripts Claude Code itself kept for these sessions go too, found by
   session id, and only those.

A stopped run is never purged. `wavego purge [--dry-run]` cleans up after every finished run of a repository;
`wavego gc` removes whole run folders by age, and old stored plans (`retention.plans`).

## Settings

`~/.config/wavego/config.toml` (or `$WAVEGO_CONFIG`). Every key is optional; these are the defaults:

```toml
[run]
max = 3                       # sessions of one run at once; the Settings page takes 1 to 64
timeout = "4h"                # the ceiling per session in total, 10m to 24h
stall_timeout = "15m"         # a session with no output, no CPU and no file change this long is stopped, 1m to 2h
                              # (idle_timeout and idle_tool_limit are old names, read as aliases with a warning)
model = ""                    # empty: the plan decides, else the claude command's default
effort = ""                   # low, medium, high, xhigh, max; empty: the same
mcp = "none"                  # none: sessions start without your MCP servers; inherit: with them
brief_warn = "24K"            # a package brief above this size gives a warning
budget = 0                    # dollars a run may spend before it drains; 0: no cap
inline_file = "12K"           # a file a package reads up to this size goes into its brief whole; 0: none
inline_total = "60K"          # all the files put in one brief together; past it, outlines
turn_budget_margin = 1.5      # a package past its turn budget times this is asked to wrap up; 0: never, else 1.1 to 5
turn_too_big = 60             # a plan check warns about a package estimated over this many turns, 10 to 500
cache = "5m"                  # how long a session's prompt cache lives: "5m", "1h", or "" to leave it to claude;
                              # sessions work without long pauses, and an hour's cache costs more to write;
                              # CLAUDE_CODE_PROMPT_CACHE_TTL in the environment wins over it
path = []                     # folders put in front of the PATH of sessions, checks and integrations

[memory]
reserve = "6G"                # kept free for the machine
default_estimate = "6G"       # per session until estimates are learned
max_sessions = 4              # sessions of every run on this machine at once; the Settings page takes 1 to 64
cap = true                    # a hard memory cap per session (systemd user scope)
floor = "2G"                  # below this much available memory the youngest session on the machine is stopped
require_cap = false           # true: refuse to start a session that cannot get the cap
bare_estimate = "1G"          # per session counted without containers until learned

[limits]
backoff = "15m"               # queue pause after a rate limit without a reset time
backoff_max = "1h"            # the pause doubles on each repeat up to this

[serve]
addr = "127.0.0.1:7878"
refresh_live = "3s"           # how often the page refreshes while something runs
refresh_idle = "15s"          # and otherwise

[check]
max = 2                       # checks of wavego check at once on this machine
nice = 10                     # niceness of a check's command; 0: unchanged
procs = 0                     # cores of a check's Go commands; 0: half the machine's, at least 2
memory = "4G"                 # memory cap of a check's command, in its own systemd scope, less when less is free; "off": none

[containers]
mode = "check"                # check: services run while a check needs them; session: the session holds them (as before v2.34)
max = 0                       # stacks at once on this machine, 1 to 16; 0: memory alone decides
wait = "4m"                   # how long a check waits for room before it exits with status 75, 30s to 9m
idle = "3m"                   # a stack no check uses is stopped after this long, 10s to 30m
start = "2m"                  # how long services may take to become healthy, 10s to 30m

[progress]
story = true                  # one read-only session writes the story of a progress report; false: numbers and charts only

[models]
by_repo = []                  # "<repository path>:<use>=<model>[/<effort>]" per project and use; see "Models by project"

[retention]
read_days = 7                 # run folders that were read are removed after this
unread_days = 30
plans = "720h"                # a stored plan is removed this long after its last run ended; "0": never
questions = "336h"            # how far back wavego questions lists defaults and stopped runs; --all: older too

[mcp]
allow_repos = []              # absolute paths of the repositories the MCP server may run in
allow_parents = []            # folders: every git repository directly inside one is allowed

[purge]
transcripts = "finish"        # finish, read (once the run is marked read) or keep: session files of a run
plan = "finish"               # finish: archive the plan folder and remove it from the feature branch; keep
branches = true               # delete the merged wt/ branches of a finished run
claude_transcripts = true     # delete the transcripts Claude Code kept for the run's sessions

[land]
reviewers = []                # logins whose word lands a pull request; empty: the signed-in user
merge = "squash"              # squash, merge or rebase
merge_by_repo = []            # "<repository path>=<method>": the method for that repository instead of merge
delete_branch = true          # delete the head branch after the merge, unless something is stacked on it
ci_timeout = "30m"            # how long a land waits for the checks of a pull request
keep_going_billing = true     # CI that cannot start (billing) is replaced by local checks; a Copilot blocked by billing is not waited for
copilot_wait = "15m"          # how long a land waits for Copilot's review of a pull request that requested it; 0: no wait
ci_blocked = "local"          # the older form of keep_going_billing (local or wait); read only when that is not set
local_timeout = "30m"         # how long one local check command may take, 1m to 4h
rounds = 2                    # fix sessions per pull request per land
rerun_failed = 1              # re-runs of a pull request's failed jobs per head commit before a fix session, 0 to 3; 0: none
base_wait = "2h"              # how long a land waits for a red base branch to turn green, 0 to 24h; 0: no wait
base_poll = "5m"              # how often it reads the base's checks meanwhile, 1m to 1h
bot_comments = true           # give review bots' comments to a fix session as suggestions

[deploy]
targets = []                  # "<repository path>=<workflow file>[@<environment>]" per repository that deploys to staging after a merge; empty: none
timeout = "30m"               # how long a deploy's workflow run is followed
rounds = 2                    # fix sessions per failed deploy of one commit, 0 to 10

[triage]
mode = "on"                   # on or off: one read-only session when a run ends stopped or interrupted
timeout = "10m"               # how long that session may take
max_turns = 25                # its most turns, 1 to 200

[pr]
auto_viewed = ["*_test.go", "**/test/**", "**/tests/**", "*.test.*", "*.spec.*", "**/testdata/**", "*.md", "docs/**",
               "go.sum", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "*.golden", "*.png", "*.jpg", "*.jpeg",
               "*.gif", "*.svg", "*.webp"]   # files marked viewed on pull requests; [] marks none
max_lines = 0                 # most lines of real code one plan pull request may change; 0: no limit

[flow]
shared_ok = ["docs/**", "*.md", "skills/**"]  # shared files that do not order a flow's plans; []: every shared file does

[tests]
timeout = "30m"              # how long one area's session of a test run may take, 1m to 24h
tickets = false               # give the issues a test run files the ticket label
max_findings = 10             # findings filed per run; the rest are listed on the page only

[tickets]
repos = []                    # absolute paths (each also in mcp.allow_repos) whose labelled issues are tickets; empty: off
label = "wavego"              # the label that asks for a ticket
merge_label = "wavego:merge"  # the label that also lets wavego land its pull request
trusted = []                  # logins whose label counts; empty: the login gh is signed in as
max_lines = 400               # the most changed lines a pull request may have to be landed under merge_label
sensitive = [...]             # globs no file of such a pull request may match; the default list is in "Tickets"
plan_model = ""               # the planning session's model, after models.by_repo; empty: run.model
plan_effort = ""              # its effort; empty: run.effort
max_runs = 3                  # ticket runs at once per repository
start_retries = 3             # polls that try again to start a ticket's stored plan whose run did not start; 0: none
jira_projects = []            # "<repository path>=<project key>": the repository takes its tickets from that Jira project (also in repos)
jira_site = ""                # https://<name>.atlassian.net; needed with jira_projects
jira_email = ""               # the e-mail of the Jira account the token belongs to; needed with jira_projects
jira_token_file = "~/.config/wavego/jira-token"  # the API token, read when WAVEGO_JIRA_TOKEN is not set; mode 0600
jira_trusted = []             # Jira account ids whose label counts; empty: the account the token belongs to
jira_done = ""                # transition used when the pull request merges; empty: the first to a Done status; "off": none

[notify]
desktop = true                # a desktop notification (notify-send) when a run ends or needs you
command = ""                  # also run this command through the shell; "" for none
questions = true              # also notify through both when a package or a ticket asks you a question
```

`[containers]` (page: group Checks) steers the services of [`wavego check --services`](COMMANDS.md#services-of-a-check).
The default `wait` is below the five minutes a prompt cache lives, so that a waiting session comes back in time; a
longer one suits `run.cache = "1h"`. A value outside its range is an error that names the key.

`land.keep_going_billing` (page: "Keep going when GitHub billing is down", group Land) replaces `land.ci_blocked` on
the page. `land.ci_blocked` stays readable: `wait` with no `keep_going_billing` set means off, and the new key wins
when both are set. See [Landing](LANDING.md#copilot-and-billing).

`land.merge_by_repo` (page: group Land, a text area, one `<absolute repository path>=<method>` entry per line, next to
`land.merge`) sets the merge method per repository, method `squash`, `merge` or `rebase`. A land uses the listed method
for its repository, else `land.merge`, else `squash`. An entry that is not an absolute path, has no `=` or names an
unknown method is an error that names the entry; paths are cleaned, and a repository listed twice is an error. See
[Landing](LANDING.md#merge-method).

`land.rerun_failed`, `land.base_wait` and `land.base_poll` (page: group Land) steer what a land does with failing
checks before a fix session: re-run, wait for a red base, update a stale branch. See
[Landing](LANDING.md#when-checks-fail). A value outside its range is an error that names the key.

`deploy.targets` is shown read only on the Settings page; a repository in it must also be in `mcp.allow_repos`.
See [Deploying to staging](DEPLOY.md).

`pr.auto_viewed` and `pr.max_lines` (page: group Land; the first is a text area, one glob per line) are described
in [Landing](LANDING.md#viewed-marks-and-the-size-limit). An empty `pr.auto_viewed` turns marking off; a glob that
cannot be used, or a `pr.max_lines` outside 0 to 1000000, is an error that names the key.

`flow.shared_ok` (page: group Flows, a text area, one glob per line) lists the files plans of a flow may share
without waiting for each other: documents and skills by default. Its globs read like `pr.auto_viewed`'s: `*`
within a folder, `**` across folders, a glob with no `/` matches the file name in any folder. A footprint path
that matches, or a folder whose whole contents match, is left out when lanes are planned; the dry run and the
Flows preview name the shared files each plan also changes. An empty list makes every shared file order plans,
as before v2.26; a glob that cannot be used is an error that names the key. See [Flows](FLOWS.md#f2-lanes-which-plans-may-run-side-by-side).

wavego has no built-in model or effort: when nothing names one (see [Models by project](#models-by-project)) it
passes neither, and the `claude` command uses its own default. The config file is read by wavego's own parser:
`[section]` lines, `key = value` with a string, an integer, a boolean or an array of strings, and `#` comments.
Anything else is an error that names the line.

The Jira keys are described in [Tickets](tickets.md#jira); the Settings page lists them read only, with the path of
the token file and never the token.

Environment: `WAVEGO_HOME` (the store; flows are under `flows/`, billing marks under `billing/`), `WAVEGO_CONFIG` (the config file), `WAVE_CLAUDE` (the command used in
place of `claude`), `WAVEGO_CHECK_MEM` (the memory cap of `wavego check`, over `check.memory`), `WAVEGO_JIRA_TOKEN` (the Jira API token, over `tickets.jira_token_file`).

## Models by project

`models.by_repo` (page: group Models; choose a project, then a model and an effort per use; an unset one shows
what it falls back to) says which model and effort a repository's sessions use. One entry per project and use,
`<absolute repository path>:<use>=<model>[/<effort>]`, or `=/<effort>` for the effort alone:

```toml
[models]
by_repo = [
  "/home/user/src/example-app:all=opus/high",
  "/home/user/src/example-app:fix=sonnet",
  "/home/user/src/example-app:test=/low",
]
```

The uses are `package` (triage too), `integration`, `fix` (the sessions of lands and deploys), `test` (test runs),
`plan` (planning a ticket) and `all`, for those not named. A repository is matched by the path of its main
checkout, so its worktrees count as it. A wrong entry (a relative path, an unknown use or effort, a use listed
twice, a path with a colon or an equals sign) is an error that names it.

**What wins**, first to last, for the model and the effort each on its own:

1. the package's row in RUN.tsv;
2. the plan's header (for an integration: `integrate-model` and `integrate-effort`, then `model` and `effort`);
3. the project's entry for this use;
4. the project's `all`;
5. for planning a ticket, `tickets.plan_model` and `tickets.plan_effort`;
6. `run.model` and `run.effort`;
7. nothing: the `claude` command decides.

Fix sessions and test runs have no plan, so they start at 3. **A project's setting never overrides a plan that
names a model**: leave the model out of a plan unless a package needs a different one. A resumed session keeps the
model it started with. `run --dry-run` and the events (`model_from`, `effort_from`) say where a value came from:
`row`, `plan`, `project`, `machine` or `claude`. The package page says it in words beside the model.

**Name aliases** (`opus`, `sonnet`, `haiku`, `fable`), which follow the newest version; wavego passes the name to
`claude` unchanged. A full version still works, but `wavego plan put`, `wave_plan put`, `run --dry-run` and
`doctor` warn about it and name the alias: "package 1.2 pins <full version>; `opus` follows the newest version".
History, page and reports show the model that ran, as the session said at its start.

## Turn budgets and the wrap-up

Every package gets a turn budget before it starts: its `turns` column in RUN.tsv, else the plan's `# turns:` header,
else an estimate from history (the median turns of the last 20 finished packages of the same project and type,
scaled by the brief's size against theirs, 0.75 to 2.0 times; with fewer than 5 such packages, 40 scaled against
30 KB). The budget and its source (`column`, `header`, `estimate` or `default`) are in the package's events.
When a session's main-thread turns pass the budget times `run.turn_budget_margin`, wavego stops it at the end of
the current turn and resumes the same session once with a wrap-up prompt: commit what is sound, write the report
(`STATUS: stopped` if the Done when does not hold), list what is left as `integration:` notes, start no new work.
A wrap-up is not a failure; the package ends as its report says. Both keys are on the Settings page (group
Budget); `run.turn_too_big` drives the warning of `wave_plan put` and `wavego run --dry-run`.

## Cost and rate limits

Every session uses your Claude account. A plan of ten packages is ten sessions plus one integration session per
batch, each reading its brief and the code it touches; resumed sessions add to that. The run report shows tokens
and cost per package and per model, and `wavego run --dry-run` shows what would start before anything does. Use
`--max` and `memory.max_sessions` to limit how many sessions run at once.

A session that is killed (a timeout, the memory guard, a crash) keeps the usage it had reached: wavego adds up
what the session reported before it died, counts its turns and prices them like a full result. That figure is
marked partial: reports and the page show the cost as "$1.50 (partial)", and a total says how many partial
figures it includes. A session that reported no usage at all stays at $0.00 and says "no usage recorded".

A budget caps what a run spends: `--budget 25` (or `$25`), else the plan's `# budget: 25`, else `run.budget`;
zero means none. It is checked whenever a session ends. When the run's cost reaches it, the run drains: running
sessions finish, nothing new starts, no integration starts, and the run ends `stopped` with the reason. Continue
it with `wavego resume <run-id> --budget <more>`. `wavego status` shows the cost against the budget.

When a session hits a rate limit, the whole machine's queue pauses until the limit resets (or for
`limits.backoff`, doubling up to `limits.backoff_max`, when the CLI gives no reset time). Running sessions are
left alone; no new session starts. The sessions the limit stopped are resumed once, by themselves, when the
pause ends; a second limit on the same package is a real failure. `wavego queue` shows the pause and when it
ends.
