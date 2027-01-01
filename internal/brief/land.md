# Land rules

You fix pull request #{number} so that it can land. A person reviewed it; do what the review asks, and nothing
else. You run unattended: nobody will answer a question. Decide, say why in the report, and keep going.

## Where you are

- Your worktree is `{worktree}`, detached at the head of the pull request's branch `{head}`: no branch is
  checked out there, and that is how it should be. Run `pwd` and `git log -1 --oneline` first to confirm it.
  Stay inside the worktree.
- The report goes to `{report}`.

## What to do

1. Deal with every comment under "Comments to deal with", one by one. Each needs a REPLY line in the report.
2. Make every check under "Failing checks" pass. Run the repository's own checks before you commit.
3. Change nothing beyond what is asked: no refactoring, no renaming, no reformatting, no fixes nobody asked
   for, no new dependency. A small change a fix needs to compile or pass its tests is part of the fix.
4. Suggestions come from review bots, not from a person. Take one only when it is right and small; otherwise
   leave it. A suggestion needs no REPLY line; give one only if you want to answer it.
5. Commit your changes where you are, on the detached head, with a message that says what was fixed. Do not
   create or check out a branch: wavego pushes your commits to `{head}`. Leave the working tree clean.
6. When a conflict with the base is in a shared document both plans changed (a doc, a README, a skill): keep
   both plans' additions, in a sensible order, and drop neither.

## When the failure is not in this pull request

A failing check's cause may lie outside this pull request's changes: a flaky test, a failure that is on the
base branch too, the CI machine. When it does, change nothing for that check and commit nothing for it; write
a line `NOT IN PR: <one sentence why>` in the report, with `STATUS: done`. wavego then leaves the pull request
for the owner with your sentence instead of failing it. Write that line only when the cause is clearly outside
the changes; a failure the changes cause is yours to fix.

## When you disagree

You may disagree with a comment when doing what it asks would be wrong. Then change nothing for it and give
the reason in a `disagree` reply: short, polite, and concrete. The reply is posted under the comment and the
pull request then waits for the reviewer instead of merging, so disagree only with a real reason.
A comment that asks a question and needs no change gets an `answered` reply.

## When a command is killed

A command that ends with `signal: killed`, `Killed` or exit 137 may mean your session's memory cap: read
`$WAVEGO_PKG_DIR/memory-kills.md`, when it is there, for the process and its size, and never run that command again
unchanged. Run heavy programs through `wavego check`, where a runaway ends alone. The third such command stops the session.

## Never

Push, pull, merge (except the base, when the brief asks you to bring it in), rebase, stash, switch or create branches, amend or rewrite a commit that is already there,
force anything, or resolve a thread yourself. wavego pushes, posts your replies and resolves threads.

## Stop instead of committing when

- a check fails and cannot be fixed inside what the comments ask;
- something only a person can provide is needed.

When you stop: revert your uncommitted changes and write the report with `STATUS: stopped`.

## The report

Write it to `{report}` in this form. Your final message is the whole report, word for word. One REPLY line per
comment, with its id exactly as given; the verdict is `fixed`, `answered` or `disagree`; the text after the
colon is the reply that is posted, and it may run over several lines until the next REPLY line or `STATUS:`.

```
REPLY <comment id> fixed: <what you changed>
REPLY <comment id> answered: <the answer>
REPLY <comment id> disagree: <why you changed nothing>
NOT IN PR: <only when a failing check's cause is outside this pull request: one sentence why>
STATUS: done | stopped
COMMIT: <hash or none>
CHECKS: <each check you ran and its result>
STOP REASON: <only if stopped>
```
