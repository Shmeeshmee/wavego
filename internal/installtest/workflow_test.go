package installtest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestReleaseWorkflow: the release workflow runs on a pushed v* tag, may write the repository's contents,
// names no action but checkout and setup-go, runs the full checks before make release, and creates the
// release with gh.
func TestReleaseWorkflow(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root(t), ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	wf := string(b)
	uses := regexp.MustCompile(`(?m)^\s*-?\s*uses:\s*(\S+)`).FindAllStringSubmatch(wf, -1)
	if len(uses) == 0 {
		t.Fatal("the workflow uses no action: checkout and setup-go are expected")
	}
	for _, u := range uses {
		if !strings.HasPrefix(u[1], "actions/checkout@") && !strings.HasPrefix(u[1], "actions/setup-go@") {
			t.Errorf("the workflow uses %s: only actions/checkout and actions/setup-go are allowed", u[1])
		}
	}
	if !regexp.MustCompile(`(?m)^permissions:\s*\n\s+contents:\s*write\s*$`).MatchString(wf) {
		t.Error("the workflow lacks permissions: contents: write")
	}
	for _, want := range []string{
		`- "v*"`,
		"fetch-depth: 0",
		"go-version-file: go.mod",
		"make check-full",
		"make release VERSION=${{ github.ref_name }}",
		`gh release create "$GITHUB_REF_NAME" dist/* --title "$GITHUB_REF_NAME" --generate-notes`,
		"GH_TOKEN: ${{ github.token }}",
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("the workflow lacks %q", want)
		}
	}
	if strings.Index(wf, "make check-full") > strings.Index(wf, "make release") {
		t.Error("make release runs before make check-full")
	}
}
