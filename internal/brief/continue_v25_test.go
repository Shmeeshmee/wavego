package brief

import (
	"strings"
	"testing"
)

// A continued package's brief says why it was stopped, its commits, files and last report, and to finish
// without redoing (v2.5 SPEC §3); a fresh one has no such section.
func TestContinueSection(t *testing.T) {
	f := setup(t)
	in := f.input("1.1")
	fresh := mustPackage(t, in)
	if strings.Contains(fresh.Brief, "Continue from here") {
		t.Fatal("a fresh brief has the continue section")
	}
	in.Continue = &ContinueInfo{Reason: "stalled: no output for 15m", Log: []string{"abc1234 px(1.1): wavego checkpoint (stalled)", "def5678 px(1.1): part one"},
		Files: []string{"a.go", "sub/b.go"}, PrevReport: "PACKAGE: 1.1\nSTATUS: stopped\n"}
	b := mustPackage(t, in).Brief
	for _, want := range []string{"## Continue from here", "stalled: no output for 15m", "abc1234 px(1.1): wavego checkpoint (stalled)",
		"def5678 px(1.1): part one", "- `a.go`", "- `sub/b.go`", "> STATUS: stopped", "do not redo the committed ones",
		"`px(1.1): <short summary>`", "was not reset"} {
		if !strings.Contains(b, want) {
			t.Errorf("the brief lacks %q:\n%s", want, b)
		}
	}
	// It comes before the package's own section, so the session reads it first.
	if strings.Index(b, "Continue from here") > strings.Index(b, "### 1.1 First package") {
		t.Error("the continue section comes after the package's section")
	}
	in.Continue = &ContinueInfo{Reason: "ceiling: ran 4h"}
	b = mustPackage(t, in).Brief
	if !strings.Contains(b, "The previous session left no report.") || !strings.Contains(b, "ceiling: ran 4h") {
		t.Errorf("brief without report:\n%s", b)
	}
}
