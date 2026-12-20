package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

const (
	flowRepoA = "/repos/alpha"
	flowRepoB = "/repos/beta"
	flowID    = "flow-20261220-130000"
)

// fakeFlowCLI is an in-memory flow package for the flow commands: they never reach the flow package itself.
type fakeFlowCLI struct {
	home      string
	states    map[string]flow.State
	out       flow.CreateOut
	created   []flow.CreateIn
	envFor    []string // repos flowEnv opened
	calls     []string // what was called, as "stop proj/id"
	answers   [][]string
	resumeErr error
}

func newFakeFlowCLI(t *testing.T) *fakeFlowCLI {
	t.Helper()
	f := &fakeFlowCLI{home: t.TempDir(), states: map[string]flow.State{}}
	oldFuncs, oldEnv, oldRepo := flowFuncs, flowEnv, flowRepo
	t.Cleanup(func() { flowFuncs, flowEnv, flowRepo = oldFuncs, oldEnv, oldRepo })
	flowRepo = func() (string, error) { return flowRepoA, nil }
	flowEnv = func(_ *cobra.Command, repo string) (flow.Deps, func(), error) {
		f.envFor = append(f.envFor, repo)
		return flow.Deps{Store: flow.Store{Home: f.home}}, func() {}, nil
	}
	flowFuncs = mcp.FlowFuncs{
		Create: func(_ context.Context, d flow.Deps, in flow.CreateIn) (flow.CreateOut, error) {
			f.created = append(f.created, in)
			out := f.out
			if in.DryRun || len(out.Problems) > 0 {
				out.ID = ""
			}
			return out, nil
		},
		Supervise: func(ctx context.Context, d flow.Deps, project, id string) error {
			if ctx == nil || d.Store.Home != f.home {
				return errors.New("no deps")
			}
			f.calls = append(f.calls, "supervise "+project+"/"+id)
			return nil
		},
		Stop: func(_ flow.Deps, project, id string) error {
			f.calls = append(f.calls, "stop "+project+"/"+id)
			return nil
		},
		Resume: func(_ context.Context, _ flow.Deps, project, id string) error {
			if f.resumeErr != nil {
				return f.resumeErr
			}
			f.calls = append(f.calls, "resume "+project+"/"+id)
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
			f.calls = append(f.calls, "list "+repo)
			var out []flow.State
			for _, st := range f.states {
				if repo == "" || st.Repo == repo {
					out = append(out, st)
				}
			}
			return out, nil
		},
		Find: func(_ flow.Store, id string) (string, error) {
			st, ok := f.states[id]
			if !ok {
				return "", errors.New("no flow " + id)
			}
			return st.Project, nil
		},
		Answer: func(_ flow.Store, project, id, plan, text, verdict, by string) error {
			f.answers = append(f.answers, []string{project, id, plan, text, verdict, by})
			return nil
		},
	}
	return f
}

func (f *fakeFlowCLI) seed() {
	f.states[flowID] = flow.State{
		Meta: flow.Meta{ID: flowID, Name: "night", Project: "beta", Repo: flowRepoB, Plans: []string{"a", "b"},
			Target: "main"},
		Status: flow.FlowRunning,
		PRURL:  "https://github.com/o/r/pull/30",
		Plans: []flow.PlanState{
			{Name: "a", State: flow.PlanMerged, Run: "a-20261220-130100", PR: 21, PRURL: "https://github.com/o/r/pull/21"},
			{Name: "b", State: flow.PlanStuck, Run: "b-20261220-130100", PR: 22, Reason: "CI failed", Todo: "fix the test",
				Question: "f:" + flowID + ":b"},
		},
	}
}

// flowCmd runs the root command with args and returns its output and error.
func flowCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv("WAVEGO_HOME", t.TempDir())
	root := NewRoot("test")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func testCreateOut() flow.CreateOut {
	return flow.CreateOut{ID: flowID, Target: "main", Lanes: flow.Lanes{
		Deps:  map[string][]string{"b": {"a"}},
		Why:   map[string][]string{"b": {"shares internal/land/pr.go with a"}},
		Lanes: [][]string{{"a", "b"}, {"c"}},
	}}
}

func TestFlowCreateCommand(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.out = testCreateOut()
	out, err := flowCmd(t, "flow", "create", "a", "store:b", "c", "--name", "night", "--branch")
	if err != nil {
		t.Fatal(err)
	}
	want := flow.CreateIn{Repo: flowRepoA, Plans: []string{"a", "b", "c"}, Name: "night", Branch: true}
	if len(f.created) != 1 || !reflect.DeepEqual(f.created[0], want) {
		t.Fatalf("Create got %+v, want %+v", f.created, want)
	}
	for _, s := range []string{"flow " + flowID + " created", "lane 1: a, b", "lane 2: c",
		"b waits for a (shares internal/land/pr.go with a)", "next: wavego flow status " + flowID} {
		if !strings.Contains(out, s) {
			t.Errorf("create printed no %q:\n%s", s, out)
		}
	}
	if !reflect.DeepEqual(f.envFor, []string{flowRepoA}) {
		t.Fatalf("deps of %v", f.envFor)
	}

	// --json is wave_flow's answer.
	out, err = flowCmd(t, "flow", "create", "a", "b", "c", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got["flow"] != flowID || got["next"] != "wave_flow status" || len(got["plans"].([]any)) != 3 {
		t.Fatalf("create --json: %v", got)
	}
}

func TestFlowCreateDryRunCommandWritesNothing(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.out = testCreateOut()
	out, err := flowCmd(t, "flow", "create", "a", "b", "c", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.created) != 1 || !f.created[0].DryRun {
		t.Fatalf("Create not asked for a dry run: %+v", f.created)
	}
	if !strings.Contains(out, "dry run: nothing written") || !strings.Contains(out, "lane 1: a, b") ||
		strings.Contains(out, "created") {
		t.Fatalf("dry run printed:\n%s", out)
	}
	for _, dir := range []string{f.home, os.Getenv("WAVEGO_HOME")} {
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Fatalf("a dry run wrote into %s: %v", dir, entries)
		}
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("WAVEGO_HOME"), "flows")); !os.IsNotExist(err) {
		t.Fatalf("a dry run made the flows folder: %v", err)
	}
}

func TestFlowCreateCommandRefusals(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.out = flow.CreateOut{Problems: []string{"x is a plan folder in the repository: store it with wave_plan put",
		"another flow of the repository is not ended"}}
	_, err := flowCmd(t, "flow", "create", "x")
	if err == nil || !strings.Contains(err.Error(), "store it with wave_plan put") ||
		!strings.Contains(err.Error(), "another flow") || !strings.Contains(err.Error(), "nothing was written") {
		t.Fatalf("refusal: %v", err)
	}
	if _, err := flowCmd(t, "flow", "create"); err == nil {
		t.Fatal("create without plans was not refused")
	}
	// Outside a repository create says so.
	flowRepo = func() (string, error) { return "", core.UsageErr(errors.New("not a git repository")) }
	if _, err := flowCmd(t, "flow", "create", "a"); err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("outside a repository: %v", err)
	}
}

func TestFlowStatusCommand(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.seed()
	out, err := flowCmd(t, "flow", "status", flowID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"flow " + flowID + " (night): running", "a-20261220-130100", "https://github.com/o/r/pull/21",
		"#22", "CI failed", "to do: fix the test", "wavego flow answer " + flowID + " b",
		"flow pull request: https://github.com/o/r/pull/30"} {
		if !strings.Contains(out, s) {
			t.Errorf("status printed no %q:\n%s", s, out)
		}
	}
	out, err = flowCmd(t, "flow", "status", flowID, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got mcp.FlowStatusOut
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got.Flow != flowID || got.PRURL == "" || len(got.Plans) != 2 || got.Plans[1].Reason != "CI failed" {
		t.Fatalf("status --json: %+v", got)
	}
	if _, err := flowCmd(t, "flow", "status", "flow-20000101-000000"); err == nil || !strings.Contains(err.Error(), "no flow") {
		t.Fatalf("unknown flow: %v", err)
	}
}

func TestFlowListCommand(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.seed()
	out, err := flowCmd(t, "flow", "list")
	if err != nil {
		t.Fatal(err)
	}
	if out != "no flows\n" || f.calls[0] != "list "+flowRepoA {
		t.Fatalf("list of this repository: %v %q", f.calls, out)
	}
	out, err = flowCmd(t, "flow", "list", "--all")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, flowID) || !strings.Contains(out, "1 merged, 1 stuck") || !strings.Contains(out, flowRepoB) {
		t.Fatalf("list --all:\n%s", out)
	}
	out, err = flowCmd(t, "flow", "list", "--all", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got mcp.FlowListOut
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Flows) != 1 || got.Flows[0].Plans != 2 {
		t.Fatalf("list --json: %v %s", err, out)
	}
}

func TestFlowStopResumeAnswerAndSupervise(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.seed()
	out, err := flowCmd(t, "flow", "stop", flowID)
	if err != nil || !strings.Contains(out, "stopping") {
		t.Fatalf("stop: %v %s", err, out)
	}
	out, err = flowCmd(t, "flow", "resume", flowID)
	if err != nil || !strings.Contains(out, "resumed") {
		t.Fatalf("resume: %v %s", err, out)
	}
	if _, err := flowCmd(t, "--_flow", flowID); err != nil {
		t.Fatalf("--_flow: %v", err)
	}
	want := []string{"stop beta/" + flowID, "resume beta/" + flowID, "supervise beta/" + flowID}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %v, want %v", f.calls, want)
	}
	// Each opened the flow store, then the deps of the flow's repository.
	if !reflect.DeepEqual(f.envFor, []string{"", flowRepoB, "", flowRepoB, "", flowRepoB}) {
		t.Fatalf("deps of %v", f.envFor)
	}
	f.resumeErr = errors.New("flow " + flowID + ": its supervisor still runs")
	if _, err := flowCmd(t, "flow", "resume", flowID); err == nil || !strings.Contains(err.Error(), "still runs") {
		t.Fatalf("resume refusal: %v", err)
	}

	if out, err := flowCmd(t, "flow", "answer", flowID, "b", "skip"); err != nil || !strings.Contains(out, "skipped") {
		t.Fatalf("answer skip: %v %s", err, out)
	}
	if out, err := flowCmd(t, "flow", "answer", flowID, "b", "retry", "please"); err != nil || !strings.Contains(out, "queued again") {
		t.Fatalf("answer retry: %v %s", err, out)
	}
	wantAnswers := [][]string{
		{"beta", flowID, "b", "skip", core.OverruleVerdict, core.AnsweredByCLI},
		{"beta", flowID, "b", "retry please", core.AnswerVerdict, core.AnsweredByCLI},
	}
	if !reflect.DeepEqual(f.answers, wantAnswers) {
		t.Fatalf("answers %v, want %v", f.answers, wantAnswers)
	}
	if _, err := flowCmd(t, "flow", "answer", flowID, "zz", "skip"); err == nil || !strings.Contains(err.Error(), "has no plan zz") {
		t.Fatalf("unknown plan: %v", err)
	}
}

// TestFlowDepsOfTheMCPServer: the command line gives the MCP server its flow deps, under the wavego home, with
// output that never reaches the protocol stream.
func TestFlowDepsOfTheMCPServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	if mcp.FlowDeps == nil {
		t.Fatal("the MCP server has no flow deps")
	}
	d, err := mcp.FlowDeps("", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d.Store.Home != home || d.Exec == nil || d.Detach == nil || d.Notify == nil || d.Out == nil || d.Out == os.Stdout {
		t.Fatalf("deps %+v", d)
	}
	r := &core.FakeRunner{}
	r.On("/bin/wavego run", core.Response{Stdout: "started\n"})
	r.On("/bin/wavego land", core.Response{Stderr: "wavego: land refuses\n", Exit: 2})
	exec := flowExec("/bin/wavego", r)
	if out, err := exec(context.Background(), "/repo", "run", "store:a"); err != nil || out != "started\n" {
		t.Fatalf("exec: %q %v", out, err)
	}
	if _, err := exec(context.Background(), "/repo", "land", "--pr", "3"); err == nil || !strings.Contains(err.Error(), "land refuses") {
		t.Fatalf("exec failure: %v", err)
	}
	if c := r.Calls()[0]; c.Dir != "/repo" || c.Line() != "/bin/wavego run store:a" {
		t.Fatalf("ran %+v", c)
	}
}
