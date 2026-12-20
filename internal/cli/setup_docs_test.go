package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

// TestSetupDocCoversFlags: docs/SETUP.md names every flag of `wavego setup` and every step the command prints.
func TestSetupDocCoversFlags(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "SETUP.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	n := 0
	newSetupCmd().Flags().VisitAll(func(f *pflag.Flag) {
		n++
		if !strings.Contains(doc, "| `--"+f.Name) {
			t.Errorf("docs/SETUP.md has no table row for --%s", f.Name)
		}
	})
	if n == 0 {
		t.Fatal("setup has no flags")
	}
	for _, step := range []string{"wavego", "git", "claude", "gh", "allow", "claude code mcp", "claude desktop mcp",
		"skill (claude code)", "skill zip"} {
		if !strings.Contains(doc, "| `"+step+"` |") {
			t.Errorf("docs/SETUP.md has no row for the step %q", step)
		}
	}
	for _, v := range []string{"WAVEGO_VERSION", "WAVEGO_INSTALL_DIR", "WAVEGO_INSTALL_BASE"} {
		if !strings.Contains(doc, v) {
			t.Errorf("docs/SETUP.md does not name %s", v)
		}
	}
}
