package mcp

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
)

func TestFlowAdd(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	id := "flow-20261220-120000"
	f.states[id] = flow.State{Meta: flow.Meta{ID: id, Project: "proj", Repo: e.repo, Plans: []string{"a"}, Target: "main"},
		Status: flow.FlowRunning}
	var got []flow.AddIn
	var where []string
	flows.Add = func(_ context.Context, d flow.Deps, project, fid string, in flow.AddIn) (flow.CreateOut, error) {
		if d.Store.Home != f.home {
			return flow.CreateOut{}, errors.New("deps not passed")
		}
		got = append(got, in)
		where = append(where, project+"/"+fid)
		return flow.CreateOut{ID: fid, Target: "main", Lanes: flow.Lanes{
			Deps:  map[string][]string{"a": {}, "b": {"a"}, "c": {}},
			Why:   map[string][]string{"b": {"shares x/ with a"}},
			Lanes: [][]string{{"a", "b"}, {"c"}},
		}}, nil
	}

	out, isErr := e.call(ToolFlow, map[string]any{"action": "add", "flow": id, "plans": []string{"store:b", " c "}})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	want := map[string]any{
		"flow": id, "repo": e.repo, "target": "main",
		"lanes": []any{[]any{"a", "b"}, []any{"c"}},
		"plans": []any{
			map[string]any{"plan": "b", "lane": 1.0, "waits_for": []any{"a"}, "why": []any{"shares x/ with a"}},
			map[string]any{"plan": "c", "lane": 2.0},
		},
		"next": "wave_flow status",
	}
	if res := decodeFlow[map[string]any](t, out); !reflect.DeepEqual(res, want) {
		t.Fatalf("add answered\n%v\nwant\n%v", res, want)
	}
	if !reflect.DeepEqual(got, []flow.AddIn{{Plans: []string{"b", "c"}}}) || where[0] != "proj/"+id {
		t.Fatalf("Add got %+v at %v", got, where)
	}

	// A dry run says so and how to go on.
	out, isErr = e.call(ToolFlow, map[string]any{"action": "add", "flow": id, "plans": []string{"b"}, "dry_run": true})
	if isErr {
		t.Fatalf("dry run: %s", out)
	}
	res := decodeFlow[map[string]any](t, out)
	if res["dry_run"] != true || res["flow"] != id || !strings.Contains(res["next"].(string), "without dry_run") || !got[1].DryRun {
		t.Fatalf("dry run answered %v (%+v)", res, got)
	}

	// Refusals name each reason.
	flows.Add = func(context.Context, flow.Deps, string, string, flow.AddIn) (flow.CreateOut, error) {
		return flow.CreateOut{Problems: []string{"flow " + id + " has finished: start a new flow", "plan a is already in flow " + id}}, nil
	}
	out, isErr = e.call(ToolFlow, map[string]any{"action": "add", "flow": id, "plans": []string{"a"}})
	if !isErr || !strings.Contains(out, "wave_flow add refused; nothing was written") || !strings.Contains(out, "start a new flow") ||
		!strings.Contains(out, "already in flow") {
		t.Fatalf("refusal: %v %s", isErr, out)
	}
	// No plans; no flow; an unknown flow.
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "add", "flow": id}); !isErr || !strings.Contains(out, "give plans") {
		t.Fatalf("no plans: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "add", "plans": []string{"b"}}); !isErr || !strings.Contains(out, "give flow") {
		t.Fatalf("no flow: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "add", "flow": "flow-x", "plans": []string{"b"}}); !isErr || !strings.Contains(out, "no flow flow-x") {
		t.Fatalf("unknown flow: %v %s", isErr, out)
	}
}

func TestFlowToolDescribesAdd(t *testing.T) {
	for _, d := range toolDefs {
		if d.Name != ToolFlow {
			continue
		}
		if !strings.Contains(d.Description, "Use add, also only on the owner's word") || !strings.Contains(string(d.InputSchema), `"add"`) {
			t.Fatalf("wave_flow does not describe add: %s %s", d.Description, d.InputSchema)
		}
		return
	}
	t.Fatal("no wave_flow")
}
