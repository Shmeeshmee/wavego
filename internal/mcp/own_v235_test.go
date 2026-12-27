package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// v2.35 SPEC H3: the plan check warns about an own: that changes nothing, when it knows the repository.
func TestCheckPlanOwnServices(t *testing.T) {
	src := memSource{name: "p", files: map[string][]byte{
		"RUN.tsv":                []byte("# prefix: x\n# batch: 1.1\n# package\tservices\n1.1\town:db\n"),
		"IMPLEMENTATION_PLAN.md": []byte("### 1.1 One\n\nDo it.\n"),
	}}
	own := func(h ...PlanHistory) string {
		problems, warnings := CheckPlan(src, h...)
		if len(problems) > 0 {
			t.Fatalf("problems %v", problems)
		}
		var out []string
		for _, w := range warnings {
			if strings.HasPrefix(w, "own:") {
				out = append(out, w)
			}
		}
		return strings.Join(out, "\n")
	}
	repo := t.TempDir()
	if got := own(PlanHistory{Repo: repo}); !strings.HasPrefix(got, "own:db (package 1.1) changes nothing") {
		t.Errorf("no file: %q", got)
	}
	if got := own(); got != "" {
		t.Errorf("no repository: %q", got)
	}
	path := filepath.Join(repo, ".wavego", "services.conf")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for text, warns := range map[string]bool{"# shared: db\n": false, "# shared: cache\n": true, "# bad: x\n": false} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := own(PlanHistory{Repo: repo}); (got != "") != warns {
			t.Errorf("%q: %q", text, got)
		}
	}
}
