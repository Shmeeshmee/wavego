package land

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

func comment(id, thread, author string) core.Comment {
	return core.Comment{ID: id, ThreadID: thread, Author: author, Path: "main.go", Line: 3, Body: "please fix " + id}
}

// TestApprovedCleanIsMergedWithoutSession: an approved pull request with green checks is merged, with no session.
func TestApprovedCleanIsMergedWithoutSession(t *testing.T) {
	w := newWorld(t)
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved, Reason: "approved by octo-user"})
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(3) != 0 || len(w.pushed()) != 0 {
		t.Fatalf("a session or a push: %d %v", w.launch.starts(3), w.pushed())
	}
	if !reflect.DeepEqual(w.forge.Merged, []forgetest.Merge{{Number: 3, Method: "squash", DeleteBranch: true}}) {
		t.Fatalf("merged: %+v", w.forge.Merged)
	}
	if got := w.calls("Reply", "Resolve", "RequestReview", "UpdateBranch"); len(got) != 0 {
		t.Fatalf("calls: %v", got)
	}
	want := []string{core.EvLandRead, core.EvLandCI, core.EvLandMerged, core.EvPkgFinalized}
	if got := w.types(id, 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	st, _ := mustRun(t, w, id).State()
	if st.Kind != core.RunKindLand || st.Status != core.RunFinished || st.Pkg("pr-3").Status != core.PkgMerged {
		t.Fatalf("state: %s %s %+v", st.Kind, st.Status, st.Pkg("pr-3"))
	}
}

func mustRun(t *testing.T, w *world, id string) core.Run {
	t.Helper()
	run, err := w.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// TestCommentsFixedRepliedResolvedMerged: comments are fixed by a session, pushed, replied to, their threads
// resolved, and the pull request merged.
func TestCommentsFixedRepliedResolvedMerged(t *testing.T) {
	w := newWorld(t)
	w.pr(4, "feat/demo", "main")
	c1, c2 := comment("c1", "t1", me), comment("c2", "t2", me)
	w.decide(4, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{c1, c2}})
	w.script(4, func(k int, spec core.SessionSpec) act {
		return act{commit: true, report: "REPLY c1 fixed: renamed it\nREPLY c2 answered: it runs once\nSTATUS: done\n",
			res: core.SessionResult{Usage: core.Usage{CostUSD: 0.5}}}
	})
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged || f.Commit != "fix001" {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(4) != 1 || !reflect.DeepEqual(w.pushed(), []string{"feat/demo"}) {
		t.Fatalf("sessions %d pushes %v", w.launch.starts(4), w.pushed())
	}
	if len(w.forge.Replies) != 2 || w.forge.Replies[0].Body != "renamed it" || w.forge.Replies[1].Comment.ID != "c2" {
		t.Fatalf("replies: %+v", w.forge.Replies)
	}
	if !reflect.DeepEqual(w.forge.Resolved, []string{"t1"}) {
		t.Fatalf("resolved: %v (only the fixed thread)", w.forge.Resolved)
	}
	if len(w.forge.Merged) != 1 {
		t.Fatalf("merged: %+v", w.forge.Merged)
	}
	types := w.types(id, 4)
	for _, typ := range []string{core.EvPkgQueued, core.EvPkgAdmitted, core.EvPkgWorktree, core.EvSessionStarted,
		core.EvLandPushed, core.EvLandReplied, core.EvLandCI, core.EvLandMerged} {
		if !has(types, typ) {
			t.Errorf("no %s in %v", typ, types)
		}
	}
	if !has(w.git.Lines(), "git worktree add --detach "+w.wt(4)+" origin/feat/demo") {
		t.Fatalf("no worktree of the head branch: %v", w.git.Lines())
	}
	if len(w.briefs) != 1 || w.briefs[0].Worktree != w.wt(4) || len(w.briefs[0].Decision.Fix) != 2 {
		t.Fatalf("brief: %+v", w.briefs)
	}
	if !has(w.repo.removed, w.wt(4)) {
		t.Fatalf("worktree not removed: %v", w.repo.removed)
	}
	st, _ := mustRun(t, w, id).State()
	if st.Usage().CostUSD != 0.5 {
		t.Fatalf("cost %v", st.Usage().CostUSD)
	}
}

// TestChangeRequestWaits: a change request is fixed, pushed and replied to, the reviewer is asked again,
// nothing is merged and no thread is resolved.
func TestChangeRequestWaits(t *testing.T) {
	w := newWorld(t)
	w.pr(5, "feat/demo", "main")
	w.decide(5, landrule.Decision{Action: landrule.FixWait, Answer: landrule.AnswerChangesRequested,
		Fix: []core.Comment{comment("c1", "t1", "octo-reviewer")}, WaitFor: "octo-reviewer"})
	w.script(5, func(int, core.SessionSpec) act {
		return act{commit: true, report: "REPLY c1 fixed: done\n"}
	})
	id, err := w.land(Options{PRs: []int{5}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 5)
	if f.Verdict != core.VerdictWaiting || f.Stage != core.StageReview || !strings.Contains(f.Reason, "octo-reviewer") {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Replies) != 1 || len(w.pushed()) != 1 {
		t.Fatalf("replies %+v pushes %v", w.forge.Replies, w.pushed())
	}
	if !reflect.DeepEqual(w.forge.Requested[5], []string{"octo-reviewer"}) {
		t.Fatalf("requested: %v", w.forge.Requested)
	}
	if len(w.forge.Merged) != 0 || len(w.forge.Resolved) != 0 || len(w.calls("Checks")) != 1 {
		t.Fatalf("merged %v resolved %v calls %v", w.forge.Merged, w.forge.Resolved, w.forge.CallLog())
	}
}

// TestDisagreementTurnsMergeIntoWaiting: a disagreement is posted as a reply and the pull request waits for
// the reviewer instead of merging.
func TestDisagreementTurnsMergeIntoWaiting(t *testing.T) {
	w := newWorld(t)
	w.pr(6, "feat/demo", "main")
	w.forge.Lock()
	p := w.forge.PRs[6]
	p.Author = "octo-bot"
	w.forge.PRs[6] = p
	w.forge.Unlock()
	w.decide(6, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerLand,
		Fix: []core.Comment{comment("c1", "t1", me), comment("c2", "t2", me)}})
	w.script(6, func(int, core.SessionSpec) act {
		return act{commit: true, report: "REPLY c1 fixed: done\nREPLY c2 disagree: the old name is the API's\n"}
	})
	id, err := w.land(Options{PRs: []int{6}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 6); f.Verdict != core.VerdictWaiting || f.Stage != core.StageReview {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Replies) != 2 || w.forge.Replies[1].Body != "the old name is the API's" {
		t.Fatalf("replies: %+v", w.forge.Replies)
	}
	if len(w.forge.Merged) != 0 || len(w.forge.Resolved) != 0 {
		t.Fatalf("merged %v resolved %v", w.forge.Merged, w.forge.Resolved)
	}
	if !reflect.DeepEqual(w.forge.Requested[6], []string{me}) {
		t.Fatalf("requested: %v", w.forge.Requested)
	}
}

// TestFailingCIGetsOneMoreSessionThenLeft: failing CI after the fix gets one more session with the failing
// logs, and is then left.
func TestFailingCIGetsOneMoreSessionThenLeft(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.RerunFailed = 0 // no re-run of the failed jobs (v2.25 L2), so every CI wait is a fix session
	w.pr(7, "feat/demo", "main")
	w.forge.Lock()
	w.forge.ChecksOf[7] = []core.Check{{Name: "test", State: "fail", RunID: "r1"}, {Name: "lint", State: "pass"}}
	w.forge.Logs["r1"] = "FAIL TestX"
	w.forge.Unlock()
	w.decide(7, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
		Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(7, func(k int, _ core.SessionSpec) act {
		return act{commit: true, report: "REPLY c1 fixed: done\n"}
	})
	id, err := w.land(Options{PRs: []int{7}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 7)
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageCI || !strings.Contains(f.Reason, "test") {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(7) != 2 {
		t.Fatalf("sessions: %d", w.launch.starts(7))
	}
	if len(w.briefs) != 2 || w.briefs[1].Logs["test"] != "FAIL TestX" || len(w.briefs[1].Decision.Fix) != 0 || w.briefs[1].Round != 2 {
		t.Fatalf("second brief: %+v", w.briefs)
	}
	if len(w.forge.Merged) != 0 {
		t.Fatalf("merged %v", w.forge.Merged)
	}
	var states []string
	for _, e := range w.events(id) {
		if e.Type == core.EvLandCI {
			var d core.LandCIData
			_ = e.Decode(&d)
			states = append(states, d.State)
		}
	}
	if !reflect.DeepEqual(states, []string{core.CIFail, core.CIFail}) {
		t.Fatalf("ci: %v", states)
	}
}

// TestPendingCIIsLeftAfterTimeout: checks that stay pending are left after land.ci_timeout.
func TestPendingCIIsLeftAfterTimeout(t *testing.T) {
	w := newWorld(t)
	w.pr(8, "feat/demo", "main")
	w.forge.Lock()
	w.forge.ChecksOf[8] = []core.Check{{Name: "test", State: "pending"}}
	w.forge.Unlock()
	w.decide(8, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	start := w.clock.Now()
	id, err := w.land(Options{PRs: []int{8}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 8); f.Verdict != core.VerdictLeft || f.Stage != core.StageCI {
		t.Fatalf("%+v", f)
	}
	if w.clock.Since(start) < w.cfg.Land.CITimeout || len(w.calls("Checks")) < 5 {
		t.Fatalf("waited %s, %d reads", w.clock.Since(start), len(w.calls("Checks")))
	}
	if len(w.forge.Merged) != 0 {
		t.Fatal("merged")
	}
	var last core.LandCIData
	for _, e := range w.events(id) {
		if e.Type == core.EvLandCI {
			_ = e.Decode(&last)
		}
	}
	if last.State != core.CITimeout {
		t.Fatalf("ci %+v", last)
	}
}

// TestConflictGoesToSession: a conflict UpdateBranch cannot settle goes to a fix session, which resolves it.
func TestConflictGoesToSession(t *testing.T) {
	w := newWorld(t)
	w.pr(9, "feat/demo", "main")
	w.forge.Lock()
	p := w.forge.PRs[9]
	p.Mergeable = core.MergeableConflict
	w.forge.PRs[9] = p
	w.forge.Unlock()
	w.decide(9, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.script(9, func(int, core.SessionSpec) act { w.mergeable(9, core.MergeableYes); return act{commit: true} })
	id, err := w.land(Options{PRs: []int{9}})
	if err != nil {
		t.Fatal(err)
	}
	if got := w.calls("UpdateBranch"); len(got) != 1 {
		t.Fatalf("update: %v", got)
	}
	if w.launch.starts(9) != 1 || len(w.briefs) != 1 || !strings.Contains(w.briefs[0].Decision.Reason, "does not merge cleanly") {
		t.Fatalf("sessions %d briefs %+v", w.launch.starts(9), w.briefs)
	}
	if !has(w.git.Lines(), "git fetch origin +refs/heads/main:refs/remotes/origin/main") {
		t.Fatalf("the base was not fetched: %v", w.git.Lines())
	}
	if f := w.final(id, 9); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
}

// TestConflictTheSessionCannotResolve: when the base still does not merge after the session, the pull
// request is left with the reason.
func TestConflictTheSessionCannotResolve(t *testing.T) {
	w := newWorld(t)
	w.pr(10, "feat/demo", "main")
	w.forge.Lock()
	p := w.forge.PRs[10]
	p.Mergeable = core.MergeableConflict
	w.forge.PRs[10] = p
	w.forge.Unlock()
	w.ancestors["origin/main HEAD"] = false
	w.decide(10, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.script(10, func(int, core.SessionSpec) act { return act{commit: true} })
	id, err := w.land(Options{PRs: []int{10}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 10); f.Verdict != core.VerdictLeft || f.Stage != core.StageConflict {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Merged) != 0 {
		t.Fatal("merged")
	}
}

// TestStackWaitsForItsBase: a stacked pull request waits for its base, which is merged with "merge" and keeps
// its branch, then is merged itself.
func TestStackWaitsForItsBase(t *testing.T) {
	w := newWorld(t)
	w.pr(12, "feat/upper", "feat/lower")
	w.pr(11, "feat/lower", "main")
	for _, n := range []int{11, 12} {
		w.decide(n, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	}
	id, err := w.land(Options{PRs: []int{12, 11}})
	if err != nil {
		t.Fatal(err)
	}
	want := []forgetest.Merge{{Number: 11, Method: "merge", DeleteBranch: false}, {Number: 12, Method: "squash", DeleteBranch: true}}
	if !reflect.DeepEqual(w.forge.Merged, want) {
		t.Fatalf("merged %+v, want %+v", w.forge.Merged, want)
	}
	if w.final(id, 12).Verdict != core.VerdictMerged {
		t.Fatal("upper not merged")
	}
}

// TestStackSkippedWhenBaseNotMerged: when the base is not merged in this land, what is stacked on it is skipped.
func TestStackSkippedWhenBaseNotMerged(t *testing.T) {
	w := newWorld(t)
	w.pr(11, "feat/lower", "main")
	w.pr(12, "feat/upper", "feat/lower")
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{11, 12}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 12)
	if f.Verdict != core.VerdictSkipped || !strings.Contains(f.Reason, "#11") {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Merged) != 0 || len(w.calls("Checks")) != 2 {
		t.Fatalf("merged %v calls %v", w.forge.Merged, w.forge.CallLog())
	}
}

// TestUnreviewedSkippedUntouched: a pull request no reviewer answered is read and skipped: no change, no
// worktree, no session.
func TestUnreviewedSkippedUntouched(t *testing.T) {
	w := newWorld(t)
	w.pr(13, "feat/demo", "main")
	id, err := w.land(Options{All: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 13); f.Verdict != core.VerdictSkipped || f.Reason != "not reviewed" {
		t.Fatalf("%+v", f)
	}
	if got := w.calls(changing...); len(got) != 0 {
		t.Fatalf("changes: %v", got)
	}
	for _, l := range w.git.Lines() {
		if strings.Contains(l, "worktree") || strings.Contains(l, "fetch") {
			t.Fatalf("git: %s", l)
		}
	}
	if w.launch.starts(13) != 0 || len(w.pushed()) != 0 {
		t.Fatal("touched")
	}
}

// TestDryRunChangesNothing: --dry-run reads and prints, makes no changing forge call, no worktree, no run.
func TestDryRunChangesNothing(t *testing.T) {
	w := newWorld(t)
	w.pr(3, "feat/a", "main")
	w.pr(4, "feat/b", "main")
	w.forge.Lock()
	p := w.forge.PRs[4]
	p.Mergeable = core.MergeableConflict
	w.forge.PRs[4] = p
	w.forge.Unlock()
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved, Reason: "approved"})
	w.decide(4, landrule.Decision{Action: landrule.FixWait, Answer: landrule.AnswerHold, WaitFor: "octo-reviewer",
		Fix: []core.Comment{comment("c1", "t1", "octo-reviewer")}})
	id, err := w.land(Options{All: true, DryRun: true})
	if err != nil || id != "" {
		t.Fatalf("%q %v", id, err)
	}
	if got := w.calls(changing...); len(got) != 0 {
		t.Fatalf("changes: %v", got)
	}
	for _, l := range w.git.Lines() {
		if l != "git remote" && l != "git symbolic-ref --quiet --short refs/remotes/origin/HEAD" { // reads only
			t.Fatalf("git: %s", l)
		}
	}
	if runs, _ := w.st.Runs(core.RunFilter{}); len(runs) != 0 {
		t.Fatalf("runs: %+v", runs)
	}
	out := w.out.String()
	for _, s := range []string{"#3 Change 3", "would: wait for CI, merge (squash, delete feat/a)", "#4",
		"ask octo-reviewer for a new review", "conflicts with main", "1 comment(s)"} {
		if !strings.Contains(out, s) {
			t.Errorf("no %q in:\n%s", s, out)
		}
	}
}

// TestNoMergeStopsBeforeMerge: --no-merge does everything except the merge.
func TestNoMergeStopsBeforeMerge(t *testing.T) {
	w := newWorld(t)
	w.pr(14, "feat/demo", "main")
	w.decide(14, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(14, func(int, core.SessionSpec) act { return act{commit: true, report: "REPLY c1 fixed: ok\n"} })
	id, err := w.land(Options{PRs: []int{14}, NoMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 14); f.Verdict != core.VerdictDone || !strings.Contains(f.Reason, "--no-merge") {
		t.Fatalf("%+v", f)
	}
	if len(w.calls("Merge")) != 0 || len(w.calls("Checks")) != 2 || len(w.forge.Replies) != 1 {
		t.Fatalf("calls %v", w.forge.CallLog())
	}
}

// TestDirtyOrNoCommitFailsAndPushesNothing: a session that leaves a dirty tree, or makes no commit, is
// failed and nothing is pushed, replied or merged.
func TestDirtyOrNoCommitFailsAndPushesNothing(t *testing.T) {
	for name, s := range map[string]act{
		"dirty":     {commit: true, dirty: true, report: "REPLY c1 fixed: ok\n"},
		"no commit": {report: "REPLY c1 fixed: ok\n"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.pr(15, "feat/demo", "main")
			w.decide(15, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
			w.script(15, func(int, core.SessionSpec) act { return s })
			id, err := w.land(Options{PRs: []int{15}})
			if err != nil {
				t.Fatal(err)
			}
			if f := w.final(id, 15); f.Verdict != core.VerdictFailed || f.Stage != core.StageVerify {
				t.Fatalf("%+v", f)
			}
			if len(w.pushed()) != 0 || len(w.calls(changing...)) != 0 {
				t.Fatalf("pushes %v calls %v", w.pushed(), w.forge.CallLog())
			}
			if has(w.repo.removed, w.wt(15)) {
				t.Fatal("the worktree of a failed pull request is kept")
			}
		})
	}
}

// TestOnlyAnsweredNeedsNoCommit: a session that only answers questions may make no commit.
func TestOnlyAnsweredNeedsNoCommit(t *testing.T) {
	w := newWorld(t)
	w.pr(16, "feat/demo", "main")
	w.decide(16, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(16, func(int, core.SessionSpec) act { return act{report: "REPLY c1 answered: it runs once\n"} })
	id, err := w.land(Options{PRs: []int{16}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 16); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if len(w.pushed()) != 0 || len(w.forge.Replies) != 1 || len(w.forge.Resolved) != 0 {
		t.Fatalf("pushes %v replies %v resolved %v", w.pushed(), w.forge.Replies, w.forge.Resolved)
	}
}

// TestUnansweredCommentIsNotMerged: a comment the session gave no reply to keeps the pull request from merging.
func TestUnansweredCommentIsNotMerged(t *testing.T) {
	w := newWorld(t)
	w.pr(17, "feat/demo", "main")
	w.decide(17, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
		Fix: []core.Comment{comment("c1", "t1", me), comment("c2", "t2", me)}})
	w.script(17, func(int, core.SessionSpec) act { return act{commit: true, report: "REPLY c1 fixed: ok\n"} })
	id, err := w.land(Options{PRs: []int{17}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 17); f.Verdict != core.VerdictLeft || !strings.Contains(f.Reason, "c2") {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Merged) != 0 || len(w.forge.Resolved) != 0 {
		t.Fatal("merged or resolved")
	}
}

// TestResolveFailureWarns: a thread the API cannot resolve is left open with a warning, and the merge goes on.
func TestResolveFailureWarns(t *testing.T) {
	w := newWorld(t)
	w.pr(18, "feat/demo", "main")
	w.forge.Errs["Resolve"] = errors.New("not allowed")
	w.decide(18, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(18, func(int, core.SessionSpec) act { return act{commit: true, report: "REPLY c1 fixed: ok\n"} })
	id, err := w.land(Options{PRs: []int{18}})
	if err != nil {
		t.Fatal(err)
	}
	if !has(w.types(id, 18), core.EvWarning) || w.final(id, 18).Verdict != core.VerdictMerged {
		t.Fatalf("%v", w.types(id, 18))
	}
}

// TestHistoryChoosesWavegoPullRequests: without --pr or --all, only the pull requests the history records
// are taken; a fork is skipped.
func TestHistoryChoosesWavegoPullRequests(t *testing.T) {
	w := newWorld(t)
	w.pr(20, "feat/a", "main")
	w.pr(21, "feat/b", "main")
	w.forge.Lock()
	p := w.forge.PRs[21]
	p.FromFork = true
	w.forge.PRs[21] = p
	w.forge.Unlock()
	w.decide(20, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.decide(21, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{21}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 21); f.Verdict != core.VerdictSkipped || !strings.Contains(f.Reason, "fork") {
		t.Fatalf("%+v", f)
	}
	// No history: nothing to land.
	id, err = w.land(Options{})
	if err != nil || id != "" || !strings.Contains(w.out.String(), "no open pull request") {
		t.Fatalf("%q %v", id, err)
	}
}

// TestPreflight: a land needs a signed-in gh, a remote and the main checkout.
func TestPreflight(t *testing.T) {
	w := newWorld(t)
	w.forge.Errs["Me"] = errors.New("not logged in")
	if _, err := w.land(Options{All: true}); err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("%v", err)
	}
	delete(w.forge.Errs, "Me")
	w.repo.noRemote = true
	if _, err := w.land(Options{All: true}); err == nil || !strings.Contains(err.Error(), "no remote") {
		t.Fatalf("%v", err)
	}
	w.repo.noRemote, w.repo.notMain = false, true
	if _, err := w.land(Options{All: true}); err == nil || !strings.Contains(err.Error(), "main checkout") {
		t.Fatalf("%v", err)
	}
}

// TestDrainStopsNewWork: after the first interrupt no session starts and nothing more merges.
func TestDrainStopsNewWork(t *testing.T) {
	w := newWorld(t)
	w.pr(30, "feat/demo", "main")
	w.forge.Lock()
	w.forge.ChecksOf[30] = []core.Check{{Name: "test", State: "fail"}}
	w.forge.Unlock()
	w.decide(30, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(30, func(k int, _ core.SessionSpec) act {
		w.ints <- sched.Interrupt{By: "stop"}
		return act{commit: true, report: "REPLY c1 fixed: ok\n"}
	})
	id, err := w.land(Options{PRs: []int{30}})
	if !errors.Is(err, core.ErrInterrupted) {
		t.Fatalf("%v", err)
	}
	if f := w.final(id, 30); f.Verdict != core.VerdictInterrupted || w.launch.starts(30) != 1 {
		t.Fatalf("%+v, %d sessions", f, w.launch.starts(30))
	}
	st, _ := mustRun(t, w, id).State()
	if st.Status != core.RunInterrupted {
		t.Fatalf("%s", st.Status)
	}
}

// TestBudgetDrains: once the cost reaches the budget, the land drains and ends stopped.
func TestBudgetDrains(t *testing.T) {
	w := newWorld(t)
	w.pr(31, "feat/demo", "main")
	w.forge.Lock()
	w.forge.ChecksOf[31] = []core.Check{{Name: "test", State: "fail"}}
	w.forge.Unlock()
	w.decide(31, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(31, func(int, core.SessionSpec) act {
		return act{commit: true, report: "REPLY c1 fixed: ok\n", res: core.SessionResult{Usage: core.Usage{CostUSD: 3}}}
	})
	id, err := w.land(Options{PRs: []int{31}, Budget: 2})
	if !errors.Is(err, core.ErrStopped) {
		t.Fatalf("%v", err)
	}
	if w.launch.starts(31) != 1 {
		t.Fatalf("sessions %d", w.launch.starts(31))
	}
	st, _ := mustRun(t, w, id).State()
	if st.Status != core.RunStopped || !strings.Contains(st.Reason, "budget") {
		t.Fatalf("%s %s", st.Status, st.Reason)
	}
}

// TestRateLimitPausesAndResumes: a session that ends on a rate limit pauses the queue and is resumed once.
func TestRateLimitPausesAndResumes(t *testing.T) {
	w := newWorld(t)
	w.pr(32, "feat/demo", "main")
	w.decide(32, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(32, func(k int, spec core.SessionSpec) act {
		if k == 1 {
			return act{res: core.SessionResult{RateLimited: true, SessionID: "s1"}}
		}
		if spec.ResumeID != "s1" || spec.Prompt != sched.RateLimitNote {
			t.Errorf("resume spec: %+v", spec)
		}
		return act{commit: true, report: "REPLY c1 fixed: ok\n"}
	})
	id, err := w.land(Options{PRs: []int{32}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 32); f.Verdict != core.VerdictMerged || len(w.queue.paused) != 1 {
		t.Fatalf("%+v paused %v", f, w.queue.paused)
	}
}
