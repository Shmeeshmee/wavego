package core

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

func init() { v12Events[EvPkgWrapUp] = true }

// TestV220Contracts: pkg.wrapup is listed once and changes nothing in the folded state; its data and the turn
// budget of pkg.queued have the names of the plan, and a pkg.queued written before v2.20 still reads.
func TestV220Contracts(t *testing.T) {
	if n := len(slices.DeleteFunc(slices.Clone(EventTypes), func(e string) bool { return e != EvPkgWrapUp })); n != 1 || EvPkgWrapUp != "pkg.wrapup" {
		t.Fatalf("%s listed %d times in EventTypes", EvPkgWrapUp, n)
	}
	for _, c := range []struct {
		v    any
		want string
	}{
		{PkgWrapUpData{Turns: 61, Budget: 40}, `{"turns":61,"budget":40}`},
		{PkgQueuedData{Lease: "l", Estimate: 1, TurnBudget: 40, TurnBudgetSource: "estimate"}, `{"lease":"l","estimate":1,"turn_budget":40,"turn_budget_source":"estimate"}`},
		{PkgQueuedData{Lease: "l", Estimate: 1}, `{"lease":"l","estimate":1}`},
	} {
		b, err := json.Marshal(c.v)
		if err != nil || string(b) != c.want {
			t.Errorf("%T: %s %v, want %s", c.v, b, err, c.want)
		}
	}
	var q PkgQueuedData
	if err := json.Unmarshal([]byte(`{"lease":"l","estimate":5,"brief_bytes":10}`), &q); err != nil || q.TurnBudget != 0 || q.TurnBudgetSource != "" || q.BriefBytes != 10 {
		t.Fatalf("old pkg.queued: %v %+v", err, q)
	}

	base := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1"}, BaseHead: "a"}),
	}
	extra := []Event{ev(2, EvPkgWrapUp, 1, "1.1", PkgWrapUpData{Turns: 61, Budget: 40})}
	if with, without := Fold(append(append([]Event{}, base...), extra...)), Fold(base); !reflect.DeepEqual(with, without) {
		t.Fatalf("pkg.wrapup changed the state:\n%+v\n%+v", with, without)
	}
}
