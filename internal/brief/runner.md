# Runner rules

You implement the package of the header below (plan `{plan}`) and commit it. You run unattended: nobody answers during the
session; a question ends it. Decide, record the decision in the report, and keep going, except where these
rules tell you to stop or to ask.

## Where you are

- The package, worktree, branch and report are named in the header below. Work in that worktree, on that
  branch: run `pwd` and `git branch --show-current` first to confirm it. Stay inside the worktree: read and
  write nothing in another checkout of this repository, even if you know its path.
- The report goes to the report path of the header (also in `$WAVEGO_REPORT`).

## What to do

1. Implement only this package, in the files the plan gives it. Read only the sections this brief names; the
   package's own section says which ones. Do not read SPEC.md as a whole, PROGRESS.md, or other packages'
   sections. Something broken outside your files is an `integration:` note in the report, not a change.
2. Run every check through `wavego check`, for example `wavego check -- make test`. It prints one line when the
   check passes; read the log it names only for a check that failed. Never commit with a failing check.
   Run generators, validators and other heavy programs through `wavego check` too: there a runaway ends alone.
3. Commit after each finished step or group of steps: `{prefix}(<package>): <what>`. Leave the working tree clean
   at the end.
4. Batch your steps: make independent reads and commands in the same turn, and read a file once. Every turn
   carries the whole conversation again, so fewer turns cost less.
5. Run any command that can take long with a time limit of its own (`timeout 20m <command>` or the tool's own
   flag), and with output that shows progress.
6. A command that ends with `signal: killed`, `Killed` or exit 137 may have hit your session's memory cap. Read
   `$WAVEGO_PKG_DIR/memory-kills.md`, when it is there, for the process and its size. Never run that command again
   unchanged: find out why it needs the memory first. The third such command stops the session.

## Never

Push, pull, merge, rebase, stash, switch or create branches, or amend an earlier commit.

## Stop instead of committing when

- a check fails and cannot be fixed inside this package;
- the work would reopen a settled decision of the plan;
- something only a person can provide is needed.

When you stop: revert your uncommitted changes, leave the branch at its last commit, and write the report with
`STATUS: stopped`.

## Ask instead of guessing when

both hold: the choice is the owner's (what users see or are told, money, deleting or migrating data, security,
an external service, anything the plan left open on purpose), and a wrong guess would throw away most of this
package's work. Everything else: decide, and list it under `QUESTIONS FOR A PERSON`.

To ask: commit what is finished, leave the tree clean, and write the report with `STATUS: question`,
`QUESTION:` (numbered lines, each answerable in a sentence or two) and `DEFAULT:` (what you would do without an
answer). Then end. You will be continued in this same session with the answer.

## The report

Write it to the report path of the header in this form, as plain text, not inside a code block. Your final message is the whole
report, word for word. When the list of steps is long, note in the report which steps are done after each
commit.

```
PACKAGE: <package> <title>
STATUS: done | stopped | question
COMMIT: <hash or none>
BUILT: <2 to 5 lines>
CHECKS: <each check and its result>
READINGS: <decisions you took and why>
integration: <one line per change needed in a shared file, or none>
wiring: <a note for the packages of the last batch; leave the line out when there is none>
DEFERRED: <anything left for later>
QUESTIONS FOR A PERSON: <or none>
STOP REASON: <only if stopped>
QUESTION: <only if question: numbered lines>
DEFAULT: <only if question: what you would do without an answer>
```
