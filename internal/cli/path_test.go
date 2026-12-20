package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
)

const pathConfig = "# my settings\n[run]\nmax = 3 # three at once\n\n# memory\n[memory]\nreserve = \"6G\"\n"

func runPath(t *testing.T, path string) []string {
	t.Helper()
	c, err := config.LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Run.Path
}

func TestPathAddAndRemove(t *testing.T) {
	path := allowEnv(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(pathConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code := run(t, "path")
	if code != 0 || !strings.Contains(out, "no folder") {
		t.Fatalf("empty list: exit %d: %s", code, out)
	}
	a, b := t.TempDir(), t.TempDir()
	for _, d := range []string{a, b} {
		if out, errOut, code := run(t, "path", "add", d); code != 0 || !strings.Contains(out, "added "+d) {
			t.Fatalf("add %s: exit %d: %s %s", d, code, out, errOut)
		}
	}
	added, _ := os.ReadFile(path)
	if out, _, code := run(t, "path", "add", a+"/"); code != 0 || !strings.Contains(out, "already") {
		t.Fatalf("add again: exit %d: %s", code, out)
	}
	if again, _ := os.ReadFile(path); string(again) != string(added) {
		t.Fatalf("adding a folder already there changed the file:\n%s", again)
	}
	if got := runPath(t, path); !slices.Equal(got, []string{a, b}) {
		t.Fatalf("run.path = %v", got)
	}
	if out, _, code := run(t, "path"); code != 0 || !strings.Contains(out, "  "+a+"\n  "+b+"\n") {
		t.Fatalf("list: exit %d: %s", code, out)
	}
	if !strings.HasPrefix(string(added), pathConfig[:strings.Index(pathConfig, "\n\n")]) || !strings.HasSuffix(string(added), pathConfig[strings.Index(pathConfig, "\n\n"):]) {
		t.Fatalf("the rest of the file changed:\n%s", added)
	}

	if out, errOut, code := run(t, "path", "remove", a); code != 0 || !strings.Contains(out, "removed "+a) {
		t.Fatalf("remove: exit %d: %s %s", code, out, errOut)
	}
	if got := runPath(t, path); !slices.Equal(got, []string{b}) {
		t.Fatalf("run.path = %v", got)
	}
	_, errOut, code := run(t, "path", "remove", a)
	if code == 0 || !strings.Contains(errOut, "is not in run.path") {
		t.Fatalf("remove again: exit %d: %s", code, errOut)
	}
	run(t, "path", "remove", b)
	if got, _ := os.ReadFile(path); string(got) != strings.Replace(pathConfig, "max = 3 # three at once\n", "max = 3 # three at once\npath = []\n", 1) {
		t.Fatalf("after removing every folder the file is\n%s", got)
	}
}

func TestPathAddRefusesAMissingFolderAndMakesARelativeOneAbsolute(t *testing.T) {
	path := allowEnv(t)
	missing := filepath.Join(t.TempDir(), "nope")
	_, errOut, code := run(t, "path", "add", missing)
	if code == 0 || !strings.Contains(errOut, missing+" does not exist;") {
		t.Fatalf("missing folder: exit %d: %s", code, errOut)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a refused folder wrote the config file")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	if out, errOut, code := run(t, "path", "add", "bin"); code != 0 {
		t.Fatalf("relative: exit %d: %s %s", code, out, errOut)
	}
	if got := runPath(t, path); !slices.Equal(got, []string{filepath.Join(dir, "bin")}) {
		t.Fatalf("run.path = %v, want the absolute folder", got)
	}
}

func TestHelpListsPath(t *testing.T) {
	out, _, code := run(t, "--help")
	if code != 0 || !strings.Contains(out, "\n  path ") {
		t.Fatalf("exit %d: help does not list path:\n%s", code, out)
	}
}
