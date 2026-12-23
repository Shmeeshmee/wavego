package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

const liveID = "flow-20261220-130000"

// liveNow is the clock of these tests, in the local zone, as the line is.
var liveNow = time.Date(2026, 12, 20, 1, 0, 0, 0, time.Local)

func liveSpan(low, mid, high int) flow.Span {
	at := func(m int) time.Time { return liveNow.Add(time.Duration(m) * time.Minute) }
	return flow.Span{Low: at(low), Mid: at(mid), High: at(high)}
}

// liveFlowOf is a flow of repo in which a is merged, b is in state b and c waits for b.
func liveFlowOf(repo, b string) flow.State {
	return flow.State{Meta: flow.Meta{ID: liveID, Project: "proj", Repo: repo, Plans: []string{"a", "b", "c"}},
		Status: flow.FlowRunning, Plans: []flow.PlanState{{Name: "a", State: flow.PlanMerged},
			{Name: "b", State: b}, {Name: "c", State: flow.PlanWaiting}}}
}

func runningFinish() flow.LiveFinish {
	return flow.LiveFinish{Finish: liveSpan(50, 150, 250), Cost: [3]float64{70, 92.414, 120},
		Basis: "from 33 past packages, if nothing else takes the queue",
		Plans: []flow.PlanFinish{{Plan: "b", Start: liveSpan(-30, -30, -30), Finish: liveSpan(20, 40, 60)},
			{Plan: "c", Start: liveSpan(20, 40, 60), Finish: liveSpan(50, 150, 250)}}}
}

// sameTime says whether the JSON value v is the RFC 3339 form of want.
func sameTime(v any, want time.Time) bool {
	s, _ := v.(string)
	got, err := time.Parse(time.RFC3339, s)
	return err == nil && got.Equal(want)
}

func TestFlowStatusAndListCarryTheFinish(t *testing.T) {
	e := setupWith(t, 0, func(d *Deps) { d.Now = func() time.Time { return liveNow } })
	f := newFakeFlows(t)
	f.states[liveID] = liveFlowOf(e.repo, flow.PlanRunning)
	flows.Live = func(d flow.Deps, st flow.State, now time.Time) flow.LiveFinish {
		if d.Store.Home != f.home || st.ID != liveID || !now.Equal(liveNow) {
			t.Errorf("Live got %+v %s %v", d, st.ID, now)
		}
		return runningFinish()
	}
	const line = "done about 03:30 (01:50 to 05:10), about $92"
	check := func(got map[string]any) {
		t.Helper()
		fin, _ := got["finish"].(map[string]any)
		if got["finish_line"] != line || fin["cost"] != 92.41 || fin["cost_low"] != 70.0 || fin["cost_high"] != 120.0 ||
			fin["basis"] != runningFinish().Basis || fin["none"] != nil || fin["waits_for_you"] != nil {
			t.Fatalf("finish %v", got)
		}
		want := liveSpan(50, 150, 250)
		if !sameTime(fin["at"], want.Mid) || !sameTime(fin["low"], want.Low) || !sameTime(fin["high"], want.High) {
			t.Fatalf("times %v", fin)
		}
	}
	out, isErr := e.call(ToolFlow, map[string]any{"action": "status", "flow": liveID})
	if isErr {
		t.Fatal(out)
	}
	got := decodeFlow[map[string]any](t, out)
	check(got)
	plans := got["plans"].([]any)
	if _, ok := plans[0].(map[string]any)["finish"]; ok {
		t.Errorf("a merged plan has a finish: %v", plans[0])
	}
	c, _ := plans[2].(map[string]any)["finish"].(map[string]any)
	if !sameTime(c["start"], liveSpan(0, 40, 0).Mid) || !sameTime(c["at"], liveSpan(0, 150, 0).Mid) ||
		!sameTime(c["low"], liveSpan(50, 0, 0).Low) || !sameTime(c["high"], liveSpan(0, 0, 250).High) || c["why"] != nil {
		t.Errorf("plan c: %v", c)
	}
	// The deps are those of the flow's repository, without which a waiting plan has no estimate.
	if last := f.depsFor[len(f.depsFor)-1]; last != e.repo {
		t.Errorf("Live got the deps of %q", last)
	}

	if out, isErr = e.call(ToolFlow, map[string]any{"action": "list", "repo": e.repo}); isErr {
		t.Fatal(out)
	}
	check(decodeFlow[map[string][]map[string]any](t, out)["flows"][0])
}

func TestFlowStatusWaitsForTheOwner(t *testing.T) {
	e := setupWith(t, 0, func(d *Deps) { d.Now = func() time.Time { return liveNow } })
	f := newFakeFlows(t)
	f.states[liveID] = liveFlowOf(e.repo, flow.PlanStuck)
	flows.Live = func(flow.Deps, flow.State, time.Time) flow.LiveFinish {
		return flow.LiveFinish{None: "waits for you", You: true, Plans: []flow.PlanFinish{
			{Plan: "b", Why: "waits for you"}, {Plan: "c", Why: "waits for b, which waits for you"}}}
	}
	out, isErr := e.call(ToolFlow, map[string]any{"action": "status", "flow": liveID})
	if isErr {
		t.Fatal(out)
	}
	got := decodeFlow[map[string]any](t, out)
	if want := map[string]any{"none": "waits for you", "waits_for_you": true}; !reflect.DeepEqual(got["finish"], want) ||
		got["finish_line"] != "no finish yet: waits for you" {
		t.Errorf("finish %v, line %v", got["finish"], got["finish_line"])
	}
	if c := got["plans"].([]any)[2].(map[string]any)["finish"]; !reflect.DeepEqual(c, map[string]any{"why": "waits for b, which waits for you"}) {
		t.Errorf("plan c: %v", c)
	}
}

// A flow that ended has no finish, and Live is not asked.
func TestFlowEndedHasNoFinish(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	flows.Live = func(flow.Deps, flow.State, time.Time) flow.LiveFinish {
		t.Error("Live was asked")
		return flow.LiveFinish{}
	}
	for _, status := range []string{flow.FlowStopped, flow.FlowFinished} {
		st := liveFlowOf(e.repo, flow.PlanMerged)
		st.Status = status
		f.states[liveID] = st
		for _, action := range []string{"status", "list"} {
			if out, isErr := e.call(ToolFlow, map[string]any{"action": action, "flow": liveID, "repo": e.repo}); isErr || strings.Contains(out, "finish_line") {
				t.Errorf("%s of a %s flow: %s", action, status, out)
			}
		}
	}
}

// Deps that cannot be made are the reason; status still answers.
func TestFlowFinishWithoutDeps(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	f.states[liveID] = liveFlowOf(e.repo, flow.PlanRunning)
	flows.Live = NewFlowFuncs().Live
	ok := FlowDeps
	FlowDeps = func(repo string, runs core.Store) (flow.Deps, error) {
		if repo != "" {
			return flow.Deps{}, errStr("not a git repository\nmore")
		}
		return ok(repo, runs)
	}
	out, isErr := e.call(ToolFlow, map[string]any{"action": "status", "flow": liveID})
	if isErr || !strings.Contains(out, `"none":"the repository cannot be opened: not a git repository"`) {
		t.Errorf("status: %v %s", isErr, out)
	}
}

type errStr string

func (e errStr) Error() string { return string(e) }

// The flow package's own finish, over a stored flow: the lanes come from its events, so c waits for nothing.
func TestLiveFlowReadsTheLanes(t *testing.T) {
	e := setup(t, 0)
	fs := flow.Store{Home: t.TempDir()}
	if err := fs.Create(flow.Meta{ID: liveID, Project: "proj", Repo: e.repo, Plans: []string{"b", "c"}, Created: liveNow}); err != nil {
		t.Fatal(err)
	}
	add := func(typ, plan, data string) {
		t.Helper()
		if err := fs.Append("proj", liveID, flow.Event{Type: typ, Plan: plan, Time: liveNow, Data: json.RawMessage(data)}); err != nil {
			t.Fatal(err)
		}
	}
	add(flow.EventStuck, "b", `{"reason":"CI failed"}`)
	st, err := fs.Open("proj", liveID)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := fs.Lanes("proj", liveID)
	if err != nil {
		t.Fatal(err)
	}
	d := flow.Deps{Store: fs, Runs: e.st}
	got := NewFlowFuncs().Live(d, st, liveNow)
	if want := flow.Live(d, st, ln, liveNow); !reflect.DeepEqual(got, want) || !got.You || len(got.Plans) != 2 {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestStatusResultWithoutAFinish(t *testing.T) {
	res := StatusResult(liveFlowOf("/repos/example-app", flow.PlanRunning))
	b, err := json.Marshal(res)
	if err != nil || strings.Contains(string(b), "finish") || len(res.Plans) != 3 {
		t.Errorf("%v %s", err, b)
	}
}
