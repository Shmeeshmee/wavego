package gitx

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// isolate keeps git and wavego away from the real home directory and the user's git configuration.
func isolate(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("WAVEGO_HOME", filepath.Join(tmp, "wavego"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	return tmp
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir, file, content string) string {
	t.Helper()
	write(t, filepath.Join(dir, file), content)
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-q", "-m", "change "+file)
	return run(t, dir, "rev-parse", "--short", "HEAD")
}

// newRepo makes <tmp>/proj on branch feat/p with one commit and opens it.
func newRepo(t *testing.T) (string, core.Repo) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tmp := isolate(t)
	dir := filepath.Join(tmp, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "init", "-q", "-b", "main")
	commit(t, dir, "a.txt", "a\n")
	run(t, dir, "checkout", "-q", "-b", "feat/p")
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, r
}

func TestOpenNames(t *testing.T) {
	dir, r := newRepo(t)
	if r.Name() != "proj" || r.Root() != clean(dir) || r.CommonDir() != clean(filepath.Join(dir, ".git")) {
		t.Fatalf("name %q root %q common %q", r.Name(), r.Root(), r.CommonDir())
	}
	if got, want := r.WorktreePath("p", "1.3"), filepath.Join(filepath.Dir(clean(dir)), "proj-p-1.3"); got != want {
		t.Fatalf("worktree path %q, want %q", got, want)
	}
	if got := r.WorktreeBranch("p", "1.3"); got != "wt/p/1.3" {
		t.Fatalf("worktree branch %q", got)
	}
	if _, err := Open(t.TempDir()); err == nil {
		t.Fatal("Open outside a repository succeeded")
	}
}

func TestMainCheckoutAgainstWorktree(t *testing.T) {
	_, r := newRepo(t)
	if ok, err := r.IsMainCheckout(); err != nil || !ok {
		t.Fatalf("main checkout: %v %v", ok, err)
	}
	path, _, err := r.EnsureWorktree("p", "1.1", "feat/p")
	if err != nil {
		t.Fatal(err)
	}
	w, err := Open(filepath.Join(path))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := w.IsMainCheckout(); err != nil || ok {
		t.Fatalf("worktree counted as main checkout: %v %v", ok, err)
	}
	if w.Name() != "proj" || w.CommonDir() != r.CommonDir() || w.Root() != clean(path) {
		t.Fatalf("worktree name %q common %q root %q", w.Name(), w.CommonDir(), w.Root())
	}
	if w.WorktreePath("p", "1.1") != r.WorktreePath("p", "1.1") {
		t.Fatal("worktree paths differ between main checkout and worktree")
	}
	if b, _ := w.Branch(); b != "wt/p/1.1" {
		t.Fatalf("worktree branch %q", b)
	}
}

func TestEnsureWorktree(t *testing.T) {
	dir, r := newRepo(t)
	base, _ := r.Head("HEAD")
	path, created, err := r.EnsureWorktree("p", "1.2", "feat/p")
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	if !r.IsWorktree(path) {
		t.Fatal("new worktree not recognised")
	}
	if got := run(t, path, "rev-parse", "--short", "HEAD"); got != base {
		t.Fatalf("worktree at %s, want %s", got, base)
	}

	again, created, err := r.EnsureWorktree("p", "1.2", "feat/p")
	if err != nil || created || again != path {
		t.Fatalf("reuse: %q %v %v", again, created, err)
	}

	// Deleted by hand: the branch is reused and the folder is made again.
	commit(t, path, "b.txt", "b\n")
	tip := run(t, path, "rev-parse", "--short", "HEAD")
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.EnsureWorktree("p", "1.2", "feat/p"); err != nil || !created {
		t.Fatalf("re-create: %v %v", created, err)
	}
	if got := run(t, path, "rev-parse", "--short", "HEAD"); got != tip {
		t.Fatalf("re-created worktree at %s, want the branch tip %s", got, tip)
	}

	// A plain folder in the way is refused and left alone.
	foreign := r.WorktreePath("p", "1.4")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(foreign, "keep.txt"), "x")
	if _, _, err := r.EnsureWorktree("p", "1.4", "feat/p"); err == nil || !strings.Contains(err.Error(), "not a worktree") {
		t.Fatalf("foreign folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(foreign, "keep.txt")); err != nil {
		t.Fatal("foreign folder was touched")
	}

	if r.IsWorktree(dir) {
		t.Fatal("main checkout counted as a worktree")
	}
	if r.IsWorktree(filepath.Join(path, "missing")) || r.IsWorktree(t.TempDir()) {
		t.Fatal("non-worktree folder counted as a worktree")
	}
}

func TestInspect(t *testing.T) {
	_, r := newRepo(t)
	base, _ := r.Head("HEAD")

	v, err := r.Inspect("p", "1.1", base)
	if err != nil || v.Ready || v.Stage != core.StageWorktree || !strings.Contains(v.Reason, "missing") {
		t.Fatalf("missing worktree: %+v %v", v, err)
	}

	path, _, err := r.EnsureWorktree("p", "1.1", base)
	if err != nil {
		t.Fatal(err)
	}
	v, err = r.Inspect("p", "1.1", base)
	if err != nil || v.Ready || v.Stage != core.StageVerify || !strings.Contains(v.Reason, "no commit beyond the base "+base) {
		t.Fatalf("no commit: %+v %v", v, err)
	}

	tip := commit(t, path, "b.txt", "b\n")
	v, err = r.Inspect("p", "1.1", base)
	if err != nil || !v.Ready || v.Commit != tip || v.Reason != "" || v.Stage != "" {
		t.Fatalf("ready: %+v %v", v, err)
	}

	write(t, filepath.Join(path, "a.txt"), "changed\n")
	write(t, filepath.Join(path, "new1.txt"), "n\n")
	write(t, filepath.Join(path, "new2.txt"), "n\n")
	v, err = r.Inspect("p", "1.1", base)
	if err != nil || v.Ready || v.Stage != core.StageVerify || !strings.Contains(v.Reason, "dirty: 3 uncommitted files") {
		t.Fatalf("dirty: %+v %v", v, err)
	}
	run(t, path, "checkout", "-q", "--", "a.txt")
	run(t, path, "clean", "-q", "-f")

	run(t, path, "checkout", "-q", "-b", "other")
	v, err = r.Inspect("p", "1.1", base)
	if err != nil || v.Ready || v.Stage != core.StageVerify || !strings.Contains(v.Reason, "on branch other, not wt/p/1.1") {
		t.Fatalf("wrong branch: %+v %v", v, err)
	}
	run(t, path, "checkout", "-q", "--detach")
	v, err = r.Inspect("p", "1.1", base)
	if err != nil || v.Ready || !strings.Contains(v.Reason, "detached HEAD") {
		t.Fatalf("detached: %+v %v", v, err)
	}
}

func TestDirty(t *testing.T) {
	dir, r := newRepo(t)
	commit(t, dir, "b.txt", "b\n")
	if tr, un, err := r.Dirty(""); err != nil || len(tr) != 0 || len(un) != 0 {
		t.Fatalf("clean: %v %v %v", tr, un, err)
	}
	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	run(t, dir, "mv", "b.txt", "c.txt")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "sub", "u.txt"), "u\n")
	write(t, filepath.Join(dir, ".gitignore"), "ignored.txt\n")
	write(t, filepath.Join(dir, "ignored.txt"), "i\n")
	tr, un, err := r.Dirty(dir)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(tr)
	slices.Sort(un)
	if !slices.Equal(tr, []string{"a.txt", "c.txt"}) || !slices.Equal(un, []string{".gitignore", "sub/u.txt"}) {
		t.Fatalf("tracked %v untracked %v", tr, un)
	}
}

func TestHeadBranchLogContainsSetBranch(t *testing.T) {
	dir, r := newRepo(t)
	first, _ := r.Head("HEAD")
	second := commit(t, dir, "b.txt", "b\n")
	third := commit(t, dir, "c.txt", "c\n")
	if b, err := r.Branch(); err != nil || b != "feat/p" {
		t.Fatalf("branch %q %v", b, err)
	}
	if h, err := r.Head("feat/p"); err != nil || h != third {
		t.Fatalf("head %q %v", h, err)
	}
	if _, err := r.Head("nope"); err == nil {
		t.Fatal("Head of a missing ref succeeded")
	}
	lines, err := r.Log(first, "HEAD")
	if err != nil || len(lines) != 2 || !strings.HasPrefix(lines[0], third) || !strings.HasPrefix(lines[1], second) {
		t.Fatalf("log %v %v", lines, err)
	}
	if !r.Contains("HEAD", first) || r.Contains(first, third) {
		t.Fatal("Contains wrong")
	}
	if err := r.SetBranch("saved", second); err != nil {
		t.Fatal(err)
	}
	if h, _ := r.Head("saved"); h != second {
		t.Fatalf("saved at %s", h)
	}
	if err := r.SetBranch("feat/p", first); err == nil {
		t.Fatal("SetBranch moved the checked-out branch")
	}
	run(t, dir, "checkout", "-q", "--detach")
	if b, err := r.Branch(); err != nil || b != "" {
		t.Fatalf("detached branch %q %v", b, err)
	}
}

func TestResetHardAndAbortMerge(t *testing.T) {
	dir, r := newRepo(t)
	base, _ := r.Head("HEAD")
	run(t, dir, "checkout", "-q", "-b", "side")
	commit(t, dir, "a.txt", "side\n")
	run(t, dir, "checkout", "-q", "feat/p")
	commit(t, dir, "a.txt", "feat\n")
	if r.MergeInProgress() {
		t.Fatal("merge in progress before merging")
	}
	cmd := exec.Command("git", "merge", "-q", "side")
	cmd.Dir = dir
	if err := cmd.Run(); err == nil {
		t.Fatal("expected a conflict")
	}
	if !r.MergeInProgress() {
		t.Fatal("conflicted merge not seen")
	}
	if err := r.AbortMerge(); err != nil {
		t.Fatal(err)
	}
	if r.MergeInProgress() {
		t.Fatal("merge still in progress")
	}

	write(t, filepath.Join(dir, "untracked.txt"), "u\n")
	if err := r.ResetHard(base); err != nil {
		t.Fatal(err)
	}
	if h, _ := r.Head("HEAD"); h != base {
		t.Fatalf("head %s, want %s", h, base)
	}
	if b, _ := r.Branch(); b != "feat/p" {
		t.Fatalf("branch %q after reset", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "untracked.txt")); err != nil {
		t.Fatal("reset removed an untracked file")
	}

	// Each runs exactly one git command, and only that one.
	f := fakeRepo(t)
	if err := f.r.ResetHard("abc123"); err != nil {
		t.Fatal(err)
	}
	if err := f.r.AbortMerge(); err != nil {
		t.Fatal(err)
	}
	if got := f.fr.Lines()[1:]; !slices.Equal(got, []string{"git reset --hard abc123", "git merge --abort"}) {
		t.Fatalf("calls %q", got)
	}
}

type fake struct {
	fr *core.FakeRunner
	r  core.Repo
}

// fakeRepo opens a repository at /w/proj through a FakeRunner.
func fakeRepo(t *testing.T) fake {
	t.Helper()
	fr := &core.FakeRunner{}
	fr.On("git rev-parse --path-format=absolute --show-toplevel --git-common-dir", core.Response{Stdout: "/w/proj\n/w/proj/.git\n"})
	r, err := OpenWith("/w/proj", fr)
	if err != nil {
		t.Fatal(err)
	}
	return fake{fr, r}
}

func TestPushNeverForces(t *testing.T) {
	f := fakeRepo(t)
	f.fr.On("git remote", core.Response{Stdout: "backup\norigin\n"})
	if !f.r.HasRemote() {
		t.Fatal("remote not seen")
	}
	if err := f.r.Push("feat/p"); err != nil {
		t.Fatal(err)
	}
	var push string
	for _, l := range f.fr.Lines() {
		if strings.HasPrefix(l, "git push") {
			push = l
		}
	}
	if push != "git push --set-upstream origin refs/heads/feat/p:refs/heads/feat/p" {
		t.Fatalf("push %q", push)
	}
	for _, a := range strings.Fields(push) {
		if a == "-f" || strings.HasPrefix(a, "--force") || strings.HasPrefix(a, "+") {
			t.Fatalf("push forces: %q", push)
		}
	}

	f.fr.On("git push", core.Response{Exit: 1, Stderr: "rejected (non-fast-forward)"})
	if err := f.r.Push("feat/p"); err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("rejected push: %v", err)
	}

	g := fakeRepo(t)
	if g.r.HasRemote() {
		t.Fatal("remote seen where there is none")
	}
	if err := g.r.Push("feat/p"); err == nil {
		t.Fatal("push without a remote succeeded")
	}
}

func TestPushToLocalRemote(t *testing.T) {
	dir, r := newRepo(t)
	remote := filepath.Join(filepath.Dir(dir), "remote.git")
	run(t, filepath.Dir(dir), "init", "-q", "--bare", remote)
	if r.HasRemote() {
		t.Fatal("remote before adding one")
	}
	run(t, dir, "remote", "add", "origin", remote)
	if err := r.Push("feat/p"); err != nil {
		t.Fatal(err)
	}
	head, _ := r.Head("HEAD")
	if got := run(t, remote, "rev-parse", "--short", "feat/p"); got != head {
		t.Fatalf("remote at %s, want %s", got, head)
	}
}

func TestWaveWorktrees(t *testing.T) {
	dir, r := newRepo(t)
	a, _, err := r.EnsureWorktree("p", "1.1", "feat/p")
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := r.EnsureWorktree("q", "2.1", "feat/p")
	if err != nil {
		t.Fatal(err)
	}
	run(t, dir, "worktree", "add", "-q", "-b", "other", filepath.Join(filepath.Dir(dir), "proj-other"))

	// Another repository with a wt/ worktree of its own.
	odir := filepath.Join(filepath.Dir(dir), "else")
	if err := os.MkdirAll(odir, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, odir, "init", "-q", "-b", "main")
	commit(t, odir, "x.txt", "x\n")
	run(t, odir, "worktree", "add", "-q", "-b", "wt/p/1.1", filepath.Join(filepath.Dir(dir), "else-p-1.1"))

	got, err := r.WaveWorktrees()
	if err != nil {
		t.Fatal(err)
	}
	for i := range got {
		got[i] = clean(got[i])
	}
	slices.Sort(got)
	want := []string{clean(a), clean(b)}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("wave worktrees %v, want %v", got, want)
	}

	if err := r.RemoveWorktree(a); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Fatal("worktree folder still there")
	}
	if _, err := r.Head("wt/p/1.1"); err != nil {
		t.Fatal("RemoveWorktree deleted the branch")
	}
	write(t, filepath.Join(b, "dirty.txt"), "d\n")
	if err := r.RemoveWorktree(b); err == nil {
		t.Fatal("removed a worktree with uncommitted files")
	}
	if _, err := os.Stat(filepath.Join(b, "dirty.txt")); err != nil {
		t.Fatal("dirty worktree lost its file")
	}
}

func TestSwitchMergeBranchExists(t *testing.T) {
	dir, r := newRepo(t)
	if !r.BranchExists("main") || !r.BranchExists("feat/p") {
		t.Fatal("existing branches not seen")
	}
	if r.BranchExists("nope") || r.BranchExists("") {
		t.Fatal("missing branch seen")
	}

	// Switch refuses a dirty tree, tracked or untracked, and leaves the branch alone.
	write(t, filepath.Join(dir, "a.txt"), "changed\n")
	if err := r.Switch("main"); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("switch with a changed file: %v", err)
	}
	run(t, dir, "checkout", "--", "a.txt")
	write(t, filepath.Join(dir, "new.txt"), "n\n")
	if err := r.Switch("main"); err == nil {
		t.Fatal("switch with an untracked file")
	}
	if b, _ := r.Branch(); b != "feat/p" {
		t.Fatalf("branch %q after a refused switch", b)
	}
	if err := os.Remove(filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal(err)
	}
	if err := r.Switch("main"); err != nil {
		t.Fatal(err)
	}
	if b, _ := r.Branch(); b != "main" {
		t.Fatalf("branch %q after switch", b)
	}
	if err := r.Switch("nope"); err == nil {
		t.Fatal("switch to a missing branch")
	}

	// A clean merge makes a merge commit even when a fast-forward was possible.
	run(t, dir, "checkout", "-q", "-b", "side")
	commit(t, dir, "b.txt", "b\n")
	run(t, dir, "checkout", "-q", "main")
	if err := r.Merge("side", "merge side"); err != nil {
		t.Fatal(err)
	}
	if parents := strings.Fields(run(t, dir, "log", "-1", "--format=%P")); len(parents) != 2 {
		t.Fatalf("parents %q: not a merge commit", parents)
	}
	if msg := run(t, dir, "log", "-1", "--format=%s"); msg != "merge side" {
		t.Fatalf("message %q", msg)
	}

	// A conflicting merge returns an error and leaves no merge in progress.
	run(t, dir, "checkout", "-q", "-b", "other")
	commit(t, dir, "a.txt", "other\n")
	run(t, dir, "checkout", "-q", "main")
	commit(t, dir, "a.txt", "main\n")
	head, _ := r.Head("HEAD")
	if err := r.Merge("other", "merge other"); err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("conflicting merge: %v", err)
	}
	if r.MergeInProgress() {
		t.Fatal("merge left in progress")
	}
	if h, _ := r.Head("HEAD"); h != head {
		t.Fatalf("head moved to %s", h)
	}
	if tr, un, _ := r.Dirty(""); len(tr)+len(un) > 0 {
		t.Fatalf("dirty after an aborted merge: %v %v", tr, un)
	}
}
