package land

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// defaultMain makes the remote's HEAD say the default branch is main, as git symbolic-ref gives it.
func (w *world) defaultMain() {
	w.git.On("git symbolic-ref --quiet --short refs/remotes/origin/HEAD", core.Response{Stdout: "origin/main\n"})
}

// closed adds a pull request that is no longer open: merged into into, or closed without a merge when into is "".
func (w *world) closed(n int, head, base, into string) {
	p := core.PullRequest{Number: n, Title: "Lower", Author: me, Head: head, Base: base, State: core.PRStateClosed}
	if into != "" {
		p.State, p.MergedInto = core.PRStateMerged, into
	}
	w.forge.Add(p, nil, nil, nil)
}

func (w *world) retargetedEvents(id string) []core.LandRetargetedData {
	var out []core.LandRetargetedData
	for _, e := range w.events(id) {
		if e.Type == core.EvLandRetargeted {
			var d core.LandRetargetedData
			_ = e.Decode(&d)
			out = append(out, d)
		}
	}
	return out
}

func (w *world) warnings(id string) []string {
	var out []string
	for _, e := range w.events(id) {
		if e.Type == core.EvWarning {
			var d core.WarningData
			_ = e.Decode(&d)
			out = append(out, d.Text)
		}
	}
	return out
}

// TestEarlierMergeRetargeted: the pull request under #12 was merged into release before this land; #12 is
// re-pointed to release, brought up to date, its CI awaited and merged, with one land.retargeted.
func TestEarlierMergeRetargeted(t *testing.T) {
	w := newWorld(t)
	w.defaultMain()
	w.closed(11, "feat/lower", "release", "release")
	w.pr(12, "feat/upper", "feat/lower")
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{12}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 12); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if want := []forgetest.Retarget{{Number: 12, From: "feat/lower", To: "release"}}; !reflect.DeepEqual(w.forge.Retargets, want) {
		t.Fatalf("retargets %+v, want %+v", w.forge.Retargets, want)
	}
	calls := w.forge.CallLog()
	byHead := index(calls, "ByHead(", -1)
	setBase := index(calls, "SetBase(12, release)", byHead)
	update := index(calls, "UpdateBranch(12)", setBase)
	checks := index(calls, "Checks(12)", update)
	merged := index(calls, "Merge(12,", checks)
	if byHead < 0 || setBase < 0 || update < 0 || checks < 0 || merged < 0 {
		t.Fatalf("calls out of order: %v", calls)
	}
	if !strings.Contains(calls[byHead], "feat/lower") {
		t.Fatalf("asked for %s", calls[byHead])
	}
	if want := []core.LandRetargetedData{{PR: 12, From: "feat/lower", To: "release"}}; !reflect.DeepEqual(w.retargetedEvents(id), want) {
		t.Fatalf("land.retargeted %+v, want %+v", w.retargetedEvents(id), want)
	}
	if len(w.forge.Merged) != 1 || w.forge.Merged[0].Number != 12 {
		t.Fatalf("merged %+v", w.forge.Merged)
	}
	w.noForce()
}

// TestEarlierMergeDryRun: the dry run says the re-point and changes nothing.
func TestEarlierMergeDryRun(t *testing.T) {
	w := newWorld(t)
	w.defaultMain()
	w.closed(11, "feat/lower", "main", "main")
	w.pr(12, "feat/upper", "feat/lower")
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	if _, err := w.land(Options{PRs: []int{12}, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if out := w.out.String(); !strings.Contains(out, "stacked on #11, merged into main before this land: would be re-pointed from feat/lower to main") {
		t.Fatalf("no re-point in:\n%s", out)
	}
	if got := w.calls(changing...); len(got) != 0 {
		t.Fatalf("changes: %v", got)
	}
}

// TestLowerClosedUnmergedSkipped: the pull request under #12 was closed without a merge; #12 is skipped with
// the reason and nothing is changed.
func TestLowerClosedUnmergedSkipped(t *testing.T) {
	w := newWorld(t)
	w.defaultMain()
	w.closed(11, "feat/lower", "main", "")
	w.pr(12, "feat/upper", "feat/lower")
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{12}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 12)
	if f.Verdict != core.VerdictSkipped || !strings.Contains(f.Reason, "#11") || !strings.Contains(f.Reason, "closed without being merged") {
		t.Fatalf("%+v", f)
	}
	if got := w.calls(changing...); len(got) != 0 {
		t.Fatalf("changes: %v", got)
	}
	if len(w.retargetedEvents(id)) != 0 {
		t.Fatal("land.retargeted for a skipped pull request")
	}
}

// TestDefaultBaseNeverRetargeted: a pull request on the default branch is never re-pointed, even when a
// merged pull request once had that branch as its head, and its base is not even asked about.
func TestDefaultBaseNeverRetargeted(t *testing.T) {
	w := newWorld(t)
	w.defaultMain()
	w.closed(9, "main", "release", "release")
	w.pr(12, "feat/upper", "main")
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{12}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 12); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Retargets) != 0 || len(w.calls("ByHead", "SetBase", "UpdateBranch")) != 0 || len(w.retargetedEvents(id)) != 0 {
		t.Fatalf("retargets %+v calls %v", w.forge.Retargets, w.forge.CallLog())
	}
	if ws := w.warnings(id); len(ws) != 0 {
		t.Fatalf("warnings %v", ws)
	}
}

// TestBaseWithoutPullRequestLeftWithWarning: a base branch no pull request has as its head is left alone,
// with a warning, and the pull request is landed on it.
func TestBaseWithoutPullRequestLeftWithWarning(t *testing.T) {
	w := newWorld(t)
	w.defaultMain()
	w.pr(12, "feat/upper", "feat/base")
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{12}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 12); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Retargets) != 0 || len(w.calls("SetBase")) != 0 {
		t.Fatalf("retargets %+v", w.forge.Retargets)
	}
	ws := w.warnings(id)
	if len(ws) != 1 || !strings.Contains(ws[0], "feat/base is not the default branch main") || !strings.Contains(ws[0], "left as it is") {
		t.Fatalf("warnings %v", ws)
	}
}

// TestByHeadFailureWarns: when the forge cannot say, the base is left alone with a warning.
func TestByHeadFailureWarns(t *testing.T) {
	w := newWorld(t)
	w.defaultMain()
	w.pr(12, "feat/upper", "feat/base")
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.forge.Errs["ByHead"] = context.DeadlineExceeded
	id, err := w.land(Options{PRs: []int{12}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 12); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if ws := w.warnings(id); len(ws) != 1 || !strings.Contains(ws[0], "finding the pull request of its base feat/base failed") {
		t.Fatalf("warnings %v", ws)
	}
}

// fakeDefault is a forge that says its default branch.
type fakeDefault struct {
	*forgetest.Fake
	def string
}

func (f fakeDefault) DefaultBranch() (string, error) { return f.def, nil }

// TestDefaultBranchFromForgeThenGit: the forge's answer first, else the remote's HEAD, else unknown.
func TestDefaultBranchFromForgeThenGit(t *testing.T) {
	w := newWorld(t)
	w.defaultMain()
	r := &runner{d: Deps{Forge: fakeDefault{w.forge, "trunk"}, Runner: w.git}, ctx: context.Background(), root: w.repo.root, remote: "origin"}
	if b := r.defaultBranch(); b != "trunk" {
		t.Fatalf("from the forge: %q", b)
	}
	r = &runner{d: Deps{Forge: w.forge, Runner: w.git}, ctx: context.Background(), root: w.repo.root, remote: "origin"}
	if b := r.defaultBranch(); b != "main" {
		t.Fatalf("from git: %q", b)
	}
	r = &runner{d: Deps{Forge: w.forge, Runner: &core.FakeRunner{}}, ctx: context.Background(), root: w.repo.root, remote: "origin"}
	if b := r.defaultBranch(); b != "" {
		t.Fatalf("unknown: %q", b)
	}
}

// mainGuard counts the git commands running in the main checkout at once, each held a moment.
type mainGuard struct {
	now, max, total atomic.Int32
}

func (g *mainGuard) enter() func() {
	n := g.now.Add(1)
	g.total.Add(1)
	for {
		m := g.max.Load()
		if n <= m || g.max.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(time.Millisecond)
	return func() { g.now.Add(-1) }
}

// guarded runs every git command in root through the guard.
type guarded struct {
	core.Runner
	root string
	g    *mainGuard
}

func (r guarded) Run(ctx context.Context, dir, name string, args ...string) (string, string, int, error) {
	if dir == r.root {
		defer r.g.enter()()
	}
	return r.Runner.Run(ctx, dir, name, args...)
}

// TestMainCheckoutOneCommandAtATime: five pull requests fixed at once, each with its worktree, push and
// removal: never two git commands in the main checkout at the same time.
func TestMainCheckoutOneCommandAtATime(t *testing.T) {
	w := newWorld(t)
	w.defaultMain()
	g := &mainGuard{}
	w.wrap = func(r core.Runner) core.Runner { return guarded{r, w.repo.root, g} }
	w.repo.main = g.enter
	var prs []int
	for n := 21; n <= 25; n++ {
		w.pr(n, "feat/demo-"+string(rune('a'+n-21)), "main")
		w.decide(n, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
			Fix: []core.Comment{comment("c1", "t1", me)}})
		w.script(n, func(int, core.SessionSpec) act { return act{commit: true, report: "REPLY c1 fixed: done\n"} })
		prs = append(prs, n)
	}
	w.cfg.Run.Max = 5
	id, err := w.land(Options{PRs: prs})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range prs {
		if f := w.final(id, n); f.Verdict != core.VerdictMerged {
			t.Fatalf("#%d: %+v", n, f)
		}
	}
	if len(w.pushed()) != 5 || len(w.repo.removed) != 5 {
		t.Fatalf("pushes %v removed %v", w.pushed(), w.repo.removed)
	}
	if g.max.Load() != 1 || g.total.Load() < 5*5 {
		t.Fatalf("at most %d git command(s) at once in the main checkout, %d in all; want 1 at once", g.max.Load(), g.total.Load())
	}
	w.noForce()
}
