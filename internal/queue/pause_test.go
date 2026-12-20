package queue

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestPauseHoldsAdmission(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	running := enq(t, q, "r1", "1.1", 4*G, 0)
	mustAdmit(t, q, running)

	if _, _, ok := q.Paused(); ok {
		t.Fatal("a new queue is paused")
	}
	until := t0.Add(15 * time.Minute)
	if err := q.Pause(until, "rate limit"); err != nil {
		t.Fatal(err)
	}
	if u, r, ok := q.Paused(); !ok || !u.Equal(until) || r != "rate limit" {
		t.Fatalf("Paused = %v %q %v", u, r, ok)
	}
	a := enq(t, q, "r1", "1.2", 4*G, 0)
	b := enq(t, q, "r2", "1.1", 4*G, 0)
	want := "paused until " + until.Format(time.RFC3339) + ": rate limit"
	if got := mustWait(t, q, a, "paused until"); got != want {
		t.Fatalf("reason %q; want %q", got, want)
	}
	mustWait(t, q, b, want)

	// The running lease is untouched: still running, and TryAdmit on it still answers yes.
	mustAdmit(t, q, running)
	leases, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if leases[0].ID != running || leases[0].State != StateRunning {
		t.Fatalf("running lease changed: %+v", leases[0])
	}
	if leases[1].Reason != want {
		t.Fatalf("waiting lease shows %q; want %q", leases[1].Reason, want)
	}
	if st := readFile(t, e.home); st.Pause == nil || !st.Pause.Until.Equal(until) {
		t.Fatalf("queue.json pause = %+v", st.Pause)
	}

	// The pause ends by time; admission continues in the old order.
	e.clock.Advance(14 * time.Minute)
	mustWait(t, q, b, "paused until")
	e.clock.Advance(time.Minute)
	mustWait(t, q, b, "first come, first served: behind "+a)
	mustAdmit(t, q, a)
	mustAdmit(t, q, b)
	if _, _, ok := q.Paused(); ok {
		t.Fatal("still paused after its end")
	}
	if st := readFile(t, e.home); st.Pause != nil {
		t.Fatalf("an ended pause stays in queue.json: %+v", st.Pause)
	}
}

func TestPauseOnlyExtends(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	long := t0.Add(time.Hour)
	if err := q.Pause(long, "first"); err != nil {
		t.Fatal(err)
	}
	if err := q.Pause(t0.Add(15*time.Minute), "shorter"); err != nil {
		t.Fatal(err)
	}
	if u, r, ok := q.Paused(); !ok || !u.Equal(long) || r != "first" {
		t.Fatalf("a shorter pause changed it: %v %q %v", u, r, ok)
	}
	if err := q.Pause(t0.Add(-time.Minute), "past"); err != nil {
		t.Fatal(err)
	}
	if u, _, _ := q.Paused(); !u.Equal(long) {
		t.Fatalf("a pause in the past changed it: %v", u)
	}
	longer := t0.Add(2 * time.Hour)
	if err := q.Pause(longer, "second"); err != nil {
		t.Fatal(err)
	}
	if u, r, ok := q.Paused(); !ok || !u.Equal(longer) || r != "second" {
		t.Fatalf("a longer pause did not extend: %v %q %v", u, r, ok)
	}
	// A pause in the past on a queue that is not paused records nothing.
	e.clock.Advance(3 * time.Hour)
	if err := q.Pause(t0, "old"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := q.Paused(); ok {
		t.Fatal("paused by a time in the past")
	}
}

func TestPauseSeenByAnotherProcess(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q1 := e.open(t, 100)
	q2 := e.open(t, 200)
	until := t0.Add(10 * time.Minute)
	if err := q1.Pause(until, "limit seen by run r1"); err != nil {
		t.Fatal(err)
	}
	if u, r, ok := q2.Paused(); !ok || !u.Equal(until) || r != "limit seen by run r1" {
		t.Fatalf("other queue sees %v %q %v", u, r, ok)
	}
	id := enq(t, q2, "r2", "1.1", 4*G, 0)
	mustWait(t, q2, id, "paused until")
	e.clock.Advance(10 * time.Minute)
	mustAdmit(t, q2, id)
}

func TestPauseHoldsForcedRequests(t *testing.T) {
	e := newEnv(t, 8*G, 64*G)
	q := e.open(t, 100)
	if err := q.Pause(t0.Add(time.Minute), "rate limit"); err != nil {
		t.Fatal(err)
	}
	id, err := q.Enqueue(core.LeaseRequest{RunID: "r1", Project: "proj", Pkg: "1.1", Kind: core.KindPackage, Estimate: 32 * G, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if r := mustWait(t, q, id, "paused until"); !strings.HasSuffix(r, ": rate limit") {
		t.Fatalf("reason %q", r)
	}
	e.clock.Advance(time.Minute)
	mustAdmit(t, q, id)
}
