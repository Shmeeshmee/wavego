package land

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// TestV225NotInPRReads: the NOT IN PR key in any case, in bold, behind list, quote or heading marks; an empty
// sentence or no line gives "".
func TestV225NotInPRReads(t *testing.T) {
	for report, want := range map[string]string{
		"STATUS: done\nNOT IN PR: TestX is flaky on main.\n":               "TestX is flaky on main.",
		"not in pr:   the runner\n  ran out of disk\n":                     "the runner",
		"- **NOT IN PR:** fails on main too\n":                             "fails on main too",
		"* **Not In PR**: the CI machine had no network\n":                 "the CI machine had no network",
		"> ### NOT IN PR: a   flaky\ttest\r\nSTATUS: done\r\n":             "a flaky test",
		"```\nNOT IN PR:\nNOT IN PR: second line wins over an empty one\n": "second line wins over an empty one",
		"NOT IN PR:\nSTATUS: done\n":                                       "",
		"STATUS: done\nCOMMIT: none\n":                                     "",
		"NOT IN PRODUCTION: nothing\n":                                     "",
		"":                                                                 "",
	} {
		if got := notInPR(report); got != want {
			t.Errorf("notInPR(%q) = %q, want %q", report, got, want)
		}
	}
}

// notInPRWorld is a pull request with a failing check that goes straight to a fix session, which makes no commit
// and writes report.
func notInPRWorld(t *testing.T, report string) (*world, string) {
	w := newWorld(t)
	w.pr(21, "feat/demo", "main")
	w.forge.Lock()
	w.forge.ChecksOf[21] = []core.Check{{Name: "test", State: core.CheckFail, RunID: "r1"}}
	w.forge.Logs["r1"] = "FAIL TestX"
	w.forge.Unlock()
	w.decide(21, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
		Failing: []core.Check{{Name: "test", State: core.CheckFail, RunID: "r1"}}})
	w.script(21, func(int, core.SessionSpec) act { return act{report: report} })
	id, err := w.land(Options{PRs: []int{21}})
	if err != nil {
		t.Fatal(err)
	}
	return w, id
}

// TestV225NoCommitNotInPRIsLeft (v2.25 SPEC L4): a fix session with no commit and a NOT IN PR line leaves the
// pull request at stage ci with its sentence; nothing is pushed or merged.
func TestV225NoCommitNotInPRIsLeft(t *testing.T) {
	w, id := notInPRWorld(t, "**NOT IN PR:** TestX also fails on main.\nSTATUS: done\nCOMMIT: none\n")
	f := w.final(id, 21)
	want := "the fix session found the failure outside this pull request: TestX also fails on main."
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageCI || f.Reason != want {
		t.Fatalf("%+v", f)
	}
	if len(w.pushed()) != 0 || len(w.forge.Merged) != 0 || w.launch.starts(21) != 1 {
		t.Fatalf("pushes %v merged %v sessions %d", w.pushed(), w.forge.Merged, w.launch.starts(21))
	}
}

// TestV225NoCommitWithoutNotInPRFails: with no NOT IN PR line a session with no commit ends as before.
func TestV225NoCommitWithoutNotInPRFails(t *testing.T) {
	w, id := notInPRWorld(t, "STATUS: done\nCOMMIT: none\n")
	f := w.final(id, 21)
	if f.Verdict != core.VerdictFailed || f.Stage != core.StageVerify || !strings.Contains(f.Reason, "the session made no commit") {
		t.Fatalf("%+v", f)
	}
	if len(w.pushed()) != 0 || len(w.forge.Merged) != 0 {
		t.Fatalf("pushes %v merged %v", w.pushed(), w.forge.Merged)
	}
}
