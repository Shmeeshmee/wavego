package e2e

// The end-to-end test of v2.28's Flows page (SPEC S2, S3), with the real binary, cmd/fakeclaude and cmd/fakegh.

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
)

// TestE2EV228FlowTabs: a flow without a name is on the Active tab while it runs and on the Finished one once it
// finished, each time titled with its plans' titles, not its id; /flows?flow=<id> opens it in both states.
func TestE2EV228FlowTabs(t *testing.T) {
	fullSet(t)
	t.Parallel()
	alpha := flowPlan{name: "alpha", prefix: "ta", title: "repo v3.1: reads the list", pkg: "4.1", file: "shared/a.txt"}
	// The plans share no file, so that they run at once. beta commits late, as in TestE2EV217FlowAddTree: its
	// package branch must not have a commit while alpha integrates.
	beta := flowPlan{name: "beta", prefix: "tb", title: "writes the list (#8)", pkg: "4.2", file: "other/b.txt", sleepMS: 5000}
	const title = "Reads the list, Writes the list"
	h, _ := flowHarness(t, nil, alpha, beta)
	base := h.Serve()
	id := createFlow(t, h, alpha.name, beta.name).Flow

	const active, finished = "/flows", "/flows?tab=finished"
	// shows checks whether a page of flows has the flow, and calls it by its plans.
	shows := func(when, path string, want bool) {
		t.Helper()
		list := sectionOf(t, pageOf(t, base+path), "flows-list")
		_, card, got := strings.Cut(list, `id="flow-`+id+`"`)
		if got != want {
			t.Errorf("%s: %s shows the flow: %v, want %v\n%s", when, path, got, want, list)
		}
		if _, name, _ := strings.Cut(card, `class="heading-title"`); got && !strings.HasPrefix(name[strings.Index(name, ">")+1:], title+"<") {
			t.Errorf("%s: %s does not call the flow %q:\n%s", when, path, title, card)
		}
	}
	shows("running", active, true)
	shows("running", finished, false)
	shows("running", active+"?flow="+id, true)

	st := waitFlow(t, h, id, "the flow finished", func(st flow.State) bool { return st.Status == flow.FlowFinished })
	if !planIs(flow.PlanMerged, alpha.name, beta.name)(st) {
		t.Fatalf("the finished flow: %+v, want both plans merged\n%s", st.Plans, flowDump(t, h, id))
	}
	shows("finished", active, false)
	shows("finished", finished, true)
	shows("finished", active+"?flow="+id, true)
}
