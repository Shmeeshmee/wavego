package brief

import (
	"errors"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// v25Report is a package report as the runner rules ask for it.
const v25Report = `PACKAGE: 1.3 Reports read whatever their wrapping
STATUS: done
COMMIT: abc1234
BUILT: the reader
CHECKS: make check passed
READINGS: none
integration: none
DEFERRED: none
QUESTIONS FOR A PERSON: none
`

// TestStatusWrappings reads the same report alike, whatever it is wrapped in (v2.5 SPEC §4).
func TestStatusWrappings(t *testing.T) {
	stopped := strings.Replace(v25Report, "STATUS: done", "STATUS: stopped", 1)
	for _, c := range []struct{ name, in, want string }{
		{"plain", v25Report, "done"},
		{"plain stopped", stopped, "stopped"},
		{"fence", "```\n" + v25Report + "```\n", "done"},
		{"fence with a language tag", "```markdown\n" + v25Report + "```", "done"},
		{"tilde fence with a tag", "~~~text\n" + v25Report + "~~~\n", "done"},
		{"fence stopped", "```text\n" + stopped + "```\n", "stopped"},
		{"after a paragraph", "I finished the package; here is the report.\n\nIt went well.\n\n" + v25Report, "done"},
		{"after a paragraph, fenced", "Here is the report:\n\n```\n" + v25Report + "```\n", "done"},
		{"after a code example, fenced", "The parser:\n```go\nfunc f() {}\n```\nThe report:\n```\n" + v25Report + "```\n", "done"},
		{"heading", strings.Replace(v25Report, "STATUS: done", "## STATUS: done", 1), "done"},
		{"heading on both", strings.NewReplacer("PACKAGE:", "# PACKAGE:", "STATUS: done", "## STATUS: done").Replace(v25Report), "done"},
		{"bold key", strings.Replace(v25Report, "STATUS: done", "**STATUS:** done", 1), "done"},
		{"bold key in a fence", "```\n" + strings.Replace(v25Report, "STATUS: done", "**STATUS:** done", 1) + "```", "done"},
		{"lower case", strings.Replace(v25Report, "STATUS: done", "status: done", 1), "done"},
		{"mixed case", strings.Replace(v25Report, "STATUS: done", "Status: Done", 1), "done"},
		{"CRLF in a fence", strings.ReplaceAll("```\n"+v25Report+"```\n", "\n", "\r\n"), "done"},
		// the template the brief shows stays unread, as before
		{"template only", "```\nPACKAGE: 1.3 <title>\nSTATUS: done | stopped\n```\n", ""},
		{"template then the report", "Format:\n```\nSTATUS: done | stopped\n```\n" + stopped, "stopped"},
		{"no status", "PACKAGE: 1.3 x\nCOMMIT: none\n", ""},
		{"status after the wrapping fence", "```\nPACKAGE: 1.3 x\n```\nSTATUS: done\n", "done"},
	} {
		if got := Status(c.in); got != c.want {
			t.Errorf("%s: Status = %q, want %q\n%s", c.name, got, c.want, c.in)
		}
	}
}

// TestReadStatusUnreadable: a report that cannot be read gives ErrReportUnreadable and quotes its first 200
// characters.
func TestReadStatusUnreadable(t *testing.T) {
	if s, err := ReadStatus("```\n" + v25Report + "```"); s != "done" || err != nil {
		t.Fatalf("ReadStatus of a fenced report = %q, %v", s, err)
	}
	long := "I could not finish: " + strings.Repeat("é", 300)
	s, err := ReadStatus(long)
	if s != "" || !errors.Is(err, core.ErrReportUnreadable) {
		t.Fatalf("ReadStatus = %q, %v; want ErrReportUnreadable", s, err)
	}
	want := string([]rune(long)[:200])
	if !strings.Contains(err.Error(), `"`+want+`"…`) || strings.Contains(err.Error(), want+"é") {
		t.Errorf("the reason should quote the first 200 characters:\n%s", err)
	}
	_, err = ReadStatus("STATUS: maybe\nline two")
	if !errors.Is(err, core.ErrReportUnreadable) || !strings.Contains(err.Error(), `"STATUS: maybe\nline two"`) {
		t.Errorf("short report: %v", err)
	}
	if _, err = ReadStatus("  \n"); !errors.Is(err, core.ErrReportUnreadable) || !strings.Contains(err.Error(), "empty") {
		t.Errorf("empty report: %v", err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("the reason should be one line: %q", err)
	}
}

// TestRunnerRulesV25: the runner rules ask for a commit per step, a time limit on long commands, a plain
// report and the steps done (v2.5 SPEC §4).
func TestRunnerRulesV25(t *testing.T) {
	for _, want := range []string{
		"Commit after each finished step or group of steps",
		"`timeout 20m <command>`",
		"output that shows progress",
		"as plain text, not inside a code block",
		"note in the report which steps are done after each\ncommit",
	} {
		if !strings.Contains(runnerRules, want) {
			t.Errorf("the runner rules lack %q", want)
		}
	}
	if strings.Contains(runnerRules, "exactly one commit") {
		t.Error("the runner rules still ask for exactly one commit")
	}
}
