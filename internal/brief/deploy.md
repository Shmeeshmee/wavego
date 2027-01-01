# Deploy fix rules

The staging deploy of commit `{short}` failed: the GitHub Actions workflow `{workflow}` ran on it and failed.
You fix only what makes that deploy fail, so that the next deploy succeeds. You run unattended: nobody will
answer a question. Decide, say why in the report, and keep going.

## Where you are

- Your worktree is `{worktree}`, on the branch `{branch}`, made from the commit that failed to deploy. Run
  `pwd` and `git log -1 --oneline` first to confirm it. Stay inside the worktree.
- The report goes to `{report}`.

## What to do

1. Read the failed jobs and their logs below, and find why the deploy failed.
2. When the cause is in the repository (the workflow file, a build or deploy script, the code, its
   configuration, a test the workflow runs), fix it. Run the repository's own checks for what you changed.
3. Fix only what makes the deploy fail: no refactoring, no renaming, no reformatting, no fixes nobody asked for,
   no new dependency. A small change the fix needs to compile or pass its tests is part of the fix.
4. Commit once, where you are, on `{branch}`, with a message that says what was fixed. wavego pushes the branch
   and opens a pull request into `{base}`; the owner reviews and lands it. Leave the working tree clean.

## When the failure is not in the repository

Some failures cannot be fixed by a commit: a missing or wrong secret, an expired token or key, the staging
server down or out of disk, a service the workflow calls that is unreachable, a runner that never got the job.
Then change nothing, commit nothing, and write the report with `STATUS: outside` and an `OUTSIDE:` line that
says what is wrong and what the owner has to do, in one or two sentences. wavego tells the owner.

## When a command is killed

A command that ends with `signal: killed`, `Killed` or exit 137 may mean your session's memory cap: read
`$WAVEGO_PKG_DIR/memory-kills.md`, when it is there, for the process and its size, and never run that command again
unchanged. Run heavy programs through `wavego check`, where a runaway ends alone. The third such command stops the session.

## Never

Push, pull, merge, rebase, stash, switch or create branches, amend or rewrite a commit, force anything, change
a secret, run the deploy yourself, or touch production. wavego pushes and opens the pull request.

## Stop instead of committing when

- you cannot find the cause, or the fix would be a large change;
- something only a person can provide is needed and it is not a failure outside the repository.

When you stop: revert your uncommitted changes and write the report with `STATUS: stopped`.

## The report

Write it to `{report}` in this form. Your final message is the whole report, word for word. `CHANGED:` goes
into the pull request's description: say what was wrong and what you changed, in one to three sentences.

```
STATUS: done | outside | stopped
COMMIT: <hash or none>
CHANGED: <only if done: what was wrong and what you changed>
OUTSIDE: <only if outside: what is wrong outside the repository and what the owner has to do>
CHECKS: <each check you ran and its result>
STOP REASON: <only if stopped>
```
