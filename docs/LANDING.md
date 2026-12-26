# Landing pull requests

Once a person has reviewed the pull requests wavego opened, `wavego land` does what the reviews asked. Run it in
the repository's main checkout; it needs a remote and a signed-in `gh` (`wavego doctor` shows both on its `land`
line). Without `--pr` it takes the open pull requests wavego's history records for the repository; `--all`
takes every open pull request of the signed-in user; others must be named with `--pr`.

The reviewers are the logins in `land.reviewers`, or the signed-in user when that is empty. Their newest word
on a pull request is its answer, given as a review or, since GitHub does not let you approve your own pull
request, as a comment holding the word on its own line:

| Answer | Comment word | wavego does |
|---|---|---|
| approve | `/land` | fixes the open comments, if any, pushes, waits for CI and merges |
| comments only | (none) | fixes them, pushes, replies under each, waits for CI and merges |
| request changes | `/hold` | fixes them, pushes, replies, asks the reviewer for a new review, does not merge |

A pull request with no word and no comment from a reviewer is skipped as "not reviewed". Open comments are the
reviewers' comments newer than the last push and not in a resolved thread; comments of review bots are passed
on as suggestions. Each fix is one session in a worktree of the pull request's branch
(`../<repo>-land-<number>`), through the queue like any session. The worktree is detached at the pull request's
head and pushes to the branch by name, so the branch does not have to be free: it may be checked out in the main
checkout, which a land never switches or changes. When it is, the report says that folder's copy is now behind
the remote and gives `git pull --ff-only` to bring it up; it replies `fixed`, `answered` or `disagree`
per comment, and a disagreement makes the pull request wait for the reviewer instead of merging. Failing
checks are fixed in the same session, at most `land.rounds` sessions per pull request; a conflict with the base
is brought in first. A pull request stacked on another waits for it and is skipped when it is not merged; the
lower one is merged with `merge` so the stack stays valid. A pull request that conflicts with its base just
before the merge, or whose merge the forge refuses for a conflict (for example because a sibling merged first),
gets another round: the base is brought in, a session resolves it, CI is awaited and the merge is tried again,
within `land.rounds`. When the rounds are used up it is left, at stage `conflict`, with the files that conflict. Once the lower one is merged (in this land or
before it), an upper one that still targets the lower one's branch is re-pointed to the branch the lower one
went into, brought up to date and its CI awaited again before it is merged (`land.retargeted` in the events).

**By say-so.** `wavego land --reviewed` (and `wave_land` with `reviewed: true`) is for when the owner reviewed
the pull requests but left no answer on GitHub: each chosen pull request with no answer counts as answered
"reviewed", which acts like `/land`. Comments of review bots then count as comments to fix, each fixed or
answered with a reason and its thread resolved before the merge. An answer on GitHub still wins: `/hold` or a
change request means fix, push and wait; an approval or `/land` is what it was. Nothing else is loosened. The dry
run and the report say `answer: reviewed (say-so)`, so it is plain where the approval came from.

**A note.** `wavego land --note <text>` (and `wave_land`'s `note`) gives the owner's own words to every fix
session of the land, in its brief under the heading "A note from the owner", above the comments to fix, as
`wavego resume --note` does for a run: "ignore the Copilot comment on naming", "keep the old function name". The
note is recorded in the land run's options and shown in its report and on its run page. At most 2000 characters;
longer is refused with its length. An empty note is no note.

`--dry-run` shows per pull request what was read and what would be done, and changes nothing. A land is a run
like any other: its packages are `pr-<number>`, with the results `merged`, `waiting`, `skipped`, `left` or
`failed` and a reason; `status`, `report`, the page, the budget and notifications work as for a run.

**Viewed marks.** Before a merge, and again after a fix push, the land marks the files of the pull request that
match `pr.auto_viewed` as viewed ([below](#viewed-marks-and-the-size-limit)). A mark that fails is a warning in the
land report, never a failure; the body is not edited.

**When CI cannot run.** A check is *blocked* when it ended without running a step and the forge's own annotation
gives an account reason (payments failed, spending limit, billing, minutes exhausted, runners disabled for the
account). Any other reason is not blocked, and a check that ran and failed is a failure, whatever a local run
says. Checks still pending are waited for. When no check failed and every one that did not pass is blocked, and
`land.keep_going_billing` is on (the default; `land.ci_blocked = "wait"` with no `keep_going_billing` set means off), wavego runs the checks on this machine
instead, and a pass counts as CI:

- The commands are the lines of `.wavego/checks` **as it is on the base branch**, never the pull request's own
  copy (one command per line, `#` lines ignored). Without that file, `make check` when the base branch's
  Makefile has a `check` target. Without either, the pull request waits on you.
- Each command runs in the land worktree through the same code as `wavego check`, in order, stopping at the
  first failure, for at most `land.local_timeout` each. A failure goes to a fix session like a failed CI check,
  then the commands run again, within `land.rounds`.
- Before the merge a comment is posted once on the pull request: "Merged on local checks. CI could not start:
  <reason>. Passed locally on <commit>: <commands>." The report has the same line.
- `wavego doctor` in a repository with a remote shows, on its `ci` line, what a land would run there (read
  from the remote's default branch) or how to add `.wavego/checks` when there is nothing to run.

### Merge method

Every merge a land makes (`wavego land`, `wave_land`, a flow's lands, and ticket mode's lands under the merge label)
uses the method for the land's repository: the one listed for it in `land.merge_by_repo`
(`<absolute repository path>=<method>`, one per line on the Settings page), else `land.merge`, else `squash`. A
stacked pull request is the exception: the lower one is always merged with a merge commit and keeps its branch,
whatever either setting says, so the stack stays valid. The dry run and the report name the method per pull
request, for example `would merge #12 (merge commit, from land.merge_by_repo)`. When GitHub refuses the method
because the repository does not allow it, the pull request is left with the reason `the repository does not allow
<method> merges; change land.merge_by_repo or the repository's settings`.

### When checks fail

Failing checks do not start a fix session at once. The land first decides whether the failure is the pull
request's, in this order:

1. **L1, a stale branch.** The pull request is behind its base (`mergeStateStatus` `BEHIND`, or the base's head is
   not an ancestor of the pull request's head): the land updates the branch and waits for the new checks, once per
   land per pull request (event `land.stale`). Report: `#8: the checks ran on an old main; updated the branch and
   ran them again`. An update that conflicts goes to the fix session as a conflict.
2. **L2, flaky jobs.** Up to date: the land re-runs the failed jobs (`gh run rerun <run-id> --failed`), up to
   `land.rerun_failed` times per head commit (default 1; 0 turns it off), and waits. A pass is *flaky*: event
   `land.flaky` with the first failure lines of the earlier log (`--- FAIL`, `FAIL`, `panic:`, at most 10), the
   merge goes on, and the report lists it under "Flaky checks" with those lines so the owner can fix the test.
   A second failure goes on to L3.
3. **L3, a red base.** The land reads the checks of the base branch's head commit (the latest run per check name).
   A check that fails on the pull request and on the base head is the base's failure: no fix session. The land
   waits, reading the base every `land.base_poll` (default 5m) for up to `land.base_wait` (default 2h; 0 does not
   wait), with the waiting reason "main is red: <check> fails on <sha>" on the run page and in `wave_status`. When
   the base turns green the land updates the branch and waits for new checks (not counted against L1's once). On
   the timeout the pull request is left with `main is red: <check> has failed on <sha> for 2h; fix main, then land
   again`. A check that passes on the base, or does not exist there, goes to the fix session.
4. **L4, the fix session.** Its brief says what L2 and L3 found ("re-run failed again", "passes on main") and tells
   it that when the cause is not in the pull request's changes it changes nothing and writes `NOT IN PR: <one
   sentence why>` in its report. A session with no commit and that line ends the pull request `left`, stage `ci`,
   with `the fix session found the failure outside this pull request: <its sentence>` (not `the session made no
   commit`); a flow shows that reason in its question.

The settings are `land.rerun_failed`, `land.base_wait` and `land.base_poll`, all under Land on the Settings page
([Settings](SETTINGS.md#settings)).

### Viewed marks and the size limit

**Viewed marks (`pr.auto_viewed`).** A list of globs, on the Settings page as a text area (one per line). Default:
tests (`*_test.go`, `**/test/**`, `**/tests/**`, `*.test.*`, `*.spec.*`, `**/testdata/**`), docs (`*.md`,
`docs/**`), lock files (`go.sum`, `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`), `*.golden` and images
(`*.png`, `*.jpg`, `*.jpeg`, `*.gif`, `*.svg`, `*.webp`). `*` stays within a path segment, `**` crosses segments, and
a glob with no `/` matches the file name in any folder. An empty list turns marking off.

- When wavego opens or updates a pull request (a run's, a flow branch's, each part of a split run) and when a land is
  about to merge or has pushed a fix, it lists the pull request's files (`gh api repos/{owner}/{repo}/pulls/{n}/files`,
  paginated) and marks each matching file viewed with the GraphQL mutation `markFileAsViewed` (the pull request's node
  id from `gh pr view --json id`). A file already viewed and unchanged is skipped; one changed since its mark is
  `UNVIEWED` again and is marked again. Only the signed-in user's marks are made.
- A mark that fails is a warning in the run or land report, never a failure.
- The body of a pull request ends with one line, written when it is opened: `Marked 23 of 31 files as viewed (tests,
  docs, lock files): *_test.go, *.md, go.sum`. Later marks do not edit the body.

**A size limit (`pr.max_lines`).** The most lines of real code (added plus removed) one pull request may change; 0, the
default, means no limit. Real code is every changed file that matches no `pr.auto_viewed` glob; a binary file counts
0. It is counted with `git diff --numstat`.

When a run with `pr: plan` finishes and its real-code lines over the base are above the limit, wavego splits it. It
counts the lines of each batch (the diff from the previous batch's integration commit, or the base, to this batch's),
groups consecutive batches so each group stays at or under the limit (a batch alone over the limit is its own group),
pushes `pr/<prefix>/part-<k>` at each group's last integration commit, and opens the parts as stacked pull requests:
part 1 against the base, part *k* against part *k-1*. The run's feature branch is not opened as its own pull request.

- Title: `<plan title> (part k of n)`. Body: its place in the stack (links to the part before and after once they exist;
  earlier parts' bodies are edited to add the later links), its batches and packages, `Real code: 480 of 500 lines` (or
  `Real code: 1,240 lines: one batch over the limit of 500 stays whole`), then the usual body. Copilot is requested on
  each part. The plan's issue is closed by the last part only.
- `pr: batch` and `pr: none` ignore the limit; under it nothing changes. The dry run says "pull requests: split by
  pr.max_lines at the end" when the limit is set.
- A split is not made inside a batch. `wavego land` lands the parts in order, as any stack: once a part has merged the
  next is re-pointed to the default branch ([Flows](FLOWS.md#f3-the-supervisor) lands all parts of a plan).

### Copilot and billing

**Land waits for Copilot (C1).** Before a pull request's first decision is acted on: when Copilot
(`copilot-pull-request-reviewer[bot]` or `Copilot`) is requested (see below) and has not reviewed yet, the
land reads its reviews and requested reviewers every minute for up to `land.copilot_wait` (default 15m; 0 does not
wait). As soon as the review is there (or Copilot is no longer requested) the pull request is read and decided
again, so all of Copilot's comments are fixed in one session (with `reviewed` they are comments to fix). At the
ceiling the land goes on without it; the report and the result's reason say "Copilot had not reviewed after 15m;
landed on CI alone". A pull request with no Copilot request does not wait. The wait holds no session slot and no
queue place, and a drain or stop ends it. The dry run says "would wait for Copilot's review, at most 15m". Event
`land.copilot` has `waited` and `outcome` (`reviewed`, `timeout`, `blocked`, `not_requested`).

Copilot counts as requested when GitHub's REST list of requested reviewers or GraphQL's `reviewRequests` names it
(the REST list can be empty while the review is pending), or when the wavego run that opened the pull request
requested it, even if neither list names it. When GraphQL cannot be read, the REST list and the run's request count,
and the land warns once.

**Keep going when billing is down (B1).** `land.keep_going_billing` (default on; Settings page: "Keep going when
GitHub billing is down") replaces `land.ci_blocked` on the page, which stays readable in the config file. On: CI
that cannot start is replaced by the local checks, as above, and a Copilot blocked by billing is not waited for.
Off: a pull request with blocked CI waits on you at stage `ci_blocked`, and Copilot is waited for up to the
ceiling. A real CI failure still blocks, and a merge the forge refuses for required checks still waits on you
(stage `protected`).

**Copilot blocked (B2).** Copilot counts as blocked when the repository is marked blocked (B3) while the setting
is on, or when a review or comment by Copilot names a billing or limit reason (`billing`, `spending limit`,
`quota`, `premium requests`, `usage limit`, `payment`; case ignored). The land then does not wait, the outcome is
`blocked` and the report says "Copilot is blocked by billing; not waited for".

**Telling you (B3).** Per repository, `$WAVEGO_HOME/billing/<project>.json` holds `blocked_since`, `reason`,
`link`, `notified` and `merged_local` (number, URL, time). The first land that finds CI blocked by billing marks
the repository and notifies once, not per pull request, titled `wavego · <project> · billing`: "GitHub billing is
blocking CI on <repo>. wavego is running the checks locally and carrying on; pull requests merged this way are
marked merged on local checks. Add funds or raise the limit when you can; nothing is waiting on you. <link>".
With the setting off, or after a merge refused for required checks, the same opening and then "<repo>'s pull
requests are waiting on you until CI runs again. <link>". Every merge on local checks is appended to
`merged_local`. When a later land reads a check that ran (passed or failed), it notifies "CI runs again on <repo>.
Merged on local checks while billing was blocked: #12 <url>, #15 <url>." and clears the mark. The link is
`https://github.com/organizations/<owner>/settings/billing` for an organization's repository, else
`https://github.com/settings/billing`. Events `billing.blocked` and `billing.cleared` are in the land run.

**Waiting on you.** A pull request that is fine but cannot go on without the owner ends as *waiting on you*,
not as failed, and the report's "Left to do" says what to do for each. By stage: `review`: it waits for its
reviewer to look again; `ci_blocked`: CI cannot start and no local commands are known (or `land.keep_going_billing` is
off), so clear the account's block and re-run the checks, or add `.wavego/checks` to the base branch;
`protected`: the forge refused the merge because required checks did not run, so clear the account's block and
re-run the checks, or change the base branch's rule on required checks. Either way, run `wavego land` again.
The status line counts them apart: `finished (4 pull requests: 2 merged, 1 waiting on you, 1 left)`. *Failed*
is for what broke: a session that crashed, a push that was refused, a worktree that could not be made.

It never merges without a reviewer's word or the owner's say-so, with a failing or pending check, a conflict or an unanswered
comment; it never forces a push, never uses administrator rights, never switches or changes the main checkout,
and never reviews code itself.

**A land and memory.** A fix session takes a place in the machine's queue as kind `land`, with its own learned
estimate, runs in a capped scope when one can be made, and its memory is sampled; a pull request's local check
commands run inside the same place. A land can also answer a stop by the memory guard: the first time, the
worktree goes back to where it stood (nothing of the stopped work was pushed) and the session runs once more;
the second time the pull request is `left`, stage `oom`, with the advice to land fewer at once. The machine-wide
pressure guard (below) can send that stop: a land's session is one of the sessions it may choose.
