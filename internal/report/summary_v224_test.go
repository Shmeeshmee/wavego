package report_test

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/report"
)

// TestTestRunSummary: the short report of a test run has the test header and outcome, not the plan's.
func TestTestRunSummary(t *testing.T) {
	v := testRunView(t)
	sum := report.Summary(v, now)
	for _, want := range []string{"- Test on staging at https://staging.example.test\n", "- Findings: 3\n", "- Filed issues: 2\n"} {
		if !strings.Contains(sum, want) {
			t.Errorf("the summary lacks %q:\n%s", want, sum)
		}
	}
	for _, not := range []string{"Plan:", "feature branch", "| integration |", "Resumes:"} {
		if strings.Contains(sum, not) {
			t.Errorf("the summary has %q:\n%s", not, sum)
		}
	}
}
