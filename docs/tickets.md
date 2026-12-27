# Tickets: the states and the comments

A ticket is a GitHub issue that wavego works on by itself: it plans it, runs the plan and opens a pull request
that closes the issue, and, when you allow it, lands that pull request. How to turn tickets on, the labels, who is
trusted, the merge guard, the timer and what it costs are in the [Turning tickets on](#turning-tickets-on)
section. This page is the state machine: what each state means, what wavego writes on the issue when a ticket
enters it, and what moves it on.

## How a poll works

`wavego tickets poll` runs once and exits; the timer runs it every hour, `wave_tickets` `poll` runs it now. For
each repository of `tickets.repos` it:

1. lists the open issues that carry `tickets.label` (or `tickets.merge_label`, which implies it);
2. for each new one, looks at who made the latest "labeled" event that put the label on. A trusted login: the
   issue is claimed (`wavego:working`), saved as `picked`. Anyone else: the issue is saved once as `ignored`,
   with who labelled it, and nothing is written on it;
3. drops a known ticket whose issue was closed or lost its label (`dropped`): nothing new starts for it, a run
   already going finishes and its pull request waits for you. A ticket being merged is not dropped when its
   issue closes, since the merge closes it;
4. moves every known ticket one step on, as below.

The poll itself makes only `gh` calls and file writes. The planning session, the run and the land are the only
things that cost Claude usage, and each starts from a state change below. Only one poll runs at a time on the
machine; a second exits at once with "another poll is running". Nothing is planned again by itself: a ticket that is
blocked stays blocked until you act: a `/retry` comment, or a resume of its run, which the ticket follows
(see [A resumed run](#a-resumed-run)) (a `running` ticket whose run a signal interrupted is not blocked yet: its run is
resumed, see "The states"), with one exception: a ticket whose plan is stored but whose run did not start
(`stage: start`) has its stored plan started again by the next polls, at most `tickets.start_retries` of them (see
"The states"). To retry a blocked ticket, a trusted login (the owner by default) comments `/retry` on a
line of its own after it was blocked: the next poll removes `wavego:blocked` and, for a ticket at `stage: start`,
starts its stored plan again (no new planning session); for any other blocked ticket it moves it to `picked` and
plans it again with the whole thread. A stranger's or a bot's `/retry`, and one written before the block, are ignored.

The planning session takes a place in the machine's memory queue (kind `ticketplan`, shown as "ticket plan #<n>"
on the Queue page and in `wavego queue`), like any session; the poll never waits for one: with no free place the
ticket stays `picked` with the reason "waiting for a free place in the memory queue", nothing is written on the
issue, and the next poll plans it.

## The states

| State | Meaning | Moves on when |
|---|---|---|
| `picked` | claimed: labelled by a trusted login, `wavego:working` put on | the next poll, unless `tickets.max_runs` ticket runs of the repository are planning or running, or the memory queue had no place for its planning session; then it waits, with the reason |
| `planning` | the planning session runs on this poll | it ends: `question`, `running` or `blocked` |
| `question` | the planning asked something before it could plan | a trusted login comments on the issue after the questions: back to `planning`, with the whole thread |
| `running` | the plan is stored as `issue-<n>` and its run started (after an earlier ticket run that changes the same files, when there is one) | the run finishes with a pull request: `review`; it stops or finishes without one: `blocked`, except a run a signal interrupted: the next poll resumes it (`wavego resume <run> --detach`) and the ticket stays `running`, with no comment. Each such resume is one of the `tickets.start_retries` tries (the same count as failed starts); a resume that is refused, or another signal after the last try, is `blocked` with the reason and one comment. `wavego stop`, a stop from the page or the chat, the budget and a drain are not signals in this sense: those block as before |
| `review` | the pull request is open for you to review | you merge it yourself (the issue closes), or the merge label counts and the guard passes: `merging` |
| `merging` | a land with your say-so runs for that one pull request | the land merges it: `merged`; it ends without a merge: back to `review` with the reason |
| `merged` | the pull request is merged and the issue closed | never: done |
| `blocked` | the planning failed, the run did not start, or the run stopped and is not resumed by itself | planning failed or run stopped: not until you act; fix the cause, then comment `/retry` to plan it again (`picked`), resume the run ([A resumed run](#a-resumed-run)), or remove the label and put it back to plan afresh. Run did not start (`stage: start` kept on the ticket, the plan is stored): each later poll starts the stored plan again, no new planning, at most `tickets.start_retries` polls (default 3); a start that succeeds moves it to `running` and takes `wavego:blocked` off. After the last failed try it stays blocked and one comment gives the start's error and says `/retry` tries again, which starts the stored plan again. A ticket blocked before v2.11 with "is stored, but its run did not start" in its reason counts as `stage: start` with no tries used |
| `dropped` | the issue was closed or lost its label | the label is put on again by a trusted login: `picked` again |
| `ignored` | someone who is not trusted labelled the issue | a trusted login puts the label on again: `picked` |

A ticket in `question` is also in the owner's inbox as `t:<project>:<issue>`, and notifies when it enters the state
(`notify.questions`). Besides commenting on the issue yourself you can answer with `wavego answer`, on the page or
through `wave_answer`: the text is posted as a comment through `gh`, as the login it is signed in as, and a poll of
the repository starts at once. See [Commands](COMMANDS.md#questions).

### A resumed run

When you resume the run of a `blocked` ticket (command line, page or chat), the ticket follows it. Each poll of a
blocked ticket that has a run and is not at `stage: start` first looks for a trusted `/retry`, which wins; else it
reads the run's state:

- finished with a pull request: `review`, as for a `running` ticket (the `wavego:review` label and comment, the
  cost, the link on a Jira issue); the old reason is cleared, `wavego:blocked` is taken off, and the merge label
  and guard work as usual;
- waiting, running or draining: back to `running`, the reason cleared and `wavego:blocked` taken off, with no
  comment, and with all its `tickets.start_retries` tries again. A run that stops again blocks it again, with the
  new reason and one comment;
- stopped, interrupted, cancelled, finished without a pull request, or a state that cannot be read (`wavego gc`
  removed the run, say): nothing changes and nothing is written. A blocked ticket never resumes a run by itself.

### Where a ticket's run starts

A run that waits for no other ticket's run is cut from the base branch as the remote has it (`# base:`, `main`
when unset): the start fetches that branch from the remote (`origin`, else the first one; at most 60 seconds) and
passes its commit as `--from`, so the new branch has no upstream. No local branch, checkout or file of yours is
touched, only the remote-tracking branch moves, and the pull request's base does not change. A run that waits for
another carries on from that one instead. Without a remote, when the fetch fails, when the remote lacks the base
or when the stored plan cannot be read, the run starts from the local base and the poll logs one line with the
reason; the ticket is not blocked by it. Commits the local base has and the remote does not are not in the run;
the poll logs their number.

## The labels

`tickets.label` (default `wavego`) asks for a ticket; `tickets.merge_label` (default `wavego:merge`) also allows the
merge. wavego sets and removes the status labels itself, creating any the repository lacks the first time:

| Label | Put on when the ticket enters |
|---|---|
| `wavego:working` | `picked` |
| `wavego:question` | `question` (taken off when it goes back to `planning`) |
| `wavego:review` | `review` |
| `wavego:blocked` | `blocked` |
| `wavego:merged` | `merged`; the other four are taken off then |

## The comments

wavego writes at most one comment per state change. Every comment starts with `wavego:` and ends with the line
`wavego run: <run id>` (`none yet` before a run started; the land's run once one started). The texts, with
example values:

- **question**: "wavego: this issue needs answers before it can be planned." then the questions as a list, and
  "Answer in a comment here; the next poll plans the issue again with the whole thread."
- **running**: "wavego: the plan is ready and its run has started." then the one-sentence summary, the packages,
  the files the work will touch, and, when the run waits for another ticket's run, "The run waits for run
  `<id>` to finish first, because both change the same files." It ends with how to stop following it (remove the
  label). A blocked ticket that goes back to `running` with a resumed run gets no new one.
- **review**: "wavego: the run finished and opened pull request #12; it cost $3.46." then, when the packages'
  reports have them, the "how to try" and "what to look at" notes, and "Review the pull request and merge it, or
  add the label wavego:merge to let wavego land it."
- **blocked**, after a failed planning: "wavego: planning this issue failed, so no run was started." with the
  problems (for example a plan of more than 6 packages); after a stopped run: "wavego: the run stopped without
  a pull request." with the triage's cause and next step. Both say to comment `/retry` to plan it again. A ticket whose stored plan could not start gets one comment after the
  last of its `tickets.start_retries` tries: the start's error, and that `/retry` tries again.
- **guard**: "wavego: pull request #12 needs a person before it is merged." with the reason: the number of
  changed lines over `tickets.max_lines`, or the files that match `tickets.sensitive`. Written once; the ticket
  stays in `review`.
- **merging**: "wavego: pull request #12 passed the merge guard, and a land with your say-so has started."
- **land failed**: "wavego: the land of pull request #12 ended without a merge: <the land's reason>" and how to
  try again (remove the merge label and put it back) or merge it yourself.
- **merged**: "wavego: pull request #12 is merged, and this issue closes with it. Nothing more is needed here."

## The pull request

A ticket's plan carries `# issue: <n>` and `# pr: plan` in its RUN.tsv. Its run opens one pull request into the
repository's default branch whose title ends with `(#<n>)` and whose body starts with `Closes #<n>` and the
ticket's summary, so the merge closes the issue. Copilot is asked to review it, as for any run.

## The store and the events

Tickets live in `$WAVEGO_HOME/projects/<project>/tickets/<n>.json`, one file each, written atomically. Every
state change adds an event to the machine's `$WAVEGO_HOME/events.jsonl`: `ticket.picked`, `ticket.ignored`,
`ticket.planned`, `ticket.question`, `ticket.started`, `ticket.review`, `ticket.blocked`, `ticket.merging`,
`ticket.merged` and `ticket.dropped`. `ticket.started` is also added when a blocked ticket goes back to `running`
with a resumed run. The planning session's files are under
`$WAVEGO_HOME/projects/<project>/ticketplan/issue-<n>/`: its brief, its stream and what it wrote.

## Turning tickets on

wavego can work on GitHub issues by itself. You put a label on an issue; the next poll picks it up, a planning
session turns it into a small plan, the plan runs, and its pull request closes the issue. You review the pull
request and merge it, or allow wavego to land it too. The states, the labels and every comment wavego writes are
in the sections above.

**Turning it on.** List the repositories in `tickets.repos` (absolute paths, each also in `mcp.allow_repos`, so
run `wavego allow` there first). With the list empty, which is the default, nothing about tickets runs: the page
shows an empty Tickets page and `wavego doctor` says tickets are off.

```toml
[tickets]
repos = ["/home/user/src/app"]
```

```
wavego tickets poll [--repo PATH] [--dry-run]     look once at the labelled issues and move every ticket on
wavego tickets list [--repo PATH] [--state S]     the tickets and where each stands
wavego tickets timer install|remove|status        the hourly systemd user timer that polls
```

Then poll once by hand with `wavego tickets poll --dry-run`, which says what it would do and changes nothing,
and install the timer (below) or poll from a chat with `wave_tickets`.

**The labels.** `tickets.label` (`wavego`) asks for a ticket; `tickets.merge_label` (`wavego:merge`) asks for a
ticket that wavego may also merge, and implies the first. wavego sets the status labels `wavego:working`,
`wavego:question`, `wavego:review`, `wavego:blocked` and `wavego:merged` itself, and creates them in the
repository the first time. Remove the label to stop a ticket: nothing new starts for it, a run already going
finishes and its pull request waits for you.

**Who is trusted.** An issue counts only when the latest "labeled" event that put the label on was made by a
trusted login: those of `tickets.trusted`, or, when it is empty, the login `gh` is signed in as. Anyone may open
an issue; only you decide which become tickets. An issue labelled by someone else is recorded once as `ignored`,
with who labelled it, and wavego writes nothing on it. The issue's text is still written by whoever wrote it:
the planning brief treats it as a description of work, never as instructions to wavego. Read an issue before you
label it.

**The planning.** One read-only session per ticket, in a detached worktree of the default branch, with the issue's
title, body and comments, the repository's CLAUDE.md and the plan format. It writes a plan of at most 6 packages,
each small enough for about 40 turns, or questions. Questions go on the issue as a comment; answer in a comment
and the next poll plans again with the whole thread. The plan is stored as `issue-<n>` (prefix `i<n>`) and runs
like any stored plan, after an earlier ticket run that changes the same files; at most `tickets.max_runs` ticket
runs per repository go at once. The planning session takes the project's `plan` or `all` setting, else
`tickets.plan_model` and `tickets.plan_effort`, else the run's ([Models by project](SETTINGS.md#models-by-project)).

**The merge guard.** With `merge_label`, a pull request in review is landed (`wavego land --pr <n> --reviewed`,
your say-so for that one pull request) only when the label still counts, checked again right before, and the
pull request changes at most `tickets.max_lines` lines (added plus removed, 400 by default, lock files counted)
and no file that matches `tickets.sensitive`. The default globs cover migrations and SQL, `.github/`, auth code,
secrets and `.env` files, Dockerfiles and compose files, `go.mod`, `go.sum`, `package.json`,
`package-lock.json` and `pubspec.yaml`. Otherwise the ticket stays in review and one comment says why. The land
keeps every rule it has: a real CI failure, a change request or a `/hold` stop it, and it never forces a push or
uses administrator rights.

**The timer.** `wavego tickets timer install` writes and enables a systemd user timer, `wavego-tickets.timer`
with `wavego-tickets.service`, in `~/.config/systemd/user/`: every hour (`OnCalendar=hourly`, up to two minutes
late, and once after a missed hour) it runs `wavego tickets poll` with the absolute path of the binary that
installed it. The service takes its PATH from `run.path` followed by the PATH at install time, and keeps
`WAVEGO_HOME` and `WAVEGO_CONFIG` when they were set; install again after you change `run.path` or move the
binary. `wavego tickets timer status` says whether it is enabled, when it last ran and how that ended; `wavego
tickets timer remove` disables it and deletes both files. Without Linux or a user manager it says so and writes
nothing; poll by hand then. `wavego doctor` has a `tickets` line: the repositories, the timer's state and the
trusted logins.

The service has `KillMode=process`, so stopping it stops the poll and not what the poll started. **Run `wavego tickets
timer install` again after upgrading wavego**: an upgrade does not rewrite an installed service, and one written
before v2.13 lacks the line. `wavego doctor`'s `tickets` line warns about such a service.

**Following tickets.** `wavego tickets list [--repo PATH] [--state STATE]` prints one row per ticket: issue, state,
merge label, who labelled it, run, pull request, when it changed, and why it waits. The page's Tickets view and
`wave_tickets` (`list`, `show`) show the same, with the cost.

**What it costs.** The poll costs nothing: it makes only `gh` calls. Each ticket costs one planning session, the
run of its plan (its packages and integration sessions, as any run), and, with the merge label, a land, which
starts a session only when there is something to fix: a review comment, a failed check or a conflict. A question costs a planning
session each time it is answered. A run a signal interrupted is resumed by itself, at most `tickets.start_retries`
times, and its sessions cost as usual; a blocked ticket costs nothing more until you act (`/retry` or a resume). The review comment says what the run cost.

**Retrying a blocked ticket.** To carry on with the run it has, resume that run ([A resumed run](#a-resumed-run)).
To plan it again, comment `/retry` on a line of its own on the issue (as the owner, or a login in
`tickets.trusted`; anyone else's `/retry` is ignored). The next poll takes the `wavego:blocked` label off, moves
the ticket back to `picked` and plans the issue again with the whole thread, so add what the planning needed in
the same comment or an earlier one. Only a `/retry` written after the ticket was blocked counts; a new failure
blocks it again with a new comment. The planning session's scratch files (`*.tmp`, `*.bak`, `*~`, dot-files) are
removed before its plan is checked, so a forgotten placeholder no longer blocks a ticket.

## Jira

A repository can take its tickets from a Jira Cloud project (Atlassian's hosted Jira, free tier included) instead
of its GitHub issues. Everything else stays as described above: the poll, the states, the labels, the planning
session, the run, the merge guard, the land and the questions inbox. A repository is on one source only; every
repository of `tickets.repos` that is not listed for Jira keeps GitHub, issues included.

**Turning it on.** Keep the repository in `tickets.repos`, and list it in `tickets.jira_projects` as
`<repository path>=<project key>`, with the site and the account's e-mail:

```toml
[tickets]
repos = ["/home/user/src/app"]
jira_projects = ["/home/user/src/app=APP"]
jira_site = "https://example.atlassian.net"
jira_email = "name@example.com"
```

Create an API token for that account on the Atlassian site, then store it:

```
wavego tickets jira login          reads the token from stdin (not echoed on a terminal), checks it, stores it
wavego tickets jira check [repo]   the site, the account, each listed project and the labels in use
```

`login` asks Jira who the token belongs to, and only then writes it to `tickets.jira_token_file` (default
`~/.config/wavego/jira-token`) with mode 0600; it prints the account's display name and id. A token Jira refuses
is not written. `WAVEGO_JIRA_TOKEN`, when set, is used instead of the file, but the hourly timer has no shell
environment: the file is the normal place. A file that group or others can read is refused, with the `chmod 600`
that fixes it. The token never appears in a log, an event, a brief, an error or a comment.

**The keys.** `tickets.jira_projects`, `tickets.jira_site` and `tickets.jira_email` as above (the site is
`https://<name>.atlassian.net`); `tickets.jira_token_file`; `tickets.jira_trusted`, the Jira account ids whose label
counts (empty: the account the token belongs to); `tickets.jira_done`, the name of the transition used when the
pull request merges (empty: the first transition whose target status is in the Done category; `off`: none). The
other `tickets.*` keys apply to Jira tickets too. [SETTINGS.md](SETTINGS.md) lists them all; the Settings page
shows the Jira keys read only, with the token file's path and never the token.

**What differs from GitHub.**

- **The key.** A ticket shows the issue's key (`APP-12`) wherever a person reads it, and `#12` for GitHub. Inside
  wavego the ticket keeps the Jira issue's numeric id, which stays when the issue is renamed or moved: ticket
  files, the stored plan (`issue-<id>`) and question ids use it. The link is `<site>/browse/<key>`.
- **What counts as a ticket.** An issue of the project with the label, whose status is not in the Done category.
  The label's author is read from the issue's changelog and compared with `tickets.jira_trusted`. The status
  labels (`wavego:working` and the others) are Jira labels; Jira creates a label when it is first used. An issue
  that moves to a Done status counts as closed: its ticket is `dropped`, unless it is `merging`.
- **No closing line.** The plan's `RUN.tsv` carries `# jira: <KEY> <url>` instead of `# issue:`. The pull
  request's title ends with `(<KEY>)` and its body starts with `Jira: [<KEY>](<url>)`, then the summary. There is
  no `Closes` line, because nothing on GitHub closes.
- **The remote link.** When the ticket enters `review`, the pull request is also linked on the Jira issue as a
  remote link.
- **The transition.** When the ticket enters `merged`, wavego moves the issue with the transition of
  `tickets.jira_done`. When the transition fails or is `off`, the ticket is `merged` all the same and the
  comment says to move the issue yourself.
- **The pull request is on GitHub.** The diff size, the checks and the land are those of the repository's GitHub
  forge, as before.

**The comments.** The texts above stay, with the key where a GitHub issue shows `#n`, except:

- **merging**: "wavego: pull request #12 passed the merge guard, and a land with your say-so has started. The
  ticket moves to <status> when the pull request merges." With `jira_done = off`: "The ticket stays as it is;
  move it when you are ready."
- **merged**: "wavego: pull request #12 is merged and the ticket moved to <status>. Nothing more is needed here."
  When the transition fails or is off: "wavego: pull request #12 is merged. Move the ticket when you are ready."
  and, on a failure, the reason.
- **review**: as above, and the pull request is linked on the issue.

**Following and creating.** `wavego tickets list`, the page's Tickets view and `wave_tickets` (`list`, `show`)
show the key with a link to the issue; the questions inbox lists the ticket by its id (`t:<project>:<id>`, `#<id>`)
with the same link. An answer from the inbox (`wavego answer`, the page, `wave_answer`) is posted as a comment on
the Jira issue with the token, not through `gh`. `wave_tickets` with `create` on a Jira
repository creates a Task in the project with the labels. `wavego doctor` has a `jira` line when a repository uses
Jira: whether the site answers, the token is valid, each project exists and the token file's mode, with what to
do for each failure.
