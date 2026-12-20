package report_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// heldView loads the view of storetest.SeedHeld's run, stopped by a hold before 1.1 of batch 2.
func heldView(t *testing.T) *report.View {
	t.Helper()
	home := t.TempDir()
	id := storetest.SeedHeld(t, home, storetest.Start)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestHeldRunReport: a run stopped by a hold reads "stopped: on hold before 1.1 (batch 2)" in the report, the
// status and the summary; its batch and package are "held", its integration "not started", "Left to do" gives
// the release in one line, and nothing reads "failed" (v2.3 SPEC §3).
func TestHeldRunReport(t *testing.T) {
	v := heldView(t)
	at := storetest.Start.Add(time.Hour)
	const line = "stopped: on hold before 1.1 (batch 2)"
	release := "1.1 is held; release it with `wave_resume` with `unhold: [\"1.1\"]`, or `wavego resume " + v.ID + " --unhold 1.1`"

	if got, ok := report.HeldText(v.State); !ok || got != "on hold before 1.1 (batch 2)" {
		t.Fatalf("HeldText: %q %v", got, ok)
	}
	if got := report.StatusLine(v.State); got != line {
		t.Fatalf("StatusLine: %q", got)
	}
	b := v.State.Batches[storetest.HeldBatch-1]
	if b.Status != core.BatchHeld || b.Packages[0].Status != core.PkgHeld {
		t.Fatalf("batch 2: %+v", b)
	}

	md := v.Markdown(at)
	for _, want := range []string{"- Status: **" + line + "**\n", "| 2 | 1.1 | - | held |", "| 2 | integration | - | not started |",
		"- " + release + "\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	if left := v.LeftToDo(); len(left) != 2 || left[0] != "not done yet: 1.2" || left[1] != release {
		t.Errorf("left to do: %q", left)
	}
	golden(t, "report-held", md)

	var st bytes.Buffer
	if err := v.WriteStatus(&st, at); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.String(), "status "+line+"  ") {
		t.Errorf("status:\n%s", st.String())
	}
	golden(t, "status-held", st.String())

	sum := report.Summary(v, at)
	if !strings.Contains(sum, line) {
		t.Errorf("summary:\n%s", sum)
	}
	for name, text := range map[string]string{"report": md, "status": st.String(), "summary": sum} {
		// The headings "Failed at" and "Failed integrations: 0" name no failure.
		text = strings.NewReplacer("Failed at", "", "Failed integrations: 0", "").Replace(text)
		if strings.Contains(strings.ToLower(text), "failed") {
			t.Errorf("the %s of a held run reads failed:\n%s", name, text)
		}
	}
}

// TestNotHeldRunsReadAsBefore: a stopped run with no held batch keeps its reason in the status line.
func TestNotHeldRunsReadAsBefore(t *testing.T) {
	s := core.RunState{Status: core.RunStopped, Reason: "stopped by hand",
		Batches: []core.BatchState{{N: 1, Status: core.BatchDone, Packages: []core.PkgState{{ID: "1.1", Status: core.PkgDone}}}}}
	if _, ok := report.HeldText(s); ok {
		t.Fatal("a run with no held batch is held")
	}
	if got := report.StatusLine(s); got != "stopped (stopped by hand)" {
		t.Fatalf("StatusLine: %q", got)
	}
}

// TestWriteWaiting: the waiting runs under their heading, each with what it waits for and its branch.
func TestWriteWaiting(t *testing.T) {
	v := &report.View{ID: "w1-20261209-100000", Started: storetest.Start,
		State: core.RunState{Status: core.RunWaiting, Project: "beta", Plan: "docs/w1", After: "b2-20261202-100000", AfterBranch: "feat/w1"}}
	var b bytes.Buffer
	if err := report.WriteWaiting(&b, []*report.View{v}); err != nil {
		t.Fatal(err)
	}
	want := "waiting runs (1; each starts when the run it waits for has finished):\n" +
		"RUN                 PROJECT  PLAN     WAITS FOR           THEN BRANCH  SINCE\n" +
		"w1-20261209-100000  beta     docs/w1  b2-20261202-100000  feat/w1      2026-11-23 09:00:00Z\n"
	if b.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", b.String(), want)
	}
}
