package core

import (
	"testing"
	"time"
)

// Total adds up every session of a package or an integration; Duration stays the last one's.
func TestSessionTotal(t *testing.T) {
	t.Parallel()
	start := func(sec int, pkg PackageID) Event {
		return ev(sec, EvSessionStarted, 1, pkg, SessionStartedData{Kind: "package"})
	}
	exit := func(sec int, pkg PackageID, d time.Duration) Event {
		return ev(sec, EvSessionExited, 1, pkg, SessionExitedData{DurationMS: d.Milliseconds()})
	}
	const m = 60
	for _, c := range []struct {
		name string
		evs  []Event
		pkg  PackageID
		now  int
		want time.Duration
	}{
		{"none", nil, "1.1", 9 * m, 0},
		{"running", []Event{start(m, "1.1")}, "1.1", 3 * m, 2 * time.Minute},
		{"two sessions", []Event{start(m, "1.1"), exit(21*m, "1.1", 20*time.Minute), start(60*m, "1.1"), exit(61*m, "1.1", 15*time.Second)},
			"1.1", 90 * m, 20*time.Minute + 15*time.Second},
		{"the second runs", []Event{start(m, "1.1"), exit(21*m, "1.1", 20*time.Minute), start(60*m, "1.1")}, "1.1", 65 * m, 25 * time.Minute},
		{"an integration runs", []Event{start(m, "batch-1")}, "batch-1", 5 * m, 4 * time.Minute},
		{"an exit of no time", []Event{start(m, "1.1"), exit(m, "1.1", 0)}, "1.1", 90 * m, 0},
		{"finalized without an exit", []Event{start(m, "1.1"), ev(3*m, EvPkgFinalized, 1, "1.1", PkgFinalizedData{Verdict: VerdictFailed})},
			"1.1", 90 * m, 2 * time.Minute},
		{"the run ended without an exit", []Event{start(m, "batch-1"), ev(4*m, EvRunFinished, 0, "", RunFinishedData{Status: RunInterrupted})},
			"batch-1", 90 * m, 3 * time.Minute},
		{"a clock that went back", []Event{start(5*m, "1.1")}, "1.1", 0, 0},
	} {
		st := Fold(append([]Event{started()}, c.evs...))
		var ss SessionState
		if n := IntegrationBatch(c.pkg); n > 0 {
			ss = *st.Batch(n).Integration
		} else {
			ss = st.Pkg(c.pkg).Session
		}
		if got := ss.Total(t0.Add(time.Duration(c.now) * time.Second)); got != c.want {
			t.Errorf("%s: total %v, want %v", c.name, got, c.want)
		}
		if c.name == "two sessions" && (ss.Duration != 15*time.Second || ss.Earlier != 20*time.Minute) {
			t.Errorf("duration %v, earlier %v", ss.Duration, ss.Earlier)
		}
	}
}
