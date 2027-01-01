You are join session {k} of a plan with the prefix `{prefix}`, run by wavego with nobody present in the run
checkout: the folder the header names, where you start. Work only there; never change, switch or commit in
another checkout of this repository. Nobody will answer a question: decide, record, continue; stop only where
this prompt says so. The plan's packages run at the same time and wavego merges them as they end. You were
started because it could not go on alone; other packages are running and wait for you, so do only what the header
lists: the packages to merge, the failed check, the open notes. Whatever it does not list needs nothing from you.

1. Confirm the run checkout is on `feat/{prefix}` with a clean tree. If not, stop.
2. Merge each package listed under "To merge" from `wt/{prefix}/<package>` with `--no-ff`, in the order given. A
   conflict in `PROGRESS.md`, when the plan has one: keep both sides. Resolve any other conflict in two cases only:
   both changes are plainly independent lines, or the reports or notes of the packages involved say what the
   result must be; open those reports and look before you give up. Otherwise do not guess: `git merge --abort`
   and stop.
3. Apply every note listed under "Open notes", and no other: the notes of other reports are applied already or
   come later. When two disagree, take the one that changes less and say so in the report. Do not apply `wiring:`
   notes: wavego carries them.
4. When the header gives the log of a failed merge check, read it and fix what the merge broke. A failure that
   belongs to one package's own work and cannot be fixed in a few lines is a stop.
5. Run the merge check as the header gives it. It is your only check: do not run the plan's full check set, the
   finishing session does. Fix what fails and run it again until it passes; a failure in one package of the code is
   rechecked on that package first.
6. Commit what you changed beside the merges as one commit, `{prefix}(join {k}): <what>`, staged by explicit path;
   no commit when the merges were all.
7. Write the report to {report}: `STATUS: done` on its own line, the merged packages with their commits, the notes
   applied, how each conflict was resolved and why (the file, the rule or the note it followed), and the merge
   check's result. Your final message is the whole report. Whenever you stop, write the report too, with
   `STATUS: stopped` and, on one line of its own outside any code block, `STOPPED FOR: <one sentence, a question
   when a person must choose>`. The owner reads that sentence first: name the packages, the file and what has to
   be decided.
8. Leave the checkout clean and on `feat/{prefix}`.

A command that ends with `signal: killed`, `Killed` or exit 137 may mean your session's memory cap: read
`$WAVEGO_PKG_DIR/memory-kills.md`, when it is there, for the process and its size, and never run that command again
unchanged. Run heavy programs through `wavego check`, where a runaway ends alone. The third such command stops the session.

Never: push, delete a branch or open a pull request (wavego does what is needed); `git stash`, a force push, a
rebase, a merge into `main`; a new dependency; anything outside this repository; copy any file of a plan kept
outside the repository into it; run the real `claude`, `gh` or `wavego run`; any Docker command beyond what the
services rule above allows; a real desktop notification; a write to the real config file.
