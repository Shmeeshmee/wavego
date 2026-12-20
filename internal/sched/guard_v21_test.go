package sched

import (
	"context"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// sharedQueue gives the world's run a real queue in home, and opens a second one on the same file: another
// wavego process (a land or another run) on this machine.
func sharedQueue(t *testing.T, w *world) (other *queue.Queue) {
	t.Helper()
	home := t.TempDir()
	open := func() *queue.Queue {
		q, err := queue.OpenOptions(home, config.Default().Memory, w.mem, queue.Options{Clock: w.clock})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { q.Close() })
		return q
	}
	mine := open()
	w.tune = func(d *Deps) { d.Queue = mine }
	return open()
}

// leaseOfPkg returns the admitted lease of pkg in q.
func leaseOfPkg(t *testing.T, q *queue.Queue, pkg string) string {
	t.Helper()
	adm, err := q.Admitted()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range adm {
		if a.Pkg == pkg {
			return a.Lease
		}
	}
	return ""
}

func pressureOf(t *testing.T, w *world) []core.MemPressureData {
	t.Helper()
	var out []core.MemPressureData
	for _, e := range eventsOf(t, w.store.only(t), core.EvMemPressure) {
		var d core.MemPressureData
		_ = e.Decode(&d)
		out = append(out, d)
	}
	return out
}

// A stop request another process's guard wrote for a session of this run is taken at the run's next poll: the
// session is stopped and goes back to the queue, and mem.pressure names who asked.
func TestRunTakesAnotherGuardsStopRequest(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.gate = true
	other := sharedQueue(t, w)
	ch := w.start(w.opts())
	until(t, "1.1 started", func() bool { return w.launc.started() == 1 })
	var lease string
	until(t, "1.1 admitted", func() bool { lease = leaseOfPkg(t, other, "1.1"); return lease != "" })
	if err := other.RequestStop(lease, "land-x"); err != nil {
		t.Fatal(err)
	}
	// The resume may start at once (memory is high): wait for the stop's event, not the session's state.
	advanceUntil(t, w, "the stop", func() bool { return len(pressureOf(t, w)) > 0 })
	mp := pressureOf(t, w)
	if len(mp) != 1 || mp[0].By != "land-x" || mp[0].StoppedPkg != "1.1" {
		t.Fatalf("mem.pressure %+v", mp)
	}
	advanceUntil(t, w, "the resume", func() bool { return len(w.specsOf("1.1")) == 2 })
	if st, _ := w.store.only(t).State(); st.Pkg("1.1").Pressure != 1 {
		t.Fatalf("1.1 %+v", st.Pkg("1.1"))
	}
	if w.specsOf("1.1")[1].Prompt != PressureNote {
		t.Fatalf("resume %+v", w.specsOf("1.1")[1])
	}
	w.stopAll(t, ch)
}

// Under pressure, this run's guard chooses the youngest session on the machine: another process's younger
// land session gets a stop request, and this run's older session runs on.
func TestRunGuardAsksOtherOwner(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.gate = true
	other := sharedQueue(t, w)
	ch := w.start(w.opts())
	until(t, "1.1 started", func() bool { return w.launc.started() == 1 })
	until(t, "1.1 admitted", func() bool { return leaseOfPkg(t, other, "1.1") != "" })
	w.clock.Advance(time.Second)
	l := &queue.Leaser{Q: other, Project: "other-app", RunMax: 1, Clock: w.clock}
	h, err := l.Acquire(context.Background(), "land-y", "pr-4", core.KindLand, core.ClassStack)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Release(0)
	id := h.(*queue.Held).ID()
	run := w.store.only(t)
	w.mem.setAvail(1 << 30)
	advanceUntil(t, w, "the request", func() bool { _, ok, _ := other.StopRequested(id); return ok })
	if by, _, _ := other.StopRequested(id); by != run.ID() {
		t.Fatalf("asked by %q, want %s", by, run.ID())
	}
	// Three more samples, well inside the 30 s the request waits for its owner.
	for i := 0; i < 3; i++ {
		w.clock.Advance(samplePeriod)
		time.Sleep(5 * time.Millisecond)
	}
	if w.launc.stopped("1.1") || len(pressureOf(t, w)) != 0 {
		t.Fatalf("the run stopped its own older session: %+v", pressureOf(t, w))
	}
	w.stopAll(t, ch)
}

// With one process alone, the guard stops the run's own youngest session at once, as before, and mem.pressure
// names nobody.
func TestRunGuardAloneStopsOwnSession(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	w.launc.gate = true
	other := sharedQueue(t, w)
	o := w.opts()
	o.Max = 2
	ch := w.start(o)
	until(t, "two sessions", func() bool { return w.launc.started() == 2 })
	until(t, "both admitted", func() bool {
		return leaseOfPkg(t, other, "1.1") != "" && leaseOfPkg(t, other, "1.2") != ""
	})
	w.mem.setAvail(1 << 30)
	advanceUntil(t, w, "the pressure stop", func() bool { return w.launc.stopped("1.1") || w.launc.stopped("1.2") })
	mp := pressureOf(t, w)
	if len(mp) != 1 || mp[0].By != "" || mp[0].Available != 1<<30 {
		t.Fatalf("mem.pressure %+v", mp)
	}
	if w.launc.stopped("1.1") && w.launc.stopped("1.2") {
		t.Fatal("both sessions were stopped")
	}
	w.stopAll(t, ch)
}
