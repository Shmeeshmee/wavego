package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// fakeFlows is an in-memory flow package: wave_flow's tests never reach the flow package's own functions.
type fakeFlows struct {
	home     string
	states   map[string]flow.State // id -> state
	created  []flow.CreateIn
	out      flow.CreateOut // what Create answers (ID and lanes); Problems refuse
	stopped  []string       // project/id
	resumed  []string
	listed   []string // repos List was asked for
	depsFor  []string // repos FlowDeps was asked for
	stopErr  error
	resumeOK bool
}

func newFakeFlows(t *testing.T) *fakeFlows {
	t.Helper()
	f := &fakeFlows{home: t.TempDir(), states: map[string]flow.State{}, resumeOK: true}
	oldFuncs, oldDeps := flows, FlowDeps
	t.Cleanup(func() { flows, FlowDeps = oldFuncs, oldDeps })
	FlowDeps = func(repo string, runs core.Store) (flow.Deps, error) {
		if runs == nil {
			return flow.Deps{}, errors.New("no run store")
		}
		f.depsFor = append(f.depsFor, repo)
		return flow.Deps{Store: flow.Store{Home: f.home}}, nil
	}
	flows = FlowFuncs{
		Create: func(_ context.Context, d flow.Deps, in flow.CreateIn) (flow.CreateOut, error) {
			if d.Store.Home != f.home {
				return flow.CreateOut{}, errors.New("deps not passed")
			}
			f.created = append(f.created, in)
			out := f.out
			if len(out.Problems) > 0 {
				out.ID = ""
				return out, nil
			}
			if in.DryRun {
				out.ID = ""
				return out, nil
			}
			st := flow.State{Meta: flow.Meta{ID: out.ID, Name: in.Name, Project: "proj", Repo: in.Repo, Plans: in.Plans,
				Target: out.Target}, Status: flow.FlowRunning}
			for _, p := range in.Plans {
				st.Plans = append(st.Plans, flow.PlanState{Name: p, State: flow.PlanWaiting})
			}
			f.states[out.ID] = st
			return out, nil
		},
		Stop: func(_ flow.Deps, project, id string) error {
			if f.stopErr != nil {
				return f.stopErr
			}
			f.stopped = append(f.stopped, project+"/"+id)
			st := f.states[id]
			st.Status = flow.FlowStopping
			f.states[id] = st
			return nil
		},
		Resume: func(_ context.Context, _ flow.Deps, project, id string) error {
			if !f.resumeOK {
				return errors.New("flow " + id + ": its supervisor still runs")
			}
			f.resumed = append(f.resumed, project+"/"+id)
			st := f.states[id]
			st.Status = flow.FlowRunning
			f.states[id] = st
			return nil
		},
		Open: func(_ flow.Store, project, id string) (flow.State, error) {
			st, ok := f.states[id]
			if !ok || st.Project != project {
				return flow.State{}, errors.New("no flow " + id)
			}
			return st, nil
		},
		List: func(_ flow.Store, repo string) ([]flow.State, error) {
			f.listed = append(f.listed, repo)
			var out []flow.State
			for _, id := range []string{"flow-20261220-130000", "flow-20261220-120000", "flow-20261219-120000"} {
				if st, ok := f.states[id]; ok && (repo == "" || st.Repo == repo) {
					out = append(out, st)
				}
			}
			return out, nil
		},
		Find: func(_ flow.Store, id string) (string, error) {
			st, ok := f.states[id]
			if !ok {
				return "", errors.New("no flow " + id + "; wave_flow list gives them")
			}
			return st.Project, nil
		},
	}
	return f
}

// writes lists every file under the fake's home.
func (f *fakeFlows) writes(t *testing.T) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(f.home, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func decodeFlow[T any](t *testing.T, out string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return v
}

func testLanes() flow.CreateOut {
	return flow.CreateOut{ID: "flow-20261220-130000", Target: "main", Lanes: flow.Lanes{
		Deps:  map[string][]string{"b": {"a"}},
		Why:   map[string][]string{"b": {"shares internal/land/pr.go with a"}},
		Lanes: [][]string{{"a", "b"}, {"c"}},
	}}
}

func TestFlowCreateAnswersIDLanesAndNext(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	f.out = testLanes()
	out, isErr := e.call(ToolFlow, map[string]any{"action": "create", "repo": e.repo, "plans": []string{"a", "store:b", " c "},
		"name": "night", "branch": true})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	want := map[string]any{
		"flow": "flow-20261220-130000", "repo": e.repo, "target": "main",
		"lanes": []any{[]any{"a", "b"}, []any{"c"}},
		"plans": []any{
			map[string]any{"plan": "a", "lane": 1.0},
			map[string]any{"plan": "b", "lane": 1.0, "waits_for": []any{"a"}, "why": []any{"shares internal/land/pr.go with a"}},
			map[string]any{"plan": "c", "lane": 2.0},
		},
		"next": "wave_flow status",
	}
	if got := decodeFlow[map[string]any](t, out); !reflect.DeepEqual(got, want) {
		t.Fatalf("create answered\n%v\nwant\n%v", got, want)
	}
	wantIn := flow.CreateIn{Repo: e.repo, Plans: []string{"a", "b", "c"}, Name: "night", Branch: true}
	if len(f.created) != 1 || !reflect.DeepEqual(f.created[0], wantIn) {
		t.Fatalf("Create got %+v, want %+v", f.created, wantIn)
	}
	if !reflect.DeepEqual(f.depsFor, []string{e.repo}) {
		t.Fatalf("deps for %v", f.depsFor)
	}
	if len(e.runner.Calls()) != 0 {
		t.Fatalf("create executed wavego: %v", e.runner.Lines())
	}
}

func TestFlowCreateDryRunWritesNothing(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	f.out = testLanes()
	out, isErr := e.call(ToolFlow, map[string]any{"action": "create", "repo": e.repo, "plans": []string{"a", "b", "c"},
		"dry_run": true})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	got := decodeFlow[map[string]any](t, out)
	if got["dry_run"] != true || got["flow"] != nil || !strings.Contains(got["next"].(string), "without dry_run") {
		t.Fatalf("dry run answered %v", got)
	}
	if len(got["lanes"].([]any)) != 2 {
		t.Fatalf("dry run lanes %v", got["lanes"])
	}
	if len(f.created) != 1 || !f.created[0].DryRun {
		t.Fatalf("Create not asked for a dry run: %+v", f.created)
	}
	if len(f.states) != 0 || len(f.writes(t)) != 0 || len(e.runner.Calls()) != 0 {
		t.Fatalf("a dry run wrote or ran something: %v %v %v", f.states, f.writes(t), e.runner.Lines())
	}
	home := os.Getenv("WAVEGO_HOME")
	if _, err := os.Stat(filepath.Join(home, "flows")); !os.IsNotExist(err) {
		t.Fatalf("a dry run made the flows folder: %v", err)
	}
}

func TestFlowCreateRefusalsNameEachReason(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	f.out = flow.CreateOut{Problems: []string{"docs/p1 is a plan folder in the repository: store it with wave_plan put",
		"a and b have the same prefix"}}
	out, isErr := e.call(ToolFlow, map[string]any{"action": "create", "repo": e.repo, "plans": []string{"docs/p1", "a", "b"}})
	if !isErr || !strings.Contains(out, "store it with wave_plan put") || !strings.Contains(out, "same prefix") ||
		!strings.Contains(out, "nothing was written") {
		t.Fatalf("refusal: %v %s", isErr, out)
	}
	if len(f.states) != 0 {
		t.Fatal("a refused flow was stored")
	}
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "create", "repo": e.repo, "plans": []string{" "}}); !isErr ||
		!strings.Contains(out, "give plans") {
		t.Fatalf("no plans: %v %s", isErr, out)
	}
	// An error of Create is the tool's error.
	f.out = flow.CreateOut{}
	flows.Create = func(context.Context, flow.Deps, flow.CreateIn) (flow.CreateOut, error) {
		return flow.CreateOut{}, errors.New("gh is not signed in")
	}
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "create", "repo": e.repo, "plans": []string{"a"}}); !isErr ||
		!strings.Contains(out, "gh is not signed in") {
		t.Fatalf("Create error: %v %s", isErr, out)
	}
}

func TestFlowRepositoryOutsideTheAllowListIsRefused(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	outside := t.TempDir()
	f.states["flow-20261220-120000"] = flow.State{Meta: flow.Meta{ID: "flow-20261220-120000", Project: "out",
		Repo: outside, Plans: []string{"a"}}, Status: flow.FlowRunning}
	for _, args := range []map[string]any{
		{"action": "create", "repo": outside, "plans": []string{"a"}},
		{"action": "list", "repo": outside},
		{"action": "status", "flow": "flow-20261220-120000"},
		{"action": "stop", "flow": "flow-20261220-120000"},
		{"action": "resume", "flow": "flow-20261220-120000"},
	} {
		out, isErr := e.call(ToolFlow, args)
		if !isErr || !strings.Contains(out, "mcp.allow_repos") {
			t.Errorf("%v not refused: %v %s", args, isErr, out)
		}
	}
	if len(f.created)+len(f.stopped)+len(f.resumed) != 0 {
		t.Fatalf("a refused call acted: %v %v %v", f.created, f.stopped, f.resumed)
	}
	// A listing of every flow leaves out the repositories that are not allowed.
	out, isErr := e.call(ToolFlow, map[string]any{"action": "list"})
	if isErr || strings.Contains(out, "flow-20261220-120000") {
		t.Fatalf("list shows a flow outside the allow list: %v %s", isErr, out)
	}
}

func TestFlowStatusAnswersEachPlan(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	created := time.Date(2026, 12, 20, 13, 0, 0, 0, time.UTC)
	f.states["flow-20261220-130000"] = flow.State{
		Meta: flow.Meta{ID: "flow-20261220-130000", Name: "night", Project: "proj", Repo: e.repo,
			Plans: []string{"a", "b", "c"}, Target: "flow/night", Branch: true, Created: created},
		Status: flow.FlowFinished,
		PRURL:  "https://github.com/o/r/pull/30",
		Plans: []flow.PlanState{
			{Name: "a", State: flow.PlanMerged, Run: "a-20261220-130100", Land: "land-20261220-140000", PR: 21,
				PRURL: "https://github.com/o/r/pull/21"},
			{Name: "b", State: flow.PlanStuck, Run: "b-20261220-130100", PR: 22, PRURL: "https://github.com/o/r/pull/22",
				Reason: "CI failed", Todo: "fix the test", Question: "f:flow-20261220-130000:b"},
			{Name: "c", State: flow.PlanWaiting},
		},
	}
	out, isErr := e.call(ToolFlow, map[string]any{"action": "status", "flow": "flow-20261220-130000"})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	want := map[string]any{
		"flow": "flow-20261220-130000", "title": "night", "name": "night", "repo": e.repo, "status": "finished", "target": "flow/night",
		"branch": true, "created": "2026-12-20T13:00:00Z", "pr_url": "https://github.com/o/r/pull/30",
		"plans": []any{
			map[string]any{"plan": "a", "state": "merged", "run": "a-20261220-130100", "land": "land-20261220-140000",
				"pr": 21.0, "pr_url": "https://github.com/o/r/pull/21"},
			map[string]any{"plan": "b", "state": "stuck", "run": "b-20261220-130100", "pr": 22.0,
				"pr_url": "https://github.com/o/r/pull/22", "reason": "CI failed", "todo": "fix the test",
				"question": "f:flow-20261220-130000:b"},
			map[string]any{"plan": "c", "state": "waiting"},
		},
	}
	if got := decodeFlow[map[string]any](t, out); !reflect.DeepEqual(got, want) {
		t.Fatalf("status answered\n%v\nwant\n%v", got, want)
	}
	// An unknown flow, a missing id, an unknown action.
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "status", "flow": "flow-20000101-000000"}); !isErr ||
		!strings.Contains(out, "no flow") {
		t.Fatalf("unknown flow: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "status"}); !isErr || !strings.Contains(out, "give flow") {
		t.Fatalf("no id: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "land"}); !isErr || !strings.Contains(out, "create, status, list, stop, resume") {
		t.Fatalf("unknown action: %v %s", isErr, out)
	}
}

func TestFlowListStopResume(t *testing.T) {
	e := setup(t, 0)
	f := newFakeFlows(t)
	created := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	f.states["flow-20261220-120000"] = flow.State{Meta: flow.Meta{ID: "flow-20261220-120000", Name: "n", Project: "proj",
		Repo: e.repo, Plans: []string{"a", "b"}, Created: created}, Status: flow.FlowRunning,
		Plans: []flow.PlanState{{Name: "a", State: flow.PlanMerged}, {Name: "b", State: flow.PlanRunning}}}

	out, isErr := e.call(ToolFlow, map[string]any{"action": "list", "repo": e.repo})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	want := map[string]any{"flows": []any{map[string]any{"flow": "flow-20261220-120000", "title": "n", "name": "n", "repo": e.repo,
		"status": "running", "created": "2026-12-20T12:00:00Z", "plans": 2.0,
		"states": map[string]any{"merged": 1.0, "running": 1.0}}}}
	if got := decodeFlow[map[string]any](t, out); !reflect.DeepEqual(got, want) {
		t.Fatalf("list answered\n%v\nwant\n%v", got, want)
	}
	if !reflect.DeepEqual(f.listed, []string{e.repo}) {
		t.Fatalf("List asked for %v", f.listed)
	}

	out, isErr = e.call(ToolFlow, map[string]any{"action": "stop", "flow": "flow-20261220-120000"})
	if isErr {
		t.Fatalf("stop: %s", out)
	}
	got := decodeFlow[map[string]any](t, out)
	if got["status"] != "stopping" || got["next"] != "wave_flow status" || !strings.Contains(got["note"].(string), "carry on") {
		t.Fatalf("stop answered %v", got)
	}
	if !reflect.DeepEqual(f.stopped, []string{"proj/flow-20261220-120000"}) {
		t.Fatalf("stopped %v", f.stopped)
	}

	out, isErr = e.call(ToolFlow, map[string]any{"action": "resume", "flow": "flow-20261220-120000", "repo": e.repo})
	if isErr {
		t.Fatalf("resume: %s", out)
	}
	if got := decodeFlow[map[string]any](t, out); got["status"] != "running" {
		t.Fatalf("resume answered %v", got)
	}
	if !reflect.DeepEqual(f.resumed, []string{"proj/flow-20261220-120000"}) {
		t.Fatalf("resumed %v", f.resumed)
	}
	// Resume refused while the supervisor lives: its sentence is the tool's error.
	f.resumeOK = false
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "resume", "flow": "flow-20261220-120000"}); !isErr ||
		!strings.Contains(out, "supervisor still runs") {
		t.Fatalf("resume refusal: %v %s", isErr, out)
	}
	// A repo that is not the flow's is refused.
	other := normRepo(storetest.RepoB)
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "stop", "flow": "flow-20261220-120000", "repo": other}); !isErr ||
		!strings.Contains(out, "not of") {
		t.Fatalf("wrong repo: %v %s", isErr, out)
	}
}

func TestFlowNotAvailableWithoutDeps(t *testing.T) {
	e := setup(t, 0)
	newFakeFlows(t)
	FlowDeps = nil
	if out, isErr := e.call(ToolFlow, map[string]any{"action": "create", "repo": e.repo, "plans": []string{"a"}}); !isErr ||
		!strings.Contains(out, "not available") {
		t.Fatalf("no deps: %v %s", isErr, out)
	}
}
