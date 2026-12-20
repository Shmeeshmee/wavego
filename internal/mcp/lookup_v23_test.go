package mcp

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// lookupSetup is setup with both seeded repositories allowed, a run of alpha stopped by a hold and a run of beta
// that waits for beta's running run (ids[3]).
func lookupSetup(t *testing.T) (e *env, held, waiting string) {
	t.Helper()
	e = setupWith(t, 0, func(d *Deps) { d.AllowRepos = append(d.AllowRepos, storetest.RepoA) })
	home := os.Getenv("WAVEGO_HOME")
	held = storetest.SeedHeld(t, home, storetest.Start.Add(10*24*time.Hour))
	waiting = storetest.SeedWaiting(t, home, storetest.Start.Add(10*24*time.Hour+time.Hour), e.ids[3])
	return e, held, waiting
}

// TestStatusReportStopByIDAlone: wave_status, wave_report and wave_stop find a run by its id alone in either
// allowed project (v2.3 SPEC §2).
func TestStatusReportStopByIDAlone(t *testing.T) {
	e, held, waiting := lookupSetup(t)
	for _, id := range []string{held, waiting, e.ids[0], e.ids[2]} {
		out, isErr := e.call(ToolStatus, map[string]any{"run": id})
		var o runOut
		if isErr || json.Unmarshal([]byte(out), &o) != nil || o.ID != id {
			t.Errorf("wave_status %s: %v %s", id, isErr, out)
		}
		if out, isErr := e.call(ToolReport, map[string]any{"run": id}); isErr || !strings.Contains(out, id) {
			t.Errorf("wave_report %s: %v %s", id, isErr, out)
		}
	}
	if out, isErr := e.call(ToolStop, map[string]any{"run": held}); isErr || !strings.Contains(out, "is stopped already") {
		t.Errorf("wave_stop of the held run: %v %s", isErr, out)
	}
	if len(e.runner.Calls()) != 0 {
		t.Fatalf("ran %v", e.runner.Lines())
	}
}

// TestIDInNoAllowedRepositoryIsRefused: an id the store has only in a repository not allowed, and an id it does
// not have, are refused by wave_status, wave_report and wave_stop with the same sentence.
func TestIDInNoAllowedRepositoryIsRefused(t *testing.T) {
	e := setup(t, 0) // alpha (ids[0], ids[1]) is not allowed
	for _, id := range []string{e.ids[0], "zz-20990101-000000"} {
		for _, tool := range []string{ToolStatus, ToolReport, ToolStop} {
			out, isErr := e.call(tool, map[string]any{"run": id})
			want := "run " + id + " is in no allowed repository; wave_status lists the runs of the allowed ones"
			if !isErr || !strings.Contains(out, want) {
				t.Errorf("%s %s: %v %s", tool, id, isErr, out)
			}
		}
	}
	if len(e.runner.Calls()) != 0 {
		t.Fatalf("ran %v", e.runner.Lines())
	}
}

// TestStatusListsWaitingRuns: wave_status with no argument and with repo lists the waiting run with what it
// waits for and its branch, and no batch started; another repository's list leaves it out.
func TestStatusListsWaitingRuns(t *testing.T) {
	e, _, waiting := lookupSetup(t)
	for _, args := range []map[string]any{nil, {"repo": storetest.RepoB}} {
		out, isErr := e.call(ToolStatus, args)
		var outs []runOut
		if isErr || json.Unmarshal([]byte(withoutTotals(out)), &outs) != nil {
			t.Fatalf("wave_status %v: %v %s", args, isErr, out)
		}
		var w *runOut
		for i := range outs {
			if outs[i].ID == waiting {
				w = &outs[i]
			}
		}
		if w == nil || w.Status != core.RunWaiting || w.After != e.ids[3] || w.Branch != "feat/"+storetest.WaitingPrefix || w.Plan != "docs/"+storetest.WaitingPrefix || w.Project != storetest.ProjectB ||
			len(w.Batches) != 0 || w.Forecast != nil {
			t.Fatalf("wave_status %v: the waiting run %+v in\n%s", args, w, out)
		}
		if !strings.Contains(out, `"status":"waiting","after":"`+e.ids[3]+`","branch":"feat/w1"`) {
			t.Fatalf("wave_status %v: %s", args, out)
		}
	}
	out, _ := e.call(ToolStatus, map[string]any{"repo": storetest.RepoA})
	if strings.Contains(out, waiting) {
		t.Fatalf("alpha's list has beta's waiting run: %s", out)
	}
}

// TestStopCancelsWaitingRunByID: wave_stop with a waiting run's id alone cancels it through `wavego stop` in its
// repository.
func TestStopCancelsWaitingRunByID(t *testing.T) {
	e, _, waiting := lookupSetup(t)
	out, isErr := e.call(ToolStop, map[string]any{"run": waiting})
	if isErr || !strings.Contains(out, "cancelling: the run was waiting for "+e.ids[3]) {
		t.Fatalf("wave_stop: %v %s", isErr, out)
	}
	calls := e.runner.Calls()
	if len(calls) != 1 || calls[0].Line() != "/bin/wavego stop "+waiting || calls[0].Dir != normRepo(storetest.RepoB) {
		t.Fatalf("ran %v", e.runner.Lines())
	}
}

// TestStatusOfHeldRun: a run stopped by a hold reads "stopped: on hold before 1.1 (batch 2)"; its batch and
// package are held, its integration not started, and nothing failed.
func TestStatusOfHeldRun(t *testing.T) {
	e, held, _ := lookupSetup(t)
	out, isErr := e.call(ToolStatus, map[string]any{"run": held})
	var o runOut
	if isErr || json.Unmarshal([]byte(out), &o) != nil {
		t.Fatalf("wave_status: %v %s", isErr, out)
	}
	if o.Status != core.RunStopped || o.StatusText != "stopped: on hold before 1.1 (batch 2)" || len(o.Batches) != 2 {
		t.Fatalf("%s", out)
	}
	b := o.Batches[1]
	if b.N != storetest.HeldBatch || b.Status != core.BatchHeld || b.Integration != "not started" ||
		len(b.Packages) == 0 || b.Packages[0].ID != storetest.HeldPkg || b.Packages[0].Status != core.PkgHeld {
		t.Fatalf("batch 2: %+v", b)
	}
	if strings.Contains(out, "failed") {
		t.Fatalf("a held run reads failed: %s", out)
	}
	sum, isErr := e.call(ToolReport, map[string]any{"run": held})
	if isErr || !strings.Contains(sum, "stopped: on hold before 1.1 (batch 2)") ||
		!strings.Contains(sum, "`wave_resume` with `unhold: [\"1.1\"]`, or `wavego resume "+held+" --unhold 1.1`") {
		t.Fatalf("wave_report:\n%s", sum)
	}
}
