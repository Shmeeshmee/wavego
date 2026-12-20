package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// withoutTotals is the JSON of a wave_status answer, without the totals line that ends it when no run is named.
func withoutTotals(out string) string {
	if i := strings.LastIndex(out, "\ntotal: "); i >= 0 {
		return out[:i]
	}
	return out
}

// TestStatusEndsWithActiveTotals: wave_status with no argument ends with one line of the totals of the active
// runs (v2.4 SPEC §2); the JSON before it still parses, and a status of one run has no such line.
func TestStatusEndsWithActiveTotals(t *testing.T) {
	e := setup(t, 0)
	out, isErr := e.call(ToolStatus, nil)
	if isErr {
		t.Fatalf("error: %s", out)
	}
	lines := strings.Split(out, "\n")
	want := "total: 1 active run, cost $0.00, tokens 0, 1 session running, 0 of 2 packages done, memory in use 4.0G"
	if last := lines[len(lines)-1]; last != want {
		t.Fatalf("last line %q, want %q\n%s", last, want, out)
	}
	var all []runOut
	if err := json.Unmarshal([]byte(withoutTotals(out)), &all); err != nil || len(all) != 1 || all[0].ID != e.ids[3] {
		t.Fatalf("%v: %s", err, out)
	}
	if len(out) > StatusLimit {
		t.Fatalf("status is %d characters", len(out))
	}
	out, _ = e.call(ToolStatus, map[string]any{"run": e.ids[3]})
	if strings.Contains(out, "total: ") {
		t.Fatalf("a status of one run has a totals line:\n%s", out)
	}
}
