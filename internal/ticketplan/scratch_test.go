package ticketplan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/planstore"
)

// TestPlanLeavesScratchFiles: a planning session that left a placeholder tail.tmp in out, and a *.tmp and a
// dot-file in notes/, still gives a stored plan; the scratch files are removed and not stored. Its tools write
// files but cannot delete them, so such a file used to block the ticket.
func TestPlanLeavesScratchFiles(t *testing.T) {
	r, f, home, _ := planWith(t, map[string]string{TicketFile: readyJSON, "RUN.tsv": goodRun,
		"IMPLEMENTATION_PLAN.md": goodImpl, "tail.tmp": "placeholder\n", "notes/1.1.txt": "A note.\n",
		"notes/draft.tmp": "x\n", "notes/.1.1.txt.swp": "x\n", "SPEC.md~": "old\n"}, 0)
	if len(r.Problems) > 0 || !r.Ready || r.PlanName != "issue-7" {
		t.Fatalf("result: %+v", r)
	}
	src, _, err := planstore.Open(home).Get("demo", "issue-7")
	if err != nil {
		t.Fatalf("get the stored plan: %v", err)
	}
	for _, name := range []string{"tail.tmp", "notes/draft.tmp", "notes/.1.1.txt.swp", "SPEC.md~"} {
		if _, err := src.ReadFile(name); err == nil {
			t.Errorf("%s was stored with the plan", name)
		}
	}
	if b, err := src.ReadFile("notes/1.1.txt"); err != nil || string(b) != "A note.\n" {
		t.Errorf("notes/1.1.txt: %q, %v", b, err)
	}
	out := filepath.Join(filepath.Dir(f.dir), OutDir)
	if _, err := os.Stat(filepath.Join(out, "tail.tmp")); !os.IsNotExist(err) {
		t.Errorf("tail.tmp is still in out: %v", err)
	}
}

// TestPlanStrayPlanNameStillFails: a file that is not scratch and not a name a plan may hold still blocks the
// ticket; only scratch files are removed.
func TestPlanStrayPlanNameStillFails(t *testing.T) {
	r, _, home, _ := planWith(t, map[string]string{TicketFile: readyJSON, "RUN.tsv": goodRun,
		"IMPLEMENTATION_PLAN.md": goodImpl, "PLAN.md": "# Plan\n"}, 0)
	if r.Ready || r.PlanName != "" || !strings.Contains(strings.Join(r.Problems, "\n"), "PLAN.md is not a file a plan may hold") {
		t.Fatalf("result: %+v", r)
	}
	if _, _, err := planstore.Open(home).Get("demo", "issue-7"); err == nil {
		t.Fatal("a plan was stored despite PLAN.md")
	}
}

func TestIsScratch(t *testing.T) {
	for name, want := range map[string]bool{
		"tail.tmp": true, "notes/x.tmp": true, "a.TEMP": true, "RUN.tsv.bak": true, "SPEC.md~": true, ".DS_Store": true,
		".scratch/plan.md": true, "notes/.1.1.txt.swp": true, "x.orig": true,
		"RUN.tsv": false, "IMPLEMENTATION_PLAN.md": false, "notes/1.1.txt": false, "tickets/1.1.md": false,
		"PLAN.md": false, "notes/tmp.txt": false,
	} {
		if got := IsScratch(name); got != want {
			t.Errorf("IsScratch(%q) = %v, want %v", name, got, want)
		}
	}
}
