package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// v2.7 SPEC §6: wave_resume's reload_plan takes a stored plan again, by the path of wavego resume --reload-plan.

// stoppedRun makes a stopped run of e.repo in the store: of the stored plan name when name is not "", else of
// the plan folder docs/p1. A run of a stored plan gets the copy of the plan its run folder holds.
func stoppedRun(t *testing.T, e *env, fp *fakePlans, name string) core.Run {
	t.Helper()
	m := core.RunMeta{Repo: e.repo, PlanDir: "docs/p1", Prefix: "p1", Feature: "feat/p1"}
	if name != "" {
		m = core.RunMeta{Repo: e.repo, Prefix: "sp", Feature: "feat/sp", PlanKind: core.PlanStore, PlanName: name,
			Options: map[string]string{"plan_kind": core.PlanStore, "plan_name": name}}
	}
	r, err := e.st.CreateRun(m)
	if err != nil {
		t.Fatal(err)
	}
	if name != "" {
		copyPlan(t, fp, name, r.Dir())
	}
	for _, ev := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Repo: e.repo, Plan: m.PlanDir, Prefix: m.Prefix,
			Feature: m.Feature, PR: core.PRNone, Max: 1, Batches: [][]core.PackageID{{"1.1"}, {"1.2"}}}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunStopped, Reason: "stop"}),
	} {
		if err := r.Emit(ev); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// copyPlan writes the stored plan name into the run folder dir's plan copy, as a run does when it starts.
func copyPlan(t *testing.T, fp *fakePlans, name, dir string) {
	t.Helper()
	src, _, err := fp.Get("example-app", name)
	if err != nil {
		t.Fatal(err)
	}
	files, _ := src.Files()
	for _, f := range files {
		b, _ := src.ReadFile(f)
		if err := os.MkdirAll(filepath.Join(dir, "plan"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plan", f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// fakeResume answers wavego resume like the command line: with --reload-plan the stored plan is copied into the
// run folder again (what sched does; TestStoredPlanReload proves that part), without it nothing changes.
func fakeResume(t *testing.T, e *env, fp *fakePlans, r core.Run) {
	e.runner.OnFunc("/bin/wavego resume "+r.ID(), func(c core.Call) core.Response {
		if slices.Contains(c.Args, "--reload-plan") {
			copyPlan(t, fp, "demo", r.Dir())
			return core.Response{Stdout: "the stored plan demo is taken again into " + filepath.Join(r.Dir(), "plan") + "\n"}
		}
		return core.Response{}
	})
}

func copyText(t *testing.T, r core.Run) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.Dir(), "plan", "IMPLEMENTATION_PLAN.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// revisedFiles is planFiles with package 1.2's section changed.
func revisedFiles() map[string]any {
	files := planFiles()
	files["IMPLEMENTATION_PLAN.md"] = strings.Replace(storedImpl, "Do two.", "Do two, revised.", 1)
	return files
}

// TestResumeReloadPlanStored: a put between stop and resume shows in the run's copy with reload_plan, and the
// answer says the plan was taken again.
func TestResumeReloadPlanStored(t *testing.T) {
	e, fp := setupPlans(t)
	if out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()}); isErr {
		t.Fatal(out)
	}
	r := stoppedRun(t, e, fp, "demo")
	fakeResume(t, e, fp, r)
	if out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": revisedFiles()}); isErr {
		t.Fatal(out)
	}
	if strings.Contains(copyText(t, r), "revised") {
		t.Fatal("the put changed the run's copy by itself")
	}
	out, isErr := e.call(ToolResume, map[string]any{"run": r.ID(), "reload_plan": true})
	if isErr {
		t.Fatal(out)
	}
	lines := e.runner.Lines()
	if len(lines) != 1 || !strings.HasSuffix(lines[0], "/bin/wavego resume "+r.ID()+" --detach --reload-plan") {
		t.Fatalf("ran %q", lines)
	}
	if !strings.Contains(copyText(t, r), "Do two, revised.") {
		t.Errorf("the run's copy does not have the revised plan:\n%s", copyText(t, r))
	}
	var ans map[string]string
	if err := json.Unmarshal([]byte(out), &ans); err != nil {
		t.Fatalf("answer %s: %v", out, err)
	}
	if ans["plan"] != "the stored plan demo was taken again into the run's copy" || ans["resumed"] != "detached" {
		t.Errorf("answer %s", out)
	}
}

// TestResumeWithoutReloadKeepsCopy: without reload_plan the flag is not passed, the copy stays as it was and
// the answer says nothing of the plan.
func TestResumeWithoutReloadKeepsCopy(t *testing.T) {
	e, fp := setupPlans(t)
	if out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()}); isErr {
		t.Fatal(out)
	}
	r := stoppedRun(t, e, fp, "demo")
	fakeResume(t, e, fp, r)
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": revisedFiles()})
	for _, args := range []map[string]any{{"run": r.ID()}, {"run": r.ID(), "reload_plan": false}} {
		out, isErr := e.call(ToolResume, args)
		if isErr {
			t.Fatal(out)
		}
		if strings.Contains(out, `"plan"`) {
			t.Errorf("answer %s", out)
		}
	}
	for _, l := range e.runner.Lines() {
		if !strings.HasSuffix(l, "/bin/wavego resume "+r.ID()+" --detach") {
			t.Errorf("ran %q", l)
		}
	}
	if strings.Contains(copyText(t, r), "revised") {
		t.Error("the run's copy changed without reload_plan")
	}
}

// TestResumeReloadPlanRepoRefused: a run of a plan folder in the repository is refused with the reason, and
// nothing runs.
func TestResumeReloadPlanRepoRefused(t *testing.T) {
	e, fp := setupPlans(t)
	r := stoppedRun(t, e, fp, "")
	out, isErr := e.call(ToolResume, map[string]any{"run": r.ID(), "reload_plan": true})
	if !isErr {
		t.Fatalf("not refused: %s", out)
	}
	for _, want := range []string{"plan folder docs/p1 of the repository", "reload_plan is only for a stored plan", "resume without it"} {
		if !strings.Contains(out, want) {
			t.Errorf("refusal lacks %q: %s", want, out)
		}
	}
	if lines := e.runner.Lines(); len(lines) != 0 {
		t.Errorf("ran %q", lines)
	}
	// Without reload_plan the same run resumes as before.
	if out, isErr := e.call(ToolResume, map[string]any{"run": r.ID()}); isErr {
		t.Fatal(out)
	}
}

// TestResumeSchemaHasReloadPlan: wave_resume's schema offers reload_plan as a boolean and its description says
// when to use it.
func TestResumeSchemaHasReloadPlan(t *testing.T) {
	for _, d := range toolDefs {
		if d.Name != ToolResume {
			continue
		}
		var s struct {
			Properties map[string]struct {
				Type string `json:"type"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(d.InputSchema, &s); err != nil {
			t.Fatal(err)
		}
		if p, ok := s.Properties["reload_plan"]; !ok || p.Type != "boolean" {
			t.Errorf("wave_resume's schema has no boolean reload_plan: %s", d.InputSchema)
		}
		if !strings.Contains(d.Description, "after wave_plan put revised a stored plan whose run stopped") {
			t.Errorf("description: %s", d.Description)
		}
		if diff := schemaDiff(d.InputSchema, ResumeIn{}); diff != "" {
			t.Error(diff)
		}
		return
	}
	t.Fatal("no wave_resume tool")
}
