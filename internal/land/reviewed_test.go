package land

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// realDecide makes the land decide with the real rule, so the say-so goes all the way through. Call it after
// newWorld, which puts in a fake rule.
func realDecide(t *testing.T) {
	t.Helper()
	old := decide
	decide = landrule.Decide
	t.Cleanup(func() { decide = old })
}

// botComment is an open comment of a review bot, newer than the last push.
func botComment(id, thread string) core.Comment {
	return core.Comment{ID: id, ThreadID: thread, Author: "review-bot", Bot: true, Path: "main.go", Line: 3,
		Body: "this can be nil: " + id, At: time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)}
}

// unanswered adds pull request n with no answer on GitHub, two bot comments and a failing check.
func (w *world) unanswered(n int) {
	w.t.Helper()
	p := core.PullRequest{Number: n, Title: "Change", Author: me, Head: "feat/demo", Base: "main", HeadSHA: "head000",
		Mergeable: core.MergeableYes}
	w.forge.Add(p, nil, []core.Comment{botComment("b1", "t1"), botComment("b2", "t2")},
		[]core.Check{{Name: "test", State: "fail", RunID: "9"}})
	w.forge.Logs["9"] = "FAIL: TestThing\n"
}

// noForce fails when any recorded call forced a push or used administrator rights.
func (w *world) noForce() {
	w.t.Helper()
	for _, l := range append(w.git.Lines(), w.forge.CallLog()...) {
		for _, bad := range []string{"--force", "force", "--admin", "admin"} {
			if strings.Contains(strings.ToLower(l), bad) {
				w.t.Errorf("call %q contains %q", l, bad)
			}
		}
	}
}

// TestReviewedFixesBotCommentsAndMerges: with --reviewed, an unanswered pull request with two bot comments and
// a failing check is fixed in one session, the bot comments replied to and their threads resolved, CI awaited,
// and it is merged.
func TestReviewedFixesBotCommentsAndMerges(t *testing.T) {
	w := newWorld(t)
	realDecide(t)
	w.unanswered(7)
	w.script(7, func(k int, spec core.SessionSpec) act {
		w.forge.Lock()
		w.forge.ChecksOf[7] = []core.Check{{Name: "test", State: "pass"}}
		w.forge.Unlock()
		return act{commit: true, report: "REPLY b1 fixed: checked for nil\nREPLY b2 fixed: and here\nSTATUS: done\n"}
	})
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 7); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(7) != 1 || !reflect.DeepEqual(w.pushed(), []string{"feat/demo"}) {
		t.Fatalf("sessions %d pushes %v", w.launch.starts(7), w.pushed())
	}
	if len(w.briefs) != 1 {
		t.Fatalf("briefs %d", len(w.briefs))
	}
	dec := w.briefs[0].Decision
	if dec.Answer != landrule.AnswerReviewed || len(dec.Fix) != 2 || len(dec.Suggest) != 0 || len(dec.Failing) != 1 {
		t.Fatalf("the fix session's decision: %+v", dec)
	}
	if len(w.forge.Replies) != 2 || w.forge.Replies[0].Comment.ID != "b1" || w.forge.Replies[1].Comment.ID != "b2" {
		t.Fatalf("replies: %+v", w.forge.Replies)
	}
	if !reflect.DeepEqual(w.forge.Resolved, []string{"t1", "t2"}) {
		t.Fatalf("resolved: %v", w.forge.Resolved)
	}
	if !reflect.DeepEqual(w.forge.Merged, []forgetest.Merge{{Number: 7, Method: "squash", DeleteBranch: true}}) {
		t.Fatalf("merged: %+v", w.forge.Merged)
	}
	var read core.LandReadData
	for _, e := range w.events(id) {
		if e.Type == core.EvLandRead {
			_ = e.Decode(&read)
		}
	}
	if read.Answer != landrule.AnswerReviewed || read.Action != string(landrule.FixMerge) || read.Comments != 2 {
		t.Fatalf("land.read: %+v", read)
	}
	types := w.types(id, 7)
	for _, typ := range []string{core.EvLandPushed, core.EvLandReplied, core.EvLandCI, core.EvLandMerged} {
		if !has(types, typ) {
			t.Errorf("no %s in %v", typ, types)
		}
	}
	if out := w.out.String(); !strings.Contains(out, "#7: answer: reviewed (say-so)") {
		t.Errorf("the output does not say where the answer came from:\n%s", out)
	}
	opts := mustRun(t, w, id)
	if st, _ := opts.State(); st.Pkg("pr-7").Status != core.PkgMerged {
		t.Fatalf("state %+v", st.Pkg("pr-7"))
	}
	w.noForce()
}

// TestWithoutReviewedUnansweredIsUntouched: the same pull request without --reviewed is not reviewed.
func TestWithoutReviewedUnansweredIsUntouched(t *testing.T) {
	w := newWorld(t)
	realDecide(t)
	w.unanswered(7)
	id, err := w.land(Options{PRs: []int{7}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 7); f.Verdict != core.VerdictSkipped || f.Reason != "not reviewed" {
		t.Fatalf("%+v", f)
	}
	if got := w.calls(changing...); len(got) != 0 || w.launch.starts(7) != 0 {
		t.Fatalf("changes %v sessions %d", got, w.launch.starts(7))
	}
}

// TestReviewedDryRun: the dry run says the answer is the say-so and what it would do, and changes nothing.
func TestReviewedDryRun(t *testing.T) {
	w := newWorld(t)
	realDecide(t)
	w.unanswered(7)
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true, DryRun: true})
	if err != nil || id != "" {
		t.Fatalf("%q %v", id, err)
	}
	if got := w.calls(changing...); len(got) != 0 {
		t.Fatalf("changes: %v", got)
	}
	out := w.out.String()
	for _, s := range []string{"answer: reviewed (say-so)", "2 comment(s) to deal with", "failing: test",
		"would: fix in a session, push, reply, resolve the fixed threads, wait for CI, merge (squash, delete feat/demo)"} {
		if !strings.Contains(out, s) {
			t.Errorf("no %q in:\n%s", s, out)
		}
	}
}

// TestReviewedDisagreementWaits: a fix session that disagrees with a bot comment leaves the pull request
// waiting; no bot is asked for a review and nothing is merged.
func TestReviewedDisagreementWaits(t *testing.T) {
	w := newWorld(t)
	realDecide(t)
	w.unanswered(7)
	w.script(7, func(int, core.SessionSpec) act {
		w.forge.Lock()
		w.forge.ChecksOf[7] = []core.Check{{Name: "test", State: "pass"}}
		w.forge.Unlock()
		return act{commit: true, report: "REPLY b1 fixed: done\nREPLY b2 disagree: it is never nil there\n"}
	})
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 7)
	if f.Verdict != core.VerdictWaiting || f.Stage != core.StageReview || !strings.Contains(f.Reason, "disagreed with 1 comment") {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Merged) != 0 || len(w.forge.Resolved) != 0 || len(w.calls("RequestReview")) != 0 {
		t.Fatalf("merged %v resolved %v calls %v", w.forge.Merged, w.forge.Resolved, w.forge.CallLog())
	}
	if len(w.forge.Replies) != 2 {
		t.Fatalf("replies %+v", w.forge.Replies)
	}
}

// index returns the place of the first call that starts with prefix, or -1.
func index(calls []string, prefix string, after int) int {
	for i := after + 1; i < len(calls); i++ {
		if strings.HasPrefix(calls[i], prefix) {
			return i
		}
	}
	return -1
}

// TestStackRetargetedThenMerged: the lower pull request is merged, the upper is re-pointed to the lower's
// base, brought up to date, its CI awaited again and merged, with one land.retargeted.
func TestStackRetargetedThenMerged(t *testing.T) {
	w := newWorld(t)
	w.pr(11, "feat/lower", "main")
	w.pr(12, "feat/upper", "feat/lower")
	for _, n := range []int{11, 12} {
		w.decide(n, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	}
	id, err := w.land(Options{PRs: []int{11, 12}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 12); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if want := []forgetest.Retarget{{Number: 12, From: "feat/lower", To: "main"}}; !reflect.DeepEqual(w.forge.Retargets, want) {
		t.Fatalf("retargets %+v, want %+v", w.forge.Retargets, want)
	}
	calls := w.forge.CallLog()
	merged11 := index(calls, "Merge(11,", -1)
	setBase := index(calls, "SetBase(12, main)", -1)
	update := index(calls, "UpdateBranch(12)", setBase)
	checks := index(calls, "Checks(12)", update)
	merged12 := index(calls, "Merge(12,", checks)
	if merged11 < 0 || setBase < merged11 || update < 0 || checks < 0 || merged12 < 0 {
		t.Fatalf("calls out of order: %v", calls)
	}
	var re []core.LandRetargetedData
	for _, e := range w.events(id) {
		if e.Type == core.EvLandRetargeted {
			var d core.LandRetargetedData
			_ = e.Decode(&d)
			re = append(re, d)
			if e.Pkg != core.LandPkg(12) {
				t.Errorf("land.retargeted on %q", e.Pkg)
			}
		}
	}
	if want := []core.LandRetargetedData{{PR: 12, From: "feat/lower", To: "main"}}; !reflect.DeepEqual(re, want) {
		t.Fatalf("land.retargeted %+v, want %+v", re, want)
	}
	ci := 0
	for _, typ := range w.types(id, 12) {
		if typ == core.EvLandCI {
			ci++
		}
	}
	if ci != 1 {
		t.Fatalf("land.ci of #12: %d", ci)
	}
	w.noForce()
}

// TestStackDryRunSaysRetarget: the dry run says the upper one would be re-pointed.
func TestStackDryRunSaysRetarget(t *testing.T) {
	w := newWorld(t)
	w.pr(11, "feat/lower", "main")
	w.pr(12, "feat/upper", "feat/lower")
	for _, n := range []int{11, 12} {
		w.decide(n, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	}
	if _, err := w.land(Options{PRs: []int{11, 12}, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if out := w.out.String(); !strings.Contains(out, "re-pointed from feat/lower to main") {
		t.Fatalf("no re-point in:\n%s", out)
	}
	if len(w.forge.Retargets) != 0 {
		t.Fatalf("dry run re-pointed: %+v", w.forge.Retargets)
	}
}

// TestStackLowerNotMergedUpperWaits: when the lower one is not merged, the upper one is not re-pointed nor
// merged, and says why.
func TestStackLowerNotMergedUpperWaits(t *testing.T) {
	w := newWorld(t)
	w.pr(11, "feat/lower", "main")
	w.pr(12, "feat/upper", "feat/lower")
	w.decide(11, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.forge.Errs["Merge 11"] = errors.New("the base branch policy prohibits the merge")
	id, err := w.land(Options{PRs: []int{11, 12}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 12)
	if f.Verdict == core.VerdictMerged || !strings.Contains(f.Reason, "#11") || !strings.Contains(f.Reason, "waits for it to be merged") {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Retargets) != 0 || len(w.calls("SetBase", "UpdateBranch")) != 0 || len(w.forge.Merged) != 0 {
		t.Fatalf("retargets %v calls %v merged %v", w.forge.Retargets, w.forge.CallLog(), w.forge.Merged)
	}
}

// TestStackRetargetFailsLeavesUnmerged: a re-point GitHub refuses leaves the upper one unmerged with the reason.
func TestStackRetargetFailsLeavesUnmerged(t *testing.T) {
	w := newWorld(t)
	w.pr(11, "feat/lower", "main")
	w.pr(12, "feat/upper", "feat/lower")
	for _, n := range []int{11, 12} {
		w.decide(n, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	}
	w.forge.Errs["SetBase 12"] = errors.New("GraphQL: Proposed base branch was not found")
	id, err := w.land(Options{PRs: []int{11, 12}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 12)
	if f.Verdict != core.VerdictLeft || !strings.Contains(f.Reason, "re-pointing this pull request from feat/lower to main failed") ||
		!strings.Contains(f.Reason, "base branch was not found") {
		t.Fatalf("%+v", f)
	}
	if !reflect.DeepEqual(w.forge.Merged, []forgetest.Merge{{Number: 11, Method: "merge"}}) {
		t.Fatalf("merged %+v", w.forge.Merged)
	}
	for _, e := range w.events(id) {
		if e.Type == core.EvLandRetargeted {
			t.Fatal("land.retargeted for a re-point that failed")
		}
	}
}
