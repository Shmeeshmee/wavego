package cli

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
)

// v2.22 SPEC S2: flow status shows the parts of a plan's stack as "prs #12 #13 #14"; a plan with one pull
// request shows its address as before.
func TestFlowStatusShowsTheParts(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.seed()
	st := f.states[flowID]
	st.Plans[1] = flow.PlanState{Name: "b", State: flow.PlanLanding, Land: "land-20261221-010000", PR: 12,
		PRURL: "https://github.com/o/r/pull/12", PRs: []int{12, 13, 14},
		PRURLs: []string{"https://github.com/o/r/pull/12", "https://github.com/o/r/pull/13", "https://github.com/o/r/pull/14"}}
	f.states[flowID] = st
	out, err := flowCmd(t, "flow", "status", flowID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "land land-20261221-010000 prs #12 #13 #14\n") {
		t.Errorf("status shows no parts:\n%s", out)
	}
	if !strings.Contains(out, "run a-20261220-130100 https://github.com/o/r/pull/21\n") {
		t.Errorf("a plan with one pull request changed:\n%s", out)
	}
}
