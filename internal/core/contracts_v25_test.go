package core

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

func init() { v12Events[EvPkgCheckpoint] = true }

// TestV25Contracts: pkg.checkpoint is listed once, the new stages and progress kinds have their words, and the
// unreadable report has its error.
func TestV25Contracts(t *testing.T) {
	n := 0
	for _, e := range EventTypes {
		if e == EvPkgCheckpoint {
			n++
		}
	}
	if n != 1 || EvPkgCheckpoint != "pkg.checkpoint" || slices.Contains(EventTypes, "session.progress") {
		t.Fatalf("pkg.checkpoint listed %d times", n)
	}
	if StageStalled != "stalled" || StageCeiling != "ceiling" || StageReport != "report" || StageStopped != "stopped" {
		t.Fatal("stages")
	}
	if ProgressOutput != "output" || ProgressCPU != "cpu" || ProgressFiles != "files" || ProgressCommit != "commit" {
		t.Fatal("progress kinds")
	}
	if ErrReportUnreadable == nil || errors.Is(ErrReportUnreadable, ErrNotImplemented) {
		t.Fatal("ErrReportUnreadable")
	}
	b, _ := json.Marshal(PkgCheckpointData{Pkg: "1.2", Commit: "abc1234", Reason: StageStalled, Files: []string{"a.go"}})
	if string(b) != `{"pkg":"1.2","commit":"abc1234","reason":"stalled","files":["a.go"]}` {
		t.Fatalf("%s", b)
	}
}

// TestV25OldSessionExited: a session.exited line of v2.4 reads as before, with no stall reason, and a new one
// carries it.
func TestV25OldSessionExited(t *testing.T) {
	old := `{"seq":9,"ts":"2026-12-08T10:00:05.000Z","type":"session.exited","batch":1,"pkg":"1.1",` +
		`"data":{"exit":0,"signal":"","oom":false,"timeout":"idle","duration_ms":1200000,"turns":4,"error":"idle: no output for 20m",` +
		`"terminal_reason":"","usage":{},"rate_limited":false,"pressure":false,"idle_reason":"Bash: sleep 9999"}}`
	var e Event
	if err := json.Unmarshal([]byte(old), &e); err != nil {
		t.Fatal(err)
	}
	var d SessionExitedData
	if err := e.Decode(&d); err != nil || d.Timeout != "idle" || d.IdleReason != "Bash: sleep 9999" || d.StallReason != "" {
		t.Fatalf("%+v %v", d, err)
	}
	b, _ := json.Marshal(SessionExitedData{Timeout: "ceiling"})
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["stall_reason"]; ok {
		t.Fatalf("an empty stall reason is written: %s", b)
	}
	b, _ = json.Marshal(SessionExitedData{Timeout: "stall", StallReason: "stalled: no output, no CPU and no file change for 15m"})
	d = SessionExitedData{}
	if json.Unmarshal(b, &d) != nil || d.StallReason != "stalled: no output, no CPU and no file change for 15m" {
		t.Fatalf("%s", b)
	}
}

// TestV25FoldCheckpointAndProgress: pkg.checkpoint keeps its commit on the package; SetProgress keeps the
// newest progress and folding the same events without it gives the state of v2.4.
func TestV25FoldCheckpointAndProgress(t *testing.T) {
	evs := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2", "1.3"}, BaseHead: "a"}),
		ev(2, EvPkgFinalized, 1, "1.1", PkgFinalizedData{Verdict: VerdictDone, Commit: "c1"}),
	}
	before := Fold(evs)
	cp := ev(3, EvPkgCheckpoint, 1, "1.2", PkgCheckpointData{Pkg: "1.2", Commit: "w1", Reason: StageCeiling, Files: []string{"x"}})
	after := Fold(append(append([]Event{}, evs...), cp))
	if after.Pkg("1.2").Checkpoint != "w1" || before.Pkg("1.2").Checkpoint != "" {
		t.Fatalf("checkpoint %q", after.Pkg("1.2").Checkpoint)
	}
	after.Pkg("1.2").Checkpoint = ""
	if !foldEqual(before, after) {
		t.Fatal("pkg.checkpoint changed more than the checkpoint")
	}
	at := t0.Add(time.Minute)
	before.SetProgress("1.3", Progress{At: at, Kind: ProgressCPU})
	before.SetProgress("1.3", Progress{At: at.Add(-time.Second), Kind: ProgressOutput}) // older: ignored
	before.SetProgress("9.9", Progress{At: at, Kind: ProgressFiles})                    // unknown: ignored
	if p := before.Pkg("1.3").Progress; !p.At.Equal(at) || p.Kind != ProgressCPU {
		t.Fatalf("progress %+v", p)
	}
	before.SetProgress("1.3", Progress{At: at.Add(time.Second), Kind: ProgressCommit})
	if p := before.Pkg("1.3").Progress; p.Kind != ProgressCommit {
		t.Fatalf("progress %+v", p)
	}
}
