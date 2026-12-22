package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestStatusAndReportOfALand: status and report of a land run show one row per pull request with its
// address made from the history; status --all marks it as a land.
func TestStatusAndReportOfALand(t *testing.T) {
	home, _ := textSetup(t)
	id := storetest.SeedLand(t, home, storetest.Start.Add(9*24*time.Hour+time.Hour))

	out, errOut, code := textRun("status", id)
	if code != 0 || !strings.Contains(out, "land of 3 pull requests") || !strings.Contains(out, "ADDRESS") {
		t.Fatalf("status: exit %d\n%s%s", code, out, errOut)
	}
	for _, want := range []string{"pr-1", "merged by squash", storetest.LandPRBase + "1", "pr-2", "fix, wait", "pr-3", "not reviewed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status lacks %q:\n%s", want, out)
		}
	}
	out, errOut, code = textRun("report", id)
	if code != 0 || !strings.Contains(out, "## Pull requests") ||
		!strings.Contains(out, "| pr-1 | approved | fix, merge | merged (squash) | merged by squash | 1 | $1.25 | "+storetest.LandPRBase+"1 |") {
		t.Fatalf("report: exit %d\n%s%s", code, out, errOut)
	}
	out, _, code = textRun("status", "--all")
	if code != 0 || !strings.Contains(out, "land: 1/3 merged") {
		t.Fatalf("status --all: exit %d\n%s", code, out)
	}
}
