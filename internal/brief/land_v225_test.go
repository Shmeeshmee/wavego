package brief

import (
	"strings"
	"testing"
)

// TestV225LandBriefNotInPR (v2.25 SPEC L4): the land rules tell the session to change nothing and write a
// NOT IN PR line when a failing check's cause is outside the pull request, and the report form has the line.
func TestV225LandBriefNotInPR(t *testing.T) {
	out := mustLand(t, landInput())
	wantIn(t, out.Brief,
		"## When the failure is not in this pull request",
		"a flaky test, a failure that is on the\nbase branch too, the CI machine",
		"`NOT IN PR: <one sentence why>`",
		"NOT IN PR: <only when a failing check's cause is outside this pull request: one sentence why>\nSTATUS: done | stopped")
}

// TestV225LandBriefCINote: a CI note is said under "Failing checks", on one line and without a doubled full
// stop; without one the section is as before.
func TestV225LandBriefCINote(t *testing.T) {
	in := landInput()
	in.CINote = "re-run failed again;\n passes on main."
	out := mustLand(t, in)
	wantIn(t, out.Brief, "# Failing checks\n\nMake each pass. The log is the tail of the check's output.\n\n"+
		"What wavego found before this session: re-run failed again; passes on main. If the cause is outside this "+
		"pull request's changes, see \"When the failure is not in this pull request\" above.\n\n## Check `test`")

	plain := mustLand(t, landInput())
	if strings.Contains(plain.Brief, "What wavego found") {
		t.Errorf("a brief without a CI note speaks of one:\n%s", plain.Brief)
	}
	wantIn(t, plain.Brief, "# Failing checks\n\nMake each pass. The log is the tail of the check's output.\n\n## Check `test`")

	// No failing checks: the note has no section to go in and is left out.
	in.Decision.Failing = nil
	if b := mustLand(t, in).Brief; strings.Contains(b, "What wavego found") {
		t.Errorf("a brief without failing checks has the CI note:\n%s", b)
	}
}
