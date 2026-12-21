package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestFlowsPreviewEstimates: a two-lane preview answers the estimates drawn for under the lanes: each plan's
// line, the flow's in bold, the basis in small print, every name escaped; flows.js puts them in the preview.
func TestFlowsPreviewEstimates(t *testing.T) {
	t.Parallel()
	f := newFakeFlows()
	f.out = flow.CreateOut{Target: "main", Lanes: flow.Lanes{Deps: map[string][]string{}, Why: map[string][]string{},
		Lanes: [][]string{{"gamma"}, {"<beta>"}}},
		Estimates: &flow.Estimates{
			Plans: []flow.PlanEstimate{
				{Plan: "gamma", Estimate: core.Estimate{Wall: [3]time.Duration{40 * time.Minute, time.Hour, 90 * time.Minute}, Cost: [3]float64{8, 10.5, 14}, Basis: 20, From: core.EstimateFromProject}},
				{Plan: "<beta>", Estimate: core.Estimate{None: "not enough past packages to estimate (3 found)"}},
			},
			Total: core.Estimate{Wall: [3]time.Duration{70 * time.Minute, 95 * time.Minute, 140 * time.Minute}, Cost: [3]float64{18.4, 24.9, 33}, Basis: 41, From: core.EstimateFromProject},
		}}
	a := flowsServer(t, f)
	rec := a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["gamma","<beta>"]}`)
	var pv FlowPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &pv); err != nil || len(pv.Lanes) != 2 {
		t.Fatalf("preview: %v %s", err, rec.Body)
	}
	got := string(pv.Estimate)
	for _, want := range []string{
		`<p class="flow-estimate" data-plan="gamma">gamma: 1h (40m to 1h30m), $10.50 ($8.00 to $14.00) <small class="meta">from 20 past packages of this project</small></p>`,
		`<p class="flow-estimate" data-plan="&lt;beta&gt;">&lt;beta&gt;: not enough past packages to estimate (3 found)</p>`,
		`<p class="flow-estimate flow-estimate-total"><strong>The flow: 1h35m (1h10m to 2h20m), $24.90 ($18.40 to $33.00)</strong> <small class="meta">from 41 past packages of this project</small></p>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("estimates lack %s:\n%s", want, got)
		}
	}
	if strings.Index(got, "gamma:") > strings.Index(got, "<strong>The flow") {
		t.Errorf("the total comes before the plans:\n%s", got)
	}

	// A refused preview, or one without estimates, has none.
	f.out = flow.CreateOut{Problems: []string{"alpha has an unfinished run"}, Estimates: f.out.Estimates}
	rec = a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["alpha"]}`)
	if strings.Contains(rec.Body.String(), `"estimate"`) {
		t.Errorf("a refused preview has estimates: %s", rec.Body)
	}
	f.out = flow.CreateOut{Target: "main", Lanes: flow.Lanes{Lanes: [][]string{{"gamma"}}}}
	rec = a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["gamma"]}`)
	if strings.Contains(rec.Body.String(), `"estimate"`) {
		t.Errorf("a preview without estimates has some: %s", rec.Body)
	}

	src, err := os.ReadFile(filepath.Join("static", "flows.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "est.innerHTML = d.estimate") {
		t.Error("flows.js does not put the preview's estimates in")
	}
}
