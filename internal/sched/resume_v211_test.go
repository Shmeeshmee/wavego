package sched

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// runInCheckout is a run of w whose batch 1 package is done and whose integration failed, working in the run
// checkout path (not shared), with pre as the pre-head of batch 1.
func runInCheckout(t *testing.T, w *world, path, pre string) *fakeRun {
	t.Helper()
	b1 := []core.PackageID{"1.1"}
	r := w.store.add(t,
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Prefix: prefix, Plan: planDir, Feature: feature, PID: 99, Repo: w.root,
			Batches: [][]core.PackageID{b1, {"2.1"}}}),
		ev(core.EvRunCheckout, 0, "", core.RunCheckoutData{Path: path, Created: true}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: b1, BaseHead: pre}),
		ev(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "c1.1"}),
		ev(core.EvIntegrationStarted, 1, "", core.IntegrationStartedData{PreHead: pre}),
		ev(core.EvIntegrationFinished, 1, "", core.IntegrationFinishedData{OK: false, Stage: core.StageReport}),
		ev(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: false}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "integration"}))
	writeFile(t, filepath.Join(r.Dir(), "batches", "1", "pre-head"), pre+"\n")
	return r
}

// ownerEdits leaves uncommitted work in the main checkout, as mainUntouched expects it.
func ownerEdits(t *testing.T, root string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "a.txt"), "owner's edit\n")
	writeFile(t, filepath.Join(root, "scratch.txt"), "x\n")
}

// TestResumeRebuildsDeletedRunCheckout: a stopped run whose run checkout was deleted by hand resumes with the
// run checkout rebuilt from its feature branch, while the main checkout is on main with the owner's changes
// (v2.11 SPEC R4); a dry run only says it would rebuild it.
func TestResumeRebuildsDeletedRunCheckout(t *testing.T) {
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
	ownerEdits(t, w.root)
	w.tune = func(d *Deps) { d.Repo = g }

	if err := Resume(context.Background(), w.deps(), r.ID(), Options{DryRun: true}); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if out := w.out.String(); !strings.Contains(out, "would be rebuilt from feat/tp") || !strings.Contains(out, "every package is done") {
		t.Errorf("dry run output:\n%s", out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("a dry run made the run checkout: %v", err)
	}

	rn, rp, err := prepareResume(w.deps(), r.ID(), Options{})
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if !samePath(rn.work, path) || !g.IsWorktree(path) {
		t.Fatalf("works in %s; run checkout %s is a worktree: %v", rn.work, path, g.IsWorktree(path))
	}
	if b := git(t, path, "branch", "--show-current"); b != feature {
		t.Errorf("the run checkout is on %s", b)
	}
	if !rp.integrateOnly || !strings.Contains(strings.Join(rn.notes, "\n"), "is rebuilt from feat/tp") {
		t.Errorf("integrate only %v, notes %v", rp.integrateOnly, rn.notes)
	}
	if !strings.HasPrefix(rn.src.Path(), path) {
		t.Errorf("the plan is read from %s", rn.src.Path())
	}
	mainUntouched(t, w.root)

	// The checks are made in the run checkout: its uncommitted files refuse, the main checkout's do not.
	writeFile(t, filepath.Join(path, "half.txt"), "x\n")
	if _, _, err := prepareResume(w.deps(), r.ID(), Options{}); core.ExitCode(err) != 2 ||
		!strings.Contains(err.Error(), "the run checkout") || !strings.Contains(err.Error(), "rollback") {
		t.Errorf("dirty run checkout: %v", err)
	}
}

// TestResumeBranchInForeignFolderRefused: the feature branch checked out in a folder that is not wavego's
// refuses the resume, naming it.
func TestResumeBranchInForeignFolderRefused(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	g := chainGitWorld(t, w)
	other := filepath.Join(filepath.Dir(w.root), "elsewhere")
	git(t, w.root, "worktree", "add", "-q", other, feature)
	r := runInCheckout(t, w, g.RunCheckoutPath(prefix), git(t, w.root, "rev-parse", feature))
	w.tune = func(d *Deps) { d.Repo = g }
	_, _, err := prepareResume(w.deps(), r.ID(), Options{})
	if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "elsewhere") || !strings.Contains(err.Error(), "then resume again") {
		t.Errorf("err %v", err)
	}
}

// TestRollbackInRunCheckout: rollback resets the run checkout to pre-head and leaves the main checkout, on
// another branch with the owner's changes, alone (v2.11 SPEC R4); a run checkout gone is rebuilt to reset.
func TestRollbackInRunCheckout(t *testing.T) {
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
	writeFile(t, filepath.Join(path, "a.txt"), "half-done\n")
	r := runInCheckout(t, w, path, pre)
	ownerEdits(t, w.root)
	mainHead := git(t, w.root, "rev-parse", "HEAD")
	d := w.deps()
	d.Repo = g

	if err := Rollback(d, r.ID(), 1, true, nil); err != nil {
		t.Fatalf("rollback: %v\n%s", err, w.out.String())
	}
	if h := git(t, w.root, "rev-parse", feature); h != pre {
		t.Errorf("%s at %s, want %s", feature, h, pre)
	}
	if s := git(t, path, "status", "--porcelain"); s != "" || git(t, path, "rev-parse", "HEAD") != pre {
		t.Errorf("the run checkout was not reset: %q", s)
	}
	if !strings.Contains(w.out.String(), "in "+path) {
		t.Errorf("output does not name the run checkout:\n%s", w.out.String())
	}
	mainUntouched(t, w.root)
	if git(t, w.root, "rev-parse", "HEAD") != mainHead {
		t.Error("the main checkout's head moved")
	}

	// The run checkout deleted by hand: it is rebuilt from the branch, then reset.
	git(t, path, "commit", "-q", "--allow-empty", "-m", "again")
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := Rollback(d, r.ID(), 1, true, nil); err != nil {
		t.Fatalf("rollback without run checkout: %v", err)
	}
	if !g.IsWorktree(path) || git(t, path, "rev-parse", "HEAD") != pre {
		t.Error("the run checkout was not rebuilt at pre-head")
	}
	mainUntouched(t, w.root)
}

// TestRollbackRefusesUnsharedMainCheckout: the feature branch checked out in the main checkout of a run that
// does not work there is never reset.
func TestRollbackRefusesUnsharedMainCheckout(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	g := chainGitWorld(t, w)
	pre := git(t, w.root, "rev-parse", feature)
	r := runInCheckout(t, w, g.RunCheckoutPath(prefix), pre)
	git(t, w.root, "commit", "-q", "--allow-empty", "-m", "on main")
	git(t, w.root, "switch", "-q", feature)
	git(t, w.root, "commit", "-q", "--allow-empty", "-m", "owner's commit")
	head := git(t, w.root, "rev-parse", "HEAD")
	d := w.deps()
	d.Repo = g
	if err := Rollback(d, r.ID(), 1, true, nil); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "your folder") {
		t.Errorf("err %v", err)
	}
	if git(t, w.root, "rev-parse", "HEAD") != head {
		t.Error("the main checkout was reset")
	}
}
