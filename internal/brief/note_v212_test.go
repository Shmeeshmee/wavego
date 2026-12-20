package brief

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestNoteFromOwnerInBrief (v2.12 SPEC Q5): a resume's note is in the package brief under "A note from the
// owner", before the package's own section, and the prompt points at it; without a note neither changes.
func TestNoteFromOwnerInBrief(t *testing.T) {
	f := setup(t)
	in := f.input("1.1")
	in.Resume = "interrupted: drained"
	plain := mustPackage(t, in)
	if strings.Contains(plain.Brief, "A note from the owner") || strings.Contains(plain.Prompt, "note") {
		t.Fatalf("a brief without a note mentions one:\n%s\n%s", plain.Prompt, plain.Brief)
	}
	in.NoteFromOwner = "  Use the second option for the schema.\nKeep the old column.  \n"
	out := mustPackage(t, in)
	b := out.Brief
	if !strings.Contains(b, "## A note from the owner\n\n") ||
		!strings.Contains(b, "Use the second option for the schema.\nKeep the old column.\n") {
		t.Errorf("the brief lacks the note:\n%s", b)
	}
	if strings.Index(b, "A note from the owner") > strings.Index(b, "### 1.1 First package") {
		t.Error("the note comes after the package's section")
	}
	if strings.Index(b, "A note from the owner") < strings.Index(b, "This is a resume") {
		t.Error("the note comes before the resume section")
	}
	if !strings.Contains(out.Prompt, `"A note from the owner"`) || !strings.HasPrefix(out.Prompt, plain.Prompt) {
		t.Errorf("prompt %q", out.Prompt)
	}
	in.NoteFromOwner = " \n "
	if b := mustPackage(t, in).Brief; b != plain.Brief {
		t.Error("a blank note changed the brief")
	}
}

// TestNoteFromOwnerInIntegration (v2.12 SPEC Q5): an integration that runs again on a resume with a note has
// the note in its prompt's header.
func TestNoteFromOwnerInIntegration(t *testing.T) {
	f := setup(t)
	in := IntegrationInput{
		Plan: &core.Plan{Dir: "docs/p", Prefix: "px"}, Batch: 1, Packages: []core.PackageID{"0.1"},
		RepoRoot: f.root, RunDir: "/s/r", ReportsDir: "/s/r/packages", ReportPath: "/s/r/batches/1/report.md",
	}
	plain, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "A note from the owner") {
		t.Fatal("a prompt without a note has the section")
	}
	in.NoteFromOwner = "Merge 0.1 last."
	got, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	head := got[:strings.Index(got, "\n---\n")]
	if !strings.Contains(head, "## A note from the owner\n\n") || !strings.Contains(head, "Merge 0.1 last.") {
		t.Errorf("the header lacks the note:\n%s", got)
	}
}

func TestOwnerNote(t *testing.T) {
	if OwnerNote("  \n") != "" {
		t.Error("a blank note gives a section")
	}
	if s := OwnerNote(" a\nb "); !strings.HasPrefix(s, "## A note from the owner\n\n") || !strings.HasSuffix(s, "\n\na\nb") {
		t.Errorf("%q", s)
	}
}
