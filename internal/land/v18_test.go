package land

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// stepForge is the fake forge with answers that change as the land goes: a hook after each merge, checks
// and merges that answer by the call.
type stepForge struct {
	*forgetest.Fake
	mu       sync.Mutex
	afterOK  func(n int)                             // after a merge succeeded
	checksOf func(n int) ([]core.Check, bool)        // ok false: the fake's own answer
	mergeErr func(n, k int) error                    // k counts the merges of n from 1
	getOf    func(n, k int) (core.PullRequest, bool) // k counts the reads of n from 1
	merges   map[int]int
	gets     map[int]int
}

func (f *stepForge) Merge(n int, method string, del bool) error {
	f.mu.Lock()
	if f.merges == nil {
		f.merges = map[int]int{}
	}
	f.merges[n]++
	k := f.merges[n]
	f.mu.Unlock()
	if f.mergeErr != nil {
		if err := f.mergeErr(n, k); err != nil {
			f.Fake.Lock()
			f.Fake.Calls = append(f.Fake.Calls, forgetest.Call{Method: "Merge", Args: []any{n, method, del}})
			f.Fake.Unlock()
			return err
		}
	}
	if err := f.Fake.Merge(n, method, del); err != nil {
		return err
	}
	if f.afterOK != nil {
		f.afterOK(n)
	}
	return nil
}

func (f *stepForge) Checks(n int) ([]core.Check, error) {
	if f.checksOf != nil {
		if cs, ok := f.checksOf(n); ok {
			return cs, nil
		}
	}
	return f.Fake.Checks(n)
}

func (f *stepForge) Get(n int) (core.PullRequest, error) {
	f.mu.Lock()
	if f.gets == nil {
		f.gets = map[int]int{}
	}
	f.gets[n]++
	k := f.gets[n]
	f.mu.Unlock()
	if f.getOf != nil {
		if p, ok := f.getOf(n, k); ok {
			return p, nil
		}
	}
	return f.Fake.Get(n)
}

func (w *world) step() *stepForge {
	sf := &stepForge{Fake: w.forge}
	w.forgeWrap = func(core.Forge) core.Forge { return sf }
	return sf
}

// lines returns the git command lines that start with prefix.
func (w *world) lines(prefix string) []string {
	var out []string
	for _, l := range w.git.Lines() {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return out
}

func fixOne(w *world, n int) {
	w.decide(n, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Fix: []core.Comment{comment("c1", "t1", me)}})
	w.script(n, func(int, core.SessionSpec) act { return act{commit: true, report: "REPLY c1 fixed: done\n"} })
}

// TestDetachedWorktreePushByName: the worktree is added detached, no local branch is created or moved while
// the branch is checked out in the main folder, the push names the branch without force, and the report
// says the main folder's copy is behind.
func TestDetachedWorktreePushByName(t *testing.T) {
	w := newWorld(t)
	w.repo.branch = "feat/demo"
	w.pr(4, "feat/demo", "main")
	fixOne(w, 4)
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if got := w.lines("git worktree add"); !reflect.DeepEqual(got, []string{"git worktree add --detach " + w.wt(4) + " origin/feat/demo"}) {
		t.Fatalf("worktree add: %v", got)
	}
	for _, c := range w.git.Calls() {
		line := c.Line()
		for _, bad := range []string{" -b ", " branch", "checkout -b", "switch", "--ff-only", "update-ref", "reset"} {
			if strings.Contains(line, bad) {
				t.Errorf("a local branch was made or moved: %q", line)
			}
		}
		if c.Args[0] == "push" && c.Dir != w.wt(4) {
			t.Errorf("the push ran in %s, not the worktree", c.Dir)
		}
	}
	if got := w.lines("git push"); !reflect.DeepEqual(got, []string{"git push origin HEAD:refs/heads/feat/demo"}) {
		t.Fatalf("push: %v", got)
	}
	n := 0
	for _, text := range w.warnings(id) {
		if strings.Contains(text, "has feat/demo checked out") && strings.Contains(text, "git pull --ff-only") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d line(s) about the main folder's branch; want 1: %v", n, w.warnings(id))
	}
}

// TestMainFolderLineOnlyWhenCheckedOut: with another branch in the main folder, no line about it.
func TestMainFolderLineOnlyWhenCheckedOut(t *testing.T) {
	w := newWorld(t)
	w.pr(4, "feat/demo", "main")
	fixOne(w, 4)
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range w.warnings(id) {
		if strings.Contains(text, "git pull --ff-only") {
			t.Fatalf("a line about the main folder: %q", text)
		}
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
}

// TestRefusedPushLeavesWithReason: a push the remote refuses because the branch moved leaves the pull request.
func TestRefusedPushLeavesWithReason(t *testing.T) {
	w := newWorld(t)
	w.pr(4, "feat/demo", "main")
	fixOne(w, 4)
	w.git.On("git push", core.Response{Exit: 1, Stderr: " ! [rejected]        HEAD -> feat/demo (fetch first)"})
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 4)
	if f.Verdict != core.VerdictLeft || f.Stage != core.StagePush || !strings.Contains(f.Reason, "refused") ||
		!strings.Contains(f.Reason, "never forces") {
		t.Fatalf("%+v", f)
	}
	if len(w.forge.Merged) != 0 || len(w.forge.Replies) != 0 {
		t.Fatalf("merged %v replies %v", w.forge.Merged, w.forge.Replies)
	}
}

// earlierWorktree makes the folder of an earlier land's worktree of pull request n.
func earlierWorktree(t *testing.T, w *world, n int) {
	t.Helper()
	if err := os.MkdirAll(w.wt(n), 0o755); err != nil {
		t.Fatal(err)
	}
	w.repo.worktrees[w.wt(n)] = true
}

// TestCleanEarlierWorktreeReused: a clean worktree with nothing the remote lacks is reused, detached at the head.
func TestCleanEarlierWorktreeReused(t *testing.T) {
	w := newWorld(t)
	w.pr(4, "feat/demo", "main")
	fixOne(w, 4)
	earlierWorktree(t, w, 4)
	w.git.On("git rev-list --count", core.Response{Stdout: "0\n"})
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 4); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if got := w.lines("git worktree add"); len(got) != 0 {
		t.Fatalf("a new worktree: %v", got)
	}
	if !has(w.git.Lines(), "git checkout --quiet --detach origin/feat/demo") {
		t.Fatalf("not brought to the head: %v", w.git.Lines())
	}
}

// TestEarlierWorktreeWithUnpushedCommitsLeft: a worktree with commits the remote lacks is left alone.
func TestEarlierWorktreeWithUnpushedCommitsLeft(t *testing.T) {
	w := newWorld(t)
	w.pr(4, "feat/demo", "main")
	fixOne(w, 4)
	earlierWorktree(t, w, 4)
	w.git.On("git rev-list --count", core.Response{Stdout: "2\n"})
	id, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 4)
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageWorktree || !strings.Contains(f.Reason, "2 commit(s) the remote does not have") {
		t.Fatalf("%+v", f)
	}
	if len(w.lines("git checkout")) != 0 || len(w.repo.removed) != 0 || w.launch.starts(4) != 0 {
		t.Fatalf("touched: %v removed %v", w.git.Lines(), w.repo.removed)
	}
}

// TestSiblingMergeTurnsSecondConflicting: two pull requests of one base; the first merges, the second turns
// conflicting, gets a conflict round with one session and merges; the say-so is not asked again.
func TestSiblingMergeTurnsSecondConflicting(t *testing.T) {
	w := newWorld(t)
	sf := w.step()
	w.pr(1, "feat/demo", "main")
	w.pr(2, "feat/other", "main")
	w.decide(1, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.decide(2, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerReviewed})
	sf.checksOf = func(n int) ([]core.Check, bool) {
		if n != 2 {
			return nil, false
		}
		w.forge.Lock()
		merged := len(w.forge.Merged) > 0
		w.forge.Unlock()
		if !merged {
			return []core.Check{{Name: "test", State: core.CheckPending}}, true
		}
		return nil, false
	}
	sf.afterOK = func(n int) {
		if n == 1 {
			w.mergeable(2, core.MergeableConflict)
		}
	}
	w.script(2, func(int, core.SessionSpec) act { w.mergeable(2, core.MergeableYes); return act{commit: true} })
	id, err := w.land(Options{PRs: []int{1, 2}})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2} {
		if f := w.final(id, n); f.Verdict != core.VerdictMerged {
			t.Fatalf("#%d: %+v", n, f)
		}
	}
	if w.launch.starts(1) != 0 || w.launch.starts(2) != 1 {
		t.Fatalf("sessions %d %d; want 0 1", w.launch.starts(1), w.launch.starts(2))
	}
	if len(w.forge.Merged) != 2 || w.forge.Merged[0].Number != 1 || w.forge.Merged[1].Number != 2 {
		t.Fatalf("merged %+v", w.forge.Merged)
	}
	if got := w.calls("RequestReview"); len(got) != 0 {
		t.Fatalf("sent back for review: %v", got)
	}
	if !has(w.git.Lines(), "git fetch origin +refs/heads/main:refs/remotes/origin/main") {
		t.Fatalf("the base was not fetched: %v", w.git.Lines())
	}
	if !strings.Contains(w.briefs[0].Decision.Reason, "does not merge cleanly") {
		t.Fatalf("brief: %+v", w.briefs[0].Decision)
	}
}

// TestMergeRefusedForConflictGetsRound: a merge refused with a conflict message gets a conflict round too.
func TestMergeRefusedForConflictGetsRound(t *testing.T) {
	w := newWorld(t)
	sf := w.step()
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	sf.mergeErr = func(n, k int) error {
		if k == 1 {
			return errors.New("GraphQL: Pull Request is not mergeable: the merge commit cannot be cleanly created")
		}
		return nil
	}
	w.script(3, func(int, core.SessionSpec) act { return act{commit: true} })
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(3) != 1 || len(w.calls("Merge")) != 2 || len(w.calls("RequestReview")) != 0 {
		t.Fatalf("sessions %d calls %v", w.launch.starts(3), w.forge.CallLog())
	}
}

// TestConflictRoundsUsedUp: when land.rounds is used up the pull request is left at stage conflict, with
// the files that conflict.
func TestConflictRoundsUsedUp(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.Rounds = 1
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.forge.Errs["Merge 3"] = errors.New("merge conflict between base and head")
	w.git.On("git merge-tree", core.Response{Stdout: "abc123\nmain.go\ndocs/notes.md\n", Exit: 1})
	w.script(3, func(int, core.SessionSpec) act { return act{commit: true} })
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 3)
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageConflict || !strings.Contains(f.Reason, "main.go, docs/notes.md") {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(3) != 1 || len(w.forge.Merged) != 0 {
		t.Fatalf("sessions %d merged %v", w.launch.starts(3), w.forge.Merged)
	}
}

// TestUnknownMergeableReadAgain: "unknown" just before the merge is read again until the forge knows.
func TestUnknownMergeableReadAgain(t *testing.T) {
	w := newWorld(t)
	sf := w.step()
	p := w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	sf.getOf = func(n, k int) (core.PullRequest, bool) {
		if k <= 2 {
			q := p
			q.Mergeable = core.MergeableUnknown
			return q, true
		}
		return core.PullRequest{}, false
	}
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if sf.gets[3] != 3 {
		t.Fatalf("%d read(s); want 3", sf.gets[3])
	}
}

// blocked makes every check of pull request n blocked, and puts .wavego/checks on the base with content
// (none when content is "").
func blocked(w *world, n int, content string) {
	w.forge.Lock()
	w.forge.ChecksOf[n] = nil
	w.forge.Unlock()
	w.forge.Block(n, "test", "The job was not started because recent account payments have failed or your spending limit needs to be increased.")
	w.forge.Block(n, "build", "The job was not started because recent account payments have failed or your spending limit needs to be increased.")
	if content != "" {
		w.git.On("git ls-tree --name-only origin/main -- .wavego/checks", core.Response{Stdout: ".wavego/checks\n"})
		w.git.On("git show origin/main:.wavego/checks", core.Response{Stdout: content})
	}
	// The pull request's own copy says something else; it must never be read.
	w.git.On("git show origin/feat/demo:.wavego/checks", core.Response{Stdout: "rm -rf /\n"})
	w.git.On("git show HEAD:.wavego/checks", core.Response{Stdout: "rm -rf /\n"})
}

func localEvents(w *world, id string) []core.LandLocalChecksData {
	var out []core.LandLocalChecksData
	for _, e := range w.events(id) {
		if e.Type == core.EvLandLocalChecks {
			var d core.LandLocalChecksData
			_ = e.Decode(&d)
			out = append(out, d)
		}
	}
	return out
}

// TestBlockedChecksRunLocally: every check blocked and .wavego/checks on the base with two commands: both
// run in order through the check function with the timeout, land.local_checks, the comment once, the merge.
func TestBlockedChecksRunLocally(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.LocalTimeout = 45 * time.Minute
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "# the checks of example-app\nmake vet\n\n  make test  \n")
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 3)
	if f.Verdict != core.VerdictMerged || !strings.Contains(f.Reason, "local checks") {
		t.Fatalf("%+v", f)
	}
	w.check.mu.Lock()
	calls := append([]checkCall(nil), w.check.calls...)
	w.check.mu.Unlock()
	want := []checkCall{{Dir: w.wt(3), Argv: []string{"sh", "-c", "make vet"}, Timeout: 45 * time.Minute},
		{Dir: w.wt(3), Argv: []string{"sh", "-c", "make test"}, Timeout: 45 * time.Minute}}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("checks %+v", calls)
	}
	evs := localEvents(w, id)
	if len(evs) != 1 || !evs[0].OK || evs[0].Source != core.LocalSourceFile || evs[0].Commit != "head000" ||
		!reflect.DeepEqual(evs[0].Commands, []string{"make vet", "make test"}) {
		t.Fatalf("land.local_checks %+v", evs)
	}
	if len(w.forge.Posted) != 1 || !strings.HasPrefix(w.forge.Posted[0].Body, "Merged on local checks. CI could not start: The job was not started") ||
		!strings.Contains(w.forge.Posted[0].Body, "Passed locally on head000: `make vet`, `make test`.") {
		t.Fatalf("posted %+v", w.forge.Posted)
	}
	types := w.types(id, 3)
	if !has(types, core.EvLandCommented) || !has(types, core.EvCheckFinished) {
		t.Fatalf("events %v", types)
	}
	log := w.forge.CallLog()
	ci, cm := -1, -1
	for i, l := range log {
		if strings.HasPrefix(l, "Comment(") {
			ci = i
		}
		if strings.HasPrefix(l, "Merge(") {
			cm = i
		}
	}
	if ci < 0 || cm < ci {
		t.Fatalf("the comment comes before the merge: %v", log)
	}
	for _, l := range w.git.Lines() {
		if strings.Contains(l, ".wavego/checks") && !strings.Contains(l, "origin/main") {
			t.Errorf("the pull request's own copy was read: %q", l)
		}
	}
	if !reflect.DeepEqual(w.docker.stopped, []string{w.wt(3)}) {
		t.Fatalf("containers stopped in %v", w.docker.stopped)
	}
	if w.launch.starts(3) != 0 {
		t.Fatal("a session")
	}
}

// TestNoChecksFileRunsMakeCheck: no .wavego/checks but a Makefile with a check target runs `make check`.
func TestNoChecksFileRunsMakeCheck(t *testing.T) {
	w := newWorld(t)
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "")
	w.git.On("git ls-tree --name-only origin/main -- Makefile", core.Response{Stdout: "Makefile\n"})
	w.git.On("git show origin/main:Makefile", core.Response{Stdout: ".PHONY: check test\ncheck: vet\n\tgo test ./...\n"})
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if got := w.check.commands(); !reflect.DeepEqual(got, []string{"make check"}) {
		t.Fatalf("commands %v", got)
	}
	if evs := localEvents(w, id); len(evs) != 1 || evs[0].Source != core.LocalSourceMake {
		t.Fatalf("%+v", evs)
	}
}

// TestNothingToRunWaits: neither file nor check target: waits at ci_blocked, saying how to add the file.
func TestNothingToRunWaits(t *testing.T) {
	for name, makefile := range map[string]string{"no Makefile": "", "no check target": ".PHONY: test\ntest:\n\tgo test ./...\ncheck := yes\n"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.pr(3, "feat/demo", "main")
			w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
			blocked(w, 3, "")
			if makefile != "" {
				w.git.On("git ls-tree --name-only origin/main -- Makefile", core.Response{Stdout: "Makefile\n"})
				w.git.On("git show origin/main:Makefile", core.Response{Stdout: makefile})
			}
			id, err := w.land(Options{PRs: []int{3}})
			if err != nil {
				t.Fatal(err)
			}
			f := w.final(id, 3)
			if f.Verdict != core.VerdictWaiting || f.Stage != core.StageCIBlocked || !strings.Contains(f.Reason, "add .wavego/checks to main") {
				t.Fatalf("%+v", f)
			}
			if len(w.check.commands()) != 0 || len(w.forge.Merged) != 0 || len(w.forge.Posted) != 0 {
				t.Fatalf("ran %v merged %v", w.check.commands(), w.forge.Merged)
			}
		})
	}
}

// TestCIBlockedWaitRunsNothing: land.ci_blocked = "wait" waits without running anything.
func TestCIBlockedWaitRunsNothing(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.CIBlocked = "wait"
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "make test\n")
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 3)
	if f.Verdict != core.VerdictWaiting || f.Stage != core.StageCIBlocked || !strings.Contains(f.Reason, `"wait"`) {
		t.Fatalf("%+v", f)
	}
	if len(w.check.commands()) != 0 || len(w.lines("git show")) != 0 || len(w.lines("git worktree")) != 0 || len(w.forge.Merged) != 0 {
		t.Fatalf("ran %v git %v", w.check.commands(), w.git.Lines())
	}
}

// TestLocalFailureGoesToFixSession: a failing local command goes to a fix session with its output; after the
// push the commands run again, pass, and the pull request merges with one comment.
func TestLocalFailureGoesToFixSession(t *testing.T) {
	w := newWorld(t)
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "make vet\nmake test\n")
	pushesAt := map[int]int{}
	w.check.fn = func(k int, c checkCall) (bool, string) {
		pushesAt[k] = len(w.pushed())
		if c.Argv[2] == "make test" && k == 2 {
			return false, "FAIL make test (exit 2, 3s)\n--- FAIL: TestParse\nlog: /tmp/checks/2-make-test.log\n"
		}
		return true, "ok  " + c.Argv[2] + "\n"
	}
	w.script(3, func(int, core.SessionSpec) act { return act{commit: true} })
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	if got := w.check.commands(); !reflect.DeepEqual(got, []string{"make vet", "make test", "make vet", "make test"}) {
		t.Fatalf("commands %v", got)
	}
	if pushesAt[2] != 0 || pushesAt[3] != 1 {
		t.Fatalf("pushes before each run: %v; want the second run after the push", pushesAt)
	}
	if w.launch.starts(3) != 1 || len(w.briefs) != 1 {
		t.Fatalf("sessions %d", w.launch.starts(3))
	}
	b := w.briefs[0]
	if len(b.Decision.Failing) != 1 || b.Decision.Failing[0].Name != "local: make test" || !strings.Contains(b.Logs["local: make test"], "TestParse") {
		t.Fatalf("brief %+v logs %v", b.Decision, b.Logs)
	}
	evs := localEvents(w, id)
	if len(evs) != 2 || evs[0].OK || evs[0].Failed != "make test" || !evs[1].OK || evs[1].Commit != "fix001" {
		t.Fatalf("land.local_checks %+v", evs)
	}
	if len(w.forge.Posted) != 1 || !strings.Contains(w.forge.Posted[0].Body, "fix001") {
		t.Fatalf("posted %+v", w.forge.Posted)
	}
	if len(w.calls("FailedLog")) != 0 {
		t.Fatalf("asked the forge for a local log: %v", w.calls("FailedLog"))
	}
	var logs []string
	for _, e := range w.events(id) {
		if e.Type == core.EvCheckFinished {
			var d core.CheckFinishedData
			_ = e.Decode(&d)
			logs = append(logs, d.Log)
		}
	}
	if len(logs) != 4 || logs[1] != "/tmp/checks/2-make-test.log" {
		t.Fatalf("check.finished logs %v", logs)
	}
}

// TestBlockedAndFailedTakesFailurePath: one check blocked and another that ran and failed: no local run, the
// normal failure path, and never a merge.
func TestBlockedAndFailedTakesFailurePath(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.Rounds = 1
	w.pr(3, "feat/demo", "main")
	w.forge.Lock()
	w.forge.ChecksOf[3] = []core.Check{{Name: "test", State: core.CheckFail}}
	w.forge.Unlock()
	w.forge.Block(3, "build", "spending limit")
	blocked := core.Check{Name: "build", State: core.CheckFail, Blocked: true, BlockedReason: "spending limit"}
	w.decide(3, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
		Failing: []core.Check{{Name: "test", State: core.CheckFail}}})
	w.script(3, func(int, core.SessionSpec) act { return act{commit: true} })
	w.git.On("git ls-tree --name-only origin/main -- .wavego/checks", core.Response{Stdout: ".wavego/checks\n"})
	w.git.On("git show origin/main:.wavego/checks", core.Response{Stdout: "make test\n"})
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 3)
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageCI || !strings.Contains(f.Reason, "test") || strings.Contains(f.Reason, "build") {
		t.Fatalf("%+v", f)
	}
	if len(w.check.commands()) != 0 || len(localEvents(w, id)) != 0 || len(w.forge.Merged) != 0 || len(w.forge.Posted) != 0 {
		t.Fatalf("ran %v merged %v", w.check.commands(), w.forge.Merged)
	}
	if s, failed := ciState([]core.Check{blocked, {Name: "test", State: core.CheckFail}}); s != core.CIFail || len(failed) != 1 || failed[0].Name != "test" {
		t.Fatalf("ciState %s %v", s, failed)
	}
}

// TestCIStateBlocked: blocked needs no failure and no pending; pending is never blocked.
func TestCIStateBlocked(t *testing.T) {
	b := core.Check{Name: "build", State: core.CheckFail, Blocked: true, BlockedReason: "billing"}
	for _, c := range []struct {
		checks []core.Check
		want   string
	}{
		{[]core.Check{b}, core.CIBlocked},
		{[]core.Check{b, {Name: "lint", State: core.CheckPass}}, core.CIBlocked},
		{[]core.Check{b, {Name: "lint", State: core.CheckPending}}, core.CIPending},
		{[]core.Check{b, {Name: "lint", State: core.CheckFail}}, core.CIFail},
		{[]core.Check{{Name: "lint", State: core.CheckPass}}, core.CIPass},
		{nil, core.CIPass},
	} {
		if got, _ := ciState(c.checks); got != c.want {
			t.Errorf("%+v: %s; want %s", c.checks, got, c.want)
		}
	}
}

// TestMergeRefusedForRequiredChecksWaits: a merge refused for missing required checks waits at protected.
func TestMergeRefusedForRequiredChecksWaits(t *testing.T) {
	w := newWorld(t)
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "make test\n")
	w.forge.Errs["Merge 3"] = errors.New(`GraphQL: Required status check "test" is expected. (mergePullRequest)`)
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 3)
	if f.Verdict != core.VerdictWaiting || f.Stage != core.StageProtected || !strings.Contains(f.Reason, "administrator") ||
		!strings.Contains(f.Reason, "change the rule of main") || !strings.Contains(f.Reason, "re-run the checks") {
		t.Fatalf("%+v", f)
	}
	if len(w.calls("Merge")) != 1 || w.launch.starts(3) != 0 {
		t.Fatalf("calls %v", w.forge.CallLog())
	}
}

// TestDryRunSaysBlocked: the dry run says when the checks are blocked and what would run here.
func TestDryRunSaysBlocked(t *testing.T) {
	w := newWorld(t)
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "make vet\nmake test\n")
	if _, err := w.land(Options{PRs: []int{3}, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	out := w.out.String()
	if !strings.Contains(out, "checks blocked on the forge (The job was not started") ||
		!strings.Contains(out, "would run here, from .wavego/checks on origin/main, at most 30m each: make vet; make test") {
		t.Fatalf("output:\n%s", out)
	}
	if len(w.lines("git fetch")) != 0 || len(w.check.commands()) != 0 || len(w.calls(changing...)) != 0 {
		t.Fatalf("the dry run changed something: %v %v", w.git.Lines(), w.forge.CallLog())
	}
}

// TestLocalCommandsReads: the file wins, comments and blank lines dropped; then a Makefile check target.
func TestLocalCommandsReads(t *testing.T) {
	files := map[string]string{}
	git := func(args ...string) (string, int, error) {
		switch args[0] {
		case "ls-tree":
			path := args[len(args)-1]
			if _, ok := files[path]; ok {
				return path + "\n", 0, nil
			}
			return "", 0, nil
		case "show":
			return files[strings.TrimPrefix(args[1], "origin/main:")], 0, nil
		}
		return "", 1, nil
	}
	cmds, src, err := localCommands(git, "origin", "main")
	if err != nil || src != "" || cmds != nil {
		t.Fatalf("empty: %v %q %v", cmds, src, err)
	}
	files["Makefile"] = "all: build\n\ntest check: vet\n\tgo test ./...\n"
	if cmds, src, _ = localCommands(git, "origin", "main"); src != core.LocalSourceMake || !reflect.DeepEqual(cmds, []string{"make check"}) {
		t.Fatalf("makefile: %v %q", cmds, src)
	}
	files[".wavego/checks"] = "# lint first\ngo vet ./...\n\n   go test ./...\n#done\n"
	if cmds, src, _ = localCommands(git, "origin", "main"); src != core.LocalSourceFile || !reflect.DeepEqual(cmds, []string{"go vet ./...", "go test ./..."}) {
		t.Fatalf("file: %v %q", cmds, src)
	}
	for text, want := range map[string]bool{"check:\n": true, "check: a b\n": true, "test check:\n": true, "check::\n": true,
		".PHONY: check\n": false, "check := 1\n": false, "check = 1\n": false, "checks:\n": false, "precheck:\n": false, "# check:\n": false} {
		if got := checkTarget.MatchString(text); got != want {
			t.Errorf("%q: %v; want %v", text, got, want)
		}
	}
}
