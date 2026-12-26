package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// fakeFlows is a Control that also lists, creates, stops and resumes flows: it records every call.
type fakeFlows struct {
	fakeControl
	mu      sync.Mutex
	repos   []FlowRepo
	list    []flow.State
	out     flow.CreateOut
	err     error
	created []flow.CreateIn
	acted   []string // "stop <id>", "resume <id>"
}

func (f *fakeFlows) FlowRepos() ([]FlowRepo, error)              { return f.repos, nil }
func (f *fakeFlows) ListFlows(repo string) ([]flow.State, error) { return f.list, nil }
func (f *fakeFlows) CreateFlow(_ context.Context, in flow.CreateIn) (flow.CreateOut, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, in)
	return f.out, f.err
}
func (f *fakeFlows) StopFlow(id string) (string, error) {
	f.acted = append(f.acted, "stop "+id)
	return "", f.err
}
func (f *fakeFlows) ResumeFlow(_ context.Context, id string) (string, error) {
	f.acted = append(f.acted, "resume "+id)
	return "flow " + id + " resumed", f.err
}

// flowsServer is a page over a store where the stored plan alpha has a running run and beta a finished one;
// gamma never ran.
func flowsServer(t *testing.T, f *fakeFlows) actServer {
	t.Helper()
	st := openTestStore(t)
	var ctl Control
	if f != nil {
		ctl = f
	}
	a := newActServer(t, st, ctl)
	a.s.plans = fakePlans{storetest.ProjectA: {{Name: "gamma"}, {Name: "alpha"}, {Name: "beta"}}}
	setRunSource(t, startedRun(t, st, "al", core.RunKindPlan), core.PlanStore, "alpha")
	setRunSource(t, startedRun(t, st, "be", core.RunKindPlan, ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})), core.PlanStore, "beta")
	return a
}

func newFakeFlows() *fakeFlows {
	return &fakeFlows{repos: []FlowRepo{{Repo: storetest.RepoA, Project: storetest.ProjectA}}}
}

// TestFlowsFormChoices: the form offers the allowed repository and its stored plans with no unfinished run, in
// order, each with up and down buttons, the flow branch checkbox and the two buttons; the navigation links the
// page; the API gives the same choices.
func TestFlowsFormChoices(t *testing.T) {
	t.Parallel()
	a := flowsServer(t, newFakeFlows())
	rec := a.do("GET", "/flows", "", "")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("GET /flows: %d %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<a href="/flows" class="here" aria-current="page">Flows</a>`,
		`<option value="` + storetest.RepoA + `" selected>`,
		`value="beta"`, `value="gamma"`, `data-move="up" aria-label="move beta up"`, `data-move="down" aria-label="move gamma down"`,
		`id="flow-branch"`, `>Preview lanes</button>`, `>Start</button>`, `src="/static/flows.js"`, FlowsNone,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, `value="alpha"`) {
		t.Error("alpha has an unfinished run and is offered")
	}
	if g, ran, b := strings.Index(body, `value="gamma"`), strings.Index(body, `Show plans that already ran <span class="tally">1</span>`), strings.Index(body, `value="beta"`); !(g < ran && ran < b) {
		t.Error("beta, which finished a run, is not behind its button")
	}
	var p FlowsPage
	rec = a.do("GET", "/api/flows", "", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || !p.Available || len(p.Repos) != 1 ||
		!reflect.DeepEqual(p.Repos[0].Plans, []string{"beta", "gamma"}) || !p.Repos[0].Selected {
		t.Errorf("GET /api/flows: %v %+v", err, p)
	}
	// the questions page's nav also links the flows
	if rec := a.do("GET", "/questions", "", ""); !strings.Contains(rec.Body.String(), `<a href="/flows">Flows</a>`) {
		t.Error("the navigation of another page lacks the Flows link")
	}
}

// TestFlowsPreviewIsDryRun: Preview lanes calls Create with DryRun, the plans in the order sent, and answers
// the lanes and what each plan waits for and why; refusals come back as problems.
func TestFlowsPreviewIsDryRun(t *testing.T) {
	t.Parallel()
	f := newFakeFlows()
	f.out = flow.CreateOut{Target: "main", Lanes: flow.Lanes{
		Deps:  map[string][]string{"beta": {"gamma"}},
		Why:   map[string][]string{"beta": {"shares internal/land/pr.go with gamma"}},
		Lanes: [][]string{{"gamma", "beta"}},
	}}
	a := flowsServer(t, f)
	rec := a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["gamma","beta"," gamma "],"branch":true,"name":"n1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	want := flow.CreateIn{Repo: storetest.RepoA, Plans: []string{"gamma", "beta"}, Name: "n1", Branch: true, DryRun: true}
	if len(f.created) != 1 || !reflect.DeepEqual(f.created[0], want) {
		t.Fatalf("Create got %+v, want %+v", f.created, want)
	}
	var pv FlowPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &pv); err != nil || pv.Target != "main" || !reflect.DeepEqual(pv.Lanes, [][]string{{"gamma", "beta"}}) ||
		len(pv.Waits) != 1 || pv.Waits[0].Plan != "beta" || pv.Waits[0].Why[0] != "shares internal/land/pr.go with gamma" {
		t.Errorf("preview answer: %v %s", err, rec.Body)
	}
	f.out = flow.CreateOut{Problems: []string{"alpha has an unfinished run"}}
	rec = a.do("POST", "/api/flows", testToken, `{"action":"preview","repo":"`+storetest.RepoA+`","plans":["alpha"]}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alpha has an unfinished run") {
		t.Errorf("preview with a problem: %d %s", rec.Code, rec.Body)
	}
}

// TestFlowsStartGuarded: a start is refused without the write guard's token, without the second click's
// confirmation, for a repository that is not allowed and with no plan, and Create is not called; confirmed, it
// starts; Create's refusals are named.
func TestFlowsStartGuarded(t *testing.T) {
	t.Parallel()
	f := newFakeFlows()
	f.out = flow.CreateOut{ID: "flow-20261220-130000", Target: "main"}
	a := flowsServer(t, f)
	start := `{"action":"start","repo":"` + storetest.RepoA + `","plans":["beta"],"confirm":true}`
	if rec := a.do("POST", "/api/flows", "", start); rec.Code != http.StatusForbidden {
		t.Errorf("start without the token: %d %s", rec.Code, rec.Body)
	}
	for body, want := range map[string]string{
		`{"action":"start","repo":"` + storetest.RepoA + `","plans":["beta"]}`:             "second click",
		`{"action":"start","repo":"/elsewhere","plans":["beta"],"confirm":true}`:           "choose a repository",
		`{"action":"start","repo":"` + storetest.RepoA + `","plans":[" "],"confirm":true}`: "at least one plan",
		`{"action":"launch"}`: "not preview, start, add, stop or resume",
		`not json`:            "JSON object",
	} {
		if rec := a.do("POST", "/api/flows", testToken, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if len(f.created) != 0 {
		t.Fatalf("Create was called by a refused start: %+v", f.created)
	}
	rec := a.do("POST", "/api/flows", testToken, start)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "flow-20261220-130000 started") || len(f.created) != 1 || f.created[0].DryRun {
		t.Errorf("confirmed start: %d %s %+v", rec.Code, rec.Body, f.created)
	}
	f.out = flow.CreateOut{Problems: []string{"another flow of the repository is not ended"}}
	if rec := a.do("POST", "/api/flows", testToken, start); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "another flow of the repository is not ended") {
		t.Errorf("refused start: %d %s", rec.Code, rec.Body)
	}
	f.out, f.err = flow.CreateOut{}, errors.New("flow: not built yet")
	if rec := a.do("POST", "/api/flows", testToken, start); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "Flow: not built yet.") {
		t.Errorf("failed start: %d %s", rec.Code, rec.Body)
	}
}

// TestFlowsListStates: the list shows a flow with a plan in each state, its run and land links, its pull
// request and reason, the flow question's link; a running flow has Stop, a stopped one Resume, a finished one
// neither.
func TestFlowsListStates(t *testing.T) {
	t.Parallel()
	f := newFakeFlows()
	created := time.Date(2026, 12, 20, 13, 0, 0, 0, time.UTC)
	meta := flow.Meta{ID: "flow-20261220-130000", Name: "night", Project: storetest.ProjectA, Repo: storetest.RepoA, Target: "main", Created: created,
		Plans: []string{"p-wait", "p-run", "p-land", "p-merged", "p-stuck", "p-skip"}}
	f.list = []flow.State{
		{Meta: meta, Status: flow.FlowRunning, Plans: []flow.PlanState{
			{Name: "p-wait", State: flow.PlanWaiting},
			{Name: "p-run", State: flow.PlanRunning, Run: "pr-1"},
			{Name: "p-land", State: flow.PlanLanding, Run: "pl-1", Land: "land-7", PR: 7, PRURL: "https://github.com/acme/app/pull/7"},
			{Name: "p-merged", State: flow.PlanMerged, PR: 8, PRURL: "https://github.com/acme/app/pull/8"},
			{Name: "p-stuck", State: flow.PlanStuck, PR: 9, PRURL: "javascript:alert(1)", Reason: "CI failed", Todo: "fix the test", Question: "f:flow-20261220-130000:p-stuck"},
			{Name: "p-skip", State: flow.PlanSkipped},
		}},
		{Meta: flow.Meta{ID: "flow-20261219-100000", Name: "old", Target: "flow/old", Branch: true}, Status: flow.FlowStopped,
			Plans: []flow.PlanState{{Name: "x", State: flow.PlanStuck, Reason: "the run stopped: <b>limit</b>"}}},
		{Meta: flow.Meta{ID: "flow-20261218-100000", Name: "done"}, Status: flow.FlowFinished, PRURL: "https://github.com/acme/app/pull/3"},
	}
	a := flowsServer(t, f)
	body := a.do("GET", "/flows", "", "").Body.String()
	if strings.Contains(body, "flow-20261218-100000") {
		t.Error("the finished flow is under Active")
	}
	body += a.do("GET", "/flows?tab=finished", "", "").Body.String()
	for _, want := range []string{
		`data-plan="p-wait"`, `<span class="badge badge-waiting">waiting</span>`,
		`<span class="badge badge-running">running</span>`, `<a href="/runs/pr-1" title="pr-1">pr-1</a>`,
		`<span class="badge badge-running">landing</span>`, `land <a href="/runs/land-7">land-7</a>`, `<a href="https://github.com/acme/app/pull/7">#7</a>`,
		`<span class="badge badge-done">merged</span>`, `<a href="https://github.com/acme/app/pull/8">#8</a>`,
		`<span class="badge badge-failed">stuck</span>`, `CI failed`, `fix the test`, `href="/questions?kind=flow#f:flow-20261220-130000:p-stuck"`,
		`<span class="badge badge-muted">skipped</span>`,
		`data-flow="flow-20261220-130000"`, `data-action="stop">Stop</button>`,
		`data-action="resume">Resume</button>`, `(flow branch)`, `the run stopped: &lt;b&gt;limit&lt;/b&gt;`,
		`<a href="https://github.com/acme/app/pull/3">the flow's pull request</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	if strings.Contains(body, "javascript:") || strings.Contains(body, "<b>limit") {
		t.Error("the list shows an unsafe link or HTML")
	}
	if strings.Count(body, `data-action="stop">Stop`) != 1 || strings.Count(body, `data-action="resume">Resume`) != 1 {
		t.Error("Stop and Resume are not offered once each")
	}
	var p FlowsPage
	if err := json.Unmarshal(a.do("GET", "/api/flows", "", "").Body.Bytes(), &p); err != nil || len(p.Flows) != 3 || !p.Live ||
		len(p.Flows[0].Plans) != 6 || p.Flows[0].Plans[4].Reason != "CI failed" || !p.Flows[0].CanStop || !p.Flows[1].CanResume {
		t.Errorf("GET /api/flows: %v %+v", err, p)
	}
}

// TestFlowsStopResume: Stop and Resume call the flow's Stop and Resume after the second click, answer the
// status in words, and refuse without the confirmation or the token.
func TestFlowsStopResume(t *testing.T) {
	t.Parallel()
	f := newFakeFlows()
	a := flowsServer(t, f)
	if rec := a.do("POST", "/api/flows", "", `{"action":"stop","flow":"f1","confirm":true}`); rec.Code != http.StatusForbidden {
		t.Errorf("stop without the token: %d", rec.Code)
	}
	if rec := a.do("POST", "/api/flows", testToken, `{"action":"stop","flow":"f1"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("stop without confirmation: %d", rec.Code)
	}
	if rec := a.do("POST", "/api/flows", testToken, `{"action":"resume","confirm":true}`); rec.Code != http.StatusBadRequest {
		t.Errorf("resume without a flow: %d", rec.Code)
	}
	if len(f.acted) != 0 {
		t.Fatalf("refused actions called the flow: %v", f.acted)
	}
	if rec := a.do("POST", "/api/flows", testToken, `{"action":"stop","flow":"f1","confirm":true}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Flow f1: stopping.") {
		t.Errorf("stop: %d %s", rec.Code, rec.Body)
	}
	if rec := a.do("POST", "/api/flows", testToken, `{"action":"resume","flow":"f1","confirm":true}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Flow f1 resumed.") {
		t.Errorf("resume: %d %s", rec.Code, rec.Body)
	}
	f.err = errors.New("the supervisor of f1 still lives")
	if rec := a.do("POST", "/api/flows", testToken, `{"action":"resume","flow":"f1","confirm":true}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "The supervisor of f1 still lives.") {
		t.Errorf("refused resume: %d %s", rec.Code, rec.Body)
	}
	if !reflect.DeepEqual(f.acted, []string{"stop f1", "resume f1", "resume f1"}) {
		t.Errorf("calls: %v", f.acted)
	}
}

// TestFlowsUnavailable: without Flows the page says so and every write is refused with 503.
func TestFlowsUnavailable(t *testing.T) {
	t.Parallel()
	a := flowsServer(t, nil)
	if rec := a.do("GET", "/flows", "", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), FlowsUnavailable) || strings.Contains(rec.Body.String(), "flow-form") {
		t.Errorf("GET /flows: %d %s", rec.Code, rec.Body)
	}
	if rec := a.do("POST", "/api/flows", testToken, `{"action":"preview"}`); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("POST without flows: %d %s", rec.Code, rec.Body)
	}
	// no repository: the form says how to get one
	f := &fakeFlows{}
	if rec := flowsServer(t, f).do("GET", "/flows", "", ""); !strings.Contains(rec.Body.String(), FlowsNoRepo) {
		t.Errorf("no repository: %s", rec.Body)
	}
	// a repository with no free plan
	f = &fakeFlows{repos: []FlowRepo{{Repo: "/r", Project: "empty"}}}
	if rec := flowsServer(t, f).do("GET", "/flows", "", ""); !strings.Contains(rec.Body.String(), FlowsNoFreePlans) {
		t.Errorf("no free plan: %s", rec.Body)
	}
}

var _ planLister = fakePlans{}

// TestFlowsScript drives flows.js's pure parts in node: moving a plan, the body of a start, the lines of a
// preview.
func TestFlowsScript(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("static", "flows.js"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "http://") || strings.Contains(string(src), "https://") {
		t.Error("flows.js names another host")
	}
	out, err := nodetest.Run(t, "", "-e", flowsNodeTest, path)
	if err != nil || !strings.Contains(out, "ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const flowsNodeTest = `
const assert = require('assert');
const f = require(process.argv[1]);
assert.deepStrictEqual(f.move(['a', 'b', 'c'], 1, -1), ['b', 'a', 'c']);
assert.deepStrictEqual(f.move(['a', 'b', 'c'], 1, 1), ['a', 'c', 'b']);
assert.deepStrictEqual(f.move(['a', 'b'], 0, -1), ['a', 'b']);
assert.deepStrictEqual(f.move(['a', 'b'], 1, 1), ['a', 'b']);
assert.deepStrictEqual(f.startBody('preview', '/r', ['b', 'a'], ' n ', 1, false), {action: 'preview', repo: '/r', plans: ['b', 'a'], name: 'n', branch: true});
assert.strictEqual(f.titleOf(['Tidy board', 'Faster tests']), 'Tidy board, Faster tests');
assert.strictEqual(f.titleOf(['a'.repeat(40), 'b'.repeat(30), 'c'.repeat(30)]), 'a'.repeat(40) + ' and 2 more');
assert.strictEqual(f.startBody('start', '/r', ['a'], '', false, true).confirm, true);
const lines = f.previewLines({target: 'main', lanes: [['a', 'b'], ['c']], waits: [{plan: 'b', on: ['a'], why: ['shares x.go']}], problems: []});
assert.deepStrictEqual(lines, ['Towards main:', 'Lane 1: a, then b', 'Lane 2: c', 'b waits for a (shares x.go)']);
assert.deepStrictEqual(f.previewLines({problems: ['p1']}), ['The flow would be refused:', '- p1']);
console.log('ok');
`
