package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/shared"
)

// TestSetupDocSharedExamples: the services.conf examples of docs/SETUP.md parse against the compose file beside
// them, every variable resolves, and the Postgres one has a template (v2.35 package 2.2).
func TestSetupDocSharedExamples(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "SETUP.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, doc, ok := strings.Cut(string(b), "## Sharing a database between packages\n")
	if !ok {
		t.Fatal("docs/SETUP.md has no section on sharing a database")
	}
	doc, _, _ = strings.Cut(doc, "\n## ")

	service := regexp.MustCompile(`(?m)^  ([a-z]+):$`)
	var compose []string
	var files []*shared.File
	for i, block := range strings.Split(doc, "```") {
		switch {
		case i%2 == 0:
		case strings.HasPrefix(block, "yaml\n"):
			compose = nil
			for _, m := range service.FindAllStringSubmatch(block, -1) {
				compose = append(compose, m[1])
			}
		case strings.HasPrefix(block, "\n# shared:"):
			f, err := shared.Parse([]byte(block), compose)
			if err != nil {
				t.Fatalf("the example does not parse: %v\n%s", err, block)
			}
			vars, err := f.Vars("wgo_demo_1_2", func(string, int) (int, error) { return 40000, nil })
			if err != nil || len(vars) != len(f.Env) || strings.Contains(strings.Join(vars, " "), "{") {
				t.Errorf("variables %q, %v", vars, err)
			}
			files = append(files, f)
		}
	}
	if len(files) != 2 {
		t.Fatalf("%d examples, want one for Postgres and one for Redis", len(files))
	}
	db, cache := files[0], files[1]
	if db.Prepare == "" || db.Create == "" || db.Drop == "" || !strings.Contains(doc, "TEMPLATE app_template") {
		t.Errorf("the Postgres example has no template, create or drop: %+v", db)
	}
	if !strings.Contains(strings.Join(cache.Env, "\n"), "CACHE_PREFIX={name}:") || cache.Drop == "" {
		t.Errorf("the Redis example has no prefix that is dropped: %+v", cache)
	}
}
