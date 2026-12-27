package gitx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteHeadAndCheck(t *testing.T) {
	dir, r := newRepo(t)
	if _, _, err := r.RemoteHead("feat/p"); err == nil {
		t.Error("no remote: want an error")
	}
	remote := filepath.Join(filepath.Dir(dir), "remote.git")
	run(t, filepath.Dir(dir), "init", "-q", "--bare", remote)
	run(t, dir, "remote", "add", "origin", remote)

	if c, ok, err := r.RemoteHead("feat/p"); c != "" || ok || err != nil {
		t.Errorf("empty remote: %q %t %v", c, ok, err)
	}
	// A longer name that ends the same is another branch.
	run(t, dir, "push", "-q", "origin", "HEAD:refs/heads/x/refs/heads/feat/p")
	if _, ok, err := r.RemoteHead("feat/p"); ok || err != nil {
		t.Errorf("another branch taken for feat/p: %t %v", ok, err)
	}
	run(t, dir, "push", "-q", "origin", "HEAD:refs/heads/feat/p")
	full := run(t, dir, "rev-parse", "HEAD")
	if c, ok, err := r.RemoteHead("feat/p"); c != full || !ok || err != nil {
		t.Errorf("pushed: %q %t %v, want %s", c, ok, err, full)
	}
	if w, err := CheckRemoteBranch(r, "feat/p", "HEAD"); w != "" || err != nil {
		t.Errorf("own push: %q %v", w, err)
	}

	// A commit this repository does not have.
	other := filepath.Join(filepath.Dir(dir), "other")
	run(t, filepath.Dir(dir), "clone", "-q", "--branch", "feat/p", remote, other)
	run(t, other, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "theirs")
	run(t, other, "push", "-q", "origin", "HEAD:refs/heads/feat/p")
	w, err := CheckRemoteBranch(r, "feat/p", "HEAD", "")
	if w != "" || err == nil || !strings.Contains(err.Error(), "give the plan another `# prefix:`, or rename the remote branch") {
		t.Errorf("foreign: %q %v", w, err)
	}

	if err := os.RemoveAll(remote); err != nil {
		t.Fatal(err)
	}
	if w, err := CheckRemoteBranch(r, "feat/p", "HEAD"); err != nil || !strings.Contains(w, "could not be read") {
		t.Errorf("unreachable: %q %v", w, err)
	}
}
