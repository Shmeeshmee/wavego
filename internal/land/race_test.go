package land

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// gitRun runs git in dir for the test's setup and fails the test when it fails.
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// TestFiveWorktreesAtOnceRealGit: five land worktrees made at the same time in one repository, then pushed
// and removed at the same time, all succeed, 20 times in a row (v1.7 SPEC §6). Real git, a bare remote on disk.
func TestFiveWorktreesAtOnceRealGit(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real git 20 times over (several seconds); the full set runs it")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "Example User")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "user@example.com")
	}
	for i := 1; i <= 20; i++ {
		t.Run(fmt.Sprintf("round %d", i), func(t *testing.T) { fiveAtOnce(t) })
		if t.Failed() {
			return
		}
	}
}

func fiveAtOnce(t *testing.T) {
	parent := t.TempDir()
	remote, root := filepath.Join(parent, "remote.git"), filepath.Join(parent, "example-app")
	gitRun(t, parent, "init", "--quiet", "--bare", "-b", "main", remote)
	gitRun(t, parent, "init", "--quiet", "-b", "main", root)
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("example\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, root, "add", "README.md")
	gitRun(t, root, "commit", "--quiet", "-m", "first")
	gitRun(t, root, "remote", "add", "origin", remote)
	gitRun(t, root, "push", "--quiet", "origin", "main")
	const n = 5
	for k := 1; k <= n; k++ {
		gitRun(t, root, "push", "--quiet", "origin", fmt.Sprintf("main:refs/heads/feat/demo-%d", k))
	}

	repo, err := gitx.OpenWith(root, core.ExecRunner{})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenWith(filepath.Join(parent, "home"), store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	run, err := st.CreateRun(core.RunMeta{Repo: root, Prefix: core.LandPrefix})
	if err != nil {
		t.Fatal(err)
	}
	r := &runner{d: Deps{Repo: repo, Runner: core.ExecRunner{}, Forge: forgetest.New(me), Out: &syncBuf{}},
		ctx: context.Background(), root: root, remote: "origin", run: run, results: map[int]string{}}

	xs := make([]*pr, n)
	for k := range xs {
		p := core.PullRequest{Number: k + 1, Head: fmt.Sprintf("feat/demo-%d", k+1), Base: "main"}
		xs[k] = &pr{r: r, p: p, id: core.LandPkg(p.Number), span: newSpan()}
	}
	all := func(fn func(x *pr) error) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make([]error, n)
		start := make(chan struct{})
		for k, x := range xs {
			wg.Add(1)
			go func(k int, x *pr) {
				defer wg.Done()
				<-start
				errs[k] = fn(x)
			}(k, x)
		}
		close(start)
		wg.Wait()
		for k, err := range errs {
			if err != nil {
				t.Fatalf("#%d: %v", k+1, err)
			}
		}
	}
	all(func(x *pr) error {
		_, _, err := x.worktree(false)
		return err
	})
	for _, x := range xs {
		if !repo.IsWorktree(x.wt) {
			t.Fatalf("#%d: %s is not a worktree", x.p.Number, x.wt)
		}
	}
	// Each worktree is detached at its branch's head and pushes to the branch by name; no local branch exists.
	for _, x := range xs {
		if b, _ := r.gitIn(x.wt, "branch", "--show-current"); b != "" {
			t.Fatalf("#%d: the worktree is on the branch %s; want it detached", x.p.Number, b)
		}
		if _, err := r.gitIn(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+x.p.Head); err == nil {
			t.Fatalf("#%d: a local branch %s was made", x.p.Number, x.p.Head)
		}
	}
	all(func(x *pr) error { return x.push() })
	all(func(x *pr) error { return r.inMain(func() error { return repo.RemoveWorktree(x.wt) }) })
	for _, x := range xs {
		if _, err := os.Stat(x.wt); !os.IsNotExist(err) {
			t.Fatalf("#%d: %s still there: %v", x.p.Number, x.wt, err)
		}
	}
}
