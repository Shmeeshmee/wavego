package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestFoldCarriedInOrder(t *testing.T) {
	events := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2", "1.3"}, BaseHead: "a"}),
		ev(2, EvBatchFinished, 1, "", BatchFinishedData{OK: true, Wiring: []string{"1.1: wiring: call A from B", "1.3: wiring: add the route"}}),
		ev(3, EvBatchStarted, 2, "", BatchStartedData{Packages: []PackageID{"2.1"}, BaseHead: "b"}),
		ev(4, EvBatchFinished, 2, "", BatchFinishedData{OK: true, Wiring: []string{"2.1: wiring: register the tool"}}),
	}
	s := Fold(events)
	want := []string{"1.1: wiring: call A from B", "1.3: wiring: add the route", "2.1: wiring: register the tool"}
	if !reflect.DeepEqual(s.Carried, want) {
		t.Fatalf("carried %q", s.Carried)
	}
	if s.Batches[0].Status != BatchDone || s.Batches[1].Status != BatchDone {
		t.Fatalf("batches %+v", s.Batches)
	}
}

// TestBatchFinishedOlderLine reads a batch.finished line written before v1.9: no wiring, the batch as before.
func TestBatchFinishedOlderLine(t *testing.T) {
	for _, line := range []string{`{"ok":true}`, `{"ok":false}`} {
		var old Event
		if err := json.Unmarshal([]byte(`{"seq":3,"type":"batch.finished","batch":1,"data":`+line+`}`), &old); err != nil {
			t.Fatal(err)
		}
		withNew := ev(2, EvBatchFinished, 1, "", BatchFinishedData{OK: line == `{"ok":true}`})
		events := []Event{started(), ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1"}, BaseHead: "a"})}
		a, b := Fold(append(events, old)), Fold(append(events[:2:2], withNew))
		if a.Carried != nil || a.Batches[0].Status != b.Batches[0].Status {
			t.Fatalf("%s: carried %q, status %s, want %s", line, a.Carried, a.Batches[0].Status, b.Batches[0].Status)
		}
	}
	// A batch.finished without wiring writes no wiring key, so older readers see the line they know.
	data, err := json.Marshal(BatchFinishedData{OK: true})
	if err != nil || string(data) != `{"ok":true}` {
		t.Fatalf("%s, %v", data, err)
	}
}

func TestRunMetaSourceKind(t *testing.T) {
	var old RunMeta
	if err := json.Unmarshal([]byte(`{"Repo":"/home/user/example-app","PlanDir":"docs/v1","Prefix":"ex"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.SourceKind() != PlanRepo || old.PlanName != "" {
		t.Fatalf("older run: %+v", old)
	}
	if k := (RunMeta{PlanKind: PlanStore, PlanName: "v2"}).SourceKind(); k != PlanStore {
		t.Fatal(k)
	}
}
