package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// waitingRun creates a run of plan p1 in the test repository that waits for after on branch.
func (e *env) waitingRun(after, branch string) string {
	e.t.Helper()
	r, err := e.st.CreateRun(core.RunMeta{Repo: e.repo, PlanDir: "docs/p1", Prefix: "p1", Feature: branch})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, ev := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Project: "example-app", Repo: e.repo,
			Plan: "docs/p1", Prefix: "p1", Feature: branch, Max: 2, Batches: [][]core.PackageID{{"1.1", "1.2"}}}),
		core.NewEvent(core.EvRunWaiting, core.RunWaitingData{After: after, Branch: branch}),
	} {
		if err := r.Emit(ev); err != nil {
			e.t.Fatal(err)
		}
	}
	return r.ID()
}

func TestStartWithAfterRunsAChainedRun(t *testing.T) {
	e := setup(t, 0)
	before := e.ids[3]
	e.runner.On("/bin/wavego run", core.Response{Stdout: "p1-20261205-101500 waits for " + before + "\n"})
	out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1", "after": before,
		"branch": "feat/demo"})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if res["run"] != "p1-20261205-101500" || res["status"] != core.RunWaiting || res["after"] != before ||
		res["branch"] != "feat/demo" {
		t.Fatalf("start: %s", out)
	}
	want := "/bin/wavego run docs/p1 --all --after " + before + " --branch feat/demo --detach"
	if got := e.runner.Calls()[0].Line(); got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}

	// A plan folder as after, no branch: no --branch.
	e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1", "after": "docs/p0", "max": 3})
	if got, want := e.runner.Calls()[1].Line(), "/bin/wavego run docs/p1 --all --after docs/p0 --detach --max 3"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}

	// No run id printed: the waiting run of the plan is found in the store.
	id := e.waitingRun(before, "feat/demo")
	e.runner.On("/bin/wavego run", core.Response{Stdout: "ok\n"})
	out, isErr = e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1", "after": before})
	if isErr || !strings.Contains(out, `"run":"`+id+`"`) {
		t.Fatalf("waiting run not found: %v %s", isErr, out)
	}
}

func TestStartWithAfterRefusesBadInput(t *testing.T) {
	e := setup(t, 0)
	for _, args := range []map[string]any{
		{"repo": e.repo, "plan": "docs/p1", "after": "--all"},
		{"repo": e.repo, "plan": "docs/p1", "after": "x y"},
		{"repo": e.repo, "plan": "docs/p1", "after": "../other"},
		{"repo": e.repo, "plan": "docs/p1", "after": "p0-20261201-000000", "branch": "-b"},
		{"repo": e.repo, "plan": "docs/p1", "after": "p0-20261201-000000", "branch": "a..b"},
		{"repo": e.repo, "plan": "docs/p1", "branch": "feat/demo"},
		{"repo": e.repo, "plan": "docs/p1", "after": "p0-20261201-000000", "packages": []string{"1.1"}},
	} {
		if out, isErr := e.call(ToolStart, args); !isErr {
			t.Errorf("%v accepted: %s", args, out)
		}
	}
	if n := len(e.runner.Calls()); n != 0 {
		t.Fatalf("bad input executed wavego: %v", e.runner.Lines())
	}
}

func TestStatusAndProjectsShowWaitingRuns(t *testing.T) {
	e := setup(t, 0)
	id := e.waitingRun(e.ids[3], "feat/demo")

	out, isErr := e.call(ToolStatus, map[string]any{"run": id})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var ro runOut
	if err := json.Unmarshal([]byte(out), &ro); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if ro.Status != core.RunWaiting || ro.After != e.ids[3] || ro.Branch != "feat/demo" {
		t.Fatalf("waiting run status: %s", out)
	}

	// The default list has the running run and the waiting one.
	out, _ = e.call(ToolStatus, nil)
	var all []runOut
	if err := json.Unmarshal([]byte(withoutTotals(out)), &all); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	got := map[string]string{}
	for _, r := range all {
		got[r.ID] = r.Status + " " + r.After
	}
	if len(all) != 2 || got[e.ids[3]] != core.RunRunning+" " || got[id] != core.RunWaiting+" "+e.ids[3] {
		t.Fatalf("active runs: %s", out)
	}
	out, _ = e.call(ToolStatus, map[string]any{"repo": e.repo})
	if !strings.Contains(out, `"id":"`+id) || strings.Contains(out, `"id":"`+e.ids[3]) {
		t.Fatalf("waiting runs of the repository: %s", out)
	}

	out, _ = e.call(ToolProjects, map[string]any{"repo": e.repo})
	var ps []projectOut
	if err := json.Unmarshal([]byte(out), &ps); err != nil || len(ps) != 1 || len(ps[0].Plans) != 1 {
		t.Fatalf("projects: %v %s", err, out)
	}
	w := ps[0].Plans[0].Waiting
	if len(w) != 1 || w[0].Run != id || w[0].After != e.ids[3] || w[0].Branch != "feat/demo" {
		t.Fatalf("waiting runs of the plan: %s", out)
	}

	// Stopping a waiting run cancels it; resuming it is refused.
	out, isErr = e.call(ToolStop, map[string]any{"run": id})
	if isErr || !strings.Contains(out, "cancelling") {
		t.Fatalf("stop of a waiting run: %v %s", isErr, out)
	}
	if got, want := e.runner.Calls()[0].Line(), "/bin/wavego stop "+id; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}
	if out, isErr := e.call(ToolResume, map[string]any{"run": id}); !isErr {
		t.Fatalf("resume of a waiting run accepted: %s", out)
	}
}

func TestQueueShowsAPause(t *testing.T) {
	e := setup(t, 0)
	out, _ := e.call(ToolQueue, nil)
	if strings.Contains(out, "paused") {
		t.Fatalf("queue paused without a pause: %s", out)
	}
	until := time.Date(2026, 12, 5, 14, 30, 0, 0, time.FixedZone("x", 3600))
	e.queue.pausedUntil, e.queue.pauseReason = until, "rate limit\nuntil the window resets"
	out, isErr := e.call(ToolQueue, nil)
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var q queueOut
	if err := json.Unmarshal([]byte(out), &q); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if q.Paused == nil || q.Paused.Until != "2026-12-05T13:30:00Z" || q.Paused.Reason != "rate limit until the window resets" {
		t.Fatalf("pause: %s", out)
	}
	if len(q.Running) != 1 || len(q.Waiting) != 1 {
		t.Fatalf("leases with a pause: %s", out)
	}
}

// TestQueueListsEstimatesOfAllowedProjects: wave_queue lists the queue's estimates as `wavego queue` does,
// only for the projects of allowed repositories.
func TestQueueListsEstimatesOfAllowedProjects(t *testing.T) {
	e := setup(t, 0)
	e.queue.estimates = []core.EstimateRow{
		{Project: storetest.ProjectA, Kind: core.KindPackage, Estimate: 4 << 30, Source: core.EstimateDefault},
		{Project: storetest.ProjectB, Kind: core.KindPackage, Estimate: 3 << 30, Source: core.EstimateLearned,
			Peaks: []int64{2 << 30, 3 << 30}},
	}
	out, isErr := e.call(ToolQueue, nil)
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var q queueOut
	if err := json.Unmarshal([]byte(out), &q); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(q.Estimates) != 1 {
		t.Fatalf("estimates %+v, want only %s's", q.Estimates, storetest.ProjectB)
	}
	got := q.Estimates[0]
	if got.Project != storetest.ProjectB || got.EstimateGB != 3 || got.Source != core.EstimateLearned ||
		len(got.PeaksGB) != 2 || got.PeaksGB[1] != 3 {
		t.Fatalf("estimate %+v", got)
	}
}

func TestToolDescriptionsNameNoProject(t *testing.T) {
	e := setup(t, 0)
	m := e.request("tools/list", nil)
	if m.Error != nil {
		t.Fatalf("tools/list: %+v", m.Error)
	}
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
	names := []string{storetest.ProjectA, storetest.ProjectB, storetest.RepoA, storetest.RepoB, "/home/", "seed"}
	for _, tl := range res.Tools {
		text := strings.ToLower(tl.Description + " " + string(tl.InputSchema))
		for _, n := range names {
			if strings.Contains(text, strings.ToLower(n)) {
				t.Errorf("%s names %q: %s", tl.Name, n, text)
			}
		}
	}
	var start struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	for _, tl := range res.Tools {
		if tl.Name == ToolStart {
			json.Unmarshal(tl.InputSchema, &start)
		}
	}
	if start.Properties["after"] == nil || start.Properties["branch"] == nil {
		t.Fatalf("wave_start has no after or branch: %v", start.Properties)
	}
}
