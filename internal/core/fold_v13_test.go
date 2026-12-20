package core

import "testing"

// TestFoldPressureRequeuesTwiceThenOOM shows that a session stopped by the pressure guard puts its package
// back in the queue twice and fails it with stage oom the third time.
func TestFoldPressureRequeuesTwiceThenOOM(t *testing.T) {
	events := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2"}, BaseHead: "a"})}
	sec := 2
	stop := func() RunState {
		events = append(events,
			ev(sec, EvPkgQueued, 1, "1.1", PkgQueuedData{}),
			ev(sec+1, EvSessionStarted, 1, "1.1", SessionStartedData{Kind: KindPackage, Capped: true, Measured: MeasuredCgroup, Scope: "s"}),
			ev(sec+2, EvMemPressure, 0, "", MemPressureData{Available: 1 << 30, Floor: 2 << 30, StoppedPkg: "1.1", StoppedBytes: 5 << 30}),
			ev(sec+3, EvSessionExited, 1, "1.1", SessionExitedData{Signal: "SIGTERM", Pressure: true}))
		sec += 4
		return Fold(events)
	}
	for i := 1; i <= 2; i++ {
		s := stop()
		p := s.Pkg("1.1")
		if p.Status != PkgQueued || p.Pressure != i || p.Stage != "" || !p.EndedAt.IsZero() {
			t.Fatalf("stop %d: %+v", i, p)
		}
		if s.Outcome.PressureStops != i {
			t.Fatalf("stop %d: outcome %+v", i, s.Outcome)
		}
	}
	s := stop()
	p := s.Pkg("1.1")
	if p.Status != PkgFailed || p.Stage != StageOOM || p.Pressure != 3 || p.Reason == "" || p.EndedAt.IsZero() {
		t.Fatalf("third stop: %+v", p)
	}
	if !p.Capped || p.Measured != MeasuredCgroup {
		t.Fatalf("capped %v measured %q", p.Capped, p.Measured)
	}
	if s.Pkg("1.2").Pressure != 0 {
		t.Fatal("another package counted")
	}
	// A session that was not stopped by the guard does not count.
	events = append(events, ev(sec, EvSessionExited, 1, "1.2", SessionExitedData{Exit: 1}))
	if n := Fold(events).Outcome.PressureStops; n != 3 {
		t.Fatalf("pressure stops %d", n)
	}
}

// TestFoldOutcome shows that Outcome counts resumes, failed integrations, rate-limit pauses, pressure stops
// and uncapped sessions, and keeps the pull request's address.
func TestFoldOutcome(t *testing.T) {
	st := started()
	var d RunStartedData
	_ = st.Decode(&d)
	d.Budget = 25
	st = ev(0, EvRunStarted, 0, "", d)
	events := []Event{st,
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2", "1.3"}, BaseHead: "a"}),
		// capped
		ev(2, EvSessionStarted, 1, "1.1", SessionStartedData{Kind: KindPackage, Scope: "u1", Capped: true, Measured: MeasuredCgroup}),
		// uncapped, measured by its tree
		ev(3, EvSessionStarted, 1, "1.2", SessionStartedData{Kind: KindPackage, Measured: MeasuredTree}),
		// a v1.2 event with a scope and no capped field: capped
		ev(4, EvSessionStarted, 1, "1.3", map[string]any{"kind": "package", "scope": "u3"}),
		ev(5, EvSessionExited, 1, "1.2", SessionExitedData{RateLimited: true}),
		ev(6, EvQueuePaused, 0, "", QueuePausedData{Until: "2026-12-04T11:00:00Z", Reason: "rate limit"}),
		ev(7, EvSessionStarted, 1, "1.2", SessionStartedData{Kind: KindPackage, Resumed: true, Measured: MeasuredTree}),
		ev(8, EvSessionExited, 1, "1.1", SessionExitedData{Pressure: true}),
		ev(9, EvSessionStarted, 1, "1.1", SessionStartedData{Kind: KindPackage, Resumed: true, Scope: "u4", Capped: true, Measured: MeasuredCgroup}),
		ev(10, EvIntegrationStarted, 1, "", IntegrationStartedData{PreHead: "a"}),
		ev(11, EvSessionStarted, 1, IntegrationPkg(1), SessionStartedData{Kind: KindIntegration, Measured: MeasuredTree}),
		ev(12, EvIntegrationFinished, 1, "", IntegrationFinishedData{OK: false, Stage: StageIntegration}),
		ev(13, EvIntegrationFinished, 1, "", IntegrationFinishedData{OK: false, Stage: StageIntegration}),
		ev(14, EvQueuePaused, 0, "", QueuePausedData{Until: "2026-12-04T12:00:00Z", Reason: "rate limit"}),
		ev(15, EvPROpened, 1, "", PROpenedData{Mode: PRPlan, URL: "https://example.com/pr/1"}),
		ev(16, EvNotifySent, 0, "", NotifySentData{Kind: NotifyDesktop, OK: true}),
		ev(17, EvRunDraining, 0, "", ByData{By: "budget"}),
	}
	s := Fold(events)
	want := Outcome{Resumes: 2, FailedIntegrations: 2, RateLimitPauses: 2, PressureStops: 1, Uncapped: 3,
		PRURL: "https://example.com/pr/1"}
	if s.Outcome != want {
		t.Fatalf("outcome %+v, want %+v", s.Outcome, want)
	}
	if s.Budget != 25 || s.Status != RunDraining {
		t.Fatalf("budget %v status %s", s.Budget, s.Status)
	}
	if p := s.Pkg("1.2"); p.Capped || p.Measured != MeasuredTree {
		t.Fatalf("1.2 %+v", p)
	}
	if p := s.Pkg("1.3"); !p.Capped {
		t.Fatalf("1.3 %+v", p)
	}
	// notify.sent and mem.pressure carry no state.
	without := Fold(append(append([]Event{}, events[:16]...), events[17]))
	if without.Outcome != s.Outcome || without.Status != s.Status {
		t.Fatal("notify.sent changed the state")
	}
}
