package queue

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// enqScore is enq with a score, a second after the request before it.
func enqScore(t *testing.T, e *env, q *Queue, run, pkg string, est, score int64) string {
	t.Helper()
	e.clock.Advance(time.Second)
	id, err := q.Enqueue(core.LeaseRequest{RunID: run, Project: "proj", Pkg: core.PackageID(pkg), Kind: core.KindPackage,
		Estimate: est, Score: score})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// queued is the waiting packages in the order Snapshot gives them.
func queued(t *testing.T, q *Queue) string {
	t.Helper()
	ls, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	s := ""
	for _, l := range ls {
		if l.State == StateQueued {
			s += string(l.Pkg) + " "
		}
	}
	return s
}

// v2.33 SPEC G4: within a run the highest score starts first; equal scores as they came.
func TestScoreWithinRun(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	low := enqScore(t, e, q, "r1", "low", 6*G, 60)
	high := enqScore(t, e, q, "r1", "high", 6*G, 600)
	same := enqScore(t, e, q, "r1", "same", 6*G, 60)
	if got := queued(t, q); got != "high low same " {
		t.Errorf("order %q", got)
	}
	mustWait(t, q, low, "longest chain first: behind "+high)
	mustWait(t, q, same, "behind "+high)
	mustAdmit(t, q, high)
	mustWait(t, q, same, "first come, first served: behind "+low)
	mustAdmit(t, q, low)
	mustAdmit(t, q, same)
}

// A score never brings a request before an older one of another run, and it takes no place from the run's own
// older request that was before that one.
func TestScoreNotAcrossRuns(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	qa, qb := e.open(t, 100), e.open(t, 200)
	a1 := enqScore(t, e, qa, "runA", "a1", 6*G, 10)
	b1 := enqScore(t, e, qb, "runB", "b1", 6*G, 5)
	a2 := enqScore(t, e, qa, "runA", "a2", 6*G, 20)
	a3 := enqScore(t, e, qa, "runA", "a3", 6*G, 900)
	if got := queued(t, qa); got != "a1 b1 a3 a2 " {
		t.Errorf("order %q", got)
	}
	mustWait(t, qb, b1, "first come, first served: behind "+a1)
	mustAdmit(t, qa, a1)
	mustWait(t, qa, a3, "first come, first served: behind "+b1)
	mustAdmit(t, qb, b1)
	mustWait(t, qa, a2, "longest chain first: behind "+a3)
	mustAdmit(t, qa, a3)
	mustAdmit(t, qa, a2)
}

// Requests without a score are served as they came, and one with a score does not pass them.
func TestNoScoreAsBefore(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	first := enqScore(t, e, q, "r1", "1", 6*G, 0)
	enqScore(t, e, q, "r1", "2", 6*G, 0)
	scored := enqScore(t, e, q, "r1", "3", 6*G, 900)
	if got := queued(t, q); got != "1 2 3 " {
		t.Errorf("order %q", got)
	}
	mustWait(t, q, scored, "first come, first served: behind "+first)
}

// The rule for overtaking stays: a head by score that does not fit is passed for ten minutes, then no more.
func TestScoreOvertaking(t *testing.T) {
	e := newEnv(t, 16*G, 64*G) // free: 10G
	q := e.open(t, 100)
	small := enqScore(t, e, q, "r1", "small", 4*G, 10)
	small2 := enqScore(t, e, q, "r1", "small2", 4*G, 5)
	head := enqScore(t, e, q, "r1", "head", 20*G, 900)
	mustWait(t, q, head, "memory: needs 20G")
	mustAdmit(t, q, small)
	e.clock.Advance(OvertakeLimit)
	mustWait(t, q, small2, "longest chain first: behind "+head+" (r1 head), which has waited 10m0s for memory; nothing passes it now")
}

// Waiting gives a reader of the queue's file the order the queue serves.
func TestWaitingOrder(t *testing.T) {
	l := func(id, run, state string, score int64) core.Lease {
		return core.Lease{ID: id, State: state, LeaseRequest: core.LeaseRequest{RunID: run, Score: score}}
	}
	got := ""
	for _, w := range Waiting([]core.Lease{l("a", "r1", StateQueued, 10), l("b", "r1", StateRunning, 90), l("c", "r1", StateQueued, 30),
		l("d", "r2", StateQueued, 0), l("e", "r1", StateQueued, 99)}) {
		got += w.ID
	}
	if got != "cade" {
		t.Errorf("order %q, want cade", got)
	}
}
