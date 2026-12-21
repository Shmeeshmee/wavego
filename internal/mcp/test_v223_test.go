package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func testServer(t *testing.T) (*server, *core.FakeRunner, string) {
	t.Helper()
	e := setup(t, 0)
	s := newServer(Deps{AllowRepos: []string{e.repo}, Store: e.st, Runner: e.runner, Self: "/bin/wavego", Wait: 5e9})
	return s, e.runner, e.repo
}

// TestWaveTestStartsDetached: wave_test runs `wavego test --detach` in the repository with its place and areas
// and returns the run id.
func TestWaveTestStartsDetached(t *testing.T) {
	s, runner, repo := testServer(t)
	runner.On("/bin/wavego test", core.Response{Stdout: "test test-20261221-101500 started in the background (pid 7)\n"})
	out, err := s.test(context.Background(), TestIn{Repo: repo, Where: "local", Areas: []string{"Auth", " ", "auth", "Sign in"}})
	if err != nil {
		t.Fatal(err)
	}
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); err != nil || res["run"] != "test-20261221-101500" || res["kind"] != "test" || res["repo"] != repo {
		t.Fatalf("%v %s", err, out)
	}
	calls := runner.Calls()
	if len(calls) != 1 || calls[0].Dir != repo {
		t.Fatalf("calls %v", runner.Lines())
	}
	if got, want := calls[0].Line(), "/bin/wavego test --local --area Auth --area Sign in --detach"; got != want {
		t.Errorf("ran %q, want %q", got, want)
	}

	// A request left to the run that runs returns its line; a failure is a tool error.
	runner.On("/bin/wavego test", core.Response{Stdout: "10:00:00 test: a test run of /src/app on staging runs; abc1234 waits for it\n"})
	if out, err := s.test(context.Background(), TestIn{Repo: repo}); err != nil || !strings.Contains(out, "waits for it") {
		t.Errorf("%q %v", out, err)
	}
	runner.On("/bin/wavego test", core.Response{Stderr: "wavego: test: /src/app has no .wavego/TESTS.md\n", Exit: 2})
	if _, err := s.test(context.Background(), TestIn{Repo: repo, Where: "staging"}); err == nil || !strings.Contains(err.Error(), "TESTS.md") {
		t.Errorf("failure: %v", err)
	}
	if got := runner.Calls()[2].Line(); got != "/bin/wavego test --staging --detach" {
		t.Errorf("ran %q", got)
	}
}

// TestWaveTestRefused: a repository not allowed, an unknown place or a flag as an area runs nothing.
func TestWaveTestRefused(t *testing.T) {
	s, runner, repo := testServer(t)
	for _, in := range []TestIn{{Repo: "/not/allowed"}, {Repo: repo, Where: "production"}, {Repo: repo, Areas: []string{"--commit"}}} {
		if _, err := s.test(context.Background(), in); err == nil {
			t.Errorf("%+v: no error", in)
		}
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("ran %v", runner.Lines())
	}
}

// TestWaveTestSchema: the schema is valid and names exactly the input's fields.
func TestWaveTestSchema(t *testing.T) {
	var schema struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(testDef.InputSchema, &schema); err != nil || schema.Type != "object" {
		t.Fatalf("%v %s", err, testDef.InputSchema)
	}
	if len(schema.Properties) != 3 || schema.Properties["repo"] == nil || schema.Properties["where"] == nil ||
		schema.Properties["areas"] == nil || len(schema.Required) != 1 || testDef.Name != ToolTest || testDef.Description == "" {
		t.Errorf("%+v", schema)
	}
}
