package sched

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
)

// chainSplitRepo is the fake repository whose run checkout has git state of its own: At(path) is work, any other
// folder the main checkout's fake.
type chainSplitRepo struct {
	*fakeRepo
	path string
	work *fakeRepo
}

func (s *chainSplitRepo) At(dir string) core.Repo {
	s.fakeRepo.At(dir)
	if samePath(dir, s.path) {
		return s.work
	}
	return s.fakeRepo
}

// splitWork gives w's deps a run checkout of its own on feature and returns its fake.
func splitWork(w *world) *fakeRepo {
	path := w.repo.RunCheckoutPath(prefix)
	work := &fakeRepo{root: path, branch: feature, head: "base000", worktrees: map[string]bool{},
		verdicts: map[core.PackageID]core.Verdict{}}
	prev := w.tune
	w.tune = func(d *Deps) {
		if prev != nil {
			prev(d)
		}
		d.Repo = &chainSplitRepo{fakeRepo: w.repo, path: path, work: work}
	}
	return work
}

// TestChainMergesInRunCheckoutMainBusy: the main checkout is on another branch with uncommitted files; when
// the earlier run finishes, the waiting run makes its run checkout, merges there and starts, and the main
// checkout is neither switched nor merged into (v2.11 SPEC R4).
func TestChainMergesInRunCheckoutMainBusy(t *testing.T) {
	c := newChain(t)
	work := splitWork(c.world)
	c.repo.branch = "owner/topic"
	c.repo.branches["feat/pa"] = true
	c.repo.dirty = func() ([]string, []string) { return []string{"mine.go"}, []string{"notes.txt"} }
	run, ch := c.supervise(t)
	c.end(core.RunFinished, "")
	if err := c.poll(t, ch); IsCancelled(err) {
		t.Fatalf("cancelled: %v\n%s", err, c.out.String())
	}
	if len(c.repo.switched) != 0 || len(c.repo.merged) != 0 || c.repo.branch != "owner/topic" {
		t.Errorf("main checkout: switched %v, merged %v, on %s", c.repo.switched, c.repo.merged, c.repo.branch)
	}
	if strings.Join(work.merged, ",") != feature+"<-feat/pa" {
		t.Errorf("run checkout merged %v", work.merged)
	}
	// The run finishes clean, so its run checkout is removed again at the end (SPEC R1): look for the line
	// that says it was made.
	if !strings.Contains(c.out.String(), "made the run checkout "+c.repo.RunCheckoutPath(prefix)) {
		t.Errorf("the run checkout was not made\n%s", c.out.String())
	}
	if c.launc.started() == 0 {
		t.Fatalf("no session started\n%s", c.out.String())
	}
	if st, _ := run.State(); st.Feature != feature {
		t.Errorf("the run works on %q", st.Feature)
	}
}

// TestChainBranchInOtherFolderCancels: the waiting run's branch checked out in a folder that is not wavego's
// cancels it, naming the folder.
func TestChainBranchInOtherFolderCancels(t *testing.T) {
	c := newChain(t)
	splitWork(c.world)
	c.repo.branch = feature // checked out in the main checkout, which has changes
	c.repo.branches["feat/pa"] = true
	c.repo.dirty = func() ([]string, []string) { return []string{"mine.go"}, nil }
	run, ch := c.supervise(t)
	c.end(core.RunFinished, "")
	if err := c.poll(t, ch); !IsCancelled(err) {
		t.Fatalf("error %v", err)
	}
	st, _ := run.State()
	if !strings.Contains(st.Reason, "switch that folder to another branch") || !strings.Contains(st.Reason, c.repo.root) {
		t.Errorf("reason %q", st.Reason)
	}
	if len(c.repo.merged) != 0 || c.launc.started() != 0 {
		t.Error("merged or started")
	}
}

// gitWorld is a real repository at w.root with a main checkout on main, and feat/tp and feat/pa branches.
func chainGitWorld(t *testing.T, w *world) core.Repo {
	t.Helper()
	isolateGit(t)
	git(t, w.root, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(w.root, "a.txt"), "base\n")
	git(t, w.root, "add", "-A")
	git(t, w.root, "commit", "-q", "-m", "base")
	git(t, w.root, "branch", feature)
	git(t, w.root, "branch", "feat/pa")
	g, err := gitx.Open(w.root)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// TestMergeInRunCheckoutGit: with real git, the main checkout on another branch and dirty, the earlier
// run's branch is merged in the run checkout; a conflict cancels with the merge aborted there, and the main
// checkout is left as it was.
func TestMergeInRunCheckoutGit(t *testing.T) {
	w := newWorld(t, "1.1")
	g := chainGitWorld(t, w)
	paDir := filepath.Join(filepath.Dir(w.root), "pa")
	git(t, w.root, "worktree", "add", "-q", paDir, "feat/pa")
	writeFile(t, filepath.Join(paDir, "b.txt"), "from pa\n")
	git(t, paDir, "add", "-A")
	git(t, paDir, "commit", "-q", "-m", "pa work")
	// The owner works on main with uncommitted changes.
	writeFile(t, filepath.Join(w.root, "a.txt"), "owner's edit\n")
	writeFile(t, filepath.Join(w.root, "scratch.txt"), "x\n")
	d := w.deps()
	d.Repo = g

	work, why := mergeInRunCheckout(d, prefix, feature, "pa-run", "feat/pa")
	if why != "" {
		t.Fatalf("merge: %s", why)
	}
	if !samePath(work, g.RunCheckoutPath(prefix)) {
		t.Errorf("run checkout %s", work)
	}
	if b := git(t, work, "branch", "--show-current"); b != feature {
		t.Errorf("run checkout on %s", b)
	}
	if got, err := os.ReadFile(filepath.Join(work, "b.txt")); err != nil || string(got) != "from pa\n" {
		t.Errorf("b.txt in the run checkout: %q %v", got, err)
	}
	if parents := git(t, work, "log", "-1", "--format=%P"); len(strings.Fields(parents)) != 2 {
		t.Errorf("not a merge commit: parents %q", parents)
	}
	mainUntouched(t, w.root)

	// A conflict: both branches change b.txt.
	writeFile(t, filepath.Join(paDir, "b.txt"), "pa again\n")
	git(t, paDir, "commit", "-q", "-am", "pa again")
	writeFile(t, filepath.Join(work, "b.txt"), "tp's own\n")
	git(t, work, "commit", "-q", "-am", "tp work")
	before := git(t, work, "rev-parse", "HEAD")
	_, why = mergeInRunCheckout(d, prefix, feature, "pa-run", "feat/pa")
	if !strings.Contains(why, "merge was aborted") || !strings.Contains(why, work) {
		t.Errorf("conflict: %q", why)
	}
	if g.At(work).MergeInProgress() || git(t, work, "rev-parse", "HEAD") != before || git(t, work, "status", "--porcelain") != "" {
		t.Error("the merge was not aborted in the run checkout")
	}
	mainUntouched(t, w.root)
}

// mainUntouched fails unless the main checkout is on main with the owner's edit and scratch file.
func mainUntouched(t *testing.T, root string) {
	t.Helper()
	if b := git(t, root, "branch", "--show-current"); b != "main" {
		t.Errorf("the main checkout is on %s", b)
	}
	if s := git(t, root, "status", "--porcelain"); !strings.Contains(s, "M a.txt") || !strings.Contains(s, "?? scratch.txt") {
		t.Errorf("the main checkout's changes: %q", s)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "owner's edit\n" {
		t.Errorf("a.txt is %q", got)
	}
}
