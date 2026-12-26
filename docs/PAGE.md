# The web page

`wavego serve` answers a page on `127.0.0.1:7878` (loopback, no sign-in); with `--remote` it also answers paired
phones over TLS ([REMOTE](REMOTE.md)). Navigation: Queue, Flows, Questions (with a badge of how many wait on you),
Tickets, Tests, Overview, Settings, and a "live" mark while something runs. The header shows the build after the name (the full line
`wavego <version> (<revision>, <commit time>)` is its tooltip, and the Settings page shows it). When the
installed binary is newer than the running server, a notice says "A newer wavego is installed; restart
`wavego serve`." Every page refreshes itself, every `serve.refresh_live` (3
seconds) while something runs and every `serve.refresh_idle` (15 seconds) otherwise; `wavego doctor` prints the
address and both periods on its `page` line. Nothing is loaded from another host.

- **Queue** (`/`): first **Now**, a card for each active run with its progress bar, batch, packages done, time so
  far, cost, expected finish, open questions and running sessions, then other sessions (a ticket's planning, a
  triage). While containers are up or waited for, a line such as "Containers: 3 stacks, 7.8 GB, 2 waiting"
  ([services of a check](COMMANDS.md#services-of-a-check)), with who holds what, for how long, testing or idle, and
  who waits and why; a run's [shared services](COMMANDS.md#services-of-a-check) read "shared by 7 packages of
  <run>" (`shared_by` in `/api/queue`). The run page has a line "Shared services: db up for 12 min, 3 databases
  made", and its timeline a thin row for them. Then **Waiting**: runs that wait for another run, and sessions that wait for a place, with why. Then the
  **recent runs**, paged, with a filter box in the language below. "Stored plans" has a folded group per project
  (name, packages, last run, when it was put), those whose last run finished behind a button of their own. The
  memory estimates are folded at the end, grouped by project, with their own filter box.
- **Tickets** (`/tickets`, the data at `/api/tickets`): a line saying how many tickets wait for your answer, then
  the tabs **Open** and **Closed** (merged, dropped, ignored). A row per ticket with its issue and title, state and
  reason, whether the merge label counts, its run and pull request (linked), cost and when it changed, newest change
  first, filters by repository and state, a totals row. With no ticket it says how to turn tickets on
  ([Tickets](tickets.md)).
- **Tests** (`/tests`, `/tests/<run>`, the data at `/api/tests`): recent test runs, each result in words; a test
  run's findings, the worst first, with their evidence. See [Tests](TESTS.md).
- **Flows** (`/flows`, the data at `/api/flows`): the flows of the allowed repositories in two tabs, **Active**
  (running, stopping and stopped) and **Finished** (25 a page). An active flow is a card; a finished one is a line
  with its plans merged, pull requests and when it finished, which opens to its card. `?flow=<id>` shows one flow
  alone, opened, even a removed one. A flow is titled by the name it was given, its plans' titles as small print, or
  without a name by those titles.
  - A card says when a flow that goes on will be done and what it will have cost
    ([When it will be done](FLOWS.md#when-it-will-be-done); JSON `finish` on the flow and on each plan, as
    `wave_flow` `status` gives it), then draws the tree: an SVG the server draws inside the page (no script, no other
    host), a box per plan in columns by depth and a line from each dependency to the plan that waits for it (its
    tooltip is the reason). A box has the plan's name and title, its state as a pill (with packages done while it
    runs) and its run and pull request as links. Above it "N plans, M at once at most"; a graph wider than the page
    scrolls sideways. Stuck plans are listed with their reason and question; the table of plans is under
    **Details**, with the note of a land.
  - **Stop** or **Resume**, and on a running flow **Add plans** (stored plans added at its end), are each asked once.
    A flow that is neither running nor stopping has **Remove** ([Removing](#removing)).
  - **Start a flow**, behind its button: a repository, its stored plans without an unfinished run as checkboxes put
    in order with up and down buttons (those that already ran behind a button of their own), a name (optional) and
    the flow-branch box. **Preview lanes** shows what each plan waits for and why, the shared-file notes ("also
    changes docs/COMMANDS.md with v2.18 (merged at its land)"; JSON `shared: [{plan, notes}]`), each plan's estimate
    and the flow's, and writes nothing. **Start** is the owner's blessing and is asked once.

  The data of `/api/flows`: `tab`, `tabs`, `pager`, `removed` and the rows (`at_once`, `can_add`, `add_plans`); the
  preview answer has `graph` (the SVG) and `at_once`. `POST /api/flows` takes `preview`, `start`, `stop`, `resume`
  or `add` (`flow`, `plans`, `confirm`). See [Flows](FLOWS.md). Without flows wired in, the page says they are not
  available.
- **Questions** (`/questions`, the data at `/api/questions`): the open questions in two groups, "Waiting on you"
  (package, ticket, stopped-run and flow questions, a card each) and "To review" (defaults from reports, a folded group
  per run, newest run first, with **Confirm all** and **Remove all**), each with its project, its
  run or issue (linked), package, when it was asked, the text (shown as text, never as HTML), the default where
  there is one and, for a stopped run, triage's cause and next step. Each has an answer box: **Send** for a package
  or a ticket, **Resume with this note** for a stopped run,
  **Retry the land** and **Skip the plan** for a flow question, with a field "Note for the fix session (optional)"
  that Retry sends as the land's note and Skip ignores ([Flows](FLOWS.md)), **Confirm** and **Overrule** (with text) for a default.
  Ctrl+Enter sends (on a default it overrules). `?run=<id>` and `?kind=<kind>` narrow the list, `?all=1` adds older
  ones, `?part=list` answers only the two groups as a fragment. The run page shows its run's questions with the same
  boxes, and so does the Tickets page for ticket questions. An answer posts `{text, verdict}` to
  `/api/questions/<id>/answer` with the page's token, accepted only from the page itself; the line under the box is
  what answering did, or the refusal. **Remove old ones** takes the ticket and stopped-run questions asked more than
  3 days ago off the board. Confirm all posts `{ids}` to `/api/questions/confirm`. The kinds and what answering each does: [Commands](COMMANDS.md#questions).
- **Run** and **package** pages: batches and packages with model, effort, services and memory class (sortable by
  cost and duration), each package's report, tool calls, checks with their logs, memory estimate and peak, and
  transcript. The run page has a "Plan" section (where the plan came from, its files as text, a link from each
  package to its section) and shows carried notes under the batch they came from. After a run that had triage, a
  "Triage" block gives its diagnosis.
- **Graph**, on the run page above the timeline, for a run whose plan has an `after` column (a run with batches has
  none): a box per package with its id, title and state, and a line from each package to those that wait on it. Grey:
  waiting; blue: running; green: merged; a green outline: done, waiting for its merge; red: stuck (left, failed or
  interrupted); amber: asking you; "on hold" has a look of its own. A box others wait on says "holds up 6". The longest
  chain left, by estimated time, is drawn stronger. A tooltip says what a package waits on or why it is stuck; a click
  opens it. With more than 40 packages the titles are only in the tooltips. The table below then has one heading,
  "Packages", a column "Waits on", and rows for the join sessions ("join 1") and the finishing session ("finish").
- **Stop and resume**, on the run page: an active run has **Drain** (running sessions finish, nothing new starts)
  and **Stop now**; a stopped or interrupted plan run has **Resume**; a waiting run has **Cancel**. Each asks once,
  in the page, saying what will happen, and does nothing without the second click. The answer is the new status,
  or the reason it was refused (for example a run at its budget, or a dirty checkout). They post to
  `/api/runs/<id>/stop`, `/api/runs/<id>/resume` and `/api/runs/<id>/cancel`, accepted only from the page itself,
  and run the same `wavego stop` and `wavego resume --detach` as the chat tools. Besides these and answering
  questions, the page starts nothing: it never offers a
  rollback, a land, a start of a plan or a change of the allow list.
- **Timeline**, on the run page above the packages (a stretch in which nothing works, such as queued,
  paused or stopped time, longer than 10 minutes and than a tenth of the wall time, is cut out of the axis and drawn
  as a hatched break): one row per package and integration in batch order (in a graph run also "join 1", "join 2" and "finish"), with
  bars for queued, running, checking (each `wavego check` with its slot wait, over the running bar; a failed
  check in the failed colour) and paused time; each bar's title gives its state, start and duration. Above it:
  wall time, session time, the speed-up (session time over wall time) and the most sessions at once. Drawn by
  the server as SVG (`/runs/<id>/timeline`; the data at `/api/runs/<id>/timeline`). Older runs show what their
  events give and say what is missing. A thin line under a bar is the package's wait for containers or the time
  its stack was up; the run page also says which package waits for containers now.
- **Forecast**, beside the timeline while a run is active: the expected finish and cost, each with a low and a
  high value, from the medians and quartiles of ended packages of the same project (same model, effort and
  memory class in the last 90 days, else any), laid over the run's lanes batch by batch, or for a graph run by what waits on what. It is recomputed at
  every request from what is left now: ended packages count as they ended, a running package counts its median
  minus the time it has run (past its median: its third quartile minus the time run), and the finish is now plus
  that, never a time in the past; when the sum gives one, the finish is now plus one minute and it says "overdue". It says how many past
  packages it rests on, and says why when it has fewer than 3.
- **Compare** (`/compare?a=<run>&b=<run>`, linked from the run page): two pickers of recent runs with a filter
  box, the totals side by side with the difference (status, wall and session time, cost, tokens, cache share,
  packages done and not, resumes, highest peak), then the packages matched by id with model, effort, duration,
  cost and result, and those only in one run.
- **Overview** (`/overview`): what the runs of a time range cost and where the time went. Summary cards (runs,
  packages finished, failure rate, cost, tokens, session hours, cost per merged pull request, queue wait,
  memory peak), each against the period before; charts of cost by project, packages finished and not, tokens
  by model, time by tool and in checks, the slowest and most failing checks, the most expensive packages,
  estimated against measured memory, queue wait and outcomes; the insights: forecast against actual cost and
  duration (a card with the median error), why runs stop (count, cost and time by cause), the cost of rework
  (sessions that did not end their package), how parallel runs were (a card with the mean speed-up) and the
  share of input tokens read from cache; models by type and context per turn (below); and the runs of the
  range. Every chart has its
  numbers in a table ("Chart | Table" in its card) and, where it ranks, a "Top 5 | 10 | 25". Clicking a time bucket narrows the range to it;
  clicking a project, model or package adds it to the filter; the trail at the top leads back. The old
  `/graphs` and `/weekly` addresses lead here (a `project=` becomes a filter term).
- **Total rows**: every table of runs or packages (Queue, Overview, run page, a land's pull requests, Compare's
  "only in" tables) ends with a bold "Total" row: the sums of its cost, tokens and time and the counts of what
  was done (the run page's peak is the highest, not a sum). It counts every row the filter matches, not only
  the page shown: "Total of 37 runs (this page: 25)". A cost with partial figures says "$41.20 (2 partial)".
- **Page size**: under every paged table, "Rows: 10 · 25 · 50 · 100" with the current one marked, then
  "1–25 of 37" and the page links. The size is in the address (`per`, or `per_<table>` where a page has
  several, such as `/?per_recent=10`) and the browser remembers it per table; the address wins. They are plain
  links, so they work with the script off. A table smaller than 10 rows shows no pager.
- **Progress reports** (`/reports`, the data at `/api/reports`, linked from the top of the Overview): the kept
  reports of every project, newest first, each with whether its story is written, packages done and cost. A report
  (`/reports/<project>/<id>`) is a page of its own: the numbers against the period before, charts, the story, and
  what runs, waits on you and was merged. Make one with `wavego progress <project>`
  ([Commands](COMMANDS.md#progress-reports)) or in the chat (`wave_progress`).
- **Removed** (`/removed`, the data at `/api/removed`): see [Removing](#removing).
- **Settings** (`/settings`): a jump list to its groups, and every setting with its value, its default and what it
  means. The tuning values
  can be changed there; the rest is shown with the command or file that changes it (see below).
- **Containers**, on run and package pages: the containers of a package's worktree with state, health,
  restarts, exit code and memory, and a container's last 300 lines of log (up to 2,000) with the error lines
  marked and an "errors only" view. Read only: nothing is started, stopped or removed from the page. When a
  package ends left, failed or interrupted, the last 500 lines of each of its containers' logs are saved in
  the package folder before the containers are stopped, so the panel still shows them, marked "saved when the
  package stopped". Without Docker the panel says so.

### Removing

**Remove** takes a run, a flow, a stored plan, a ticket or a question off the board. It deletes nothing: no file,
branch, pull request or issue, and the Overview and every total still count it. The mark is kept in
`$WAVEGO_HOME/hidden.json`. The button is on a list's rows and on the run's page; rows with a checkbox can be picked
and removed together; a removed row offers **Undo** for a few seconds. Only what is not active can be removed: not a
running, draining or waiting run, a running or stopping flow, a plan with such a run, a ticket that is running or
merging, or a question a package or a flow waits on. A removed thing that becomes active again shows by itself, and
so does a plan put again. A removed run's questions leave the Questions page too. Under a list, "N removed" leads to
the **Removed** page: a tab per kind, when each was removed and from where (this page or chat), **Restore** and
**Restore all**. Both post `{action, items}` to `/api/hidden` (`hide` or `restore`, at most 500 items), accepted only
from the page itself. In the chat it is `wave_tidy`. Removing needs the script.

### The Overview's layout

- **Filter bar**: one row under the title, sticking to the top when the page scrolls, with the trail (all
  time › last 7 days) above it. Each term of the filter is a chip in the field (`not status: stopped` for a
  left-out one); typing suggests the keys, then after a key and a colon its values with their counts. Enter
  or a click adds a chip, Backspace in an empty field removes the last one, a click on a chip leaves it out or
  removes it, and a term the server does not understand shows as a red chip with the reason as its title.
  Then the range as a segmented control (24h, 7d, 30d, 90d, All, and Custom with two dates and "Show"), the
  steps (Auto, Hours, Days, Weeks), "Views" (the saved views, × to remove one, and "Save current view…" at the
  bottom) and "?" for the syntax below.
- **Side panel**: 280 px wide beside the charts, with its own scroll; a button in the bar shows or hides it,
  and the browser remembers which. Below 1100 px it opens over the page as a drawer. At its top the active
  filters as chips and "Clear all"; then one section per key (project, model, type, status, kind, memory
  class, pull request, outcome) that opens and closes, each value with its count in the range and the other
  filters, a colour dot for a project and an "only" link that keeps just that value. A key with more than 8
  values shows 8 and "Show all" with a search field; values with no runs are dimmed and last.
- **Chart cards**: the summary cards five to a row on a wide screen, each with its value large, the change
  as a small pill (red when worse, green when better, grey without a direction) and the details in its title.
  The charts are cards three to a row from 1400 px, two from 900 px and one below, each with its legend at
  the top right and "Chart | Table" in its head (the browser remembers the choice per chart). Count axes have
  whole-number ticks; money, time and tokens name their unit once in the axis title.

Every control has a label and works with the keyboard. The address stays the one source of truth: every
control only rewrites `q`, `range`, `from`, `to` and `bucket`, and with the script off the page shows a plain
filter field, the range and step links, the saved views' links and the chips as links, which all still work.
Tables share one style on every page: a sticky header, a faint stripe, numbers right-aligned, long ids cut
with … and their full text as a title.

### Models by type, context per turn

Two insights say whether a plan chose its models and sizes well. Both need packages run by this version: older
history has no turns or type, and is counted as unknown in the chart's note.

- **Models by type**: per model and package type (the `type` column of RUN.tsv), the packages, the share
  finished on the first session (no resume, no failed check, report `done`), the mean and median cost, the mean
  duration and the mean turns. A row with fewer than 5 packages is marked "few": read it with care. A smaller
  model is worth it for a type where it finishes first time about as often as the default for less money; when
  its first-time share is clearly lower, the resumes and fixes cost more than it saved.
- **Context per turn**: for the most expensive packages of the range, their turns, context per turn (cache read
  plus input tokens, divided by turns) and cost; cards give the median context per turn (tokens) and the median
  turns. A session costs its turns times the context it carries: many turns mean a package too big or a brief
  that left it searching; a large context per turn means it read or was given too much.
- **Turns against budget**, in the same section: a horizontal bar chart of the 15 packages of the range most over
  their turn budget, the budget as a mark on each bar, with a card "Packages over budget" (count and share of the
  range's packages). Packages with no recorded budget are left out.
- **Inlined and never used**, per project (use the project filter): a table of the files the briefs inlined that
  the sessions never referred to later: file, times inlined, times unused in the range, the top 15 by unused count.
  A file that is unused every time should get a line range in the Reads line, or go.

### Budget, cache and unused files on the run and package pages

- **Run page**, package rows: `turns 52 / budget 40`, red when the turns are over budget times
  `run.turn_budget_margin`, marked "wrapped up" when wavego asked the session to wrap up. Per batch, the **cache
  share**: cache-read input tokens over all input tokens (input, cache creation and cache read) of the batch's
  package sessions, as a percentage. The run's total of inlined files never used, in KB.
- **Package page**: the turn budget and its source (column, header, estimate or default) and the wrap-up time, if
  any, beside Turns; "Inlined and never used", each file with its size. A file counts as used when a tool call of
  the session (or its resumes) names its path or the report does.

### Range and filter

The Overview obeys one range and one filter, both in the address, so a view can be bookmarked and shared:
`range=24h|7d|30d|90d|all` (default `7d`) or `from=` and `to=` dates, and `bucket=auto|hour|day|week` (the plural `hours|days|weeks` is read as the singular; the links the
page writes keep the singular). The
filter (`q=`) can be typed or clicked together in the side panel; both only rewrite the address. It is
space-separated terms:

| Term | Meaning |
|---|---|
| `project:example-app` | runs of that project; `project:example-app,other-app` either of them |
| `-status:finished` | a leading `-` leaves those out |
| `model:opus` | a part of the model name is enough |
| `effort:high`, `plan:docs/demo`, `pkg:1.2` | effort, plan folder, package |
| `type:docs` | the package's type from RUN.tsv; `type:none` for packages without one |
| `status:stopped` | `finished`, `stopped`, `interrupted`, `cancelled` or `running` |
| `kind:land` | `plan`, `land`, or `integration`: the runs that have an integration session (`type:integration`, its old form, still reads) |
| `class:bare` | memory class: `bare`, `stack` or `svc` |
| `pr:merged` | `merged`, `open` or `none` |
| `outcome:resumed` | `resumed`, `pressure`, `uncapped` or `ratelimited` |
| `demo` | a word without a key matches the run id, the plan folder and the plan title; quotes keep spaces |

For example `/overview?range=30d&q=project:example-app model:opus -status:finished` shows the last 30 days of
`example-app` runs with an Opus model that did not finish. An unknown key or value shows as a red chip (and under the plain field) and
that term is ignored; the rest still applies. Switching a project off in a legend adds `-project:` to the filter.

### Saved views

Views › "Save current view…", in the filter bar of the Overview, keeps what the page shows (filter, range and bucket)
under a name of up to 40 characters. The saved views are listed under "Views" in the bar, the current one
marked, each with × to remove it. Saving under an existing name asks first ("Replace it" or "Keep it"), then
replaces that view. At most 50 are kept, in
`$WAVEGO_HOME/views.json`. A view's link is an ordinary Overview address, so it also works as a bookmark. The
`/api/views` lists them; saving posts to the same address and removing to `/api/views/remove`, both accepted only
from the page itself.

### Settings from the page

Changeable on the Settings page: `memory.max_sessions`, `run.max`, `memory.reserve`, `memory.default_estimate`,
`memory.bare_estimate`, `memory.floor`, `memory.require_cap`, `run.timeout`, `run.stall_timeout`, `run.budget`,
`run.inline_file`, `run.inline_total`, `notify.desktop`, `notify.questions`, `serve.refresh_live`, `serve.refresh_idle`, `check.max`, `check.nice`, `check.procs`, `land.merge`, `land.rounds`, `land.ci_timeout`,
`land.keep_going_billing`, `land.copilot_wait`, `land.local_timeout`, `land.delete_branch`, `triage.mode`, `triage.timeout`,
`run.model`, `run.effort`, `run.cache` and `models.by_repo`. A value outside its bounds is refused with the reason. A change rewrites only that key in
the config file, every other line and comment kept, and is checked to load before it replaces the file. Only
the page `wavego serve` served can write: each write carries a token made when serve starts.

A running run picks a change up without a restart: before each admission and each memory sample its supervisor
looks at the config file, and applies the memory values and `max_sessions` at once, `run.max` when the run got
no `--max`, the timeouts to sessions that start later, and `run.budget` when neither `--budget` nor the plan set
one. The run's events show one `settings.changed` with the keys. `run.cache` applies to runs started or resumed
afterwards.

What stays in the terminal or the config file: `mcp.allow_repos` and `mcp.allow_parents` (`wavego allow`),
`notify.command`, `triage.max_turns`, `purge.*`, `retention.*`, `run.path` (`wavego path`), `land.reviewers` and
`serve.addr` (`--addr`).

### On a phone

Below 700 px the page fits a phone: the navigation becomes a row that scrolls sideways; tables show their first
columns and scroll sideways; the Overview's side panel opens as the existing drawer; charts take the full width;
buttons and fields are at least 44 px high. Queue, run, package, Questions, Flows and Overview are checked at 390 px.
While the remote listener is on, the header shows "remote on" on both listeners.

### Pair a phone and the paired devices (Settings)

On the loopback page only, Settings has a "Pair a phone" box: **Pair** makes a code (single use, 10 minutes) and
shows the QR code of `https://<public>/pair#<code>`, the address as text and the certificate's SHA-256 fingerprint
to compare. The fingerprint and expiry are shown there too. Under it the paired devices are listed with name,
paired, last seen and **Remove**, which ends that device at once. The data: `POST /api/pair` answers `url`, `qr`,
`fingerprint`, `expires` and `expires_text`; `POST /api/devices/remove` takes `name`; both are accepted only from
the page itself. The phone's listener never serves these boxes. From a phone the page can stop and resume runs and
answer questions, but never start a plan, land, roll back or change the allow list, on either listener. See
[REMOTE](REMOTE.md).

### API routes

Every route answers JSON. A request under `/api/` that no route matches answers 404 with
`{"error": "no API route <METHOD> <path>; ..."}`; a known path with another method answers 405 with an `Allow`
header. The writes (`POST`) are accepted only from the page itself; a `POST` body over its limit answers 413 with the limit in KB.

| Method | Path | What |
|---|---|---|
| GET | `/api/queue` | the Queue |
| GET | `/api/runs/<id>` | a run |
| GET | `/api/runs/<id>/timeline` | a run's timeline |
| GET | `/api/runs/<id>/<pkg>` | a package |
| GET | `/api/runs/<id>/<pkg>/containers` | a package's containers |
| GET | `/api/runs/<id>/<pkg>/containers/<service>/logs` | a container's log |
| POST | `/api/runs/<id>/stop`, `/resume`, `/cancel` | stop, resume or cancel a run (404 for an unknown run) |
| GET | `/api/compare` | Compare |
| GET | `/api/overview` | the Overview |
| GET | `/api/tickets` | Tickets |
| GET | `/api/tests`, `/api/tests/<id>` | test runs, a test run |
| GET, POST | `/api/settings` | Settings |
| POST | `/api/pair`, `/api/devices/remove` | pair a phone, remove a device (loopback only) |
| GET, POST | `/api/views` | saved views (checked as the Overview's parameters) |
| POST | `/api/views/remove` | remove a saved view |
| GET | `/api/questions` | Questions |
| POST | `/api/questions/confirm` | confirm several defaults |
| GET | `/api/removed` | what was removed from the board |
| POST | `/api/hidden` | remove from the board, or restore |
| GET | `/api/reports` | the progress reports |
| POST | `/api/questions/<id>/answer` | answer a question |
| GET, POST | `/api/flows` | flows, and preview, start, stop, resume or add |
