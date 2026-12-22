package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMergeByRepoDocumented: land.merge_by_repo is in the settings and landing docs and the skill, and the
// skill stays under 40000 bytes.
func TestMergeByRepoDocumented(t *testing.T) {
	root := repoRoot(t)
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for rel, wants := range map[string][]string{
		"docs/SETTINGS.md":       {"merge_by_repo = []", "land.merge_by_repo", "listed twice"},
		"docs/LANDING.md":        {"### Merge method", "land.merge_by_repo", "merge commit", "does not allow"},
		"skills/wavego/SKILL.md": {"land.merge_by_repo", "land.merge"},
	} {
		s := read(rel)
		for _, w := range wants {
			if !strings.Contains(s, w) {
				t.Errorf("%s does not mention %q", rel, w)
			}
		}
	}
	if n := len(read("skills/wavego/SKILL.md")); n >= 40000 {
		t.Errorf("SKILL.md is %d bytes, under 40000 required", n)
	}
}
