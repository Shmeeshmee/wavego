package land

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
	prpub "github.com/Shmeeshmee/wavego/internal/pr"
)

// result is how one pull request ends: the verdict of pkg.finalized, its stage and reason, the head commit.
type result struct {
	verdict, stage, reason, commit string
	keep                           bool // keep the worktree for a person to look at
}

// pr is one pull request being landed.
type pr struct {
	r      *runner
	p      core.PullRequest
	id     core.PackageID
	span   string
	dec    landrule.Decision
	wt     string // the worktree, once made
	before string // the head when the worktree was made
	head   string // the head after the last push
	rounds int    // fix sessions so far

	saidBehind bool              // the line about the main folder's copy of the branch was said
	local      *localRun         // the last local run of the checks, when CI could not start
	localLogs  map[string]string // the logs of failed local commands, for the next fix session
	commented  bool              // the comment of a merge on local checks was posted
	oomStops   int               // stops of the memory guard so far: a second leaves the pull request (v2.0 SPEC §3)
	copilot    string            // waitCopilot's note, added to the reason of the merge (v2.14 SPEC C1); "" for none
	ci         ciMemo            // what L1 to L3 did before the fix sessions (v2.25 SPEC, ci.go)
}

// land takes one pull request from its decision to its result, and records it.
func (r *runner) land(p core.PullRequest) {
	x := &pr{r: r, p: p, id: core.LandPkg(p.Number), span: newSpan(), dec: r.decisions[p.Number], head: p.HeadSHA}
	res := x.run()
	x.finalize(res)
}

// run does what the decision says (SPEC §3, §4).
func (x *pr) run() result {
	r, dec := x.r, x.dec
	var failing []string
	for _, c := range dec.Failing {
		failing = append(failing, c.Name)
	}
	x.ev(core.EvLandRead, core.LandReadData{Number: x.p.Number, Answer: dec.Answer, Action: string(dec.Action),
		Reason: dec.Reason, Comments: len(dec.Fix), Failing: failing, URL: x.p.URL})
	if dec.Action == landrule.Skip {
		return result{verdict: core.VerdictSkipped, reason: orDefault(dec.Reason, "not reviewed")}
	}
	if dec.Answer == landrule.AnswerReviewed {
		r.say("#%d: answer: %s; %s", x.p.Number, landrule.SaySo, dec.Reason)
	}
	if dec.Action != landrule.Merge && dec.Action != landrule.FixMerge && dec.Action != landrule.FixWait {
		return result{verdict: core.VerdictSkipped, reason: "unknown action " + string(dec.Action)}
	}
	// A stacked pull request waits for its base and is skipped when that one is not merged. Once it is, the
	// pull request is re-pointed to where the lower one went, brought up to date and its CI awaited again.
	retargeted := false
	if dep := r.stackedOn(x.p); dep != 0 {
		if !r.chosen(dep) {
			return result{verdict: core.VerdictSkipped, reason: fmt.Sprintf("stacked on #%d, which is not part of this land", dep)}
		}
		select {
		case <-r.doneCh[dep]:
		case <-r.stopCh:
			return x.interrupted()
		}
		if v := r.result(dep); v != core.VerdictMerged {
			return result{verdict: core.VerdictSkipped, reason: fmt.Sprintf("stacked on #%d, which was not merged in this land (%s); waits for it to be merged", dep, v)}
		}
		if fresh, err := r.d.Forge.Get(x.p.Number); err == nil {
			x.p, x.head = fresh, fresh.HeadSHA
		}
		var stop *result
		if retargeted, stop = x.retarget(dep); stop != nil {
			return *stop
		}
	} else {
		// The pull request under it is not in this land: merged before it, closed, or none at all (SPEC §6).
		var stop *result
		if retargeted, stop = x.earlier(); stop != nil {
			return *stop
		}
	}
	if r.isDraining() {
		return x.interrupted()
	}
	// Copilot's review, when it was requested and is not there yet, is waited for once, before the first fix
	// session or CI wait; the pull request may be decided again then (v2.14 SPEC C1).
	note, stop := x.waitCopilot()
	if stop != nil {
		return *stop
	}
	x.copilot = note
	dec = x.dec

	// The base: brought in by the forge; when that conflicts, the fix session resolves it.
	conflict := false
	if x.p.Mergeable == core.MergeableConflict || retargeted {
		if err := r.d.Forge.UpdateBranch(x.p.Number); err != nil {
			conflict = true
			r.say("#%d: %s does not merge cleanly (%v); the fix session resolves it", x.p.Number, x.p.Base, err)
		}
	}

	needSession := dec.Action != landrule.Merge || conflict || len(dec.Failing) > 0
	pushed := retargeted // a new base: the checks start again
	// Failing checks alone are decided on before the first fix session, as after a CI wait (v2.25 SPEC L1-L3).
	var failedNow []core.Check
	if needSession && !conflict && failingOnly(dec) {
		failedNow, needSession = dec.Failing, false
	}
	for {
		if needSession {
			if res, ok := x.fix(conflict); !ok {
				return res
			} else if res.verdict != "" {
				return res
			}
			pushed, conflict, needSession = true, false, false
			x.local = nil
			if x.dec.Action == landrule.FixWait {
				return x.askAgain([]string{x.dec.WaitFor}, "fixed and pushed")
			}
		}
		var state string
		var failed, checks []core.Check
		fromDecision := failedNow != nil // the decision's checks: no CI was awaited
		if fromDecision {
			state, failed, failedNow = core.CIFail, failedNow, nil
		} else {
			state, failed, checks = x.waitCI(pushed)
		}
		pushed = false
		switch state {
		case core.CIPass:
			x.billingRan()
			x.ciPassed()
		case core.CIBlocked:
			x.billingBlocked(blockedReason(checks))
			run, stop := x.runLocal(checks)
			if stop != nil {
				return *stop
			}
			if !run.ok {
				if x.rounds >= x.maxRounds() {
					return result{verdict: core.VerdictLeft, stage: core.StageCI, commit: x.head,
						reason: fmt.Sprintf("the checks cannot start on the forge (%s), and the local check `%s` still fails after %d session(s)",
							run.reason, run.failed, x.rounds)}
				}
				if r.isDraining() {
					return x.interrupted()
				}
				// One more session, with the failed command's output as its log.
				name := "local: " + run.failed
				x.localLogs = map[string]string{name: run.log}
				x.dec.Fix, x.dec.Suggest = nil, nil
				x.dec.Failing = []core.Check{{Name: name, State: core.CheckFail}}
				needSession = true
				continue
			}
			x.local = run
		case core.CIFail:
			if !fromDecision {
				x.billingRan()
			}
			// Before a fix session: a stale branch, flaky jobs, a red base (v2.25 SPEC L1-L3).
			conflictNow := false
			if !r.isDraining() {
				next, stop := x.onFailure(failed)
				if stop != nil {
					return *stop
				}
				if next == nextChecks {
					pushed = true
					continue
				}
				conflictNow = next == nextConflict
			}
			if x.rounds >= x.maxRounds() {
				return result{verdict: core.VerdictLeft, stage: core.StageCI, commit: x.head,
					reason: fmt.Sprintf("checks still failing after %d session(s): %s", x.rounds, names(failed))}
			}
			if r.isDraining() {
				return x.interrupted()
			}
			// One more session, with the failing logs; the comments were dealt with.
			x.dec.Fix, x.dec.Suggest, x.dec.Failing = nil, nil, failed
			needSession, conflict = true, conflictNow
			continue
		case core.CIPending:
			return x.interrupted()
		default:
			return result{verdict: core.VerdictLeft, stage: core.StageCI, commit: x.head,
				reason: fmt.Sprintf("checks still pending after %s", r.d.Cfg.Land.CITimeout)}
		}
		res, late := x.merge()
		if !late {
			return res
		}
		// The base moved under the pull request (a sibling was merged): a conflict round (SPEC §3).
		if x.rounds >= x.maxRounds() {
			return x.conflictLeft()
		}
		if r.isDraining() {
			return x.interrupted()
		}
		x.dec.Fix, x.dec.Suggest, x.dec.Failing = nil, nil, nil
		x.dec.Reason = strings.TrimSpace(dec.Reason + "; the base changed after the review")
		needSession, conflict = true, true
	}
}

// conflictLeft ends a pull request whose conflict with its base is left after the rounds, with the files.
func (x *pr) conflictLeft() result {
	if x.wt == "" {
		if wt, head, err := x.worktree(true); err == nil {
			x.wt, x.before = wt, head
		}
	} else {
		_ = x.fetchBase()
	}
	reason := fmt.Sprintf("the base %s does not merge into %s and the %d round(s) of land.rounds are used up", x.p.Base, x.p.Head, x.rounds)
	if files := x.conflictFiles(); len(files) > 0 {
		reason += "; the files that conflict: " + strings.Join(files, ", ")
	}
	return result{verdict: core.VerdictLeft, stage: core.StageConflict, commit: x.head, reason: reason}
}

// retarget re-points a pull request still aimed at the branch of the merged pull request dep to the branch
// dep was merged into. It reports whether it re-pointed it; stop set: the pull request ends with it.
func (x *pr) retarget(dep int) (retargeted bool, stop *result) {
	r := x.r
	lower, found := r.pull(dep)
	into := r.into(dep)
	if !found || into == "" || x.p.Base != lower.Head || x.p.Base == into {
		return false, nil
	}
	return x.repoint(dep, into)
}

// fix runs one fix session and handles what it left: the checks, the push, the replies and the threads.
// ok false or a verdict set: the pull request ends with res.
func (x *pr) fix(conflict bool) (res result, ok bool) {
	r := x.r
	if x.wt == "" {
		wt, head, err := x.worktree(conflict)
		if err != nil {
			if why, left := asLeft(err); left {
				return result{verdict: core.VerdictLeft, stage: core.StageWorktree, commit: x.head, reason: why, keep: true}, false
			}
			return result{verdict: core.VerdictFailed, stage: core.StageWorktree, reason: err.Error(), keep: true}, false
		}
		x.wt, x.before = wt, head
	} else if conflict {
		if err := x.fetchBase(); err != nil {
			return result{verdict: core.VerdictFailed, stage: core.StageWorktree, reason: fmt.Sprintf("fetch the base %s: %v", x.p.Base, err), keep: true}, false
		}
	}
	x.rounds++
	start, _ := x.git("rev-parse", "HEAD")
	if start == "" {
		start = x.before
	}
	dec := x.dec
	if conflict {
		dec.Reason = strings.TrimSpace(dec.Reason + fmt.Sprintf("; the base %s does not merge cleanly into %s: merge %s/%s in, resolve the conflicts and commit",
			x.p.Base, x.p.Head, r.remote, x.p.Base))
	}
	logs := map[string]string{}
	for _, c := range dec.Failing {
		if l, local := x.localLogs[c.Name]; local {
			logs[c.Name] = l
			continue
		}
		if l, err := r.d.Forge.FailedLog(c, logTail); err == nil {
			logs[c.Name] = l
		}
	}
	x.localLogs = nil
	report, failed := x.session(dec, logs, start)
	if failed.verdict != "" {
		failed.commit, _ = x.git("rev-parse", "HEAD")
		failed.keep = true
		return failed, false
	}

	// The checks after the session: a clean tree, commits beyond the start, nothing rewritten.
	tracked, untracked, err := r.d.Repo.Dirty(x.wt)
	if err != nil {
		return result{verdict: core.VerdictFailed, stage: core.StageVerify, reason: err.Error(), keep: true}, false
	}
	if n := len(tracked) + len(untracked); n > 0 {
		return result{verdict: core.VerdictFailed, stage: core.StageVerify, keep: true,
			reason: fmt.Sprintf("the session left %d uncommitted path(s), such as %s; nothing was pushed", n, first(tracked, untracked))}, false
	}
	head, err := x.git("rev-parse", "HEAD")
	if err != nil {
		return result{verdict: core.VerdictFailed, stage: core.StageVerify, reason: err.Error(), keep: true}, false
	}
	replies := landReplies(report)
	if head == start {
		if needsCommit(dec, conflict, replies) {
			if why := notInPR(report); why != "" {
				return result{verdict: core.VerdictLeft, stage: core.StageCI, commit: head, keep: true,
					reason: "the fix session found the failure outside this pull request: " + why}, false
			}
			return result{verdict: core.VerdictFailed, stage: core.StageVerify, commit: head, keep: true,
				reason: "the session made no commit; nothing was pushed"}, false
		}
	} else {
		if _, err := x.git("merge-base", "--is-ancestor", start, head); err != nil {
			return result{verdict: core.VerdictFailed, stage: core.StageVerify, commit: head, keep: true,
				reason: "the session rewrote the branch's history; wavego never forces a push, nothing was pushed"}, false
		}
		if err := x.push(); err != nil {
			if why, left := asLeft(err); left {
				return result{verdict: core.VerdictLeft, stage: core.StagePush, commit: head, keep: true, reason: why}, false
			}
			return result{verdict: core.VerdictFailed, stage: core.StagePush, commit: head, keep: true, reason: err.Error()}, false
		}
		x.ev(core.EvLandPushed, core.LandPushedData{Number: x.p.Number, Head: head})
		r.say("#%d: pushed %s to %s", x.p.Number, head, x.p.Head)
		x.markViewed("after the push")
		x.mainBehind()
	}
	x.head = head

	// The replies, under their comments.
	byID := map[string]core.Comment{}
	for _, c := range append(append([]core.Comment(nil), dec.Fix...), dec.Suggest...) {
		byID[c.ID] = c
	}
	answered := map[string]bool{}
	var fixedThreads []string
	var disagreed []core.Comment
	for _, rep := range replies {
		c, found := byID[rep.CommentID]
		if !found {
			r.warn(x.id, fmt.Sprintf("#%d: the session replied to comment %s, which it was not given; the reply is not posted", x.p.Number, rep.CommentID))
			continue
		}
		if err := r.d.Forge.Reply(x.p.Number, c, rep.Text); err != nil {
			r.warn(x.id, fmt.Sprintf("#%d: posting the reply to comment %s failed: %v", x.p.Number, c.ID, err))
			continue
		}
		answered[c.ID] = true
		x.ev(core.EvLandReplied, core.LandRepliedData{Number: x.p.Number, Comment: c.ID, Verdict: rep.Verdict})
		switch rep.Verdict {
		case "fixed":
			if c.ThreadID != "" {
				fixedThreads = append(fixedThreads, c.ThreadID)
			}
		case "disagree":
			disagreed = append(disagreed, c)
		}
	}

	// A conflict the session could not resolve: the pull request is left with the reason.
	if conflict {
		if _, err := x.git("merge-base", "--is-ancestor", r.remote+"/"+x.p.Base, "HEAD"); err != nil {
			reason := fmt.Sprintf("the base %s does not merge into %s and the session did not resolve it", x.p.Base, x.p.Head)
			if files := x.conflictFiles(); len(files) > 0 {
				reason += "; the files that conflict: " + strings.Join(files, ", ")
			}
			return result{verdict: core.VerdictLeft, stage: core.StageConflict, commit: head, reason: reason}, false
		}
	}
	var unanswered []string
	for _, c := range dec.Fix {
		if !answered[c.ID] {
			unanswered = append(unanswered, c.ID)
		}
	}
	if x.dec.Action == landrule.FixWait {
		return result{}, true // threads are left for the reviewer
	}
	if len(disagreed) > 0 {
		return x.askAgain(authors(people(disagreed), x.p.Author), fmt.Sprintf("disagreed with %d comment(s)", len(disagreed))), false
	}
	if len(unanswered) > 0 {
		return result{verdict: core.VerdictLeft, stage: core.StageReview, commit: head,
			reason: fmt.Sprintf("the session gave no reply to comment(s) %s; nothing merges with an unanswered comment", strings.Join(unanswered, ", "))}, false
	}
	// Going to merge: the threads it fixed are resolved.
	for _, t := range fixedThreads {
		if err := r.d.Forge.Resolve(t); err != nil {
			r.warn(x.id, fmt.Sprintf("#%d: resolving thread %s failed: %v; the reply is posted and the thread is left open", x.p.Number, t, err))
		}
	}
	return result{}, true
}

// needsCommit reports whether a fix session had to commit: it did, unless it only answered or disagreed.
func needsCommit(dec landrule.Decision, conflict bool, replies []brief.Reply) bool {
	if conflict || len(dec.Failing) > 0 || len(replies) == 0 {
		return true
	}
	for _, rep := range replies {
		if rep.Verdict == "fixed" {
			return true
		}
	}
	return false
}

// askAgain asks reviewers for a new review and ends the pull request as waiting.
func (x *pr) askAgain(logins []string, what string) result {
	r := x.r
	var asked []string
	for _, l := range logins {
		if l == "" || l == x.p.Author {
			continue
		}
		if err := r.d.Forge.RequestReview(x.p.Number, l); err != nil {
			r.warn(x.id, fmt.Sprintf("#%d: asking %s for a new review failed: %v", x.p.Number, l, err))
			continue
		}
		asked = append(asked, l)
	}
	reason := what + "; waits for the reviewer"
	if len(asked) > 0 {
		reason = fmt.Sprintf("%s; asked %s for a new review", what, strings.Join(asked, ", "))
	}
	return result{verdict: core.VerdictWaiting, stage: core.StageReview, reason: reason, commit: x.head}
}

// merge reads the pull request again and merges it, unless --no-merge or the land drains. Pull requests of
// one base are merged one at a time. late: the base no longer merges into it (it turned conflicting, or the
// forge refused the merge for a conflict); the caller gives it a conflict round (v1.8 SPEC §3).
func (x *pr) merge() (res result, late bool) {
	r := x.r
	if r.o.NoMerge {
		return result{verdict: core.VerdictDone, reason: "ready to merge; not merged (--no-merge)", commit: x.head}, false
	}
	if r.isDraining() {
		return x.interrupted(), false
	}
	mu := r.baseLock(x.p.Base)
	mu.Lock()
	defer mu.Unlock()
	switch x.mergeable() {
	case core.MergeableConflict:
		r.say("#%d: %s changed and no longer merges into it; a conflict round", x.p.Number, x.p.Base)
		return result{}, true
	case "stopped":
		return x.interrupted(), false
	}
	if x.local != nil && x.local.ok && !x.commented {
		if err := r.d.Forge.Comment(x.p.Number, localComment(x.local)); err != nil {
			r.warn(x.id, fmt.Sprintf("#%d: posting the comment on the local checks failed: %v; the merge goes on", x.p.Number, err))
		} else {
			x.commented = true
			x.ev(core.EvLandCommented, core.LandCommentedData{PR: x.p.Number, Kind: core.CommentLocalChecks})
		}
	}
	x.markViewed("before the merge")
	method, del := r.mergeMethod(x.p)
	if err := r.d.Forge.Merge(x.p.Number, method, del); err != nil {
		switch {
		case methodRefusal(err.Error()):
			return result{verdict: core.VerdictLeft, stage: core.StagePR, commit: x.head,
				reason: fmt.Sprintf("the repository does not allow %s merges; change land.merge_by_repo or the repository's settings", method)}, false
		case protectedRefusal(err.Error()):
			x.billingProtected()
			return result{verdict: core.VerdictWaiting, stage: core.StageProtected, commit: x.head,
				reason: fmt.Sprintf("the forge refused the merge because the base branch's rules require checks that did not pass there (%v); "+
					"wavego never merges with administrator rights: clear the account's block and re-run the checks, "+
					"or change the rule of %s; then land again", err, x.p.Base)}, false
		case conflictRefusal(err.Error()):
			r.say("#%d: the merge was refused for a conflict with %s (%v); a conflict round", x.p.Number, x.p.Base, err)
			return result{}, true
		}
		return result{verdict: core.VerdictLeft, stage: core.StagePR, commit: x.head,
			reason: fmt.Sprintf("the merge failed: %v", err)}, false
	}
	r.mu.Lock()
	r.mergedInto[x.p.Number] = x.p.Base
	r.mu.Unlock()
	x.ev(core.EvLandMerged, core.LandMergedData{Number: x.p.Number, Method: method, BranchDeleted: del})
	reason := "merged with " + method
	if x.local != nil && x.local.ok {
		reason += fmt.Sprintf(" on local checks (%s) that passed on %s; CI could not start: %s", strings.Join(x.local.commands, "; "),
			x.local.commit, x.local.reason)
		x.billingMerged()
	}
	if x.copilot != "" {
		reason += "; " + x.copilot
	}
	return result{verdict: core.VerdictMerged, reason: reason, commit: x.head}, false
}

// markViewed marks the pull request's files that match pr.auto_viewed viewed, again those a push changed
// since their mark (v2.22 SPEC V1). A failure is a warning in the land's report; the land goes on.
func (x *pr) markViewed(when string) {
	r := x.r
	marked, total, _, err := prpub.MarkViewed(r.d.Forge, x.p.Number, r.d.Cfg.PR.AutoViewed)
	if err != nil {
		r.warn(x.id, fmt.Sprintf("#%d: marking the matching files viewed %s failed (%d of %d viewed): %v; the land goes on",
			x.p.Number, when, marked, total, err))
	}
}

// mergeable reads the pull request again just before the merge: "unknown" is read again every mergeablePoll
// for up to mergeableWait. It returns the forge's answer, "" when it could not read it, or "stopped".
func (x *pr) mergeable() string {
	r := x.r
	deadline := r.d.Clock.Now().Add(mergeableWait)
	for {
		p, err := r.d.Forge.Get(x.p.Number)
		if err != nil {
			return "" // the merge itself says what is wrong
		}
		if p.Mergeable != core.MergeableUnknown || !r.d.Clock.Now().Before(deadline) {
			return p.Mergeable
		}
		select {
		case <-r.stopCh:
			return "stopped"
		case <-r.d.Clock.After(mergeablePoll):
		}
	}
}

// protectedRefusal reports whether the forge refused a merge for the base branch's rules: required checks
// that are missing or did not pass.
func protectedRefusal(msg string) bool {
	msg = strings.ToLower(msg)
	for _, p := range []string{"required status check", "required check", "base branch policy", "protected branch",
		"status checks are required", "repository rule"} {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

// methodRefusal reports whether the forge refused a merge because the repository does not allow its method
// ("Squash merges are not allowed on this repository.", "Merge commits are not allowed on this repository.").
func methodRefusal(msg string) bool {
	msg = strings.ToLower(msg)
	for _, p := range []string{"not allowed on this repository", "merges are not allowed", "merge commits are not allowed",
		"merging is not allowed"} {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

// conflictRefusal reports whether the forge refused a merge because the pull request conflicts with its base.
func conflictRefusal(msg string) bool {
	msg = strings.ToLower(msg)
	for _, p := range []string{"conflict", "cannot be cleanly created", "not mergeable", "head branch was modified"} {
		if strings.Contains(msg, p) {
			return true
		}
	}
	return false
}

// waitCI polls the checks every ciPoll for up to land.ci_timeout. After a push the first read waits one poll,
// so the new checks have started. It returns the state and the failing checks.
func (x *pr) waitCI(pushed bool) (string, []core.Check, []core.Check) {
	r := x.r
	timeout := r.d.Cfg.Land.CITimeout
	deadline := r.d.Clock.Now().Add(timeout)
	wait := pushed
	for {
		if wait {
			d := min(ciPoll, deadline.Sub(r.d.Clock.Now()))
			if d > 0 {
				select {
				case <-r.stopCh:
					x.ev(core.EvLandCI, core.LandCIData{Number: x.p.Number, State: core.CIPending})
					return core.CIPending, nil, nil
				case <-r.d.Clock.After(d):
				}
			}
		}
		wait = true
		checks, err := r.d.Forge.Checks(x.p.Number)
		state, failed := core.CIPending, []core.Check(nil)
		if err != nil {
			checks = nil
		}
		if err == nil {
			state, failed = ciState(checks)
		} else {
			r.log.Warn("read the checks failed", "number", x.p.Number, "err", err)
		}
		if state == core.CIPending && !r.d.Clock.Now().Before(deadline) {
			state = core.CITimeout
		}
		if state != core.CIPending {
			x.ev(core.EvLandCI, core.LandCIData{Number: x.p.Number, State: state})
			return state, failed, checks
		}
	}
}

// ciState sums the checks: any that ran and failed is fail, else any pending is pending, else any blocked
// (it never started, for an account reason) is blocked, else pass. None is pass. A blocked check is never a
// failure to fix and never a pass (v1.8 SPEC §4).
func ciState(checks []core.Check) (string, []core.Check) {
	var failed []core.Check
	pending, blocked := false, false
	for _, c := range checks {
		switch {
		case c.Blocked:
			blocked = true
		case c.State == core.CheckFail:
			failed = append(failed, c)
		case c.State == core.CheckPending:
			pending = true
		}
	}
	switch {
	case len(failed) > 0:
		return core.CIFail, failed
	case pending:
		return core.CIPending, nil
	case blocked:
		return core.CIBlocked, nil
	}
	return core.CIPass, nil
}

func (x *pr) maxRounds() int {
	if n := x.r.d.Cfg.Land.Rounds; n > 0 {
		return n
	}
	return 2
}

// interrupted ends a pull request the land drained or stopped before it was done.
func (x *pr) interrupted() result {
	return result{verdict: core.VerdictInterrupted, reason: "the land was drained or stopped before it was done", commit: x.head}
}

// finalize records the result, removes the worktree unless it is kept, and wakes what is stacked on it.
func (x *pr) finalize(res result) {
	r := x.r
	x.ev(core.EvPkgFinalized, core.PkgFinalizedData{Verdict: res.verdict, Stage: res.stage, Reason: res.reason, Commit: res.commit})
	line := fmt.Sprintf("#%d: %s", x.p.Number, res.verdict)
	if res.reason != "" {
		line += " (" + res.reason + ")"
	}
	r.say("%s", line)
	if x.wt != "" && !res.keep {
		if err := r.inMain(func() error { return r.d.Repo.RemoveWorktree(x.wt) }); err != nil {
			r.warn(x.id, err.Error())
		}
	}
	r.mu.Lock()
	r.results[x.p.Number] = res.verdict
	ch := r.doneCh[x.p.Number]
	r.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// result returns the verdict of a pull request that ended.
func (r *runner) result(number int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.results[number]
}

func (x *pr) ev(typ string, data any) {
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg, e.Span = 1, x.id, x.span
	x.r.emit(e)
}

// into returns the base a pull request of this land was merged into, or "".
func (r *runner) into(number int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.mergedInto[number]
}

// people drops the comments of bots: a bot is never asked for a review.
func people(cs []core.Comment) []core.Comment {
	var out []core.Comment
	for _, c := range cs {
		if !c.Bot {
			out = append(out, c)
		}
	}
	return out
}

// authors returns the authors of comments, once each and sorted, without skip.
func authors(cs []core.Comment, skip string) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range cs {
		if c.Author != "" && c.Author != skip && !seen[c.Author] {
			seen[c.Author] = true
			out = append(out, c.Author)
		}
	}
	sort.Strings(out)
	return out
}

func names(cs []core.Check) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return strings.Join(out, ", ")
}

func first(lists ...[]string) string {
	for _, l := range lists {
		if len(l) > 0 {
			return l[0]
		}
	}
	return ""
}

func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}
