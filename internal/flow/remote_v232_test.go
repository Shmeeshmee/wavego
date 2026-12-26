package flow

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
)

// TestCreateChecksTheRemoteBranches (v2.32 SPEC S7): on a real remote, a foreign feat/<prefix> refuses the flow
// and its dry run, a branch the run would only move forward does not, and an unreachable remote warns.
func TestCreateChecksTheRemoteBranches(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	h := newHarness(t)
	t.Setenv("HOME", h.home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(h.home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR", "GIT_COMMITTER"} {
		t.Setenv(k+"_NAME", "t")
		t.Setenv(k+"_EMAIL", "t@example.com")
	}
	git := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	remote, other := filepath.Join(t.TempDir(), "remote.git"), filepath.Join(t.TempDir(), "other")
	git(h.root, "init", "--quiet", "--initial-branch=main")
	git(h.root, "commit", "--quiet", "--allow-empty", "-m", "first")
	git(h.root, "init", "--quiet", "--bare", "--initial-branch=main", remote)
	git(h.root, "remote", "add", "origin", remote)
	git(h.root, "push", "--quiet", "origin", "main", "main:feat/pown")
	git(h.root, "clone", "--quiet", remote, other)
	git(other, "commit", "--quiet", "--allow-empty", "-m", "theirs")
	git(other, "push", "--quiet", "origin", "HEAD:refs/heads/feat/ptaken")

	repo, err := gitx.Open(h.root)
	if err != nil {
		t.Fatal(err)
	}
	h.plan("own", "pown", "x/")
	h.plan("taken", "ptaken", "y/")
	var out bytes.Buffer
	d := h.deps()
	d.Repo, d.Runner, d.Out = repo, core.ExecRunner{}, &out

	for _, dry := range []bool{false, true} {
		got, err := Create(context.Background(), d, CreateIn{Repo: h.root, Plans: []string{"own", "taken"}, DryRun: dry})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Problems) != 1 || !strings.Contains(got.Problems[0], "plan taken: the remote has a branch feat/ptaken already") ||
			!strings.Contains(got.Problems[0], "give the plan another `# prefix:`, or rename the remote branch") {
			t.Errorf("dry run %t: %q", dry, got.Problems)
		}
	}
	assertNothingWritten(t, h, "")

	// Merged into the remote's main by somebody else: no clash, though nothing here knows of the merge yet.
	git(other, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	if got, err := Create(context.Background(), d, CreateIn{Repo: h.root, Plans: []string{"own", "taken"}, DryRun: true}); err != nil || len(got.Problems) > 0 {
		t.Errorf("a merged branch: %v %q", err, got.Problems)
	}

	if err := os.Rename(remote, remote+".away"); err != nil {
		t.Fatal(err)
	}
	got, err := Create(context.Background(), d, CreateIn{Repo: h.root, Plans: []string{"own", "taken"}, DryRun: true})
	if err != nil || len(got.Problems) > 0 {
		t.Errorf("unreachable: %v %q", err, got.Problems)
	}
	if n := strings.Count(out.String(), "the remote could not be read"); n != 1 {
		t.Errorf("%d warnings:\n%s", n, out.String())
	}
}
