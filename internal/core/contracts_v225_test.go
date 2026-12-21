package core

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

// The v2.25 land events are covered here rather than by the full run of fold_test.go.
func init() {
	for _, typ := range []string{EvLandStale, EvLandFlaky, EvLandBaseRed, EvLandBaseGreen} {
		v12Events[typ] = true
	}
}

// TestV225LandEvents: land.stale, land.flaky, land.base_red and land.base_green are listed once each, their
// data have the names of the plan, and Fold ignores them.
func TestV225LandEvents(t *testing.T) {
	for _, typ := range []string{EvLandStale, EvLandFlaky, EvLandBaseRed, EvLandBaseGreen} {
		if n := len(slices.DeleteFunc(slices.Clone(EventTypes), func(e string) bool { return e != typ })); n != 1 {
			t.Errorf("%s listed %d times in EventTypes", typ, n)
		}
	}
	for v, want := range map[any]string{
		LandStaleData{Number: 8, BaseHead: "abc"}: `{"number":8,"base_head":"abc"}`,
		&LandFlakyData{Number: 8, Checks: []string{"test"}, FirstFailures: []string{"--- FAIL: TestA (0.00s)"}}: `{"number":8,"checks":["test"],"first_failures":["--- FAIL: TestA (0.00s)"]}`,
		&LandBaseRedData{Number: 8, Checks: []string{"test"}, SHA: "abc"}:                                       `{"number":8,"checks":["test"],"sha":"abc"}`,
		LandBaseGreenData{Number: 8, SHA: "abc"}:                                                                `{"number":8,"sha":"abc"}`,
	} {
		b, err := json.Marshal(v)
		if err != nil || string(b) != want {
			t.Errorf("%T: %s %v, want %s", v, b, err, want)
		}
	}
	base := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1"}, BaseHead: "a"}),
	}
	extra := []Event{
		ev(2, EvLandStale, 0, "", LandStaleData{Number: 8, BaseHead: "abc"}),
		ev(3, EvLandFlaky, 0, "", LandFlakyData{Number: 8, Checks: []string{"test"}}),
		ev(4, EvLandBaseRed, 0, "", LandBaseRedData{Number: 8, Checks: []string{"test"}, SHA: "abc"}),
		ev(5, EvLandBaseGreen, 0, "", LandBaseGreenData{Number: 8, SHA: "abc"}),
	}
	if with, without := Fold(append(append([]Event{}, base...), extra...)), Fold(base); !reflect.DeepEqual(with, without) {
		t.Fatalf("the v2.25 land events changed the state:\n%+v\n%+v", with, without)
	}
}
