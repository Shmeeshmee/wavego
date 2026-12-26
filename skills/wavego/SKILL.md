---
name: wavego
description: Plan work as packages that run at the same time and run it with wavego, which starts one headless Claude Code session per package in its own git worktree, batch after batch, through the wavego MCP tools. Plans are submitted to wavego's plan store, not written into repositories. Use when the user asks for an implementation plan to run unattended, an overnight or batch run, to start, follow, stop or resume a wavego run, to read a run's reports, or to land pull requests they have reviewed.
---

# wavego

wavego runs a plan as parallel headless Claude Code sessions: one session per package, each in its own
git worktree and branch, batch after batch. After each batch an integration session merges the packages into the
feature branch. You reach it through the MCP tools of the `wavego` server (`wave_projects`, `wave_start`,
`wave_plan`, `wave_status`, `wave_report`, `wave_stop`, `wave_resume`, `wave_queue`, `wave_land`, `wave_answer`, `wave_tickets`, `wave_flow`, `wave_sync`, `wave_test`, `wave_look`, `wave_tidy`, `wave_progress`).

## When to use it

- The user wants a change big enough to split into packages that can be built separately, and to have them
  built unattended (overnight, while away).
- The user asks to start, follow, stop or resume a run, or to read what a run did.
- The user has reviewed the pull requests a run opened and wants them landed: `wave_land` (below).
- The user has several stored plans to run one after another, merged as they go: a flow, `wave_flow` (below).
- Not for a change of one or two files, nor for work that needs a person throughout (a sign-in, open decisions).

## Setting up

If the `wavego` tools are missing, wavego is not yet connected to this app:

1. On the machine, run `wavego setup`. It registers the MCP server with Claude Code and Claude Desktop, allows the
   current repository and installs this skill. It asks nothing and is safe to run again.
2. Restart the app, then call `wave_projects`.
3. A repository that `wave_projects` does not list is not allowed: `wavego allow <path>` on the machine.

By hand, and undoing it: `docs/SETUP.md` in the wavego repository.

## The plan folder

**Submit plans with `wave_plan`. Do not write plan folders into repositories.** wavego keeps a plan's files in its
own store; nothing of them reaches a checkout or a commit.

The loop:

1. **Settle the decisions** with the user: sessions run unattended.
2. **`wave_plan` with `action: "put"`**: `repo`, `name` (lowercase letters, digits, `.`, `-`, `_`; at most 64
   characters, not starting with a dot or `.put-` and not ending in `.prev`) and `files`, a map of file name to
   text.
3. **Read them the answer** before a start: packages, batches, warnings, `estimate` (time, cost, basis). With
   `stored: false` fix all its `problems` and put it again.
4. When the owner says go, **`wave_start` by name** (`plan: "<name>"`): no commit or `prepare`; their folder may be
   on any branch with changes. The feature branch starts from the plan's `# base:`.

| File | Needed | What it is |
|---|---|---|
| `RUN.tsv` | always | prefix, settings, batches, one row per package |
| `IMPLEMENTATION_PLAN.md` | always | one section per package, plus the shared rules every package gets |
| `SPEC.md`, `INTERFACES.md` | when packages share contracts | decisions; numbered sections (`§1`, `§2`...) with file owners and shared types |
| `INTEGRATE_EXTRA.md` | rarely | only what a batch's integration must do beyond the usual |
| `INTEGRATE.md` | rarely | replaces the built-in integration prompt whole |
| `README.md`, `notes/<pkg>.txt`, `tickets/<pkg>.md` | optional | for people; extra notes or tickets for one package |

No other file is accepted. A file may be 512 KB, a plan 4 MB and 200 files. A plan has no `PROGRESS.md`: wavego
records the progress.

`wave_plan` also has `get` (`name`, optionally `file`), `list` (with each plan's last run) and `remove` (refused
while a run of it is active or waiting). Putting a name again replaces the plan; an existing run keeps its copy
unless a stopped one is resumed with `wave_resume` `reload_plan: true` (`wavego resume <run-id> --reload-plan`;
refused for a repository's plan folder). Sessions read the whole plan in the run's folder.

**Plan folders in repositories** (`docs/<plan>/`) still run as before: committed on `feat/<prefix>`. One written
but never committed starts with `prepare: true`, which commits that folder alone in the run's checkout; the
owner's folder is not changed.

### RUN.tsv

Tab-separated. Header lines are `# key: value`; any other `#` line is a comment.

```
# prefix: demo
# title: Demo: a to-do list with due dates
# base: main
# model: <alias>
# effort: medium
# integrate-model: <alias>
# integrate-effort: high
# timeout: 90m
# idle-timeout: 15m
# mem: 6G
# check-mem: 8G
# budget: 25
# pr: plan
# mcp: none
# purge: plan
# type: feature
# turns: 40
# batch: 1.1 1.2
# batch: 2.1
# package	tickets	title	hold	model	effort	type
1.1	-	Storage of items	-	-	-	contracts
1.2	-	Due dates	-	-	high	feature
2.1	-	The list page	hold	-	-	feature
```

The `type` column: see "Choosing a model and a size per package".

Header keys:

- `prefix` (required): names the branches `feat/<prefix>`, `wt/<prefix>/<pkg>`, `pr/<prefix>/batch-<n>`, the
  run ids and every commit message.
- `title`: the plan's title, used for the pull request.
- `base`: the branch pull requests target; default `main`.
- `model`, `effort`: defaults for every package session. `effort` is `low`, `medium`, `high`, `xhigh` or `max`.
- `integrate-model`, `integrate-effort`: the same for the integration sessions.
- `timeout`: the ceiling on a session's total time (`4h` by default); `idle-timeout`: its stall time, how long it
  may make no progress at all (no output, no CPU, no file change; `15m` by default). Slow work that keeps moving
  is not stopped below the ceiling. `run.idle_timeout` and `run.idle_tool_limit` are old names of
  `run.stall_timeout`.
- `mem`: a fixed memory estimate per session (`4G`) instead of the learned one.
- `check-mem`: the memory cap of every `wavego check` in the plan's sessions (`8G`, or `off`), over the config's
  `check.memory` (default `4G`). Set it only when the plan's checks need more than the default, such as a
  repository whose full set builds something big; leave it out otherwise.
- `budget`: the dollars a run of the plan may spend (`25` or `$25`); when its cost reaches that the run drains
  and stops. The user's `--budget` overrides it, and it overrides the config's `run.budget`.
- `pr`: `none`, `plan` (one pull request at the end) or `batch` (one stacked pull request per batch).
- `mcp`: `none` (sessions start without the user's MCP servers) or `inherit`.
- `purge`: `plan` (archive the plan folder and remove it from the feature branch when the run finishes) or
  `keep`. For repository folders only; a stored plan ignores it.
- `services`: the default of the `services` column (below).
- `integrate-services`: what integration sessions may start; default: `services`.
- `type`: the default of the `type` column (below).
- `turns`: the default turn budget of a package, a whole number such as `40`; without it, wavego estimates one.
- `batch`: one line per batch, in order, listing its package ids.

Columns, found by name from the `# package<TAB>...` line (without it: `package tickets title hold` by
position):

- `package`: the id, a string (`1.10` is not `1.1`).
- `tickets`: ticket keys separated by spaces, or `-`.
- `title`: a short title.
- `hold`: `hold` stops the run before that package's batch, unless the run is started with unhold.
- `model`, `effort`: this package's, over the header's.
- `services`: the containers the package may start: `none`, `all`, or compose service names separated by
  commas. Empty or `-`: the plan's `# services:`; with the column and no header, `none`.
- `type`: what kind of work the package is, one lowercase word: usually `contracts`, `feature`, `tests`,
  `wiring`, `fix`, `docs` or `cleanup`. Empty or `-`: the plan's `# type:`. See "Choosing a model and a size
  per package".
- `turns`: this package's turn budget, a whole number. Empty or `-`: the header's `# turns:`, else an estimate.

Empty or `-` is unset. Errors: no prefix, a package in two batches, a batch naming a
package without a row, a duplicate row, an empty batch.

### Services: when to use `none`

Add the `services` column whenever the repository has a compose file. Give `none` to every package that needs
no database or other container: unit tests with fakes, documentation, the CLI, the skill. Such a package
starts no container and is estimated at a small 2 GB until learned, so several run at once. Give a list (`db` or `db,cache`) to a package whose tests need
exactly those services, and `all` only to one that needs the whole stack, such as an end-to-end test. A plan
without the column or header behaves as before: every session may start anything and is estimated as a full
stack. A service that ran without being allowed is a warning in the report, not a failure.

### IMPLEMENTATION_PLAN.md

- Shared sections every brief gets: "Rules for every package", "Check sets", "Definition of done".
- One section per package whose heading starts with its id and a space: `### 1.2 Due dates`. Say the files it
  owns, what to do, which check set to run (`wavego check -- <command>`), and "Done when" with what a test must
  prove.
- A **Reads** line naming the files the package needs: wavego puts them into its brief (below).
- A section that names `INTERFACES.md §N` gets that section of INTERFACES.md in its brief.
- In "Rules for every package", give no rule about a `PROGRESS.md`: a stored plan has none.
- Have a package that learns something the last batch must act on write a line `wiring: <text>` in its report.
  These notes reach the briefs of the last batch by themselves; no file or step of yours carries them.

### Check sets: fast for packages, full for integrations

Give the plan two check sets in its "Check sets" section when the repository has them (this one has `make
check` and `make check-full`):

- **Packages get the fast set**: format, vet and the short tests, for their own code only, for example
  `wavego check -- make check PKG=./internal/x/...`. Tell them to run single tests while they work and the
  set once when done, not again and again.
- **Integrations get the full set**, everything with the end-to-end tests (`wavego check -- make check-full`),
  and so does the last package of a plan when it is the one that adds end-to-end tests.

Every check goes through `wavego check`, which spares the machine: at most `check.max` checks at once (default
2; the others wait for a slot, never a failure), at niceness `check.nice`, Go held to `check.procs` cores. A tiny
check may pass `--no-slot`. Each check runs in its own systemd scope with a memory cap (default `4G`; a plan's
`# check-mem:` changes it), so a runaway test fails its check, not the session. "Killed by the memory cap" names
a test that used too much memory: fix it or, when the work needs it, set a larger `# check-mem:` in a revised plan.

### The integration: INTEGRATE_EXTRA.md and INTEGRATE.md

The integration prompt is built in: it merges each `wt/<prefix>/<pkg>` into `feat/<prefix>` with `--no-ff`,
applies the reports' `integration:` notes, runs the plan's full check set, commits and writes the batch report.
It does not push. No plan needs `INTEGRATE.md`: write none. Add `INTEGRATE_EXTRA.md` only for
what an integration must do beyond that; a part headed `## Batch <n> only` goes to that batch alone. An
`INTEGRATE.md` replaces the prompt whole, with `{batch}`, `{packages}`, `{prefix}`, `{run_dir}`, `{reports_dir}`
and `{report}` filled in.

## Packages that can run at the same time

The packages of one batch start from the same commit and are merged afterwards, so:

1. **Give every file to one package of a batch.** A table of owners (INTERFACES.md §1) helps. A
   change a package needs in a file it does not own is an `integration:` note, applied by the integration session.
2. **Contracts first.** Shared types, interfaces and stubs go in an earlier batch; later packages build against
   them and do not change them.
3. **Each package is checkable alone**: its own tests pass without the other packages of its batch.
4. **One session's worth**: a brief of a few pages. Split anything larger. A package of many slow steps
   (a browser walk) is split into packages of six to eight steps.
5. **Shared files** (dependency lists, routers, registries) belong to one package or to the integration.
6. Put a package that needs a person's decision on `hold`.
7. **Plan rules for the runner**: say to commit after each finished step or group of steps
   (`<prefix>(<pkg>): <what>`; the last commit is the one the report names), and to run any long command with its
   own time limit (`timeout 20m <command>`) and output that shows progress.

## Choosing a model and a size per package

A session costs its turns times the context per turn. Choose each package's model, size and reads in the plan;
wavego does not guess a model or retry on another.

- **Leave the model out** unless a package needs another: a named model beats the project's `models.by_repo`
  (order: docs/SETTINGS.md, "Models by project"). Use aliases (`opus`, `sonnet`, `haiku`), never versions.
- **Give every package a `type`** in RUN.tsv (`# type:` for the plan's usual one): `contracts`, `feature`,
  `tests`, `wiring`, `fix`, `docs`, `cleanup`, or another lowercase word when none fits.
- **A smaller model** may run `docs` and `cleanup` packages, and `tests` packages that only add cases to an
  existing pattern. **The default model** stays on `contracts`, `wiring`, anything that designs an
  interface or touches concurrency, money, security or a migration, and every integration.
  When unsure, keep the default.
- **Say why in one line.** A row whose model departs from the plan's default gets one line in the plan's
  README saying why; check `wavego run --dry-run`'s list of packages off the default against them.
- **Size.** Aim for 40 turns per package. Each gets a budget (`turns` column, `# turns:` header, else an estimate);
  past it by `run.turn_budget_margin` (1.5) the session is asked to wrap up: commit, `STATUS: stopped`, the rest as
  `integration:` notes. `wave_plan put` and `--dry-run` warn "package 1.3: about 85 turns" over `run.turn_too_big`
  (60): split it so each part finishes in about 40. Split the usual catch-all last
  package in two: the tests in one, the documentation and the skill in another, so they run side by side and
  the documentation one can use a smaller model.
- **Reads lines.** Name exact files, with a line range for a large one (`internal/x/big.go:40-120`). The files
  are put into the brief (whole up to `run.inline_file`, 12K, else as an outline; all of them up to
  `run.inline_total`, 60K), so every file named is paid for on every turn. Name what the package must change
  or imitate, not what is merely related. The warning "x.go was inlined and never used in the last 3 runs"
  means: name a line range or drop that entry.
- **Check the choice after a few runs** on the Overview (`/overview?range=30d&q=project:example-app`). "Models by
  type": a smaller model is worth it where it finishes first time about as often as the default, for less; rows
  marked "few" (under 5 packages) alone change no rule. "Context per turn" and "Turns against budget": many turns
  mean a package too big or a brief that left it searching; a large context means it read too much. "Inlined and
  never used" lists the Reads entries to cut.

## The tools

Every tool returns at once. No tool waits for a run: start it, follow with `wave_status`, read with `wave_report`; no tight loops. A run survives the chat closing, except without systemd (`wavego doctor`: `detach`). After an
upgrade: `wavego tickets timer install` again.

| Tool | Call it when |
|---|---|
| `wave_projects` | first: to see which repositories are allowed (listed ones, and every repository directly inside an allowed folder) and which plans they have (stored ones marked `stored`), with active and waiting runs, and `wavego_version`, the installed build |
| `wave_plan` | to submit a plan, before any start (`put`), and to read, list or remove stored plans (`get`, `list`, `remove`). |
| `wave_start` | the user said to run a plan. `repo` (absolute path from `wave_projects`) and `plan` (a stored plan's name, or a plan folder relative to the repository; `store:<name>` when both exist); `packages` to run only some as one batch; `pr`, `max`. Returns the run id. |
| `wave_status` | to follow a run (`run`; the id alone is enough, no `repo`), or to see every active and waiting run (a waiting run says what it waits for). Each batch has `integration` (`pending`, `running`, `done`, `failed`); an active run has a `forecast` (finish and cost, each with a low and a high, and `basis`, the past packages it rests on) or a `forecast_reason` saying why there is none |
| `wave_report` | when a run has ended or stopped: a summary by default (status, outcome, the package table, totals, warnings, questions for a person, what is left, and which reports exist); `full: true` for the whole run report; one package's report with `pkg` (`1.2`, `batch-1`). Start with the summary. Reading a finished run's report marks it read. |
| `wave_stop` | the user wants a run stopped: drains by default (running sessions finish); `now` stops them at once. Cancels a waiting run. |
| `wave_resume` | a stopped run should go on, after its cause was fixed (read the triage diagnosis first, below); `unhold` (package ids, or `["all"]`) releases holds, see "A run stopped by a hold"; `reload_plan: true` after `wave_plan` `put` revised a stored plan whose run stopped, so the run takes the revised plan (refused for a plan folder in a repository); `note`: the owner's own words for the resumed sessions |
| `wave_queue` | sessions wait and the user wants to know why: memory, the session limit, or a pause after a rate limit and when it ends; it also shows the memory estimate per project with its `class` (`bare`, `stack`, `svc:...`) and where it comes from |
| `wave_answer` | the user asks what is waiting on them, or gives an answer: `list`, or `answer` with `id`, `text` and `verdict` (`confirm` or `overrule` for a default). See "Questions for the owner". |
| `wave_land` | the user has reviewed pull requests and asks to land them. `repo`; `prs` (numbers) or `all`; `dry_run` first; `no_merge` to stop short of the merge; `reviewed` only as below. Returns the run id, or with `dry_run` what it read and would do. |
| `wave_flow` | the user asked for stored plans to run one after another and land on their own: `create` (`repo`, `plans`; `name`, `branch`, `dry_run`), `status`, `list`, `stop`, `resume` (`flow`). See "Flows". |
| `wave_sync` | the user's main folder must catch up after merges (`repo`, optional `branch`); never ask them to check out main. |
| `wave_tickets` | the user wants a change done as a ticket: `create` (`repo`, `title`, `body`; `merge` only as below) opens the GitHub issue with the ticket label as the user; `list` (optional `repo`, `state`) and `show` (`repo`, `number`) follow tickets; `poll` polls now, not within the hour. See "Tickets". |
| `wave_test` | the user asks to test the app: `repo`; optional `where` (`local`, `staging`), `areas`. See "Tests". |
| `wave_look` | the user asks how something looks or wants a visual: `page` (`overview`, `flow`, `run`, `timeline`, `test`), `id`; for numbers, `wave_status`. Needs Chrome or Chromium. |
| `wave_progress` | "how is this project going?": `repo`; `days` or `from`/`to`; numbers and `id` at once, the story minutes later with `report: <id>`; also on `/reports`. |
| `wave_tidy` | **only on the user's word**: `remove` or `restore` (`items`, `finished`) runs, flows, stored plans, tickets and questions on the board, or `list`; deletes nothing. |

### Questions for the owner

A session asks only when the choice is the owner's and a wrong guess would waste its work: decide enough in SPEC.

- When the user asks what is waiting, call `wave_answer` `list` and read each question to them, with its default.
- Answer only with the owner's own words or decision. Never answer for them, and never apply a `DEFAULT:` yourself.
- A package in `question` waits for the owner, not stuck: do not stop, resume or restart it.

### Starting a stored plan

`wave_start` with `repo` and `plan: "<name>"`. It is refused when an unfinished run of the prefix exists, or when
the feature branch is checked out in a folder that has changes or is another tool's worktree: tell the user what
it said. A name that is also a folder of the repository is refused until you say which. A plan that builds on an earlier plan's branch not yet merged names that branch in `# base:` (it is then also the
pull request's target). A run works in `../<repo>-<prefix>-run`, never in the owner's folder.

### Landing reviewed pull requests: `wave_land`

Use it only after a person reviewed the pull requests. Their answer on GitHub decides, as a review or a word alone on a line of a comment:

| Their answer | Comment word | wavego does |
|---|---|---|
| approve | `/land` | fixes any open comments, waits for CI, merges |
| comments, no answer | nothing | fixes the comments, replies under each, waits for CI, merges |
| request changes | `/hold` | fixes, pushes, replies, asks them for a new review; does not merge |

A pull request with no word or comment from a reviewer is skipped as not reviewed. Reviewers:
`land.reviewers`, else the signed-in GitHub user. Call it with `dry_run` first and show the user, per
PR, the answer read and what would be done; then without it, and follow it with `wave_status` and
`wave_report` (packages `pr-<number>`: `merged`, `waiting`, `skipped`, `left`, `failed`). A fix
session may disagree with a comment, with a reason; the pull request then waits for the reviewer. A land never
merges an unanswered pull request, or with a failing or pending check, a conflict or an unanswered comment, and
never forces a push or reviews code. On the command line: `wavego land [--pr N]... [--all] [--reviewed] [--dry-run]`.

**By itself.** The branch need not be free; the report gives `git pull --ff-only` if the main folder has it. A
conflict before the merge gets another round within `land.rounds`, then stage `conflict`.

**When CI cannot run.** A check is blocked when it ended without a step and the forge's annotation gives an
account reason (payments, limit, billing, minutes, runners). With `land.keep_going_billing` (on by
default; `land.ci_blocked = "wait"` is the older off) wavego runs the lines of `.wavego/checks` read from the base branch, else
`make check`, in the land worktree (`land.local_timeout` each), and a pass counts as CI. A check that ran and
failed is a failure. The merge leaves a comment and a report line.

**When checks fail.** No fix session at once; in order: L1 a branch behind its base is updated and its checks
re-run (once); L2 failed jobs are re-run (`land.rerun_failed`, default 1), and a pass is *flaky*: it merges and
the report's "Flaky checks" lists the failure lines: tell the user which test to fix; L3 a check also failing
on the base's head is main's fault: the land waits (`land.base_wait` 2h, polling `land.base_poll` 5m), the
reason "main is red: <check> fails on <sha>" shows in `wave_status`, then updates the branch when main is
green, or is `left` on the timeout (tell the user to fix main, then land again); L4 only then a fix session,
which writes `NOT IN PR: <why>` and changes nothing when the cause is not in the pull request: the pull request
is `left`, stage `ci`. Never fix main's failure in the pull request.

**Copilot.** A land waits for a requested Copilot review up to `land.copilot_wait` (15m), unless billing blocks it.
Say if it landed without it.

**Waiting on you.** A pull request needing the owner is `waiting`, not failed; "Left to do" says what. Stage
`ci_blocked`: no local commands known (or `land.keep_going_billing` off). `protected`: the forge refused the merge.

In a chat: when a pull request merged on local checks, say so, with the reason and passing commands. Never suggest
administrator rights or a forced push. For `protected`, give the two ways out and stop: clear the account's
block and re-run the checks, or change the base branch's rule.

**Landing by say-so: `reviewed`.** The user may have reviewed without answering on GitHub. Pass
`reviewed: true` only when the user said in this conversation that they reviewed those pull requests; never
because it seems likely, never for others, and never to get past a "not reviewed" skip. With it, a pull request with no answer on GitHub counts as answered "reviewed", like `/land`:
open comments, including the code-review bot's, are fixed or answered and their threads resolved, failing checks
are fixed, CI is awaited, and it is merged. An answer on GitHub still wins: `/hold` or a change request means
fix and wait. The dry run says `answer: reviewed (say-so)`; show the user that line.

**Deploying after a merge.** A repository in `deploy.targets` deploys each merge into its default branch to
staging through its own workflow (`wavego deploy [--commit <sha>]`; a run of kind `deploy`, package
`deploy-<short sha>`, shown by `wave_status` and `wave_report`). A failed workflow gets a fix session and
a pull request it never merges. Never production; see docs/DEPLOY.md.

**Tests.** A repository with `.wavego/TESTS.md` (`staging:`, `local:`, `accounts:` names only, `## <area>` with `kind: api|browser`) is tested by `wave_test`: one session per area, findings filed as `[test]` issues; each staging deploy starts one. See docs/TESTS.md.

**Viewed marks and size.** wavego marks files matching `pr.auto_viewed` (tests, docs, lock files, images) viewed
when it opens a pull request and around a land's merge; a failed mark is a warning. With `pr.max_lines` set and
`pr: plan`, a run over it opens stacked parts "(part k of n)".

**Merge method.** `land.merge_by_repo` (`<repo path>=squash|merge|rebase`) beats `land.merge`, else `squash`; the dry run names it per PR.

**Stacked pull requests** land bottom up (the lower one always with a merge commit): once it merged, the upper one is re-pointed, updated, CI awaited, merged; else it waits and says why.

### Flows: `wave_flow`, and `wave_sync`

A flow runs stored plans of one repository in order: each plan's run starts when the earlier plans it overlaps
(by its `INTERFACES.md §1` paths and services) have merged, runs that cannot clash go side by side, and
each pull request is landed `--reviewed`. Creating a flow is the owner's blessing: call `create` only when
they asked for it, with `dry_run` first; show the lanes, notes and `estimate`s. Plans must be stored (`wave_plan put`).
`INTERFACES.md §1` should name files (`internal/x/y.go`, `docs/`), not identifiers (`core.Forge`, listed
by the dry run as not read as paths); a row with no path counts as touching everything and runs alone. Plans that
share only docs (`flow.shared_ok`: `docs/**`, `*.md`, `skills/**`) run side by side, noted "also changes <file> with
<plan>"; a later conflict there keeps both. `branch: true` puts
the flow on `flow/<name>` with one closing pull request, which the flow never lands. Follow it with `status`; its
`finish_line` says when it ends. A
plan whose run was split lands all its parts in order. A plan stuck after its land is a `flow` question in
`wave_answer`: read it out and answer only with the user's words (`skip` or `retry`).

`wave_sync` fast-forwards the owner's main folder (never stashes, discards or resets). If it refuses, say why.

### Tickets: `wave_tickets`

A ticket is a GitHub issue wavego works on by itself, in a repository of the config's `[tickets] repos`: a poll
(hourly with the user's timer) picks up the issue, one planning session turns it into a small stored plan
(`issue-<n>`, prefix `i<n>`) or into questions, the plan runs, and its pull request closes the issue (`Closes
#<n>`). Use it when the user asks for a change as a ticket, or for small, well-described changes wanted without a plan of yours; for anything that needs a real plan, write one with `wave_plan`.

1. `wave_tickets` with `action: "create"`, `repo`, `title` and a `body` that says what to change and how to tell
   it is done: the planning session gets the issue's text and the repository's CLAUDE.md. Keep one
   ticket to one concern; one needing more than 6 packages comes back with a question proposing a split. The answer has the issue's number and address; relay a `warning` (the
   login is not trusted, so the poll ignores the issue).
2. `action: "poll"` when the user will not wait for the hourly poll. One poll moves each ticket one step:
   picked, planning, running.
3. `action: "list"` (optional `state`) or `"show"` with the `number` to follow it: `question` means the planning
   asked something (`show` gives the questions; the user answers in a comment on the issue, and the next poll
   plans again); `running` has the run id; `review` has the
   pull request and the cost; `blocked` has the reason (failed planning, or the stopped run's triage):
   once the cause is dealt with, the owner comments `/retry` on a line of its own on the issue and the next
   poll plans it again with the whole thread (a `/retry` by anyone not trusted is ignored); `merged` is done. `ignored`: an untrusted login labelled it; nothing was written.

`merge: true` also puts the merge label on, so wavego lands the pull request after the merge guard (at most
`tickets.max_lines` changed lines, no sensitive file such as migrations, auth code or `go.mod`). Pass it only
when the user said in this conversation that wavego may merge that change without them. A ticket without it
stops at `review`: land it with `wave_land` once the user reviewed it, as any pull request. The states and the
comments wavego writes on the issue are in `docs/tickets.md` of the wavego repository.

On a repository in `tickets.jira_projects` the steps are the same: `create` makes a Jira Task; `list` and `show` give the key (`APP-12`) and link. No `Closes` line; the issue gets a link and moves on merge.

### Chained runs: `after`

`wave_start` with `after` (a run id, or a plan folder whose run is active) creates a run that waits; `plan` may be
a stored plan's name. When the earlier run finishes, the waiting one makes its own run checkout on `branch`
(default `feat/<prefix>`), merges the earlier feature branch there and runs. For a stored plan wavego makes the
branch when the waiting run is created; for a repository folder it must exist with the plan committed. If the
earlier run stops or fails, or the merge conflicts, the waiting run is cancelled. One run can wait for a given run. Command line:
`wavego run <plan> --all --after <run-id|plan>`.

### After a run stops: triage first

When a run ends stopped or interrupted, one read-only session usually leaves a diagnosis: cause, kind (plan
error, code error, flaky test, environment, memory, rate limit, unknown), next step and confidence. It is near the
top of `wave_report`'s answer. **Read it first, and tell the owner its kind and next step before proposing
anything** (a resume, a fix, a change of the plan). Say its confidence too, and check the package reports before
you rely on a `low` one. It changed nothing; acting on it is the owner's call.
There is none after an owner stop, a budget stop, for a cancelled waiting run or a land, or with
`triage.mode = "off"`; when the report has none or says it did not finish, say so and read the package reports.

### A run stopped by a hold

A run whose status reads "stopped: on hold before 1.1 (batch 2)" did not fail: the plan marks that package `hold`
for a person's decision; its batch and package are `held`, its integration `not started`, and there is no triage.
Do not treat it as an error or propose a fix.

Tell the owner which package is held and what the hold is for (the plan's notes for it, and the reports of the
batches before). Release it with `wave_resume` and `unhold: ["1.1"]` (or `["all"]`) **only after the owner says
so**, in this conversation, for that package. The plan is not changed. An id that is not a package of the run is
refused: read the refusal to the owner.

### Rate limits

A rate limit pauses the machine's queue until it resets; the sessions it stopped resume by themselves once. A stuck run may be paused: `wave_queue` says until when.

### Memory

A session without a cap is marked `uncapped`, not a failure; `memory.require_cap`
refuses such runs, and `wavego doctor` says whether sessions get the cap.

Below `memory.floor` wavego stops the youngest session on the machine (never an integration) and puts the package
back in the queue; it resumes by itself when memory is free. A `mem.pressure` line in the status or report is that.
A package stopped this way a third time fails with stage `oom`: suggest fewer sessions at once (`max`) or a larger
`# mem:` before resuming.

### Budget

A run with a budget (`# budget:`, `run.budget`, `--budget`) drains on reaching it and ends `stopped` with the
reason. Not a failure: tell the user the cost; `wavego resume <run-id> --budget <dollars>` continues it
(`wave_resume` keeps the old budget, so it refuses a run already at it).

### Notifications

The user is notified when a run ends or needs them. Do not poll.

### The page

`wavego watch` shows the active and waiting runs live in the user's terminal.

`wavego serve` shows a local page at `http://127.0.0.1:7878/`; give the user an address to paste. Its parts:

- **Queue** (`/`) and the run and package pages (`/runs/<run-id>`, `/runs/<run-id>/<pkg>`): what runs and waits,
  each package's model, effort, services, memory class, report, checks and transcript.
- **Tickets** (`/tickets`): one row per ticket with its issue, state, run, pull request and cost, filtered by
  `repo=` and `state=` in the address. When the user asks how their tickets stand, `wave_tickets` `list` answers;
  the page is for them.
- **Overview** (`/overview`): what runs cost and where the time went over a range, with a filter, both in the
  address. `range=24h|7d|30d|90d|all` (default `7d`) or `from=`/`to=` dates. The filter `q=` is
  space-separated `key:value` terms: `project`, `plan`, `model`, `effort`, `status`
  (`finished|stopped|interrupted|cancelled|running`), `kind` (`plan|land|integration`), `pkg`, `class` (`bare|stack|svc`),
  `type` (`none` for packages without one), `pr` (`merged|open|none`), `outcome` (`resumed|pressure|uncapped|ratelimited`); commas give several values, a
  leading `-` leaves them out, a word without a key matches the run id, plan folder and title. Examples:
  `/overview?range=30d&q=project:example-app model:opus`, `/overview?q=status:stopped,interrupted -kind:land`. When the user
  asks what runs cost or which packages are slow, give them such an address; its insights say why runs stop.
- The **run page** has a **timeline** of packages and integrations and, while the run is active, a **forecast**. When the
  user asks when a run will be done, give `wave_status`'s forecast and point them to the run page.
- The run page also has **Drain** and **Stop now** for an active run, **Resume** for a stopped or interrupted one
  and **Cancel** for a waiting one, each asked once before it happens, and shows the triage diagnosis. Those
  buttons are the user's.
- **Compare** (`/compare?a=<run-id>&b=<run-id>`): two runs side by side, totals then packages matched by id.
  When the user asks why one run cost or took more than another, give them that address.
- Whether a smaller model pays off: `/overview?range=30d&q=type:docs`.
- **Settings** (`/settings`): every setting with value, default and meaning. The user can change tuning values
  there (models by project, sessions at once, memory, inlined reads, timeouts, budget, notification, refresh, checks, land,
  flows); a running run picks a change up for the sessions that start next, without a restart. The allow list (`wavego allow`), the session PATH (`wavego path add <folder>`), the notify command, the purge rules,
  reviewers and the page's address stay in the terminal or the config file. It is
  the user's page: never write to it, to `/api/settings`, `/api/views` or a run's actions yourself.
- **Reports** (`/reports`), **Removed** (`/removed`).
- **Flows** (`/flows`): the user's flows and their plans; its Start, Stop and Resume buttons are the user's.
- **Containers** on run and package pages: a package's containers and logs.

## What a report holds

The run report (`RUN-REPORT.md`): the status, a table of batches and packages (result, commit, model, effort,
duration, queue wait, tokens, cost, peak memory, failure point), totals per model, every package and
integration report, warnings, an "Outcome" block (resumes, failed integrations, pauses, pressure stops, the pull
request and its merge), and what is left to do, with commands.

A package report is read in any wrapping; one that cannot be read leaves the package `left` at stage `report` with its branch kept. A package left at stage
`stalled`, `ceiling`, `oom` or `stopped` has its work saved as a checkpoint commit: **resume it** with
`wave_resume`; it continues from its branch and does not redo committed steps. Do not restart it or discard its
branch. The report format:

```
PACKAGE: <id> <title>
STATUS: done | stopped | question
COMMIT: <hash or none>
BUILT: <what was built>
CHECKS: <each check and its result>
READINGS: <decisions taken and why>
integration: <changes needed in files the package does not own>
wiring: <a note for the last batch, when there is one>
DEFERRED: <left for later>
QUESTIONS FOR A PERSON: <or none>
STOP REASON: <only if stopped>
QUESTION: <only if question>
DEFAULT: <only if question>
```

Say when a cost is partial (a killed session's figure reads "(partial)"); do not round that away.

When you summarise a run, give the status, which packages are done or stopped and why, the questions for a
person, and the next step. For a stopped run, begin with the triage kind and next step (above).

## Never

- Never merge a pull request or push to the base branch yourself. Only `wave_land` merges, and only what a
  person reviewed; never call it to get a pull request merged that nobody has looked at, and never answer a
  review (`/land`, `/hold`, an approval) on the user's behalf. Pass `reviewed` to `wave_land` only when the
  user said in this conversation that they reviewed those pull requests. Never suggest administrator rights or
  a forced push, or call a local-checks merge one that passed CI.
- Never create a ticket with `merge: true`, or add the merge label, unless the user said in this conversation
  that wavego may merge it. Never answer a ticket's question on the issue for the user, and never label someone
  else's issue as a ticket: the label is the user's decision.
- Never start a run in a repository that `wave_projects` does not list, nor ask the user to allow one to get past a
  refusal; that is their decision (`wavego allow`).
- Never write a plan folder into a repository: submit it with `wave_plan`, and never copy a stored plan into a checkout.
- Never start a plan before the owner said to. Never commit, stash or discard the user's files to get past a refusal. Never replace an unfinished run: resume or stop it first.
- Never edit or re-put a plan to remove a hold, and never release one on your own: `unhold` is the way, after the owner says so.
- Never create a flow the owner did not ask for, or answer its question.
- Never start a plan twice, or a second run where `after` is meant.
- Never roll back, purge, or change the allow list, budget or config through a chat; those are the user's.
- Never ask for transcripts or logs through the tools; they return reports.
