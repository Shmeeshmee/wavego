package sched

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// storedChain is a stored world whose main checkout is busy with an earlier run on feat/pa; feat/tp does not
// exist yet.
type storedChain struct {
	*storedWorld
	pred     *fakeRun
	predDone atomic.Bool
}

func newStoredChain(t *testing.T) *storedChain {
	t.Helper()
	c := &storedChain{storedWorld: newStoredWorld(t, "1.1")}
	c.repo.branch = "feat/pa"
	c.pred = c.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "pa-run", Prefix: "pa",
		Feature: "feat/pa", PID: 777, Batches: [][]core.PackageID{{"9.9"}}}))
	alive = func(pid int, at time.Time) bool { return pid == 777 && !c.predDone.Load() }
	return c
}

func (c *storedChain) opts() Options {
	o := c.storedWorld.opts()
	o.After = c.pred.ID()
	return o
}

func (c *storedChain) end(status, reason string) {
	_ = c.pred.Emit(core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: status, Reason: reason}))
	c.predDone.Store(true)
}

// supervise starts the waiting run's supervisor; it returns the supervisor's error.
func (c *storedChain) supervise(t *testing.T, id string) <-chan error {
	t.Helper()
	ch := make(chan error, 1)
	go func() { ch <- Supervise(context.Background(), c.deps(), id) }()
	until(t, "the first look", func() bool { return c.clock.Waiters() > 0 })
	return ch
}

func (c *storedChain) poll(t *testing.T, ch <-chan error) error {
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

// nothingInRepo fails when a file is in the repository or a git command or repository change went beyond
// making, switching and merging branches.
func (c *storedChain) nothingInRepo(t *testing.T, when string) {
	t.Helper()
	if got := files(t, c.root); len(got) > 0 {
		t.Errorf("%s: files in the repository: %v", when, got)
	}
	if m := c.git.mutating(); len(m) > 0 {
		t.Errorf("%s: git commands beyond the branch: %v", when, m)
	}
	c.repo.mu.Lock()
	defer c.repo.mu.Unlock()
	for _, b := range c.repo.setBr {
		if b != feature {
			t.Errorf("%s: branch %s set", when, b)
		}
	}
	if len(c.repo.resets) > 0 || len(c.repo.pushes) > 0 {
		t.Errorf("%s: resets %v, pushes %v", when, c.repo.resets, c.repo.pushes)
	}
}

// TestStoredChainStartsAfterPredecessor: a stored plan started with after makes its branch at once and waits;
// when the earlier run finishes it reads the stored plan as it is then, merges and starts (v2.0 SPEC §2).
func TestStoredChainStartsAfterPredecessor(t *testing.T) {
	c := newStoredChain(t)
	id, err := Start(c.deps(), c.opts())
	if err != nil {
		t.Fatalf("start: %v\n%s", err, c.out.String())
	}
	run, _ := c.store.OpenRun(id)
	st, _ := run.State()
	if st.Status != core.RunWaiting || st.After != c.pred.ID() || st.AfterBranch != feature {
		t.Fatalf("new run %+v", st)
	}
	if !reflect.DeepEqual(c.repo.setBr, []string{feature}) || !c.repo.BranchExists(feature) || c.repo.branch != "feat/pa" ||
		len(c.repo.switched) != 0 {
		t.Fatalf("branch: set %v, on %s, switched %v", c.repo.setBr, c.repo.branch, c.repo.switched)
	}
	if !strings.Contains(c.out.String(), "created feat/tp from base000 for the stored plan tp-plan") {
		t.Errorf("output:\n%s", c.out.String())
	}
	if got := files(t, run.Dir()+"/plan"); len(got) != 0 {
		t.Errorf("a waiting run copied its plan already: %v", got)
	}
	c.nothingInRepo(t, "waiting")

	// One waiting run per run.
	if _, err := Start(c.deps(), c.opts()); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "already waited on by run "+id) {
		t.Errorf("second waiting run: %v", err)
	}

	// The stored plan changes while the run waits: the run takes it as it is when it starts.
	writeFile(t, c.storeDir+"/SPEC.md", "# Spec, written while the run waited\n")
	want := files(t, c.storeDir)

	work := splitWork(c.world)
	ch := c.supervise(t, id)
	for i := 0; i < 2; i++ {
		c.clock.Advance(chainPoll)
		until(t, "the next look", func() bool { return c.clock.Waiters() > 0 })
	}
	if c.launc.started() != 0 || len(c.repo.switched) != 0 {
		t.Fatalf("started before the earlier run ended")
	}
	c.nothingInRepo(t, "still waiting")
	c.end(core.RunFinished, "")
	if err := c.poll(t, ch); IsCancelled(err) {
		t.Fatalf("run: %v\n%s", err, c.out.String())
	}
	// v2.11: merged in the run checkout; the main checkout stays on feat/pa.
	if len(c.repo.switched) != 0 || strings.Join(work.merged, ",") != feature+"<-feat/pa" {
		t.Errorf("switched %v, merged in the run checkout %v", c.repo.switched, work.merged)
	}
	if c.launc.started() == 0 {
		t.Fatal("no session started")
	}
	if got := files(t, run.Dir()+"/plan"); !reflect.DeepEqual(got, want) {
		t.Errorf("the run's copy %v, want the stored plan as it was at the start %v", got, want)
	}
	if in := c.brief("1.1"); in.Source == nil || in.Source.Kind() != core.PlanStore || in.Source.Path() != run.Dir()+"/plan" {
		t.Errorf("brief source %+v", in.Source)
	}
	if st, _ := run.State(); st.Status == core.RunCancelled || st.Feature != feature {
		t.Errorf("state %s on %s", st.Status, st.Feature)
	}
	c.nothingInRepo(t, "finished")
}

// TestStoredChainCancelled: the earlier run stopped cancels the waiting run; nothing starts and nothing of the
// plan is copied or written into the repository.
func TestStoredChainCancelled(t *testing.T) {
	c := newStoredChain(t)
	id, err := Start(c.deps(), c.opts())
	if err != nil {
		t.Fatal(err)
	}
	ch := c.supervise(t, id)
	c.end(core.RunStopped, "batch 1 failed")
	err = c.poll(t, ch)
	if !IsCancelled(err) || !errors.Is(err, core.ErrStopped) {
		t.Fatalf("error %v", err)
	}
	run, _ := c.store.OpenRun(id)
	st, _ := run.State()
	if st.Status != core.RunCancelled || !strings.Contains(st.Reason, "ended as stopped: batch 1 failed") {
		t.Errorf("state %s: %q", st.Status, st.Reason)
	}
	if c.launc.started() != 0 || len(c.repo.switched) != 0 || len(c.repo.merged) != 0 {
		t.Error("a cancelled run started, switched or merged")
	}
	if got := files(t, run.Dir()+"/plan"); len(got) != 0 {
		t.Errorf("a cancelled run copied its plan: %v", got)
	}
	c.nothingInRepo(t, "cancelled")
}

// TestStoredChainPlanGone: a stored plan removed while its run waited cancels the run with the reason.
func TestStoredChainPlanGone(t *testing.T) {
	c := newStoredChain(t)
	id, err := Start(c.deps(), c.opts())
	if err != nil {
		t.Fatal(err)
	}
	base := c.tune
	c.tune = func(d *Deps) {
		base(d)
		d.Plans = func(string, string) (core.PlanSource, error) { return nil, errors.New("no such stored plan") }
	}
	ch := c.supervise(t, id)
	c.end(core.RunFinished, "")
	if err := c.poll(t, ch); !IsCancelled(err) || !strings.Contains(err.Error(), "no such stored plan") {
		t.Fatalf("error %v", err)
	}
	if c.launc.started() != 0 {
		t.Error("a run without its plan started")
	}
}
