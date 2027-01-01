# How wavego works, and why

This is the design as built: what a run does, where its state lives, and the decisions behind it. The plan
format is in [PLAN_FORMAT.md](PLAN_FORMAT.md), the MCP server in [MCP.md](MCP.md), the commands in the
[README](../README.md). Facts about the `claude` command are only in `CLAUDE_CLI.md` and the samples it names.

## Decisions

| Decision | Why |
|---|---|
| Headless only. wavego starts and owns every session process; no terminal tabs, no remote control. | A run goes on overnight with nobody present; a process wavego owns can be timed out, capped and resumed. |
| wavego writes the prompt. Each session gets a brief built from its own section of the plan plus shared rules. | A session reads only what its package needs; the plan stays the one source. |
| Nothing wavego produces lives in a checkout. Every run has its own id and folder in one store. | A report written into a checkout once stopped a run; runs of one plan must never share files. |
| Checks run through `wavego check`: one line when they pass, the tail and a log path when they fail. | Full check output fills a session's context for nothing. |
| `wavego check` takes one of `check.max` machine-wide slots, runs at niceness `check.nice` and holds Go commands to `check.procs` cores. A wait for a slot is recorded and never fails a check. | Parallel packages each running the whole suite took the machine away from the sessions, and end-to-end tests failed under that load. |
| `wavego check` runs its command in its own systemd user scope with a memory cap (`check.memory`, default 4G; `--mem`, `WAVEGO_CHECK_MEM`, a plan's `# check-mem:`), outside the session's scope. The cap is lowered to what is free beside `memory.reserve`, not below 2G. A check killed at the cap fails with a line that says so; without scopes it runs uncapped with a warning in its log. A check without a cap of its own stays under the session's cap, and says so on its output. | A runaway test once used gigabytes and the kernel killed the whole session that ran it; now only the check dies, and the session reads why. |
| One machine-wide queue. A session starts only when its estimated memory fits; each session has a hard cap. | Several runs on one machine must not run it out of memory. |
| A plan can be a graph: a package starts when what it waits on is merged, the longest chain first by estimated time. | A batch waits for its slowest package and then for a merge session, and most of the machine is idle meanwhile. |
| In a graph run wavego merges in code; a session starts only for a conflict, a red merge check or a note that something about to start needs. | Most merges need no judgement, and a session for each would cost money and hold up what waits. |
| A blocked ticket follows its run once a person resumes it, to `running` or `review`; it never resumes a run itself. | The pull request of a resumed run was open while its ticket stayed blocked, so the merge step never ran. |
| A ticket's run that waits for no other is cut from the remote's base commit, else, with a line in the poll's log, from the local base. | A local base days behind gave pull requests that conflicted with merged work. |
| Ctrl-C once drains; twice stops everything and keeps the worktrees. | Stopping must never lose work. |
| `wavego rollback` puts the feature branch back to before an integration, only on explicit command. | An integration that went wrong is undone without hand-written git. |
| wavego has no built-in model or effort. Without a setting it passes neither and the CLI decides. | A default that names a model goes stale and costs money nobody chose to spend. |
| Models are named by alias, and what a plan names wins over the project's setting, then the machine's ([order](SETTINGS.md#models-by-project)). | An alias follows the newest version; a plan names a model only where a package needs it. |
| Pull requests are opened by wavego, with GitHub Copilot requested as reviewer; a run never merges. | A person reads every change before it lands. |
| `wavego land` merges only what a reviewer answered, and does exactly what the review asked: approve merges, comments are fixed then merged, a change request is fixed and waits for the reviewer. The same answers can be given as `/land`, nothing, or `/hold` in a comment. | A person reviews first; GitHub does not let an author approve their own pull request, so a word in a comment must do. |
| A land never merges with a failing or pending check, a conflict or an unanswered comment, never forces a push and never uses administrator rights. | Landing is only worth automating if it can be left alone. |
| A package says which containers it may start (`services`), and they have a lease of their own, held from the check that needs them until they are idle. | A package needs its database for minutes; holding the stack's memory for the whole session let few packages fit. |
| `wavego check` does not guess that a command needs a service; the session passes `--services`. | A guess would start a stack for the wrong command, or miss one silently; a test that cannot connect says so. |
| `run --prepare` makes the branch and commits the plan folder alone, and refuses when anything else is uncommitted. | A chat that wrote a plan can start it without a terminal, and nothing but the plan is ever committed for you. |
| The MCP server serves only the repositories in an allow list (edited with `wavego allow`, never through the server), has no rollback and returns no transcript. | A chat may start work, not undo it or read every session. |
| The only dependency is cobra. No database, no MCP SDK, no TOML library. | Less to build, to update and to trust. |
| Sessions start without the user's MCP servers unless the plan asks. | Fewer tools in every session's context; nothing private leaks into a package by accident. |
| A finished run is purged at once; a stopped one is never purged. | What is no longer needed goes; what resume needs stays. |
| On a rate limit the whole machine's queue pauses; the sessions it hit are resumed once, by themselves. | A limit that resets is not a failure, and starting more sessions only hits it again. |
| A run can wait for another run (`--after`); if the earlier one does not finish, the later one is cancelled. | Plans that build on each other can be queued for the night without starting on half-done work. |
| Every session's memory is measured, with or without a scope; a session without a cap is said to be uncapped, never silently. | A run started from a desktop application once recorded no peak and ran uncapped without a word; an estimate learned from nothing is no estimate. |
| Below `memory.floor` the youngest session on the machine (any run or land, never an integration) is stopped through a request in the shared queue; a package is put back in the queue. | Losing one session's last minutes is cheaper than the kernel's OOM killer choosing for you. |
| A plan can live in wavego's store, outside any repository. | A plan is working material: it need not be committed, purged or seen by the repository's readers. |
| A run that ends badly gets one read-only triage session that writes a diagnosis and changes nothing. | The owner reads a cause and a next step in place of logs, and still decides what to do. |
| Removing something from the board is a mark in `hidden.json`, never a deletion; what is active cannot be removed, and every number still counts what is marked. | A board full of old runs hides what matters, and history that can be deleted by a click cannot be trusted. |
| The pictures of `wave_look` come from a page server of their own, on a free loopback port, that refuses every write. | A browser that only takes a picture needs no way to act, and the owner's page need not be running. |
| The page can stop, resume, cancel and answer questions; it never starts a plan, lands or rolls back. | What is safe to undo may be a click away; the rest stays in the terminal. |
| The packages of a run can share a compose server, as `.wavego/services.conf` of the repository says; wavego knows no database. | One server per run costs a fraction of one per package, and only the repository knows how to keep packages apart. |
| A session may end with a question when the choice is the owner's and a wrong guess would waste most of its work. It waits without a timeout and holds no memory; the answer resumes the same session. | A wrong guess costs a whole package, while a waiting worktree costs nothing and the session still has its context. |
| A budget drains a run; it never kills a session. | Spending stops at a known point and the work done so far is kept and resumable. |
| A run that ends or needs a person sends a notification; a failed notification is never a failed run. | Nobody watches an overnight run; a notification is a convenience, not part of the work. |

## Where things live

```
$WAVEGO_HOME                      default ~/.local/share/wavego (tests always set it)
  history.jsonl                   one summary line per ended run, its title included; the Overview reads it
  hidden.json, hidden.lock        what the owner removed from the board
  projects.json                   project names
  views.json                      the saved views of the Overview
  projects/<project>/plans/       the plan store (below)
  projects/<project>/reports/     the last 20 progress reports: <id>.json, <id>.html
  queue.json, queue.lock          the machine-wide queue: leases, measured peaks, a pause
  projects/<project>/runs/<run-id>/
    run.json                      the run's frozen inputs
    events.jsonl                  append-only; the truth about this run
    supervisor.log                wavego's own log for this run
    RUN-REPORT.md
    triage.md  triage-brief.md  triage.jsonl   a run that had triage
    answers.jsonl                 the owner's answers to the run's questions
    answers/<pkg>.md              an answer not picked up yet; answers/done/<pkg>-<n>.md once it is
    notes/resume-<n>.md           the owner's notes to resumes
    packages/<pkg>/
      brief.md  prompt.txt        what the session was given
      report.md  result.json      results
      stream.jsonl  stderr.log    the transcript and raw output
      mem.jsonl                   memory samples
      checks/<n>-<slug>.log       full output of every `wavego check`
      shared.json                 what the package has in the shared services
      containers/                 a package that did not end done: containers.json and <service>.log
      config.toml                 the session's own copy of the settings
    batches/<n>/
      prompt.md  report.md  stream.jsonl  stderr.log  pre-head
      joins/<k>/                  a graph run's join session k: the same files, and notes.txt, the notes it was given
    shared/                       shared services: state.json, locks, wavego-shared.compose.yaml
    strays/                       files a session left in the run checkout
    plan/                         a stored plan's copy, from the start; a repository plan folder, after the purge
~/.config/wavego/config.toml      optional; every key has a default; the Settings page writes tuning keys
<repo>/.git/wavego/<prefix>/      the active run id and a lock; nothing else
```

- `<project>` is the repository's folder name; a second repository with the same name gets `-<4 hex>` of its
  path. `<run-id>` is `<prefix>-<YYYYMMDD>-<HHMMSS>`.
- The working tree of a repository is never written by wavego. Worktrees are siblings of the main checkout:
  `../<repo>-<prefix>-<pkg>` on branch `wt/<prefix>/<pkg>`, and the run checkout `../<repo>-<prefix>-run`.
- The store is plain files. `queue.json` is read and written only under an exclusive lock on `queue.lock`; a
  file that cannot be parsed is moved aside and a new one started. No reader loads a whole transcript into
  memory.

## The plan store

A plan is read through one interface whether it is a folder of the repository or a stored plan. The store
(`internal/planstore`) is plain files:

```
projects/<project>/plans/<name>/       the plan's files, as a plan folder holds them
projects/<project>/plans/<name>.prev/  the version before the last put
projects/<project>/plans/.put-*        a plan being written
projects/<project>/plans/.lock         taken shared to read, exclusive to change
```

- **Put** (`wavego plan put`, `wave_plan`) checks the whole plan first and stores nothing when anything is wrong.
  It writes a temporary folder, renames the current plan to `<name>.prev` and the temporary folder into place. A
  read at the same time gets the plan before or after, never a mix.
- **Repair.** A process killed between those renames leaves no `<name>`. When the store is next opened, a missing
  plan whose `.prev` exists is put back and temporary folders are removed, each with a warning; a healthy store is
  not touched. This is why a name ending in `.prev` or starting with `.put-` is refused.
- **Frozen into the run.** A run copies the plan to `plan/` in its folder at the start and reads only that copy, so
  a later put changes nothing; `resume --reload-plan` takes the stored plan again. Nothing of a stored plan is
  written into a checkout, so it is never committed or purged from a branch, and a package's report is the only
  record of its progress.
- **Removal.** `wavego plan remove` is refused while a run of the plan is active or waiting; `wavego gc` removes a
  plan `retention.plans` after its last run ended.

## A run

### Preconditions

No precondition on the owner's checkout: any branch, a detached HEAD, uncommitted or untracked files, a merge in
progress. wavego may be started from the main checkout or any worktree of the repository; it resolves the main
checkout from the git common dir, and that stays the repository's identity (store keys, `mcp.allow_repos`, the
project name). Every named package has a row and a section (`INTEGRATE.md` is optional: without it the built-in prompt runs). One active run per
prefix per repository: a second one is refused and names `resume` and `stop`; `--replace` starts anyway and
leaves the old run as it is. Several runs of different prefixes in one repository may run at the same time; they
share the machine queue. A held package stops the run before its batch (in a graph run it holds up only what waits on it), unless `--unhold`.

**The run checkout.** A run never switches, commits in or moves files out of the owner's folder. Every git
operation of a run happens in its own checkout, `../<repo>-<prefix>-run` beside the main checkout: a linked
worktree on the feature branch (`feat/<prefix>`, or the branch a chained run names), created when the run starts
(or when the waiting run's wait ends) and reused when it is a worktree of the repository on that branch; a folder
at the path that is not refuses the start, naming it. A feature branch that does not exist is made from the plan's
`# base:` branch, not from what the main checkout has checked out. When the branch is already checked out in the
main checkout and that is clean, the run uses it as its run checkout (the first line says so); with changes, or in
another worktree that is not wavego's, the start is refused naming the folder and saying to switch it to another
branch. Event `run.checkout` {path, created, shared} follows `run.started`; the run page and the report show the
path. At the end a finished run whose run checkout is clean removes it and its compose projects; a stopped,
failed or interrupted run keeps it (resume and rollback use it) with its containers stopped. A shared main
checkout is never removed, and the branch stays in every case. `--dry-run` says which checkout the run would use
and whether it would make the branch.

A plan folder in the repository is read from the main checkout's working tree, committed or not. With `--prepare`
(and `wave_start` with `prepare`): when the folder is not committed on the feature branch, wavego copies it into
the run checkout and commits it there alone as `<prefix>(plan): <title>`. The main checkout is not changed: its
copy of the folder stays as it was, and the first output line says so. Other uncommitted files of the main
checkout do not refuse a prepare. Without `--prepare` a repository plan must be committed on the feature branch.
It never merges, pushes, stashes or discards anything; with `--dry-run` it only prints what it would do. A plan
that builds on an earlier unmerged one names that branch in `# base:`, or uses `--after`.

### Batches

Batches run in order. A batch starts only when the one before it is integrated, and its worktrees branch from the
feature branch as the previous integration left it. After every integration wavego reads RUN.tsv again: batches
that have not started may have changed; a change to a started batch stops the run.

This holds for a plan with `# batch:` lines. A plan with an `after` column runs as a graph:

### Graph runs

Inside, a graph run is one batch, number 1, with every package in it, so events, folders and pages that know batches
keep working (`internal/sched/graph.go`, `join.go`, `resume_graph.go`; the graph itself is `internal/graph`).

**Starting.** A package is ready when everything in its `after` is merged. Its worktree is made from the feature
branch at that moment, as the last checked merge left it; that commit is its base (`pkg.worktree` has `base`), and its verdict is judged against it. Among
the ready packages the one with the highest score starts first:

- Score = the package's own estimated time plus the longest sum of estimates along what waits on it: time, never the
  number of packages. Equal scores go in the plan's order.
- An estimate is the median of the project's past packages with the same model, effort and type in the last 90 days,
  else of all projects' with the same model and type, else the median of the plan's other packages, else 10 minutes.
  One past package is enough (`internal/startorder`).
- Scores are computed again each time packages are started, and the run's own ended packages count as samples.
- In the machine's queue the waiting requests of one run stand in the order of their scores, a join or finishing
  session before its packages. A request never passes an older one of another run that way: between runs it stays
  first come, first served.

Sessions at once, memory, pauses and drains work as in a batch. A package's brief carries the `wiring:` notes of
everything it waits on, directly or not.

**What holds up what.** A package that ends left or failed, asks a question or is on hold holds up only what waits on
it; the rest goes on. When nothing can start any more the run ends `stopped`, and its reason names each stuck
package and how many it holds up ("nothing more can start: 1.2 left: ... (holds up 3 packages)"); with holds alone it
ends on hold. A question that is all that is left keeps the run active, as with batches.

**Merging.** One merge at a time, in the run checkout. Every package that is done and waiting is taken together and
merged with `--no-ff` in the order they ended, then the plan's `# merge-check:` runs once for all of them, with a
check slot and the memory cap of `wavego check`. Green: each gets `pkg.merged`, and what waited on it may start.

**Join sessions.** A session ("join 1", id `join-1`) starts in the run checkout only when:

- a merge conflicts (`conflict`; wavego aborts that merge and goes on with the others);
- the merge check fails (`check`);
- a package is about to start and something it waits on left an `integration:` note that is not applied (`notes`).

It takes all of that at once: the merges that are left, the log of the failed check and every open note. It ends with
the merge check green and at most one commit beside the merges, and does not run the full check set. Its prompt is
built in and resolves conflicts by the rule of [Integration](#integration). Meanwhile running packages go on, others
that are ready start from the last checked commit, not from merges whose check is open, and those that finish wait for it. A join that stops or fails ends the run with its `STOPPED
FOR:` sentence: nothing more starts, and the run waits for the sessions that are running.

**The finish.** When every package is merged and no note is open, wavego runs the plan's full check set itself. Green:
it writes the short batch report and no session starts. Otherwise, or when it cannot read the full set from the plan
([PLAN_FORMAT.md](PLAN_FORMAT.md#implementation_planmd)), one finishing session ("finish", id `batch-1`) runs in the
place of an integration: it applies the open notes, runs the full check set and writes the batch report. Only then is
the branch pushed and the pull request opened.

**Resume.** Merged packages are left alone; done ones that are not merged are merged first, in the order they ended;
the others go on by the table under [Stop, resume, rollback](#stop-resume-rollback), each against its own base. Notes
no join applied are found again. A merge that a killed wavego left half done is aborted and made again; one left by a
join or finishing session is refused, as are uncommitted files. RUN.tsv may have changed for packages that have not
started: a repository folder is read at each resume, a stored plan with `--reload-plan`. A changed or missing row of a
started package is refused, and so is a change between the two forms of plan.

**Rollback** goes back to the commit before the run; a single join cannot be rolled back.

### A package

1. It is queued in the machine-wide queue with its memory estimate.
2. Once admitted, its worktree is created or reused. Before a run's first batch the Docker containers of idle
   worktrees of the repository are stopped, never removed.
3. The brief and prompt are written and the session starts.
4. When the session ends wavego decides the verdict:
   - **question**: the session ended with `STATUS: question` and at least one question. Its lease is released,
     its containers are stopped, its worktree, branch and session id are kept, `pkg.question` is emitted and the
     owner is notified. Without a `QUESTION:` line the package is stopped, "asked without a question".
   - **done**: the session ended without error, the worktree is on its branch and clean, the branch has a commit
     beyond the batch's starting commit (in a graph run, the package's own base), and the report says `STATUS: done`. The worktree is removed, and so are
     the containers, networks and volumes of its compose projects.
   - **left**: anything else when the session ended by itself. The worktree stays, its containers are stopped,
     and the reason and stage are recorded.
   - **failed**: the session died, was killed, ran out of memory or timed out. Handled as left.
   - **interrupted**: stopped by the second Ctrl-C or `stop --now`.
5. The report is `packages/<pkg>/report.md`; the session is given that absolute path. Without the file the
   session's final message is the report. A report without `STATUS: done` stops the run before integration;
   the other packages of the batch still finish. In a graph run it holds up only what waits on the package.
6. A package in `question` waits for `answers/<pkg>.md`. The supervisor looks every 5 seconds while it has such
   packages, and at each admission. On an answer it emits `pkg.answered`, moves the file to `answers/done/`, queues
   the package again and resumes its session with the answer; that session may ask again. A run whose only
   unfinished work is such packages stays active with no session. A drain picks up no answer. The inbox
   (`internal/questions`) is the one writer of answers, for the CLI, the page and the chat tool; it starts
   `wavego resume --detach` itself when the run has no live supervisor.

### Integration

This is how a batch is merged; for a graph run see [Graph runs](#graph-runs).

When every package of a batch is done, one session runs in the run checkout with the built-in integration prompt
(plus `INTEGRATE_EXTRA.md`), or with the plan's `INTEGRATE.md` in its place; both are optional in every plan.
Above it wavego puts a header with the absolute report paths and, per package, a digest: its `STATUS`, `COMMIT`,
`integration:` and `wiring:` lines and its questions for a person. Before it starts, the feature branch's commit
is written to `batches/<n>/pre-head`, which `rollback` returns to. It succeeded only if the session ended
without error, the batch report says `STATUS: done`, and the run checkout is on the feature branch and clean.
The session resolves a conflict only when both changes are independent lines or the packages' reports or notes say
what the result must be; otherwise it aborts the merge and writes `STOPPED FOR: <one sentence>`, which becomes the
run's reason.
The purge commit of a repository plan is made there too, and its compose projects are those of the run checkout's
own folder.

### The checkouts are guarded

At the start of every batch wavego records the untracked files of the run checkout. Files that appeared while
the packages ran are moved to `strays/` in the run folder and listed as a warning. A tracked file that changed
stops the run before integration. The owner's main checkout (when it is not the run checkout) is only watched:
untracked files that appear while packages run are listed in one warning, never moved, and tracked changes are
not looked at, since the owner may be working there.

### Push and pull requests

Only with a remote `origin`, and never with `--no-push`: the feature branch is pushed after each integration, in a graph run once at the end.
`plan` opens one pull request from the feature branch into the base after the last batch, or, when
`pr.max_lines` is set and the real code is over it, stacked parts `pr/<prefix>/part-<k>` made of whole batches
([LANDING.md](LANDING.md#viewed-marks-and-the-size-limit)); `batch` sets
`pr/<prefix>/batch-<n>` to the feature branch after batch n and opens a stacked pull request per batch. Every
pull request gets a Copilot review request; a failed request is a warning. An open pull request is updated, not
duplicated. wavego never merges and never pushes to the base.

A push that fails opens and updates no pull request: the run ends `stopped` with the reason, and a resume pushes
again. Before a start, in the dry run and at `wavego flow create`, a remote branch `feat/<prefix>` with commits
the run would not push is refused; a remote that cannot be read is only a warning.

### The run report

`RUN-REPORT.md`: the status; a table of batches and packages (result, commit, model, effort, duration, queue
wait, tokens, cost, peak memory, where it failed); totals per model; every package and integration report;
warnings; what is left to do with the exact commands. A foreground run prints it at the end, and copies it to
the clipboard when standard output is a terminal.

## Briefs and prompts

A package's brief is one Markdown file, ordered so that its first part is the same, byte for byte, for every
package of the run (the model's cache is then shared between the sessions). The brief's `SharedBytes` is the
length of that part.

Shared by every package:

1. The built-in runner rules: implement only this package; one commit `<prefix>(<pkg>): <summary>`; a clean
   tree; every check through `wavego check`; never push, pull, merge, rebase, stash, switch or create branches;
   stay inside the worktree; nobody answers, so decide and record; stop instead of committing when a check cannot
   be fixed inside the package or a settled decision would be reopened; the report format. They hold no
   per-package value: they speak of the package, worktree, branch and report named in the header below.
2. `.wavego/RUNNER.md` from the repository, if it exists.
3. "Rules for every package", "Check sets" and "Definition of done" from IMPLEMENTATION_PLAN.md, each up to the
   first package heading inside it.

Per package:

4. The header: package, worktree, branch, report and brief paths; the resume or continue section, the owner's
   note, the services rule and the no-progress rule.
5. The package's own section: the heading that starts with its id and a space, up to the next heading of the
   same or a higher level.
6. The files the package's **Reads** line names, each whole up to `run.inline_file`, else as an outline with
   line ranges, all together up to `run.inline_total`; then the list of what is in the brief, what is an
   outline and what is missing, with "These are in this brief. Do not read them again."
7. The INTERFACES.md sections the package's section names (`INTERFACES.md §N`); when it names none, the list of
   the file's headings.
8. `tickets/<pkg>.md`, `notes/<pkg>.txt` (or the `--notes` file) and the carried `wiring:` notes, when they exist.

The prompt is short: read the brief at its absolute path, do the package, write the report to the absolute
report path. The brief's size is recorded with and without the inlined files (`pkg.queued` carries both); above
`run.brief_warn`, counted without them, a warning names the biggest part and gives the size with them on a
second line. The runner rules also tell the session to batch its steps: independent reads and commands in the
same turn, each file read once. Sessions, checks and integrations get the folders of `run.path` in front of
their PATH.

## Sessions

- One process per session in its own process group, stdin closed, the working folder the worktree (the main
  checkout for integration). The folder of the running wavego binary is first on its `PATH`, so a session can
  always run `wavego check`.
- The command: print mode, stream-JSON output, `--permission-mode auto --permission-prompts none`, the model and
  effort when set, a session id wavego chose, the run's package folder as an extra allowed folder, and with
  `mcp: none` the flag that ignores the configured MCP servers.
- Environment: `WAVEGO_RUN_ID`, `WAVEGO_PKG` (the package id or `batch-<n>`), `WAVEGO_PKG_DIR`,
  `WAVEGO_REPORT`, `WAVEGO_HOME`, and `WAVEGO_CONFIG`: a copy of the owner's config file in the session's own
  folder, made at every start (empty when the owner has none). `wavego check` in the session reads the copy, so
  nothing a session runs can change the owner's settings; the supervisor keeps reading the owner's file.
- Every output line goes to `stream.jsonl` as it arrives and is parsed into events: the session start, each tool
  call (a subagent's calls under the call that started it), token use, the final result. The recorded command
  line leaves out the prompt.
- Token totals and cost are the sum over the per-model usage of the final result, which includes subagents.
- A session failed when its result says `is_error` or it exits non-zero. Resume uses the recorded session id,
  never "the latest conversation in this folder".
- Timeouts: a stall time (`run.stall_timeout`, 15 minutes by default) and a ceiling (`run.timeout`, 4 hours).
  On either the session gets SIGTERM, then SIGKILL after 10 seconds. Paused time does not count.
- Stalled means no progress for the stall time: no new output, no CPU (2% of one core between samples every 15
  seconds), no change in the worktree or the branch head. Any progress restarts the clock. The reason reads
  "stalled: no output, no CPU and no file change for 15m (last tool: Bash: <first 80 characters>)" or
  "ceiling: ran 4h". `run.idle_timeout` and `run.idle_tool_limit` are aliases of `run.stall_timeout`.
- A stopped session whose worktree has changes is checkpointed (committed, never pushed) and its package is
  `left`; a resume continues from the branch. See README "Checkpoints and continuing".
- A session that ends without its final result (killed, timed out, crashed) is still priced: wavego sums the
  usage of the assistant messages it saw, counts the turns and uses the price table of a full result. The usage
  and cost carry `partial: true` in `session.exited` and in the history; reports and the page add "(partial)"
  and totals say how many partial figures they include. With no usage at all it stays $0 ("no usage recorded").
- If wavego dies, its sessions are terminated with it. Nothing keeps running unwatched.

## Memory and the queue

- Every session, of any run of any repository, takes a lease from one queue before it starts. Integration
  sessions too.
- Every lease has a class: `bare` (no containers in it), `stack` (the whole compose file) or `svc:<sorted list>`.
  The estimate: the plan's `# mem:` if set; else 1.15 × the 90th percentile of the last ten measured peaks for the
  project, kind and class; else the default below. Never below 2 GB (512 MB for `bare`). Docker memory is not
  sampled for `bare` sessions.
- Services: RUN.tsv's [`services`](PLAN_FORMAT.md#services). A plan that uses it tells each session in its brief what
  it may start and to run it through [`wavego check --services`](COMMANDS.md#services-of-a-check); afterwards the
  worktree's compose projects are looked at and a service that ran without being allowed is a warning naming it, never
  a failure. A service name the compose file lacks is an error at `--dry-run` and at the start.
- A session lease is granted when the estimate fits in available memory minus the reserve minus the unused part of
  every running lease's estimate, fewer than `memory.max_sessions` sessions run on the machine, and fewer than `--max`
  run in this run. First come, first served; a later request may go first only when the head does not fit and
  has waited less than 10 minutes.

### Two budgets: sessions and containers

Sessions and containers are counted apart and draw on the same free memory.

- **Sessions** of a plan with `services` are all class `bare`: their estimate has no containers in it
  (`memory.bare_estimate`, 1 GB, until learned), so many run at once, up to `memory.max_sessions` and `--max`.
- **Containers** have a lease of the kind `containers`, class `stack` or `svc:<list>`, learned from the measured
  memory of the containers; before that 2 GB for a list and `memory.default_estimate` for the whole stack. Their
  number is limited by memory and `containers.max`, not by the session limits.
- A plan without `services`, and land, deploy and test sessions, have one lease with everything in it. Its sessions
  are not told to use `--services`; a check of theirs that does starts the services and takes no lease of its own.
  `containers.mode = "session"` counts every plan this way.

The check asks for the lease, after its check slot, so that nobody waits for a slot while holding containers others
want. The lease belongs to the run's supervisor, which measures each stack, stops an idle one after
`containers.idle` or when a waiting request does not fit, and leaves neither containers nor leases behind when a
package or the run ends. Among requests of one run the highest score of the moment goes first; between runs, first
come; a container request goes before a session request, since finishing work frees more than starting it.

- Leases of dead owners are released by whoever looks next.

**Shared services** ([setup](SETUP.md#sharing-a-database-between-packages)). Which services are shared comes from
the feature branch's `services.conf` at the run's start; the other lines from the worktree's. They run in the
compose project `wavego-<project>-<prefix>`, from the run checkout, with an override file: free ports on 127.0.0.1,
no fixed container names or addresses, no restart, networks and volumes of the project's own. The first check that
needs them starts them under a lock, with one container lease `svc:<names>` owned by the supervisor, so no other
check holds a second one. That lease is never stopped to make room. Checks and supervisor agree through files in
`shared/`; `shared` events record each start, database made or dropped, stop and failure.
- With systemd user scopes each session runs in one with `MemoryMax = max(1.5 × estimate, 8 GB)` and swap off.
  `--force` skips the memory test, never the cap. `wavego resume --mem <pkg>=<size>` raises the cap of one package for
  that resume, and its estimate with it, so the queue finds the room first.
- **A kill at the cap.** From systemd 253 on the scope has `OOMPolicy=continue`: the process that reached the cap dies
  alone and the session goes on; on an older one systemd ends the whole scope (`wavego doctor`, line `cap kills`). While
  the scope lives wavego reads `memory.events` and `memory.peak` of its cgroup, and takes the process and its size from
  the kernel log, by the exact scope name. Each kill is a `mem.kill` event. A headless session cannot be sent a message,
  so the kill is also written to `memory-kills.md` in the package's folder, which the briefs tell a session to read after
  a `signal: killed` or exit 137. The third command that hits the cap stops the
  session with that reason; all kills of one tool call count as one command. So does the tenth kill of one command, a
  runaway that starts again each time.
- **Whose kill it was.** A SIGKILL counts as the cap's only when the cgroup or the kernel log says so. wavego's own stop,
  the pressure guard, systemd-oomd and a machine that ran out of memory are told apart (`kill_cause` of
  `session.exited`: `cap`, `machine`, `oomd` or `unknown`); an `unknown` one is a failed session, not stage `oom`.
- Every start gets a scope name of its own: the asked name, a dash and a random part before `.scope`. A name stays
  taken while any process in the scope lives, so a resumed session cannot reuse its first one. `session.started`
  carries the real name.
- Scopes work whoever started wavego: before it starts a scope, and when it probes whether scopes work, wavego
  sets `XDG_RUNTIME_DIR=/run/user/<uid>` and `DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/<uid>/bus` when they
  are missing and that socket exists. The probe runs in each supervisor; nothing remembers its answer across
  processes. When no scope can be made the session runs uncapped: `session.started` says `capped: false` with
  the reason, the run gives one `warning` when `memory.cap` is true, and `status`, the page and the report mark
  the session. With `--require-cap` or `memory.require_cap` the session is refused instead.
- Measuring: a capped session from its cgroup; otherwise the sum of the resident memory of the session's
  process and every descendant, from `/proc` (`session.started` says `measured: cgroup` or `tree`). Docker
  memory of the worktree is added either way. A sample at the start, one a second later, then every five
  seconds. A peak of zero is never recorded or learned from; the run warns once instead. A session that hit its cap has
  a peak of at least the cap (`cap_hit` of `mem.peak`, shown as "at least 8.0G"), since samples miss a fast spike; it is
  kept on record and not learned from.
- Learning: the lease's peak is recorded when the session ends, so later sessions of the same run already use
  it. `wavego queue` and `wave_queue` show the estimate per project and kind, its source and the last peaks.
- The pressure guard runs with every sample, in every supervisor and every land process, all reading the shared
  queue's admitted sessions (start time, kind, owner process). Below `memory.floor` (2 GB) of available memory
  exactly one guard acts at a time (the queue's lock): it picks the youngest admitted session on the machine,
  of any run or land and never an integration (a package before a land of the same age), and writes a stop
  request for it into the queue. Each owner polls for requests on its own sessions every 2 seconds and stops
  the session: SIGTERM to its process group, SIGKILL ten seconds later. A request nobody takes within 30 seconds
  (its owner died) is cleared and the guard picks again. The stop writes a `mem.pressure` event in the owner's
  events that names who asked (run or land id); a package goes back to `queued` with its session id and is
  resumed with the note "The session was stopped to free memory. Continue where you left off." Nothing starts
  until available memory is back above the reserve. The third stop of the same package fails it with stage
  `oom`. With one process only, this is the same as a guard of its own run.
- Version: `wavego version` reads `runtime/debug.ReadBuildInfo` (module version, 12-character revision, commit
  time, "+dirty"), prints `wavego <version> (<revision>, <commit time>)` or the fields with `--json`; `wavego
  doctor` prints the same line first, as its `version` line. The page
  header shows the short form with the full line as its title, the Settings page shows the line, and a page
  whose server is older than the binary on disk shows a notice to restart `wavego serve`. `wave_projects`
  answers with `wavego_version`. A `wavego mcp` whose binary was replaced by another version says so after the
  answers of `wave_projects`, `wave_status`, `wave_start` and `wave_plan` ([MCP](MCP.md)).

## Rate limits

The stream reader recognises the CLI's rate-limit line and a final result that failed for that reason. The
supervisor that sees one pauses the whole queue: until the reset time, or for `limits.backoff` (15 minutes)
when there is none, doubling on each repeat up to `limits.backoff_max` (one hour). While paused no lease is
granted; running sessions are left alone. A session that ended because of the limit goes back to `queued` with
its session id and is resumed when the pause ends, once per package per run; a second limit on the same package
is a real failure with stage `rate_limit`.

## Budget

A run's budget in dollars, as the CLI reports cost: `--budget`, else the plan's `# budget:`, else `run.budget`;
zero means none. It is checked whenever a session ends. On reaching it the run drains (`run.draining` with `by:
budget`): running sessions finish, no session or integration starts, and the run ends `stopped` with the cost,
the budget and how to continue (`wavego resume <run-id> --budget <more>`). A resume refuses to start when the
run's cost is already at the budget it would have.

## Notifications

When a run finishes, stops, is interrupted or is cancelled, and when the pressure guard stops a session or a rate
limit pauses the queue, the supervisor sends a notification after emitting the event: with `notify.desktop`
through `notify-send` (with the session-bus environment of "Memory and the queue"), and with `notify.command`
the owner's command through `sh -c`, with `WAVEGO_RUN_ID`, `WAVEGO_STATUS`, `WAVEGO_PROJECT`, `WAVEGO_REASON`,
`WAVEGO_COST` and `WAVEGO_REPORT` set. Each gets ten seconds. A `notify.sent` event records each kind and
whether it worked; a failure is a line in the supervisor's log.

A question has its own notification, sent when a package asks or a ticket enters `question`, through the same two
channels unless `notify.questions` is false (the text and variables are in
[COMMANDS.md](COMMANDS.md#notifications)).

## Outcomes

`history.jsonl` keeps, per run, its outcome: resumes per package and in total, failed integrations, rate-limit
pauses, pressure stops, uncapped sessions, the pull request's address and whether it was merged. `wavego gc`
looks up whether an open pull request was merged at most once a day, never for a repository without a remote.
The run report has an "Outcome" block; the Overview charts runs by outcome and filters on it
(`outcome:resumed|pressure|uncapped|ratelimited`), and charts estimate against measured memory per project
and class.

## Chained runs

`wavego run <plan> --after <run-id|plan> [--branch <name>]` creates the run at once with status `waiting`. A
repository plan must be committed on its own branch (default `feat/<prefix>`), which must exist. For a stored plan
that branch is made from the plan's `# base:` branch when the waiting run is created, if it does not exist, so the wait has
a branch to merge into; the request to the waiting supervisor carries the plan's kind and name, and the stored
plan as it is when the wait ends is copied into the run folder. When the earlier run
ends as `finished`, the waiting run's supervisor makes its run checkout on the branch, merges the earlier run's
feature branch there with `--no-ff`, and runs; the main checkout is not looked at. If the earlier run ends any
other way, or the merge conflicts (it is aborted), the waiting run ends as `cancelled`. A run can be
waited on by one run only; `--after` on a run of another repository is refused.

## Land

`wavego land` (and `wave_land`) is a run with the prefix `land` whose packages are `pr-<number>`. It needs a
remote and a signed-in `gh`, and runs in the main checkout, which it never switches or changes.

1. **Choose.** `--pr` names pull requests; `--all` takes the signed-in user's open ones; by default the open
   pull requests that the run history records for the repository. Forks and drafts are skipped.
2. **Read.** Per pull request: reviews, review and conversation comments, checks and the last push, through
   `internal/forge` (`gh`). The answer is the newest of a review by a reviewer who is not the author
   (approved or changes requested) and a reviewer's comment holding `/land` or `/hold` on its own line.
   Reviewers are `land.reviewers`, else the signed-in user. Open comments are reviewers' comments newer than the
   last push and not in a resolved thread; bot comments are suggestions.
3. **Decide** (`internal/landrule`): with `--reviewed` (the owner's say-so) a pull request with no answer gets
   the answer `reviewed`, which acts like `/land` and makes bot comments comments to fix; an answer on GitHub
   always wins over it. Otherwise no answer and no comments skips ("not reviewed"); approve or `/land` merges,
   after a fix when there are comments or failing checks; comments alone are fixed and merged; changes
   requested or `/hold` are fixed, pushed and answered, the reviewer is asked again, and nothing merges. A pull
   request whose base is another open pull request's branch waits for it and is skipped unless it merged.
   Once the lower one merged, an upper one still aimed at its branch is re-pointed (`SetBase`) to the branch
   the lower one went into, brought up to date and its CI awaited again (`land.retargeted {pr, from, to}`).
4. **Fix.** One session per pull request, through the queue, in `../<repo>-land-<number>`, a worktree detached
   at the pull request's head (`git worktree add --detach`), so the branch need not be free; commits are pushed
   with `git push <remote> HEAD:refs/heads/<head>`, never forced. A refused push leaves the pull request.
   Its brief has the title and description, every open comment with author, file, line, text and id, bot
   suggestions, the tail of each failing check's log, and the rule that it does what the comments ask and may
   disagree with a reason. Its report says per comment id `fixed`, `answered` or `disagree` with the reply's
   text. wavego then checks the tree is clean and the history only grew, pushes without force, posts each reply
   under its comment, and resolves the fixed threads only when the pull request is going to merge. A
   disagreement asks the commenter for a new review instead of merging; an unanswered comment leaves it.
5. **CI.** Read every 30 seconds for up to `land.ci_timeout`; no checks count as green. Failing: one more
   session with the logs, up to `land.rounds` sessions. Still failing or pending: left, with the reason.
   When every check that did not pass is *blocked* (ended without a step, the forge's annotation giving an
   account reason) and none failed, `land.ci_blocked = "local"` runs `.wavego/checks` of the base branch (else
   `make check`) in the land worktree, each command for at most `land.local_timeout`; a pass counts as CI and a
   comment "Merged on local checks" is posted once. Without commands, or with `"wait"`, the pull request is
   *waiting on you* (stage `ci_blocked`). A merge the forge refuses for missing required checks is waiting on
   you at stage `protected`. A pull request that conflicts when about to merge gets a conflict round (base
   brought in, session, push, CI), within `land.rounds`; then left at stage `conflict`.
6. **Merge** with `land.merge`, or `merge` for a pull request others are stacked on, whose branch is kept;
   otherwise the head branch is deleted when `land.delete_branch`. Never `--admin`. The worktree is removed.

Results: `merged`, `waiting`, `skipped`, `left`, `failed`, `interrupted`, each with a reason; events
`land.read`, `land.pushed`, `land.replied`, `land.ci`, `land.retargeted` and `land.merged`. The report has a row per pull
request; the history's outcome of the run that opened it is updated when it merges. `--dry-run` reads,
decides and prints, and writes nothing, not even a run. The queue, the budget, drain and stop, rate-limit pauses
and notifications apply as in any run.

**Memory.** A fix session takes a lease from the machine's queue through `core.Leaser` (kind `land`, with its
own learned estimate, the local check commands inside the same lease), is capped in a scope and is sampled.
The land code can answer a stop: the first resets the worktree and runs again, the second leaves the pull
request at stage `oom`. The machine-wide guard sends that stop: a land's session is one it may choose (see
Sessions), through the stop request kept in the shared queue.

## Triage

`internal/triage` runs after `run.finished` and the printed summary, before the notification, in the supervisor.

- **When.** A plan run that ended `stopped` or `interrupted` with `triage.mode = "on"`, unless the last drain or
  stop was by a signal, `wavego stop` (so also the page and `wave_stop`) or the budget. Never for a cancelled
  waiting run or a land. A supervisor that died runs none.
- **Input.** `triage-brief.md`: the run's summary and warnings, and per package or integration that did not
  finish its report, the rendered end of its stream, the end of its last failing check's log and its section of
  the plan.
- **The session** runs in the run checkout with only Read, Grep and Glob, permission mode `plan`, no permission
  prompts, no MCP server, the plan's default model and effort (else the project's `package` setting, else the config's), `triage.timeout` and at most
  `triage.max_turns` turns.
  It takes a lease of kind `triage`, class `bare`. It has no scope, so a run that requires a memory cap skips it.
- **Output.** Its final message is written by wavego, not by the session, to `triage.md`: Cause, Kind, Next step,
  Confidence. A kind outside the list reads as `unknown`. Without a cause and a next step triage did not finish,
  which is a warning and changes nothing else.
- **Memory evidence.** wavego puts what it recorded of a package's kills into the brief: the cap, the process, its size,
  the command, the last sample's age, or that the cause is not known. It also holds the diagnosis to it: with a named
  process a plain resume becomes a resume with a note naming the command and the process, and kind `memory` becomes
  `unknown` when nothing says what sent the kill.
- **Guard.** The head, branch and changed paths of the run checkout are compared before and after. A difference is a
  warning naming it; nothing is restored, because wavego cannot know who made the change.
- **Readers.** The events `triage.started` and `triage.finished` fold into the run's state; the report, the
  summary (`wave_report`), the run page and the notification read it from there. Its cost counts in the run's.

## Detached runs

`run --detach`, `resume --detach`, `land --detach` and what the MCP server, the page and the ticket poll start in
the background all go through one function, `detach.Start`. A supervisor (`wavego --_supervise <id>`) starts as a
transient systemd user service of its own, `wavego-<run-id>` (a background land: `wavego-land-<time>`), with
`KillMode=mixed` and its output appended to its log, so stopping the unit that started it (the tickets service, a
desktop application's scope) does not stop the run. It gets every variable of the starter except those that belong
to the starter's own unit (`NOTIFY_SOCKET`, `INVOCATION_ID`, `JOURNAL_STREAM`, `SYSTEMD_EXEC_PID`, `MANAGERPID`,
`LISTEN_*`, `WATCHDOG_*`). A unit of that name that is still active is a second supervisor and the start is refused.
The supervisor writes its own pid as always, and its sessions keep their own scopes.

The starter needs no user session in its environment: a desktop application starts `wavego mcp` without one. Where
`XDG_RUNTIME_DIR` or `DBUS_SESSION_BUS_ADDRESS` is missing and `/run/user/<uid>/bus` exists, wavego adds it, as it does
for scopes, to ask the manager and for the new service; a variable that is set is never replaced.

Without `systemd-run`, with neither `XDG_RUNTIME_DIR` nor `/run/user/<uid>/bus`, or when the user manager does not
answer, the process starts in a session of its own (`Setsid`) and wavego warns: "the supervisor runs in the
starter's group; if the starter's unit stops, the run stops with it", with the reason. A run records the warning as
an event; a land prints it. `wavego doctor`'s `detach` line says which of the two applies.

## Stop, resume, rollback

**Stop.** The first SIGINT drains: no new session or integration starts, running ones finish. The second, or
SIGTERM, stops every session of the run and keeps the worktrees. `wavego stop [--now]` does the same for a
detached run, and cancels a waiting one.

**Resume.** State is rebuilt from `events.jsonl` and checked against git. Per package of the first unfinished
batch:

| Found | Resume does |
|---|---|
| done | nothing |
| worktree clean, committed, report says done, not finalized | finalize it, no session |
| left, failed or interrupted, with a session id | resume that session, told what was found |
| the same without a session id | a fresh session in the same worktree |
| never started, including queued or admitted with no `pkg.worktree` event | a fresh start; no branch is expected and no disagreement reported |
| question, answered | resume that session with the answer |
| question, not answered | nothing is started for it; the run waits |
| integration failed or interrupted | refuse while the run checkout is dirty or past `pre-head`, naming `rollback`; else integrate again |

Resume rebuilds or reuses the run checkout from the feature branch before any of this. Where git and the events disagree about a package whose worktree was recorded, resume prints both and stops; `--trust-git` takes git's side. It never
deletes a worktree with uncommitted files. `--note <text>` is written to `notes/resume-<n>.md` and added to the
briefs, prompts and continuation messages of the sessions this resume starts or continues; a later resume without
`--note` has none.

**From the page.** `POST /api/runs/{id}/stop` (`{"now": bool}`), `/resume` and `/cancel` go through the same
write guard as the settings, need `"confirm": true` (the page's second click), and run `wavego stop` or
`wavego resume --detach` in the run's repository. A refusal is answered in the command's words.

**Rollback** shows the batch, the commit it returns to and the commits it drops, asks (`--yes` skips it), and
resets the feature branch to `pre-head` with `reset --hard` in the run checkout (never in a main checkout that is not shared). It refuses while a run is active and never force-pushes.

## Events and state

`events.jsonl` holds one JSON object per line: `seq`, `ts`, `type`, and `batch`, `pkg`, `span`, `parent`,
`data` where they apply. Spans nest run > batch > package or integration > session > tool call or check, with
W3C trace-context sizes. The types: `run.started`, `run.plan_reloaded`, `run.draining`, `run.stopping`,
`run.waiting`, `run.cancelled`, `run.finished`, `batch.started`, `batch.finished`, `pkg.queued`,
`pkg.admitted`, `pkg.worktree`, `pkg.question` (the questions, the default and the session id), `pkg.answered` (the
text and who answered), `pkg.finalized`, `session.started` (with the command line without the prompt
and whether MCP servers were left out), `session.rate_limited`, `session.exited`, `tool.started`,
`tool.finished`, `check.finished`, `mem.peak`, `mem.kill` (the cause, the cap, the process with its size, the command
it most likely came from, and the last memory sample with its age), `main.strays`, `integration.started`, `integration.finished`,
`pkg.merged` (the commit, the feature branch's head after it and who merged: wavego or a join), `join.started`
(its number, why, what is left to merge, how many notes), `join.finished`, `push.done`, `pr.opened`, `triage.started`, `triage.finished`, `queue.paused`, `purge.done`, `land.read`, `land.pushed`, `land.replied`, `land.ci`,
`land.merged`, `land.retargeted`, `shared`, `run.rolledback` (the feature branch went back: no package of a graph run is merged any more), `settings.changed`, `warning`, `mem.pressure` (available memory, the floor,
the session stopped and its usage) and `notify.sent`. `session.started` also says whether the session is
capped and how its memory is measured; `session.exited` says whether the pressure guard stopped it.

State is one fold over the events (`core.Fold`); nothing derives it another way. Run statuses: `waiting`,
`running`, `draining`, `finished`, `stopped`, `interrupted`, `cancelled`. A failure has a stage: `queue`,
`worktree`, `session`, `timeout`, `oom`, `verify`, `report`, `integration`, `push`, `pr`, `rate_limit`.

A run counts as ended only when its supervisor has exited. A run is read once its report is fetched through the
MCP server, opened on the page, or printed with `wavego report --mark-read`; read runs are hidden by default.
Retention: a finished, read run's folder goes after 7 days or once its pull request is merged; an unread one
after 30 days; an unfinished run never. `history.jsonl` keeps the summary, the run's title with it. A line written
by an older version has no title: it is made from the run folder, or, where `wavego gc` removed that, is the plan's
name, unless `wavego gc --reindex` ran while the folder was there.

## Purge

When a run finishes with every batch integrated:

1. With `purge.plan = "finish"` (and no `# purge: keep`), the plan folder is copied to `plan/` in the run folder
   and removed from the feature branch in one commit, `<prefix>(purge): remove <plan folder>`, before the final
   push and pull request. A plan folder that is not committed is not purged. When the final push fails, the
   removal is reverted, so that the resume finds the plan.
2. With `purge.branches = true`, every `wt/<prefix>/<pkg>` branch the feature branch contains is deleted, and
   `git worktree prune` runs.
3. In the run folder: `stream.jsonl`, `stderr.log`, `brief.md`, `prompt.txt`, `mem.jsonl` and the logs of passed
   checks go. With `purge.transcripts = "read"` this waits until the run is read; with `keep` it never happens.
4. With `purge.claude_transcripts = true`, the transcripts Claude Code kept under its own projects folder for
   the sessions of this run are deleted, by session id, in the folders of the run's worktrees and checkout. No
   folder and no other file is touched.
5. One `purge.done` event says what was removed. A purge never fails a run.

`wavego purge` and `wavego gc` also remove the run checkouts of finished runs that are clean, with their compose
projects; one with uncommitted files is kept and listed. `wavego doctor`, in a repository, has a `run checkouts`
line listing the ones that exist, with their run and state. `wavego purge` does the same for every finished run of a repository and also removes merged
`pr/<prefix>/batch-*` branches, stale `.git/wavego/<prefix>` folders and worktree folders git no longer knows.

## Readers

`wavego status`, `watch`, `report`, `trace`, `logs`, `queue`, the page and the MCP tools all read the same files. The
page is server-rendered, refreshes itself every `serve.refresh_live` (3 seconds) while something runs ("live")
and every `serve.refresh_idle` (15 seconds) otherwise, serves JSON under `/api/`, sends a Content-Security-Policy
that keeps every load on its own host, and bundles one chart library. Logs and the transcript view read
`stream.jsonl` 200 entries at a time; where a transcript was purged they say so and show the tool timeline from
the events instead.

The server computes and the script only draws. The **Overview** (`/overview`) answers one range and one filter,
both in the address (`range=`, `from=`, `to=`, `bucket=`, `q=`): the filter language (`internal/filterq`) is
space-separated `key:value` terms, values joined by commas, a leading `-` to negate and free words matched
against the run id, plan folder and title; an unknown term is reported and ignored. The store sums the runs of
the range (`internal/store`) into cards, time buckets and top-N lists with the rest as "other"; every chart has
its numbers in a paged table. `/graphs` and `/weekly`, the pages before it, redirect to it, a `project=`
becoming a filter term.

**Saved views** of the Overview (a name, filter, range and bucket; at most 50) are in `views.json`, read at
`GET /api/views` and written by `POST /api/views` and `POST /api/views/remove` behind the write guard below. A
view's link is an ordinary Overview address.

**`wavego watch`** reads what `status` reads, plus `queue.json` without taking its lock, and redraws with plain
escape codes (`internal/term`, no library). It writes nothing.

**Settings** (`/settings`) lists every key with its value, default and meaning. A write is `POST /api/settings`
and is accepted only with the token made when `wavego serve` started (in a `meta` tag of served pages, sent back
in `X-Wavego-Token`), an `Origin` of the page itself if any, a loopback `Host`, a key on the changeable list and
a value inside its bounds. `internal/config` rewrites only that key's line and loads the result before it
replaces the file. Each supervisor looks at the config file's modification time before each admission and each
memory sample and applies what changed (one `settings.changed` event); a config that does not load is ignored
with a warning. The allow list, the notify command, the purge rules, model, effort, reviewers and the address
stay in the terminal and the file.

The **timeline** (`/runs/<id>/timeline`, an HTML fragment with an SVG the server draws; the data at
`/api/runs/<id>/timeline`) is computed from a run's events by `store.Query.Timeline`: a row per package and
integration with `queued`, `running`, `checking` (from `check.finished`, its slot wait included) and `paused`
spans, and the run's wall time, session time and most sessions at once. The **forecast** (`Query.Forecast`) takes
the medians and quartiles of ended packages of the same project from the history, before the run's start, and
lays the packages left over the run's lanes batch by batch (a graph run: by what waits on what, with a join's time per
merge); the forecast as at a run's start is kept in the
history for the Overview's accuracy insight. The **insights** of the Overview (`Query.Insights`): forecast
against actual, causes of stops, cost of rework, parallelism and cache share. **Compare**
(`/compare?a=&b=`) sets two runs side by side, totals first, then packages matched by id.

Waits and stacks are `containers` events; the Queue page, the run page, the timeline and the run report read them
([The web page](PAGE.md)).

The **Containers** panel asks Docker (`internal/dockerx`) for the containers of the compose projects of a
package's worktree, by name from its own list, never from the address alone, and reads a container's log on
demand with error lines marked. It only reads. When a package does not end done, the supervisor saves the list
and the last 500 lines of each log under `containers/` before it stops the containers; the panel shows those
once the containers are gone. Retention removes them with the run folder.

## Tests

Unit tests per package, with a fake clock, a fake launcher and a fake queue. End-to-end tests in
`internal/e2e` run the real binary on a small plan in a temporary repository against `cmd/fakeclaude`
(through `WAVE_CLAUDE`), which plays scripted sessions with lines shaped like the captured samples; its
`hold_mb` and `sleep_ms` steps make a session hold memory long enough to be measured. A fake `/proc/meminfo`
(`WAVEGO_TEST_MEMINFO`) sets the available memory the queue and the pressure guard see, and a `systemd-run`
that always fails stands for a machine without scopes. `WAVEGO_TEST_RUNTIME_DIR` names the folder used in place of
`/run/user/<uid>` when wavego looks for the user's bus; the harness sets it to an empty folder of its own, so no test
starts a service in the real systemd manager. `cmd/fakegh` stands for `gh`: it answers the calls of
`internal/forge` from JSON files (the user, the repository, one file per pull request with its reviews,
comments and checks) and records every call and every change it was asked for; the harness puts it first on
PATH with a bare repository as `origin`, so a land pushes and merges for real against files. A shell script
named `docker` stands for Docker where a test needs containers, and the harness starts the real `wavego serve`
on a free loopback port to check every page of a finished run, a setting written through the page reaching a
waiting run, and saved container logs; the v1.6 tests check the timeline, Compare, the insights, three checks sharing one
slot, the chat tools' summary and integration states, and a land by say-so of two stacked pull requests. Tests
over a second skip themselves under `-short`: `make check` is the fast set, `make check-full` runs everything. The harness keeps every process it starts or the binary detaches (by pid file or process group), and its cleanup, registered before `TempDir`'s, stops them and waits up to 10 s, then kills, before the folder is removed. No test needs Claude, GitHub, a network, Docker or systemd; the tests of a real memory cap (a check killed at 64M) skip when `systemd-run --user --scope --quiet true` fails. Every test that runs a script under node starts it through `internal/nodetest` (see CONTRIBUTING.md).

## Not built

macOS, an interactive terminal UI, per-package pull requests, OpenTelemetry export, an interactive session mode.
