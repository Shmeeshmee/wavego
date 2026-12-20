package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPurgeCommand runs `wavego purge` in a fresh repository with an empty store: it reaches purge.Sweep, which
// finds nothing, and outside a repository it fails with a message.
func TestPurgeCommand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "proj")
	for _, d := range []string{home, repo} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("WAVEGO_CONFIG", filepath.Join(tmp, "none.toml"))
	t.Setenv("WAVEGO_CLAUDE_PROJECTS", filepath.Join(tmp, "claude-projects"))
	if out, err := exec.Command("git", "init", "-q", "-b", "main", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(repo)
	for _, args := range [][]string{{"purge", "--dry-run"}, {"purge"}} {
		out, errOut, code := run(t, args...)
		if code != 0 || !strings.Contains(out, "nothing to remove") {
			t.Fatalf("%v: exit %d\n%s%s", args, code, out, errOut)
		}
	}
	t.Chdir(tmp)
	if _, errOut, code := run(t, "purge", "--dry-run"); code == 0 || !strings.Contains(errOut, "repository") {
		t.Fatalf("outside a repository: exit %d %s", code, errOut)
	}
}
