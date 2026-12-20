package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSyncCommand runs `wavego sync` in a clone a commit behind its bare remote, on a feature branch: it moves
// to main and pulls the commit; a dirty folder is refused with a non-zero exit.
func TestSyncCommand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(tmp, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("WAVEGO_CONFIG", filepath.Join(tmp, "none.toml"))
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@example.invalid")
	}
	bare, alt, clone := filepath.Join(tmp, "r.git"), filepath.Join(tmp, "alt"), filepath.Join(tmp, "proj")
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	commit := func(body string) {
		if err := os.WriteFile(filepath.Join(alt, "a.txt"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		git(alt, "add", "a.txt")
		git(alt, "commit", "-q", "-m", body)
		git(alt, "push", "-q", "origin", "main")
	}
	git(tmp, "init", "-q", "--bare", "-b", "main", bare)
	git(tmp, "clone", "-q", bare, alt)
	commit("one")
	git(tmp, "clone", "-q", bare, clone)
	git(clone, "switch", "-q", "-c", "feat/x")
	commit("two")

	t.Chdir(clone)
	out, errOut, code := run(t, "sync")
	if code != 0 || !strings.Contains(out, "off feat/x to main") || !strings.Contains(out, "pulled 1 commit") {
		t.Fatalf("sync: exit %d\n%s%s", code, out, errOut)
	}
	out, errOut, code = run(t, "sync", "--branch", "main")
	if code != 0 || !strings.Contains(out, "already on main") {
		t.Fatalf("again: exit %d\n%s%s", code, out, errOut)
	}
	if err := os.WriteFile(filepath.Join(clone, "new.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := run(t, "sync"); code == 0 || !strings.Contains(errOut, "new.txt") || !strings.Contains(errOut, "refused") {
		t.Fatalf("dirty: exit %d %s", code, errOut)
	}
}
