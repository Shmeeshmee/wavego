package cli

import (
	"strings"
	"testing"
)

// TestStatusEndsWithActiveTotals: `wavego status` with no argument ends with one line of the totals of the
// active runs (v2.4 SPEC §2); a status of one run and --json have none.
func TestStatusEndsWithActiveTotals(t *testing.T) {
	_, ids := textSetup(t)
	out, errOut, code := textRun("status")
	want := "\n\ntotal: 1 active run, cost $0.00, tokens 0, 1 session running, 0 of 2 packages done, memory in use 4.0G\n"
	if code != 0 || !strings.HasSuffix(out, want) || !strings.Contains(out, "run "+ids[3]) {
		t.Fatalf("exit %d, want it to end with %q\n%s%s", code, want, out, errOut)
	}
	for _, args := range [][]string{{"status", ids[3]}, {"status", "--json"}, {"status", "--all"}} {
		if out, _, _ := textRun(args...); strings.Contains(out, "total: ") {
			t.Errorf("%v has a totals line:\n%s", args, out)
		}
	}
}
