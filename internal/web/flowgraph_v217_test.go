package web

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

var updateFlowGraph = flag.Bool("update-flowgraph", false, "rewrite the flow graph golden files in testdata/flowgraph")

// fakeFlowsV217 is fakeFlows that also gives each flow's lanes and adds plans: it records every add.
type fakeFlowsV217 struct {
	*fakeFlows
	lanes   map[string]flow.Lanes
	addOut  flow.CreateOut
	addErr  error
	added   []string // "<project> <id> <plans,> <dry>"
	laneErr error
}

func (f *fakeFlowsV217) FlowLanes(id string) (flow.Lanes, error) { return f.lanes[id], f.laneErr }
func (f *fakeFlowsV217) AddFlow(_ context.Context, project, id string, plans []string, dry bool) (flow.CreateOut, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := "false"
	if dry {
		d = "true"
	}
	f.added = append(f.added, project+" "+id+" "+strings.Join(plans, ",")+" "+d)
	return f.addOut, f.addErr
}

var (
	_ FlowLanes = (*fakeFlowsV217)(nil)
	_ FlowAdder = (*fakeFlowsV217)(nil)
)

// sevenPlans is a flow of seven plans with every state, runs and pull requests.
func sevenPlans() ([]string, map[string][]string, map[string][]string, map[string]flow.PlanState) {
	plans := []string{"core", "api", "store", "web-ui", "docs", "cli", "e2e"}
	deps := map[string][]string{
		"api":    {"core"},
		"store":  {"core"},
		"web-ui": {"api"},
		"cli":    {"api", "store"},
		"e2e":    {"web-ui", "cli", "docs"},
	}
	why := map[string][]string{
		"api":    {"shares internal/core/types.go"},
		"store":  {"shares internal/core/store.go"},
		"web-ui": {"shares internal/api/routes.go"},
		"cli":    {"shares internal/api/client.go", "shares the service db"},
		"e2e":    {"shares internal/e2e/web_test.go", "shares internal/e2e/cli_test.go", "shares docs/E2E.md"},
	}
	state := map[string]flow.PlanState{
		"core":   {Name: "core", State: flow.PlanMerged, Run: "run-core", PR: 11, PRURL: "https://github.com/acme/app/pull/11"},
		"api":    {Name: "api", State: flow.PlanLanding, Run: "run-api", Land: "land-api", PR: 12, PRURL: "https://github.com/acme/app/pull/12"},
		"store":  {Name: "store", State: flow.PlanStuck, Run: "run-store", PR: 13, PRURL: "javascript:alert(1)"},
		"web-ui": {Name: "web-ui", State: flow.PlanWaiting},
		"docs":   {Name: "docs", State: flow.PlanRunning, Run: "run-docs"},
		"cli":    {Name: "cli", State: flow.PlanSkipped},
		"e2e":    {Name: "e2e", State: flow.PlanWaiting},
	}
	return plans, deps, why, state
}

// TestFlowGraphGolden: the SVG of a chain, two independent plans, a diamond (one plan waiting for two) and a
// flow of seven plans is as recorded (go test -run TestFlowGraphGolden -update-flowgraph rewrites them), and
// each is well-formed XML.
func TestFlowGraphGolden(t *testing.T) {
	t.Parallel()
	p7, d7, w7, s7 := sevenPlans()
	titled := map[string]PlanInfo{"core": {Title: "The core <types>"}, "docs": {Title: "A title longer than the thirty-four characters", Done: 2, Total: 5}}
	cases := []struct {
		name  string
		plans []string
		deps  map[string][]string
		why   map[string][]string
		state map[string]flow.PlanState
		info  map[string]PlanInfo
	}{
		{"chain", []string{"a", "b", "c"}, map[string][]string{"b": {"a"}, "c": {"b"}},
			map[string][]string{"b": {"shares x.go"}, "c": {"shares y.go"}}, nil, nil},
		{"independent", []string{"left", "right"}, nil, nil, map[string]flow.PlanState{
			"left": {Name: "left", State: flow.PlanRunning, Run: "r1"}, "right": {Name: "right", State: flow.PlanWaiting}}, nil},
		{"diamond", []string{"base", "one", "two", "top"},
			map[string][]string{"one": {"base"}, "two": {"base"}, "top": {"one", "two"}},
			map[string][]string{"one": {"shares a.go"}, "two": {"shares b.go"}, "top": {"shares c.go", "shares the service redis"}}, nil, nil},
		{"seven", p7, d7, w7, s7, nil},
		{"titled", p7, d7, w7, s7, titled},
	}
	for _, c := range cases {
		got := string(FlowGraph(c.plans, c.deps, c.why, c.state, c.info))
		path := filepath.Join("testdata", "flowgraph", c.name+".svg")
		if *updateFlowGraph {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(got+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v (run with -update-flowgraph to record it)", c.name, err)
		}
		if got+"\n" != string(want) {
			t.Errorf("%s: the SVG differs from %s:\n%s", c.name, path, got)
		}
		if err := wellFormed(got); err != nil {
			t.Errorf("%s: not well-formed: %v", c.name, err)
		}
	}
}

func wellFormed(s string) error {
	d := xml.NewDecoder(strings.NewReader(s))
	for {
		_, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// TestFlowGraphLayout: columns by depth (a plan one column right of its deepest dependency), plans of one
// column in the flow's order, the widest column as "at once", and unknown dependencies and cycles left out.
func TestFlowGraphLayout(t *testing.T) {
	t.Parallel()
	p7, d7, w7, s7 := sevenPlans()
	nodes, rows, edges, widest := flowLayout(p7, d7, w7, s7)
	cols := map[string]int{}
	row := map[string]int{}
	for i, n := range nodes {
		cols[n.Name], row[n.Name] = n.Column, rows[i]
	}
	if want := map[string]int{"core": 0, "docs": 0, "api": 1, "store": 1, "web-ui": 2, "cli": 2, "e2e": 3}; !reflect.DeepEqual(cols, want) {
		t.Errorf("columns: %v, want %v", cols, want)
	}
	if row["core"] != 0 || row["docs"] != 1 || row["web-ui"] != 0 || row["cli"] != 1 {
		t.Errorf("rows: %v", row)
	}
	if widest != 2 || len(edges) != 8 {
		t.Errorf("widest %d, %d edges", widest, len(edges))
	}
	if nodes[0].RunURL != "/runs/run-core" || nodes[0].PRURL != "https://github.com/acme/app/pull/11" || nodes[2].PRURL != "" {
		t.Errorf("links: %+v", nodes)
	}
	for in, want := range map[string]string{
		flowAtOnce(p7, d7): "7 plans, 2 at once at most",
		flowAtOnce([]string{"a", "b", "c"}, map[string][]string{"b": {"a"}, "c": {"b"}}): "3 plans, 1 at once at most",
		flowAtOnce([]string{"a", "b"}, nil):                                              "2 plans, 2 at once at most",
		flowAtOnce([]string{"solo"}, nil):                                                "1 plan, 1 at once at most",
		flowAtOnce(nil, nil):                                                             "",
	} {
		if in != want {
			t.Errorf("at once: %q, want %q", in, want)
		}
	}
	// a dependency outside the flow is no line; a cycle is cut, never a hang
	nodes, _, edges, _ = flowLayout([]string{"x", "y"}, map[string][]string{"x": {"y", "ghost"}, "y": {"x"}}, nil, nil)
	if len(nodes) != 2 || len(edges) != 2 {
		t.Errorf("cycle: %+v %+v", nodes, edges)
	}
	if FlowGraph(nil, nil, nil, nil, nil) != "" {
		t.Error("no plan draws a graph")
	}
}

// TestFlowGraphStatesAndTitles: each state's pill has the colours of the page's badge for it; the reasons are
// the lines' titles; names and reasons are escaped; a link that is not http(s) is dropped.
func TestFlowGraphStatesAndTitles(t *testing.T) {
	t.Parallel()
	p7, d7, w7, s7 := sevenPlans()
	svg := string(FlowGraph(p7, d7, w7, s7, nil))
	for plan, class := range map[string]string{
		"core": "fg-done", "api": "fg-running", "store": "fg-failed", "web-ui": "fg-waiting", "docs": "fg-running", "cli": "fg-muted",
	} {
		if want := `<g class="fg-node ` + class + `" data-plan="` + plan + `">`; !strings.Contains(svg, want) {
			t.Errorf("the graph lacks %q", want)
		}
	}
	for state, badge := range map[string]string{flow.PlanWaiting: "waiting", flow.PlanRunning: "running", flow.PlanLanding: "running",
		flow.PlanMerged: "done", flow.PlanStuck: "failed", flow.PlanSkipped: "muted"} {
		if fgState(state) != "fg-"+badge || flowBadge(state) != "badge badge-"+badge {
			t.Errorf("%s: %s, badge %s", state, fgState(state), flowBadge(state))
		}
		if !strings.Contains(flowsCSS(t), ".fg-"+badge+" .fg-pill { fill: var(--"+badge+"-bg); }") {
			t.Errorf("the page has no pill colour for %s", badge)
		}
	}
	for _, want := range []string{
		`<g class="fg-edge" data-from="api" data-to="cli"><title>shares internal/api/client.go</title>`,
		`<g class="fg-edge" data-from="store" data-to="cli"><title>shares the service db</title>`,
		`<g class="fg-edge" data-from="docs" data-to="e2e"><title>shares docs/E2E.md</title>`,
		`<a class="fg-link" href="/runs/run-core"><text`, `<a class="fg-link" href="https://github.com/acme/app/pull/11"><text`, `>#11</text>`,
		`aria-label="the flow as a graph: 7 plans, 2 at once at most"`,
	} {
		if !strings.Contains(svg, want) {
			t.Errorf("the graph lacks %q", want)
		}
	}
	if strings.Contains(svg, "javascript:") || strings.Contains(svg, ">#13<") {
		t.Error("the graph links an unsafe pull request")
	}
	esc := string(FlowGraph([]string{"<b>x</b>", "a-very-long-plan-name-that-does-not-fit"}, map[string][]string{"a-very-long-plan-name-that-does-not-fit": {"<b>x</b>"}},
		map[string][]string{"a-very-long-plan-name-that-does-not-fit": {`shares "q" & <s>`}}, nil, nil))
	if strings.Contains(esc, "<b>") || !strings.Contains(esc, "&lt;b&gt;x&lt;/b&gt;") || !strings.Contains(esc, "<title>shares &#34;q&#34; &amp; &lt;s&gt;</title>") ||
		!strings.Contains(esc, ">a-very-long-plan-name-t…</text>") || !strings.Contains(esc, "<title>a-very-long-plan-name-that-does-not-fit</title>") {
		t.Errorf("escaping or cutting: %s", esc)
	}
	if err := wellFormed(esc); err != nil {
		t.Errorf("not well-formed: %v", err)
	}
	// a preview has no state: no pill
	if pv := string(FlowGraph([]string{"a"}, nil, nil, nil, nil)); strings.Contains(pv, "fg-pill") || !strings.Contains(pv, `<g class="fg-node" data-plan="a">`) {
		t.Errorf("preview box: %s", pv)
	}
}

// flowsCSS is the stylesheet of the graphs, which the Flows page links beside its own.
func flowsCSS(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("static", "graph.css"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func v217Flows() *fakeFlowsV217 {
	f := &fakeFlowsV217{fakeFlows: newFakeFlows()}
	p7, d7, w7, s7 := sevenPlans()
	var ps []flow.PlanState
	for _, p := range p7 {
		ps = append(ps, s7[p])
	}
	f.list = []flow.State{
		{Meta: flow.Meta{ID: "flow-20261220-130000", Name: "night", Project: storetest.ProjectA, Repo: storetest.RepoA, Target: "main", Plans: p7},
			Status: flow.FlowRunning, Plans: ps},
		{Meta: flow.Meta{ID: "flow-20261219-100000", Name: "old", Project: storetest.ProjectA, Repo: storetest.RepoA, Target: "main", Plans: []string{"x"}},
			Status: flow.FlowFinished, Plans: []flow.PlanState{{Name: "x", State: flow.PlanMerged}}},
	}
	f.lanes = map[string]flow.Lanes{"flow-20261220-130000": {Deps: d7, Why: w7}}
	return f
}

var graphRe = regexp.MustCompile(`(?s)<svg class="flow-graph-svg".*?</svg>`)

var scriptRe = regexp.MustCompile(`(?s)<script\b.*?</script>`)

// TestFlowsPageGraph: with the script off (every script removed), the page shows each flow's "at once" line
// and graph above its table; the graph is the one FlowGraph draws; a running flow has Add plans with the free
// plans not in it, a finished one has not; a page without lanes shows the tables alone.
func TestFlowsPageGraph(t *testing.T) {
	t.Parallel()
	f := v217Flows()
	a := flowsServer(t, f.fakeFlows)
	a.s.ctl = f
	rec := a.do("GET", "/flows", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /flows: %d %s", rec.Code, rec.Body)
	}
	body := scriptRe.ReplaceAllString(rec.Body.String(), "")
	card := flowCard(t, body, "flow-20261220-130000")
	p7, d7, w7, s7 := sevenPlans()
	svg := graphRe.FindString(card)
	if plain := string(FlowGraph(p7, d7, w7, s7, nil)); strings.Count(svg, `class="fg-node`) != strings.Count(plain, `class="fg-node`) {
		t.Errorf("the card's graph lacks plans: %s", svg)
	}
	iLine, iSVG, iTable := strings.Index(card, `<p class="meta flow-atonce">7 plans, 2 at once at most</p>`), strings.Index(card, "<svg"), strings.Index(card, `<table class="table data-table flow-table">`)
	if iLine < 0 || iSVG < 0 || iTable < 0 || !(iLine < iSVG && iSVG < iTable) {
		t.Errorf("the card lacks the line, the graph and the table in that order: %d %d %d\n%s", iLine, iSVG, iTable, card)
	}
	if !strings.Contains(card, `<div class="flow-graph">`) || !strings.Contains(flowsCSS(t), ".flow-graph { overflow-x: auto;") {
		t.Error("the graph does not scroll sideways")
	}
	for _, want := range []string{`<details class="fold flow-add" data-flow="flow-20261220-130000"`, `>Add plans</summary>`,
		`class="flow-add-pick" value="beta"`, `class="flow-add-pick" value="gamma"`, `>Yes, add them</button>`} {
		if !strings.Contains(card, want) {
			t.Errorf("the running flow lacks %q", want)
		}
	}
	if strings.Count(body, `class="fold flow-add"`) != 1 {
		t.Error("a flow that does not run offers Add plans")
	}
	if err := wellFormed(svg); err != nil {
		t.Error(err)
	}
	var p FlowsPage
	if old := a.do("GET", "/flows?tab=finished", "", "").Body.String(); !strings.Contains(old, `id="flow-flow-20261219-100000"`) || strings.Contains(old, "flow-add\"") {
		t.Error("the finished flow is missing, or offers Add plans")
	}
	if err := json.Unmarshal(a.do("GET", "/api/flows", "", "").Body.Bytes(), &p); err != nil || p.Flows[0].AtOnce != "7 plans, 2 at once at most" ||
		!p.Flows[0].CanAdd || !reflect.DeepEqual(p.Flows[0].AddPlans, []string{"beta", "gamma"}) || p.Flows[1].CanAdd {
		t.Errorf("GET /api/flows: %v %+v", err, p.Flows)
	}

	// without FlowLanes and FlowAdder: the tables alone, no Add plans
	plain := flowsServer(t, f.fakeFlows).do("GET", "/flows", "", "").Body.String()
	if strings.Contains(plain, `<svg class="flow-graph-svg"`) || strings.Contains(plain, `class="fold flow-add"`) || !strings.Contains(plain, `data-plan="e2e"`) {
		t.Error("a page without lanes draws a graph or offers Add plans")
	}
	// lanes that cannot be read are named
	f.laneErr = errors.New("no events")
	if got := a.do("GET", "/flows", "", "").Body.String(); !strings.Contains(got, "the lanes of flow-20261220-130000 cannot be read: no events") {
		t.Error("a lanes error is not shown")
	}
}

// TestFlowsPreviewGraph: the preview's answer carries the graph of the plans not yet started and its line; a
// refused preview carries none.
func TestFlowsPreviewGraph(t *testing.T) {
	t.Parallel()
	f := newFakeFlows()
	f.out = flow.CreateOut{Target: "main", Lanes: flow.Lanes{
		Deps: map[string][]string{"beta": {"gamma"}}, Why: map[string][]string{"beta": {"shares internal/land/pr.go"}}, Lanes: [][]string{{"gamma", "beta"}}}}
	a := flowsServer(t, f)
	rec := a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["gamma","beta"]}`)
	var pv FlowPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &pv); err != nil || pv.AtOnce != "2 plans, 1 at once at most" ||
		string(pv.Graph) != string(FlowGraph([]string{"gamma", "beta"}, f.out.Lanes.Deps, f.out.Lanes.Why, nil, nil)) ||
		!strings.Contains(string(pv.Graph), "<title>shares internal/land/pr.go</title>") {
		t.Errorf("preview: %v %s", err, rec.Body)
	}
	f.out = flow.CreateOut{Problems: []string{"alpha has an unfinished run"}}
	rec = a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["alpha"]}`)
	if strings.Contains(rec.Body.String(), `"graph"`) {
		t.Errorf("a refused preview has a graph: %s", rec.Body)
	}
}

// TestFlowsAdd: Add plans calls AddFlow with the flow's project, its id and the plans sent, trimmed and once
// each, not as a dry run, after the second click; it is refused without the token, the confirmation, a flow or
// a plan, for a flow that has ended or does not exist, and on a page that cannot add; refusals are named.
func TestFlowsAdd(t *testing.T) {
	t.Parallel()
	f := v217Flows()
	a := flowsServer(t, f.fakeFlows)
	a.s.ctl = f
	add := `{"action":"add","flow":"flow-20261220-130000","plans":["beta"," gamma ","beta"],"confirm":true}`
	if rec := a.do("POST", "/api/flows", "", add); rec.Code != http.StatusForbidden {
		t.Errorf("add without the token: %d", rec.Code)
	}
	for body, want := range map[string]string{
		`{"action":"add","flow":"flow-20261220-130000","plans":["beta"]}`:                 "second click",
		`{"action":"add","plans":["beta"],"confirm":true}`:                                "names no flow",
		`{"action":"add","flow":"flow-20261220-130000","plans":[" "],"confirm":true}`:     "at least one plan",
		`{"action":"add","flow":"flow-20261219-100000","plans":["beta"],"confirm":true}`:  "has ended (finished); start a new flow",
		`{"action":"add","flow":"flow-nope","plans":["beta"],"confirm":true}`:             "no flow flow-nope",
		`{"action":"grow","flow":"flow-20261220-130000","plans":["beta"],"confirm":true}`: "not preview, start, add, stop or resume",
	} {
		if rec := a.do("POST", "/api/flows", testToken, body); rec.Code < 400 || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if len(f.added) != 0 {
		t.Fatalf("a refused add called AddFlow: %v", f.added)
	}
	rec := a.do("POST", "/api/flows", testToken, add)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Flow flow-20261220-130000: 2 plans added at the end (beta, gamma).") {
		t.Errorf("add: %d %s", rec.Code, rec.Body)
	}
	if want := []string{storetest.ProjectA + " flow-20261220-130000 beta,gamma false"}; !reflect.DeepEqual(f.added, want) {
		t.Errorf("AddFlow got %v, want %v", f.added, want)
	}
	f.addOut = flow.CreateOut{Problems: []string{"beta is already in the flow"}}
	if rec := a.do("POST", "/api/flows", testToken, add); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "The plans were not added: beta is already in the flow.") {
		t.Errorf("refused add: %d %s", rec.Code, rec.Body)
	}
	f.addOut, f.addErr = flow.CreateOut{}, errors.New("the flow has ended: start a new flow")
	if rec := a.do("POST", "/api/flows", testToken, add); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "The flow has ended: start a new flow.") {
		t.Errorf("failed add: %d %s", rec.Code, rec.Body)
	}
	// a page whose Control cannot add
	if rec := flowsServer(t, newFakeFlows()).do("POST", "/api/flows", testToken, add); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("add without FlowAdder: %d %s", rec.Code, rec.Body)
	}
}

// TestFlowsAddScript: flows.js posts the body the server takes for Add plans, and inserts the preview's graph.
func TestFlowsAddScript(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("static", "flows.js"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "g.innerHTML = d.graph") || !strings.Contains(string(src), "post(addBody(add.getAttribute('data-flow'), plans))") {
		t.Error("flows.js does not insert the preview's graph or post the add body")
	}
	out, err := nodetest.Run(t, "", "-e", flowsAddNodeTest, path)
	if err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
	// what the script posts is what the server takes
	var b flowBody
	if err := json.Unmarshal([]byte(strings.TrimSpace(out[strings.Index(out, "{"):])), &b); err != nil ||
		!reflect.DeepEqual(b, flowBody{Action: "add", Flow: "flow-1", Plans: []string{"b", "a"}, Confirm: true}) {
		t.Errorf("the add body: %v %+v", err, b)
	}
}

const flowsAddNodeTest = `
const assert = require('assert');
const f = require(process.argv[1]);
const b = f.addBody('flow-1', ['b', 'a']);
assert.deepStrictEqual(b, {action: 'add', flow: 'flow-1', plans: ['b', 'a'], confirm: true});
console.log('ok');
console.log(JSON.stringify(b));
`
