package brief

import (
	"strings"
	"testing"
)

// TestRunnerRulesAsk: the runner rules say when to ask in at most 12 lines (v2.12 SPEC Q7), and the report
// template carries STATUS: question, QUESTION: and DEFAULT:.
func TestRunnerRulesAsk(t *testing.T) {
	const head = "## Ask instead of guessing when\n"
	i := strings.Index(runnerRules, head)
	if i < 0 {
		t.Fatal("the runner rules have no section on asking")
	}
	section := runnerRules[i+len(head):]
	section = section[:strings.Index(section, "\n## ")]
	if n := len(strings.Split(strings.TrimSpace(section), "\n")); n > 12 {
		t.Errorf("the section on asking has %d lines, at most 12", n)
	}
	for _, want := range []string{"the choice is the owner's", "money", "deleting or migrating data", "security",
		"an external service", "left open on purpose", "throw away most of this", "`QUESTIONS FOR A PERSON`",
		"commit what is finished", "leave the tree clean", "Then end", "continued in this same session"} {
		if !strings.Contains(strings.Join(strings.Fields(section), " "), want) {
			t.Errorf("the section on asking does not say %q", want)
		}
	}
	for _, want := range []string{"nobody answers during the\nsession; a question ends it", "STATUS: done | stopped | question\n",
		"\nQUESTION: <only if question: numbered lines>\n", "\nDEFAULT: <only if question:"} {
		if !strings.Contains(runnerRules, want) {
			t.Errorf("the runner rules do not say %q", want)
		}
	}
	if strings.Contains(runnerRules, "until the whole run is over") {
		t.Error("the rules still say nobody answers until the run is over")
	}
}
