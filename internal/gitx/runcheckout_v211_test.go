package gitx

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestRunCheckoutPathAndMain: the run checkout sits beside the main checkout, and a Repo opened in a worktree
// still names the main checkout.
func TestRunCheckoutPathAndMain(t *testing.T) {
	dir, r := newRepo(t)
	main := clean(dir)
	if r.MainCheckout() != main {
		t.Fatalf("main checkout %q, want %q", r.MainCheckout(), main)
	}
	if got, want := r.RunCheckoutPath("p"), filepath.Join(filepath.Dir(main), "proj-p-run"); got != want {
		t.Fatalf("run checkout path %q, want %q", got, want)
	}
	wt, _, err := r.EnsureWorktree("p", "1.1", "feat/p")
	if err != nil {
		t.Fatal(err)
	}
	w, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	if w.MainCheckout() != main || w.RunCheckoutPath("p") != r.RunCheckoutPath("p") {
		t.Fatalf("from a worktree: main %q run %q", w.MainCheckout(), w.RunCheckoutPath("p"))
	}
}

// TestEnsureRunCheckout: the branch is made from `from` (not from the main checkout's branch), the worktree is
// added on it, reused the second time, and a foreign folder or a worktree on another branch is refused.
func TestEnsureRunCheckout(t *testing.T) {
	dir, r := newRepo(t)
	base := run(t, dir, "rev-parse", "--short", "main")
	commit(t, dir, "b.txt", "b\n") // feat/p, checked out in the main checkout, moves past main
	path, created, err := r.EnsureRunCheckout("x", "feat/x", "main")
	if err != nil || !created {
		t.Fatalf("first: %v created=%v", err, created)
	}
	if path != r.RunCheckoutPath("x") || !r.IsWorktree(path) {
		t.Fatalf("path %q is not the run checkout worktree", path)
	}
	at := r.At(path)
	if b, err := at.Branch(); err != nil || b != "feat/x" {
		t.Fatalf("branch in run checkout %q %v", b, err)
	}
	if h, err := at.Head("HEAD"); err != nil || h != base {
		t.Fatalf("run checkout head %q, want %q (from main) %v", h, base, err)
	}
	if b, _ := r.Branch(); b != "feat/p" {
		t.Fatalf("main checkout moved to %q", b)
	}
	path2, created, err := r.EnsureRunCheckout("x", "feat/x", "main")
	if err != nil || created || path2 != path {
		t.Fatalf("reuse: %q created=%v %v", path2, created, err)
	}

	// An existing branch is used as it is: from is ignored.
	run(t, dir, "branch", "feat/y", "feat/p")
	path, created, err = r.EnsureRunCheckout("y", "feat/y", "main")
	if err != nil || !created {
		t.Fatalf("existing branch: %v", err)
	}
	if h, _ := r.At(path).Head("HEAD"); h != run(t, dir, "rev-parse", "--short", "feat/p") {
		t.Fatalf("existing branch moved: %s", h)
	}

	// A worktree of the repository on another branch is refused.
	if _, _, err := r.EnsureRunCheckout("y", "feat/z", "main"); err == nil || !strings.Contains(err.Error(), "feat/y") {
		t.Fatalf("worktree on another branch: %v", err)
	}

	// A plain folder at the path is refused, naming it.
	foreign := r.RunCheckoutPath("f")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.EnsureRunCheckout("f", "feat/f", "main"); err == nil || !strings.Contains(err.Error(), foreign) {
		t.Fatalf("foreign folder: %v", err)
	}
	if r.BranchExists("feat/f") {
		t.Fatal("a refused start made the branch")
	}

	// A run checkout deleted by hand is made again.
	if err := os.RemoveAll(r.RunCheckoutPath("x")); err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.EnsureRunCheckout("x", "feat/x", "main"); err != nil || !created {
		t.Fatalf("after deletion: %v created=%v", err, created)
	}
}

// TestCheckedOutAt: the main checkout and a worktree are found; a branch checked out nowhere gives "".
func TestCheckedOutAt(t *testing.T) {
	dir, r := newRepo(t)
	if got, err := r.CheckedOutAt("feat/p"); err != nil || got != clean(dir) {
		t.Fatalf("main checkout: %q %v", got, err)
	}
	wt, _, err := r.EnsureWorktree("p", "1.1", "feat/p")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.CheckedOutAt("wt/p/1.1"); err != nil || got != clean(wt) {
		t.Fatalf("worktree: %q, want %q %v", got, wt, err)
	}
	for _, b := range []string{"main", "nope", ""} {
		if got, err := r.CheckedOutAt(b); err != nil || got != "" {
			t.Fatalf("%q: %q %v", b, got, err)
		}
	}
	w, err := Open(wt)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := w.CheckedOutAt("feat/p"); err != nil || got != clean(dir) {
		t.Fatalf("from a worktree: %q %v", got, err)
	}
}

// TestAtDescribesDir: At(dir) shares the repository but its Root, Dirty(""), Branch, Head and the git work
// are in dir; the main checkout is not touched.
func TestAtDescribesDir(t *testing.T) {
	dir, r := newRepo(t)
	path, _, err := r.EnsureRunCheckout("x", "feat/x", "main")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "main-only.txt"), "m\n")
	write(t, filepath.Join(path, "a.txt"), "changed\n")
	write(t, filepath.Join(path, "new.txt"), "n\n")
	at := r.At(path)
	if at.Root() != clean(path) || at.MainCheckout() != clean(dir) || at.CommonDir() != r.CommonDir() || at.Name() != "proj" {
		t.Fatalf("root %q main %q common %q name %q", at.Root(), at.MainCheckout(), at.CommonDir(), at.Name())
	}
	tr, un, err := at.Dirty("")
	if err != nil || !slices.Equal(tr, []string{"a.txt"}) || !slices.Equal(un, []string{"new.txt"}) {
		t.Fatalf("dirty in run checkout: %v %v %v", tr, un, err)
	}
	tr, un, _ = r.Dirty("")
	if len(tr) != 0 || !slices.Equal(un, []string{"main-only.txt"}) {
		t.Fatalf("dirty in main checkout: %v %v", tr, un)
	}
	if ok, err := at.IsMainCheckout(); err != nil || ok {
		t.Fatalf("run checkout counted as main: %v %v", ok, err)
	}
	if b, _ := at.Branch(); b != "feat/x" {
		t.Fatalf("branch %q", b)
	}

	// The git work happens in dir: a reset there leaves the main checkout alone.
	run(t, path, "checkout", "--", "a.txt")
	c := commit(t, path, "c.txt", "c\n")
	if h, _ := at.Head("HEAD"); h != c {
		t.Fatalf("head %q, want %q", h, c)
	}
	mainHead, _ := r.Head("HEAD")
	if err := at.ResetHard("HEAD~1"); err != nil {
		t.Fatal(err)
	}
	if h, _ := at.Head("HEAD"); h == c {
		t.Fatal("reset did not move the run checkout")
	}
	if h, _ := r.Head("HEAD"); h != mainHead {
		t.Fatalf("main checkout moved %s -> %s", mainHead, h)
	}
	if b, _ := r.Branch(); b != "feat/p" {
		t.Fatalf("main checkout switched to %q", b)
	}
}
