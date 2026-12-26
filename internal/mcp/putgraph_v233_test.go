package mcp

import (
	"strings"
	"testing"
)

// v2.33 SPEC G5: wave_plan put answers a graph plan's longest chain, how many can run at once and its warnings; a
// plan with batches gets no graph.
func TestPlanPutGraph(t *testing.T) {
	e, _ := setupPlans(t)
	put := func(tsv string) string {
		t.Helper()
		out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": map[string]any{
			"RUN.tsv": tsv, "IMPLEMENTATION_PLAN.md": "### 1.1 A\n\nDo.\n\n### 1.2 B\n\nDo.\n\n### 1.3 C\n\nDo.\n"}})
		if isErr || !strings.Contains(out, `"stored":true`) {
			t.Fatal(out)
		}
		return out
	}
	// The fixture's past packages took a minute each.
	head := "# prefix: demo\n# merge-check: make check\n# package\ttitle\tafter\n1.1\tA\t-\n1.2\tB\t1.1\n"
	const implied = "package 1.3 is after 1.1, which 1.2 already waits on"
	out := put(head + "1.3\tC\t1.1\n")
	if !strings.Contains(out, `"graph":{"longest_chain":["1.1","1.2"],"longest_time":"2m","at_once":2}`) ||
		strings.Contains(out, "merge-check") || strings.Contains(out, "already waits on") {
		t.Errorf("answer %s", out)
	}
	if out := put(strings.Replace(head, "# merge-check: make check\n", "", 1) + "1.3\tC\t1.1 1.2\n"); !strings.Contains(out, implied) ||
		!strings.Contains(out, "merge-check") || !strings.Contains(out, `"longest_time":"3m","at_once":1`) {
		t.Errorf("answer %s", out)
	}
	if out := put("# prefix: demo\n# batch: 1.1 1.2 1.3\n# package\ttitle\n1.1\tA\n1.2\tB\n1.3\tC\n"); strings.Contains(out, `"graph"`) {
		t.Errorf("batches: %s", out)
	}
}
