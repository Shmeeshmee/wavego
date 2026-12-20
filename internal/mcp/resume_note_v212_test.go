package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestResumeNotePassed (v2.12 SPEC Q5): wave_resume's note reaches wavego resume as --note, whole, and the
// answer says so; a blank note passes nothing.
func TestResumeNotePassed(t *testing.T) {
	e, fp := setupPlans(t)
	r := stoppedRun(t, e, fp, "")
	var args [][]string
	e.runner.OnFunc("/bin/wavego resume "+r.ID(), func(c core.Call) core.Response {
		args = append(args, c.Args)
		return core.Response{}
	})
	out, isErr := e.call(ToolResume, map[string]any{"run": r.ID(), "note": "  Use the second option.\nKeep the column. "})
	if isErr {
		t.Fatal(out)
	}
	if len(args) != 1 {
		t.Fatalf("ran %v", args)
	}
	i := slices.Index(args[0], "--note")
	if i < 0 || i+1 >= len(args[0]) || args[0][i+1] != "Use the second option.\nKeep the column." || !slices.Contains(args[0], "--detach") {
		t.Errorf("args %q", args[0])
	}
	var ans map[string]string
	if err := json.Unmarshal([]byte(out), &ans); err != nil || !strings.Contains(ans["note"], "every session") {
		t.Errorf("answer %s %v", out, err)
	}
	out, isErr = e.call(ToolResume, map[string]any{"run": r.ID(), "note": " \n"})
	if isErr {
		t.Fatal(out)
	}
	if len(args) != 2 || slices.Contains(args[1], "--note") || strings.Contains(out, `"note"`) {
		t.Errorf("blank note: args %q answer %s", args[1], out)
	}
}
