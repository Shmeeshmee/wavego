package land

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// copilotForge is the fake forge with Copilot's review arriving on read `after` of the requested reviewers
// (0: never), and onRead called on every such read.
type copilotForge struct {
	core.Forge
	f      *forgetest.Fake
	after  int
	review core.Review
	adds   []core.Comment
	onRead func(n int)

	mu    sync.Mutex
	reads int
}

func (c *copilotForge) RequestedReviewers(number int) ([]string, error) {
	c.mu.Lock()
	c.reads++
	n := c.reads
	c.mu.Unlock()
	if c.onRead != nil {
		c.onRead(n)
	}
	if c.after > 0 && n == c.after {
		c.f.Lock()
		c.f.ReviewsOf[number] = append(c.f.ReviewsOf[number], c.review)
		c.f.CommentsOf[number] = append(c.f.CommentsOf[number], c.adds...)
		c.f.RequestedOf[number] = nil
		c.f.Unlock()
	}
	return c.Forge.RequestedReviewers(number)
}

func (c *copilotForge) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

// copilotWorld is a world with pull request 7 open with passing checks and Copilot requested (unless not
// requested), decided with the real rule; cf is the forge the land sees.
func copilotWorld(t *testing.T, requested bool) (*world, *copilotForge) {
	t.Helper()
	w := newWorld(t)
	realDecide(t)
	p := core.PullRequest{Number: 7, Title: "Change", Author: me, Head: "feat/demo", Base: "main", HeadSHA: "head000",
		Mergeable: core.MergeableYes, URL: "https://example.test/pr/7"}
	w.forge.Add(p, nil, nil, []core.Check{{Name: "test", State: "pass"}})
	w.forge.RequestedOf = map[int][]string{}
	if requested {
		w.forge.RequestedOf[7] = []string{"octo-reviewer", "Copilot"}
	}
	cf := &copilotForge{f: w.forge}
	w.forgeWrap = func(f core.Forge) core.Forge { cf.Forge = f; return cf }
	old := askCopilotBlocked
	t.Cleanup(func() { askCopilotBlocked = old })
	askCopilotBlocked = func(*pr) (bool, string) { return false, "" }
	return w, cf
}

// copilotEvents returns the land.copilot events of the run.
func copilotEvents(w *world, id string) []core.LandCopilotData {
	var out []core.LandCopilotData
	for _, e := range w.events(id) {
		if e.Type == core.EvLandCopilot {
			var d core.LandCopilotData
			_ = e.Decode(&d)
			out = append(out, d)
		}
	}
	return out
}

// copilotComment is an open comment by Copilot, newer than the last push.
func copilotComment(id, thread string) core.Comment {
	return core.Comment{ID: id, ThreadID: thread, Author: "copilot-pull-request-reviewer[bot]", Bot: true, Path: "main.go",
		Line: 3, Body: "consider a nil check: " + id, At: time.Date(2026, 12, 5, 10, 2, 0, 0, time.UTC)}
}

// TestCopilotNotRequestedDoesNotWait: no Copilot request, no wait and no land.copilot event.
func TestCopilotNotRequestedDoesNotWait(t *testing.T) {
	w, cf := copilotWorld(t, false)
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 7)
	if f.Verdict != core.VerdictMerged || strings.Contains(f.Reason, "Copilot") {
		t.Fatalf("%+v", f)
	}
	if ev := copilotEvents(w, id); len(ev) != 0 {
		t.Fatalf("land.copilot: %+v", ev)
	}
	if cf.count() != 1 {
		t.Fatalf("requested reviewers read %d times, want once", cf.count())
	}
	if strings.Contains(w.out.String(), "waiting for Copilot") {
		t.Fatalf("it waited:\n%s", w.out.String())
	}
}

// TestCopilotReviewOnThirdReadFixedInOneSession: Copilot's review comes on the third read; the pull request
// is read and decided again, and both of Copilot's comments are fixed in one session before the merge.
func TestCopilotReviewOnThirdReadFixedInOneSession(t *testing.T) {
	w, cf := copilotWorld(t, true)
	cf.after = 3
	cf.review = core.Review{Author: "copilot-pull-request-reviewer[bot]", Bot: true, State: core.ReviewCommented,
		Body: "Copilot reviewed 1 file", At: time.Date(2026, 12, 5, 10, 2, 0, 0, time.UTC)}
	cf.adds = []core.Comment{copilotComment("c1", "t1"), copilotComment("c2", "t2")}
	w.script(7, func(k int, spec core.SessionSpec) act {
		return act{commit: true, report: "REPLY c1 fixed: checked\nREPLY c2 fixed: and here\nSTATUS: done\n"}
	})
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 7); f.Verdict != core.VerdictMerged || strings.Contains(f.Reason, "Copilot") {
		t.Fatalf("%+v; output:\n%s", f, w.out.String())
	}
	if cf.count() != 3 {
		t.Fatalf("requested reviewers read %d times, want 3", cf.count())
	}
	if w.launch.starts(7) != 1 || len(w.briefs) != 1 {
		t.Fatalf("sessions %d briefs %d, want one", w.launch.starts(7), len(w.briefs))
	}
	if dec := w.briefs[0].Decision; len(dec.Fix) != 2 || dec.Action != landrule.FixMerge {
		t.Fatalf("the session's decision: %+v", dec)
	}
	if len(w.forge.Replies) != 2 {
		t.Fatalf("replies %+v", w.forge.Replies)
	}
	ev := copilotEvents(w, id)
	if len(ev) != 1 || ev[0].Outcome != copilotReviewed || ev[0].Waited != "2m0s" || ev[0].Number != 7 {
		t.Fatalf("land.copilot: %+v", ev)
	}
	// The second land.read carries the decision taken after the review.
	var reads []core.LandReadData
	for _, e := range w.events(id) {
		if e.Type == core.EvLandRead {
			var d core.LandReadData
			_ = e.Decode(&d)
			reads = append(reads, d)
		}
	}
	if len(reads) != 2 || reads[1].Comments != 2 || reads[1].Action != string(landrule.FixMerge) {
		t.Fatalf("land.read: %+v", reads)
	}
	out := w.out.String()
	if !strings.Contains(out, "#7: waiting for Copilot's review, at most 15m") ||
		!strings.Contains(out, "#7: Copilot reviewed after 2m; read and decided again") {
		t.Fatalf("output:\n%s", out)
	}
}

// TestCopilotCeiling: Copilot never reviews; at land.copilot_wait the land goes on, and the reason says so.
func TestCopilotCeiling(t *testing.T) {
	w, cf := copilotWorld(t, true)
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 7)
	if f.Verdict != core.VerdictMerged || !strings.HasSuffix(f.Reason, "; Copilot had not reviewed after 15m; landed on CI alone") {
		t.Fatalf("%+v", f)
	}
	ev := copilotEvents(w, id)
	if len(ev) != 1 || ev[0].Outcome != copilotTimeout || ev[0].Waited != "15m0s" {
		t.Fatalf("land.copilot: %+v", ev)
	}
	// The first read, then one a minute up to the ceiling.
	if cf.count() != 16 {
		t.Fatalf("requested reviewers read %d times, want 16", cf.count())
	}
	if w.launch.starts(7) != 0 {
		t.Fatalf("sessions %d", w.launch.starts(7))
	}
}

// TestCopilotNoLongerRequested: Copilot taken off the request without a review ends the wait as not_requested.
func TestCopilotNoLongerRequested(t *testing.T) {
	w, cf := copilotWorld(t, true)
	cf.onRead = func(n int) {
		if n == 2 {
			w.forge.Lock()
			w.forge.RequestedOf[7] = []string{"octo-reviewer"}
			w.forge.Unlock()
		}
	}
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 7); f.Verdict != core.VerdictMerged || strings.Contains(f.Reason, "Copilot") {
		t.Fatalf("%+v", f)
	}
	if ev := copilotEvents(w, id); len(ev) != 1 || ev[0].Outcome != copilotNotRequested || ev[0].Waited != "1m0s" {
		t.Fatalf("land.copilot: %+v", ev)
	}
}

// TestCopilotWaitZero: land.copilot_wait = 0 does not wait, nor read the requested reviewers.
func TestCopilotWaitZero(t *testing.T) {
	w, cf := copilotWorld(t, true)
	w.cfg.Land.CopilotWait = 0
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 7); f.Verdict != core.VerdictMerged || strings.Contains(f.Reason, "Copilot") {
		t.Fatalf("%+v", f)
	}
	if cf.count() != 0 || len(copilotEvents(w, id)) != 0 {
		t.Fatalf("reads %d events %+v", cf.count(), copilotEvents(w, id))
	}
}

// TestCopilotBlockedNotWaitedFor: Copilot blocked by billing is not waited for; the reason says so.
func TestCopilotBlockedNotWaitedFor(t *testing.T) {
	w, cf := copilotWorld(t, true)
	asked := 0
	askCopilotBlocked = func(*pr) (bool, string) { asked++; return true, "spending limit" }
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 7)
	if f.Verdict != core.VerdictMerged || !strings.HasSuffix(f.Reason, "; Copilot is blocked by billing; not waited for") {
		t.Fatalf("%+v", f)
	}
	if ev := copilotEvents(w, id); len(ev) != 1 || ev[0].Outcome != copilotBlockedOut || ev[0].Waited != "0s" {
		t.Fatalf("land.copilot: %+v", ev)
	}
	if asked != 1 || cf.count() != 1 {
		t.Fatalf("asked %d, reads %d", asked, cf.count())
	}
}

// TestCopilotDrainEndsWait: a drain during the wait ends it; the pull request is interrupted, not merged.
func TestCopilotDrainEndsWait(t *testing.T) {
	w, cf := copilotWorld(t, true)
	cf.onRead = func(n int) {
		if n == 1 {
			w.ints <- sched.Interrupt{By: "drain"}
		}
	}
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err == nil {
		t.Fatal("a drained land ended without an error")
	}
	if f := w.final(id, 7); f.Verdict != core.VerdictInterrupted {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Merged) != 0 || w.launch.starts(7) != 0 {
		t.Fatalf("merged %+v sessions %d", w.forge.Merged, w.launch.starts(7))
	}
	if cf.count() > 2 {
		t.Fatalf("the wait went on after the drain: %d reads", cf.count())
	}
}

// copilotRunner is a runner of the world for the dry run's line, without a land run.
func copilotRunner(w *world) *runner {
	return &runner{d: w.deps(), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// TestCopilotDryRunLine: the dry run says it would wait, at most land.copilot_wait; nothing when Copilot is
// not requested, has reviewed, is blocked, the wait is 0, or the pull request is skipped.
func TestCopilotDryRunLine(t *testing.T) {
	w, _ := copilotWorld(t, true)
	merge := landrule.Decision{Action: landrule.Merge}
	r := copilotRunner(w)
	p := w.forge.PRs[7]
	if got := r.dryCopilot(p, merge); got != "would wait for Copilot's review, at most 15m" {
		t.Fatalf("line %q", got)
	}
	if got := r.dryCopilot(p, landrule.Decision{Action: landrule.Skip}); got != "" {
		t.Fatalf("skipped: %q", got)
	}
	askCopilotBlocked = func(*pr) (bool, string) { return true, "quota" }
	if got := r.dryCopilot(p, merge); got != "Copilot is blocked by billing; would not wait for its review" {
		t.Fatalf("blocked: %q", got)
	}
	askCopilotBlocked = func(*pr) (bool, string) { return false, "" }
	w.cfg.Land.CopilotWait = 0
	if got := copilotRunner(w).dryCopilot(p, merge); got != "" {
		t.Fatalf("wait 0: %q", got)
	}
	w.cfg.Land.CopilotWait = 15 * time.Minute
	w.forge.ReviewsOf[7] = []core.Review{{Author: "copilot-pull-request-reviewer[bot]", Bot: true, State: core.ReviewCommented}}
	if got := copilotRunner(w).dryCopilot(p, merge); got != "" {
		t.Fatalf("reviewed: %q", got)
	}
	w.forge.ReviewsOf[7] = nil
	w.forge.RequestedOf[7] = []string{"octo-reviewer"}
	if got := copilotRunner(w).dryCopilot(p, merge); got != "" {
		t.Fatalf("not requested: %q", got)
	}
}

// TestIsCopilot: both of Copilot's logins count, case ignored; another bot does not.
func TestIsCopilot(t *testing.T) {
	for _, l := range []string{"Copilot", "copilot-pull-request-reviewer[bot]", "copilot-pull-request-reviewer"} {
		if !isCopilot(l) {
			t.Errorf("%s is not Copilot", l)
		}
	}
	if isCopilot("review-bot") || isCopilot("octo-copilot") {
		t.Error("another login counts as Copilot")
	}
}

// TestCopilotReadAgainFailsKeepsDecision: when the pull request cannot be read again after Copilot's review,
// the first decision stands.
func TestCopilotReadAgainFailsKeepsDecision(t *testing.T) {
	w, cf := copilotWorld(t, true)
	cf.after = 2
	cf.review = core.Review{Author: "Copilot", Bot: true, State: core.ReviewCommented, At: time.Date(2026, 12, 5, 10, 1, 0, 0, time.UTC)}
	cf.onRead = func(n int) {
		if n == 2 {
			w.forge.Lock()
			w.forge.Errs["Comments"] = errFake
			w.forge.Unlock()
		}
	}
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 7); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if ev := copilotEvents(w, id); len(ev) != 1 || ev[0].Outcome != copilotReviewed {
		t.Fatalf("land.copilot: %+v", ev)
	}
}

var errFake = errors.New("fake: the forge did not answer")

// TestPollOf: a positive duration replaces the default; anything else keeps it.
func TestPollOf(t *testing.T) {
	for in, want := range map[string]time.Duration{"": time.Minute, "2s": 2 * time.Second, "0s": time.Minute,
		"-1s": time.Minute, "soon": time.Minute} {
		if got := pollOf(in, time.Minute); got != want {
			t.Errorf("pollOf(%q) = %s, want %s", in, got, want)
		}
	}
}
