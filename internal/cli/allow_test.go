package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// allowEnv points the config at a temporary file and returns its path.
func allowEnv(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wavego", "config.toml")
	t.Setenv("WAVEGO_CONFIG", path)
	return path
}

// fakeRepo makes a folder with a .git folder in it.
func fakeRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func allowList(t *testing.T, path string) config.MCP {
	t.Helper()
	c, err := config.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.MCP
}

func TestAllowAddsARepositoryOnce(t *testing.T) {
	path := allowEnv(t)
	repo := fakeRepo(t, filepath.Join(t.TempDir(), "example-app"))
	out, errOut, code := run(t, "allow", repo)
	if code != 0 || !strings.Contains(out, "allowed "+repo) {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("config not created: %v", err)
	}
	out, errOut, code = run(t, "allow", repo+"/")
	if code != 0 || !strings.Contains(out, "already allowed") {
		t.Fatalf("again: exit %d: %s %s", code, out, errOut)
	}
	if m := allowList(t, path); !slices.Equal(m.AllowRepos, []string{repo}) {
		t.Fatalf("allow_repos %v", m.AllowRepos)
	}
}

func TestAllowTheCurrentRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	path := allowEnv(t)
	repo := filepath.Join(t.TempDir(), "example-app")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	sub := filepath.Join(repo, "docs")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	out, errOut, code := run(t, "allow")
	if code != 0 || !strings.Contains(out, "allowed ") {
		t.Fatalf("exit %d: %s %s", code, out, errOut)
	}
	m := allowList(t, path)
	if len(m.AllowRepos) != 1 || mcp.Norm(m.AllowRepos[0]) != mcp.Norm(repo) {
		t.Fatalf("allow_repos %v, want %s", m.AllowRepos, repo)
	}
}

func TestAllowRefusesAFolderThatIsNotARepository(t *testing.T) {
	path := allowEnv(t)
	dir := t.TempDir()
	_, errOut, code := run(t, "allow", dir)
	if code == 0 || !strings.Contains(errOut, "not a git repository") {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("config written for a refused path")
	}
	if _, errOut, code = run(t, "allow", dir, "--parent"); code != 0 {
		t.Fatalf("--parent: exit %d: %s", code, errOut)
	}
	if _, errOut, code = run(t, "allow", filepath.Join(dir, "missing"), "--parent"); code == 0 {
		t.Fatalf("missing parent accepted: %s", errOut)
	}
}

func TestAllowParentRemoveAndList(t *testing.T) {
	path := allowEnv(t)
	parent := t.TempDir()
	a := fakeRepo(t, filepath.Join(parent, "a-app"))
	b := fakeRepo(t, filepath.Join(parent, "b-app"))
	if err := os.MkdirAll(filepath.Join(parent, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	repo := fakeRepo(t, filepath.Join(t.TempDir(), "example-app"))

	out, _, code := run(t, "allow", "--list")
	if code != 0 || !strings.Contains(out, "nothing is allowed") {
		t.Fatalf("empty list: %d %s", code, out)
	}
	for _, args := range [][]string{{parent, "--parent"}, {empty, "--parent"}, {repo}} {
		if out, errOut, code := run(t, append([]string{"allow"}, args...)...); code != 0 {
			t.Fatalf("%v: exit %d: %s %s", args, code, out, errOut)
		}
	}
	out, _, _ = run(t, "allow", parent, "--parent")
	if !strings.Contains(out, "already") {
		t.Fatalf("parent twice: %s", out)
	}
	m := allowList(t, path)
	if !slices.Equal(m.AllowRepos, []string{repo}) || !slices.Equal(m.AllowParents, []string{parent, empty}) {
		t.Fatalf("lists %+v", m)
	}

	out, _, code = run(t, "allow", "--list")
	want := "repositories:\n  " + repo + "\nparent folders:\n  " + parent + "\n    " + mcp.Norm(a) + "\n    " +
		mcp.Norm(b) + "\n  " + empty + "\n    (no repository inside)\n"
	if code != 0 || !strings.Contains(out, want) || strings.Contains(out, "notes") {
		t.Fatalf("list:\n%s\nwant:\n%s", out, want)
	}
	if _, errOut, code := run(t, "allow", "--list", repo); code == 0 {
		t.Fatalf("--list with a path accepted: %s", errOut)
	}

	// --remove takes out a parent and a repository; a path on neither list is an error.
	if out, errOut, code := run(t, "allow", "--remove", parent); code != 0 || !strings.Contains(out, "removed") {
		t.Fatalf("remove parent: %d %s %s", code, out, errOut)
	}
	if _, errOut, code := run(t, "allow", "--remove", "--parent", repo); code == 0 {
		t.Fatalf("a repository removed as a parent: %s", errOut)
	}
	if _, errOut, code := run(t, "allow", "--remove", repo); code != 0 {
		t.Fatalf("remove repo: %d %s", code, errOut)
	}
	if _, errOut, code := run(t, "allow", "--remove", "--parent", empty); code != 0 {
		t.Fatalf("remove empty parent: %d %s", code, errOut)
	}
	if _, errOut, code := run(t, "allow", "--remove", repo); code == 0 || !strings.Contains(errOut, "not on the allow list") {
		t.Fatalf("remove twice: %d %s", code, errOut)
	}
	if m := allowList(t, path); len(m.AllowRepos) != 0 || len(m.AllowParents) != 0 {
		t.Fatalf("after remove %+v", m)
	}
}

func TestAllowKeepsTheRestOfTheFile(t *testing.T) {
	path := allowEnv(t)
	head := "# my settings\n[run]\nmax = 2 # two\n\n"
	tail := "\n[serve]\n# where the page listens\naddr = \"127.0.0.1:9999\"\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(head+"[mcp]\nallow_repos = []\n"+tail), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := fakeRepo(t, filepath.Join(t.TempDir(), "example-app"))
	if _, errOut, code := run(t, "allow", repo); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	b, _ := os.ReadFile(path)
	if got := string(b); !strings.HasPrefix(got, head+"[mcp]\n") || !strings.HasSuffix(got, tail) {
		t.Fatalf("file:\n%s", got)
	}
	if m := allowList(t, path); !slices.Equal(m.AllowRepos, []string{repo}) {
		t.Fatalf("allow_repos %v", m.AllowRepos)
	}
}
