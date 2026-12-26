package e2e

// The end-to-end test of v2.17 (SPEC G1, G2), with the real binary, cmd/fakeclaude and cmd/fakegh: plans added
// to a running flow with `wavego flow add`, one that overlaps the flow's plan and waits for its merge, one that
// does not and starts at once; and the Flows page of `wavego serve` drawing the flow as a tree.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// addFlow runs `wavego flow add` with args and returns its JSON answer.
func addFlow(t *testing.T, h *Harness, id string, plans ...string) mcp.FlowCreateOut {
	t.Helper()
	out := mustRun(t, h, 0, append(append([]string{"flow", "add", id}, plans...), "--json")...)
	text := out
	if i := strings.Index(out, "\n{"); i >= 0 && !strings.HasPrefix(out, "{") {
		text = out[i+1:]
	}
	var res mcp.FlowCreateOut
	if err := json.Unmarshal([]byte(text), &res); err != nil {
		t.Fatalf("flow add --json: %v\n%s", err, out)
	}
	return res
}

// flowGraphOf is the first flow graph of the Flows page, its SVG.
func flowGraphOf(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `<svg class="flow-graph-svg"`)
	if i < 0 {
		t.Fatalf("the Flows page has no graph:\n%s", body)
	}
	j := strings.Index(body[i:], "</svg>")
	if j < 0 {
		t.Fatalf("the Flows page's graph does not end:\n%s", body[i:])
	}
	return body[i : i+j+len("</svg>")]
}

// TestE2EV217FlowAddTree: a flow of one plan, alpha; while it runs, `wavego flow add` adds beta, which shares
// alpha's file, and gamma, which does not. gamma waits for nothing and starts before alpha merged; beta waits
// for alpha and starts only after alpha merged; the flow finishes with all three merged. The Flows page served
// by `wavego serve` draws the flow as an SVG with three boxes and one line, alpha to beta, whose title is the
// shared file, with Add plans offered while the flow runs (SPEC G1, G2).
func TestE2EV217FlowAddTree(t *testing.T) {
	fullSet(t)
	t.Parallel()
	alpha := flowPlan{name: "alpha", prefix: "ga", title: "Plan alpha", pkg: "3.1", file: "shared/a.txt", sleepMS: 3000}
	beta := flowPlan{name: "beta", prefix: "gb", title: "Plan beta", pkg: "3.2", file: "shared/a.txt"}
	// gamma commits late, yet under the 10s stall limit: fakeclaude's integration merges every unmerged wt/
	// branch of the repository, so gamma's package branch must not have a commit while alpha integrates
	// (asserted below).
	gamma := flowPlan{name: "gamma", prefix: "gc", title: "Plan gamma", pkg: "3.3", file: "other/g.txt", sleepMS: 7000}
	h, f := flowHarness(t, nil, alpha, beta, gamma)
	head := h.Git("rev-parse", "HEAD")
	base := h.Serve()

	id := createFlow(t, h, alpha.name).Flow
	res := addFlow(t, h, id, beta.name, gamma.name)
	if res.DryRun || res.Flow != id || len(res.Plans) != 2 {
		t.Fatalf("flow add: %+v; want beta and gamma added to %s", res, id)
	}
	for _, p := range res.Plans {
		switch p.Plan {
		case beta.name:
			if !slices.Equal(p.WaitsFor, []string{alpha.name}) || len(p.Why) != 1 || !strings.Contains(p.Why[0], alpha.file) {
				t.Errorf("beta waits for %q because %q; want alpha, sharing %s", p.WaitsFor, p.Why, alpha.file)
			}
		case gamma.name:
			if len(p.WaitsFor) != 0 {
				t.Errorf("gamma waits for %q; want nothing", p.WaitsFor)
			}
		default:
			t.Errorf("flow add answered plan %q", p.Plan)
		}
	}
	st, _ := flowState(h, id)
	if names := func() (n []string) {
		for _, p := range st.Plans {
			n = append(n, p.Name)
		}
		return n
	}(); !slices.Equal(names, []string{alpha.name, beta.name, gamma.name}) {
		t.Errorf("the flow's plans after the add: %q; want alpha, beta, gamma in that order", names)
	}

	// The page while the flow runs: three boxes, one line from alpha to beta titled with the shared file, and
	// the Add plans control.
	code, _, body := Get(t, base+"/flows")
	if code != 200 {
		t.Fatalf("GET /flows: %d\n%s", code, body)
	}
	checkTree(t, body, alpha, beta, gamma)
	if !strings.Contains(body, `<details class="fold flow-add" data-flow="`+id+`"`) {
		t.Errorf("the Flows page offers no Add plans on the running flow %s", id)
	}
	if !strings.Contains(body, "3 plans, 2 at once at most") {
		t.Errorf("the Flows page lacks \"3 plans, 2 at once at most\"")
	}

	st = waitFlow(t, h, id, "the flow finished", func(st flow.State) bool { return st.Status == flow.FlowFinished })
	if !planIs(flow.PlanMerged, alpha.name, beta.name, gamma.name)(st) {
		t.Fatalf("the finished flow: %+v, want every plan merged\n%s", st.Plans, flowDump(t, h, id))
	}

	// The order of events: both plans added in one go; gamma started before alpha merged, beta after.
	evs := flowEvents(t, h, id)
	for _, p := range []flowPlan{beta, gamma} {
		if eventIndex(evs, 0, flow.EventAdded, p.name) < 0 {
			t.Errorf("no %s event for %s", flow.EventAdded, p.name)
		}
	}
	merged := eventIndex(evs, 0, "plan.merged", alpha.name)
	if g := eventIndex(evs, 0, "plan.started", gamma.name); g < 0 || merged < 0 || g > merged {
		t.Errorf("gamma started at event %d, alpha merged at %d: gamma waits for nothing\n%s", g, merged, flowDump(t, h, id))
	}
	if b := eventIndex(evs, 0, "plan.started", beta.name); b < 0 || b < merged {
		t.Errorf("beta started at event %d, alpha merged at %d: beta waits for alpha\n%s", b, merged, flowDump(t, h, id))
	}

	// The code: each plan's pull request merged into main; beta's branch holds alpha's merge; alpha's and
	// gamma's runs did not mix.
	for _, p := range []flowPlan{alpha, beta, gamma} {
		got := f.ReadPR(planOf(st, p.name).PR)
		if got.Head != p.head() || got.Base != Base || got.State != "merged" {
			t.Errorf("%s's pull request: %+v; want %s into %s, merged", p.name, got, p.head(), Base)
		}
	}
	if remoteHas(h, f, alpha.head(), gamma.file) || remoteHas(h, f, gamma.head(), alpha.file) {
		t.Errorf("alpha's and gamma's branches hold each other's file: their runs mixed")
	}
	if got := remoteGit(h, f, "show", Base+":"+beta.file); got+"\n" != beta.text() {
		t.Errorf("%s on %s is %q, want beta's", beta.file, Base, got)
	}
	if !remoteHas(h, f, Base, gamma.file) {
		t.Errorf("%s is not on %s", gamma.file, Base)
	}

	// The page once the flow finished: the same tree, every box merged, no Add plans.
	_, _, body = Get(t, base+"/flows?tab=finished")
	svg := checkTree(t, body, alpha, beta, gamma)
	if n := strings.Count(svg, `<g class="fg-node fg-done"`); n != 3 {
		t.Errorf("the finished flow's graph has %d merged boxes, want 3:\n%s", n, svg)
	}
	if strings.Contains(body, `<details class="fold flow-add" data-flow="`+id+`"`) {
		t.Errorf("the Flows page offers Add plans on the finished flow %s", id)
	}
	mainUnchanged(t, h, head)
}

// checkTree checks the Flows page's graph: one box per plan and one line, from alpha to beta, titled with the
// file they share. It returns the SVG.
func checkTree(t *testing.T, body string, alpha, beta, gamma flowPlan) string {
	t.Helper()
	svg := flowGraphOf(t, body)
	if n := strings.Count(svg, `<g class="fg-node`); n != 3 {
		t.Errorf("the graph has %d boxes, want 3:\n%s", n, svg)
	}
	for _, p := range []flowPlan{alpha, beta, gamma} {
		if !strings.Contains(svg, `data-plan="`+p.name+`"`) {
			t.Errorf("the graph has no box for %s:\n%s", p.name, svg)
		}
	}
	if n := strings.Count(svg, `<g class="fg-edge"`); n != 1 {
		t.Errorf("the graph has %d lines, want 1:\n%s", n, svg)
	}
	edge := `<g class="fg-edge" data-from="` + alpha.name + `" data-to="` + beta.name + `"><title>`
	i := strings.Index(svg, edge)
	if i < 0 {
		t.Errorf("the graph has no line from alpha to beta:\n%s", svg)
		return svg
	}
	if title, _, _ := strings.Cut(svg[i+len(edge):], "</title>"); !strings.Contains(title, alpha.file) {
		t.Errorf("the line from alpha to beta is titled %q; want the shared %s", title, alpha.file)
	}
	return svg
}
