package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestLandDryRunReturnsItsText(t *testing.T) {
	e := setup(t, 0)
	text := "#12 approved, no comments: waits for CI, merges\n#14 not reviewed: skips\n"
	e.runner.On("/bin/wavego land", core.Response{Stdout: text})
	out, isErr := e.call(ToolLand, map[string]any{"repo": e.repo, "prs": []int{12, 14, 12}, "dry_run": true,
		"no_merge": true})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	if out != strings.TrimSpace(text) {
		t.Fatalf("text %q, want %q", out, text)
	}
	calls := e.runner.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls %v", e.runner.Lines())
	}
	if got, want := calls[0].Line(), "/bin/wavego land --pr 12 --pr 14 --dry-run --no-merge"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}
	if calls[0].Dir != e.repo {
		t.Fatalf("ran in %q, want %q", calls[0].Dir, e.repo)
	}

	// all, and a failing dry run is a tool error with its message.
	e.runner.On("/bin/wavego land", core.Response{Stderr: "wavego: land: gh is not signed in\n", Exit: 2})
	out, isErr = e.call(ToolLand, map[string]any{"repo": e.repo, "all": true, "dry_run": true})
	if !isErr || !strings.Contains(out, "not signed in") {
		t.Fatalf("failure not reported: %v %s", isErr, out)
	}
	if got, want := e.runner.Calls()[1].Line(), "/bin/wavego land --all --dry-run"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}
}

func TestLandDryRunStillReading(t *testing.T) {
	e := setup(t, 100*time.Millisecond)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	e.runner.OnFunc("/bin/wavego land", func(core.Call) core.Response { <-block; return core.Response{} })
	t0 := time.Now()
	out, isErr := e.call(ToolLand, map[string]any{"repo": e.repo, "dry_run": true})
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("took %v", d)
	}
	if isErr || !strings.Contains(out, "still reading") {
		t.Fatalf("no still reading: %v %s", isErr, out)
	}
}

func TestLandStartsDetachedAndReturnsTheRunID(t *testing.T) {
	e := setup(t, 0)
	e.runner.On("/bin/wavego land", core.Response{Stdout: "started land-20261205-101500 in the background\n"})
	out, isErr := e.call(ToolLand, map[string]any{"repo": e.repo, "prs": []int{7}})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if res["run"] != "land-20261205-101500" || res["kind"] != "land" || res["repo"] != e.repo {
		t.Fatalf("land: %s", out)
	}
	if got, want := e.runner.Calls()[0].Line(), "/bin/wavego land --pr 7 --detach"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}

	// No arguments: the recorded pull requests, detached.
	e.call(ToolLand, map[string]any{"repo": e.repo})
	if got, want := e.runner.Calls()[1].Line(), "/bin/wavego land --detach"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}

	// A failing start is a tool error.
	e.runner.On("/bin/wavego land", core.Response{Stderr: "wavego: land: no remote\n", Exit: 2})
	if out, isErr := e.call(ToolLand, map[string]any{"repo": e.repo}); !isErr || !strings.Contains(out, "no remote") {
		t.Fatalf("failure not reported: %v %s", isErr, out)
	}
}

func TestLandDoesNotBlock(t *testing.T) {
	e := setup(t, 100*time.Millisecond)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	e.runner.OnFunc("/bin/wavego land", func(core.Call) core.Response { <-block; return core.Response{} })
	out, isErr := e.call(ToolLand, map[string]any{"repo": e.repo, "all": true})
	if isErr || !strings.Contains(out, "wave_status") {
		t.Fatalf("land: %v %s", isErr, out)
	}
	if got, want := e.runner.Calls()[0].Line(), "/bin/wavego land --all --detach"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}
}

func TestLandRefusesBadInput(t *testing.T) {
	e := setup(t, 0)
	outside := t.TempDir()
	for _, args := range []map[string]any{
		{"repo": outside},
		{"repo": outside, "dry_run": true},
		{"repo": ""},
		{"repo": e.repo, "prs": []int{0}},
		{"repo": e.repo, "prs": []int{-3}},
		{"repo": e.repo, "prs": []int{4}, "all": true},
		{"repo": e.repo, "branch": "x"},
	} {
		if out, isErr := e.call(ToolLand, args); !isErr {
			t.Errorf("%v not refused: %s", args, out)
		}
	}
	out, _ := e.call(ToolLand, map[string]any{"repo": outside})
	if !strings.Contains(out, "mcp.allow_repos") {
		t.Errorf("refusal does not name the allow list: %s", out)
	}
	if len(e.runner.Calls()) != 0 {
		t.Fatalf("a refused land executed wavego: %v", e.runner.Lines())
	}
}

func TestLandIsListedWithSchemaAndOwnersWord(t *testing.T) {
	e := setup(t, 0)
	m := e.request("tools/list", nil)
	var res struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(m.Result, &res); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tl := range res.Tools {
		if tl.Name != ToolLand {
			continue
		}
		found = true
		var schema struct {
			Type       string                     `json:"type"`
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		if err := json.Unmarshal(tl.InputSchema, &schema); err != nil || schema.Type != "object" {
			t.Fatalf("schema: %v %s", err, tl.InputSchema)
		}
		for _, p := range []string{"repo", "prs", "all", "dry_run", "no_merge"} {
			if schema.Properties[p] == nil {
				t.Errorf("schema has no %s: %s", p, tl.InputSchema)
			}
		}
		if len(schema.Required) != 1 || schema.Required[0] != "repo" {
			t.Errorf("required %v", schema.Required)
		}
		d := strings.ToLower(tl.Description)
		if !strings.Contains(d, "when the owner asked in this conversation") || !strings.Contains(d, "do not ask whether they reviewed") {
			t.Errorf("description does not say that the owner's word is needed and enough: %s", tl.Description)
		}
	}
	if !found {
		t.Fatal("wave_land is not listed")
	}
}

func TestStartWithPrepare(t *testing.T) {
	e := setup(t, 0)
	e.runner.On("/bin/wavego run", core.Response{
		Stdout: "prepared feat/p1 from main at abc1234\nstarted p1-20261205-101500 in the background\n"})
	out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1", "prepare": true})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if res["run"] != "p1-20261205-101500" || res["prepared"] != "prepared feat/p1 from main at abc1234" {
		t.Fatalf("start: %s", out)
	}
	if got, want := e.runner.Calls()[0].Line(), "/bin/wavego run docs/p1 --all --detach --prepare"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}

	// A refusal of prepare is a tool error with its message.
	e.runner.On("/bin/wavego run", core.Response{Stderr: "wavego: run: uncommitted outside the plan folder: go.mod\n",
		Exit: 2})
	out, isErr = e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1", "prepare": true})
	if !isErr || !strings.Contains(out, "go.mod") {
		t.Fatalf("refusal not reported: %v %s", isErr, out)
	}
	// Without prepare no --prepare and no prepared.
	e.runner.On("/bin/wavego run", core.Response{Stdout: "started p1-20261205-101600 in the background\n"})
	out, _ = e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1"})
	if strings.Contains(out, "prepared") || strings.Contains(e.runner.Calls()[2].Line(), "--prepare") {
		t.Fatalf("prepare without asking: %s %s", out, e.runner.Calls()[2].Line())
	}
}
