package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// stackWorld is a world with a real queue whose packages may start db; q is the queue as a check opens it. Sessions
// wait for their release.
func stackWorld(t *testing.T, batches ...string) (w *world, q *queue.Queue) {
	t.Helper()
	w = newWorld(t, batches...)
	withServices(t, w, "db", nil)
	w.launc.gate = true
	return w, sharedQueue(t, w)
}

// request is the container request of a check in pkg's session.
func (w *world) request(q *queue.Queue, pkg core.PackageID) string {
	w.t.Helper()
	id, err := q.Enqueue(core.LeaseRequest{RunID: w.store.only(w.t).ID(), Project: "repo", Pkg: pkg, Kind: core.KindContainers,
		Estimate: 2 << 30, Class: "svc:db", Services: []string{"db"}, OwnerPID: os.Getpid()})
	if err != nil {
		w.t.Fatal(err)
	}
	return id
}

// up is request, admitted: the check has its containers up.
func (w *world) up(q *queue.Queue, pkg core.PackageID) string {
	w.t.Helper()
	id := w.request(q, pkg)
	if ok, why, err := q.TryAdmit(id); !ok || err != nil {
		w.t.Fatalf("the containers of %s wait: %s %v", pkg, why, err)
	}
	return id
}

func (w *world) idle(q *queue.Queue, id string, hold time.Time) {
	w.t.Helper()
	if err := q.SetIdle(id, w.clock.Now(), hold); err != nil {
		w.t.Fatal(err)
	}
}

// pass lets d go by in the watch's steps, with time to act at each.
func (w *world) pass(d time.Duration) {
	for ; d > 0; d -= stackPoll {
		w.clock.Advance(min(d, stackPoll))
		time.Sleep(3 * time.Millisecond)
	}
}

func (w *world) downs() string {
	w.dock.mu.Lock()
	defer w.dock.mu.Unlock()
	return strings.Join(w.dock.down, " ")
}

// stackLeases is the packages with a container lease, running or waiting.
func stackLeases(t *testing.T, q *queue.Queue) string {
	t.Helper()
	ls, err := q.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range ls {
		if l.Kind == core.KindContainers {
			out = append(out, string(l.Pkg))
		}
	}
	return strings.Join(out, " ")
}

// stackEvents is the containers events as "<pkg> <state> <why>".
func (w *world) stackEvents() []string {
	var out []string
	for _, e := range eventsOf(w.t, w.store.only(w.t), core.EvContainers) {
		var d core.ContainersData
		_ = e.Decode(&d)
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s %s", e.Pkg, d.State, d.Why)))
	}
	return out
}

func (w *world) wantStackEvents(want ...string) {
	w.t.Helper()
	if got := w.stackEvents(); !reflect.DeepEqual(got, want) {
		w.t.Fatalf("containers events %q, want %q", got, want)
	}
}

// An idle stack is stopped once its time is over; one in use and one that is held are not.
func TestStackIdleIsStoppedAfterItsTime(t *testing.T) {
	w, q := stackWorld(t, "1.1 1.2 1.3")
	ch := w.start(w.opts())
	until(t, "three sessions", func() bool { return w.launc.started() == 3 })
	idle, _, held := w.up(q, "1.1"), w.up(q, "1.2"), w.up(q, "1.3")
	w.idle(q, idle, time.Time{})
	w.idle(q, held, w.clock.Now().Add(10*time.Minute))

	w.pass(queue.DefaultIdle - 10*time.Second)
	if w.downs() != "" {
		t.Fatalf("stopped before its time: %s", w.downs())
	}
	w.pass(20 * time.Second)
	until(t, "the release", func() bool { return stackLeases(t, q) == "1.2 1.3" })
	w.pass(4 * time.Minute)
	if w.downs() != "repo-tp-1.1" || stackLeases(t, q) != "1.2 1.3" {
		t.Fatalf("stopped %q, leases of %s", w.downs(), stackLeases(t, q))
	}
	w.wantStackEvents("1.1 stopped idle")
	w.pass(4 * time.Minute) // the hold is over
	until(t, "the end of the held stack", func() bool { return stackLeases(t, q) == "1.2" })
	w.stopAll(t, ch)
}

// An idle stack another run's request needs is stopped at the next look; one in use or held never is.
func TestStackIdleIsStoppedWhenWanted(t *testing.T) {
	for _, state := range []string{"idle", "in use", "held"} {
		t.Run(state, func(t *testing.T) {
			w, q := stackWorld(t, "1.1")
			tune := w.tune
			w.tune = func(d *Deps) { tune(d); d.Cfg.Containers.Max = 1 }
			q.SetContainers(1, 0)
			ch := w.start(w.opts())
			until(t, "the session", func() bool { return w.launc.started() == 1 })
			id := w.up(q, "1.1")
			switch state {
			case "idle":
				w.idle(q, id, time.Time{})
			case "held":
				w.idle(q, id, w.clock.Now().Add(20*time.Minute))
			}
			w.pass(10 * time.Second)
			if w.downs() != "" {
				t.Fatal("stopped although nobody waits")
			}
			other, err := q.Enqueue(core.LeaseRequest{RunID: "other-run", Project: "example-app", Pkg: "2.1",
				Kind: core.KindContainers, Estimate: 2 << 30, Class: "svc:db"})
			if err != nil {
				t.Fatal(err)
			}
			w.pass(10 * time.Second)
			if state != "idle" {
				if w.downs() != "" || len(w.stackEvents()) != 0 {
					t.Fatalf("a stack %s was stopped", state)
				}
				w.stopAll(t, ch)
				return
			}
			until(t, "the release", func() bool { return stackLeases(t, q) == "2.1" })
			w.wantStackEvents("1.1 stopped wanted")
			if ok, why, err := q.TryAdmit(other); !ok || err != nil {
				t.Fatalf("the other request still waits: %s %v", why, err)
			}
			w.stopAll(t, ch)
		})
	}
}

// The peak of a stack is learned under its own class, and the session's peak has no Docker in it.
func TestStackPeakIsLearnedApart(t *testing.T) {
	w, q := stackWorld(t, "1.1")
	w.dock.stackBytes = 3 << 30
	ch := w.start(w.opts())
	until(t, "the session", func() bool { return w.launc.started() == 1 })
	id := w.up(q, "1.1")
	w.pass(10 * time.Second)
	until(t, "a sample", func() bool { use, _ := q.Containers(); return use.Bytes == 3<<30 })
	w.dock.mu.Lock()
	w.dock.stackBytes = 1 << 30
	w.dock.mu.Unlock()
	w.idle(q, id, time.Time{})
	w.pass(queue.DefaultIdle + 10*time.Second)
	until(t, "the release", func() bool { return stackLeases(t, q) == "" })
	w.launc.finish("1.1")
	until(t, "the integration", func() bool { return w.launc.started() == 2 })
	w.launc.finish("batch-1")
	if err := w.wait(ch); err != nil {
		t.Fatal(err)
	}
	peaks := map[string][]int64{}
	rows, err := q.Estimates()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		peaks[r.Kind+" "+r.Class] = r.Peaks
	}
	want := map[string][]int64{"containers svc:db": {3 << 30}, "package bare": {1 << 30}, "integration bare": {1 << 30}}
	if !reflect.DeepEqual(peaks, want) {
		t.Fatalf("peaks %v, want %v", peaks, want)
	}
	if len(w.dock.bytes) != 0 {
		t.Fatalf("Docker was measured with the sessions: %v", w.dock.bytes)
	}
	var d core.ContainersData
	_ = eventsOf(t, w.store.only(t), core.EvContainers)[0].Decode(&d)
	if d.Bytes != 3<<30 || d.Lease != id || !reflect.DeepEqual(d.Services, []string{"db"}) {
		t.Fatalf("event %+v", d)
	}
}

// Every way a package or an integration can end leaves no stack and no lease behind, not even a request's.
func TestStacksEndWithTheirPackage(t *testing.T) {
	t.Run("done", func(t *testing.T) {
		w, q := stackWorld(t, "1.1")
		ch := w.start(w.opts())
		until(t, "the session", func() bool { return w.launc.started() == 1 })
		w.up(q, "1.1")
		note := filepath.Join(w.store.only(t).PkgDir("1.1"), stackFile)
		writeFile(t, note, "{}")
		w.launc.finish("1.1")
		until(t, "the integration", func() bool { return w.launc.started() == 2 })
		if got := stackLeases(t, q); got != "" || strings.Join(w.dock.removed, " ") != "repo-tp-1.1" {
			t.Fatalf("leases of %q, removed %v", got, w.dock.removed)
		}
		if _, err := os.Stat(note); !os.IsNotExist(err) {
			t.Errorf("the note of the lease is still there: %v", err)
		}
		w.wantStackEvents("1.1 stopped ended")
		w.up(q, "batch-1") // under "# integrate-services:", the plan's default here
		w.launc.finish("batch-1")
		if err := w.wait(ch); err != nil {
			t.Fatal(err)
		}
		if got := stackLeases(t, q); got != "" || w.downs() != "repo" {
			t.Fatalf("leases of %q, stopped %q", got, w.downs())
		}
	})
	t.Run("left", func(t *testing.T) {
		w, q := stackWorld(t, "1.1")
		w.repo.verdicts["1.1"] = core.Verdict{Stage: core.StageVerify, Reason: "dirty tree"}
		ch := w.start(w.opts())
		until(t, "the session", func() bool { return w.launc.started() == 1 })
		w.up(q, "1.1")
		w.launc.finish("1.1")
		if err := w.wait(ch); err == nil {
			t.Fatal("no error")
		}
		if got := stackLeases(t, q); got != "" || strings.Join(w.dock.stopped, " ") != "repo-tp-1.1" {
			t.Fatalf("leases of %q, stopped %v", got, w.dock.stopped)
		}
	})
	t.Run("stop", func(t *testing.T) {
		w, q := stackWorld(t, "1.1 1.2")
		ch := w.start(w.opts())
		until(t, "two sessions", func() bool { return w.launc.started() == 2 })
		w.up(q, "1.1")
		w.request(q, "1.2") // waits when the stop comes
		w.stopAll(t, ch)
		if got := stackLeases(t, q); got != "" || strings.Join(sorted(w.dock.stopped), " ") != "repo-tp-1.1 repo-tp-1.2" {
			t.Fatalf("leases of %q, stopped %v", got, w.dock.stopped)
		}
	})
	// A rate-limited package of a draining run is not finalized: it stays queued for the resume.
	t.Run("drain", func(t *testing.T) {
		w, q := stackWorld(t, "1.1")
		w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult {
			return core.SessionResult{Exit: 1, RateLimited: true, ResetsAt: w.clock.Now().Add(time.Hour)}
		}
		ch := w.start(w.opts())
		until(t, "the session", func() bool { return w.launc.started() == 1 })
		w.up(q, "1.1")
		w.launc.finish("1.1")
		until(t, "the pause", func() bool { _, _, on := q.Paused(); return on })
		w.ints <- Interrupt{}
		if err := w.wait(ch); err == nil {
			t.Fatal("no error")
		}
		if w.has(core.EvPkgFinalized) {
			t.Fatal("the package was finalized; this test needs one that is not")
		}
		if got := stackLeases(t, q); got != "" || w.downs() != "repo-tp-1.1" {
			t.Fatalf("leases of %q, stopped %q", got, w.downs())
		}
	})
}

// While a rate-limited package waits for its session to go on, the stack its dead check used is idle and is stopped
// after its time.
func TestStackOfAPausedSessionGoesIdle(t *testing.T) {
	w, q := stackWorld(t, "1.1")
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult {
		return core.SessionResult{Exit: 1, RateLimited: true, ResetsAt: w.clock.Now().Add(time.Hour)}
	}
	ch := w.start(w.opts())
	until(t, "the session", func() bool { return w.launc.started() == 1 })
	w.up(q, "1.1")
	w.launc.finish("1.1")
	until(t, "the pause", func() bool { _, _, on := q.Paused(); return on })
	w.pass(queue.DefaultIdle + 10*time.Second)
	until(t, "the release", func() bool { return stackLeases(t, q) == "" })
	w.wantStackEvents("1.1 stopped idle")
	w.stopAll(t, ch)
}

// A resume after a supervisor that died stops the stack of the run checkout, which has no lease, and says that
// nothing is up.
func TestStackResumeClearsUp(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	withServices(t, w, "db", nil)
	q := sharedQueue(t, w)
	w.repo.branch = "main"
	w.repo.branches = map[string]bool{feature: true}
	work := w.repo.RunCheckoutPath(prefix)
	w.repo.worktrees[work] = true
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	r := w.store.add(t,
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Prefix: prefix, Plan: planDir, Feature: feature, PID: 99,
			Batches: [][]core.PackageID{{"1.1"}, {"2.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}, BaseHead: "base000"}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l"}),
		ev(core.EvContainers, 1, "1.1", core.ContainersData{State: core.ContainersUp, Services: []string{"db"}}))
	var stopped string // when the first session starts
	w.launc.scripts["1.1"] = func(sp core.SessionSpec) core.SessionResult {
		w.dock.mu.Lock()
		stopped = strings.Join(w.dock.stopped, " ")
		w.dock.mu.Unlock()
		writeReport(sp, "STATUS: done")
		return core.SessionResult{}
	}
	// The fake repository has one branch for all folders, so the integration does not end well here.
	_ = Resume(context.Background(), w.deps(), r.ID(), Options{})
	if stopped != "repo-tp-run" {
		t.Fatalf("stopped %q before the first session, want the run checkout's containers\n%s", stopped, w.out.String())
	}
	w.wantStackEvents("1.1 up", "1.1 stopped ended")
	if got := stackLeases(t, q); got != "" {
		t.Fatalf("leases of %s", got)
	}
}

// With containers.mode "session" a session's lease has the class of its services and Docker in its memory, as
// before v2.34; by default it is bare, and the environment names the services.
func TestStackModeChoosesTheClass(t *testing.T) {
	want := map[string]map[core.PackageID]string{
		"session": {"1.1": "bare", "1.2": "stack", "1.3": "svc:db,redis", "1.4": "svc:db", "batch-1": "svc:db"},
		"check":   {"1.1": "bare", "1.2": "bare", "1.3": "bare", "1.4": "bare", "batch-1": "bare"},
	}
	for mode, classes := range want {
		t.Run(mode, func(t *testing.T) {
			w := newWorld(t, "1.1 1.2 1.3 1.4")
			withServices(t, w, "db", map[core.PackageID]string{"1.1": "none", "1.2": "all", "1.3": "redis,db"})
			sharedQueue(t, w)
			tune := w.tune
			w.tune = func(d *Deps) { tune(d); d.Cfg.Containers.Mode = mode }
			o := w.opts()
			o.Max = 4
			ch := w.start(o)
			var err error
			advanceUntil(t, w, "the end", func() bool {
				select {
				case err = <-ch:
					return true
				default:
					return false
				}
			})
			if err != nil {
				t.Fatalf("run: %v\n%s", err, w.out.String())
			}
			got := map[core.PackageID]string{}
			for id, q := range queued(t, w) {
				got[id] = q.Class
			}
			if !reflect.DeepEqual(got, classes) {
				t.Fatalf("classes %v, want %v", got, classes)
			}
			sampled := strings.Join(w.dock.bytes, " ")
			if in := strings.Contains(sampled, "1.3"); in != (mode == "session") {
				t.Fatalf("Docker measured with the sessions of %q", sampled)
			}
			may := map[core.PackageID]string{}
			for _, s := range w.launc.specs {
				may[pkgOf(s)] = envOf(s, "WAVEGO_SERVICES")
				if pkgOf(s) == "1.4" || pkgOf(s) == "batch-1" {
					told := s.Prompt // a package's rule is in its brief
					if b, err := os.ReadFile(filepath.Join(envOf(s, "WAVEGO_PKG_DIR"), "brief.md")); err == nil {
						told += string(b)
					}
					if byHand := strings.Contains(told, "docker compose up -d db"); byHand != (mode == "session") {
						t.Fatalf("%s is told to start its containers itself: %v", pkgOf(s), byHand)
					}
				}
				start, _ := procTicks(os.Getpid())
				if envOf(s, "WAVEGO_OWNER") != fmt.Sprintf("%d:%d", os.Getpid(), start) || start == 0 || envOf(s, "WAVEGO_MAIN") != w.root {
					t.Fatalf("environment %q", s.Env)
				}
			}
			if w := (map[core.PackageID]string{"1.1": "none", "1.2": "all", "1.3": "db,redis", "1.4": "db", "batch-1": "db"}); !reflect.DeepEqual(may, w) {
				t.Fatalf("WAVEGO_SERVICES %v, want %v", may, w)
			}
		})
	}
}

// A plan without the services setting is counted as before, whatever the mode.
func TestStackOldPlanIsCountedAsBefore(t *testing.T) {
	w := newWorld(t, "1.1")
	sharedQueue(t, w)
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	if q := queued(t, w)["1.1"]; q.Class != "" || q.Estimate != 6<<30 {
		t.Fatalf("pkg.queued %+v", q)
	}
	if env := w.launc.specs[0]; envOf(env, "WAVEGO_SERVICES") != core.ServicesAll || envOf(env, "WAVEGO_OWNER") != "" {
		t.Fatalf("environment %q", env.Env)
	}
	if len(w.dock.bytes) == 0 || w.dock.bytes[0] != "repo-tp-1.1" {
		t.Fatalf("Docker was not measured with the session: %v", w.dock.bytes)
	}
}

// Under memory pressure an idle stack goes first and the session runs on.
func TestStackIdleGoesBeforeASession(t *testing.T) {
	w, q := stackWorld(t, "1.1")
	ch := w.start(w.opts())
	until(t, "the session", func() bool { return w.launc.started() == 1 })
	w.idle(q, w.up(q, "1.1"), time.Time{})
	w.mem.setAvail(1 << 30)
	advanceUntil(t, w, "the stop", func() bool { return len(w.stackEvents()) > 0 })
	w.wantStackEvents("1.1 stopped memory")
	w.mem.setAvail(48 << 30)
	if w.launc.stopped("1.1") || len(pressureOf(t, w)) != 0 {
		t.Fatal("the session was stopped too")
	}
	w.stopAll(t, ch)
}

// stackRunner is a created run without its loop, with a home for package 1.1.
func stackRunner(t *testing.T, w *world) (*runner, stackHome) {
	t.Helper()
	r := settingsRunner(t, w, w.opts())
	r.ctx = context.Background()
	h := stackHome{n: 1, dir: r.run.PkgDir("1.1"), wt: w.repo.WorktreePath(prefix, "1.1"), span: "s1"}
	r.stk.homes["1.1"] = h
	return r, h
}

func (w *world) lease(q *queue.Queue, id string) core.Lease {
	w.t.Helper()
	ls, err := q.Snapshot()
	if err != nil {
		w.t.Fatal(err)
	}
	for _, l := range ls {
		if l.ID == id {
			return l
		}
	}
	w.t.Fatalf("no lease %s", id)
	return core.Lease{}
}

// A check that got a new lease while the old one was named for stopping keeps its containers.
func TestStackWithANewLeaseIsNotStopped(t *testing.T) {
	w, q := stackWorld(t, "1.1")
	r, h := stackRunner(t, w)
	old := w.up(q, "1.1")
	w.up(q, "1.1")
	r.takeDown(q, w.lease(q, old), h, core.ContainersWhyIdle)
	if w.downs() != "" || stackLeases(t, q) != "1.1" || len(w.stackEvents()) != 0 {
		t.Fatalf("stopped %q, leases of %q, events %q", w.downs(), stackLeases(t, q), w.stackEvents())
	}
}

// A check that took its idle stack back before the supervisor had the lock keeps its containers and its lease.
func TestStackInUseAgainIsNotStopped(t *testing.T) {
	w, q := stackWorld(t, "1.1")
	r, h := stackRunner(t, w)
	id := w.up(q, "1.1")
	w.idle(q, id, time.Time{})
	l := w.lease(q, id)
	if err := q.SetIdle(id, time.Time{}, time.Time{}); err != nil {
		t.Fatal(err)
	}
	r.takeDown(q, l, h, core.ContainersWhyWanted)
	if w.downs() != "" || stackLeases(t, q) != "1.1" || len(w.stackEvents()) != 0 {
		t.Fatalf("stopped %q, leases of %q, events %q", w.downs(), stackLeases(t, q), w.stackEvents())
	}
}

// A stack that could not be stopped keeps its lease and is tried again.
func TestStackStopIsTriedAgain(t *testing.T) {
	w, q := stackWorld(t, "1.1")
	r, _ := stackRunner(t, w)
	w.dock.downErr = errors.New("docker is away")
	w.idle(q, w.up(q, "1.1"), time.Time{})
	w.clock.Advance(queue.DefaultIdle)
	look := func() {
		r.lookStacks(q)
		until(t, "the try", func() bool { r.stk.mu.Lock(); defer r.stk.mu.Unlock(); return len(r.stk.busy) == 0 })
	}
	look()
	if stackLeases(t, q) != "1.1" || len(w.stackEvents()) != 0 {
		t.Fatalf("leases of %q, events %q", stackLeases(t, q), w.stackEvents())
	}
	w.dock.downErr = nil
	look()
	if stackLeases(t, q) != "" {
		t.Fatal("the lease is still there")
	}
}

// The supervisor waits for the lock of the package's checks before it stops the containers.
func TestStackStopWaitsForTheLock(t *testing.T) {
	w, q := stackWorld(t, "1.1")
	r, h := stackRunner(t, w)
	f, err := os.Create(filepath.Join(h.dir, stackLockFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	id := w.up(q, "1.1")
	w.idle(q, id, time.Time{})
	l := w.lease(q, id)
	done := make(chan struct{})
	go func() { defer close(done); r.takeDown(q, l, h, core.ContainersWhyIdle) }()
	until(t, "the wait", func() bool { return w.clock.Waiters() > 0 })
	if w.downs() != "" {
		t.Fatal("stopped under the lock of a check")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	w.clock.Advance(stackLockPoll)
	<-done
	if w.downs() != "repo-tp-1.1" {
		t.Fatalf("stopped %q", w.downs())
	}
}

// The events of a session's checks are in the run while the session runs, each once, half a line never.
func TestStackEventsAreCopiedLive(t *testing.T) {
	w, _ := stackWorld(t, "1.1")
	r, h := stackRunner(t, w)
	path := filepath.Join(h.dir, "checks", "events.jsonl")
	line := func(state string) string {
		b, err := json.Marshal(core.NewEvent(core.EvContainers, core.ContainersData{State: state}))
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	idle := line(core.ContainersIdle)
	writeFile(t, path, line(core.ContainersUp)+idle[:20])
	r.copyEvents(h.dir, 1, "1.1", h.span, false)
	r.copyEvents(h.dir, 1, "1.1", h.span, false)
	w.wantStackEvents("1.1 up")
	writeFile(t, path, line(core.ContainersUp)+idle)
	r.copyChecks(h.dir, 1, "1.1", h.span)
	w.wantStackEvents("1.1 up", "1.1 idle")
	left, _ := filepath.Glob(path + "*")
	if len(left) != 1 || left[0] != path+".copied" {
		t.Fatalf("files %v", left)
	}
}

// A waiting request of a graph run gets the score its package has now.
func TestStackRequestGetsTheScoreOfNow(t *testing.T) {
	g := newGraph(t, "a - feature", "b a docs", "c - docs")
	q := sharedQueue(t, g.world)
	r := settingsRunner(t, g.world, g.opts())
	a, c := g.request(q, "a"), g.request(q, "c")
	look := func() (int64, int64) {
		ls, err := q.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		r.scoreWaiting(q, ls)
		return g.lease(q, a).Score, g.lease(q, c).Score
	}
	sa, sc := look()
	if sa <= sc || sc <= 0 || sa != r.leaseScore("a", core.KindPackage) {
		t.Fatalf("scores a %d, c %d", sa, sc)
	}
	r.setGraphMerged([]core.PackageID{"a", "b"})
	if sa, sc = look(); sa != r.leaseScore("a", core.KindPackage) || sa >= sc {
		t.Fatalf("after the merge: scores a %d, c %d", sa, sc)
	}
}

// The [containers] settings of a changed config file are used from then on.
func TestStackSettingsAreLive(t *testing.T) {
	w, q := stackWorld(t, "1.1")
	cfg := newLiveConfig(t, baseConfig)
	r, _ := stackRunner(t, w)
	w.idle(q, w.up(q, "1.1"), time.Time{})
	cfg.write(baseConfig + "[containers]\nmode = \"session\"\nidle = \"10s\"\n")
	r.reloadSettings()
	if got := settingsEvents(t, w); len(got) != 1 || strings.Join(got[0], " ") != "containers.idle containers.mode" {
		t.Fatalf("settings.changed %v", got)
	}
	if c := r.pkgServices("1.1").class; c != "svc:db" {
		t.Fatalf("class %s", c)
	}
	w.clock.Advance(10 * time.Second)
	mine, _ := queue.ContainersOf(r.d.Queue) // q is another process's: it has the settings it was opened with
	r.lookStacks(mine)
	until(t, "the stop", func() bool { return stackLeases(t, q) == "" })
	w.wantStackEvents("1.1 stopped idle")
}

// The dry run says how the containers are counted.
func TestStackDryRun(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	withServices(t, w, "db", map[core.PackageID]string{"1.1": "none"})
	sharedQueue(t, w)
	o := w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	line := "containers only while a check needs them: class svc:db, memory estimate 2G (default)"
	if out := w.out.String(); strings.Count(out, line) != 2 || !strings.Contains(out, "services db, class bare") {
		t.Fatalf("dry run:\n%s", out)
	}
}
