package sched

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// chain is a world whose main checkout is on the earlier run's branch feat/pa, with feat/tp existing.
type chain struct {
	*world
	pred     *fakeRun
	predDone atomic.Bool
	work     *fakeRepo // the run checkout, when a test gives it git state of its own
}

func newChain(t *testing.T) *chain {
	t.Helper()
	c := &chain{world: newWorld(t, "1.1")}
	c.repo.branch = "feat/pa"
	c.repo.branches = map[string]bool{feature: true}
	c.pred = c.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "pa-run", Prefix: "pa",
		Feature: "feat/pa", PID: 777, Batches: [][]core.PackageID{{"9.9"}}}))
	// The earlier run's supervisor runs until predDone.
	alive = func(pid int, at time.Time) bool { return pid == 777 && !c.predDone.Load() }
	return c
}

func (c *chain) opts() Options {
	o := c.world.opts()
	o.After = c.pred.ID()
	return o
}

// end makes the earlier run end with status.
func (c *chain) end(status, reason string) {
	_ = c.pred.Emit(core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: status, Reason: reason}))
	c.predDone.Store(true)
}

// supervise starts the waiting run and its supervisor; it returns the run and the supervisor's error.
func (c *chain) supervise(t *testing.T) (core.Run, <-chan error) {
	t.Helper()
	id, err := Start(c.deps(), c.opts())
	if err != nil {
		t.Fatal(err)
	}
	run, _ := c.store.OpenRun(id)
	if st, _ := run.State(); st.Status != core.RunWaiting || st.After != c.pred.ID() || st.AfterBranch != feature {
		t.Fatalf("new run %+v", st)
	}
	ch := make(chan error, 1)
	go func() { ch <- Supervise(context.Background(), c.deps(), id) }()
	until(t, "the first look", func() bool { return c.clock.Waiters() > 0 })
	return run, ch
}

// poll moves the fake clock until the supervisor ends.
func (c *chain) poll(t *testing.T, ch <-chan error) error {
	t.Helper()
	var err error
	until(t, "the supervisor's end", func() bool {
		select {
		case err = <-ch:
			return true
		default:
			c.clock.Advance(chainPoll)
			return false
		}
	})
	return err
}

func TestChainStartsAfterPredecessorFinished(t *testing.T) {
	c := newChain(t)
	work := splitWork(c.world)
	run, ch := c.supervise(t)
	for i := 0; i < 3; i++ {
		c.clock.Advance(chainPoll)
		until(t, "the next look", func() bool { return c.clock.Waiters() > 0 })
	}
	if c.launc.started() != 0 || len(c.repo.switched) != 0 || len(c.repo.merged) != 0 {
		t.Fatalf("started before the earlier run ended: sessions %d, switched %v", c.launc.started(), c.repo.switched)
	}
	c.end(core.RunFinished, "")
	// v2.11: the merge is made in the run's own run checkout; the main checkout is not switched.
	if err := c.poll(t, ch); IsCancelled(err) {
		t.Fatalf("run: %v\n%s", err, c.out.String())
	}
	if len(c.repo.switched) != 0 || len(c.repo.merged) != 0 || strings.Join(work.merged, ",") != feature+"<-feat/pa" {
		t.Errorf("switched %v, merged %v, merged in the run checkout %v", c.repo.switched, c.repo.merged, work.merged)
	}
	if c.launc.started() == 0 {
		t.Error("no session started")
	}
	st, _ := run.State()
	if st.Status == core.RunCancelled || st.Feature != feature {
		t.Errorf("state %s on %s", st.Status, st.Feature)
	}
	ev, _ := run.Events()
	if ev[0].Type != core.EvRunWaiting {
		t.Errorf("first event %s", ev[0].Type)
	}
}

func TestChainCancelled(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		setup      func(*chain)
		status     string
	}{
		{"predecessor stopped", "ended as stopped: batch 1 failed", nil, core.RunStopped},
		{"dirty run checkout", "not clean", func(c *chain) {
			c.work.dirty = func() ([]string, []string) { return []string{"a.go"}, nil }
		}, core.RunFinished},
		{"merge conflict", "merge was aborted", func(c *chain) { c.work.mergeErr = errors.New("conflict in a.go") }, core.RunFinished},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newChain(t)
			c.work = splitWork(c.world)
			run, ch := c.supervise(t)
			if tc.setup != nil {
				tc.setup(c)
			}
			c.end(tc.status, "batch 1 failed")
			err := c.poll(t, ch)
			if !IsCancelled(err) || !errors.Is(err, core.ErrStopped) {
				t.Fatalf("error %v", err)
			}
			st, _ := run.State()
			if st.Status != core.RunCancelled || !strings.Contains(st.Reason, tc.want) {
				t.Errorf("state %s: %q, want %q", st.Status, st.Reason, tc.want)
			}
			if c.launc.started() != 0 || eventsOf(t, run, core.EvRunStarted) != nil {
				t.Error("a cancelled run started")
			}
			if len(c.repo.switched) != 0 || len(c.repo.merged) != 0 || (tc.name == "dirty run checkout" && len(c.work.merged) != 0) {
				t.Errorf("switched %v, merged %v %v", c.repo.switched, c.repo.merged, c.work.merged)
			}
			if tc.name == "merge conflict" && !c.work.aborted {
				t.Error("the merge was not aborted")
			}
			if _, ok := c.store.active[prefix]; ok {
				t.Error("the cancelled run is still active")
			}
		})
	}
}

func TestStopCancelsWaitingRun(t *testing.T) {
	c := newChain(t)
	run, ch := c.supervise(t)
	if err := Cancel(c.deps(), run.ID(), "cancelled by `wavego stop`"); err != nil {
		t.Fatal(err)
	}
	if err := c.poll(t, ch); !IsCancelled(err) {
		t.Fatalf("error %v", err)
	}
	st, _ := run.State()
	if st.Status != core.RunCancelled || !strings.Contains(st.Reason, "wavego stop") {
		t.Errorf("state %s: %q", st.Status, st.Reason)
	}
	if len(eventsOf(t, run, core.EvRunCancelled)) != 1 || c.launc.started() != 0 {
		t.Error("cancelled more than once, or started")
	}
	if err := Cancel(c.deps(), run.ID(), "again"); err == nil {
		t.Error("a cancelled run was cancelled again")
	}
}

func TestOneWaiterAndDetachedOnly(t *testing.T) {
	c := newChain(t)
	fr := &core.FakeRunner{}
	fr.On("git show feat/other:docs/tp/RUN.tsv", core.Response{Stdout: "# prefix: tq\n# batch: 1.1\n1.1\t-\tOne\t\n"})
	fr.On("git show feat/gone:", core.Response{Exit: 128})
	c.tune = func(d *Deps) { d.Runner = fr }
	var ue *core.UsageError

	o := c.opts()
	o.Branch = "feat/gone"
	if _, err := Start(c.deps(), o); !errors.As(err, &ue) || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing branch: %v", err)
	}
	if _, err := Run(context.Background(), c.deps(), c.opts()); !errors.As(err, &ue) {
		t.Errorf("foreground --after: %v", err)
	}
	// The plan is read from the run's own branch when it is named.
	c.repo.branches["feat/other"] = true
	o = c.opts()
	o.Branch = "feat/other"
	id, err := Start(c.deps(), o)
	if err != nil {
		t.Fatal(err)
	}
	run, _ := c.store.OpenRun(id)
	var wd core.RunWaitingData
	if w := eventsOf(t, run, core.EvRunWaiting); len(w) != 1 || w[0].Decode(&wd) != nil || wd.Branch != "feat/other" {
		t.Errorf("run.waiting %+v", wd)
	}
	if c.store.active["tq"] != id {
		t.Errorf("active %v", c.store.active)
	}
	// A run can be waited on by one run only.
	if _, err := Start(c.deps(), c.opts()); !errors.As(err, &ue) || !strings.Contains(err.Error(), "one run only") {
		t.Errorf("second waiter: %v", err)
	}
}
