package plan

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// memSource is a stored plan held in memory: no folder anywhere, and an empty Path.
type memSource struct {
	name  string
	files map[string][]byte
}

func (m memSource) Kind() string { return core.PlanStore }
func (m memSource) Name() string { return m.name }
func (m memSource) Path() string { return "" }
func (m memSource) ReadFile(name string) ([]byte, error) {
	b, ok := m.files[name]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return b, nil
}
func (m memSource) Files() ([]string, error) {
	var out []string
	for n := range m.files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// TestLoadFromMemory: every test plan loads from a source in memory to the plan its folder gives, but for
// Dir, which is the stored plan's name.
func TestLoadFromMemory(t *testing.T) {
	root := repoRoot(t)
	entries, err := os.ReadDir(filepath.Join(root, "testdata", "plans"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		folder := Dir(filepath.Join(root, "testdata", "plans", e.Name()))
		names, err := folder.Files()
		if err != nil {
			t.Fatal(err)
		}
		mem := memSource{name: "stored-" + e.Name(), files: map[string][]byte{}}
		for _, n := range names {
			if mem.files[n], err = folder.ReadFile(n); err != nil {
				t.Fatal(err)
			}
		}
		want, err := Load(folder)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Load(mem)
		if err != nil {
			t.Fatal(err)
		}
		if got.Dir != mem.name {
			t.Errorf("%s: Dir %q, want %q", e.Name(), got.Dir, mem.name)
		}
		got.Dir = want.Dir
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s from memory:\n got %+v\nwant %+v", e.Name(), got, want)
		}
	}
	_, err = Load(memSource{name: "empty"})
	if err == nil || !strings.Contains(err.Error(), "stored plan empty has no RUN.tsv") {
		t.Errorf("a stored plan without RUN.tsv: %v", err)
	}
}

func TestSectionNumber(t *testing.T) {
	md := []byte("# S\n\n## 1. One\n\nA\n\n## 2 Two\n\nB\n\n## 10. Ten\n\nC\n\n## §3 Three\n\nD\n")
	for n, want := range map[string]string{"1": "## 1. One\n\nA\n", "2": "## 2 Two\n\nB\n", "10": "## 10. Ten\n\nC\n",
		"3": "## §3 Three\n\nD\n"} {
		if got, ok := SectionNumber(md, n); !ok || got != want {
			t.Errorf("§%s: %q %v", n, got, ok)
		}
	}
	if _, ok := SectionNumber(md, "4"); ok {
		t.Error("§4 should not be found")
	}
	if got := SectionRefs("`SPEC.md` §1 (L1), §2; INTERFACES.md §4", "SPEC.md"); !reflect.DeepEqual(got, []string{"1", "2"}) {
		t.Errorf("SectionRefs: %v", got)
	}
}
