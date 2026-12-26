package mcp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// gitRepo makes dir a git repository as far as the allow list sees: a .git folder.
func gitRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAllowed(t *testing.T) {
	parent := t.TempDir()
	repo := gitRepo(t, filepath.Join(parent, "example-app"))
	worktree := filepath.Join(parent, "example-wt")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: /x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(parent, "notes")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	deep := gitRepo(t, filepath.Join(plain, "inner"))
	cfg := config.MCP{AllowRepos: []string{"/seed/beta"}, AllowParents: []string{parent + "/"}}
	for _, c := range []struct {
		repo string
		want bool
	}{
		{"/seed/beta", true}, // listed: allowed even without .git
		{repo, true},         // a repository under a parent
		{repo + "/../example-app", true},
		{worktree, true}, // a .git file counts
		{plain, false},   // a folder that is not a repository
		{deep, false},    // not directly inside
		{parent, false},  // the parent itself
		{"", false},
		{"/seed/alpha", false},
	} {
		if got := Allowed(cfg, c.repo); got != c.want {
			t.Errorf("Allowed(%q) = %v, want %v", c.repo, got, c.want)
		}
	}
	if got := ReposUnder(parent); !slices.Equal(got, []string{normRepo(repo), normRepo(worktree)}) {
		t.Fatalf("ReposUnder %v", got)
	}
}

// TestToolCallSeesAChangedConfig shows that the server reads the config on every call: a repository added to
// the file after the server started is accepted by the next call, with no restart, and one taken out is
// refused again.
func TestToolCallSeesAChangedConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	path := filepath.Join(t.TempDir(), "config.toml")
	parent := t.TempDir()
	repo := gitRepo(t, filepath.Join(parent, "example-app"))
	plain := filepath.Join(parent, "notes")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	s := newServer(Deps{Store: st, LoadConfig: func() (config.MCP, error) {
		c, err := config.LoadFile(path)
		return c.MCP, err
	}})
	call := func(repo string) (string, error) {
		args := []byte(`{}`)
		if repo != "" {
			args = []byte(`{"repo":"` + repo + `"}`)
		}
		out, ok, err := s.call(context.Background(), ToolProjects, args)
		if !ok {
			t.Fatal("wave_projects unknown")
		}
		if err != nil {
			return "", err
		}
		return out[0].Text, nil
	}
	if out, err := call(""); err != nil || !strings.Contains(out, "no repository is allowed") {
		t.Fatalf("empty: %s %v", out, err)
	}
	if _, err := call(repo); err == nil {
		t.Fatal("refused repository accepted")
	}

	if err := config.SetMCP(path, nil, []string{parent}); err != nil {
		t.Fatal(err)
	}
	if out, err := call(repo); err != nil || !strings.Contains(out, normRepo(repo)) {
		t.Fatalf("after --parent: %s %v", out, err)
	}
	if _, err := call(plain); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("a folder that is not a repository: %v", err)
	}
	other := gitRepo(t, filepath.Join(t.TempDir(), "other"))
	if err := config.SetMCP(path, []string{other}, []string{parent}); err != nil {
		t.Fatal(err)
	}
	out, err := call("")
	if err != nil || !strings.Contains(out, normRepo(repo)) || !strings.Contains(out, normRepo(other)) ||
		strings.Index(out, normRepo(other)) > strings.Index(out, normRepo(repo)) {
		t.Fatalf("listing: %s %v", out, err)
	}

	if err := config.SetMCP(path, []string{other}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := call(repo); err == nil {
		t.Fatal("removed parent still allows its repository")
	}

	if err := os.WriteFile(path, []byte("[mcp]\nallow_repos = 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := call(other); err == nil || !strings.Contains(err.Error(), "allow list") {
		t.Fatalf("broken config: %v", err)
	}
}
