package core

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
)

func init() { v12Events[EvPkgUnheld] = true }

// TestV23EventTypes: pkg.unheld is listed once.
func TestV23EventTypes(t *testing.T) {
	n := 0
	for _, e := range EventTypes {
		if e == EvPkgUnheld {
			n++
		}
	}
	if n != 1 || EvPkgUnheld != "pkg.unheld" || PkgHeld != "held" || BatchHeld != "held" {
		t.Fatalf("pkg.unheld listed %d times; %s %s %s", n, EvPkgUnheld, PkgHeld, BatchHeld)
	}
	b, _ := json.Marshal(PkgUnheldData{Pkg: "1.1", By: UnheldByChat})
	if string(b) != `{"pkg":"1.1","by":"chat"}` {
		t.Fatal(string(b))
	}
}

// heldRun is a run whose batch 2 a hold on 1.1 stopped before anything of it ran, as the scheduler writes it.
func heldRun() []Event {
	return []Event{
		ev(0, EvRunStarted, 0, "", RunStartedData{ID: "wgo-20261209-100000", Repo: "/r/wavego", Prefix: "wgo",
			Batches: [][]PackageID{{"0.1"}, {"1.1", "1.2"}}}),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"0.1"}}),
		ev(2, EvPkgFinalized, 1, "0.1", PkgFinalizedData{Verdict: VerdictDone, Commit: "c1"}),
		ev(3, EvBatchFinished, 1, "", BatchFinishedData{OK: true}),
		ev(4, EvBatchStarted, 2, "", BatchStartedData{Packages: []PackageID{"1.2"}, Held: []PackageID{"1.1"}}),
		ev(5, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped, Reason: "on hold: 1.1 of batch 2"}),
	}
}

// TestFoldHeldThenUnheld: the hold (batch.started's held list, the existing "pkg.held") makes the package
// held and, once the run stops there, the batch held; pkg.unheld releases both and marks the package unheld,
// and the batch's next start runs it.
func TestFoldHeldThenUnheld(t *testing.T) {
	evs := heldRun()
	s := Fold(evs)
	p, b := s.Pkg("1.1"), s.Batch(2)
	if p == nil || b == nil {
		t.Fatalf("%+v", s.Batches)
	}
	if p.Status != PkgHeld || !p.Held || p.Unheld || b.Status != BatchHeld || s.Batch(1).Status != BatchDone ||
		s.Pkg("1.2").Status != PkgPending || s.Pkg("1.2").Held || s.Status != RunStopped {
		t.Fatalf("held: run %s, batch %s, pkg %+v", s.Status, b.Status, *p)
	}

	evs = append(evs, ev(6, EvPkgUnheld, 0, "", PkgUnheldData{Pkg: "1.1", By: UnheldByCLI}))
	s = Fold(evs)
	p, b = s.Pkg("1.1"), s.Batch(2)
	if p.Status != PkgPending || p.Held || !p.Unheld || b.Status != BatchPending {
		t.Fatalf("unheld: batch %s, pkg %+v", b.Status, *p)
	}

	evs = append(evs, ev(7, EvBatchStarted, 2, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2"}}),
		ev(8, EvPkgQueued, 2, "1.1", PkgQueuedData{}))
	s = Fold(evs)
	if p := s.Pkg("1.1"); p.Status != PkgQueued || !p.Unheld || s.Batch(2).Status != BatchRunning {
		t.Fatalf("restarted: batch %s, pkg %+v", s.Batch(2).Status, *p)
	}
}

// TestFoldUnheldOneOfTwo: releasing one of two holds of a batch leaves the batch held.
func TestFoldUnheldOneOfTwo(t *testing.T) {
	evs := []Event{
		ev(0, EvRunStarted, 0, "", RunStartedData{ID: "x", Batches: [][]PackageID{{"1.1", "1.2"}}}),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Held: []PackageID{"1.1", "1.2"}}),
		ev(2, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped}),
		ev(3, EvPkgUnheld, 0, "", PkgUnheldData{Pkg: "1.2", By: UnheldByChat}),
	}
	s := Fold(evs)
	if s.Batch(1).Status != BatchHeld || !s.Pkg("1.1").Held || s.Pkg("1.2").Held || s.Pkg("1.2").Status != PkgPending {
		t.Fatalf("%+v", s.Batches)
	}
	// An unknown package in pkg.unheld changes nothing.
	if !foldEqual(Fold(evs[:3]), Fold(append(append([]Event{}, evs[:3]...),
		ev(4, EvPkgUnheld, 0, "", PkgUnheldData{Pkg: "9.9", By: UnheldByChat})))) {
		t.Fatal("an unknown package changed the state")
	}
}

// TestFoldStoppedWithWorkIsNotHeld: a batch whose other packages ran is not held when the run stops.
func TestFoldStoppedWithWorkIsNotHeld(t *testing.T) {
	s := Fold([]Event{
		ev(0, EvRunStarted, 0, "", RunStartedData{ID: "x", Batches: [][]PackageID{{"1.1", "1.2"}}}),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.2"}, Held: []PackageID{"1.1"}}),
		ev(2, EvPkgFinalized, 1, "1.2", PkgFinalizedData{Verdict: VerdictDone}),
		ev(3, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped}),
	})
	if s.Batch(1).Status != BatchRunning || s.Pkg("1.1").Status != PkgHeld {
		t.Fatalf("%+v", s.Batches)
	}
}

// oldHeldLog is a held run's events.jsonl as v2.2 wrote it: no pkg.unheld, no field of v2.3.
const oldHeldLog = `{"seq":1,"ts":"2026-12-08T10:00:00.000Z","type":"run.started","data":{"id":"wgo-20261208-100000","project":"wavego","repo":"/r/wavego","plan":"docs/v1","prefix":"wgo","feature":"feat/wgo","pr":"batch","max":3,"pid":0,"argv":["wavego","run"],"batches":[["1.1"],["2.1","2.2"]]}}
{"seq":2,"ts":"2026-12-08T10:00:01.000Z","type":"batch.started","batch":1,"data":{"packages":["1.1"],"base_head":"a"}}
{"seq":3,"ts":"2026-12-08T10:00:02.000Z","type":"pkg.finalized","batch":1,"pkg":"1.1","data":{"verdict":"done","commit":"c1"}}
{"seq":4,"ts":"2026-12-08T10:00:03.000Z","type":"batch.finished","batch":1,"data":{"ok":true}}
{"seq":5,"ts":"2026-12-08T10:00:04.000Z","type":"batch.started","batch":2,"data":{"packages":["2.2"],"base_head":"b","held":["2.1"]}}
{"seq":6,"ts":"2026-12-08T10:00:05.000Z","type":"run.finished","data":{"status":"stopped","reason":"on hold: 2.1 of batch 2"}}
`

// TestFoldOldEventsFile: an events file of v2.2 reads as before; the hold it records is folded as held.
func TestFoldOldEventsFile(t *testing.T) {
	var evs []Event
	sc := bufio.NewScanner(strings.NewReader(oldHeldLog))
	for sc.Scan() {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("%v: %s", err, sc.Text())
		}
		evs = append(evs, e)
	}
	if len(evs) != 6 {
		t.Fatalf("%d events", len(evs))
	}
	s := Fold(evs)
	if s.ID != "wgo-20261208-100000" || s.Repo != "/r/wavego" || s.Status != RunStopped || s.Reason != "on hold: 2.1 of batch 2" {
		t.Fatalf("%+v", s)
	}
	if s.Batch(1).Status != BatchDone || s.Pkg("1.1").Status != PkgDone || s.Pkg("1.1").Commit != "c1" ||
		s.Pkg("1.1").Held || s.Pkg("1.1").Unheld {
		t.Fatalf("batch 1 %+v", s.Batch(1))
	}
	p := s.Pkg("2.1")
	if p.Status != PkgHeld || !p.Held || p.Unheld || s.Batch(2).Status != BatchHeld || s.Pkg("2.2").Status != PkgPending {
		t.Fatalf("batch 2 %+v", s.Batch(2))
	}
}

func foldEqual(a, b RunState) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
