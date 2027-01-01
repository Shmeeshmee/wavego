# Commands

```
wavego init <plan-dir> [--prefix P] [--title T]          write a small working plan to start from
wavego init --services                                   write a first .wavego/services.conf from the compose file
wavego run <plan> --all | <pkg>... [--then <pkg>...]     start a run (--prepare: from a plan only written)
wavego plan put|list|show|export|remove [<name>]         plans kept outside the repository, run by name
wavego resume [<plan>|<run-id>] [--unhold <pkg>...]      continue a stopped run (--unhold: release a hold)
wavego stop [<run-id>] [--now]                           what one or two Ctrl-C do, for a run in the background
wavego rollback [<run-id>] [--batch N] [--yes]           feature branch back to before that integration
wavego land [--pr N]... [--all] [--reviewed] [--note T] [--dry-run] [--no-merge]  do what reviews asked, wait for CI, merge
wavego deploy [--commit <sha>] [--detach]                deploy a commit to staging through the repository's workflow
wavego test [--local|--staging] [--area <name>]... [--commit <sha>] [--detach] [--check]  test the app by .wavego/TESTS.md
wavego progress <project> [--days N] [--from <day> --to <day>] [--no-story] [--detach]  a report of how a project is going
wavego status [<plan>|<run-id>] [--watch] [--json] [--all]  runs going and waiting, or one run
wavego watch [<plan>|<run-id>] [--once] [--every 2s]    live view in the terminal; q leaves
wavego report [<run-id>] [--summary] [--mark-read]       the run report, also mid-run
wavego trace [<run-id>] [--package P]                    timeline in the terminal
wavego logs <run-id> <pkg|batch-N|join-K> [-f] [--raw] [--from N]
wavego queue                                             what runs, what waits, and why
wavego questions [--all] [--json]                        the open questions: what waits on you, defaults to review
wavego answer <id> [--confirm | --overrule] [<text> | -]  answer a question (- reads standard input)
wavego check [--name N] [--tail N] [--no-slot] [--services A,B [--hold D] [--fresh]] -- <command>...  quiet check wrapper
wavego serve [--addr 127.0.0.1:7878] [--open] [--remote <host:port> [--public <host[:port]>]]  the web page (--remote: for paired phones, TLS)
wavego pair [--list | --remove <name>]                   pair a phone with the page's remote listener
wavego mcp                                               MCP server on stdio
wavego setup [--allow <path>] [--parent] [--dry-run]     make this machine ready to drive wavego from a chat
wavego doctor                                            is this machine and repo ready
wavego version [--json]                                  which build of wavego this is
wavego gc [--dry-run] [--reindex]                        apply the retention rules now
wavego purge [--dry-run]                                 remove what finished runs left behind
wavego allow [<path>] [--parent] [--remove] [--list]     edit the MCP server's allow list
wavego path [add|remove <folder>]                        folders put in front of the PATH of sessions
wavego tickets poll|list|timer                           GitHub issues as tickets (see "Tickets")
wavego tickets jira login|check [repo]                   the Jira token and the Jira projects (see "Jira" in tickets.md)
wavego flow create|status|list|stop|resume|answer        stored plans that run and land one after another
wavego sync [--branch <b>]                               main folder to a branch, fast-forwarded; never discards
```

Flags of `run`: `--max N` (sessions of this run at once, default 3), `--pr none|plan|batch`, `--detach`,
`--dry-run`, `--prepare` (above), `--notes PKG=FILE`, `--unhold`, `--no-push`, `--timeout D` (the ceiling), `--idle-timeout D` (the stall time; the name is kept), `--force` (start
although memory says no), `--replace` (start although an unfinished run of the same prefix exists; that run is
left as it is), `--after <run-id|plan>` and `--branch <name>` (below), `--budget 25` (the dollars the run may
spend, see "Cost and rate limits") and `--require-cap` (refuse to start a session that cannot get a memory cap).
`run --dry-run` also prints one line, `estimate: 1h35m (1h10m to 2h20m), $24.90 ($18.40 to $33.00), from 41 past
packages of this project`, or the "not enough past packages" line (see "Estimates").
It shows each package's and integration's model with where it came from (`row`, `plan`, `project`, `machine` or
`claude`; [Models by project](SETTINGS.md#models-by-project)), notes when the plan's `# model:` hides the
project's setting, and warns about each model name that pins a version.
Without `--replace`, `run` refuses while an unfinished run of the plan's prefix exists and says how to resume
it. `resume` takes `--max`, `--detach`, `--dry-run`, `--no-push`, `--timeout`, `--idle-timeout`, `--force`,
`--trust-git`, `--reload-plan`, `--unhold`, `--budget`, `--note <text>` (a note for the sessions of this resume, see
"Questions") and `--mem <package>=<size>`, such as `--mem 2.1=16G`: a higher memory cap for that package's session in
this resume only, for work that really needs it. It can be given more than once. A size that is not above the cap
the package has now (8G, or 1.5 times its estimate when that is more) is refused, with that cap in the message. With `memory.cap = false` there is no cap to raise, and it is refused. `resume`, `rollback` and `run --after` also work when wavego is started from a linked worktree.

**Graph plans** (RUN.tsv with an `after` column; [DESIGN.md](DESIGN.md#graph-runs)). `wavego run <plan> <pkg>...` takes a
part of the plan, and refuses a package whose `after` is not among them or their own, with the ids to add; `--then`
adds its packages to the same graph; `--pr batch` is refused. `run --dry-run` prints the start order with each
package's score, the longest chain with its time, how many packages can run at once, and the time at the session limit
(`--max`, at most `memory.max_sessions`). `wavego plan put` prints the longest chain and how many can run at once.
`status` and `watch` say "2 of 6 packages merged" and, per package, what it waits on, that it waits for its merge, and
how many it holds up; join sessions and the finishing session are rows named `join 1` and `finish`, whose logs are
`wavego logs <run-id> join-1` and `batch-1`. `status --json` has per package `waits_on`, `holds_up`, `merged` and
`merged_at`, and per batch `joins` (`k`, `status`, `why`: `conflict`, `check` or `notes`, `reason`, `packages`,
`pre_head`, `head`, `session`).

In a run of a graph plan, `rollback` goes back to the commit before the run and refuses
`--batch 2` or higher: single joins cannot be undone. The next `resume` merges the finished packages again without
running them. A `resume` refuses when the row of a package that has started is changed or gone in RUN.tsv; rows of
packages that have not started may change.

What `--detach` starts (`run`, `resume`, `land`) runs in a systemd user service of its own and the start message names
it, `(unit wavego-<run-id>)`. wavego finds the user's systemd manager also when a desktop application or a service
started it without a user session. Without `systemd-run` or a running user manager it starts as a plain background
process, the message gives its `(pid N)` and a warning says why and that it stops if the starter's unit stops. See [Detached runs](DESIGN.md#detached-runs).

A run is found by its id alone: `status`, `report`, `stop`, `resume` and `logs` look for it among the runs of
every project, so the id works from any folder. Through the MCP server (`wave_status`, `wave_report`, `wave_stop`,
`wave_resume`) the id needs no `repo` either, and an id whose repository is not allowed is refused, saying so.

`wavego status` with no argument lists the runs that are going and, under their own heading, the runs that wait
(`--after`), each with what it waits for. A waiting run is cancelled with `wavego stop <run-id>`. Its last line is
the total of the active runs: "total: N active runs, cost $X (k partial), tokens T, S sessions running, D of A
packages done, memory in use M", followed by "questions N" when packages of those runs wait on your answer. A status of one run, `--json` and `--all` have no totals line.

**Holds.** A package marked `hold` in RUN.tsv stops the run before its batch. That batch and its packages are
`held`, its integration is `not started`, and the run's status reads "stopped: on hold before 1.1 (batch 2)":
nothing has failed, and no triage is started. "Left to do" in the report gives the release. `wavego resume <run-id>
--unhold 1.1` (or `--unhold all`) releases the hold of those packages of the run and goes on; an id that is not a
package of the run is refused by name. The release is recorded as a `pkg.unheld` event, so a later resume does not
stop for it again, even with `--reload-plan`. RUN.tsv is not changed. `unhold` on a run that is not stopped by a
hold resumes it as usual, and the released holds apply when their batch comes. In a graph run a held package keeps
only itself and what waits on it from starting: the rest is run and merged first, then the run stops "on hold before
2.1".

Flags of `land`: `--pr N` (repeatable), `--all`, `--reviewed` (the owner's say-so, below), `--note <text>` (the owner's words for every fix session, under
"A note from the owner" in its brief, at most 2000 characters; [Landing](LANDING.md)), `--dry-run`, `--no-merge`, `--detach`, `--max N` and `--budget D`,
as for a run; see "Landing pull requests".

`wavego deploy [--commit <sha>] [--detach]` deploys a commit of the default branch (default its head) to staging
through the workflow named in `deploy.targets`, follows the workflow run to its end and fixes a failed one in a
session; `--detach` runs it in the background as for other commands. A land starts it by itself after a merge into
the default branch of a listed repository. It never deploys production; see [Deploying](DEPLOY.md).

`wavego test [--local|--staging] [--area <name>]... [--commit <sha>] [--detach] [--check]` runs the tests of the
repository's `.wavego/TESTS.md`: one session per area, all at once through the queue, against the app at the
file's `local:` (after `local-start`) or `staging:` URL (default staging when the file names one). Each session
writes findings, filed as issues or Jira tickets; `--area` repeats, `--commit` defaults to the head of the default
branch, `--check` only reports the file's problems. See [Tests](TESTS.md).

`wavego check -- make test` is how sessions run checks: one line when the command passes, the last 40 lines and
the log path when it fails. Inside a session the log goes to the package's folder and the check is recorded.
`wavego report --summary` prints the short report a chat gets from `wave_report`.

`wavego watch` is a live view in the terminal of the runs going and waiting, or of one run (by run id or plan
folder): per run its status, batch, cost so far and forecast; per package its state, time, current tool, tokens
and memory; below, why sessions wait in the queue. It redraws in place every 2 seconds (`--every`) until `q` or
Ctrl-C. With `--once`, or when the output is not a terminal, it prints one plain snapshot and ends; so does it
when no run is going or waiting, with one sentence that says so. On a narrow
terminal columns are dropped from the right, never wrapped; there is colour only when `NO_COLOR` is not set and
`TERM` is not `dumb`. It only reads: it starts and changes nothing.

### Stalled sessions and the ceiling

A session is stopped for time only when it is stuck. wavego samples each session every 15 seconds and counts as
progress any of: new output in its stream; CPU used by its processes (at least 2% of one core since the last
sample; its scope's `cpu.stat`, or its process tree where there is no scope); a change in its worktree (a file
written, a commit). After `run.stall_timeout` (default 15 minutes, 1 minute to 2 hours, on the Settings page)
with none of them the session is stopped: "stalled: no output, no CPU and no file change for 15m (last tool:
Bash: <the first 80 characters of the command>)". A long build or test run that keeps using CPU or writing files
is never stopped for being slow. A session using only the GPU counts as stuck after the stall time.

`run.timeout` stays as a ceiling against runaway cost: default 4 hours, 10 minutes to 24 hours, set per plan
(`# timeout:`), per run (`--timeout`) or in the config. A warning is written at 80% of it, and at the ceiling
the session is stopped: "ceiling: ran 4h".

`run.idle_timeout` and `run.idle_tool_limit` are old names of `run.stall_timeout`: they are still read, as
aliases, with a warning, and the plan header `# idle-timeout:` and the flag `--idle-timeout` set the stall
time too. Use `stall_timeout`. The page's package view and `wave_status` show, for a running package, "last
progress 2 min ago (CPU)".

### Checkpoints and continuing

When wavego stops a package session (stalled, ceiling, memory, or a stop by you) and its worktree has changes,
it commits them on the package's branch, after the session's processes are gone and before anything else
touches the worktree: `<prefix>(<pkg>): wavego checkpoint (<reason>)`. It adds every change `.gitignore` does not
exclude, never pushes and never amends. With nothing to commit there is no checkpoint. The package ends `left`
with stage `stalled`, `ceiling`, `oom` or `stopped`, and "Left to do" in the report says the work is saved and
that `wavego resume <run-id>` (`wave_resume`) continues it.

A resumed package with commits beyond its base is continued, not restarted: its brief gets a section "Continue
from here" with why the last session was stopped, `git log --oneline` of the branch, the changed files, the
previous report if there is one, and the instruction to finish the remaining steps and not redo committed
ones. A package may make several commits (one after each finished step or group of steps, `<prefix>(<pkg>):
<what>`); the last is the one its report names. The verify step accepts a branch whose last commit is a
checkpoint only when the report says `STATUS: done`; otherwise the package stays `left`.

### Reading a package report

A package report is read however the session wrapped it: inside one code fence (any language tag), after
some text before it, with Markdown headings or bold keys (`**STATUS:** done`), and with a key in any letter
case. Reading starts at the first line that begins with `PACKAGE:` or `STATUS:`. A report that cannot be read
even so leaves the package `left` with stage `report`, the reason quoting its first 200 characters, and its
branch is kept; nothing is discarded. The brief still asks for plain text, not a code block.

### Checks spare the machine

Every `wavego check`, in any repository, keeps checks from taking the machine away from running sessions:

- **Slots.** At most `check.max` checks (default 2) run at once on the machine, across every run and
  repository; the others wait for a slot (lock files under `$WAVEGO_HOME/checks/`) and write nothing while
  they wait. The wait is recorded as `wait_ms` in the check's `check.finished`, shown in the timeline, and never
  fails a check. After 10 minutes, or when the slot folder cannot be used, the check runs without a slot and
  says so in its log. `--no-slot` runs a check known to be tiny at once.
- **Priority.** The command and its children run at niceness `check.nice` (default 10; 0 leaves it).
- **Cores.** Unless the environment sets them, the command gets `GOMAXPROCS` and a `-p` in `GOFLAGS` of
  `check.procs` (default 0: half the machine's cores, at least 2).
- **Memory.** The command runs in its own systemd user scope with a memory cap (`MemoryMax`, no swap), outside
  the session's scope, so a runaway test is killed alone and the session sees a failed check instead of being
  killed itself. The cap is the first that is set of `wavego check --mem <size>`, the variable
  `WAVEGO_CHECK_MEM`, and the config key `check.memory`; default `4G`, and `0` or `off` gives the check no cap of its own.
  When the command starts, the cap is lowered to the memory that is free beside `memory.reserve`, but not below 2G (a
  smaller cap you set stays); the log then says `memory cap 5G instead of 16G`, and so does the line of a kill at it.
  A plan sets its own with the RUN.tsv header `# check-mem: <size>`, which wavego puts into the environment of
  that plan's package and integration sessions as `WAVEGO_CHECK_MEM`. A check killed at the cap fails with
  `FAIL <name>: killed by the memory cap of <limit> after <n>s; the command used more memory than that. Run the
  failing test alone to find it, or raise the cap with --mem.`, also written at the end of its log; its
  `check.finished` has `oom` and `mem_cap`, and the run page's checks table says "memory cap". Where no scope can
  be made (no `systemd-run`, no user manager, not Linux) the check runs uncapped with one line in its log,
  `wavego check: warning: no memory cap (<why>); the check runs uncapped`, and never fails because of it.
  `off` does not lift a session's cap: a check without a cap of its own (`--mem off` or `0`, the variable, the
  setting, or no scope) stays in the memory group it was started in, so that group's limit holds, and reaching it
  would end the session. When there is such a limit (the smallest cgroup v2 `memory.max` of the group and those
  above it), `wavego check` says so on its output before the command runs, for a limit of 8G: `wavego check: no
  memory cap of its own, so the session's cap of 8G holds and would end the session; give the command a larger
  cap of its own with --mem 12G` (one and a half times the limit, rounded up to a whole gigabyte). The exit
  status does not change; with no limit, or one that cannot be read, nothing is printed.

The first three are read from the config at each check and can be changed on the Settings page (group
"Checks"); `wavego doctor` shows them on its `checks` line with the slots in use now, and on its `check mem` line
whether checks get their memory cap on this machine, and which.

A repository can give its plans two check sets. This one has a fast set, `make check` (format, vet, short
tests), which every package of a plan runs, and a full set, `make check-full` (everything, with the end-to-end
tests), which integrations and the last package run. A plan names the set in each package's Check line.

An older command form also works: `wavego <plan> --all --max N --headless` is `wavego run <plan> --all --max N`
(`--headless` does nothing), and `wavego <plan> --resume-batches` is `wavego resume <plan>`.

### Services of a check

`wavego check --services db,cache -- <command>` runs a command that needs containers. They run while a check needs
them, not for the whole session ([why](DESIGN.md#two-budgets-sessions-and-containers)).

- It takes a check slot, then a **lease** for the containers, starts exactly these services of the worktree's own
  compose project, waits until they are healthy (running, for one without a health check), runs the command and
  prints as usual. Services that already run are used as they are. `--services all` is the whole compose file.
- A service the plan's [`services`](PLAN_FORMAT.md#services) does not allow the package is refused, with what it may
  start. That, a flag without a name and a bad `--hold` exit with status 2.
- **Status 75**: no room within [`containers.wait`](SETTINGS.md#settings). One line, such as
  `waiting for containers: place 2 of 3, about 3 min; run the same command again`. It is not a failed check: run
  the same command again. The place is kept for 5 minutes.
- Services that are not healthy within `containers.start` fail the check, with the last 20 log lines of each.
- After the command the stack stays up, **idle**, for the next check. It is stopped (not removed, the data stays)
  after `containers.idle`, or at once when another request does not fit. `--hold 10m` (at most 30m, inside a session
  only) keeps it up for work by hand; a held stack is not stopped for others.
- Outside a session the check owns the lease and stops the containers at the end, unless some ran before.
- With `containers.mode = "session"` there is no lease and no waiting: the check starts what does not run, and it
  stays up.

`wavego queue` adds a `containers:` line with the tables CONTAINERS (testing, idle, held) and WAITING FOR CONTAINERS.
`status` and `watch` say which package waits for containers or has them up; `status` has a `containers:` line, and
`status --json` per package `containers` (`state`, `since`, `services`, `waited_ms`, `up_ms`, `peak_bytes`). The run
report has a "Containers" table: per package the time waited and up and the peak, and the total. `wavego doctor`'s
`compose` line says whether `docker compose` can do this and how many stacks fit now.

**Shared services.** What [`.wavego/services.conf`](SETUP.md#sharing-a-database-between-packages) shares runs once
for a run. In a session of such a run the check takes no lease of its own for them: it starts the server when it is
not up (with `prepare`), runs the package's `create` at its first use, sets the file's `env` variables and runs the
command. The database stays for later checks; `--fresh` (only with `--services`) runs `drop` and `create` first. A
package's own services (`own:db` in the plan, or not shared) go as above, in the same call too. `--services own:db`
is refused for a shared `db` unless the plan says `own:db`. A failing `create` or `prepare` fails the check with its
last lines; with no room for the server the status is 75.

The run's supervisor runs `drop` when a package ends and removes the server with its volumes when no package left
may use it, or the run ends; `wavego gc` removes what a killed run left. A resume starts it again, with `create`
for each database that is gone. Two runs never share a server. `queue` shows its lease as "shared by 7 packages of
<run>"; `status` and the run report say how long it was up and how many databases were made (`status --json`:
`shared_services`). `run --dry-run` prints `shared services: db, one server for 3 package(s), memory estimate ...`
and, per package, what it shares; without the file, when sharing a database would save memory, one line says how
much.

`wavego init --services` writes a first file, with comments, from the compose file's databases and caches that
publish a port. Read it: it names `scripts/test-services.sh` for `create` and `drop`, which you write. It never
overwrites a file and takes no plan folder.

### What a session starts with

A package's brief carries the files its **Reads** line names, so the session starts with them instead of
spending its first turns fetching them. Every path of a file in the repository on that line is taken (a path
with an extension, or one that exists as a file; text in parentheses after it is kept as a note, and
`file.go:40-120` takes only those lines). A file up to `run.inline_file` (12K) goes in whole, under a heading
with its path; a larger one is given as an outline (for Go each top-level declaration with its line range, for
Markdown its headings) ending with the command to read a range. All files together stay under
`run.inline_total` (60K); past it, the rest are outlines. Binary files and files over 1 MB are only named with
their size, and a file that does not exist is named as missing (a contracts package may create it). The brief
says which files are in it and tells the session not to read them again, and to make independent reads and
commands in the same turn. `run.inline_file = 0` turns this off. The brief size warning (`run.brief_warn`)
counts the brief without the inlined files, and a second line gives the size with them. Integration and land
briefs are unchanged.

A session finds its tools on the PATH wavego gives it: the folders of `run.path` come first, for every session,
check and integration. `wavego path` lists them, `wavego path add /home/user/go/bin` adds one at the end and
`wavego path remove <folder>` takes one out; only that key of the config file is rewritten. `wavego doctor`, in
a repository, says for each tool the repository plainly needs (`go` for a `go.mod`, `node` and `npm` for a
`package.json`, `flutter` or `dart` for a `pubspec.yaml`, `python3` for a `pyproject.toml` or
`requirements.txt`, `make` for a `Makefile`) whether a session would find it (in `run.path` or the system
folders). When only doctor's own PATH has it, the warning prints the `wavego path add` command that fixes it;
when it is found nowhere, the warning says to install it. Both are warnings: doctor still exits 0.

### Chained runs

`wavego run docs/next --all --after docs/first` (or `wavego run next --all --after docs/first` for a stored plan)
creates a run that waits for the active run of `docs/first` (or
a run id) in the same repository. When that run finishes, the waiting run makes its run checkout
(`../<repo>-<prefix>-run`) on its own branch (`feat/<prefix>`, or `--branch`; for a repository folder it must
already exist and hold the committed plan; for a stored plan it is made from the plan's `# base:` branch when the
waiting run is created, if it does not exist), merges the earlier feature branch into it with `--no-ff`, and
starts. The main checkout is not looked at. A stored plan is read as it is at that
moment, not as it was when the wait began, and copied into the run folder. If the earlier run stops or fails, or the
merge conflicts, the waiting run is cancelled and never starts on half-done work. `wavego stop` cancels a
waiting run. One run can wait for a given run. wavego never switches the main checkout.


### Memory

Every session's memory is measured while it runs: from its systemd scope (cgroup) when it has one, else as the
sum of the resident memory of its process tree, read from `/proc`. The first sample is taken one second after the
start, then every five seconds; Docker containers of the worktree are added where the session's lease counts them. A session whose memory could not
be measured records no peak, and the run warns.

With `memory.cap = true` each session runs in a systemd user scope with a hard cap (`MemoryMax`). wavego finds
the user's systemd manager even when it was started by a desktop application or a service without a user
session (it supplies `XDG_RUNTIME_DIR` and the session bus from the user id). When no scope can be made, the
session runs uncapped and the run says so: a warning event with the reason, `uncapped` in `wavego status`, the
page and the report. `--require-cap` (or `memory.require_cap = true`) refuses to start such a session instead.
`wavego doctor` says which applies to a run started from where you are.

The queue learns from every finished session at once: the next session of the same project and kind is
estimated at 1.15 times the 90th percentile of the last ten peaks (at least 2 GB, or 512 MB without containers), so later packages of the
same run already use the measured figure. A plan's `# mem:` comes first; before anything is learned
`memory.default_estimate` applies. `wavego queue` lists the estimate per project and kind, where it comes from
(`learned from N sessions` or `default`) and the last peaks.

A plan says which containers each package may start with [`services`](PLAN_FORMAT.md#services). Sessions of such a
plan are counted without containers, and each stack has a lease of its own
([two budgets](DESIGN.md#two-budgets-sessions-and-containers)).

The pressure guard works across the machine. An idle stack of containers goes first. When available memory falls
below `memory.floor` while sessions run, exactly one guard acts at a time (the shared queue's lock). It picks the youngest session admitted on the
machine, of any run or land, and writes a stop request for it into the queue; integration sessions are never
chosen, and a package is chosen before a land of the same age. The process that owns the session polls for stop
requests every 2 seconds and stops it (SIGTERM to its process group, SIGKILL ten seconds later); a request nobody
takes within 30 seconds, because its owner died, is cleared and the guard picks again. Each stop writes a
`mem.pressure` event in the owner's events that names the run or land that asked. A stopped package goes back in
the queue, nothing starts until memory is back above `memory.reserve`, and the package is resumed with the same
session, like a rate-limited one. A package is put back at most twice; the third time it fails with stage `oom`.
With one wavego process only, this is the same as stopping the youngest session of that process.

### Triage

When a plan run ends `stopped` or `interrupted` (a failed package or integration ends it `stopped`), one short
session says why and what to do next. Not after you stopped it yourself (Ctrl-C, `wavego stop`, the page's
buttons, `wave_stop`), not after a budget stop, not for a cancelled waiting run and not for a land.

- **What it reads.** A brief with the run's summary and, for each package or integration that did not finish, its
  report, the end of its log, the end of its failing check's log and its section of the plan. It may open files of
  the checkout to confirm a cause.
- **It changes nothing.** It runs in the run checkout with only the tools that read and search, without your MCP
  servers. wavego compares the head, the branch and `git status` before and after; a difference is a warning in
  the report naming the paths, and wavego restores nothing by itself.
- **What it leaves.** `triage.md` in the run folder: Cause (with the evidence), Kind (plan error, code error,
  flaky test, environment, memory, rate limit or unknown), Next step (resume as it is, resume with a note, fix this
  first, or change the plan) and Confidence (high, medium or low).
- **Kills for memory.** wavego gives triage what it recorded: the cap, the process, its size, the command and the age of
  the last memory sample. With a named process the next step is never a plain resume; when nothing says what killed the
  session, the kind is unknown.
- **Where it shows.** Near the top of the run report and of the summary (so also in `wave_report`), on the run page,
  and in the notification (`stopped: <kind>; <next step>`). When the session fails or writes nothing, they say
  triage did not finish; nothing else changes.
- **Settings.** `triage.mode` (`on`, the default, or `off`), `triage.timeout` (10m) and `triage.max_turns` (25). It
  uses the plan's default model and effort (its `# model:` and `# effort:`), else the project's `package`
  setting, else the config's `run.model` and `run.effort` ([Models by project](SETTINGS.md#models-by-project)). A run keeps the triage settings it started with.
- **Cost.** One session, counted in the run's cost as `triage`, through the queue like any other. It runs without
  a memory cap, so a run that requires one (`--require-cap`, `memory.require_cap`) gets no triage and a warning.

### Flows and sync

`wavego flow add <flow> <plan>... [--dry-run] [--json]` adds stored plans to the end of a running flow
([Flows](FLOWS.md#f6-adding-plans-to-a-running-flow)).
`wavego flow create <plan>... [--name N] [--branch] [--dry-run] [--json]` makes a [flow](FLOWS.md) of stored plans of
this repository and starts its supervisor (unit `wavego-flow-<id>`); `--branch` runs the flow on `flow/<name>` and
opens one closing pull request, `--dry-run` writes nothing and prints the lanes, then each plan's estimate line and
`the flow:` line ([Estimates](#estimates)). `flow status <flow> [--json]`,
`flow list [--all] [--json]`, `flow stop <flow>` (nothing new starts; what runs ends), `flow resume <flow>` and
`flow answer <flow> <plan> <text>` (`skip`; `retry` to land again; any other text lands again with it as the
fix sessions' note, `land --note`) follow and steer it. While the flow goes on, `flow status` prints under it when it
will be done and what it will have cost (`done about 03:30 (01:50 to 05:10), about $92`) and each plan's expected time,
or why there is none; `--json` has them as `finish` ([When it will be done](FLOWS.md#when-it-will-be-done)). `run` also takes `--base
<branch>` and `--from <ref>` (a run on a given base, refused with `--after`).

`wavego sync [--branch <b>]` switches the main folder to the branch (default the remote's default branch), fetches
and fast-forwards it to the remote's, and says what it moved off and how many commits it pulled. It refuses and
changes nothing, naming what it found: changes (up to 20 paths), a merge, rebase or cherry-pick in progress, local
commits not on the remote, a run or land working in the main folder, or no remote. It never stashes, discards,
resets or forces.

### Progress reports

`wavego progress <project>` gathers from wavego's own history how the project did in a range (`--days N`, 7 by
default, or `--from` and `--to`), keeps the report in `$WAVEGO_HOME/projects/<project>/reports` (the last 20) and
prints its numbers, its address on the page (`/reports`) and its file. One read-only session then writes a short
story: what moved, what is stuck, what is next; a sentence with a number that is not in the data is left out.
`--no-story`, or `progress.story = false`, starts no session. `--detach` writes the story in the background.

### Questions

Five kinds of question are kept for you in one inbox. Blocking ones are "waiting on you"; defaults are "to review".

| Kind | Id | Blocking | Where it comes from | Answering it |
|---|---|---|---|---|
| `package` | `p:<run>:<pkg>` | yes | a package session that ended with `STATUS: question` | the same session is resumed with your answer |
| `ticket` | `t:<project>:<issue>` | yes | a ticket in state `question` | your text is posted on the issue through `gh` (on a Jira ticket, on the Jira issue with the token), and a poll of the repository starts |
| `stopped` | `s:<run>` | yes | a plan run that ended `stopped` or `interrupted`, except at its budget | the run is resumed in the background with your text as its note |
| `flow` | `f:<flow>:<plan>` | yes | a plan of a [flow](FLOWS.md) stuck after its land | `skip` (or `--overrule`) skips the plan and lets its dependents start; anything else queues the land again |
| `default` | `d:<run>:<pkg>:<n>` | no | item n under `QUESTIONS FOR A PERSON` of a package or integration (`batch-<n>`) report | `--confirm` closes it; `--overrule <text>` closes it and records your text |

```
wavego questions                                  # open questions, blocking first, oldest first
wavego questions --all --json                     # also closed and older ones, as JSON
wavego answer p:demo-20260102-030405:1.2 "Keep the old rows; add the column as nullable."
wavego answer d:demo-20260102-030405:1.1:2 --confirm
wavego answer d:demo-20260102-030405:1.1:2 --overrule "Use UTC everywhere."
wavego answer s:demo-20260102-030405 -            # - reads the text from standard input
```

`wavego questions` reads the runs in the store and the tickets of `tickets.repos`. Defaults and stopped runs are
listed for runs of the last `retention.questions` (14 days), and `--all` adds the older ones; package and ticket
questions are listed whatever their age. `wavego answer` prints what it did, and refuses an unknown or closed id,
an empty text where one is needed, `--confirm` or `--overrule` on anything but a default, and a ticket that is no
longer in `question`.

A package that asks is in state `question`: its session has ended and holds no memory; its worktree, branch and
session id are kept. The other packages of the batch go on, the integration waits for it, and the run stays active
with no timeout until you answer. `wavego status` shows the package as `question` with the id, the run says
"waiting on you: N questions", and when nothing else is under way the forecast says so instead of a finish time.
A running supervisor looks for the answer every 5 seconds; a second answer before it is picked up replaces the
first. When the run has no live supervisor (stopped, interrupted, or its process died) the answer is recorded and
the run is resumed in the background, in the run's own repository, wherever you answer from. A resumed run
continues answered packages and goes on waiting for the others. A drain or a stop works as usual and keeps the questions. A report with `STATUS: question` and no
`QUESTION:` line is not a question: the package is stopped, "asked without a question".

An answer that resumes a run (`package` without a live supervisor, `stopped`) waits up to 30 seconds for the
resume to be accepted, on the page, the command line and in the chat alike. When the resume is refused you get its
reason word for word, the question stays open, and your text is kept in `answers.jsonl` with the reason under
`refused`; send it again once the reason is gone. A refused try is not listed under "Owner's answers". When the
resume has not answered after 30 seconds it goes on, the question closes, and you are told to look at the run in a
minute.

`wavego resume <run-id> --note "<text>"` (`--note -` reads standard input) gives the text, under "A note from the
owner", to every session that resume starts or continues. By run id it works from any folder: the run is resumed in
its own repository. A plan folder, a stored plan's name or no argument mean the repository of the working folder.
Notes are kept as `notes/resume-<n>.md` in the run folder,
answers in `answers.jsonl` there (a ticket's in `tickets/<issue>.answers.jsonl` of the project's store folder). The
run report and the summary list answers, overrules and notes under "Owner's answers". What the commands an answer
starts print is in `$WAVEGO_HOME/questions.log`.

### Notifications

When a run finishes, stops, is interrupted or is cancelled, and when the pressure guard stops a session or a
rate limit pauses the queue, wavego notifies you: with `notify.desktop = true` a desktop notification through
`notify-send` when it is installed and a session bus can be reached, and with `notify.command` your own command,
run through the shell for at most ten seconds with `WAVEGO_RUN_ID`, `WAVEGO_STATUS`, `WAVEGO_PROJECT`,
`WAVEGO_REASON`, `WAVEGO_COST` and `WAVEGO_REPORT` set. The notification of a run that had triage also says its
kind and next step. A notification that fails is one line in the
supervisor's log, never a failed run.

A package that asks and a ticket that enters `question` notify through the same two channels, unless
`notify.questions = false`. The desktop notification is titled "wavego: a question" and reads `<project> <run or
#issue>: <first question line>`. Your command gets `WAVEGO_STATUS=question`, `WAVEGO_QUESTION_ID`, `WAVEGO_QUESTION`
(the text, at most 1000 characters), `WAVEGO_URL` (the page's address + `/questions#<id>`), `WAVEGO_RUN_ID` (empty
for a ticket) and `WAVEGO_PROJECT`.

```toml
[notify]
command = 'echo "$WAVEGO_PROJECT: $WAVEGO_STATUS ($WAVEGO_COST USD)" >> /home/user/wavego-runs.log'
```

### Outcomes

Each run's history line keeps its outcome: resumes per package and in total, failed integrations, rate-limit
pauses, pressure stops, uncapped sessions, the pull request's address and whether it was merged (`wavego gc`
looks that up at most once a day per open pull request, never for a repository without a remote). The run
report has an "Outcome" block, and the page's Overview shows runs by outcome, filters on them (`outcome:resumed`),
and estimate against measured memory per project and class.

### Serve, remote and pair

`wavego serve` answers the page on `serve.addr` (default `127.0.0.1:7878`), read-only for strangers and with no
sign-in. `--remote <host:port>` (for example `0.0.0.0:7443`) adds a second listener with TLS for paired phones; the
loopback one stays. It makes a self-signed certificate on first use in `<config folder>/wavego/remote/`, prints its
SHA-256 fingerprint and a line `remote on <addr> for paired phones at https://<public>/`. `--public <host[:port]>`
is the address a phone uses (a port forward or a dynamic DNS name; it goes into the QR code and the certificate);
without it wavego takes the machine's first non-loopback address and the listener's port. `--public` needs
`--remote`. While it runs, `serve` keeps `<WAVEGO_HOME>/remote.json` for `pair` and `doctor`.

`wavego pair` needs a running `serve --remote`. It makes a pairing code (single use, 10 minutes) and prints a QR code
of `https://<public>/pair#<code>`, the same address as text and the certificate's fingerprint to compare.
`wavego pair --list` lists the paired devices (name, paired, last seen) and `wavego pair --remove <name>` ends one
at once; an unknown name is an error. Devices are in `<WAVEGO_HOME>/devices.json`. The whole story, with the router
and Tailscale steps, is in [REMOTE](REMOTE.md).

### Doctor


`wavego doctor` prints one line per item (`ok`, `warning` or `failed`, and what to do): first the build (`version`, the line of
`wavego version`), then the config file, where
the model and effort come from (`model`, then one `models` line per project of
[`models.by_repo`](SETTINGS.md#models-by-project), and a `model` warning for each setting that pins a version),
git, the `claude` command (a warning when it is too old for the newest models) and the flags wavego passes to it (checked against its
`--help`), `gh` and whether Copilot can be requested as reviewer, Docker, whether a run started from this
environment can cap its sessions in systemd scopes (and why not), whether a detached run gets a systemd user service
of its own (`detach`, and why not), for a repository with `.wavego/services.conf` a `shared` line (the file's lines, its
commands, the Compose version), for tickets the timer (with a warning when its service lacks `KillMode=process`:
run `wavego tickets timer install` again), for a repository on Jira a `jira` line (the site, the token, each project, the token file's mode), memory against the configured reserve, floor
and estimate with the estimates the queue has learned, which notifications a run sends, the page's address and
refresh periods, a `remote` line (on or off, the address, the certificate's fingerprint and expiry, the paired devices), the limits of `wavego check` (slots and how many are in use now, niceness, cores), the store folder, the purge settings, and for the current repository the preconditions of a run
and each plan it finds. It exits 1 only when an item failed.

### Estimates

An estimate is a wall time and a cost, each as a low, a middle and a high value (the 25th, 50th and 75th percentile of past packages of the project with the same model, effort and type, plus one integration per batch), with its basis. A graph plan is laid out by what waits on what: every merge counts as a part of a join session, as large as the share of packages that needed one in the project's past graph runs (a third of an integration while there are none), and one integration at the end stands for the finishing session. The dry run's start order is a second, simpler reckoning: it counts no merges, takes one past package as enough and gives a time even without any. With fewer than 5 matching packages in the project it uses all projects with the same model and type and says so; with fewer than 5 there, it gives no numbers and says "not enough past packages to estimate (n found)".

A flow adds each plan's land: the median, 25th and 75th percentile land time per pull request of the project's past lands
(20, 15 and 40 minutes with fewer than 3 lands), one per plan (a flow runs each plan with `--pr plan`). Lanes run side
by side, lands one at a time, so the flow's wall time is the longest lane (its plans' runs and lands), or the sum of every
land if larger. Costs add up.
Shown by `wave_plan put`, `run --dry-run`, `wave_flow create` with `dry_run`, `flow create --dry-run` and the Flows page's
Preview lanes. Estimates are not on the Queue page, and costs are taken as they were.
