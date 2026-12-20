package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLandMarkdownNote (v2.16 SPEC N1): the land report shows the owner's note from run.json above its pull
// request table, on one line; a land with no note shows none.
func TestLandMarkdownNote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if got := RunNote(dir); got != "" {
		t.Fatalf("note of a folder with no run.json: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(`{"options":{"note":"keep the\nold name"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	v := FromEvents("land-1", dir, nil)
	if v.Note != "keep the\nold name" {
		t.Fatalf("note %q", v.Note)
	}
	var b strings.Builder
	v.writeLandMarkdown(&b)
	if !strings.Contains(b.String(), "## Pull requests\n\nNote from the owner: keep the old name\n\n|") {
		t.Fatalf("report:\n%s", b.String())
	}
	v.Note = ""
	b.Reset()
	v.writeLandMarkdown(&b)
	if strings.Contains(b.String(), "Note from the owner") {
		t.Fatalf("a land with no note shows one:\n%s", b.String())
	}
}
