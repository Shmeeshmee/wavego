package web

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// newRun creates a run of the seed's first repository and emits the events, in order.
func (f *fixture) newRun(t *testing.T, prefix string, evs ...core.Event) core.Run {
	t.Helper()
	r, err := f.st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/" + prefix, Prefix: prefix, Feature: "feat/" + prefix})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func ev(typ string, batch int, pkg core.PackageID, data any) core.Event {
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	return e
}

func TestQueuePageShowsPauseAndWaitingRuns(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.q.until, f.q.reason = f.clk.Now().Add(15*time.Minute), "rate limit of example-app 1.2"
	waiting := f.newRun(t, "w2", ev(core.EvRunWaiting, 0, "", core.RunWaitingData{After: f.ids[3], Branch: "feat/w2"}))
	cancelled := f.newRun(t, "w3",
		ev(core.EvRunWaiting, 0, "", core.RunWaitingData{After: waiting.ID(), Branch: "feat/w3"}),
		ev(core.EvRunCancelled, 0, "", core.RunCancelledData{Reason: "the run it waited for stopped"}))

	var p QueuePage
	f.api(t, "/api/queue", &p)
	if p.Paused == nil || p.Paused.Reason != "rate limit of example-app 1.2" || p.Paused.For != "15m0s" {
		t.Fatalf("paused: %+v", p.Paused)
	}
	var w, c *RunRow
	for i := range p.WaitingRuns {
		if p.WaitingRuns[i].ID == waiting.ID() {
			w = &p.WaitingRuns[i]
		}
	}
	for _, a := range p.Active {
		if a.ID == waiting.ID() {
			t.Fatalf("the waiting run among the active runs too: %+v", p.Active)
		}
	}
	for i := range p.Recent {
		if p.Recent[i].ID == cancelled.ID() {
			c = &p.Recent[i]
		}
	}
	if w == nil || w.Status != core.RunWaiting || w.After != f.ids[3] || w.Branch != "feat/w2" {
		t.Fatalf("the waiting run under its own heading: %+v in %+v", w, p.WaitingRuns)
	}
	if c == nil || c.Status != core.RunCancelled || c.Reason != "the run it waited for stopped" || c.After != waiting.ID() {
		t.Fatalf("the cancelled run among the recent ones: %+v", c)
	}
	f.page(t, "/", "Queue paused until", "rate limit of example-app 1.2", `<h3>Runs <span class="tally">1</span></h3>`,
		`<td><a class="q-id" href="/runs/`+f.ids[3]+`">`+f.ids[3]+`</a></td><td class="q-id">feat/w2</td>`,
		"the run it waited for stopped")
	f.page(t, "/runs/"+waiting.ID(), "waits for <a href=\"/runs/"+f.ids[3]+"\">", "then feat/w2")

	f.q.until = time.Time{}
	body := f.page(t, "/")
	if strings.Contains(body, "Queue paused") {
		t.Fatal("a queue that is not paused shows a pause")
	}
}

func TestRunPageShowsRateLimitedPackage(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.newRun(t, "rl",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "rl", Batches: [][]core.PackageID{{"1.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l"}),
		ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s-1"}),
		ev(core.EvSessionRateLimited, 1, "1.1", core.SessionRateLimitedData{Message: "limit reached"}),
		ev(core.EvSessionExited, 1, "1.1", core.SessionExitedData{Exit: 1, RateLimited: true}))
	var p RunPage
	f.api(t, "/api/runs/"+r.ID(), &p)
	if len(p.Batches) != 1 || len(p.Batches[0].Packages) != 1 {
		t.Fatalf("%+v", p.Batches)
	}
	if row := p.Batches[0].Packages[0]; row.RateLimited != 1 || row.Status != core.PkgQueued {
		t.Fatalf("the rate-limited package: %+v", row)
	}
	f.page(t, "/runs/"+r.ID(), "rate limited, resumes after the pause")
}

func TestRunPageLiveWhileSupervisorAlive(t *testing.T) {
	f := setup(t)
	alive := true
	old := report.Alive
	report.Alive = func(int, time.Time) bool { return alive }
	t.Cleanup(func() { report.Alive = old })
	r := f.newRun(t, "sv",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "sv", PID: os.Getpid()}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished}))

	var p RunPage
	f.api(t, "/api/runs/"+r.ID(), &p)
	if !p.Live {
		t.Fatal("a finished run whose supervisor runs is not live")
	}
	f.page(t, "/runs/"+r.ID())
	if runs, _ := f.st.Runs(core.RunFilter{Prefix: "sv"}); len(runs) != 1 || runs[0].Read {
		t.Fatalf("opened while its supervisor runs, the run was marked read: %+v", runs)
	}

	alive = false
	f.api(t, "/api/runs/"+r.ID(), &p)
	if p.Live {
		t.Fatal("a finished run whose supervisor exited is live")
	}
	f.page(t, "/runs/"+r.ID())
	if runs, _ := f.st.Runs(core.RunFilter{Prefix: "sv"}); len(runs) != 1 || !runs[0].Read {
		t.Fatalf("opened once ended, the run was not marked read: %+v", runs)
	}
}
