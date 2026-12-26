# The plan format

A plan is a set of files, in one of two places:

- **The plan store** (the usual place): `$WAVEGO_HOME/projects/<project>/plans/<name>/`, outside any repository.
  `wavego plan put <folder> [--name N]` or the `wave_plan` tool stores it; `wavego run <name> --all` or
  `wave_start` starts it by name.
- **A folder in the repository**, by convention `docs/<plan>/`, committed on the feature branch before the run
  (or committed by `--prepare`). `wavego init docs/<plan>` writes a small working one to start from.

How wavego uses a plan is in [DESIGN.md](DESIGN.md).

| File | Needed | What it is |
|---|---|---|
| `RUN.tsv` | always | the prefix, the settings, the batches and one row per package |
| `IMPLEMENTATION_PLAN.md` | always | one section per package, plus the shared rules every package gets |
| `INTEGRATE.md` | optional | the prompt of the integration session; replaces the built-in one |
| `INTEGRATE_EXTRA.md` | optional | added under the built-in integration prompt |
| `INTERFACES.md` | optional | numbered sections (`§1`, `§2`...) of shared types and file owners |
| `SPEC.md`, `README.md` | optional | for people and for sections that name them; never put in a brief whole |
| `PROGRESS.md` | optional, repository folder only | for people; a stored plan refuses it |
| `notes/<pkg>.txt` | optional | extra notes for one package (also `--notes PKG=FILE`) |
| `tickets/<pkg>.md` | optional | the tickets of one package, given to its session |

A repository can add rules for every session of every plan in `.wavego/RUNNER.md`.

A brief starts with what is the same for every package of the run (the runner rules, `.wavego/RUNNER.md`, the
plan's shared sections), so the model's cache is shared between packages; see "Briefs and prompts" in
[DESIGN.md](DESIGN.md).

## Stored plans

- A name is lowercase letters, digits, `.`, `-` and `_`, at most 64 characters, not starting with a dot. A
  name ending in `.prev` or starting with `.put-` (the temporary folder of a put) is refused.
- Only the files above are accepted (`PROGRESS.md` is not), with no absolute path and no `..`. A file may be
  512 KB, a plan 4 MB and 200 files.
- A plan is checked when it is put: it must load, and every package needs its section. All problems come back
  together and nothing is stored.
- Putting a name again replaces the plan whole, keeping the one before as `<name>.prev`. A run keeps the copy
  it started with, in `plan/` of its run folder; `wavego resume --reload-plan` takes the stored plan again.
- An interrupted put is repaired when the store is next opened: a plan whose folder is missing gets its
  `<name>.prev` back, and a half-written temporary folder is removed, each with a warning.
- A stored plan can wait for another run: `wavego run <name> --all --after <run-id|plan>` (MCP: `after`). Its
  branch is made when the waiting run is created; when the earlier run finishes, the stored plan as it is then
  is copied into the run folder and the run starts.
- It needs no commit, no `prepare`, no `PROGRESS.md` and no `INTEGRATE.md`. The owner's checkout may be on any
  branch with any changes; wavego creates `feat/<prefix>` from the base branch when missing and works in
  `../<repo>-<prefix>-run`. `# purge:` is ignored.
- Sessions find the whole plan in the run's `plan/` folder, named in their brief and in `WAVEGO_PLAN_DIR`. It is
  outside the repository and must not be copied into it. A rule that asks for a `PROGRESS.md` update is
  overridden by a line in the brief.
- A Reads path is taken from the repository; a plan file such as `SPEC.md` or `notes/1.2.txt` is found in the
  plan.
- `wavego plan list`, `show <name> [file]`, `export <name> <folder>` and `remove <name>` manage them. A plan
  with an active or waiting run cannot be removed. `wavego gc` removes one `retention.plans` (default 720h)
  after its last run ended; a plan never run is kept.

## Carried notes

A line `wiring: <text>` in a package report is a note for the last batch. When a batch's integration finishes,
wavego collects these lines word for word with the package id, and puts all of them into the briefs of the last
batch's packages under "Notes carried from earlier batches". The run report and the run page list them. This
holds for stored plans and repository folders.

## RUN.tsv

```
# prefix: demo
# title: Demo: a to-do list with due dates
# base: main
# effort: medium
# integrate-effort: high
# timeout: 90m
# idle-timeout: 15m
# pr: plan
# type: feature
# batch: 1.1 1.2 1.3
# batch: 2.1
# package	tickets	title	hold	model	effort	type
1.1	-	Storage of items		-	-	contracts
1.2	-	Due dates		-	high	-
1.3	-	Docs of the item store		sonnet	low	docs
2.1	-	The list page	hold	-	-	-
```

Fields are separated by tabs.

### Header keys

Lines `# key: value`. Unknown keys are ignored; a `#` line that is not a known key is a comment.

| Key | Value |
|---|---|
| `prefix` | required. Names the branches (`feat/<prefix>`, `wt/<prefix>/<pkg>`, `pr/<prefix>/batch-<n>`), the run ids and every commit message. |
| `title` | the plan's title, used for the pull request |
| `base` | the branch pull requests target; default `main` |
| `model`, `effort` | the default model and effort of every package session |
| `integrate-model`, `integrate-effort` | the same for integration sessions |
| `timeout` | the ceiling on a session's total time, such as `4h` (default `run.timeout`, 4h) |
| `idle-timeout` | a session's stall time: how long it may make no progress (no output, no CPU, no file change), such as `20m`; sets `run.stall_timeout` for the plan. The key keeps its old name; there is no `stall-timeout` key |
| `mem` | a fixed memory estimate per session, such as `4G`, in place of the learned one |
| `check-mem` | the memory cap of every `wavego check` in the plan's package and integration sessions, such as `8G` or `off`; given to them as `WAVEGO_CHECK_MEM`, over the config's `check.memory` (default `4G`) |
| `turns` | the turn budget of every package without a `turns` value, a whole number such as `40`; default: an estimate from history, else 40 |
| `budget` | the dollars a run of the plan may spend before it drains, such as `25` or `$25`; `--budget` overrides it, and it overrides `run.budget` |
| `pr` | `none`, `plan` (one pull request at the end; stacked parts when its real code is over `pr.max_lines`, see [LANDING.md](LANDING.md#viewed-marks-and-the-size-limit)) or `batch` (one stacked pull request per batch) |
| `mcp` | `none` (sessions start without your MCP servers) or `inherit`; over the config's `run.mcp` |
| `purge` | `plan` (archive the plan folder and remove it from the feature branch when the run finishes) or `keep`; ignored for a stored plan |
| `services` | the plan's default for the `services` column: `none`, `all` or compose service names; see "Services" |
| `integrate-services` | what integration sessions may start; default: the plan's `services` |
| `type` | the plan's default for the `type` column |
| `batch` | one line per batch, in order: the package ids of the batch, separated by spaces |

### Columns

The column header is the first comment line whose first field is `package` and that contains a tab. Columns
are found by name, in any order; unknown names are ignored. Without that line the columns are `package`,
`tickets`, `title`, `hold` by position.

| Column | Value |
|---|---|
| `package` | the package id, a string: `1.10` is not `1.1` |
| `tickets` | the package's ticket keys, separated by spaces, or `-` |
| `title` | a short title |
| `hold` | `hold` stops the run before this package's batch, unless `--unhold` |
| `model` | the model of this package's session, over the header's |
| `effort` | `low`, `medium`, `high`, `xhigh` or `max`, over the header's |
| `services` | the containers this package may start: `none`, `all`, or compose service names separated by commas; empty or `-`: the plan's `# services:` |
| `type` | what kind of work the package is, one lowercase word; empty or `-`: the plan's `# type:`, else none |
| `turns` | the package's turn budget, a whole number; empty, `-` or 0: the header's `# turns:`, else an estimate |

Every non-comment, non-empty line is a row. A field that is empty or `-` is unset. A session's model and effort
are the row's, else the header's, else the project's and the machine's settings, in the order of
[Models by project](SETTINGS.md#models-by-project). Values are passed unchanged.

Leave the model out unless a package needs a different one: a model the plan names always wins over the project's
setting. Name an alias (`opus`, `sonnet`, `haiku`), never a version; a pinned version is warned about.

### Turn budgets

`wave_plan put` and `wavego run --dry-run` also give an estimate of the plan's wall time and cost from past runs
([Estimates](COMMANDS.md#estimates)).
A package finishes in about 40 turns. `wave_plan put` and `wavego run --dry-run` list each package's estimate and
warn about each one over `run.turn_too_big` (default 60): split it. A package that passes its budget times
`run.turn_budget_margin` is asked to wrap up; see [SETTINGS.md](SETTINGS.md#turn-budgets-and-the-wrap-up).
The same commands warn about a Reads entry inlined and never used in each of the project's last three runs that
inlined it: name a line range or drop it.

### Type

A type is a free lowercase word; the usual ones are `contracts`, `feature`, `tests`, `wiring`, `fix`, `docs`
and `cleanup`. wavego does not act on it: it keeps it in the run's history, `wavego run --dry-run` prints it with
each package's model and effort (and lists the packages whose model differs from the plan's default), and the
page filters on it (`type:docs`) and shows how each model did per type ("Models by type" on the Overview). The
skill ([skills/wavego/SKILL.md](../skills/wavego/SKILL.md)) gives the rules for choosing a model by type.

### Services

A plan with neither the `services` column nor the `# services:` header is as before: its sessions may start
what they like, and their memory is learned as one class. A plan with either sets, per package:

- `none`: no container. Use it for every package that needs no database or other service, such as code with
  unit tests and fakes, documentation, the CLI. Its session is class `bare`, estimated at
  `memory.bare_estimate` (2 GB) until something is learned, so several run where one full stack would fit.
  With the column and no header, `none` is the plan's default.
- a list such as `db,cache`: exactly those services of the repository's compose file, started in the
  worktree's own compose project with `docker compose up -d db cache`. Class `svc:cache,db`.
- `all`: the whole stack, class `stack`, at the default estimate.

The brief says what the session may start. A service that ran without being allowed is a warning in the run
report naming it. A name the compose file lacks is an error at `--dry-run` and at the start of a run.
`wavego run --dry-run`, `wavego queue` and the page show each package's services, class and estimate.

### Errors

No prefix; a package in two batches; a batch naming a package with no row; a duplicate row; an empty batch; a
value of `mcp` or `purge` that is not one of the above (with its line). Every package of a run must also have a
section in `IMPLEMENTATION_PLAN.md`.

## IMPLEMENTATION_PLAN.md

- Three shared sections go into every brief when present, by their heading text: "Rules for every package",
  "Check sets" and "Definition of done". Each ends at the first package heading inside it.
- A package's section is the heading, at any level, whose text starts with the package id followed by a space
  (`### 1.2 Due dates`), up to the next heading of the same or a higher level.
- The section's **Reads** line names the files the package must change or imitate. Each file path on it is put
  into the brief: whole up to `run.inline_file` (12K), as an outline with line ranges when larger, together up
  to `run.inline_total` (60K). `file.go:40-120` takes only those lines; text in parentheses after a path is kept
  as a note. Name exact files, not whole folders, and not what is merely related: every file named is carried
  on every turn of the session.
- When the section names `INTERFACES.md §N`, the section of INTERFACES.md whose heading contains `§N` goes into
  the brief. When it names none, the brief lists the file's headings and its path.
- Say in each section which files the package owns, what to do, which check set to run, and what proves it is
  done. Nothing else of the plan reaches the session.

## The integration prompt

The session that merges a batch in the run checkout, once every package of the batch is done, follows a prompt.
Every plan, stored or in a repository folder, gets the **built-in** one (`wavego plan show --integrate` prints
it): confirm branch and tree,
require every package done, merge with `--no-ff`, apply the `integration:` notes, run the plan's full check set,
commit, write the batch report. It resolves a conflict only when both changes are independent lines, or when the
reports or notes of the packages involved say what the result must be, and the batch report says how and why.
Otherwise it aborts the merge and stops, with a line `STOPPED FOR: <one sentence, a question when a person must
choose>` in the report; that sentence is the run's reason. Two files change the prompt:

- `INTEGRATE_EXTRA.md` is added under the built-in prompt. A part headed `## Batch <n> only` goes to that batch
  alone. Write only what an integration must do beyond the usual.
- `INTEGRATE.md` replaces the built-in prompt whole (then `INTEGRATE_EXTRA.md` is not used). It is optional for
  every plan, a repository folder included; without it the dry run says "prompt built-in". It must ask for the
  `STOPPED FOR:` line itself; without one a stop reads "the batch report has no STATUS: done line".

The integration brief also holds the plan's "Rules for every package" and "Check sets" sections and the first
section of `INTERFACES.md` (the owners).

wavego fills these in:

| Placeholder | Becomes |
|---|---|
| `{batch}` | the batch number, from 1 |
| `{packages}` | the batch's package ids, separated by spaces |
| `{prefix}` | the plan's prefix |
| `{run_dir}` | the run's folder in the store |
| `{reports_dir}` | the folder holding the package folders with their reports |
| `{report}` | the absolute path where the batch report goes |

Above the prompt wavego puts a header with each package report's path and digest. The integration must merge
the `wt/<prefix>/<pkg>` branches into `feat/<prefix>`, apply the reports' `integration:` notes, run the checks,
commit, and write the batch report with `STATUS: done`, leaving the run checkout clean on the feature branch. It does
not push or open pull requests: wavego does.

## Packages that can run at the same time

The packages of one batch run at the same time, each in its own worktree branched from the same commit. They
merge cleanly only when:

- **The files are disjoint.** Give every file to exactly one package of a batch; INTERFACES.md §1 is the usual
  place for that table. Shared files (`go.mod`, a router, a registry) belong to one package, or to the
  integration, and the others write an `integration:` note with the exact change.
- **Contracts come first.** Types, interfaces and stubs that several packages build against go in an earlier
  batch, so the packages of a later batch only fill them in.
- **Each package is checkable alone.** Its tests pass without the other packages of its batch.
- **A package fits one session.** A brief of a few pages. It may make several commits: one after each finished
  step or group of steps. A package of many slow steps (a device or browser walk) is split into packages of
  about six to eight steps.

## The report

Each session writes its report to the path its brief names:

```
PACKAGE: 1.2 Due dates
STATUS: done | stopped | question
COMMIT: <hash or none>
BUILT: <2 to 5 lines>
CHECKS: <each check and its result>
READINGS: <decisions taken and why>
integration: <one line per change needed in a file the package does not own, or none>
wiring: <a note for the packages of the last batch; leave the line out when there is none>
DEFERRED: <anything left for later>
QUESTIONS FOR A PERSON: <or none>
STOP REASON: <only if stopped>
QUESTION: <only if question: numbered lines, each answerable in a sentence or two>
DEFAULT: <only if question: what the session would do without an answer>
```

A session ends with `STATUS: question` only when the choice is the owner's and a wrong guess would throw away most
of the package's work. It commits what is finished first, and is continued in the same session with the answer
([Commands](COMMANDS.md#questions)). `DEFAULT` is shown to the owner and never applied by itself. Smaller choices
are decided and listed under `QUESTIONS FOR A PERSON`, one item per line or `- ` bullet, for the owner to confirm or
overrule later.

Write it as plain text, not inside a code block. It is read however it is wrapped: one surrounding code fence,
text before it (reading starts at the first line beginning `PACKAGE:` or `STATUS:`), Markdown headings, bold keys
(`**STATUS:** done`) or keys in any letter case. A report that cannot be read leaves the package `left` with
stage `report`, and its branch is kept. With several commits, `COMMIT` names the last. In a long list of steps,
note in the report which are done after each commit.

Only `STATUS: done` lets a package count as done. A package whose session was stopped (stalled, ceiling, memory,
or by the owner) with changes in its worktree is `left`: wavego commits them as a checkpoint, and a resume
continues from that branch. A branch whose last commit is a checkpoint counts only with `STATUS: done`. The integration session gets each report's `STATUS`,
`COMMIT`, `integration:` and `wiring:` lines and questions as a digest.

## Plans kept outside the repository

A plan does not have to be a folder of the repository. wavego has a **plan store**:
`$WAVEGO_HOME/projects/<project>/plans/<name>/`, plain files, one folder per project and plan. Nothing of a
stored plan is ever written into a checkout, a worktree or a commit.

```
cd /home/user/src/example-app
wavego plan put /home/user/plans/demo # check a folder of plan files and store it as "demo" (--name for another)
wavego plan list                      # the stored plans of this repository's project, with their last run
wavego run demo --all --dry-run
wavego run demo --all
```

`wavego plan show demo [file]` lists a stored plan's files or prints one, `wavego plan export demo <folder>`
writes them into a new or empty folder and `wavego plan remove demo` removes the plan (refused while a run of it
is active or waiting). A chat does the same with the `wave_plan` tool and starts the plan by name.

- **Files.** `RUN.tsv` and `IMPLEMENTATION_PLAN.md`; optionally `SPEC.md`, `INTERFACES.md`, `INTEGRATE.md`,
  `INTEGRATE_EXTRA.md`, `README.md`, `notes/<pkg>.txt` and `tickets/<pkg>.md`. Any other file is refused. A file
  may be 512 KB, a plan 4 MB and 200 files. A name is lowercase letters, digits, `.`, `-` and `_`, at most 64
  characters, not starting with a dot. A name ending in `.prev` (where the version before is kept) or starting
  with `.put-` (the temporary folder of a put) is refused.
- **Recovery.** A put that is interrupted never loses a plan. When the store is next opened, a plan whose folder
  is missing while its `<name>.prev` exists gets the `.prev` back, and a half-written temporary folder is removed,
  each with a warning naming it.
- **Checked when put.** Every problem comes back in one answer and nothing is stored. Putting a name again
  replaces the plan whole; the version before is kept as `<name>.prev`.
- **What it does not need:** a commit, `--prepare`, a `PROGRESS.md` (wavego records the progress itself) or an
  `INTEGRATE.md` (the integration prompt is built in; `wavego plan show --integrate` prints it). An
  `INTEGRATE_EXTRA.md` adds to that prompt; an `INTEGRATE.md` replaces it whole.
- **Starting.** The owner's checkout may be on any branch with any changes. wavego makes
  `feat/<prefix>` from the plan's base branch when it does not exist, and starts in `../<repo>-<prefix>-run`. When a folder of the repository
  has the same name, wavego asks which: `store:<name>`, or `./<name>` for the folder on the command line.
- **Frozen into the run.** The plan is copied to `plan/` in the run folder at the start, and the run uses that
  copy. Putting a new version does not change the run; `wavego resume <run-id> --reload-plan` takes the stored
  plan again, without redoing packages already done.
- **What sessions see.** The brief carries what the package needs and names the run's `plan/` folder, which the
  session may read (it is also `WAVEGO_PLAN_DIR`).
- **Carried notes.** The `wiring:` lines of earlier batches' reports are put into the briefs of the last batch.
- **Afterwards.** Nothing is purged from the branch. `wavego gc` removes a stored plan once its last run ended
  more than `retention.plans` ago (default 720h, 30 days; 0 keeps them for ever) and none of its runs is
  unfinished. A plan never run is kept.

A stored plan can be chained: it waits for another run with `--after` (MCP: `after`), as a repository folder
does (see "Chained runs").
