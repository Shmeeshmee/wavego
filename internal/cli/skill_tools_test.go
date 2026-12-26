package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// TestSkillTools: the skill's opening list names all fourteen tools, every wave_* name in it is a tool of the server,
// every parameter it shows as `name: value` or after a tool name exists in the MCP schemas, it has a short
// "Setting up" section, and it stays under 40 000 bytes.
func TestSkillTools(t *testing.T) {
	root := repoRoot(t)
	b, err := os.ReadFile(filepath.Join(root, "skills", "wavego", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if len(b) >= 40000 {
		t.Errorf("SKILL.md is %d bytes, limit 40000", len(b))
	}
	if len(mcp.Tools) != 16 {
		t.Fatalf("the server has %d tools, want 16", len(mcp.Tools))
	}
	opening, _, _ := strings.Cut(s, "## When to use it")
	known := map[string]bool{}
	for _, tool := range mcp.Tools {
		known[tool] = true
		if !strings.Contains(opening, "`"+tool+"`") {
			t.Errorf("the opening list does not name %s", tool)
		}
	}
	for _, name := range regexp.MustCompile(`wave_[a-z_]+`).FindAllString(s, -1) {
		if !known[name] {
			t.Errorf("the skill names %s, which is not a tool", name)
		}
	}
	// Parameters: every schema property and json tag in the server's input types.
	params := map[string]bool{}
	src, _ := filepath.Glob(filepath.Join(root, "internal", "mcp", "*.go"))
	prop := regexp.MustCompile("\"([a-z_]+)\":\\{\"type\"|json:\"([a-z_]+)")
	for _, f := range src {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		data, _ := os.ReadFile(f)
		for _, m := range prop.FindAllStringSubmatch(string(data), -1) {
			params[m[1]+m[2]] = true
		}
	}
	for _, p := range []string{"repo", "plan", "packages", "pr", "max", "after", "branch", "prepare", "prs", "all",
		"dry_run", "no_merge", "reviewed", "run", "pkg", "full", "now", "unhold", "reload_plan", "action", "name",
		"files", "file", "title", "body", "merge", "state", "number"} {
		if !params[p] {
			t.Errorf("parameter %s is not in the MCP schemas", p)
		}
		if !strings.Contains(s, "`"+p) {
			t.Errorf("the skill does not name parameter %s", p)
		}
	}
	_, setup, ok := strings.Cut(s, "## Setting up\n")
	if !ok {
		t.Fatal("no Setting up section")
	}
	setup, _, _ = strings.Cut(setup, "\n## ")
	if n := strings.Count(strings.TrimSpace(setup), "\n") + 1; n > 15 {
		t.Errorf("Setting up has %d lines, limit 15", n)
	}
	for _, want := range []string{"wavego setup", "docs/SETUP.md", "Restart"} {
		if !strings.Contains(setup, want) {
			t.Errorf("Setting up does not say %q", want)
		}
	}
}
