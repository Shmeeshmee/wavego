package store_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The shared services are one row after the packages: up from their start to their stop, to the last event of a
// supervisor that was killed, and to now.
func TestTimelineShared(t *testing.T) {
	t.Parallel()
	st, clk, _ := openHand(t)
	h := newHand(t, st, clk, "example-app", "sv", handT0)
	ids := []core.PackageID{"1.1"}
	start := func(m float64) {
		h.at(m, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "sv", Max: 1, Batches: [][]core.PackageID{ids}})
		h.at(m, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: ids})
		h.at(m, core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", Model: "m"})
	}
	shared := func(m float64, pkg core.PackageID, d core.SharedData) { h.at(m, core.EvShared, 0, pkg, d) }
	db := []string{"cache", "db"}
	start(0)
	shared(1, "", core.SharedData{State: core.SharedFailed, Why: "no room"})
	tl, err := st.Query().Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(tl.Rows) != 1 {
		t.Errorf("a row for services that never came up: %+v", tl.Rows)
	}
	shared(2, "1.1", core.SharedData{State: core.SharedUp, Services: db}) // emitted by the package's check
	shared(3, "1.1", core.SharedData{State: core.SharedCreated, Package: "1.1"})
	shared(4, "", core.SharedData{State: core.SharedUp})
	shared(5, "", core.SharedData{State: core.SharedFailed, Package: "1.2", Why: "exit 1"}) // the services still run
	shared(8, "", core.SharedData{State: core.SharedStopped})
	shared(10, "", core.SharedData{State: core.SharedUp})
	h.at(12, core.EvWarning, 0, "", core.WarningData{Text: "the last event of a killed supervisor"})
	start(100)
	shared(101, "", core.SharedData{State: core.SharedUp})
	shared(102, "", core.SharedData{State: core.SharedCreated, Package: "1.1"})
	clk.Set(h.min(110))
	if tl, err = st.Query().Timeline(h.r.ID()); err != nil {
		t.Fatal(err)
	}
	spans := []core.Span{span(store.SpanContainersUp, h, 2, 8, "cache, db", true), span(store.SpanContainersUp, h, 10, 12, "cache, db", true),
		span(store.SpanContainersUp, h, 101, 110, "cache, db", true)}
	want := core.TimelineRow{Kind: store.RowShared, Label: "shared services", Spans: spans}
	if len(tl.Rows) != 2 || !reflect.DeepEqual(tl.Rows[1], want) {
		t.Errorf("rows %+v\nwant the last %+v", tl.Rows, want)
	}
	if tl.MaxAtOnce != 1 {
		t.Errorf("the shared services count as a session: %d", tl.MaxAtOnce)
	}
	evs, err := h.r.Events()
	if err != nil {
		t.Fatal(err)
	}
	use := store.SharedUseOf(evs, h.min(110))
	if !reflect.DeepEqual(use, store.SharedUse{Services: db, Up: 17 * time.Minute, Databases: 2, Packages: 1, Spans: spans,
		Failures: []store.SharedFailure{{Why: "no room"}, {Package: "1.2", Why: "exit 1"}}}) {
		t.Errorf("use %+v", use)
	}
	if store.SharedUseOf(evs[:1], h.min(1)).Any() {
		t.Error("a run without shared services has some")
	}
}
