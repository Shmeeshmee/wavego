package brief

import (
	"strings"
	"testing"
)

// TestLandNoteAboveTheComments (v2.16 SPEC N1): the note is in the brief under "## A note from the owner",
// after the pull request and above the comments to deal with, and the prompt points at it.
func TestLandNoteAboveTheComments(t *testing.T) {
	in := landInput()
	in.Note = "  ignore the Copilot comment on naming\n"
	out := mustLand(t, in)
	b := out.Brief
	head := strings.Index(b, "\n## A note from the owner\n\n")
	note := strings.Index(b, "ignore the Copilot comment on naming")
	pr := strings.Index(b, "# The pull request")
	comments := strings.Index(b, "# Comments to deal with")
	if head < 0 || note < head || pr < 0 || pr > head || comments < note {
		t.Fatalf("the note is not between the pull request and the comments (pr %d, heading %d, note %d, comments %d):\n%s",
			pr, head, note, comments, b)
	}
	if strings.Count(b, "A note from the owner") != 1 {
		t.Fatalf("the heading is not there once:\n%s", b)
	}
	if !strings.Contains(out.Prompt, "\"A note from the owner\"") {
		t.Fatalf("the prompt does not point at the note: %s", out.Prompt)
	}
	// Every round gets it.
	in.Round = 2
	if b := mustLand(t, in).Brief; !strings.Contains(b, "## A note from the owner") {
		t.Fatalf("round 2 has no note:\n%s", b)
	}
}

// TestLandNoNoteNoChange: without a note, or with an empty one, the brief and prompt are what they were.
func TestLandNoNoteNoChange(t *testing.T) {
	plain := mustLand(t, landInput())
	in := landInput()
	in.Note = " \n "
	empty := mustLand(t, in)
	if plain.Brief != empty.Brief || plain.Prompt != empty.Prompt {
		t.Fatal("an empty note changed the brief or the prompt")
	}
	if strings.Contains(plain.Brief, "A note from the owner") || strings.Contains(plain.Prompt, "note") {
		t.Fatalf("a brief without a note speaks of one:\n%s\n%s", plain.Brief, plain.Prompt)
	}
}

// TestLandNoteLimit: up to 2000 characters, counted as characters, not bytes; longer is refused with the length.
func TestLandNoteLimit(t *testing.T) {
	ok := strings.Repeat("ž", MaxLandNote)
	if got, err := LandNote("  " + ok + "\n"); err != nil || got != ok {
		t.Fatalf("2000 characters: %v", err)
	}
	if got, err := LandNote("  "); err != nil || got != "" {
		t.Fatalf("empty: %q %v", got, err)
	}
	_, err := LandNote(ok + "x")
	if err == nil || !strings.Contains(err.Error(), "2001 characters") || !strings.Contains(err.Error(), "at most 2000") {
		t.Fatalf("2001 characters: %v", err)
	}
}
