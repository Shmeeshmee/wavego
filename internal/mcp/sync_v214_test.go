package mcp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// syncRuns is a run store with no runs; wave_sync reads only Runs and OpenRun.
type syncRuns struct{ core.Store }

func (syncRuns) Runs(core.RunFilter) ([]core.RunSummary, error) { return nil, nil }

// syncClone makes a bare remote one commit ahead of a clone of it and returns the clone, on a feature branch.
func syncClone(t *testing.T) (clone string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("WAVEGO_HOME", filepath.Join(tmp, "wavego"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(tmp, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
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
	return clone
}

func TestWaveSync(t *testing.T) {
	clone := syncClone(t)
	s := newServer(Deps{AllowRepos: []string{clone}, Store: syncRuns{}})

	// Outside the allow list: refused, nothing done.
	other := filepath.Join(filepath.Dir(clone), "alt")
	if out, err := s.sync(context.Background(), SyncIn{Repo: other}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("outside the allow list: %q %v", out, err)
	}

	out, err := s.sync(context.Background(), SyncIn{Repo: clone})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "off feat/x to main") || !strings.Contains(out, "pulled 1 commit") {
		t.Fatalf("answer %q", out)
	}

	// A refusal comes back as the tool's error.
	if err := os.WriteFile(filepath.Join(clone, "new.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.sync(context.Background(), SyncIn{Repo: clone}); err == nil || !strings.Contains(err.Error(), "new.txt") {
		t.Fatalf("dirty: %v", err)
	}
}
