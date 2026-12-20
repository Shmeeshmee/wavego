package cli

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

func TestFlowAddCommand(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.seed()
	var got []flow.AddIn
	var where []string
	flowFuncs.Add = func(_ context.Context, d flow.Deps, project, id string, in flow.AddIn) (flow.CreateOut, error) {
		got = append(got, in)
		where = append(where, project+"/"+id)
		if strings.Join(in.Plans, ",") == "a" {
			return flow.CreateOut{Problems: []string{"plan a is already in flow " + id, "flow " + id + " has finished: start a new flow"}}, nil
		}
		return flow.CreateOut{ID: id, Target: "main", Lanes: flow.Lanes{
			Deps:  map[string][]string{"c": {"b"}, "d": {}},
			Why:   map[string][]string{"c": {"shares x/ with b"}},
			Lanes: [][]string{{"a"}, {"b", "c"}, {"d"}},
		}}, nil
	}

	out, err := flowCmd(t, "flow", "add", flowID, "store:c", "d")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, w := range []string{"flow " + flowID + ": added c, d", "lane 2: b, c", "c waits for b (shares x/ with b)",
		"d waits for nothing", "next: wavego flow status " + flowID} {
		if !strings.Contains(out, w) {
			t.Errorf("no %q in:\n%s", w, out)
		}
	}
	if !reflect.DeepEqual(got, []flow.AddIn{{Plans: []string{"c", "d"}}}) || where[0] != "beta/"+flowID {
		t.Errorf("Add got %+v at %v", got, where)
	}
	if !reflect.DeepEqual(f.envFor, []string{"", flowRepoB}) {
		t.Errorf("env for %v", f.envFor)
	}

	out, err = flowCmd(t, "flow", "add", flowID, "c", "--dry-run", "--json")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var res mcp.FlowCreateOut
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !res.DryRun || res.Flow != flowID || res.Repo != flowRepoB || len(res.Plans) != 1 || res.Plans[0].Lane != 2 || !got[1].DryRun {
		t.Errorf("dry run json %+v", res)
	}
	out, err = flowCmd(t, "flow", "add", flowID, "c", "--dry-run")
	if err != nil || !strings.Contains(out, "dry run: nothing written") || !strings.Contains(out, "without --dry-run") {
		t.Errorf("dry run: %v %s", err, out)
	}

	out, err = flowCmd(t, "flow", "add", flowID, "a")
	if err == nil || !strings.Contains(err.Error(), "flow add refused; nothing was written") ||
		!strings.Contains(err.Error(), "already in flow") || !strings.Contains(err.Error(), "start a new flow") {
		t.Errorf("refusal: %v %s", err, out)
	}
	if _, err := flowCmd(t, "flow", "add", flowID); err == nil {
		t.Error("no plans was accepted")
	}
	if _, err := flowCmd(t, "flow", "add", "flow-nope", "c"); err == nil || !strings.Contains(err.Error(), "no flow flow-nope") {
		t.Errorf("unknown flow: %v", err)
	}
}
