package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// handT0 is when the hand-made runs start.
var handT0 = time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)

// hand writes the events of one run at times given in minutes from its start.
type hand struct {
	t   *testing.T
	clk *core.FakeClock
	r   core.Run
	t0  time.Time
}

func newHand(t *testing.T, st *store.Store, clk *core.FakeClock, project, prefix string, t0 time.Time) *hand {
	t.Helper()
	clk.Set(t0)
	r, err := st.CreateRun(core.RunMeta{Project: project, Repo: "/seed/" + project, PlanDir: "docs/" + prefix, Prefix: prefix, Feature: "feat/" + prefix})
	if err != nil {
		t.Fatal(err)
	}
	return &hand{t: t, clk: clk, r: r, t0: t0}
}

// at writes an event at m minutes from the run's start.
func (h *hand) at(m float64, typ string, batch int, pkg core.PackageID, data any) {
	h.t.Helper()
	h.clk.Set(h.t0.Add(time.Duration(m * float64(time.Minute))))
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	if err := h.r.Emit(e); err != nil {
		h.t.Fatal(err)
	}
}

func (h *hand) min(m float64) time.Time { return h.t0.Add(time.Duration(m * float64(time.Minute))) }

func cost(c float64) core.Usage {
	return core.Usage{Input: 100, CacheRead: 300, CacheWrite: 100, Output: 10, CostUSD: c}
}

func openHand(t *testing.T) (*store.Store, *core.FakeClock, string) {
	t.Helper()
	home := t.TempDir()
	clk := core.NewFakeClock(handT0)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, clk, home
}

// shapedRun writes a run whose timeline is known by hand (minutes from its start):
//
//	1.1: queued 0-1, session 1 1-20 (a failed "go vet" 7-10: 1 minute's wait for a slot and 2 of check),
//	     ends on a rate limit, paused 20-30, session 2 (resumed) 30-40, done at 40.
//	1.2: queued 0-5, session 1 5-15 stopped by the pressure guard, queued again 15-18, session 2 18-28, done.
//	batch-1: integration session 41-46, done. The run ends at 47 unless open.
func shapedRun(t *testing.T, st *store.Store, clk *core.FakeClock, open bool) *hand {
	h := newHand(t, st, clk, "example-app", "sh", handT0)
	ids := []core.PackageID{"1.1", "1.2"}
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "sh", Max: 2, Batches: [][]core.PackageID{ids}})
	h.at(0, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: ids})
	h.at(0, core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Class: "bare"})
	h.at(0, core.EvPkgQueued, 1, "1.2", core.PkgQueuedData{Class: "bare"})
	h.at(1, core.EvPkgAdmitted, 1, "1.1", core.PkgAdmittedData{WaitedMS: 60000})
	h.at(1, core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", Model: "m", Effort: "medium"})
	h.at(5, core.EvPkgAdmitted, 1, "1.2", core.PkgAdmittedData{WaitedMS: 300000})
	h.at(5, core.EvSessionStarted, 1, "1.2", core.SessionStartedData{Kind: "package", Model: "m", Effort: "medium"})
	h.at(10, core.EvCheckFinished, 1, "1.1", core.CheckFinishedData{Name: "go vet", Exit: 1, DurationMS: 120000, WaitMS: 60000})
	h.at(15, core.EvSessionExited, 1, "1.2", core.SessionExitedData{DurationMS: 600000, Pressure: true, Usage: cost(0.5)})
	h.at(18, core.EvPkgAdmitted, 1, "1.2", core.PkgAdmittedData{WaitedMS: 180000})
	h.at(18, core.EvSessionStarted, 1, "1.2", core.SessionStartedData{Kind: "package", Model: "m", Effort: "medium"})
	h.at(20, core.EvSessionExited, 1, "1.1", core.SessionExitedData{DurationMS: 1140000, RateLimited: true, Usage: cost(1)})
	h.at(20, core.EvQueuePaused, 0, "", core.QueuePausedData{Until: h.min(30).Format(time.RFC3339), Reason: "rate limit"})
	h.at(28, core.EvSessionExited, 1, "1.2", core.SessionExitedData{DurationMS: 600000, Usage: cost(0.75)})
	h.at(28, core.EvPkgFinalized, 1, "1.2", core.PkgFinalizedData{Verdict: core.VerdictDone})
	h.at(30, core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", Model: "m", Effort: "medium", Resumed: true})
	if open {
		return h
	}
	h.at(40, core.EvSessionExited, 1, "1.1", core.SessionExitedData{DurationMS: 600000, Usage: cost(2)})
	h.at(40, core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone})
	h.at(41, core.EvIntegrationStarted, 1, "batch-1", core.IntegrationStartedData{})
	h.at(41, core.EvSessionStarted, 1, "batch-1", core.SessionStartedData{Kind: "integration", Model: "m"})
	h.at(46, core.EvSessionExited, 1, "batch-1", core.SessionExitedData{DurationMS: 300000, Usage: cost(0.25)})
	h.at(46, core.EvIntegrationFinished, 1, "batch-1", core.IntegrationFinishedData{OK: true})
	h.at(47, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	return h
}

func span(state string, h *hand, from, to float64, label string, ok bool) core.Span {
	return core.Span{State: state, Start: h.min(from), End: h.min(to), Label: label, OK: ok}
}

func TestTimelineByHand(t *testing.T) {
	t.Parallel()
	st, clk, home := openHand(t)
	h := shapedRun(t, st, clk, false)
	clk.Set(handT0.Add(24 * time.Hour))
	tl, err := st.Query().Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	want := []core.TimelineRow{
		{Pkg: "1.1", Batch: 1, Kind: core.RowPackage, Verdict: core.PkgDone, Spans: []core.Span{
			span(core.SpanQueued, h, 0, 1, "", true),
			span(core.SpanRunning, h, 1, 20, "session 1", true),
			span(core.SpanChecking, h, 7, 10, "go vet", false),
			span(core.SpanPaused, h, 20, 30, "", true),
			span(core.SpanRunning, h, 30, 40, "session 2", true)}},
		{Pkg: "1.2", Batch: 1, Kind: core.RowPackage, Verdict: core.PkgDone, Spans: []core.Span{
			span(core.SpanQueued, h, 0, 5, "", true),
			span(core.SpanRunning, h, 5, 15, "session 1", true),
			span(core.SpanQueued, h, 15, 18, "", true),
			span(core.SpanRunning, h, 18, 28, "session 2", true)}},
		{Pkg: "batch-1", Batch: 1, Kind: core.RowIntegration, Verdict: core.PkgDone, Spans: []core.Span{
			span(core.SpanRunning, h, 41, 46, "", true)}},
	}
	if !reflect.DeepEqual(tl.Rows, want) {
		t.Fatalf("rows\n%+v\nwant\n%+v", tl.Rows, want)
	}
	// Wall 47 minutes; sessions 19 + 10 + 10 + 10 + 5 = 54 minutes; 1.1's first session and 1.2's ran at once.
	if tl.Active || !tl.Start.Equal(handT0) || !tl.End.Equal(h.min(47)) || tl.Wall != 47*time.Minute ||
		tl.Sessions != 54*time.Minute || tl.MaxAtOnce != 2 || len(tl.Missing) != 0 {
		t.Fatalf("%+v", tl)
	}
	// The history line keeps the v1.6 facts of the run.
	b, err := os.ReadFile(filepath.Join(home, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var l store.HistoryLine
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	if l.Max != 2 || l.MaxAtOnce != 2 || len(l.Packages) != 3 {
		t.Fatalf("%+v", l)
	}
	p1, p2, pi := l.Packages[0], l.Packages[1], l.Packages[2]
	if p1.Sessions != 2 || p1.ReworkCost != 1 || p1.RateLimits != 1 || p1.Paused != 10*time.Minute || p1.Checks[0].Wait != time.Minute {
		t.Fatalf("1.1 %+v", p1)
	}
	if p2.Sessions != 2 || p2.ReworkCost != 0.5 || p2.Pressure != 1 || p2.PressureCost != 0.5 || p2.PressureTime != 10*time.Minute {
		t.Fatalf("1.2 %+v", p2)
	}
	if pi.ID != "batch-1" || pi.Sessions != 1 || pi.ReworkCost != 0 {
		t.Fatalf("integration %+v", pi)
	}
	// The check's wait reaches the query of checks too.
	cs, err := st.Query().Checks(h.r.ID(), "1.1")
	if err != nil || len(cs) != 1 || cs[0].Wait != time.Minute {
		t.Fatalf("%v %+v", err, cs)
	}
}

func TestTimelineActiveEndsNow(t *testing.T) {
	t.Parallel()
	st, clk, _ := openHand(t)
	h := shapedRun(t, st, clk, true)
	clk.Set(h.min(35))
	tl, err := st.Query().Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	if !tl.Active || !tl.End.Equal(h.min(35)) || tl.Wall != 35*time.Minute {
		t.Fatalf("%+v", tl)
	}
	r1 := tl.Rows[0]
	last := r1.Spans[len(r1.Spans)-1]
	if r1.Verdict != "" || last != span(core.SpanRunning, h, 30, 35, "session 2", true) {
		t.Fatalf("1.1 %+v", r1)
	}
	// Sessions 19 + 5 (so far) + 10 + 10 = 44 minutes; no integration row yet.
	if tl.Sessions != 44*time.Minute || tl.MaxAtOnce != 2 || len(tl.Rows) != 2 {
		t.Fatalf("%+v", tl)
	}
}

// TestTimelineOlderRun: a run older than pkg.queued draws its wait from pkg.admitted and says what is missing;
// a run whose folder is gone is drawn from its history line.
func TestTimelineOlderRun(t *testing.T) {
	t.Parallel()
	st, clk, _ := openHand(t)
	h := newHand(t, st, clk, "example-app", "old", handT0)
	h.at(0, core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Prefix: "old", Batches: [][]core.PackageID{{"1.1"}}})
	h.at(4, core.EvPkgAdmitted, 1, "1.1", core.PkgAdmittedData{WaitedMS: 180000})
	h.at(4, core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package"})
	h.at(14, core.EvSessionExited, 1, "1.1", core.SessionExitedData{DurationMS: 600000, Usage: cost(1)})
	h.at(14, core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone})
	h.at(15, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	q := st.Query()
	tl, err := q.Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Span{span(core.SpanQueued, h, 1, 4, "", true), span(core.SpanRunning, h, 4, 14, "", true)}
	if !reflect.DeepEqual(tl.Rows[0].Spans, want) || len(tl.Missing) != 1 || !strings.Contains(tl.Missing[0], "queued") {
		t.Fatalf("%+v", tl)
	}
	// The folder goes: the line still draws the run.
	if err := os.RemoveAll(h.r.Dir()); err != nil {
		t.Fatal(err)
	}
	gone, err := q.Timeline(h.r.ID())
	if err != nil {
		t.Fatal(err)
	}
	if len(gone.Rows) != 1 || gone.Rows[0].Verdict != core.PkgDone || gone.Wall != 15*time.Minute ||
		gone.Sessions != 10*time.Minute || gone.MaxAtOnce != 1 || len(gone.Missing) == 0 ||
		!slices.ContainsFunc(gone.Rows[0].Spans, func(s core.Span) bool { return s.State == core.SpanRunning && s.End.Equal(h.min(14)) }) {
		t.Fatalf("%+v", gone)
	}
	if _, err := q.Timeline("no-such-run"); err == nil {
		t.Fatal("an unknown run has a timeline")
	}
}
