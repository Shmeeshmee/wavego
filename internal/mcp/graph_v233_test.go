package mcp

import (
	"strings"
	"testing"
)

// v2.33 SPEC G1: a graph plan without "# merge-check:" is accepted with a warning.
func TestCheckPlanMergeCheck(t *testing.T) {
	for head, want := range map[string]bool{"": true, "# merge-check: make check\n": false} {
		problems, warnings := CheckPlan(memSource{name: "p", files: map[string][]byte{
			"RUN.tsv":                []byte("# prefix: demo\n" + head + "# package\ttitle\tafter\n1.1\tOne\t-\n"),
			"IMPLEMENTATION_PLAN.md": []byte("### 1.1 One\n\nDo.\n")}})
		if got := strings.Contains(strings.Join(warnings, "\n"), "merge-check"); len(problems) > 0 || got != want {
			t.Errorf("%q: problems %v, warnings %q", head, problems, warnings)
		}
	}
}
