# Flows

A flow runs several stored plans of one repository one after another, unattended: it starts each plan's run,
lands its pull request and goes on to the plans that were waiting for it. Making a flow is the owner's blessing:
every land it starts is `--reviewed` ([Landing](LANDING.md)).

```
wavego flow create <plan>... [--name N] [--branch] [--dry-run] [--json]
wavego flow add <flow> <plan>... [--dry-run] [--json]
wavego flow status <flow> [--json]      wavego flow list [--all] [--json]
wavego flow stop <flow>                 wavego flow resume <flow>
wavego flow answer <flow> <plan> <text>  (text: skip, retry, or a note for the fix session)
```

The same is the tool `wave_flow` ([MCP](MCP.md#tools)) and the `/flows` page ([PAGE](PAGE.md)), with its "Start a
flow" button, its Active and Finished tabs and a tree per flow. `wavego sync` brings the main folder up to the remote after a flow merged
([COMMANDS](COMMANDS.md#flows-and-sync)).

## Titles, and finished flows

A flow is called by its `--name`, with its plans' titles beside it, or without a name by those titles ("a, b and 3
more" when long). A plan's title is the stored plan's, else its run's, else its name.

The page lists running, stopping and stopped flows under **Active** and finished ones under **Finished**. A flow that
is neither running nor stopping can be removed from the board, on the page or with `wave_tidy`
([Removing](PAGE.md#removing)). Nothing of the flow is deleted; `wavego flow list` is not changed by the mark.

## F1 Making a flow

A flow is an ordered list of stored plans (`wave_plan put`) of a repository. Plans should keep their
`INTERFACES.md §1` to paths (see F2), or they are taken to touch everything and run one at a time. Creating is
refused, naming each reason, for: a plan that is not a stored plan (a plan folder in the repository: store it
with `wave_plan put`); a plan that does not load; two plans with the same prefix; a plan with an unfinished run;
a repository without a remote or a signed-in `gh`; another flow of the repository not ended; with `--branch`, a
branch `flow/<name>` that already exists.

The id is `flow-<YYYYMMDD>-<HHMMSS>`; `--name` defaults to the date and time part of it. A flow lives in
`$WAVEGO_HOME/flows/<project>/<id>/`: `flow.json` (repository, plans in order, target, branch flag, created) and
`events.jsonl`, one JSON event per line, appended. `--dry-run` checks the same, writes nothing and returns the
lanes, each plan's shared files that did not order it and its §1 tokens not read as paths (F2), and an estimate per plan and for the flow (`estimate`, [Commands](COMMANDS.md#estimates)): the plans' runs plus their lands,
lanes side by side, lands one at a time. The supervisor starts detached as the unit `wavego-flow-<id>` (log `supervisor.log` in the flow's folder).

## F2 Lanes: which plans may run side by side

Each plan's footprint is the paths in the table of its `INTERFACES.md §1`, plus the services it may start (the
`services` and `integrate-services` headers and the `services` column of RUN.tsv; `none` and empty add nothing).
A backticked token of the files column is a path when it contains a `/`, or ends in a file extension (1 to 6
letters or digits, at least one a letter, after its last `.`, with something before that `.`), and does not look
like a Go or JS identifier with a dot: an upper-case letter right after a dot of its last segment
(`core.Forge`, `CreateOut.Estimates`, `internal/core.Forge`), or, with no `/`, a mixed-case name before the dot
that starts upper-case (`Lanes.why`; `README.md` and `RUN.tsv` are paths). A token that starts with `.` and has no `/` (`.css`) is not a path, nor `v2.18`, nor one with
neither `/` nor `.` (`Makefile`); `internal/x/`, `cmd/fakegh/`, `.wavego/RUNNER.md`, `go.mod`, `docs/*.md` are. A glob
such as `docs/*.md` counts as the folder before the first `*`; a trailing `/` marks a folder. The tokens left
out are listed by the dry run and the Flows preview as "not read as paths", so a planner can name files instead.
Write paths in §1, not identifiers.

A plan without `INTERFACES.md`, without a §1 table, or with a row whose files column names no path has the
footprint "everything". Two plans overlap when either is "everything"; when a path of one equals a path of the
other or is a folder that contains it (whole path segments: `internal/flow` contains `internal/flow/x.go`, not
`internal/flowx.go`); or when both may start the same service, or either may start `all`.

Shared documents do not order plans: a path that matches `flow.shared_ok` ([Settings](SETTINGS.md#settings);
default `docs/**`, `*.md`, `skills/**`, globs as in `pr.auto_viewed`) is left out of the comparison on both sides,
and so is a folder whose whole contents match (`docs/` when `docs/**` is listed). Services are compared as
before. An empty `flow.shared_ok` makes every shared path order plans. Plans that share only such files run side
by side, and the dry run and the Flows preview say so per plan: `also changes docs/COMMANDS.md with v2.18 (merged
at its land)`. When the later plan's land then conflicts on that file, its usual conflict round runs a fix session
whose brief says to keep both plans' additions, in a sensible order.

Plan *i* depends on every earlier plan of the list it overlaps: it starts when each of them has merged (or was
skipped) and starts from the merged code. For display the plans are put in lanes: a plan with no dependency
opens a lane, any other joins the lane of its latest dependency, and each shows what it waits for and why
("shares internal/land/pr.go with v2.13"; "shares the service db"; "INTERFACES §1 not readable").

## F3 The supervisor

Per plan the states are `waiting`, `running`, `landing`, `merged`, `stuck` and `skipped`; the flow is `running`,
`stopping`, `stopped` or `finished`. Every change is an event and the state is the fold of the events, so
`flow resume` carries on from them and from the runs' and lands' own states.

1. **Start.** When a waiting plan's dependencies are merged or skipped: `git fetch <remote> <target>` in the main
   checkout (fetch only; its files and branch never change), then `wavego run store:<name> --all --detach --pr
   plan --base <target> --from <remote>/<target>`. Any number of plans may run; the machine's queue decides how
   many sessions.
2. **Run ended.** `finished` with a pull request: the plan goes `landing`. When the run split by `pr.max_lines`
   ([Landing](LANDING.md#viewed-marks-and-the-size-limit)) and opened several pull requests (its `pr.opened` events),
   the plan records all of them, in stack order, as `PRs` (`PR` stays the first part, for older readers). `finished` without one: `merged`.
   `stopped`, `interrupted` or `failed`: `stuck` ("the run stopped: <reason>"); the run's own stopped question
   is how the owner answers, and a resumed run that finishes carries on from here.
3. **Land.** `wavego land --pr <n> --reviewed --detach` in the main checkout (for a stack, one command with
   `--pr <n1> --pr <n2> ...` in stack order), one at a time per repository, in the order runs finished. `merged`:
   the plan is `merged`; a stack counts as merged when every part merged. `flow status` shows `prs #12 #13 #14` and
   the Flows page lists the parts with their links. Any other result (`waiting`, `left`, `failed`,
   `skipped`, including a `/hold`, a change request, failing CI or a refused merge): `stuck` with the land's
   reason and to-do, and a flow question (F4).
4. **Stuck.** Only the plans that depend on a stuck plan wait; the others carry on.
5. **End.** When no plan is waiting, running, landing or stuck the flow is `finished`. With the flow branch and at
   least one merged plan, one pull request from `flow/<name>` into the default branch is opened (Copilot is
   requested), titled `Flow <name>: <n> plans`, one line per plan. The flow never lands it.
6. **Stop.** `flow stop` makes the flow `stopping`: nothing new starts, runs and lands under way end and are
   recorded, then `stopped`. `flow resume` takes it up again, refused while its supervisor lives.
7. **Notifications** (as `notify` says): a plan goes stuck, once per stuck; the flow finished, with merged,
   skipped and stuck counts and the flow branch's pull request.
8. **Never**: a force push, administrator rights, a change to the main folder, a merge outside `wavego land`, a
   second supervisor for one flow.

## When it will be done

A flow that goes on has an expected finish and cost, each with a low and a high value, computed anew every time it is
asked: `wavego flow status` prints it under the flow, as `done about 03:30 (01:50 to 05:10), about $92`, with a time for
each plan; `wave_flow` `status` and `list` ([MCP](MCP.md#tools)) carry it as `finish`.

How it is computed:

- A **running** plan takes what is left of its run's forecast, then a usual land. A **landing** plan takes what is
  left of a usual land. A **waiting** plan starts when every plan it waits for is done, then takes its
  [estimate](COMMANDS.md#estimates) and a land.
- Lands go one at a time, in the order they become ready. What is left of a run or a land is never under a minute, so no
  finish is in the past.
- A **stuck** plan, one whose run waits only on your answers, and every plan behind them have no time. The flow then
  says `waits for you; the rest done about ...`, and its finish and cost are of the rest.
- The cost is what the flow's runs and lands have spent plus what is left.
- A **stopping** flow counts only what still goes on. A stopped or finished flow has no finish, and a merged or
  skipped plan has none.

With too little history for a plan the flow says `no finish yet:` and why; the plans that have numbers keep theirs.

What it does not know: other projects' use of the queue (the basis says `if nothing else takes the queue`), rate
limits, a slow review, how long you take to answer, and with a flow branch the closing pull request, which is not
counted: the finish is the last land.

## F4 Flow questions

A plan stuck after a land is a blocking question of kind `flow`, id `f:<flow>:<plan>`: the plan, the pull
request, the land's reason and to-do; default "retry". It is listed by `wavego questions`, the page and
`wave_answer`, and notified when `notify.questions` is on. Answering `skip` (or verdict `overrule`) marks the
plan `skipped`, leaves its pull request open and lets its dependents start; anything else (`confirm`, `answer`)
queues the land again. The answer is an event of the flow.

The text of the answer is the owner's note for the fix session. `skip` (or verdict `overrule`) skips the plan, as
above. `retry`, an empty text or verdict `confirm` lands again with no note. Any other text lands again with that
text as the note: `wavego land --pr <n> --reviewed --detach --note <text>` ([Landing](LANDING.md)), at most 2000
characters. `flow status` (and `wave_flow` status, `note` per plan) and the flow's page show the note next to the
land it went to. On the Questions page the flow question's box has a text field, "Note for the fix session
(optional)", beside Retry and Skip: Retry with text in the field sends it as the note, Skip ignores the field.

A plan stuck because its run stopped has no flow
question: the run's stopped question stands for it.

## F5 Target and the flow branch

Without `--branch` the target is the repository's default branch (`<remote>/HEAD`, else `main`). With it,
`flow/<name>` is made from `<remote>/<default>` and pushed at creation (never forced); it is the target of every
run and land of the flow and the head of the closing pull request.

A run on a given base is `wavego run --base <branch> --from <ref>`: `--base` replaces the plan's `# base:` for
this run, `--from` is the commit a new feature branch is cut from (default `--base`). Both are refused with
`--after`, and with a `--from` that does not resolve; both are kept by `resume`.

## F6 Adding plans to a running flow

`wavego flow add <flow> <plan>...` (the tool `wave_flow` action `add`, the "Add plans" control of a running flow
on the page) adds stored plans to a flow that has not ended. The owner's word in the conversation is the blessing,
as for `create`. Each added plan goes to the end of the flow's order and depends on every plan of the flow it
overlaps that is not merged or skipped yet (merged ones are already in the target branch); its dependencies and
reasons are computed as at creation (F2). Refused, naming each reason: the flow has ended (finished or stopped:
start a new flow); a plan already in the flow; any refusal of `create` for a plan (not stored, does not load, same
prefix as a plan of the flow, an unfinished run). The event `plan.added` holds the plan and its dependencies; the
supervisor picks it up on its next poll. `--dry-run` returns the new lanes and writes nothing.

## F7 The flow drawn as a tree

The Flows page draws a flow, and the preview of one not yet started, as a graph in SVG ([PAGE](PAGE.md)): a box
per plan in columns by depth (a plan with no dependency in the first column, any other one column right of its
deepest dependency), a line from each dependency to the plan that waits for it, titled with the reason from the
lanes. A box says the plan's name and title, its state (and, while it runs, the packages done) and links to its
run and pull request. The graph reads the `flow.created` and `plan.added` events for what each plan waits for.
