package mcp

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// v2.33 SPEC G5: wave_status says for each package of a graph run what it waits on, how many it holds up and
// whether it is merged, and names the joins.
func TestStatusOfGraphRun(t *testing.T) {
	home := t.TempDir()
	id := storetest.SeedJoins(t, home, false)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(storetest.Start), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.State()
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(statusOut(s, nil, storetest.Start))
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		ID      string   `json:"id"`
		WaitsOn []string `json:"waits_on"`
		HoldsUp int      `json:"holds_up"`
		Merged  bool     `json:"merged"`
	}
	var got struct {
		Cost    float64 `json:"cost_usd"`
		Batches []struct {
			Packages []row
			Joins    []joinOut
		}
	}
	if err := json.Unmarshal(b, &got); err != nil || len(got.Batches) != 1 {
		t.Fatalf("%v: %s", err, b)
	}
	want := []row{{ID: "1.1", Merged: true}, {ID: "1.2", Merged: true}, {ID: "1.3", HoldsUp: 1}, {ID: "2.1", HoldsUp: 2},
		{ID: "2.2", WaitsOn: []string{"2.1"}, HoldsUp: 1}, {ID: "3.1", WaitsOn: []string{"1.3", "2.2"}}}
	if !reflect.DeepEqual(got.Batches[0].Packages, want) {
		t.Errorf("packages %+v", got.Batches[0].Packages)
	}
	joins := []joinOut{{Name: "join 1", Status: "done", Why: "conflict"},
		{Name: "join 2", Status: "failed", Why: "check", Reason: "the merge check still fails"}}
	if !reflect.DeepEqual(got.Batches[0].Joins, joins) || got.Cost != storetest.JoinsCostStopped {
		t.Errorf("joins %+v, cost %v", got.Batches[0].Joins, got.Cost)
	}
}
