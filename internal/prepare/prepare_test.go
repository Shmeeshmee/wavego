package prepare

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/store"
)

const runTSV = "# prefix: demo\n# title: the demo plan\n# batch: 1.1\n# package\ttickets\ttitle\thold\n1.1\t-\tOne\t-\n"

// recorder runs commands for real and records each one.
type recorder struct {
	mu    sync.Mutex
	calls []string
	dirs  []string // the folder of each call
}

func (r *recorder) Run(ctx context.Context, dir, name string, args ...string) (string, string, int, error) {
	r.mu.Lock()
	r.calls = append(r.calls, name+" "+strings.Join(args, " "))
	r.dirs = append(r.dirs, dir)
	r.mu.Unlock()
	return core.ExecRunner{}.Run(ctx, dir, name, args...)
}

// mutating returns the commands that change a branch, an index or a checkout.
func (r *recorder) mutating() []string {
	var out []string
	for _, c := range r.calls {
		for _, w := range []string{"git switch", "git branch", "git add", "git commit", "git worktree add"} {
			if strings.HasPrefix(c, w+" ") {
				out = append(out, c)
			}
		}
	}
	return out
}

type fixture struct {
	t    *testing.T
	root string
	st   core.Store
	rec  *recorder
}

func setup(t *testing.T) *fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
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
	f := &fixture{t: t, root: filepath.Join(tmp, "example-app"), rec: &recorder{}}
	if err := os.MkdirAll(f.root, 0o755); err != nil {
		t.Fatal(err)
	}
	f.git("init", "--quiet", "-b", "main")
	f.write("README.md", "hello\n")
	f.git("add", "README.md")
	f.git("commit", "--quiet", "-m", "first")
	st, err := store.Open(filepath.Join(tmp, "wavego"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f.st = st
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	return f.gitAt(f.root, args...)
}

// gitAt runs git in dir.
func (f *fixture) gitAt(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(rel, body string) {
	f.t.Helper()
	p := filepath.Join(f.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) writePlan() {
	f.write("docs/demo/RUN.tsv", runTSV)
	f.write("docs/demo/SPEC.md", "# Spec\n")
}

// runCheckout is where the run checkout of the demo plan goes.
func (f *fixture) runCheckout() string { return f.root + "-demo-run" }

func (f *fixture) do(dryRun bool) (Result, error) {
	f.t.Helper()
	return f.doFrom(f.root, dryRun)
}

// doFrom prepares with the Repo opened in dir.
func (f *fixture) doFrom(dir string, dryRun bool) (Result, error) {
	f.t.Helper()
	repo, err := gitx.OpenWith(dir, f.rec)
	if err != nil {
		f.t.Fatal(err)
	}
	return Do(f.rec, repo, f.st, "docs/demo", dryRun)
}

// mainState is everything of the main checkout a prepare must leave as it was: its branch, head and status.
func (f *fixture) mainState() string {
	branch, _ := exec.Command("git", "-C", f.root, "symbolic-ref", "--quiet", "HEAD").Output()
	return strings.Join([]string{
		f.git("rev-parse", "HEAD"),
		string(branch),
		f.git("status", "--porcelain=v1", "--untracked-files=all"),
	}, "\n")
}

// state is everything a refusal or a dry run must leave as it was: the main checkout, the branches and the
// worktrees.
func (f *fixture) state() string {
	return strings.Join([]string{
		f.mainState(),
		f.git("for-each-ref", "--format=%(refname) %(objectname)", "refs/heads"),
		f.git("worktree", "list", "--porcelain"),
	}, "\n")
}

// forbidden fails on a git command prepare never runs, and on any command that changes the main checkout.
func (f *fixture) forbidden() {
	f.t.Helper()
	for i, c := range f.rec.calls {
		for _, w := range []string{"git stash", "git reset", "git clean", "git checkout", "git push", "git merge", "git rebase", "git switch"} {
			if strings.HasPrefix(c, w) {
				f.t.Errorf("command %q", c)
			}
		}
		if f.rec.dirs[i] == f.root {
			for _, w := range []string{"git add", "git commit", "git branch"} {
				if strings.HasPrefix(c, w+" ") {
					f.t.Errorf("command %q in the main checkout", c)
				}
			}
		}
	}
}

func isUsage(err error) bool {
	var ue *core.UsageError
	return errors.As(err, &ue)
}

// TestPlanCommittedInTheRunCheckout: an untracked plan folder in a main checkout that is on another branch and
// has other changes is committed alone on the feature branch, made from the base, in the run checkout; the main
// checkout keeps its branch, head and status; a second prepare finds it committed and does nothing.
func TestPlanCommittedInTheRunCheckout(t *testing.T) {
	f := setup(t)
	baseHead := f.git("rev-parse", "HEAD")
	f.git("switch", "--quiet", "--create", "other")
	f.write("other.txt", "x\n")
	f.git("add", "other.txt")
	f.git("commit", "--quiet", "-m", "other work")
	f.write("README.md", "changed\n")
	f.write("notes.txt", "mine\n")
	f.write("staged.txt", "staged\n")
	f.git("add", "staged.txt")
	f.writePlan()
	before := f.mainState()

	res, err := f.do(false)
	if err != nil {
		t.Fatal(err)
	}
	rc := f.runCheckout()
	if res.Branch != "feat/demo" || res.From != "main" || !res.Created || res.Commit == "" || res.Shared ||
		!res.CheckoutCreated || res.Checkout != rc || res.Main != f.root {
		t.Fatalf("result %+v", res)
	}
	if got := f.mainState(); got != before {
		t.Fatalf("main checkout changed:\n%s\nwant\n%s", got, before)
	}
	if got := f.gitAt(rc, "branch", "--show-current"); got != "feat/demo" {
		t.Fatalf("run checkout on %s", got)
	}
	if got := f.gitAt(rc, "rev-parse", "HEAD^"); got != baseHead {
		t.Fatalf("plan commit on %s, want the base %s", got, baseHead)
	}
	if files := f.gitAt(rc, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"); files != "docs/demo/RUN.tsv\ndocs/demo/SPEC.md" {
		t.Fatalf("commit holds %q", files)
	}
	if want := []string{"docs/demo/RUN.tsv", "docs/demo/SPEC.md"}; !reflect.DeepEqual(res.Plan, want) {
		t.Fatalf("plan %v", res.Plan)
	}
	if msg := f.gitAt(rc, "log", "-1", "--format=%s"); msg != "demo(plan): the demo plan" {
		t.Fatalf("message %q", msg)
	}
	if !strings.HasPrefix(f.gitAt(rc, "rev-parse", "HEAD"), res.Commit) {
		t.Fatalf("commit %s is not the run checkout's HEAD", res.Commit)
	}
	if s := f.gitAt(rc, "status", "--porcelain", "--untracked-files=all"); s != "" {
		t.Fatalf("run checkout left dirty: %s", s)
	}
	line := res.Line(false)
	for _, want := range []string{"created feat/demo from main", "new run checkout " + rc, "committed 2 plan files as " + res.Commit, "your folder " + f.root + " is unchanged"} {
		if !strings.Contains(line, want) {
			t.Errorf("line %q lacks %q", line, want)
		}
	}
	f.forbidden()

	// A second prepare, even from the run checkout, finds the plan committed and does nothing.
	f.rec.calls, f.rec.dirs = nil, nil
	head := f.gitAt(rc, "rev-parse", "HEAD")
	for _, from := range []string{f.root, rc} {
		res, err := f.doFrom(from, false)
		if err != nil || res.Commit != "" || len(res.Plan) != 0 || res.Created || res.CheckoutCreated || res.Checkout != rc {
			t.Fatalf("again from %s: %+v %v", from, res, err)
		}
		if line := res.Line(false); !strings.Contains(line, "on feat/demo in the run checkout") || !strings.Contains(line, "nothing to commit") {
			t.Errorf("line %q", line)
		}
	}
	if len(f.rec.mutating()) > 0 || f.gitAt(rc, "rev-parse", "HEAD") != head || f.mainState() != before {
		t.Fatalf("second prepare changed something: %v", f.rec.mutating())
	}
}

func TestModifiedTrackedPlan(t *testing.T) {
	f := setup(t)
	f.writePlan()
	f.git("add", "docs")
	f.git("commit", "--quiet", "-m", "plan")
	f.write("docs/demo/SPEC.md", "# Spec\nmore\n")
	before := f.mainState()
	res, err := f.do(false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || res.Commit == "" || !reflect.DeepEqual(res.Plan, []string{"docs/demo/SPEC.md"}) {
		t.Fatalf("result %+v", res)
	}
	if files := f.gitAt(f.runCheckout(), "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"); files != "docs/demo/SPEC.md" {
		t.Fatalf("commit holds %q", files)
	}
	if f.mainState() != before {
		t.Fatal("main checkout changed")
	}
	f.forbidden()
}

// TestExistingBranchKeptAndFileRemoved: an existing feature branch is used as it is, and a plan file it has
// that the main checkout's folder no longer has is removed by the plan commit.
func TestExistingBranchKeptAndFileRemoved(t *testing.T) {
	f := setup(t)
	f.git("switch", "--quiet", "--create", "feat/demo")
	f.writePlan()
	f.write("docs/demo/OLD.md", "old\n")
	f.git("add", "docs")
	f.git("commit", "--quiet", "-m", "plan")
	tip := f.git("rev-parse", "HEAD")
	f.git("switch", "--quiet", "main")
	f.writePlan() // the main checkout's copy, without OLD.md
	res, err := f.do(false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Created || res.From != "" || !reflect.DeepEqual(res.Plan, []string{"docs/demo/OLD.md"}) {
		t.Fatalf("result %+v", res)
	}
	rc := f.runCheckout()
	if got := f.gitAt(rc, "rev-parse", "HEAD^"); got != tip {
		t.Fatalf("plan commit on %s, want the branch tip %s", got, tip)
	}
	if _, err := os.Stat(filepath.Join(rc, "docs", "demo", "OLD.md")); !os.IsNotExist(err) {
		t.Fatalf("OLD.md is still there: %v", err)
	}
	f.forbidden()
}

// TestSharedMainCheckout: the branch checked out in the clean main checkout makes it the run checkout.
func TestSharedMainCheckout(t *testing.T) {
	f := setup(t)
	f.git("switch", "--quiet", "--create", "feat/demo")
	f.writePlan()
	res, err := f.do(false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Shared || res.Checkout != f.root || res.Commit == "" || len(res.Plan) != 2 {
		t.Fatalf("result %+v", res)
	}
	if _, err := os.Stat(f.runCheckout()); !os.IsNotExist(err) {
		t.Fatalf("a run checkout was made: %v", err)
	}
	if s := f.git("status", "--porcelain"); s != "" || f.git("log", "-1", "--format=%s") != "demo(plan): the demo plan" {
		t.Fatalf("status %q", s)
	}
	if line := res.Line(false); !strings.Contains(line, "checked out in your folder "+f.root+", where the run works") || strings.Contains(line, "unchanged") {
		t.Errorf("line %q", line)
	}
}

func TestCheckedOutElsewhereRefused(t *testing.T) {
	for name, arrange := range map[string]func(f *fixture) string{
		"main checkout with changes": func(f *fixture) string {
			f.git("switch", "--quiet", "--create", "feat/demo")
			f.write("notes.txt", "x\n")
			return "notes.txt"
		},
		"another worktree": func(f *fixture) string {
			other := f.root + "-elsewhere"
			f.git("worktree", "add", "--quiet", "-b", "feat/demo", other)
			return other
		},
		"a folder at the run checkout's path": func(f *fixture) string {
			if err := os.MkdirAll(f.runCheckout(), 0o755); err != nil {
				f.t.Fatal(err)
			}
			return f.runCheckout()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			want := arrange(f)
			f.writePlan()
			before := f.state()
			_, err := f.do(false)
			if !isUsage(err) || !strings.Contains(err.Error(), want) {
				t.Fatalf("err %v, want it to name %s", err, want)
			}
			if f.state() != before || len(f.rec.mutating()) > 0 {
				t.Fatalf("changed: %v", f.rec.mutating())
			}
		})
	}
}

// TestMergeInProgressInMainIsFine: the main checkout may be in any state, a merge included.
func TestMergeInProgressInMainIsFine(t *testing.T) {
	f := setup(t)
	f.git("switch", "--quiet", "-c", "side")
	f.write("README.md", "side\n")
	f.git("commit", "--quiet", "-am", "side")
	f.git("switch", "--quiet", "main")
	mainHead := f.git("rev-parse", "HEAD")
	f.git("switch", "--quiet", "-c", "work")
	f.write("README.md", "work\n")
	f.git("commit", "--quiet", "-am", "work")
	cmd := exec.Command("git", "merge", "--quiet", "side")
	cmd.Dir = f.root
	_ = cmd.Run() // conflicts, leaving the merge in progress
	if _, err := os.Stat(filepath.Join(f.root, ".git", "MERGE_HEAD")); err != nil {
		t.Fatal("no merge in progress")
	}
	f.writePlan()
	before := f.mainState()
	res, err := f.do(false)
	if err != nil || res.Commit == "" {
		t.Fatalf("res %+v err %v", res, err)
	}
	if got := f.gitAt(f.runCheckout(), "rev-parse", "HEAD^"); got != mainHead {
		t.Fatalf("plan commit on %s, want main %s", got, mainHead)
	}
	if f.mainState() != before {
		t.Fatal("main checkout changed")
	}
	f.forbidden()
}

func TestUnfinishedRunRefused(t *testing.T) {
	f := setup(t)
	f.writePlan()
	run, err := f.st.CreateRun(core.RunMeta{Project: "example-app", Repo: f.root, PlanDir: "docs/demo", Prefix: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetActive(f.root, "demo", run.ID()); err != nil {
		t.Fatal(err)
	}
	before := f.state()
	_, err = f.do(false)
	if err == nil || !isUsage(err) || !strings.Contains(err.Error(), run.ID()) {
		t.Fatalf("err %v", err)
	}
	if f.state() != before || len(f.rec.mutating()) > 0 {
		t.Fatal("changed")
	}
}

func TestMissingBaseRefused(t *testing.T) {
	f := setup(t)
	f.write("docs/demo/RUN.tsv", "# prefix: demo\n# base: nowhere\n# batch: 1.1\n# package\ttickets\ttitle\thold\n1.1\t-\tOne\t-\n")
	before := f.state()
	_, err := f.do(false)
	if !isUsage(err) || !strings.Contains(err.Error(), "nowhere") {
		t.Fatalf("err %v", err)
	}
	if f.state() != before {
		t.Fatal("changed")
	}
}

// TestNothingToCommit: a plan committed on the base is on the new branch already; the run checkout is made.
func TestNothingToCommit(t *testing.T) {
	f := setup(t)
	f.writePlan()
	f.git("add", "docs")
	f.git("commit", "--quiet", "-m", "plan")
	head := f.git("rev-parse", "HEAD")
	res, err := f.do(false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit != "" || len(res.Plan) != 0 || !res.Created || !res.CheckoutCreated {
		t.Fatalf("result %+v", res)
	}
	if f.gitAt(f.runCheckout(), "rev-parse", "HEAD") != head || f.gitAt(f.runCheckout(), "branch", "--show-current") != "feat/demo" {
		t.Fatal("unexpected commit or branch")
	}
	if line := res.Line(false); !strings.Contains(line, "nothing to commit") {
		t.Fatalf("line %q", line)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	for name, arrange := range map[string]func(f *fixture){
		"new branch": func(f *fixture) {
			f.write("notes.txt", "x\n")
		},
		"existing branch with an old file": func(f *fixture) {
			f.git("switch", "--quiet", "--create", "feat/demo")
			f.write("docs/demo/OLD.md", "old\n")
			f.write("docs/demo/SPEC.md", "# Old spec\n")
			f.git("add", "docs")
			f.git("commit", "--quiet", "-m", "old plan")
			f.git("switch", "--quiet", "main")
			if err := os.RemoveAll(filepath.Join(f.root, "docs")); err != nil {
				f.t.Fatal(err)
			}
		},
		"existing run checkout": func(f *fixture) {
			f.git("worktree", "add", "--quiet", "-b", "feat/demo", f.runCheckout())
		},
	} {
		t.Run(name, func(t *testing.T) {
			dry := setup(t)
			arrange(dry)
			dry.writePlan()
			before := dry.state()
			got, err := dry.do(true)
			if err != nil {
				t.Fatal(err)
			}
			if dry.state() != before || len(dry.rec.mutating()) > 0 {
				t.Fatalf("dry run changed: %v", dry.rec.mutating())
			}
			dry.forbidden()

			real := setup(t)
			arrange(real)
			real.writePlan()
			want, err := real.do(false)
			if err != nil {
				t.Fatal(err)
			}
			want.Commit, want.Main, want.Checkout = "", got.Main, got.Checkout
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("dry run %+v, real %+v", got, want)
			}
			if line := got.Line(true); !strings.Contains(line, "dry run") || !strings.Contains(line, "feat/demo") || !strings.Contains(line, "would commit") {
				t.Fatalf("line %q", line)
			}
		})
	}
}

func TestMissingPlanRefused(t *testing.T) {
	f := setup(t)
	_, err := f.do(false)
	if err == nil || !isUsage(err) || !strings.Contains(err.Error(), "RUN.tsv") {
		t.Fatalf("err %v", err)
	}
}

func TestAbsolutePlanDir(t *testing.T) {
	f := setup(t)
	f.writePlan()
	repo, err := gitx.OpenWith(f.root, f.rec)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Do(f.rec, repo, f.st, filepath.Join(f.root, "docs", "demo"), false)
	if err != nil || len(res.Plan) != 2 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if _, err := Do(f.rec, repo, f.st, t.TempDir(), false); err == nil || !isUsage(err) {
		t.Fatalf("outside folder: %v", err)
	}
}

func TestLineWithoutCheckout(t *testing.T) {
	r := Result{Branch: "feat/demo", From: "main", Created: true, Plan: []string{"a"}}
	if got, want := r.Line(true), "prepare (dry run): created feat/demo from main; would commit 1 plan files"; got != want {
		t.Fatalf("line %q, want %q", got, want)
	}
}
