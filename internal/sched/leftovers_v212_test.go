package sched

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// linkedWorktree adds a linked worktree of the repository at root on a new branch side, cut from from, and
// returns the repository opened there, as wavego started in that folder would see it.
func linkedWorktree(t *testing.T, root, from string) (core.Repo, string) {
	t.Helper()
	side := filepath.Join(filepath.Dir(root), "side")
	git(t, root, "worktree", "add", "-q", "-b", "side", side, from)
	g, err := gitx.Open(side)
	if err != nil {
		t.Fatal(err)
	}
	if main, err := g.IsMainCheckout(); err != nil || main {
		t.Fatalf("%s is the main checkout: %v", side, err)
	}
	return g, side
}

// TestQ12WaitingStoredFromWorktreeCutAtBase (v2.12 SPEC Q12): run --after with a stored plan, started in a
// linked worktree whose HEAD is past the plan's base, and with the main checkout on another branch past the
// base too, is accepted; its branch is cut at the base, and the main checkout is left as it was.
func TestQ12WaitingStoredFromWorktreeCutAtBase(t *testing.T) {
	g := newGitWorld(t)
	side, _ := linkedWorktree(t, g.root, "other")
	before := g.folder(g.root)
	pred := g.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "pa-run", Prefix: "pa",
		Feature: "feat/pa", PID: 777, Batches: [][]core.PackageID{{"9.9"}}}))
	alive = func(pid int, at time.Time) bool { return pid == 777 }
	d := g.deps()
	d.Repo = side
	o := g.opts()
	o.After = pred.ID()

	r, got, err := prepareWaiting(d, o)
	if err != nil {
		t.Fatalf("prepare from a worktree: %v", err)
	}
	if got != pred.ID() || !samePath(r.root, g.root) {
		t.Errorf("waits for %s, root %s; want %s, %s", got, r.root, pred.ID(), g.root)
	}
	if h := git(t, g.root, "rev-parse", "--short", feature); h != g.mainHead {
		t.Errorf("%s cut at %s, want the base main at %s", feature, h, g.mainHead)
	}
	if !strings.Contains(g.out.String(), "created "+feature+" from "+g.mainHead) {
		t.Errorf("output:\n%s", g.out.String())
	}
	if after := g.folder(g.root); after != before {
		t.Errorf("the main checkout changed:\nbefore %s\nafter  %s", before, after)
	}
}

// TestQ12WaitingStoredCutAtBase: from the main checkout, which is on a branch past the plan's base, a waiting
// stored plan gets its branch at the base, not at the main checkout's head.
func TestQ12WaitingStoredCutAtBase(t *testing.T) {
	g := newGitWorld(t)
	pred := g.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "pa-run", Prefix: "pa",
		Feature: "feat/pa", PID: 777, Batches: [][]core.PackageID{{"9.9"}}}))
	alive = func(pid int, at time.Time) bool { return pid == 777 }
	o := g.opts()
	o.After = pred.ID()
	if _, err := Start(g.deps(), o); err != nil {
		t.Fatalf("start: %v", err)
	}
	if h, main := git(t, g.root, "rev-parse", "--short", feature), git(t, g.root, "rev-parse", "--short", "HEAD"); h != g.mainHead || h == main {
		t.Errorf("%s at %s, want the base at %s (the main checkout is at %s)", feature, h, g.mainHead, main)
	}
}

// TestQ12ResumeFromWorktree: a resume started in a linked worktree acts on the repository: it rebuilds the
// run checkout beside the main checkout and leaves the main checkout as it was.
func TestQ12ResumeFromWorktree(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	g := chainGitWorld(t, w)
	path, _, err := g.EnsureRunCheckout(prefix, feature, "")
	if err != nil {
		t.Fatal(err)
	}
	pre := git(t, path, "rev-parse", "HEAD")
	r := runInCheckout(t, w, path, pre)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	side, _ := linkedWorktree(t, w.root, "main")
	ownerEdits(t, w.root)
	w.tune = func(d *Deps) { d.Repo = side }

	if err := Resume(context.Background(), w.deps(), r.ID(), Options{DryRun: true}); err != nil {
		t.Fatalf("dry run from a worktree: %v", err)
	}
	if out := w.out.String(); !strings.Contains(out, "the run checkout "+path) || !strings.Contains(out, "would be rebuilt from feat/tp") {
		t.Errorf("output:\n%s", out)
	}
	if err := StartResume(w.deps(), r.ID(), Options{}); err != nil {
		t.Fatalf("resume from a worktree: %v", err)
	}
	if !g.IsWorktree(path) || git(t, path, "branch", "--show-current") != feature {
		t.Errorf("the run checkout %s was not rebuilt on %s", path, feature)
	}
	mainUntouched(t, w.root)
}

// TestQ12RollbackFromWorktree: a rollback started in a linked worktree resets the feature branch in the run
// checkout, and leaves the main checkout and the worktree as they were.
func TestQ12RollbackFromWorktree(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	g := chainGitWorld(t, w)
	path, _, err := g.EnsureRunCheckout(prefix, feature, "")
	if err != nil {
		t.Fatal(err)
	}
	pre := git(t, path, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(path, "merged.txt"), "integration\n")
	git(t, path, "add", "-A")
	git(t, path, "commit", "-q", "-m", "integration")
	r := runInCheckout(t, w, path, pre)
	side, sideDir := linkedWorktree(t, w.root, "main")
	sideHead := git(t, sideDir, "rev-parse", "HEAD")
	ownerEdits(t, w.root)
	d := w.deps()
	d.Repo = side

	if err := Rollback(d, r.ID(), 1, true, nil); err != nil {
		t.Fatalf("rollback from a worktree: %v\n%s", err, w.out.String())
	}
	if h := git(t, w.root, "rev-parse", feature); h != pre {
		t.Errorf("%s at %s, want %s", feature, h, pre)
	}
	if git(t, path, "rev-parse", "HEAD") != pre {
		t.Error("the run checkout was not reset")
	}
	if git(t, sideDir, "rev-parse", "HEAD") != sideHead || git(t, sideDir, "status", "--porcelain") != "" {
		t.Error("the worktree wavego was started in changed")
	}
	mainUntouched(t, w.root)
}

// TestQ12ReloadReadsRunCheckout: a run working apart from the main checkout reads the RUN.tsv edited in its run
// checkout at a reload, and the package checks read that checkout's IMPLEMENTATION_PLAN.md; the main
// checkout's copy is not read.
func TestQ12ReloadReadsRunCheckout(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	work := filepath.Join(filepath.Dir(w.root), "repo-tp-run")
	for _, name := range []string{"RUN.tsv", "IMPLEMENTATION_PLAN.md", "INTEGRATE.md"} {
		b, err := os.ReadFile(filepath.Join(w.root, planDir, name))
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(work, planDir, name), string(b))
	}
	// The run checkout's plan gains a batch 3; the main checkout's stays as it was.
	tsv := filepath.Join(work, planDir, "RUN.tsv")
	b, _ := os.ReadFile(tsv)
	s := strings.Replace(string(b), "# package", "# batch: 3.1\n# package", 1) + "3.1\t-\tPackage 3.1\t\n"
	writeFile(t, tsv, s)
	impl := filepath.Join(work, planDir, "IMPLEMENTATION_PLAN.md")
	b, _ = os.ReadFile(impl)
	writeFile(t, impl, string(b)+"### 3.1 Package 3.1\n\nDo it.\n\n")

	r := newRunner(withDefaults(w.deps()), Options{All: true})
	r.src = plan.RepoDir(w.root, planDir)
	p, err := plan.Load(r.src)
	if err != nil {
		t.Fatal(err)
	}
	r.plan, r.batches = p, planBatches(p)
	r.run = w.store.add(t)
	r.work = work

	if err := r.reload(1); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(r.batches) != 3 || joinIDs(r.batches[2]) != "3.1" {
		t.Errorf("batches after the reload: %v", r.batches)
	}
	if !strings.Contains(w.out.String(), `batch 3: "" -> "3.1"`) {
		t.Errorf("output:\n%s", w.out.String())
	}

	// Without the run checkout apart, the main checkout's plan is read: no batch 3 there.
	r.plan, r.batches, r.work = p, planBatches(p), w.root
	if err := r.reload(1); err != nil {
		t.Fatalf("reload in the main checkout: %v", err)
	}
	if len(r.batches) != 2 {
		t.Errorf("batches from the main checkout: %v", r.batches)
	}
}

// TestQ12OnePlacementHelper: placeRun serves a start and a resume; the refusals name the command to run again,
// and the shared line is the one both said before.
func TestQ12OnePlacementHelper(t *testing.T) {
	w := newWorld(t, "1.1")
	w.repo.dirty = func() ([]string, []string) { return []string{"mine.go"}, nil }
	d := withDefaults(w.deps())
	for _, again := range []string{"start", "resume"} {
		_, err := placeRun(d, prefix, feature, "main", false, false, again, nil)
		want := "feat/tp is checked out in your folder " + w.root + ", which has 1 uncommitted files (mine.go); " +
			"switch that folder to another branch, then " + again + " again"
		if err == nil || err.Error() != want {
			t.Errorf("%s: %v\nwant %s", again, err, want)
		}
	}
	// A resume of a run that already works in the main checkout checks its files itself.
	pl, err := placeRun(d, prefix, feature, "", true, false, "resume", nil)
	if err != nil || !pl.shared || pl.path != w.root || pl.created {
		t.Errorf("own main: %+v %v", pl, err)
	}
	if got := sharedLine(feature); got != "feat/tp is checked out in your folder; the run works there" {
		t.Errorf("shared line %q", got)
	}

	// The branch checked out nowhere: ready is asked with whether it exists, and its refusal makes nothing.
	w.repo.dirty = nil
	w.repo.branch = "main"
	asked := 0
	_, err = placeRun(d, prefix, feature, "main", false, false, "start", func(exists bool) error {
		asked++
		return os.ErrNotExist
	})
	if err != os.ErrNotExist || asked != 1 || len(w.repo.made()) != 0 {
		t.Errorf("ready refused: %v, asked %d, made %v", err, asked, w.repo.made())
	}
	pl, err = placeRun(d, prefix, feature, "main", false, true, "start", nil)
	if err != nil || pl.shared || pl.path != w.repo.RunCheckoutPath(prefix) || !pl.created || len(w.repo.made()) != 0 {
		t.Errorf("dry: %+v %v, made %v", pl, err, w.repo.made())
	}
}
