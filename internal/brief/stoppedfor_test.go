package brief

import "testing"

func TestStoppedFor(t *testing.T) {
	const q = "Should `a.go` keep the name of 1.1 or of 1.2?"
	for name, c := range map[string]struct{ report, want string }{
		"with it":        {"STATUS: stopped\nSTOPPED FOR: " + q + "\nCHECKS: none\n", q},
		"first wins":     {"STATUS: stopped\nSTOPPED FOR: " + q + "\nSTOPPED FOR: other\n", q},
		"list marker":    {"STATUS: stopped\n- STOPPED FOR: " + q + "\n", q},
		"bold":           {"**STATUS:** stopped\r\n* **STOPPED FOR:** " + q + "\r\n", q},
		"wrapped line":   {"STATUS: stopped\nSTOPPED FOR: Should `a.go` keep the name\n  of 1.1 or of 1.2?\nCHECKS: none\n", q},
		"stars kept":     {"STATUS: stopped\nSTOPPED FOR: Which of *.go stays?\n", "Which of *.go stays?"},
		"without it":     {"STATUS: stopped\nThe merge stopped for: a reason\n", ""},
		"none":           {"STATUS: done\nSTOPPED FOR: none.\n", ""},
		"empty report":   {"", ""},
		"quoted only":    {"STATUS: stopped\n```\nSTOPPED FOR: an example\n```\n", ""},
		"quoted first":   {"STATUS: stopped\n```\nSTOPPED FOR: an example\n```\nSTOPPED FOR: " + q + "\n", q},
		"whole in fence": {"Here it is:\n\n```\nSTATUS: stopped\nSTOPPED FOR: " + q + "\n```\n", q},
	} {
		if got := StoppedFor(c.report); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
