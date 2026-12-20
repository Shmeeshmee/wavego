package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// land.retargeted is covered here rather than by the full run of fold_test.go.
func init() { v12Events[EvLandRetargeted] = true }

// TestLandRetargetedIsKnownAndIgnored: land.retargeted is in EventTypes, carries {pr, from, to} and changes
// nothing in the folded state.
func TestLandRetargetedIsKnownAndIgnored(t *testing.T) {
	known := false
	for _, typ := range EventTypes {
		known = known || typ == EvLandRetargeted
	}
	if !known || EvLandRetargeted != "land.retargeted" {
		t.Fatal("land.retargeted is not in EventTypes")
	}
	base := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1"}, BaseHead: "a"}),
	}
	re := ev(2, EvLandRetargeted, 1, "pr-4", LandRetargetedData{PR: 4, From: "feat/demo", To: "main"})
	if with, without := Fold(append(append([]Event{}, base...), re)), Fold(base); !reflect.DeepEqual(with, without) {
		t.Fatalf("land.retargeted changed the state:\n%+v\n%+v", with, without)
	}
	if b, _ := json.Marshal(LandRetargetedData{PR: 4, From: "feat/demo", To: "main"}); string(b) != `{"pr":4,"from":"feat/demo","to":"main"}` {
		t.Fatal(string(b))
	}
}

// TestCheckFinishedWaitMS: a check.finished line reads with and without wait_ms, and a zero wait is left out.
func TestCheckFinishedWaitMS(t *testing.T) {
	var old, waited CheckFinishedData
	if err := json.Unmarshal([]byte(`{"name":"go test","ok":true,"exit":0,"duration_ms":1200,"log":"1-go-test.log"}`), &old); err != nil ||
		old.WaitMS != 0 || old.DurationMS != 1200 || !old.OK {
		t.Fatalf("without wait_ms: %v %+v", err, old)
	}
	if err := json.Unmarshal([]byte(`{"name":"go test","ok":false,"exit":1,"duration_ms":900,"log":"2-go-test.log","wait_ms":4500}`), &waited); err != nil ||
		waited.WaitMS != 4500 || waited.Exit != 1 {
		t.Fatalf("with wait_ms: %v %+v", err, waited)
	}
	if b, _ := json.Marshal(old); strings.Contains(string(b), "wait_ms") {
		t.Fatalf("a zero wait is written: %s", b)
	}
	if b, _ := json.Marshal(waited); !strings.Contains(string(b), `"wait_ms":4500`) {
		t.Fatalf("the wait is not written: %s", b)
	}
	if (CheckRow{Wait: 4500 * time.Millisecond}).Wait != 4500*time.Millisecond {
		t.Fatal("CheckRow has no Wait")
	}
}
