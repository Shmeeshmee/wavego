package web

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// v2.22 SPEC S2: the Flows page lists every part of a plan's stack with its link, in order; a plan with one
// pull request shows it as before.
func TestFlowsListsTheParts(t *testing.T) {
	t.Parallel()
	f := newFakeFlows()
	meta := flow.Meta{ID: "flow-20261221-010000", Name: "night", Project: storetest.ProjectA, Repo: storetest.RepoA,
		Target: "main", Plans: []string{"stack", "one"}}
	f.list = []flow.State{{Meta: meta, Status: flow.FlowRunning, Plans: []flow.PlanState{
		{Name: "stack", State: flow.PlanLanding, Land: "land-9", PR: 12, PRURL: "https://github.com/acme/app/pull/12",
			PRs:    []int{12, 13, 14},
			PRURLs: []string{"https://github.com/acme/app/pull/12", "javascript:alert(1)", "https://github.com/acme/app/pull/14"}},
		{Name: "one", State: flow.PlanMerged, PR: 8, PRURL: "https://github.com/acme/app/pull/8"},
	}}}
	a := flowsServer(t, f)
	body := a.do("GET", "/flows", "", "").Body.String()
	parts := `<a href="https://github.com/acme/app/pull/12" title="part 1 of 3">#12</a> &middot; ` +
		`<span title="part 2 of 3">#13</span> &middot; ` +
		`<a href="https://github.com/acme/app/pull/14" title="part 3 of 3">#14</a> <span class="meta">(3 parts)</span>`
	for _, want := range []string{parts, `<td><a href="https://github.com/acme/app/pull/8">#8</a></td>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, "javascript:") || strings.Count(body, "parts)") != 1 {
		t.Error("the page shows an unsafe link, or parts for a plan with one pull request")
	}
	var p FlowsPage
	if err := json.Unmarshal(a.do("GET", "/api/flows", "", "").Body.Bytes(), &p); err != nil || len(p.Flows) != 1 {
		t.Fatalf("GET /api/flows: %v %+v", err, p)
	}
	got := p.Flows[0].Plans
	if len(got[0].Parts) != 3 || got[0].Parts[2] != (FlowPart{Part: 3, Of: 3, PR: 14, URL: "https://github.com/acme/app/pull/14"}) ||
		got[0].Parts[1].URL != "" || got[1].Parts != nil {
		t.Errorf("the API's parts: %+v", got)
	}
}
