package sched

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// limitedOnce returns a script that stops at a rate limit on its first session and ends well after.
func limitedOnce(resetsAt func() time.Time) func(core.SessionSpec) core.SessionResult {
	calls := 0
	return func(spec core.SessionSpec) core.SessionResult {
		calls++
		if calls == 1 {
			return core.SessionResult{SessionID: spec.SessionID, Exit: 1, RateLimited: true, ResetsAt: resetsAt()}
		}
		writeReport(spec, "STATUS: done")
		return core.SessionResult{SessionID: spec.ResumeID}
	}
}

func eventsOf(t *testing.T, run core.Run, typ string) []core.Event {
	t.Helper()
	ev, _ := run.Events()
	var out []core.Event
	for _, e := range ev {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// TestRateLimitPausesAndResumesOnce: a rate-limited package pauses the queue, goes back to queued without a
// verdict, and once the pause ends is resumed with its own session, the short note and its full timeout.
func TestRateLimitPausesAndResumesOnce(t *testing.T) {
	w := newWorld(t, "1.1")
	reset := w.clock.Now().Add(20 * time.Minute)
	w.launc.scripts["1.1"] = limitedOnce(func() time.Time { return reset })
	o := w.opts()
	o.Timeout = 30 * time.Minute
	ch := w.start(o)

	until(t, "the pause", func() bool { return w.launc.started() > 0 && w.has(core.EvQueuePaused) })
	run := w.store.only(t)
	st, _ := run.State()
	if p := st.Pkg("1.1"); p == nil || p.Status != core.PkgQueued || p.RateLimited != 1 {
		t.Fatalf("package after the limit %+v", p)
	}
	if len(eventsOf(t, run, core.EvPkgFinalized)) != 0 {
		t.Fatal("the rate-limited package was finalized")
	}
	var pd core.QueuePausedData
	_ = eventsOf(t, run, core.EvQueuePaused)[0].Decode(&pd)
	if pd.Until != reset.UTC().Format(time.RFC3339) || len(w.queue.pauses) != 1 || !w.queue.pauses[0].Equal(reset) {
		t.Fatalf("paused %+v, queue %v", pd, w.queue.pauses)
	}
	if w.launc.started() != 1 {
		t.Fatalf("%d sessions before the pause ended", w.launc.started())
	}
	until(t, "the resume", func() bool {
		if w.launc.started() >= 2 {
			return true
		}
		w.clock.Advance(time.Minute)
		return false
	})
	if w.clock.Now().Before(reset) {
		t.Fatalf("resumed at %s, before the reset at %s", w.clock.Now(), reset)
	}
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	first, again := w.launc.specs[0], w.launc.specs[1]
	if again.ResumeID == "" || again.ResumeID != first.SessionID || again.SessionID != "" || again.Prompt != RateLimitNote {
		t.Errorf("resume spec: resume %q session %q prompt %q (first %q)", again.ResumeID, again.SessionID, again.Prompt, first.SessionID)
	}
	// Paused time is not counted: the resumed session has the whole timeout again.
	if again.Timeout != 30*time.Minute || first.Timeout != 30*time.Minute {
		t.Errorf("timeouts %s then %s", first.Timeout, again.Timeout)
	}
	if d := w.finished(t); d.Status != core.RunFinished {
		t.Errorf("finished %+v", d)
	}
	st, _ = run.State()
	if p := st.Pkg("1.1"); p.Status != core.PkgDone {
		t.Errorf("package %+v", p)
	}
}

// TestSecondRateLimitFails: a package limited again after its resume fails with stage rate_limit.
func TestSecondRateLimitFails(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.scripts["1.1"] = func(spec core.SessionSpec) core.SessionResult {
		return core.SessionResult{SessionID: spec.SessionID + spec.ResumeID, Exit: 1, RateLimited: true}
	}
	ch := w.start(w.opts())
	until(t, "the resume", func() bool {
		if w.launc.started() >= 2 {
			return true
		}
		w.clock.Advance(time.Minute)
		return false
	})
	if err := w.wait(ch); err == nil {
		t.Fatal("the run did not stop")
	}
	if w.launc.started() != 2 {
		t.Errorf("%d sessions, want 2", w.launc.started())
	}
	var fd core.PkgFinalizedData
	fin := eventsOf(t, w.store.only(t), core.EvPkgFinalized)
	if len(fin) != 1 || fin[0].Decode(&fd) != nil || fd.Verdict != core.VerdictFailed || fd.Stage != core.StageRateLimit {
		t.Fatalf("finalized %+v", fd)
	}
	st, _ := w.store.only(t).State()
	if p := st.Pkg("1.1"); p.Status != core.PkgFailed || p.Stage != core.StageRateLimit {
		t.Errorf("package %+v", p)
	}
}

// TestBackoffDoubles: without a reset time the pause is the back-off, doubled on each repeat up to its
// maximum; a limit during a pause joins it; a known reset time is used as it is.
func TestBackoffDoubles(t *testing.T) {
	w := newWorld(t, "1.1")
	r, err := prepare(w.deps(), w.opts(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.create(); err != nil {
		t.Fatal(err)
	}
	for i, want := range []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, time.Hour} {
		now := w.clock.Now()
		if got := r.pause(1, "1.1", time.Time{}); got.Sub(now) != want {
			t.Fatalf("pause %d: %s, want %s", i+1, got.Sub(now), want)
		}
		// A second limit while paused joins the pause and does not double the back-off.
		if got := r.pause(1, "1.2", time.Time{}); got.Sub(now) != want {
			t.Fatalf("joined pause %d: %s, want %s", i+1, got.Sub(now), want)
		}
		w.clock.Advance(want)
	}
	reset := w.clock.Now().Add(7 * time.Minute)
	if got := r.pause(1, "1.1", reset); !got.Equal(reset) {
		t.Errorf("known reset: %s, want %s", got, reset)
	}
	if n := len(w.queue.pauses); n != 5 {
		t.Errorf("%d queue pauses, want 5", n)
	}
}

// TestIntegrationLeaseCapAndPeak: the integration session is queued as kind integration, has a cap and a
// scope, records its memory peak, and is resumed after a rate limit like a package.
func TestIntegrationLeaseCapAndPeak(t *testing.T) {
	w := newWorld(t, "1.1")
	w.tune = func(d *Deps) { d.Cfg.Memory.Cap = true }
	w.launc.scripts["batch-1"] = limitedOnce(func() time.Time { return w.clock.Now().Add(time.Minute) })
	ch := w.start(w.opts())
	until(t, "the integration resume", func() bool {
		w.launc.mu.Lock()
		n := len(w.launc.specs)
		w.launc.mu.Unlock()
		if n >= 3 {
			return true
		}
		w.clock.Advance(time.Minute)
		return false
	})
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	kinds := 0
	for _, q := range w.queue.reqs {
		if q.Kind == core.KindIntegration && q.Pkg == core.IntegrationPkg(1) {
			kinds++
		}
	}
	if kinds != 2 {
		t.Errorf("%d integration leases, want 2 (the start and the resume)", kinds)
	}
	in, again := w.launc.specs[1], w.launc.specs[2]
	if in.Kind != core.KindIntegration || in.MemMax != session.CapFor(2<<30) || in.MemMax == 0 || in.Scope == "" {
		t.Errorf("integration spec: kind %s cap %d scope %q", in.Kind, in.MemMax, in.Scope)
	}
	if again.ResumeID != in.SessionID || again.Prompt != RateLimitNote || again.MemMax != in.MemMax {
		t.Errorf("integration resume: %q %q %d", again.ResumeID, again.Prompt, again.MemMax)
	}
	peaks := 0
	for _, e := range eventsOf(t, w.store.only(t), core.EvMemPeak) {
		if e.Pkg == core.IntegrationPkg(1) {
			peaks++
		}
	}
	if peaks != 2 {
		t.Errorf("%d mem.peak events of the integration, want 2", peaks)
	}
}
