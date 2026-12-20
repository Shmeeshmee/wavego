package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/plan"
)

func TestInitWritesAPlan(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "docs", "demo")
	out, errOut, code := run(t, "init", dir+"/", "--title", "Demo")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, f := range []string{"RUN.tsv", "IMPLEMENTATION_PLAN.md", "INTEGRATE.md", "README.md"} {
		if !strings.Contains(out, filepath.Join(dir, f)) {
			t.Errorf("output does not name %s: %q", f, out)
		}
	}
	p, err := plan.Load(plan.RepoDir(root, "docs/demo"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Prefix != "demo" || p.Title != "Demo" || len(p.Packages) != 2 {
		t.Errorf("plan: %+v", p)
	}
	if _, errOut, code = run(t, "init", dir); code == 0 || !strings.Contains(errOut, "RUN.tsv") {
		t.Errorf("second init: exit %d: %s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, "RUN.tsv")); err != nil {
		t.Error(err)
	}
}
