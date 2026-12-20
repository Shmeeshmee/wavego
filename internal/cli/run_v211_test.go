package cli

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/gitx"
)

// TestAtMainFromAWorktree: wavego started in a linked worktree works from the main checkout, which the git
// common dir names (v2.11 SPEC R2); opened in the main checkout, the repository is kept as it is.
func TestAtMainFromAWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	main, wt := filepath.Join(tmp, "proj"), filepath.Join(tmp, "proj-other")
	for _, args := range [][]string{{"init", "-q", "-b", "main", main},
		{"-C", main, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
		{"-C", main, "worktree", "add", "-q", "-b", "other", wt}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v %s", strings.Join(args, " "), err, out)
		}
	}
	for _, dir := range []string{main, wt} {
		repo, err := gitx.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		got := atMain(repo)
		if got.Root() != repo.MainCheckout() || filepath.Base(got.Root()) != "proj" {
			t.Errorf("opened in %s: root %s, main %s", dir, got.Root(), repo.MainCheckout())
		}
		if dir == main && got != repo {
			t.Error("the repository opened in the main checkout was replaced")
		}
		if b, _ := got.Branch(); b != "main" {
			t.Errorf("opened in %s: branch %q at the main checkout", dir, b)
		}
	}
}
