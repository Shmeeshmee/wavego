package web

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// pollOf is the page's data-live and data-poll attributes.
func pollOf(t *testing.T, body string) (live, poll string) {
	t.Helper()
	m := regexp.MustCompile(`<body [^>]*data-live="([^"]*)" data-poll="([^"]*)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no data-live and data-poll on the body:\n%s", body)
	}
	return m[1], m[2]
}

func TestScriptPollsInEveryState(t *testing.T) {
	t.Parallel()
	f := setup(t)
	_, _, js := f.get(t, "/static/app.js")
	for _, want := range []string{"FAST = 3000", "SLOW = 15000", "live ? FAST : SLOW", "setTimeout(", "load(true).then(tick, tick)"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script has no %q", want)
		}
	}
	// The old script polled only while live.
	if strings.Contains(js, "if (live) { load") || strings.Contains(js, "setInterval") {
		t.Error("the script still polls only while live")
	}
	if FastPollMS != 3000 || SlowPollMS != 15000 {
		t.Fatalf("poll periods %d %d", FastPollMS, SlowPollMS)
	}
	for _, c := range []struct{ path, live, poll string }{
		{"/", "1", "3000"},                 // a run is active in the seed
		{"/runs/" + f.ids[3], "1", "3000"}, // running
		{"/runs/" + f.ids[3] + "/3.1", "1", "3000"},
		{"/runs/" + f.ids[0], "", "15000"}, // finished
		{"/runs/" + f.ids[0] + "/1.1", "", "15000"},
		{"/overview", "", "15000"},
	} {
		live, poll := pollOf(t, f.page(t, c.path))
		if live != c.live || poll != c.poll {
			t.Errorf("%s: data-live=%q data-poll=%q, want %q %q", c.path, live, poll, c.live, c.poll)
		}
	}
}

func TestIdleQueuePicksUpALaterRun(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: st, Queue: &fakeQueue{}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	f := &fixture{st: st, srv: srv}

	live, poll := pollOf(t, f.page(t, "/", "nothing runs"))
	if live != "" || poll != "15000" {
		t.Fatalf("an idle queue page: data-live=%q data-poll=%q", live, poll)
	}
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if p.Live || len(p.Active) != 0 {
		t.Fatalf("idle: %+v", p)
	}

	r := f.newRun(t, "late", ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "late", Batches: [][]core.PackageID{{"1.1"}}}))
	f.api(t, "/api/queue", &p)
	if !p.Live || len(p.Active) != 1 || p.Active[0].ID != r.ID() {
		t.Fatalf("the JSON the idle page polls does not show the later run: %+v", p)
	}
	live, poll = pollOf(t, f.page(t, "/", r.ID()))
	if live != "1" || poll != "3000" {
		t.Fatalf("with a run: data-live=%q data-poll=%q", live, poll)
	}
}

func TestQueueEstimates(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.q.estimates = []core.EstimateRow{
		{Project: storetest.ProjectA, Kind: core.KindPackage, Estimate: 6 << 30, Source: core.EstimateLearned, Peaks: []int64{3 << 30, 5 << 30}},
		{Project: storetest.ProjectB, Kind: core.KindIntegration, Estimate: 2 << 30, Source: core.EstimateDefault},
	}
	body := f.page(t, "/", "Memory estimates (2)", "learned from 2 sessions", "3G, 5G", "6G", fmtInt(6<<30), "default")
	if !strings.Contains(body, `<table class="table data-table estimates">`) {
		t.Fatal("no estimate table")
	}
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if len(p.Estimates) != 2 || p.Estimates[0].Source != core.EstimateLearned || len(p.Estimates[0].Peaks) != 2 ||
		p.Estimates[0].Peaks[1] != 5<<30 || p.Estimates[1].Source != core.EstimateDefault || p.Estimates[1].Peaks == nil {
		t.Fatalf("estimates %+v", p.Estimates)
	}
	f.q.estimates = nil
	f.page(t, "/", "no estimates yet")
}

func TestUncappedPressureAndBudget(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.newRun(t, "mp",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "mp", Budget: 25, Batches: [][]core.PackageID{{"1.1", "1.2"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l1"}),
		ev(core.EvPkgQueued, 1, "1.2", core.PkgQueuedData{Lease: "l2", Class: "svc:db,redis", Services: []string{"db", "redis"}}),
		ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s-1", Measured: core.MeasuredTree}),
		ev(core.EvSessionStarted, 1, "1.2", core.SessionStartedData{Kind: "package", SessionID: "s-2", Capped: true,
			Scope: "wavego-mp-1.2.scope", Measured: core.MeasuredCgroup}),
		ev(core.EvMemPressure, 1, "", core.MemPressureData{Available: 1 << 30, Floor: 2 << 30, StoppedPkg: "1.1", StoppedBytes: 9 << 30}),
		ev(core.EvSessionExited, 1, "1.1", core.SessionExitedData{Exit: -1, Pressure: true, Usage: core.Usage{Output: 10, CostUSD: 3.5}}))

	var p RunPage
	f.api(t, "/api/runs/"+r.ID(), &p)
	if p.Run.Budget != 25 || p.Run.CostUSD != 3.5 {
		t.Fatalf("cost %v against the cap %v", p.Run.CostUSD, p.Run.Budget)
	}
	p11, p12 := p.Batches[0].Packages[0], p.Batches[0].Packages[1]
	if p11.Status != core.PkgQueued || p11.Pressure != 1 || !p11.Uncapped || p11.Measured != core.MeasuredTree {
		t.Fatalf("the stopped package: %+v", p11)
	}
	if p12.Uncapped || p12.Measured != core.MeasuredCgroup || p12.Pressure != 0 {
		t.Fatalf("the capped package: %+v", p12)
	}
	if p.Outcome.PressureStops != 1 || p.Outcome.Uncapped != 1 {
		t.Fatalf("outcome %+v", p.Outcome)
	}
	body := f.page(t, "/runs/"+r.ID(), "$3.50 <span class=\"cap\">of $25.00 budget</span>",
		"stopped by the memory guard, resumes when memory frees", "mem.pressure", "<h2>Outcome</h2>", "Pressure stops")
	if n := strings.Count(body, `class="mark uncapped"`); n != 1 {
		t.Fatalf("%d uncapped marks on the run page, want 1 (only 1.1)", n)
	}
	if body := f.page(t, "/runs/"+r.ID()+"/1.1", "(tree)", "uncapped", "stopped by the memory guard 1 time<"); strings.Contains(body, "class <code>") {
		t.Fatal("a package queued without a class shows one")
	}
	// The services of a package come from its pkg.queued (v1.4).
	f.page(t, "/runs/"+r.ID()+"/1.2", "class <code>svc:db,redis</code>, services db, redis")

	// The queue page: the running run's cost against its cap and the uncapped mark of its running session.
	f.q.leases = append(f.q.leases,
		core.Lease{ID: "lease-mp", LeaseRequest: core.LeaseRequest{RunID: r.ID(), Project: storetest.ProjectA, Pkg: "1.1",
			Kind: core.KindPackage, Estimate: 4 << 30}, State: "running", StartedAt: f.clk.Now()},
		core.Lease{ID: "lease-mp2", LeaseRequest: core.LeaseRequest{RunID: r.ID(), Project: storetest.ProjectA, Pkg: "1.2",
			Kind: core.KindPackage, Estimate: 4 << 30}, State: "running", StartedAt: f.clk.Now()})
	var q QueuePage
	f.api(t, "/api/queue", &q)
	var run *RunRow
	for i := range q.Active {
		if q.Active[i].ID == r.ID() {
			run = &q.Active[i]
		}
	}
	if run == nil || run.Budget != 25 {
		t.Fatalf("the active run with its cap: %+v", q.Active)
	}
	marks := map[string]bool{}
	for _, l := range q.Running {
		marks[l.ID] = l.Uncapped
	}
	if !marks["lease-mp"] || marks["lease-mp2"] {
		t.Fatalf("uncapped marks of the running leases: %v", marks)
	}
	f.page(t, "/", "of $25.00", `class="mark uncapped"`)

	// A run stopped by its budget says so.
	b := f.newRun(t, "bd",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "bd", Budget: 2}),
		ev(core.EvRunDraining, 0, "", core.ByData{By: "budget"}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped,
			Reason: "budget of $2.00 reached; continue with wavego resume <run> --budget <more>"}))
	f.page(t, "/runs/"+b.ID(), "budget of $2.00 reached", "of $2.00 budget")
}
