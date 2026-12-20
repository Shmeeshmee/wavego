package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// unheldEvents returns the data of the run's pkg.unheld events.
func (w *world) unheldEvents() []core.PkgUnheldData {
	var out []core.PkgUnheldData
	for _, e := range w.events() {
		if e.Type == core.EvPkgUnheld {
			var d core.PkgUnheldData
			_ = e.Decode(&d)
			out = append(out, d)
		}
	}
	return out
}

// heldRun runs the plan until its hold stops it, and returns the run's id.
func heldRun(t *testing.T, w *world, o Options) string {
	t.Helper()
	if err := w.wait(w.start(o)); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if d := w.finished(t); !strings.HasPrefix(d.Reason, "on hold: ") {
		t.Fatalf("reason %q", d.Reason)
	}
	return w.store.only(t).ID()
}

// TestUnholdResume (v2.3 SPEC §3): a run stopped by a hold on 1.1 stops there again on a plain resume, runs 1.1
// on a resume with unhold 1.1, and after a later stop a plain resume does not hold 1.1 again. The plan's files
// never change, and a hold stop gets no triage.
func TestUnholdResume(t *testing.T) {
	w := newWorld(t, "0.1", "1.1! 1.2")
	calls := recordTriage(t, w)
	before := files(t, filepath.Join(w.root, planDir))
	id := heldRun(t, w, w.opts())
	if !strings.Contains(w.finished(t).Reason, "wavego resume "+id+" --unhold 1.1") {
		t.Errorf("the reason does not give the release: %q", w.finished(t).Reason)
	}

	// Without the release: the same stop at the same place.
	err := Resume(context.Background(), w.deps(), id, Options{})
	if !errors.Is(err, core.ErrStopped) || !strings.Contains(w.finished(t).Reason, "on hold: 1.1 of batch 2") {
		t.Fatalf("plain resume: %v %q", err, w.finished(t).Reason)
	}
	if got := w.launc.startedOrder(); got != "0.1 batch-1" {
		t.Fatalf("sessions after the plain resume %q", got)
	}

	// With the release; 1.1 runs and fails, so the run stops for another reason.
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1, Error: "boom"} }
	err = Resume(context.Background(), w.deps(), id, Options{UnholdPkgs: []string{"1.1"}})
	if !errors.Is(err, core.ErrStopped) || strings.Contains(w.finished(t).Reason, "on hold") {
		t.Fatalf("unhold resume: %v %q", err, w.finished(t).Reason)
	}
	if got := w.launc.startedOrder(); !strings.Contains(got, "1.1") || !strings.Contains(got, "1.2") {
		t.Fatalf("sessions after unhold %q", got)
	}
	if got := w.unheldEvents(); !reflect.DeepEqual(got, []core.PkgUnheldData{{Pkg: "1.1", By: core.UnheldByCLI}}) {
		t.Fatalf("pkg.unheld %+v", got)
	}
	if !strings.Contains(w.out.String(), "released the hold of 1.1") {
		t.Errorf("output:\n%s", w.out.String())
	}

	// A plain resume after the later stop: 1.1 is not held again, and the run goes on to the end.
	delete(w.launc.scripts, "1.1")
	if err := Resume(context.Background(), w.deps(), id, Options{}); err != nil {
		t.Fatalf("plain resume after the unhold: %v\n%s", err, w.out.String())
	}
	if n := strings.Count(w.launc.startedOrder(), "1.1"); n != 2 {
		t.Errorf("1.1 ran %d times: %q", n, w.launc.startedOrder())
	}
	if len(w.unheldEvents()) != 1 {
		t.Errorf("pkg.unheld written again: %+v", w.unheldEvents())
	}
	st, _ := w.store.only(t).State()
	if p := st.Pkg("1.1"); p == nil || !p.Unheld || p.Status != core.PkgDone {
		t.Errorf("1.1 %+v", p)
	}
	if after := files(t, filepath.Join(w.root, planDir)); !reflect.DeepEqual(after, before) {
		t.Errorf("the plan's files changed:\n%v\n%v", before, after)
	}
	// Triage: none for the two hold stops, one for the stop on 1.1's failure.
	if len(*calls) != 1 {
		t.Errorf("triage calls %+v", *calls)
	}
}

// TestUnholdHoldStopNoTriage: a run a hold stopped gets no triage.
func TestUnholdHoldStopNoTriage(t *testing.T) {
	w := newWorld(t, "0.1", "1.1!")
	calls := recordTriage(t, w)
	heldRun(t, w, w.opts())
	if len(*calls) != 0 || w.has(core.EvTriageStarted) {
		t.Fatalf("triage after a hold stop: %+v", *calls)
	}
}

// TestUnholdHoldStopNoFailedBatch: a hold stop emits the held batch's batch.started and no batch.finished, so
// the batch folds as held with its integration never started, and the run reads as on hold.
func TestUnholdHoldStopNoFailedBatch(t *testing.T) {
	w := newWorld(t, "0.1", "1.1!")
	heldRun(t, w, w.opts())
	for _, e := range w.events() {
		if e.Type == core.EvBatchFinished && e.Batch == 2 {
			t.Fatalf("a hold stop emitted batch.finished for the held batch: %s", e.Data)
		}
	}
	st := core.Fold(w.events())
	b := st.Batch(2)
	if b == nil || b.Status != core.BatchHeld || b.Integration != nil {
		t.Fatalf("batch 2 %+v, want held with no integration", b)
	}
	if p := st.Pkg("1.1"); p == nil || p.Status != core.PkgHeld || !p.Held {
		t.Fatalf("1.1 %+v, want held", p)
	}
}

// TestUnholdSurvivesReloadPlan: a stored plan taken again with --reload-plan, which still marks 1.1 hold, does
// not hold it again once it was released in this run.
func TestUnholdSurvivesReloadPlan(t *testing.T) {
	sw := newStoredWorld(t, "0.1", "1.1! 1.2")
	id := heldRun(t, sw.world, sw.opts())
	sw.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1} }
	if err := Resume(context.Background(), sw.deps(), id, Options{UnholdPkgs: []string{"1.1"}}); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("unhold resume: %v\n%s", err, sw.out.String())
	}
	delete(sw.launc.scripts, "1.1")
	if err := Resume(context.Background(), sw.deps(), id, Options{ReloadPlan: true}); err != nil {
		t.Fatalf("resume --reload-plan: %v\n%s", err, sw.out.String())
	}
	if !strings.Contains(sw.out.String(), "the stored plan tp-plan is taken again") {
		t.Errorf("the plan was not taken again:\n%s", sw.out.String())
	}
	if n := strings.Count(sw.launc.startedOrder(), "1.1"); n != 2 {
		t.Errorf("sessions %q", sw.launc.startedOrder())
	}
}

// TestUnholdAll: all releases both holds of a batch.
func TestUnholdAll(t *testing.T) {
	w := newWorld(t, "0.1", "1.1! 1.2!")
	id := heldRun(t, w, w.opts())
	if err := Resume(context.Background(), w.deps(), id, Options{UnholdPkgs: []string{"all"}, UnholdBy: core.UnheldByChat}); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	want := []core.PkgUnheldData{{Pkg: "1.1", By: core.UnheldByChat}, {Pkg: "1.2", By: core.UnheldByChat}}
	if got := w.unheldEvents(); !reflect.DeepEqual(got, want) {
		t.Fatalf("pkg.unheld %+v", got)
	}
	if got := w.launc.startedOrder(); !strings.Contains(got, "1.1") || !strings.Contains(got, "1.2") {
		t.Fatalf("sessions %q", got)
	}
}

// TestUnholdUnknownRefused: an id that is no package of the run is refused, named, and nothing is written.
func TestUnholdUnknownRefused(t *testing.T) {
	w := newWorld(t, "0.1", "1.1! 1.2")
	id := heldRun(t, w, w.opts())
	n := len(w.events())
	err := Resume(context.Background(), w.deps(), id, Options{UnholdPkgs: []string{"1.1", "9.9"}})
	var ue *core.UsageError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "9.9 is no package of run "+id) {
		t.Fatalf("err %v", err)
	}
	if err := StartResume(w.deps(), id, Options{UnholdPkgs: []string{"7.7"}}); err == nil || !strings.Contains(err.Error(), "7.7") {
		t.Fatalf("detached: %v", err)
	}
	if len(w.events()) != n || w.launc.startedOrder() != "0.1 batch-1" {
		t.Fatalf("the refused resume did something: %v %q", w.types(), w.launc.startedOrder())
	}
	if _, err := os.Stat(filepath.Join(w.store.only(t).Dir(), superviseFile)); !os.IsNotExist(err) {
		t.Fatalf("a refused detached resume left its request: %v", err)
	}
}

// TestUnholdDetached: the detached resume releases the hold once, in the process that runs.
func TestUnholdDetached(t *testing.T) {
	w := newWorld(t, "0.1", "1.1! 1.2")
	id := heldRun(t, w, w.opts())
	if err := StartResume(w.deps(), id, Options{UnholdPkgs: []string{"1.1"}, UnholdBy: core.UnheldByChat}); err != nil {
		t.Fatal(err)
	}
	if len(w.unheldEvents()) != 0 {
		t.Fatal("StartResume wrote pkg.unheld")
	}
	if err := Supervise(context.Background(), w.deps(), id); err != nil {
		t.Fatalf("supervise: %v\n%s", err, w.out.String())
	}
	if got := w.unheldEvents(); !reflect.DeepEqual(got, []core.PkgUnheldData{{Pkg: "1.1", By: core.UnheldByChat}}) {
		t.Fatalf("pkg.unheld %+v", got)
	}
}

// TestUnholdDryRun: a dry resume says the run stops at the hold, and not once it is released.
func TestUnholdDryRun(t *testing.T) {
	w := newWorld(t, "0.1", "1.1! 1.2")
	id := heldRun(t, w, w.opts())
	if err := Resume(context.Background(), w.deps(), id, Options{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.out.String(), "on hold: the run stops here; release it with --unhold 1.1") {
		t.Errorf("output:\n%s", w.out.String())
	}
	w.out = &syncBuf{}
	if err := Resume(context.Background(), w.deps(), id, Options{DryRun: true, UnholdPkgs: []string{"1.1"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(w.out.String(), "on hold") || len(w.unheldEvents()) != 0 {
		t.Errorf("dry run with the release:\n%s", w.out.String())
	}
}
