package queue

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// hold takes an admitted lease of kind for pkg of run through a Leaser on q.
func hold(t *testing.T, e *env, q *Queue, run, pkg, kind string) *Held {
	t.Helper()
	l := &Leaser{Q: q, Project: "proj", RunMax: 3, Clock: e.clock}
	h, err := l.Acquire(context.Background(), run, pkg, kind, core.ClassStack)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Release(0) })
	return h.(*Held)
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// stopsIn counts the leases of queue.json that carry a stop request.
func stopsIn(t *testing.T, q *Queue) int {
	t.Helper()
	n := 0
	if err := q.with(func(st *state) (bool, error) {
		for _, l := range st.Leases {
			if l.Stop != nil {
				n++
			}
		}
		return false, nil
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// Pressure seen by owner A stops owner B's younger session: A's guard writes the request, and B takes it at
// its next poll; A's own older session is left running.
func TestGuardStopsOtherOwnersYoungerSession(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	qa, qb := e.open(t, 100), e.open(t, 200)
	ha := hold(t, e, qa, "run-a", "1.1", core.KindPackage)
	e.clock.Advance(time.Minute)
	hb := hold(t, e, qb, "land-b", "pr-4", core.KindLand)
	stopA, stopB := ha.Stopped(), hb.Stopped() // both owners watch for requests
	waitFor(t, "both owners to poll", func() bool { return e.clock.Waiters() == 2 })

	a, ok, err := Pick(qa, "run-a")
	if err != nil || !ok || a.Lease != hb.ID() || a.Owner != 200 || a.Run != "land-b" || a.Kind != core.KindLand {
		t.Fatalf("picked %+v %v %v", a, ok, err)
	}
	if by, ok, _ := qb.StopRequested(hb.ID()); !ok || by != "run-a" {
		t.Fatalf("request %q %v", by, ok)
	}
	if isClosed(stopB) {
		t.Fatal("B stopped before its poll")
	}
	e.clock.Advance(AdmitPoll)
	waitFor(t, "B to take the request", func() bool { return isClosed(stopB) })
	if hb.By() != "run-a" {
		t.Fatalf("by %q", hb.By())
	}
	if isClosed(stopA) {
		t.Fatal("A's older session was stopped too")
	}
	if _, ok, _ := qb.StopRequested(hb.ID()); ok {
		t.Fatal("the request is still open after B took it")
	}
	// While B's session ends, no other guard chooses.
	if _, ok, err := Pick(qb, "land-b"); ok || err != nil {
		t.Fatalf("a second stop while the first ends: %v %v", ok, err)
	}
	hb.Release(0)
	if a, ok, err := Pick(qb, "land-b"); !ok || err != nil || a.Lease != ha.ID() {
		t.Fatalf("after B ended: %+v %v %v", a, ok, err)
	}
}

// An integration is never chosen, though it is the youngest.
func TestGuardNeverChoosesIntegration(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	pkg := hold(t, e, q, "run-a", "1.1", core.KindPackage)
	e.clock.Advance(time.Minute)
	hold(t, e, q, "run-a", "batch-1", core.KindIntegration)
	a, ok, err := Pick(q, "run-a")
	if err != nil || !ok || a.Lease != pkg.ID() {
		t.Fatalf("picked %+v %v %v", a, ok, err)
	}

	e2 := newEnv(t, 64*G, 64*G)
	q2 := e2.open(t, 100)
	hold(t, e2, q2, "run-a", "batch-1", core.KindIntegration)
	if a, ok, err := Pick(q2, "run-a"); ok || err != nil {
		t.Fatalf("an integration was chosen: %+v %v", a, err)
	}
	if n := stopsIn(t, q2); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

// A package is chosen before a land of the same age, whichever was admitted first.
func TestGuardPackageBeforeLandOfSameAge(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	qa, qb := e.open(t, 100), e.open(t, 200)
	hold(t, e, qb, "land-b", "pr-4", core.KindLand)
	pkg := hold(t, e, qa, "run-a", "1.1", core.KindPackage)
	if a, ok, err := Pick(qb, "land-b"); err != nil || !ok || a.Lease != pkg.ID() {
		t.Fatalf("picked %+v %v %v", a, ok, err)
	}
	at := t0
	for _, adm := range [][]Admitted{
		{{Lease: "p", Kind: core.KindPackage, Since: at}, {Lease: "l", Kind: core.KindLand, Since: at}},
		{{Lease: "l", Kind: core.KindLand, Since: at}, {Lease: "p", Kind: core.KindPackage, Since: at}},
	} {
		if a, ok := Youngest(adm); !ok || a.Lease != "p" {
			t.Fatalf("youngest of %+v: %+v", adm, a)
		}
	}
	if a, _ := Youngest([]Admitted{{Lease: "p", Kind: core.KindPackage, Since: at},
		{Lease: "l", Kind: core.KindLand, Since: at.Add(time.Second)}}); a.Lease != "l" {
		t.Fatalf("a younger land: %+v", a)
	}
}

// Two guards under pressure at once make one request, not two.
func TestTwoGuardsMakeOneRequest(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	qa, qb := e.open(t, 100), e.open(t, 200)
	hold(t, e, qa, "run-a", "1.1", core.KindPackage)
	e.clock.Advance(time.Second)
	hold(t, e, qb, "run-b", "2.1", core.KindPackage)
	for round := 0; round < 20; round++ {
		var wg sync.WaitGroup
		var mu sync.Mutex
		made := 0
		for _, g := range []struct {
			q  *Queue
			by string
		}{{qa, "run-a"}, {qb, "run-b"}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, ok, err := Pick(g.q, g.by)
				if err != nil {
					t.Error(err)
				}
				if ok {
					mu.Lock()
					made++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if made != 1 || stopsIn(t, qa) != 1 {
			t.Fatalf("round %d: %d picks, %d requests", round, made, stopsIn(t, qa))
		}
		// Clear the request for the next round.
		if err := qa.with(func(st *state) (bool, error) {
			for i := range st.Leases {
				st.Leases[i].Stop = nil
			}
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := qa.RequestStop("nope", "run-a"); err == nil {
		t.Fatal("a request for no lease was accepted")
	}
}

// A request nobody takes expires after 30 s, and the guard picks again: the next youngest, since the owner
// that did not answer would not answer again. A dead owner's lease is never chosen.
func TestUntakenRequestExpires(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	qa, qb := e.open(t, 100), e.open(t, 200)
	ha := hold(t, e, qa, "run-a", "1.1", core.KindPackage)
	e.clock.Advance(time.Second)
	hb := hold(t, e, qb, "run-b", "2.1", core.KindPackage) // B never polls
	if a, ok, _ := Pick(qa, "run-a"); !ok || a.Lease != hb.ID() {
		t.Fatalf("picked %+v", a)
	}
	e.clock.Advance(StopExpiry - time.Second)
	if _, ok, _ := qa.StopRequested(hb.ID()); !ok {
		t.Fatal("expired too soon")
	}
	if err := qa.RequestStop(ha.ID(), "run-a"); !errors.Is(err, ErrStopPending) {
		t.Fatalf("a second request while one is open: %v", err)
	}
	e.clock.Advance(time.Second)
	if _, ok, _ := qb.StopRequested(hb.ID()); ok {
		t.Fatal("the request did not expire after 30 s")
	}
	a, ok, err := Pick(qa, "run-a")
	if err != nil || !ok || a.Lease != ha.ID() {
		t.Fatalf("picked again %+v %v %v", a, ok, err)
	}
	if by, ok, _ := qa.StopRequested(ha.ID()); !ok || by != "run-a" {
		t.Fatalf("new request %q %v", by, ok)
	}

	// A dead owner's lease is dropped and never chosen.
	e2 := newEnv(t, 64*G, 64*G)
	qc, qd := e2.open(t, 100), e2.open(t, 200)
	hc := hold(t, e2, qc, "run-c", "1.1", core.KindPackage)
	e2.clock.Advance(time.Second)
	hold(t, e2, qd, "run-d", "2.1", core.KindPackage)
	e2.own.kill(200)
	if a, ok, _ := Pick(qc, "run-c"); !ok || a.Lease != hc.ID() {
		t.Fatalf("picked %+v", a)
	}
}

// A taken request keeps the other guards from choosing for 30 s at most, and its lease is not chosen again.
func TestTakenRequestBlocksUntilReleaseOrExpiry(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	h1 := hold(t, e, q, "run-a", "1.1", core.KindPackage)
	e.clock.Advance(time.Second)
	h2 := hold(t, e, q, "run-a", "1.2", core.KindPackage)
	if err := q.RequestStop(h2.ID(), "run-b"); err != nil {
		t.Fatal(err)
	}
	if err := q.ClearStop(h2.ID()); err != nil {
		t.Fatal(err)
	}
	if err := q.RequestStop(h1.ID(), "run-b"); !errors.Is(err, ErrStopPending) {
		t.Fatalf("while the stopped session ends: %v", err)
	}
	e.clock.Advance(StopExpiry)
	if adm, _ := q.Admitted(); len(adm) != 1 || adm[0].Lease != h1.ID() {
		t.Fatalf("admitted %+v", adm)
	}
	if err := q.RequestStop(h1.ID(), "run-b"); err != nil {
		t.Fatalf("after 30 s: %v", err)
	}
}
