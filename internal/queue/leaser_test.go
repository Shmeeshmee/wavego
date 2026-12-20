package queue

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// step is what the queue shows after one step of the scenario: each lease's package and state, in
// Snapshot order, and the estimate the next session would get.
type step struct {
	Leases   []string
	Estimate int64
}

func look(t *testing.T, q *Queue) step {
	t.Helper()
	ls, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var s step
	for _, l := range ls {
		s.Leases = append(s.Leases, fmt.Sprintf("%s %s %s %s", l.RunID, l.Pkg, l.Kind, l.State))
	}
	s.Estimate = q.Estimate("proj", core.KindLand, core.ClassStack, 0)
	return s
}

// waitFor polls cond for up to five seconds of real time.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestLeaserMatchesDirectCalls runs one scenario through the queue's calls, as the supervisor makes them,
// and through Leaser: two sessions are admitted, a third waits for memory, the first is released with its
// peak, the third is admitted, the guard stops it and it is released. The queue looks the same after every
// step both ways.
func TestLeaserMatchesDirectCalls(t *testing.T) {
	const peak = 7 * G
	direct := func(t *testing.T) []step {
		e := newEnv(t, 20*G, 64*G) // free: 20 - 6 = 14G; three sessions of 6G do not fit
		q := e.open(t, 100)
		var out []step
		ids := map[string]string{}
		for _, pkg := range []string{"pr-1", "pr-2", "pr-3"} {
			est := q.Estimate("proj", core.KindLand, core.ClassStack, 0)
			id, err := q.Enqueue(core.LeaseRequest{RunID: "r1", Project: "proj", Pkg: core.PackageID(pkg), Kind: core.KindLand,
				Estimate: est, RunMax: 3, Class: core.ClassStack})
			if err != nil {
				t.Fatal(err)
			}
			ids[pkg] = id
			admit(t, q, id)
			out = append(out, look(t, q))
		}
		_ = q.Release(ids["pr-1"], peak)
		out = append(out, look(t, q))
		mustAdmit(t, q, ids["pr-3"])
		out = append(out, look(t, q))
		stopped := make(chan struct{}) // the guard's stop of pr-3, as the supervisor marks a live session
		close(stopped)
		<-stopped
		_ = q.Release(ids["pr-3"], 0)
		out = append(out, look(t, q))
		return out
	}
	adapter := func(t *testing.T) []step {
		e := newEnv(t, 20*G, 64*G)
		q := e.open(t, 100)
		l := &Leaser{Q: q, Project: "proj", RunMax: 3, Clock: e.clock}
		var out []step
		held := map[string]*Held{}
		for _, pkg := range []string{"pr-1", "pr-2"} {
			h, err := l.Acquire(context.Background(), "r1", pkg, core.KindLand, core.ClassStack)
			if err != nil {
				t.Fatal(err)
			}
			held[pkg] = h.(*Held)
			out = append(out, look(t, q))
		}
		got := make(chan core.SessionLease, 1)
		go func() {
			h, err := l.Acquire(context.Background(), "r1", "pr-3", core.KindLand, core.ClassStack)
			if err != nil {
				t.Error(err)
			}
			got <- h
		}()
		waitFor(t, "pr-3 to wait", func() bool { return e.clock.Waiters() == 1 })
		out = append(out, look(t, q))
		held["pr-1"].Release(peak)
		held["pr-1"].Release(peak) // a second release changes nothing
		out = append(out, look(t, q))
		e.clock.Advance(AdmitPoll)
		h3 := (<-got).(*Held)
		out = append(out, look(t, q))
		select {
		case <-h3.Stopped():
			t.Fatal("stopped before the guard chose it")
		default:
		}
		h3.Stop()
		h3.Stop()
		select {
		case <-h3.Stopped():
		default:
			t.Fatal("Stop did not signal Stopped")
		}
		h3.Release(0)
		out = append(out, look(t, q))
		return out
	}
	want, got := direct(t), adapter(t)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("through Leaser:\n%+v\ndirect:\n%+v", got, want)
	}
	if len(want) != 6 || !strings.HasSuffix(want[2].Leases[2], "queued") || want[3].Estimate == want[0].Estimate {
		t.Fatalf("the scenario did not wait or learn: %+v", want)
	}
}

// TestLeaserGivesUp: a request the queue says can never run, and one whose context ends while it waits, are
// released, as the supervisor releases them.
func TestLeaserGivesUp(t *testing.T) {
	e := newEnv(t, 20*G, 64*G)
	q := e.open(t, 100)
	l := &Leaser{Q: q, Project: "proj", RunMax: 3, Clock: e.clock, PlanFixed: 100 * G} // more than the machine has
	if _, err := l.Acquire(context.Background(), "r1", "pr-9", core.KindLand, core.ClassStack); !errors.Is(err, ErrNever) {
		t.Fatalf("never: %v", err)
	}
	if s := look(t, q); len(s.Leases) != 0 {
		t.Fatalf("left in the queue: %v", s.Leases)
	}
	l.PlanFixed = 0
	first, err := l.Acquire(context.Background(), "r1", "pr-1", core.KindLand, core.ClassStack)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Acquire(context.Background(), "r1", "pr-2", core.KindLand, core.ClassStack); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := l.Acquire(ctx, "r1", "pr-3", core.KindLand, core.ClassStack)
		done <- err
	}()
	waitFor(t, "pr-3 to wait", func() bool { return e.clock.Waiters() == 1 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if s := look(t, q); len(s.Leases) != 2 {
		t.Fatalf("the cancelled request stayed: %v", s.Leases)
	}
	first.Release(0)
	if s := look(t, q); len(s.Leases) != 1 {
		t.Fatalf("after release: %v", s.Leases)
	}
}
