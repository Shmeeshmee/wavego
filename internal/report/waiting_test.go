package report_test

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// newRun creates a run of the seed's first repository with the events, in order.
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

func TestWaitingAndCancelledRuns(t *testing.T) {
	f := setup(t)
	waiting := f.newRun(t, "w2", ev(core.EvRunWaiting, 0, "", core.RunWaitingData{After: f.running, Branch: "feat/w2"}))
	cancelled := f.newRun(t, "w3",
		ev(core.EvRunWaiting, 0, "", core.RunWaitingData{After: waiting.ID(), Branch: "feat/w3"}),
		ev(core.EvRunCancelled, 0, "", core.RunCancelledData{Reason: "the checkout is not clean"}))

	// status of one run
	var b bytes.Buffer
	wv := f.view(t, waiting.ID())
	if err := wv.WriteStatus(&b, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "status waiting ") || !strings.Contains(b.String(), "waits for run "+f.running+", then branch feat/w2") {
		t.Fatalf("waiting run:\n%s", b.String())
	}
	if !wv.Active() {
		t.Fatal("a waiting run is not active")
	}
	b.Reset()
	cv := f.view(t, cancelled.ID())
	cv.WriteStatus(&b, now)
	if !strings.Contains(b.String(), "status cancelled (the checkout is not clean)") ||
		!strings.Contains(b.String(), "waited for run "+waiting.ID()+", then branch feat/w3") {
		t.Fatalf("cancelled run:\n%s", b.String())
	}
	if cv.Active() || cv.Ended.IsZero() {
		t.Fatalf("a cancelled run is not over: active %v, ended %v", cv.Active(), cv.Ended)
	}

	// --json of one run
	d := wv.Doc(now)
	if d.Status != core.RunWaiting || d.After != f.running || d.Branch != "feat/w2" || d.Ended != nil {
		t.Fatalf("waiting doc: %+v", d)
	}
	d = cv.Doc(now)
	if d.Status != core.RunCancelled || d.Reason != "the checkout is not clean" || d.After != waiting.ID() || d.Ended == nil {
		t.Fatalf("cancelled doc: %+v", d)
	}

	// the list and its --json
	runs, err := f.st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	b.Reset()
	if err := report.WriteList(&b, runs, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "waiting for "+f.running) || !strings.Contains(b.String(), "cancelled (the checkout is not clean)") {
		t.Fatalf("list:\n%s", b.String())
	}
	docs := map[string]report.RunDoc{}
	for _, d := range report.RunDocs(runs) {
		docs[d.ID] = d
	}
	if d := docs[waiting.ID()]; d.Status != core.RunWaiting || d.After != f.running {
		t.Fatalf("waiting row: %+v", d)
	}
	if d := docs[cancelled.ID()]; d.Status != core.RunCancelled || d.Reason != "the checkout is not clean" || d.After != waiting.ID() || d.Ended == nil {
		t.Fatalf("cancelled row: %+v", d)
	}
	if d := docs[f.finished]; d.After != "" {
		t.Fatalf("a run that waited for nothing: %+v", d)
	}
}

func TestRateLimitedPackage(t *testing.T) {
	f := setup(t)
	r := f.newRun(t, "rl",
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "rl", Batches: [][]core.PackageID{{"1.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l"}),
		ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s-1"}),
		ev(core.EvSessionExited, 1, "1.1", core.SessionExitedData{Exit: 1, RateLimited: true}))
	v := f.view(t, r.ID())
	var b bytes.Buffer
	v.WriteStatus(&b, now)
	if !strings.Contains(b.String(), "rate limited, resumes after the pause") {
		t.Fatalf("status:\n%s", b.String())
	}
	if p := v.Doc(now).Batches[0].Packages[0]; p.RateLimited != 1 || p.Status != core.PkgQueued {
		t.Fatalf("doc: %+v", p)
	}
}

func TestWritePause(t *testing.T) {
	var b bytes.Buffer
	report.WritePause(&b, now.Add(15*time.Minute), "rate limit", now)
	if got := b.String(); got != "queue paused until 2026-12-02 10:15:00Z (15m00s from now): rate limit\n" {
		t.Fatalf("%q", got)
	}
}

func TestEndedWaitsForTheSupervisor(t *testing.T) {
	f := setup(t)
	alive := true
	var gotPID int
	old := report.Alive
	report.Alive = func(pid int, _ time.Time) bool { gotPID = pid; return alive }
	t.Cleanup(func() { report.Alive = old })
	pid := os.Getpid()
	r := f.newRun(t, "sv", ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "sv", PID: pid}))
	if report.Ended(r) {
		t.Fatal("a running run has ended")
	}
	if err := r.Emit(ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})); err != nil {
		t.Fatal(err)
	}
	if report.Ended(r) || gotPID != pid {
		t.Fatalf("ended while its supervisor (pid %d, asked %d) is alive", pid, gotPID)
	}
	if v := f.view(t, r.ID()); !v.Active() || v.Ended.IsZero() {
		t.Fatalf("view while the supervisor is alive: active %v ended %v", v.Active(), v.Ended)
	}
	alive = false
	if !report.Ended(r) {
		t.Fatal("not ended once the supervisor exited")
	}
	// A resume starts it again.
	if err := r.Emit(ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "sv", PID: pid})); err != nil {
		t.Fatal(err)
	}
	if report.Ended(r) {
		t.Fatal("a resumed run has ended")
	}
	// A cancelled waiting run never had a supervisor pid: it has ended.
	c := f.newRun(t, "c1", ev(core.EvRunWaiting, 0, "", core.RunWaitingData{After: f.running}),
		ev(core.EvRunCancelled, 0, "", core.RunCancelledData{Reason: "stopped"}))
	if !report.Ended(c) {
		t.Fatal("a cancelled run has not ended")
	}
}
