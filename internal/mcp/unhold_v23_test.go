package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// v2.3 SPEC §3: wave_resume's unhold reaches wavego resume as --unhold, released by the chat.
func TestResumeUnholdPassed(t *testing.T) {
	e := setup(t, 0)
	if out, isErr := e.call(ToolResume, map[string]any{"run": e.ids[2], "unhold": []string{"1.1", " all "}}); isErr {
		t.Fatal(out)
	}
	if out, isErr := e.call(ToolResume, map[string]any{"run": e.ids[2], "unhold": []string{}}); isErr {
		t.Fatal(out)
	}
	lines := e.runner.Lines()
	if len(lines) != 2 {
		t.Fatalf("ran %v", lines)
	}
	if want := "/bin/wavego resume " + e.ids[2] + " --detach --unhold 1.1,all --unhold-by chat"; !strings.HasSuffix(lines[0], want) {
		t.Errorf("ran %q, want %q", lines[0], want)
	}
	if strings.Contains(lines[1], "unhold") {
		t.Errorf("an empty unhold was passed: %q", lines[1])
	}
}

// v2.3 SPEC §4: a package on its plan's own model gives no warning; one on another model names both.
func TestCheckPlanModelWarnings(t *testing.T) {
	head := "# prefix: sp\n# title: t\n# model: claude-opus-5-5\n# effort: high\n# batch: 1.1 1.2 1.3\n" +
		"# package\ttickets\ttitle\tmodel\teffort\n"
	impl := "# Plan\n\n### 1.1 One\n\nDo.\n\n### 1.2 Two\n\nDo.\n\n### 1.3 Three\n\nDo.\n"
	check := func(rows string) []string {
		t.Helper()
		problems, warnings := CheckPlan(memSource{name: "p", files: map[string][]byte{
			"RUN.tsv": []byte(head + rows), "IMPLEMENTATION_PLAN.md": []byte(impl)}})
		if len(problems) > 0 {
			t.Fatalf("problems %v", problems)
		}
		return warnings
	}
	if w := check("1.1\t-\ta\tclaude-opus-5-5\thigh\n1.2\t-\tb\t\t\n1.3\t-\tc\t\t\n"); len(w) != 0 {
		t.Errorf("same model: %v", w)
	}
	w := check("1.1\t-\ta\t\t\n1.2\t-\tb\tclaude-sonnet-5-5\t\n1.3\t-\tc\t\tlow\n")
	want := []string{"package 1.2 runs on the model claude-sonnet-5-5, not the plan's claude-opus-5-5",
		"package 1.3 runs at the effort low, not the plan's high"}
	if strings.Join(w, "\n") != strings.Join(want, "\n") {
		t.Errorf("warnings %q", w)
	}
}

// TestResumeSchemaHasUnhold: the hand-written schema of wave_resume offers unhold, so a client sends it.
func TestResumeSchemaHasUnhold(t *testing.T) {
	for _, d := range toolDefs {
		if d.Name != ToolResume {
			continue
		}
		var s struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if err := json.Unmarshal(d.InputSchema, &s); err != nil {
			t.Fatal(err)
		}
		if _, ok := s.Properties["unhold"]; !ok {
			t.Errorf("wave_resume's schema has no unhold: %s", d.InputSchema)
		}
		return
	}
	t.Fatal("no wave_resume tool")
}
