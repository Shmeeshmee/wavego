package plan

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestLoadDirSameAsBefore loads every test plan through Dir and RepoDir and checks it is the plan the
// RUN.tsv parses to, with Dir as before: relative to the root given, the base name for Dir alone.
func TestLoadDirSameAsBefore(t *testing.T) {
	root := repoRoot(t)
	entries, err := os.ReadDir(filepath.Join(root, "testdata", "plans"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no test plans under testdata/plans")
	}
	for _, e := range entries {
		rel := "testdata/plans/" + e.Name()
		folder := filepath.Join(root, filepath.FromSlash(rel))
		data, err := os.ReadFile(filepath.Join(folder, RunFile))
		if err != nil {
			t.Fatal(err)
		}
		want, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}

		want.Dir = rel
		got, err := Load(RepoDir(root, rel+"/"))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s through RepoDir:\n got %+v\nwant %+v", rel, got, want)
		}

		want.Dir = e.Name()
		got, err = Load(Dir(folder))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s through Dir:\n got %+v\nwant %+v", rel, got, want)
		}
	}
}

func TestRepoDirSource(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "docs", "v1")
	for name, text := range map[string]string{"RUN.tsv": "# prefix: x\n", "SPEC.md": "s", "notes/1.1.txt": "n"} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := RepoDir(root, "docs/v1")
	if src.Kind() != core.PlanRepo || src.Name() != "docs/v1" || src.Path() != dir {
		t.Fatalf("kind %q name %q path %q", src.Kind(), src.Name(), src.Path())
	}
	files, err := src.Files()
	if err != nil || !reflect.DeepEqual(files, []string{"RUN.tsv", "SPEC.md", "notes/1.1.txt"}) {
		t.Fatalf("files %v, %v", files, err)
	}
	if b, err := src.ReadFile("notes/1.1.txt"); err != nil || string(b) != "n" {
		t.Fatalf("read %q, %v", b, err)
	}
	for _, name := range []string{"INTEGRATE.md", "../v1/SPEC.md/..", "../../x", "/etc/hostname"} {
		if _, err := src.ReadFile(name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: want fs.ErrNotExist, got %v", name, err)
		}
	}
}
