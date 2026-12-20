package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// mkRepo makes dir a git repository as the allow list sees one: a folder with a .git entry.
func mkRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func allowOpts(t *testing.T, root string) Options {
	return Options{ConfigPath: filepath.Join(root, "home", "config.toml"), Now: fixedNow}
}

func mcpOf(t *testing.T, path string) config.MCP {
	t.Helper()
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.MCP
}

// TestAllowCurrentRepo: without --allow the repository of the working directory is added, and the second time
// the step is ok.
func TestAllowCurrentRepo(t *testing.T) {
	root := t.TempDir()
	repo := mkRepo(t, filepath.Join(root, "repo"))
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	o := allowOpts(t, root)
	o.Cwd = sub
	s := stepAllow(o)
	if s.Status != Changed || !strings.Contains(s.Detail, repo) {
		t.Fatalf("first: %+v", s)
	}
	if m := mcpOf(t, o.ConfigPath); strings.Join(m.AllowRepos, " ") != repo || len(m.AllowParents) != 0 {
		t.Errorf("mcp %+v", m)
	}
	if s := stepAllow(o); s.Status != OK {
		t.Errorf("second: %+v", s)
	}
}

// TestAllowFlag: --allow names the repository; --parent with it a folder of repositories. An existing config
// file is backed up and its other lines kept.
func TestAllowFlag(t *testing.T) {
	root := t.TempDir()
	repo := mkRepo(t, filepath.Join(root, "r1"))
	o := allowOpts(t, root)
	if err := os.MkdirAll(filepath.Dir(o.ConfigPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(o.ConfigPath, []byte("# mine\n[mcp]\nallow_repos = []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o.Cwd = root
	o.Allow = "r1" // relative to the working directory
	s := stepAllow(o)
	if s.Status != Changed || !strings.Contains(s.Detail, "mcp.allow_repos") || !strings.Contains(s.Detail, "backup") {
		t.Fatalf("repo: %+v", s)
	}
	if b, _ := os.ReadFile(o.ConfigPath + ".bak-20260304-050607"); string(b) != "# mine\n[mcp]\nallow_repos = []\n" {
		t.Errorf("backup %q", b)
	}
	if b, _ := os.ReadFile(o.ConfigPath); !strings.HasPrefix(string(b), "# mine\n") {
		t.Errorf("config %q", b)
	}
	if s := stepAllow(o); s.Status != OK {
		t.Errorf("repo again: %+v", s)
	}

	parent := filepath.Join(root, "src")
	mkRepo(t, filepath.Join(parent, "x"))
	o.Allow, o.Parent = parent, true
	if s := stepAllow(o); s.Status != Changed || !strings.Contains(s.Detail, "mcp.allow_parents") {
		t.Fatalf("parent: %+v", s)
	}
	m := mcpOf(t, o.ConfigPath)
	if strings.Join(m.AllowRepos, " ") != repo || strings.Join(m.AllowParents, " ") != parent {
		t.Errorf("mcp %+v", m)
	}
	if s := stepAllow(o); s.Status != OK {
		t.Errorf("parent again: %+v", s)
	}
	// A repository its parent already covers is ok, and not added.
	o.Allow, o.Parent = filepath.Join(parent, "x"), false
	if s := stepAllow(o); s.Status != OK || !strings.Contains(s.Detail, "parent") {
		t.Errorf("covered: %+v", s)
	}
}

// TestAllowSkippedAndFailed: no repository here and no --allow is skipped with the command; a folder that is not
// a repository, or --parent on something that is not a folder, fails; nothing is written.
func TestAllowSkippedAndFailed(t *testing.T) {
	root := t.TempDir()
	o := allowOpts(t, root)
	o.Cwd = root
	if s := stepAllow(o); s.Status != Skipped || !strings.Contains(s.Fix, "wavego allow") {
		t.Errorf("no repo: %+v", s)
	}
	o.Allow = root
	if s := stepAllow(o); s.Status != Failed || !strings.Contains(s.Detail, "not a git repository") {
		t.Errorf("not a repo: %+v", s)
	}
	o.Allow, o.Parent = filepath.Join(root, "missing"), true
	if s := stepAllow(o); s.Status != Failed || !strings.Contains(s.Detail, "not a folder") {
		t.Errorf("parent missing: %+v", s)
	}
	o.Allow = ""
	if s := stepAllow(o); s.Status != Failed || !strings.Contains(s.Detail, "--parent") {
		t.Errorf("--parent alone: %+v", s)
	}
	if _, err := os.Stat(filepath.Dir(o.ConfigPath)); !os.IsNotExist(err) {
		t.Errorf("the config folder was made: %v", err)
	}
}

// TestAllowDryRun: a dry run says what it would add and writes nothing.
func TestAllowDryRun(t *testing.T) {
	root := t.TempDir()
	repo := mkRepo(t, filepath.Join(root, "repo"))
	o := allowOpts(t, root)
	o.Cwd, o.DryRun = repo, true
	s := stepAllow(o)
	if s.Status != Changed || !strings.HasPrefix(s.Detail, "would change: add "+repo) {
		t.Errorf("step %+v", s)
	}
	if _, err := os.Stat(filepath.Dir(o.ConfigPath)); !os.IsNotExist(err) {
		t.Errorf("the dry run wrote the config folder: %v", err)
	}
}
