package store_test

import (
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestTimelineContainers: a wait goes from the first request, over the turns the check gave up, to the containers
// being up; they are up, in use or idle, until they are stopped. Both end with the package.
func TestTimelineContainers(t *testing.T) {
	t.Parallel()
	st, clk, _ := openHand(t)
	h := newHand(t, st, clk, "example-app", "ct", handT0)
	ids := []core.PackageID{"1.1", "1.2", "1.3"}
	stack := func(m float64, pkg core.PackageID, d core.ContainersData) { h.at(m, core.EvContainers, 1, pkg, d) }
	db := []string{"db", "cache"}
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "ct", Max: 3, Batches: [][]core.PackageID{ids}})
	h.at(0, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: ids})
	for _, id := range ids {
		h.at(0, core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", Model: "m"})
	}
	stack(2, "1.1", core.ContainersData{State: core.ContainersWaiting, Services: db, Place: 2})
	stack(4, "1.2", core.ContainersData{State: core.ContainersUp, WaitedMS: 60000}) // its waiting event was lost
	stack(6, "1.1", core.ContainersData{State: core.ContainersWaiting, Services: db, Place: 1})
	stack(8, "1.1", core.ContainersData{State: core.ContainersUp, Services: db, WaitedMS: 360000})
	stack(9, "1.1", core.ContainersData{State: core.ContainersIdle, Services: db})
	stack(10, "1.1", core.ContainersData{State: core.ContainersUp, Services: db})
	stack(12, "1.1", core.ContainersData{State: core.ContainersStopped, Why: core.ContainersWhyWanted})
	stack(13, "1.3", core.ContainersData{State: core.ContainersWaiting, Services: db[:1]})
	stack(14, "1.1", core.ContainersData{State: core.ContainersWaiting, Services: db})
	stack(15, "1.1", core.ContainersData{State: core.ContainersFailed, Services: db, Why: "db is unhealthy"})
	h.at(16, core.EvSessionExited, 1, "1.3", core.SessionExitedData{DurationMS: 960000, Pressure: true})
	h.at(20, core.EvPkgFinalized, 1, "1.2", core.PkgFinalizedData{Verdict: core.VerdictDone})
	stack(21, "1.2", core.ContainersData{State: core.ContainersStopped, Why: core.ContainersWhyEnded})
	clk.Set(h.min(30))

	tl, err := st.Query().Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	want := map[core.PackageID][]core.Span{
		"1.1": {
			span(store.SpanContainersWait, h, 2, 8, "db, cache", true),
			span(store.SpanContainersUp, h, 8, 12, "db, cache", true),
			span(store.SpanContainersWait, h, 14, 15, "db, cache", true)},
		"1.2": {
			span(store.SpanContainersWait, h, 3, 4, "", true),
			span(store.SpanContainersUp, h, 4, 20, "", true)},
		"1.3": {span(store.SpanContainersWait, h, 13, 16, "db", true)},
	}
	for _, r := range tl.Rows {
		if got := stackSpans(r); !reflect.DeepEqual(got, want[r.Pkg]) {
			t.Errorf("%s: %+v\nwant %+v", r.Pkg, got, want[r.Pkg])
		}
	}
	if len(tl.Rows) != 3 || tl.MaxAtOnce != 3 {
		t.Errorf("%d rows, %d at once", len(tl.Rows), tl.MaxAtOnce)
	}
}

// TestTimelineContainersResumed: the containers of a run that was stopped are up until its last event, those of the
// resumed one up to now.
func TestTimelineContainersResumed(t *testing.T) {
	t.Parallel()
	st, clk, _ := openHand(t)
	h := newHand(t, st, clk, "example-app", "ct", handT0)
	ids := []core.PackageID{"1.1"}
	start := func(m float64) {
		h.at(m, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "ct", Max: 1, Batches: [][]core.PackageID{ids}})
		h.at(m, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: ids})
		h.at(m, core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", Model: "m"})
		h.at(m+1, core.EvContainers, 1, "1.1", core.ContainersData{State: core.ContainersUp, Services: []string{"db"}})
	}
	start(0)
	h.at(5, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped})
	start(100)
	clk.Set(h.min(110))
	tl, err := st.Query().Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Span{span(store.SpanContainersUp, h, 1, 5, "db", true), span(store.SpanContainersUp, h, 101, 110, "db", true)}
	if len(tl.Rows) != 1 || !reflect.DeepEqual(stackSpans(tl.Rows[0]), want) {
		t.Errorf("%+v\nwant %+v", tl.Rows, want)
	}
}

func stackSpans(r core.TimelineRow) []core.Span {
	var out []core.Span
	for _, s := range r.Spans {
		if s.State == store.SpanContainersWait || s.State == store.SpanContainersUp {
			out = append(out, s)
		}
	}
	return out
}
