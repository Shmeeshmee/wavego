package shared

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestLoadAt(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	conf := filepath.Join(dir, filepath.FromSlash(Path))
	if err := os.MkdirAll(filepath.Dir(conf), 0o755); err != nil {
		t.Fatal(err)
	}
	git("init", "--quiet")
	git("commit", "--quiet", "--allow-empty", "-m", "none")
	for _, shared := range []string{"db", "db cache"} {
		if err := os.WriteFile(conf, []byte("# shared: "+shared+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "--quiet", "-m", shared)
	}
	if f, err := LoadAt(dir, "HEAD~2"); f != nil || err != nil {
		t.Errorf("a commit without the file: %+v, %v", f, err)
	}
	if f, err := LoadAt(dir, "HEAD~1"); err != nil || !slices.Equal(f.Shared, []string{"db"}) {
		t.Errorf("the file as it was: %+v, %v", f, err)
	}
	if _, err := LoadAt(dir, "nosuch"); err == nil {
		t.Error("an unknown commit is no error")
	}
}
