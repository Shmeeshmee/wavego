package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// advanceUntil moves the fake clock in small steps until cond holds.
func advanceUntil(t *testing.T, w *world, what string, cond func() bool) {
	t.Helper()
	until(t, what, func() bool {
		if cond() {
			return true
		}
		w.clock.Advance(100 * time.Millisecond)
		return false
	})
}

// warnings returns the texts of the run's warnings that contain sub.
func (w *world) warnings(sub string) []string {
	var out []string
	for _, e := range w.events() {
		var d core.WarningData
		if e.Type == core.EvWarning && e.Decode(&d) == nil && strings.Contains(d.Text, sub) {
			out = append(out, d.Text)
		}
	}
	return out
}

// specsOf returns the specs the launcher started for pkg, in order.
func (w *world) specsOf(pkg core.PackageID) []core.SessionSpec {
	w.launc.mu.Lock()
	defer w.launc.mu.Unlock()
	var out []core.SessionSpec
	for _, s := range w.launc.specs {
		if pkgOf(s) == pkg {
			out = append(out, s)
		}
	}
	return out
}

// finishWhenStarted waits for pkg's gated session and lets it end.
func (w *world) finishWhenStarted(t *testing.T, pkg string) {
	t.Helper()
	until(t, pkg+" started", func() bool { return w.launc.get(pkg) != nil })
	w.launc.finish(pkg)
}

// TestUncappedSessionMeasuredByTree: an uncapped session is measured from its process tree, its start says so,
// its peak is emitted and released to the queue, a session shorter than the sample period still has a peak,
// and the run warns once that sessions run uncapped although memory.cap is true. The integration session is
// measured the same way.
func TestUncappedSessionMeasuredByTree(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	w.tune = func(d *Deps) { d.Cfg.Memory.Cap = true }
	w.mem.setTree(3 << 30)
	// The sessions end at once: the fake clock never reaches the first periodic sample.
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	started := eventsOf(t, w.store.only(t), core.EvSessionStarted)
	if len(started) != 3 {
		t.Fatalf("%d session.started events", len(started))
	}
	for _, e := range started {
		var d core.SessionStartedData
		if err := e.Decode(&d); err != nil || d.Capped || d.Measured != core.MeasuredTree {
			t.Errorf("session.started of %s: capped %v measured %q", e.Pkg, d.Capped, d.Measured)
		}
	}
	peaks := map[core.PackageID]int64{}
	for _, e := range eventsOf(t, w.store.only(t), core.EvMemPeak) {
		var d core.MemPeakData
		_ = e.Decode(&d)
		peaks[e.Pkg] = d.CgroupBytes + d.DockerBytes
	}
	for _, id := range []core.PackageID{"1.1", "1.2", core.IntegrationPkg(1)} {
		if peaks[id] != 3<<30 {
			t.Errorf("mem.peak of %s: %d, want %d", id, peaks[id], int64(3<<30))
		}
	}
	w.queue.mu.Lock()
	released := len(w.queue.peaks)
	for id, p := range w.queue.peaks {
		if p != 3<<30 {
			t.Errorf("lease %s released with %d", id, p)
		}
	}
	w.queue.mu.Unlock()
	if released != 3 {
		t.Errorf("%d leases released with a peak, want 3", released)
	}
	if ws := w.warnings("without a memory cap"); len(ws) != 1 || !strings.Contains(ws[0], "the fake makes no scopes") {
		t.Errorf("%d uncapped warnings, want 1 with the reason session.started gives: %q", len(ws), ws)
	}
	if st, _ := w.store.only(t).State(); st.Outcome.Uncapped != 3 {
		t.Errorf("uncapped sessions %d", st.Outcome.Uncapped)
	}
}

// TestCappedConfigOffGivesNoUncappedWarning: with memory.cap false an uncapped session is no surprise.
func TestCappedConfigOffGivesNoUncappedWarning(t *testing.T) {
	w := newWorld(t, "1.1")
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	if ws := w.warnings("without a memory cap"); len(ws) != 0 {
		t.Errorf("warnings %q", ws)
	}
}

// TestZeroPeakIsNotEmitted: a session whose memory reads zero has no mem.peak and releases no peak; the run
// warns once.
func TestZeroPeakIsNotEmitted(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	w.mem.setTree(0)
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	if n := len(eventsOf(t, w.store.only(t), core.EvMemPeak)); n != 0 {
		t.Errorf("%d mem.peak events, want none", n)
	}
	w.queue.mu.Lock()
	n := len(w.queue.peaks)
	w.queue.mu.Unlock()
	if n != 0 {
		t.Errorf("%d peaks released", n)
	}
	if ws := w.warnings("could not be measured"); len(ws) != 1 {
		t.Errorf("%d zero-peak warnings, want 1: %q", len(ws), ws)
	}
}

// TestFirstSampleAfterOneSecond: a session is sampled at its start, one second later, then every five seconds.
func TestFirstSampleAfterOneSecond(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.gate = true
	// The wrap-up watch (v2.20) is off: its poll would be a second clock waiter.
	w.tune = func(d *Deps) { d.Cfg.Run.TurnBudgetMargin = 0 }
	ch := w.start(w.opts())
	until(t, "the start sample", func() bool { return w.mem.treeCalls() == 1 && w.clock.Waiters() == 1 })
	w.clock.Advance(999 * time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	if n := w.mem.treeCalls(); n != 1 {
		t.Fatalf("%d samples before one second", n)
	}
	w.clock.Advance(time.Millisecond)
	until(t, "the one-second sample", func() bool { return w.mem.treeCalls() == 2 && w.clock.Waiters() == 1 })
	w.clock.Advance(samplePeriod - time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	if n := w.mem.treeCalls(); n != 2 {
		t.Fatalf("%d samples before the period", n)
	}
	w.clock.Advance(time.Millisecond)
	until(t, "the periodic sample", func() bool { return w.mem.treeCalls() == 3 })
	w.launc.finish("1.1")
	w.finishWhenStarted(t, "batch-1")
	if err := w.wait(ch); err != nil {
		t.Fatal(err)
	}
}

// TestPressureGuardStopsYoungestAndResumes: below the floor the youngest session of the run is stopped, its
// package goes back to the queue, nothing starts while memory is below the reserve, and then the package is
// resumed with its session id and the pressure note.
func TestPressureGuardStopsYoungestAndResumes(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3")
	w.launc.gate = true
	o := w.opts()
	o.Max = 2
	ch := w.start(o)
	until(t, "two sessions", func() bool { return w.launc.started() == 2 })
	first := w.specsOf("1.2")[0]

	w.mem.setAvail(1 << 30)
	advanceUntil(t, w, "the pressure stop", func() bool { return w.launc.stopped("1.2") })
	run := w.store.only(t)
	until(t, "1.2 back in the queue", func() bool {
		st, _ := run.State()
		p := st.Pkg("1.2")
		return p.Status == core.PkgQueued && p.Pressure == 1
	})
	if w.launc.stopped("1.1") {
		t.Fatal("the older session was stopped too")
	}
	mp := eventsOf(t, run, core.EvMemPressure)
	if len(mp) != 1 {
		t.Fatalf("%d mem.pressure events", len(mp))
	}
	var d core.MemPressureData
	_ = mp[0].Decode(&d)
	if d.Available != 1<<30 || d.Floor != 2<<30 || d.StoppedPkg != "1.2" || d.StoppedBytes != 1<<30 {
		t.Errorf("mem.pressure %+v", d)
	}

	// 1.1 ends; neither 1.3 nor the resume of 1.2 starts while memory is below the reserve.
	w.launc.finish("1.1")
	until(t, "1.3 queued", func() bool {
		st, _ := run.State()
		return st.Pkg("1.3").Status == core.PkgQueued
	})
	for i := 0; i < 5; i++ {
		w.clock.Advance(admitPoll)
		time.Sleep(5 * time.Millisecond)
	}
	if n := w.launc.started(); n != 2 {
		t.Fatalf("%d sessions started while memory was low", n)
	}

	w.mem.setAvail(8 << 30)
	advanceUntil(t, w, "the resume and 1.3", func() bool { return w.launc.started() == 4 })
	again := w.specsOf("1.2")
	if len(again) != 2 || again[1].ResumeID != first.SessionID || again[1].SessionID != "" || again[1].Prompt != PressureNote {
		t.Fatalf("resume of 1.2: %+v (first session %s)", again, first.SessionID)
	}
	w.launc.finish("1.2")
	w.launc.finish("1.3")
	w.finishWhenStarted(t, "batch-1")
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	pressured := 0
	for _, e := range eventsOf(t, run, core.EvSessionExited) {
		var x core.SessionExitedData
		_ = e.Decode(&x)
		if x.Pressure {
			pressured++
			if e.Pkg != "1.2" {
				t.Errorf("session.exited of %s has pressure", e.Pkg)
			}
		}
	}
	if pressured != 1 {
		t.Errorf("%d session.exited with pressure", pressured)
	}
	st, _ := run.State()
	if st.Status != core.RunFinished || st.Pkg("1.2").Status != core.PkgDone || st.Outcome.PressureStops != 1 {
		t.Errorf("state %s, 1.2 %+v, outcome %+v", st.Status, st.Pkg("1.2"), st.Outcome)
	}
	var kinds []string
	for _, m := range w.note.sent() {
		kinds = append(kinds, m.Kind)
		if m.Kind == notifyPressure && (m.Status != core.RunRunning || !strings.Contains(m.Reason, "1.2") || m.Total != 3) {
			t.Errorf("pressure message %+v", m)
		}
	}
	if strings.Join(kinds, " ") != "pressure finished" {
		t.Errorf("notifications %v", kinds)
	}
}

// TestPressureThirdStopFailsOOM: a package is put back twice; the third stop fails it with stage oom.
func TestPressureThirdStopFailsOOM(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.gate = true
	ch := w.start(w.opts())
	for k := 1; k <= 3; k++ {
		until(t, "a session", func() bool { return w.launc.started() == k })
		w.mem.setAvail(1 << 30)
		advanceUntil(t, w, "the pressure stop", func() bool { return w.launc.stopped("1.1") })
		w.mem.setAvail(8 << 30)
		if k < 3 {
			advanceUntil(t, w, "the resume", func() bool { return w.launc.started() == k+1 })
		}
	}
	err := w.wait(ch)
	if !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v", err)
	}
	st, _ := w.store.only(t).State()
	p := st.Pkg("1.1")
	if p.Status != core.PkgFailed || p.Stage != core.StageOOM || p.Pressure != 3 || !strings.Contains(p.Reason, "3 times") {
		t.Errorf("package %+v", p)
	}
	specs := w.specsOf("1.1")
	if len(specs) != 3 {
		t.Fatalf("%d sessions, want 3", len(specs))
	}
	for _, s := range specs[1:] {
		if s.ResumeID != specs[0].SessionID || s.Prompt != PressureNote {
			t.Errorf("resume %q %q", s.ResumeID, s.Prompt)
		}
	}
	if w.has(core.EvIntegrationStarted) {
		t.Error("the batch was integrated")
	}
}

// TestPressureGuardsTheIntegration: the integration session is stopped and resumed like a package's.
func TestPressureGuardsTheIntegration(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.gate = true
	ch := w.start(w.opts())
	w.finishWhenStarted(t, "1.1")
	until(t, "the integration", func() bool { return w.launc.get("batch-1") != nil })
	w.mem.setAvail(1 << 30)
	advanceUntil(t, w, "the pressure stop", func() bool { return w.launc.stopped("batch-1") })
	w.mem.setAvail(8 << 30)
	advanceUntil(t, w, "the resume", func() bool { return w.launc.started() == 3 })
	specs := w.specsOf(core.IntegrationPkg(1))
	if len(specs) != 2 || specs[1].ResumeID != specs[0].SessionID || specs[1].Prompt != PressureNote {
		t.Fatalf("integration specs %+v", specs)
	}
	w.launc.finish("batch-1")
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	var d core.MemPressureData
	mp := eventsOf(t, w.store.only(t), core.EvMemPressure)
	if len(mp) != 1 || mp[0].Decode(&d) != nil || d.StoppedPkg != core.IntegrationPkg(1) {
		t.Errorf("mem.pressure %+v", mp)
	}
}

// costing is a session that reports done and costs dollars.
func costing(dollars float64) func(core.SessionSpec) core.SessionResult {
	return func(spec core.SessionSpec) core.SessionResult {
		writeReport(spec, "STATUS: done")
		sid := spec.SessionID
		if sid == "" {
			sid = spec.ResumeID
		}
		return core.SessionResult{SessionID: sid, Usage: core.Usage{CostUSD: dollars}}
	}
}

// TestBudgetDrainsStopsAndResumeContinues: a run reaching its budget drains, starts no integration and ends
// stopped with the reason; resume needs a larger budget and with one continues the run to its end.
func TestBudgetDrainsStopsAndResumeContinues(t *testing.T) {
	w := newWorld(t, "1.1 1.2", "2.1")
	for _, id := range []core.PackageID{"1.1", "1.2", "2.1", "batch-1", "batch-2"} {
		w.launc.scripts[id] = costing(10)
	}
	o := w.opts()
	o.Max, o.Budget = 1, 15
	err := w.wait(w.start(o))
	if !errors.Is(err, core.ErrStopped) || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("run: %v", err)
	}
	run := w.store.only(t)
	st, _ := run.State()
	if st.Status != core.RunStopped || !strings.Contains(st.Reason, "reached its budget of $15.00") ||
		!strings.Contains(st.Reason, "wavego resume "+run.ID()+" --budget") || st.Budget != 15 {
		t.Fatalf("state %s %q budget %v", st.Status, st.Reason, st.Budget)
	}
	dr := eventsOf(t, run, core.EvRunDraining)
	var by core.ByData
	if len(dr) != 1 || dr[0].Decode(&by) != nil || by.By != "budget" {
		t.Fatalf("run.draining %+v", dr)
	}
	if w.has(core.EvIntegrationStarted) || w.launc.started() != 2 {
		t.Fatalf("after the budget: integration %v, %d sessions", w.has(core.EvIntegrationStarted), w.launc.started())
	}
	msgs := w.note.sent()
	if len(msgs) != 1 || msgs[0].Kind != core.RunStopped || msgs[0].Status != core.RunStopped ||
		!strings.Contains(msgs[0].Reason, "budget") || msgs[0].Cost != 20 || msgs[0].Done != 2 || msgs[0].Total != 3 {
		t.Fatalf("notifications %+v", msgs)
	}

	if err := Resume(context.Background(), w.deps(), run.ID(), Options{}); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "--budget") {
		t.Fatalf("resume without a larger budget: %v", err)
	}
	if err := Resume(context.Background(), w.deps(), run.ID(), Options{Budget: 100}); err != nil {
		t.Fatalf("resume --budget 100: %v\n%s", err, w.out.String())
	}
	st, _ = run.State()
	if st.Status != core.RunFinished || st.Budget != 100 {
		t.Fatalf("after the resume: %s budget %v", st.Status, st.Budget)
	}
}

// TestBudgetPrecedence: --budget, then the plan's, then the config's.
func TestBudgetPrecedence(t *testing.T) {
	cfg := config.Default()
	cfg.Run.Budget = 30
	p := &core.Plan{Budget: 20}
	if b := chooseBudget(Options{Budget: 10}, p, cfg); b != 10 {
		t.Errorf("flag: %v", b)
	}
	if b := chooseBudget(Options{}, p, cfg); b != 20 {
		t.Errorf("plan: %v", b)
	}
	if b := chooseBudget(Options{}, &core.Plan{}, cfg); b != 30 {
		t.Errorf("config: %v", b)
	}
	if b := chooseBudget(Options{}, &core.Plan{}, config.Default()); b != 0 {
		t.Errorf("none: %v", b)
	}
}

// TestRequireCapReachesSpecs: --require-cap or memory.require_cap asks the launcher to refuse uncapped starts.
func TestRequireCapReachesSpecs(t *testing.T) {
	w := newWorld(t, "1.1")
	o := w.opts()
	o.RequireCap = true
	if err := w.wait(w.start(o)); err != nil {
		t.Fatal(err)
	}
	w2 := newWorld(t, "1.1")
	w2.tune = func(d *Deps) { d.Cfg.Memory.RequireCap = true }
	if err := w2.wait(w2.start(w2.opts())); err != nil {
		t.Fatal(err)
	}
	for _, l := range []*fakeLauncher{w.launc, w2.launc} {
		for _, s := range l.specs {
			if !s.RequireCap {
				t.Errorf("spec of %s without RequireCap", pkgOf(s))
			}
		}
	}
	if opts := decodeOptions(encodeOptions(o, 3, core.PRNone, false)); !opts.RequireCap {
		t.Error("require_cap is not kept for a resume")
	}
}

// TestNotifyFinishedAfterItsEvent: a finished run sends one notification after run.finished, with the run's
// figures, and records each result in a notify.sent event.
func TestNotifyFinishedAfterItsEvent(t *testing.T) {
	w := newWorld(t, "1.1")
	w.note.results = true
	w.launc.scripts["1.1"] = costing(1.5)
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	run := w.store.only(t)
	msgs := w.note.sent()
	if len(msgs) != 1 {
		t.Fatalf("%d notifications", len(msgs))
	}
	m := msgs[0]
	if m.Kind != core.RunFinished || m.Status != core.RunFinished || m.RunID != run.ID() || m.Project != "repo" ||
		m.Plan != planDir || m.Done != 1 || m.Total != 1 || m.Cost != 1.5 || !strings.HasSuffix(m.ReportPath, "/RUN-REPORT.md") ||
		!strings.HasPrefix(m.ReportPath, run.Dir()) {
		t.Errorf("message %+v", m)
	}
	types := w.types()
	tail := strings.Join(types[len(types)-3:], " ")
	if tail != "run.finished notify.sent notify.sent" {
		t.Errorf("last events %s", tail)
	}
	var kinds []string
	for _, e := range eventsOf(t, run, core.EvNotifySent) {
		var d core.NotifySentData
		_ = e.Decode(&d)
		kinds = append(kinds, d.Kind+"="+map[bool]string{true: "ok", false: "failed"}[d.OK])
	}
	if strings.Join(kinds, " ") != "desktop=ok command=failed" {
		t.Errorf("notify.sent %v", kinds)
	}
}

// TestNotifyInterrupted: a drained run notifies once, as interrupted.
func TestNotifyInterrupted(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.gate = true
	ch := w.start(w.opts())
	until(t, "the session", func() bool { return w.launc.started() == 1 })
	w.ints <- Interrupt{By: "stop"}
	until(t, "draining", func() bool { return w.has(core.EvRunDraining) })
	w.launc.finish("1.1")
	if err := w.wait(ch); !errors.Is(err, core.ErrInterrupted) {
		t.Fatalf("run: %v", err)
	}
	msgs := w.note.sent()
	if len(msgs) != 1 || msgs[0].Kind != core.RunInterrupted || msgs[0].Status != core.RunInterrupted || msgs[0].Reason == "" {
		t.Errorf("notifications %+v", msgs)
	}
}

// TestNotifyRateLimit: a rate-limit pause notifies once, then the run's end.
func TestNotifyRateLimit(t *testing.T) {
	w := newWorld(t, "1.1")
	reset := w.clock.Now().Add(20 * time.Minute)
	w.launc.scripts["1.1"] = limitedOnce(func() time.Time { return reset })
	ch := w.start(w.opts())
	until(t, "the resume", func() bool {
		if w.launc.started() >= 2 {
			return true
		}
		w.clock.Advance(time.Minute)
		return false
	})
	if err := w.wait(ch); err != nil {
		t.Fatal(err)
	}
	msgs := w.note.sent()
	if len(msgs) != 2 || msgs[0].Kind != notifyRateLimit || msgs[0].Status != core.RunRunning ||
		!strings.Contains(msgs[0].Reason, "rate limit hit by 1.1") || msgs[1].Kind != core.RunFinished {
		t.Errorf("notifications %+v", msgs)
	}
}

// TestNotifyCancelled: a waiting run that is cancelled notifies once, as cancelled, with the reason.
func TestNotifyCancelled(t *testing.T) {
	c := newChain(t)
	c.note.results = true
	run, ch := c.supervise(t)
	c.end(core.RunStopped, "batch 1 failed")
	if err := c.poll(t, ch); !IsCancelled(err) {
		t.Fatalf("error %v", err)
	}
	msgs := c.note.sent()
	if len(msgs) != 1 || msgs[0].Kind != core.RunCancelled || msgs[0].Status != core.RunCancelled ||
		!strings.Contains(msgs[0].Reason, "ended as stopped") || msgs[0].RunID != run.ID() || msgs[0].Plan != planDir {
		t.Fatalf("notifications %+v", msgs)
	}
	if n := len(eventsOf(t, run, core.EvNotifySent)); n != 2 {
		t.Errorf("%d notify.sent events", n)
	}
}
