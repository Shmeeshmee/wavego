package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
)

// SPEC N2: wave_flow status gives the note next to the land it went to.
func TestFlowStatusGivesTheNote(t *testing.T) {
	res := StatusResult(flow.State{Meta: flow.Meta{ID: "flow-20261220-130000"}, Plans: []flow.PlanState{
		{Name: "a", State: flow.PlanLanding, Land: "land-20261220-140000", PR: 21, Note: "keep the old function name"},
		{Name: "b", State: flow.PlanWaiting},
	}})
	if res.Plans[0].Note != "keep the old function name" || res.Plans[1].Note != "" {
		t.Fatalf("plans %+v", res.Plans)
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), `"land":"land-20261220-140000","pr":21,"note":"keep the old function name"`) {
		t.Errorf("status JSON: %s", b)
	}
	if strings.Count(string(b), `"note"`) != 1 {
		t.Errorf("a plan without a note has a note key: %s", b)
	}
}
