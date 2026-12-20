package core

import (
	"context"
	"encoding/json"
	"testing"
)

// The triage events are covered here rather than in the full run of fold_test.go.
func init() { v12Events[EvTriageStarted], v12Events[EvTriageFinished] = true, true }

// TestV20EventTypes: both triage events are listed once.
func TestV20EventTypes(t *testing.T) {
	for _, typ := range []string{EvTriageStarted, EvTriageFinished} {
		n := 0
		for _, e := range EventTypes {
			if e == typ {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s listed %d times in EventTypes", typ, n)
		}
	}
	if b, _ := json.Marshal(TriageFinishedData{Kind: "flaky test", Next: "resume", Confidence: "high", Finished: true, CostUSD: 0.5}); string(b) !=
		`{"kind":"flaky test","next":"resume","confidence":"high","finished":true,"cost_usd":0.5}` {
		t.Fatalf("triage.finished data %s", b)
	}
	if b, _ := json.Marshal(TriageStartedData{Session: "s1"}); string(b) != `{"session":"s1"}` {
		t.Fatalf("triage.started data %s", b)
	}
}

// TestFoldTriage folds triage.started and triage.finished into RunState.Triage; a new start clears it.
func TestFoldTriage(t *testing.T) {
	base := []Event{started(), ev(1, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped, Reason: "batch 1 not integrated"})}
	if s := Fold(base); s.Triage != nil {
		t.Fatalf("no triage yet: %+v", s.Triage)
	}
	withStart := append(append([]Event{}, base...), ev(2, EvTriageStarted, 0, "", TriageStartedData{Session: "s1"}))
	s := Fold(withStart)
	if s.Triage == nil || s.Triage.Session != "s1" || s.Triage.Done || s.Status != RunStopped {
		t.Fatalf("started: %+v, %s", s.Triage, s.Status)
	}
	done := append(withStart, ev(3, EvTriageFinished, 0, "", TriageFinishedData{Kind: "code error", Next: "fix the test",
		Confidence: "medium", Finished: true, CostUSD: 0.25}))
	s = Fold(done)
	want := TriageState{Session: "s1", Done: true, Finished: true, Kind: "code error", Next: "fix the test", Confidence: "medium", CostUSD: 0.25}
	if s.Triage == nil || *s.Triage != want || s.Status != RunStopped || s.Reason != "batch 1 not integrated" {
		t.Fatalf("finished: %+v, %s %s", s.Triage, s.Status, s.Reason)
	}
	failed := Fold(append(withStart, ev(3, EvTriageFinished, 0, "", TriageFinishedData{})))
	if failed.Triage == nil || !failed.Triage.Done || failed.Triage.Finished {
		t.Fatalf("not finished: %+v", failed.Triage)
	}
	resumed := Fold(append(done, started()))
	if resumed.Triage != nil || resumed.Status != RunRunning {
		t.Fatalf("a resumed run keeps the old triage: %+v", resumed.Triage)
	}
}

// TestFoldStopBy records who drained or stopped the run; a new start clears it.
func TestFoldStopBy(t *testing.T) {
	for _, by := range []string{"signal", "stop", "budget"} {
		for _, typ := range []string{EvRunDraining, EvRunStopping} {
			s := Fold([]Event{started(), ev(1, typ, 0, "", ByData{By: by})})
			if s.StopBy != by || s.Status != RunDraining {
				t.Errorf("%s by %s: %q %s", typ, by, s.StopBy, s.Status)
			}
		}
	}
	s := Fold([]Event{started(), ev(1, EvRunDraining, 0, "", ByData{By: "budget"}), ev(2, EvRunStopping, 0, "", ByData{By: "stop"})})
	if s.StopBy != "stop" {
		t.Errorf("last by: %q", s.StopBy)
	}
	if s = Fold([]Event{started(), ev(1, EvRunDraining, 0, "", ByData{By: "stop"}), started()}); s.StopBy != "" {
		t.Errorf("after a new start: %q", s.StopBy)
	}
	if s = Fold([]Event{started(), ev(1, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped})}); s.StopBy != "" {
		t.Errorf("nobody stopped it: %q", s.StopBy)
	}
}

// fakeLeaser shows the shape of core.Leaser and core.SessionLease.
type fakeLeaser struct{}

type fakeHeld struct{ ch chan struct{} }

func (fakeLeaser) Acquire(ctx context.Context, run, pkg, kind, class string) (SessionLease, error) {
	return &fakeHeld{ch: make(chan struct{})}, ctx.Err()
}
func (h *fakeHeld) Release(int64)            {}
func (h *fakeHeld) Stopped() <-chan struct{} { return h.ch }

func TestLeaserShape(t *testing.T) {
	var l Leaser = fakeLeaser{}
	h, err := l.Acquire(context.Background(), "r1", "pr-4", KindLand, ClassStack)
	if err != nil || h.Stopped() == nil {
		t.Fatal(err)
	}
	h.Release(1 << 30)
	if (View{Name: "mine", Query: "project:example-app", Range: "7d", Bucket: "day"}).Name != "mine" || MaxViews != 50 {
		t.Fatal("view")
	}
}
