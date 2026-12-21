package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
)

// v2.22 SPEC S2: wave_flow status gives every part of a split run.
func TestFlowStatusGivesTheParts(t *testing.T) {
	res := StatusResult(flow.State{Plans: []flow.PlanState{
		{Name: "a", PR: 12, PRURL: "https://example.invalid/pull/12", PRs: []int{12, 13},
			PRURLs: []string{"https://example.invalid/pull/12", "https://example.invalid/pull/13"}},
		{Name: "b", PR: 20},
	}})
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), `"prs":[12,13]`) || strings.Count(string(b), `"prs"`) != 1 ||
		!strings.Contains(string(b), `"pr_urls":["https://example.invalid/pull/12","https://example.invalid/pull/13"]`) {
		t.Errorf("status JSON: %s", b)
	}
}
