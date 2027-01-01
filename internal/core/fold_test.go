package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// ev builds an event at t0 plus sec seconds.
func ev(sec int, typ string, batch int, pkg PackageID, data any) Event {
	e := NewEvent(typ, data)
	e.Time, e.Batch, e.Pkg = t0.Add(time.Duration(sec)*time.Second), batch, pkg
	return e
}

func started() Event {
	return ev(0, EvRunStarted, 0, "", RunStartedData{
		ID: "wgo-20261204-100000", Project: "wavego", Repo: "/r/wavego", Plan: "docs/v1", Prefix: "wgo",
		Feature: "feat/x", PR: PRBatch, Max: 3, PID: 42, Argv: []string{"wavego", "run"},
		Batches: [][]PackageID{{"1.1", "1.2", "1.3"}, {"2.1"}},
	})
}

func TestFoldRunStarted(t *testing.T) {
	s := Fold([]Event{started()})
	if s.ID != "wgo-20261204-100000" || s.Project != "wavego" || s.Repo != "/r/wavego" || s.Plan != "docs/v1" ||
		s.Prefix != "wgo" || s.Feature != "feat/x" || s.Status != RunRunning {
		t.Fatalf("%+v", s)
	}
	if len(s.Batches) != 2 || s.Batches[0].Status != BatchPending || s.Batches[1].N != 2 ||
		len(s.Batches[0].Packages) != 3 || s.Batches[0].Packages[2].Status != PkgPending {
		t.Fatalf("batches %+v", s.Batches)
	}
}

// TestFoldFullRun walks one run through every event type and checks the state after each step.
func TestFoldFullRun(t *testing.T) {
	usage := Usage{Input: 100, Output: 20, CacheRead: 5, CacheWrite: 7, CostUSD: 0.5,
		ByModel: map[string]Usage{"claude-opus-5-5": {Input: 100, Output: 20, CacheRead: 5, CacheWrite: 7, CostUSD: 0.5}}}
	type step struct {
		e     Event
		check func(t *testing.T, s RunState)
	}
	pkg := func(s RunState, id PackageID) PkgState {
		p := s.Pkg(id)
		if p == nil {
			t.Fatalf("no package %s", id)
		}
		return *p
	}
	steps := []step{
		{started(), nil},
		{ev(1, EvRunPlanReloaded, 0, "", PlanReloadedData{Changed: []string{"1.2"}}), func(t *testing.T, s RunState) {
			if s.Status != RunRunning {
				t.Fatal(s.Status)
			}
		}},
		{ev(2, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2"}, BaseHead: "abc1234", Held: []PackageID{"1.3"}}),
			func(t *testing.T, s RunState) {
				b := s.Batches[0]
				if b.Status != BatchRunning || b.PreHead != "abc1234" || pkg(s, "1.3").Status != PkgHeld || pkg(s, "1.1").Status != PkgPending {
					t.Fatalf("%+v", b)
				}
			}},
		{ev(3, EvPkgQueued, 1, "1.1", PkgQueuedData{Lease: "l1", Estimate: 6 << 30}), func(t *testing.T, s RunState) {
			if p := pkg(s, "1.1"); p.Status != PkgQueued || !p.QueuedAt.Equal(t0.Add(3*time.Second)) {
				t.Fatalf("%+v", p)
			}
		}},
		{ev(4, EvPkgAdmitted, 1, "1.1", PkgAdmittedData{WaitedMS: 1000}), func(t *testing.T, s RunState) {
			if p := pkg(s, "1.1"); p.Status != PkgRunning || !p.StartedAt.Equal(t0.Add(4*time.Second)) {
				t.Fatalf("%+v", p)
			}
		}},
		{ev(5, EvPkgWorktree, 1, "1.1", PkgWorktreeData{Path: "/r/wavego-wgo-1.1", Branch: "wt/wgo/1.1", Created: true}), func(t *testing.T, s RunState) {
			if p := pkg(s, "1.1"); p.Status != PkgRunning || !p.StartedAt.Equal(t0.Add(4*time.Second)) {
				t.Fatalf("%+v", p)
			}
		}},
		{ev(6, EvSessionStarted, 1, "1.1", SessionStartedData{Kind: KindPackage, PID: 7, Model: "claude-opus-5-5", Effort: "low", SessionID: "s-1"}),
			func(t *testing.T, s RunState) {
				if ss := pkg(s, "1.1").Session; ss.SessionID != "s-1" || ss.Model != "claude-opus-5-5" || ss.Effort != "low" {
					t.Fatalf("%+v", ss)
				}
			}},
		{ev(7, EvToolStarted, 1, "1.1", ToolStartedData{ID: "t1", Name: "Bash", Summary: "go test"}), nil},
		{ev(8, EvToolFinished, 1, "1.1", ToolFinishedData{ID: "t1", OK: true, DurationMS: 900}), nil},
		{ev(9, EvCheckFinished, 1, "1.1", CheckFinishedData{Name: "go test", OK: true}), func(t *testing.T, s RunState) {
			if pkg(s, "1.1").Status != PkgRunning {
				t.Fatal("tool and check events changed the state")
			}
		}},
		{ev(10, EvMemPeak, 1, "1.1", MemPeakData{CgroupBytes: 2 << 30, DockerBytes: 1 << 30, Estimate: 6 << 30}), nil},
		{ev(10, EvMemKill, 1, "1.1", MemKillData{Cause: KillCap, Cap: 8 << 30, Process: "validate", N: 1}), nil},
		{ev(11, EvMemPeak, 1, "1.1", MemPeakData{CgroupBytes: 1 << 30}), func(t *testing.T, s RunState) {
			if p := pkg(s, "1.1").Session.PeakBytes; p != 3<<30 {
				t.Fatalf("peak %d", p)
			}
		}},
		{ev(12, EvSessionExited, 1, "1.1", SessionExitedData{Exit: 0, DurationMS: 6000, Turns: 3, Usage: usage}), func(t *testing.T, s RunState) {
			ss := pkg(s, "1.1").Session
			if ss.Duration != 6*time.Second || ss.Usage.Input != 100 || ss.Usage.ByModel["claude-opus-5-5"].CostUSD != 0.5 || ss.SessionID != "s-1" {
				t.Fatalf("%+v", ss)
			}
		}},
		{ev(13, EvPkgFinalized, 1, "1.1", PkgFinalizedData{Verdict: VerdictDone, Commit: "def5678"}), func(t *testing.T, s RunState) {
			if p := pkg(s, "1.1"); p.Status != PkgDone || p.Commit != "def5678" || !p.EndedAt.Equal(t0.Add(13*time.Second)) {
				t.Fatalf("%+v", p)
			}
		}},
		{ev(14, EvPkgQueued, 1, "1.2", PkgQueuedData{}), nil},
		{ev(15, EvSessionStarted, 1, "1.2", SessionStartedData{Kind: KindPackage, SessionID: "s-2"}), nil},
		{ev(16, EvSessionExited, 1, "1.2", SessionExitedData{Exit: 1, Timeout: "idle", Usage: usage}), nil},
		{ev(17, EvPkgFinalized, 1, "1.2", PkgFinalizedData{Verdict: VerdictLeft, Stage: StageTimeout, Reason: "idle 20m"}), func(t *testing.T, s RunState) {
			if p := pkg(s, "1.2"); p.Status != PkgLeft || p.Stage != StageTimeout || p.Reason != "idle 20m" || p.Session.Timeout != "idle" {
				t.Fatalf("%+v", p)
			}
		}},
		{ev(18, EvMainStrays, 1, "1.2", MainStraysData{Files: []string{"x"}}), nil},
		{ev(19, EvIntegrationStarted, 1, "", IntegrationStartedData{PreHead: "abc1235"}), func(t *testing.T, s RunState) {
			if b := s.Batches[0]; b.Status != BatchIntegrating || b.PreHead != "abc1235" {
				t.Fatalf("%+v", b)
			}
		}},
		{ev(20, EvSessionStarted, 1, "batch-1", SessionStartedData{Kind: KindIntegration, SessionID: "s-i", Model: "m-i"}), func(t *testing.T, s RunState) {
			b := s.Batches[0]
			if b.Integration == nil || b.Integration.SessionID != "s-i" || len(b.Packages) != 3 {
				t.Fatalf("%+v", b)
			}
		}},
		{ev(21, EvMemPeak, 1, "batch-1", MemPeakData{CgroupBytes: 5}), nil},
		{ev(22, EvSessionExited, 1, "batch-1", SessionExitedData{DurationMS: 1000, Usage: usage}), func(t *testing.T, s RunState) {
			if in := s.Batches[0].Integration; in.PeakBytes != 5 || in.Duration != time.Second || in.Usage.Output != 20 {
				t.Fatalf("%+v", in)
			}
		}},
		{ev(23, EvIntegrationFinished, 1, "", IntegrationFinishedData{OK: true, Head: "fff0001"}), func(t *testing.T, s RunState) {
			if b := s.Batches[0]; b.Head != "fff0001" || b.Status != BatchIntegrating {
				t.Fatalf("%+v", b)
			}
		}},
		{ev(24, EvBatchFinished, 1, "", BatchFinishedData{OK: true}), func(t *testing.T, s RunState) {
			if s.Batches[0].Status != BatchDone {
				t.Fatal(s.Batches[0].Status)
			}
		}},
		{ev(25, EvPushDone, 1, "", PushDoneData{Branch: "feat/x", Head: "fff0001"}), nil},
		{ev(26, EvPROpened, 1, "", PROpenedData{Mode: PRBatch, URL: "u", Copilot: "requested"}), nil},
		{ev(27, EvWarning, 0, "", WarningData{Text: "effort not supported"}), nil},
		{ev(28, EvBatchStarted, 2, "", BatchStartedData{Packages: []PackageID{"2.1"}, BaseHead: "fff0001"}), nil},
		{ev(29, EvPkgQueued, 2, "2.1", PkgQueuedData{}), nil},
		{ev(30, EvRunDraining, 0, "", ByData{By: "signal"}), func(t *testing.T, s RunState) {
			if s.Status != RunDraining {
				t.Fatal(s.Status)
			}
		}},
		{ev(31, EvRunStopping, 0, "", ByData{By: "signal"}), func(t *testing.T, s RunState) {
			if s.Status != RunDraining {
				t.Fatal(s.Status)
			}
		}},
		{ev(32, EvRunFinished, 0, "", RunFinishedData{Status: RunInterrupted, Reason: "signal"}), func(t *testing.T, s RunState) {
			if s.Status != RunInterrupted || s.Reason != "signal" {
				t.Fatalf("%s %s", s.Status, s.Reason)
			}
			p := pkg(s, "2.1")
			if p.Status != PkgInterrupted || !p.EndedAt.Equal(t0.Add(32*time.Second)) {
				t.Fatalf("%+v", p)
			}
			if pkg(s, "1.1").Status != PkgDone || pkg(s, "1.3").Status != PkgHeld {
				t.Fatal("finished packages changed")
			}
			if u := s.Usage(); u.Input != 300 || u.CostUSD != 1.5 || u.ByModel["claude-opus-5-5"].Input != 300 {
				t.Fatalf("usage %+v", u)
			}
		}},
		{ev(33, EvPurgeDone, 0, "", PurgeDoneData{Files: 3}), nil},
		{ev(34, EvRunRolledBack, 1, "", RunRolledBackData{From: "fff0001", To: "abc1234"}), func(t *testing.T, s RunState) {
			if pkg(s, "1.1").Status != PkgDone {
				t.Fatal("a rollback changed a package of a run with batches")
			}
		}},
	}
	seen := map[string]bool{}
	var events []Event
	for i, st := range steps {
		events = append(events, st.e)
		seen[st.e.Type] = true
		if st.check != nil {
			t.Run(st.e.Type, func(t *testing.T) {
				_ = i
				st.check(t, Fold(events))
			})
		}
	}
	for _, typ := range EventTypes {
		if !seen[typ] && !v12Events[typ] {
			t.Errorf("event type %s not covered", typ)
		}
	}
}

// TestFoldIgnoresPurgeDone shows that purge.done changes nothing in the folded state.
func TestFoldIgnoresPurgeDone(t *testing.T) {
	base := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2", "1.3"}, BaseHead: "a"}),
		ev(2, EvPkgFinalized, 1, "1.1", PkgFinalizedData{Verdict: VerdictDone, Commit: "c1"}),
		ev(3, EvBatchFinished, 1, "", BatchFinishedData{OK: true}),
	}
	end := ev(5, EvRunFinished, 0, "", RunFinishedData{Status: RunFinished})
	purge := ev(4, EvPurgeDone, 0, "", PurgeDoneData{
		PlanCommit: "p1", PlanArchive: "/h/runs/x/plan", Branches: []string{"wt/wgo/1.1"},
		Files: 7, Bytes: 4096, Warnings: []string{"kept wt/wgo/1.2"},
	})
	without := Fold(append(append([]Event{}, base...), end))
	with := Fold(append(append([]Event{}, base...), purge, end))
	if !reflect.DeepEqual(with, without) {
		t.Fatalf("purge.done changed the state:\n%+v\n%+v", with, without)
	}
	var d PurgeDoneData
	if err := purge.Decode(&d); err != nil || d.Files != 7 || d.Bytes != 4096 || len(d.Branches) != 1 {
		t.Fatalf("%v %+v", err, d)
	}
	for _, k := range []string{`"plan_commit"`, `"plan_archive"`, `"branches"`, `"files"`, `"bytes"`, `"warnings"`} {
		if !strings.Contains(string(purge.Data), k) {
			t.Errorf("purge.done data lacks %s: %s", k, purge.Data)
		}
	}
}

func TestFoldStatuses(t *testing.T) {
	base := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2", "1.3"}, BaseHead: "a"})}
	cases := []struct {
		name      string
		extra     []Event
		run       string
		batch     string
		pkgStatus map[PackageID]string
	}{
		{"running", nil, RunRunning, BatchRunning, map[PackageID]string{"1.1": PkgPending}},
		{"failed package", []Event{
			ev(2, EvPkgFinalized, 1, "1.1", PkgFinalizedData{Verdict: VerdictFailed, Stage: StageVerify}),
			ev(3, EvPkgFinalized, 1, "1.2", PkgFinalizedData{Verdict: VerdictInterrupted}),
			ev(4, EvBatchFinished, 1, "", BatchFinishedData{OK: false}),
			ev(5, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped, Reason: "1.1 failed"}),
		}, RunStopped, BatchFailed, map[PackageID]string{"1.1": PkgFailed, "1.2": PkgInterrupted, "1.3": PkgPending}},
		{"integration failed", []Event{
			ev(2, EvIntegrationStarted, 1, "", IntegrationStartedData{PreHead: "a"}),
			ev(3, EvIntegrationFinished, 1, "", IntegrationFinishedData{OK: false, Stage: StageIntegration}),
		}, RunRunning, BatchFailed, nil},
		{"finished", []Event{
			ev(2, EvPkgQueued, 1, "1.1", nil),
			ev(3, EvBatchFinished, 1, "", BatchFinishedData{OK: true}),
			ev(4, EvRunFinished, 0, "", RunFinishedData{Status: RunFinished}),
		}, RunFinished, BatchDone, map[PackageID]string{"1.1": PkgQueued}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := Fold(append(append([]Event{}, base...), c.extra...))
			if s.Status != c.run || s.Batches[0].Status != c.batch || s.Batches[1].Status != BatchPending {
				t.Fatalf("run %s batch %s %s", s.Status, s.Batches[0].Status, s.Batches[1].Status)
			}
			for id, want := range c.pkgStatus {
				if got := s.Pkg(id).Status; got != want {
					t.Errorf("%s: %s, want %s", id, got, want)
				}
			}
		})
	}
}

func TestFoldRobust(t *testing.T) {
	// No run.started, unknown batch and package, bad data, unknown type: no panic, sensible growth.
	bad := Event{Type: EvPkgFinalized, Batch: 1, Pkg: "9.9", Data: json.RawMessage(`{"verdict": 3}`)}
	s := Fold([]Event{
		bad,
		{Type: "something.new"},
		ev(1, EvPkgFinalized, 3, "3.1", PkgFinalizedData{Verdict: VerdictDone}),
		ev(2, EvSessionStarted, 0, "batch-x", SessionStartedData{}),
		ev(3, EvBatchStarted, 0, "", BatchStartedData{}),
		ev(4, EvPkgQueued, 0, "", nil),
	})
	if len(s.Batches) != 3 || s.Batches[2].Packages[0].Status != PkgDone || s.Batches[0].Status != BatchPending {
		t.Fatalf("%+v", s.Batches)
	}
	if s.Pkg("9.9") != nil {
		t.Fatal("bad data created a package")
	}
	if Fold(nil).Status != "" {
		t.Fatal("empty fold has a status")
	}
}

func TestFoldResumeAddsUsage(t *testing.T) {
	u := Usage{Input: 10}
	s := Fold([]Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1"}}),
		ev(2, EvSessionStarted, 1, "1.1", SessionStartedData{SessionID: "s"}),
		ev(3, EvSessionExited, 1, "1.1", SessionExitedData{Exit: 1, Usage: u}),
		ev(4, EvPkgFinalized, 1, "1.1", PkgFinalizedData{Verdict: VerdictLeft}),
		ev(5, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped}),
		ev(6, EvRunStarted, 0, "", RunStartedData{ID: "wgo-20261204-100000", Batches: [][]PackageID{{"1.1"}}}),
		ev(7, EvPkgQueued, 1, "1.1", nil),
		ev(8, EvSessionStarted, 1, "1.1", SessionStartedData{SessionID: "s", Resumed: true}),
		ev(9, EvSessionExited, 1, "1.1", SessionExitedData{Usage: u}),
	})
	p := s.Pkg("1.1")
	if s.Status != RunRunning || p.Status != PkgRunning || p.Session.Usage.Input != 20 || p.Stage != "" {
		t.Fatalf("%s %+v", s.Status, p)
	}
}

func TestEventJSON(t *testing.T) {
	e := ev(0, EvWarning, 2, "1.1", WarningData{Text: "hi"})
	e.Seq, e.Time = 7, time.Date(2026, 12, 4, 11, 0, 0, 5e6, time.FixedZone("CET", 3600))
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"seq":7,"ts":"2026-12-04T10:00:00.005Z","type":"warning","batch":2,"pkg":"1.1","data":{"text":"hi"}}`
	if string(b) != want {
		t.Fatalf("%s\nwant %s", b, want)
	}
	var back Event
	if err := json.Unmarshal(b, &back); err != nil || !back.Time.Equal(e.Time) || back.Seq != 7 || back.Pkg != "1.1" {
		t.Fatalf("%v %+v", err, back)
	}
	var d WarningData
	if back.Decode(&d) != nil || d.Text != "hi" {
		t.Fatal(d)
	}
	if strings.Contains(string(mustJSON(t, Event{Type: "x"})), "batch") {
		t.Fatal("zero batch not omitted")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// v12Events are the event types of v1.2, covered by the tests below rather than the full run above.
var v12Events = map[string]bool{EvRunWaiting: true, EvRunCancelled: true, EvSessionRateLimited: true, EvQueuePaused: true,
	EvMemPressure: true, EvNotifySent: true, // and the v1.3 ones, covered in fold_v13_test.go
	EvServicesExtra: true, EvLandRead: true, EvLandPushed: true, EvLandReplied: true, EvLandCI: true,
	EvLandMerged:      true, // and the v1.4 ones, covered in fold_v14_test.go
	EvSettingsChanged: true} // and the v1.5 one, covered in contracts_v15_test.go

func TestFoldWaitingThenRunning(t *testing.T) {
	events := []Event{started(),
		ev(1, EvRunWaiting, 0, "", RunWaitingData{After: "wgo-20261204-090000", Branch: "feat/demo"})}
	s := Fold(events)
	if s.Status != RunWaiting || s.After != "wgo-20261204-090000" || s.AfterBranch != "feat/demo" {
		t.Fatalf("%s %q %q", s.Status, s.After, s.AfterBranch)
	}
	if p := s.Pkg("1.1"); p == nil || p.Status != PkgPending {
		t.Fatalf("%+v", p)
	}
	events = append(events, ev(2, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1"}, BaseHead: "a"}))
	if s := Fold(events); s.Status != RunRunning || s.Batches[0].Status != BatchRunning {
		t.Fatalf("after batch.started: %s %s", s.Status, s.Batches[0].Status)
	}
	// run.waiting before run.started: run.started makes it running.
	if s := Fold([]Event{events[1]}); s.Status != RunWaiting {
		t.Fatal(s.Status)
	}
	if s := Fold([]Event{events[1], started()}); s.Status != RunRunning {
		t.Fatal(s.Status)
	}
	// A stop while waiting drains it.
	if s := Fold(append(events[:2:2], ev(3, EvRunStopping, 0, "", ByData{By: "stop"}))); s.Status != RunDraining {
		t.Fatal(s.Status)
	}
}

func TestFoldCancelled(t *testing.T) {
	s := Fold([]Event{started(),
		ev(1, EvRunWaiting, 0, "", RunWaitingData{After: "wgo-1", Branch: "feat/demo"}),
		ev(2, EvRunCancelled, 0, "", RunCancelledData{Reason: "run wgo-1 stopped"})})
	if s.Status != RunCancelled || s.Reason != "run wgo-1 stopped" {
		t.Fatalf("%s %q", s.Status, s.Reason)
	}
	if p := s.Pkg("1.1"); p.Status != PkgPending {
		t.Fatalf("%+v", p)
	}
}

func TestFoldRateLimited(t *testing.T) {
	events := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2"}, BaseHead: "a"}),
		ev(2, EvPkgAdmitted, 1, "1.1", PkgAdmittedData{}),
		ev(3, EvSessionStarted, 1, "1.1", SessionStartedData{Kind: KindPackage, SessionID: "s-1",
			Argv: []string{"claude", "-p", PromptPlaceholder}, StrictMCP: true}),
		ev(4, EvSessionRateLimited, 1, "1.1", SessionRateLimitedData{ResetsAt: "2026-12-04T11:00:00Z", Message: "limit"}),
		ev(5, EvQueuePaused, 0, "", QueuePausedData{Until: "2026-12-04T11:00:00Z", Reason: "rate limit"}),
		ev(6, EvSessionExited, 1, "1.1", SessionExitedData{Exit: 1, RateLimited: true, Usage: Usage{Input: 10}}),
	}
	s := Fold(events)
	p := s.Pkg("1.1")
	if p.Status != PkgQueued || p.Stage != "" || !p.QueuedAt.Equal(t0.Add(6*time.Second)) || p.RateLimited != 1 {
		t.Fatalf("first limit: %+v", p)
	}
	if s.Status != RunRunning || s.Batches[0].Status != BatchRunning {
		t.Fatalf("run %s batch %s", s.Status, s.Batches[0].Status)
	}
	events = append(events,
		ev(7, EvPkgAdmitted, 1, "1.1", PkgAdmittedData{}),
		ev(8, EvSessionStarted, 1, "1.1", SessionStartedData{Kind: KindPackage, SessionID: "s-1", Resumed: true}))
	if s := Fold(events); s.Pkg("1.1").Status != PkgRunning {
		t.Fatalf("resumed: %+v", s.Pkg("1.1"))
	}
	events = append(events, ev(9, EvSessionExited, 1, "1.1", SessionExitedData{Exit: 1, RateLimited: true, Usage: Usage{Input: 5}}))
	s = Fold(events)
	p = s.Pkg("1.1")
	if p.Status != PkgFailed || p.Stage != StageRateLimit || p.Reason == "" || !p.EndedAt.Equal(t0.Add(9*time.Second)) {
		t.Fatalf("second limit: %+v", p)
	}
	if p.Session.Usage.Input != 15 {
		t.Fatalf("usage %+v", p.Session.Usage)
	}
	// The other package is untouched, and an ordinary failed exit does not count as a limit.
	if s.Pkg("1.2").Status != PkgPending {
		t.Fatal(s.Pkg("1.2").Status)
	}
	other := Fold([]Event{started(), ev(1, EvSessionExited, 1, "1.2", SessionExitedData{Exit: 1})})
	if p := other.Pkg("1.2"); p.RateLimited != 0 || p.Status == PkgQueued || p.Status == PkgFailed {
		t.Fatalf("%+v", p)
	}
}

func TestV12EventData(t *testing.T) {
	e := NewEvent(EvSessionStarted, SessionStartedData{Argv: []string{"claude", PromptPlaceholder}, StrictMCP: true})
	var sd SessionStartedData
	if err := e.Decode(&sd); err != nil || !reflect.DeepEqual(sd.Argv, []string{"claude", "<prompt>"}) || !sd.StrictMCP ||
		!strings.Contains(string(e.Data), `"strict_mcp":true`) {
		t.Fatal(string(e.Data), err)
	}
	for _, c := range []struct {
		v    any
		want string
	}{
		{SessionRateLimitedData{ResetsAt: "", Message: "m"}, `{"resets_at":"","message":"m"}`},
		{QueuePausedData{Until: "u", Reason: "r"}, `{"until":"u","reason":"r"}`},
		{RunWaitingData{After: "a", Branch: "b"}, `{"after":"a","branch":"b"}`},
		{RunCancelledData{Reason: "r"}, `{"reason":"r"}`},
	} {
		if b, _ := json.Marshal(c.v); string(b) != c.want {
			t.Errorf("%s, want %s", b, c.want)
		}
	}
	if b, _ := json.Marshal(SessionExitedData{RateLimited: true}); !strings.Contains(string(b), `"rate_limited":true`) {
		t.Fatal(string(b))
	}
}
