# The MCP server

`wavego mcp` speaks the Model Context Protocol on stdin and stdout (newline-delimited JSON-RPC 2.0). It lets a
chat assistant list, start, stop, resume and read runs, pass on the owner's answers to their questions, look at the
page, tidy the board and report on a project, only in the repositories the config allows. The
[skill](../skills/wavego/SKILL.md) tells an assistant how to use it.

## Setup

`wavego setup` does all of it in one command: it allows the current repository, registers the server with Claude
Code and Claude Desktop, and installs the skill. Every step, its flags and doing it by hand are in
[SETUP.md](SETUP.md). The two steps that matter for the server:

1. Allow the repositories the server may run in. From inside a repository, `wavego allow` adds it; `wavego
   allow /home/user/src --parent` allows every git repository directly inside that folder, now and later.
   `wavego allow --list` shows the list and the repositories each folder covers; `--remove` takes an entry
   out. The command rewrites only the `[mcp]` table of `~/.config/wavego/config.toml` and keeps every other
   line as it was, comments included. The table it writes looks like this:

   ```toml
   [mcp]
   allow_repos = ["/home/user/src/example-app"]
   allow_parents = ["/home/user/src"]
   ```

2. Add the server to your MCP client's configuration with the absolute path of the binary (`claude mcp add
   --scope user wavego -- <path> mcp` for Claude Code). Most clients take a JSON entry of this shape:

   ```json
   {
     "mcpServers": {
       "wavego": { "command": "/home/user/.local/bin/wavego", "args": ["mcp"] }
     }
   }
   ```

   Restart the client. The seventeen tools appear under the `wavego` server.

The server reads the config at the start of every tool call, so a change to the allow list applies at once,
without a restart.

The server itself is the binary the client started, and it goes on answering after an install until the client is
restarted. When the binary's file has changed (looked at during a tool call, at most every 30 seconds) and the new
one gives another version to `--version`, the answers of `wave_projects`, `wave_status`, `wave_start` and
`wave_plan` carry a second text block after the answer, which is unchanged: `note: this chat still uses wavego
<old>; <new> is installed. Quit the Claude app completely and open it again to use it. Runs are not affected.`
Errors get no note, nor does a file that is missing for a moment or a version that cannot be read. After an
install, quit the app and open it again; closing its window may not stop the server. The server never restarts or
ends itself for this.

## What a chat can do

A chat submits a plan with `wave_plan` (`put`, `get`, `list`, `remove`) and starts it by name with `wave_start`,
with no terminal and nothing written into the repository; `wave_start` with `prepare: true` still starts a plan
folder that was written but not committed. Runs are followed later with `wave_status`, which lists active and
waiting runs, carries each batch's integration state and, while a run is active, its forecast. A run id alone finds
a run in any allowed repository. `wave_report` gives a short summary by default and the whole report with `full`.
With `wave_land` it lands pull requests when the owner asks for it in the chat. With `wave_flow` it runs several stored plans one after another, with `wave_test` it tests the app by its `.wavego/TESTS.md`, and with `wave_sync` it brings the owner's main
folder up to the remote once they merged, instead of asking them to check out main. With `wave_tickets` it opens an issue as a ticket (`create`, signed in as you, so the label
counts), lists and shows the tickets, and starts a poll now (`poll`). With `wave_answer` it lists what waits on the
owner and answers a question in the owner's words. With `wave_look` it shows a picture of a page, with `wave_tidy` it
removes things from the board on the owner's word, and with `wave_progress` it says how a project is going.

[skills/wavego/SKILL.md](../skills/wavego/SKILL.md) is a skill for chat assistants with the server connected: when to
use wavego, how to write a plan whose packages can run at the same time, which tool to call when, and what never to
do. `wavego setup` installs it for Claude Code and writes a zip to upload in a Claude app; or paste it into your
assistant's instructions.

## Tools

Every tool returns within a second or two (a `wave_land` dry run within 30 seconds) and none waits for a run: a run
started through the server runs detached, in a systemd user service of its own when there is a user manager (found
also when the chat application passes the server no `XDG_RUNTIME_DIR`), so it survives the chat application closing
([Detached runs](DESIGN.md#detached-runs)). It is followed later with
`wave_status` and read with `wave_report`.

| Tool | Input | Does |
|---|---|---|
| `wave_projects` | `repo` (optional) | the allowed repositories (those of `allow_repos` and every repository directly inside a folder of `allow_parents`) and their plans with a RUN.tsv, with each plan's active run and the runs waiting for it; stored plans are listed too, marked `stored`; every repository entry carries `wavego_version` (the line of `wavego version`) and, only when another version is installed than the one answering, `wavego_installed` (that version, as `wavego --version` gives it), and the answer when no repository is allowed ends with `wavego_version: <line>` |
| `wave_plan` | `action`, `repo`; `name` (not for `list`); `files` for `put`; optional `file` for `get` | the plan store. `put` checks a map of file name to text and stores it, answering with the package count, the batches (a graph plan is one), warnings, for a graph plan `graph` (`{"longest_chain": ["0.1", "1.1", "2.1"], "longest_time": "1h35m", "at_once": 2}`: the packages of the longest chain, its time without the merges, and how many packages can run at once) and an `estimate` (`{"wall": ["1h10m", "1h35m", "2h20m"], "cost": [18.4, 24.9, 33.0], "basis": 41, "from": "this project"}`: low, middle, high; or `{"none": "not enough past packages to estimate (3 found)"}`), or every problem; `get` lists the files with sizes, or returns one file's text; `list` gives the stored plans with their last run and its status; `remove` deletes one with no active or waiting run. Nothing is written into the repository. |
| `wave_start` | `repo`, `plan` (a folder, or a stored plan's name; `store:<name>` when both exist); optional `packages`, `pr`, `max`, `after`, `branch`, `prepare` | starts a detached run: every batch, or the packages named as one batch. In a graph plan the packages named must include all they are after; the refusal gives the ids to add. With `after` (a run id or a plan folder) the run waits for that run to finish, then merges its branch and starts. With `prepare` it first makes the run's branch `feat/<prefix>` and commits the plan folder alone (`wavego run --prepare`); the result's `prepared` is the line that says what it did. Returns the run id at once. Never replaces an unfinished run of the same prefix. |
| `wave_status` | `run` or `repo` (both optional) | one run (found by its id in any allowed repository), or every active **and waiting** run (a waiting run has `"status": "waiting"`, `after`, `branch` and no batch started): batches, packages, states (`held` for a package or batch a hold kept from starting), queue positions, what a waiting run waits for. Each batch has `integration` (`pending`, `running`, `done` or `failed`); a graph run is one batch whose packages have `waits_on` (what they still wait on), `holds_up` (how many wait on them, directly or not) and `merged` (a done package without it waits for its merge), and whose `joins` list its join sessions (`name`, `status`, `why`: `conflict`, `check` or `notes`, `reason`); an active run has `forecast` (`finish`, `finish_low`, `finish_high`, `cost`, `cost_low`, `cost_high`, `basis`: how many past packages it rests on), recomputed at every call from what is left now and never in the past (when it would be, the finish is now plus one minute and the reason says "overdue"), or `forecast_reason` when there is too little history. A package with [containers](COMMANDS.md#services-of-a-check) has `containers` (while running, what they do, such as "waits for containers (db) for 2m"), `containers_place` (its place among the checks waiting) and `containers_waited_ms` (its finished waits). A run with [shared services](COMMANDS.md#services-of-a-check) has `shared_services`. With no `run`, the JSON is followed by one text line, the total of the active runs on the machine: "total: N active runs, cost $X (k partial), tokens T, S sessions running, D of A packages done, memory in use M" |
| `wave_report` | `run` (an id is enough); optional `pkg`, `full` | without `pkg`: the summary (status, outcome, the package table, totals, warnings, questions for a person, what is left to do) and the list of reports that can be asked for; with `full`, the whole run report, which says how to get the rest when it is cut; with `pkg`, one package's report (`1.2`, `batch-1` for an integration or a graph run's finish, `join-1` for a join session). Reading a finished run's report marks it read. `wavego report --summary` prints the same summary. After a run that had triage, both give its diagnosis near the top: kind, confidence, next step and cause. |
| `wave_stop` | `run` (an id is enough); optional `now` | drains the run (running sessions finish, no new ones start), or with `now` stops the sessions at once. A waiting run is cancelled. |
| `wave_resume` | `run` (an id is enough); optional `max`, `unhold`, `reload_plan`, `note`, `mem` | resumes a stopped run in the background. `mem` (`["2.1=16G"]`, `wavego resume <run> --mem`) gives a package a higher memory cap in this resume, only for work that really needs it. `note` is the owner's own note, given to every session this resume starts or continues (`wavego resume <run> --note`). `reload_plan` (`wavego resume <run> --reload-plan`), for a run of a stored plan, takes the stored plan again into the run's copy before it resumes, and the answer says so; use it after `wave_plan` `put` revised the plan of a stopped run. For a run of a plan folder in the repository it is refused with the reason (the run reads its folder anyway). `unhold` is a list of package ids of the run, or `["all"]`: it releases those holds without editing the plan (`wavego resume <run> --unhold ...`), records `pkg.unheld`, and the run does not stop for them again. An id that is not a package of the run is refused, named. |
| `wave_queue` | `repo` (optional) | the machine's session queue: what runs, what waits and why, a pause after a rate limit with its end, and the memory estimate per allowed project and kind with its `class` (`bare`, `stack` or `svc:<services>`) and its source (`learned from N sessions` or `default`). While containers are up or waited for, `containers` has `stacks`, `gb`, `waiting` and a `list` (`run`, `pkg`, `project`, `services`, `state`: `testing`, `idle` or `waiting`, `estimate_gb`, `since`, `idle_since`, `held_until`, `place`, `reason`; `shared`, "shared by 7 packages of <run>", for a run's shared services, and `state` `up`); `running` and `waiting` are sessions only |
| `wave_land` | `repo`; optional `prs`, `all`, `dry_run`, `no_merge`, `reviewed`, `note` | lands pull requests (`wavego land`): fixes what reviewers asked for, waits for the checks and merges. With `dry_run` it returns, per pull request, what it read and what it would do, and changes nothing; it may take up to 30 seconds and answers that it is still reading if it takes longer. Without it, starts a detached land run and returns its run id. `prs` and `all` together are refused. With `reviewed` (`wavego land --reviewed`) a pull request with no answer on GitHub counts as answered "reviewed", like `/land`. `note` (`wavego land --note`) is the owner's own words from the conversation, given to every fix session of the land under "A note from the owner", above the comments to fix; never write one for the owner. At most 2000 characters (longer is refused with the length); an empty note is no note. Call it only when the owner asked to land the pull requests. |
| `wave_tickets` | `action` (`create`, `list`, `show` or `poll`); `repo` (required for `create` and `show`; `list` and `poll`: only this one); `title`, `body`, `merge` for `create`; `state` for `list`; `number` for `show` | the tickets of the `[tickets]` repositories (README, "Tickets"; [tickets.md](tickets.md)). `create` opens a GitHub issue with `tickets.label`, and also `tickets.merge_label` with `merge: true`, signed in as the owner so the label counts; the answer has its number and address, and a warning when the signed-in login is not in `tickets.trusted`. `list` gives every ticket with its state, merge label, run, pull request, cost and reason, filtered by `repo` and `state`; `show` one ticket with its plan summary, questions, files, plan, run, pull request and the issue's last comment; `poll` starts one `wavego tickets poll` (`--repo` with `repo`): a poll that ends within a few seconds is answered with what it did, a longer one goes on in the background. A repository that is not in both `tickets.repos` and the allow list is refused. |
| `wave_flow` | `action` (`create`, `add`, `status`, `list`, `stop`, `resume`); `repo`; `plans`, `name`, `branch`, `dry_run` for `create`; `flow`, `plans`, `dry_run` for `add`; `flow` for `status`, `stop`, `resume` | flows ([Flows](FLOWS.md)): stored plans of one repository run one after another, each landed `--reviewed`. `create` and `add` are the owner's blessing (their word in the conversation), so call them only when they asked for it; `add` puts stored plans at the end of a running flow, each depending on every plan of the flow it overlaps that is not merged or skipped yet, and with `dry_run` returns the new lanes and writes nothing (`create` with `dry_run` also answers an `estimate` per plan and one for the flow, the shape of `wave_plan put`'s); both refuse with every reason, and with `dry_run` writes nothing and returns the lanes (what each plan waits for and why). With `dry_run`, `create` and `add` also give each plan `shared`, its "also changes" notes (the shared files it changes that did not order it, see `flow.shared_ok`), and `skipped`, the tokens of its §1 not read as paths. `status` gives one flow's plans with state, run, land and pull request (as `wavego flow status --json`); `list` the flows of the repository; `stop` lets what runs end and starts nothing; `resume` takes a stopped flow up again. `status` also gives each plan's `note`, the owner's words its last land went with. Use `status` to answer "when will this flow be done?": while a flow goes on, `status` and each flow of `list` have `finish` (`at`, `low`, `high`, RFC 3339 in UTC; `cost`, `cost_low`, `cost_high`, dollars; `basis`; `none`, why there is no finish; `waits_for_you`, a plan waits for the owner and the finish is of the rest) and `finish_line`, the same in one sentence in the machine's local time; each plan of `status` that is not merged or skipped has `finish` with `start`, `at`, `low`, `high`, or `why` it has no time ([When it will be done](FLOWS.md#when-it-will-be-done)). A plan stuck after its land is a `flow` question for `wave_answer`. |
| `wave_test` | `repo`; optional `where` (`local` or `staging`), `areas` | starts a detached test run of the repository's `.wavego/TESTS.md` (`wavego test --detach`): one session per area, findings filed as issues. Returns the run id; follow it with `wave_status` and `wave_report`. See [Tests](TESTS.md). |
| `wave_sync` | `repo`; optional `branch` | brings the main folder up to the remote (`wavego sync`): switches to the branch (default the remote's default branch), fetches and fast-forwards. Answers with the branch it left, the commits before and after and how many it pulled. It refuses and changes nothing when it finds changes (the paths, up to 20), a merge, rebase or cherry-pick in progress, local commits not on the remote (named), a run or land working in the main folder, or no remote. It never stashes, discards, resets or forces. |
| `wave_answer` | `action` (`list` or `answer`); for `answer`: `id`, `text`, `verdict` | the owner's questions ([Commands](COMMANDS.md#questions)). `list` gives the open questions of the allowed repositories (kinds `package`, `ticket`, `stopped`, `default` and `flow`): `id`, `kind`, `blocking`, `project`, `run` or `issue` (with `url`), `pkg`, `asked`, `text`, `default`, and for a stopped run `cause` and `next_step`, with `count` and `waiting_on_you`. `answer` answers one, recorded as by `chat`: `verdict` is `answer` (the default; package, ticket, stopped), or `confirm` or `overrule` for a default; the result's `did` says what happened. An unknown or closed id, a missing text and a question of a repository that is not allowed are refused. A chat answers only with the owner's own words or decision from the conversation. |
| `wave_look` | `page` (`overview`, `flow`, `run`, `timeline` or `test`); `id` (all but `overview`); optional `repo`, and for `overview` `range` (`24h`, `7d` by default, `30d`, `90d`, `all`) | answers a picture of that page and a line saying what it shows. Read only. The Overview shows only the allowed repositories' projects (or `repo`'s), without its filter panel; a flow only its own card; `timeline` the run's timeline; `test` a test run. The picture comes from a page server of its own on a free loopback port that refuses every write, and shows removed things too. It needs Google Chrome, Chromium or Microsoft Edge on PATH. |
| `wave_tidy` | `action` (`remove`, `restore` or `list`), `repo`; `items` (`{kind, id}`, kind `run`, `flow`, `plan`, `ticket` or `question`; at most 500) or `finished` | removes things from the board, restores them or lists what is removed ([Removing](PAGE.md#removing)). Nothing is deleted and every number still counts it. `finished: true` removes every finished flow, ended run and stored plan that ran since it was last put; with `restore`, every removed flow, run and plan. What is active, and a question a package or a flow waits on, is refused, each with its reason. A list answers at most 50 lines and how many more there are. For `remove` and `restore` only on the owner's word. |
| `wave_progress` | `repo`; optional `days` (default 7) or `from` and `to` (days such as `2026-12-01`), `story` (false: no session), or `report` (an id, alone with `repo`) | without `report` makes a progress report from wavego's history and answers its numbers and id at once, while one read-only session writes the story in the background (the setting `progress.story`); with `report` answers that report and, once the story is settled and a browser is there, a picture of it. The page lists the reports under `/reports`; the last 20 of a project are kept. A project with no run is refused. |

`wave_status` shows a package that asked as `question`, and an active run with such packages says "waiting on you";
when the run waits only on answers, the reason for no forecast says so. The summary of `wave_report` lists the open
questions with their ids, and "Owner's answers".

A chat submits a plan with `wave_plan` `put` and starts it by name with `wave_start`; it needs no commit and no
`prepare` (accepted, it only makes the branch). The owner's checkout may be on any branch and have changes: the
run works in `../<repo>-<prefix>-run` and never touches it. `after` chains a stored plan as it does a plan folder: its branch is made when the waiting run is
created, and the stored plan is read when the earlier run finishes.

A plan folder written into a repository but not committed can still be started with `prepare: true`: it copies
the folder into the run checkout, commits it there alone as `<prefix>(plan): <title>` and starts the run; the
owner's copy stays as it was, and other uncommitted files do not refuse it.

`wave_land` is for when the owner asks to land: an answer on GitHub decides (approve or a `/land` comment:
merge; comments: fix, then merge; request changes or a `/hold` comment: fix and wait for them). Call it with
`dry_run` first and show what it read; without `reviewed`, a pull request nobody answered is skipped.

A chat creates a ticket with `wave_tickets` `create` when the owner asks for a change to be done that way: the
next poll (within the hour with the timer, or now with `poll`) picks it up, plans it, runs it and opens a pull
request that closes the issue. Follow it with `show`; a question from the planning is answered by a comment on the
issue, or with `wave_answer` when the owner gave the answer in the chat. Pass `merge: true` only when the owner said wavego may also merge that pull request;
it is then landed only after the merge guard (size and sensitive paths).

`reviewed: true` is the owner's say-so in place of an answer on GitHub. A chat passes it when the owner asked
in that conversation to land those pull requests, whether or not they reviewed them, and never on its own. Then a pull request with no answer is landed as if
it had `/land`, and the comments of review bots are fixed or answered before the merge rather than passed on as
suggestions. An answer on GitHub still wins (`/hold` or a change request: fix and wait), and nothing else is
loosened. The dry run and the report say `answer: reviewed (say-so)`. Stacked pull requests are landed bottom up;
an upper one still aimed at a merged lower one's branch is re-pointed to where that one went, then merged.

A run stopped by a hold is `stopped: on hold before 1.1 (batch 2)`, not a failure: its batch and packages are
`held`, the integration is `not started`, and `wave_report` says in "Left to do" how to release it. A graph run on hold is `stopped: on hold before 2.1`: everything that does not wait
on the held package is merged by then.

An id found in no allowed repository is refused: `wave_status`, `wave_report`, `wave_stop` and `wave_resume` need no
`repo` for a run id.

## Limits

- A repository not on the allow list is refused, and so is a plan folder outside the repository.
- A run started through the server uses the plan's `# budget:` or `run.budget`; a larger budget for a resume
  is given at the command line (`wavego resume <run-id> --budget <dollars>`).
- No tool returns a transcript, a brief or a log; reports only.
- There is no rollback, no gc, no purge and no config change through the server; the allow list is changed
  only with `wavego allow`. Those are for a person at the command line.
- The server writes nothing but protocol messages to its standard output.
