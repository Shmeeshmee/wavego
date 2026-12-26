package queue

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const stackEst = 27 * G / 10

// enqStack is a container request a second after the request before it.
func enqStack(t *testing.T, e *env, q *Queue, run, pkg string, est, score int64) string {
	t.Helper()
	e.clock.Advance(time.Second)
	id, err := q.Enqueue(core.LeaseRequest{RunID: run, Project: "proj", Pkg: core.PackageID(pkg), Kind: kindContainers,
		Estimate: est, Class: "svc:cache,db", Services: []string{"cache", "db"}, Score: score})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func setIdle(t *testing.T, q *Queue, id string, since, hold time.Time) {
	t.Helper()
	if err := q.SetIdle(id, since, hold); err != nil {
		t.Fatal(err)
	}
}

// toStop is the packages IdleToStop names for owner.
func toStop(t *testing.T, q *Queue, owner int) string {
	t.Helper()
	ls, err := q.IdleToStop(owner)
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, l := range ls {
		s = append(s, string(l.Pkg))
	}
	return strings.Join(s, " ")
}

// Twelve sessions of 1 GB and five stacks of 2.7 GB fit in 30 GB with 4 GB kept free; the sixth stack waits.
func TestSessionsAndStacksShareTheMemory(t *testing.T) {
	e := newEnv(t, 30*G, 30*G)
	e.cfg.Reserve, e.cfg.MaxSessions = 4*G, 12
	q := e.open(t, 100)
	for range 12 {
		mustAdmit(t, q, enqClass(t, q, "s", core.ClassBare, G))
	}
	first := ""
	for range 5 {
		id := enqStack(t, e, q, "r1", "c", stackEst, 0)
		mustAdmit(t, q, id)
		if first == "" {
			first = id
		}
	}
	sixth := enqStack(t, e, q, "r1", "c6", stackEst, 0)
	mustWait(t, q, sixth, "memory: needs")
	if use, err := q.Containers(); err != nil || use != (core.ContainerUse{Stacks: 5, Bytes: 5 * stackEst, Waiting: 1}) {
		t.Fatalf("use %+v, %v", use, err)
	}
	// What a stack uses is gone from the available memory and no longer counted as its headroom.
	e.probe.avail -= 2 * G
	if err := q.Used(first, 2*G); err != nil {
		t.Fatal(err)
	}
	mustWait(t, q, sixth, "memory: needs")
	if use, _ := q.Containers(); use.Bytes != 4*stackEst+2*G {
		t.Fatalf("bytes %d", use.Bytes)
	}
	e.probe.avail += 2 * G
	if err := q.Release(first, 0); err != nil {
		t.Fatal(err)
	}
	mustAdmit(t, q, sixth)
}

// containers.max limits the stacks and only them.
func TestContainersMax(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	e.cfg.MaxSessions = 1
	q := e.open(t, 100)
	q.SetContainers(1, 0)
	mustAdmit(t, q, enq(t, q, "r1", "s1", G, 1))
	a := enqStack(t, e, q, "r1", "a", 2*G, 0)
	mustAdmit(t, q, a) // max_sessions and the run's max are not a stack's
	b := enqStack(t, e, q, "r1", "b", 2*G, 0)
	mustWait(t, q, b, "containers.max: 1 of 1")
	// A request that waits for the limit holds no session up.
	e.cfg.MaxSessions = 2
	q.SetMemory(e.cfg)
	mustAdmit(t, q, enq(t, q, "r1", "s2", G, 0))
	// It needs the idle stack's place, not its memory.
	setIdle(t, q, a, e.clock.Now(), time.Time{})
	if got := toStop(t, q, 100); got != "a" {
		t.Fatalf("to stop %q", got)
	}
}

// Within a run the higher score of now goes first, between runs the older request, and containers go before
// sessions.
func TestContainerOrder(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	sess := enqScore(t, e, q, "r1", "sess", 2*G, 900)
	low := enqStack(t, e, q, "r1", "low", 2*G, 10)
	high := enqStack(t, e, q, "r1", "high", 2*G, 20)
	other := enqStack(t, e, q, "r2", "other", 2*G, 500)
	if got := queued(t, q); got != "high low other sess " {
		t.Fatalf("order %q", got)
	}
	if err := q.SetScore(low, 30); err != nil {
		t.Fatal(err)
	}
	if got := queued(t, q); got != "low high other sess " {
		t.Fatalf("order after SetScore %q", got)
	}
	for id, want := range map[string][2]int{low: {1, 3}, high: {2, 3}, other: {3, 3}, sess: {1, 1}} {
		if p, of, err := q.Place(id); err != nil || [2]int{p, of} != want {
			t.Errorf("place of %s: %d of %d, %v; want %v", id, p, of, err, want)
		}
	}
	mustWait(t, q, sess, "containers before sessions: behind "+low)
	mustWait(t, q, high, "longest chain first: behind "+low)
	mustWait(t, q, other, "first come, first served: behind "+low)
	mustAdmit(t, q, low)
	if p, of, err := q.Place(low); err != nil || p != 0 || of != 2 {
		t.Errorf("place of a running lease: %d of %d, %v", p, of, err)
	}
	mustAdmit(t, q, high)
	mustAdmit(t, q, other)
	mustAdmit(t, q, sess)
	if _, _, err := q.Place("none"); err == nil {
		t.Error("place of an unknown lease")
	}
}

// No session passes a stack that waits for memory; a smaller stack does, for ten minutes.
func TestOvertakingAContainerRequest(t *testing.T) {
	e := newEnv(t, 16*G, 64*G) // 10 GB free
	q := e.open(t, 100)
	big := enqStack(t, e, q, "r1", "big", 12*G, 0)
	small := enqStack(t, e, q, "r2", "small", 2*G, 0)
	late := enqStack(t, e, q, "r2", "late", 2*G, 0)
	mustWait(t, q, big, "memory: needs")
	mustAdmit(t, q, small)
	for range 3 {
		e.clock.Advance(4 * time.Minute)
		if err := errors.Join(q.Touch(big), q.Touch(late)); err != nil {
			t.Fatal(err)
		}
	}
	mustWait(t, q, late, "nothing passes it now")
	if err := q.Release(late, 0); err != nil {
		t.Fatal(err)
	}
	mustWait(t, q, enq(t, q, "r3", "sess", 2*G, 0), "containers before sessions: behind "+big)
}

func TestUntouchedRequestIsGone(t *testing.T) {
	e := newEnv(t, 8*G, 64*G)
	q, other := e.open(t, 100), e.open(t, 200)
	gone := enqStack(t, e, q, "r1", "gone", 4*G, 0)
	touched := enqStack(t, e, q, "r1", "touched", 4*G, 0)
	asked := enqStack(t, e, q, "r1", "asked", 4*G, 0)
	sess := enq(t, q, "r1", "sess", 4*G, 0)
	e.clock.Advance(TouchLimit - 3*time.Second)
	if err := other.Touch(touched); err != nil { // the next check is another process
		t.Fatal(err)
	}
	mustWait(t, other, asked, "memory")
	if got := queued(t, other); got != "gone touched asked sess " {
		t.Fatalf("before the limit %q", got)
	}
	e.clock.Advance(3 * time.Second)
	if got := queued(t, other); got != "touched asked sess " {
		t.Fatalf("at the limit %q", got)
	}
	if err := q.Touch(gone); err == nil {
		t.Error("a request that is gone was touched")
	}
	if _, _, err := q.TryAdmit(gone); err == nil || !strings.Contains(err.Error(), "enqueue again") {
		t.Errorf("a request that is gone was tried: %v", err)
	}
	e.clock.Advance(time.Hour) // a session's request is never given up
	if got := queued(t, q); got != "sess " {
		t.Fatalf("after an hour %q", got)
	}
	mustWait(t, q, sess, "memory")
}

// A check asks for its supervisor: the lease is that process's and goes with it, not with the check.
func TestLeaseOfAnotherOwner(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	check, sup := e.open(t, 300), e.open(t, 100)
	id, err := check.Enqueue(core.LeaseRequest{RunID: "r1", Project: "proj", Pkg: "1.1", Kind: kindContainers, Estimate: 2 * G,
		OwnerPID: 100, OwnerStart: 7, Services: []string{"db"}})
	if err != nil {
		t.Fatal(err)
	}
	mustAdmit(t, check, id)
	e.own.kill(300)
	ls, err := sup.Snapshot()
	if err != nil || len(ls) != 1 || ls[0].OwnerPID != 100 || len(ls[0].Services) != 1 || ls[0].Services[0] != "db" {
		t.Fatalf("after the check ended: %+v, %v", ls, err)
	}
	if st := readFile(t, e.home); st.Leases[0].OwnerStart != 7 {
		t.Fatalf("owner start %d", st.Leases[0].OwnerStart)
	}
	// Released by its owner, it does not come back through the check that asked for it.
	if err := sup.Release(id, 0); err != nil {
		t.Fatal(err)
	}
	if err := check.Used(id, G); err == nil {
		t.Error("a released lease came back")
	}

	setIdle(t, sup, admitted(t, e, sup, "r1", "1.1"), e.clock.Now(), time.Time{})
	e.own.kill(100)
	if ls, err := e.open(t, 200).Snapshot(); err != nil || len(ls) != 0 {
		t.Fatalf("a dead owner's leases: %+v, %v", ls, err)
	}
}

// admitted is a stack of 4 GB that runs.
func admitted(t *testing.T, e *env, q *Queue, run, pkg string) string {
	t.Helper()
	id := enqStack(t, e, q, run, pkg, 4*G, 0)
	mustAdmit(t, q, id)
	return id
}

func TestIdleStackStopsWhenItsTimeIsOver(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q, other := e.open(t, 100), e.open(t, 200)
	idle, held, busy := admitted(t, e, q, "r1", "idle"), admitted(t, e, q, "r1", "held"), admitted(t, e, q, "r1", "busy")
	setIdle(t, other, admitted(t, e, other, "r2", "other"), e.clock.Now(), time.Time{})
	now := e.clock.Now()
	setIdle(t, q, idle, now, time.Time{})
	setIdle(t, q, held, now, now.Add(10*time.Minute))
	setIdle(t, q, busy, now, time.Time{})
	setIdle(t, q, busy, time.Time{}, time.Time{})
	e.clock.Advance(DefaultIdle - time.Second)
	if got := toStop(t, q, 100); got != "" {
		t.Fatalf("too early: %q", got)
	}
	e.clock.Advance(time.Second)
	if got := toStop(t, q, 100); got != "idle" {
		t.Fatalf("over their time: %q", got)
	}
	// Named, it cannot be used again, and it is named until it is released.
	if err := q.SetIdle(idle, time.Time{}, time.Time{}); !errors.Is(err, ErrStopping) {
		t.Fatalf("in use while it stops: %v", err)
	}
	if got := toStop(t, q, 100); got != "idle" {
		t.Fatalf("named again: %q", got)
	}
	// An owner that did not stop it in time: it may be used again.
	e.clock.Advance(StackStopLimit)
	setIdle(t, q, idle, time.Time{}, time.Time{})
	if got := toStop(t, q, 100); got != "" {
		t.Fatalf("in use again: %q", got)
	}
	e.clock.Advance(10 * time.Minute)
	if got := toStop(t, q, 100); got != "held" {
		t.Fatalf("after its hold: %q", got)
	}
	if err := q.SetIdle(enq(t, q, "r1", "s", G, 0), now, time.Time{}); err == nil {
		t.Error("a session was marked idle")
	}
	q.SetContainers(0, time.Hour)
	setIdle(t, q, busy, e.clock.Now().Add(-59*time.Minute), time.Time{})
	if got := toStop(t, q, 100); got != "held" { // named before
		t.Fatalf("containers.idle of an hour: %q", got)
	}
}

// An idle stack is named when another request, of any run, needs its memory; no more of them than it takes, the
// longest idle first, and never a held one or one in use.
func TestIdleStackMakesRoom(t *testing.T) {
	e := newEnv(t, 26*G, 64*G) // 20 GB: five stacks
	q, other := e.open(t, 100), e.open(t, 200)
	held, old, young := admitted(t, e, q, "r1", "held"), admitted(t, e, other, "r2", "old"), admitted(t, e, q, "r1", "young")
	admitted(t, e, q, "r1", "busy")
	admitted(t, e, q, "r1", "busy2")
	now := e.clock.Now()
	setIdle(t, q, held, now.Add(-2*time.Minute), now.Add(10*time.Minute))
	setIdle(t, other, old, now.Add(-time.Minute), time.Time{})
	setIdle(t, q, young, now, time.Time{})
	if a, b := toStop(t, q, 100), toStop(t, other, 200); a+b != "" {
		t.Fatalf("nobody waits: %q %q", a, b)
	}

	// 4 GB more: one stack is enough, and it is the other owner's.
	next := enqStack(t, e, q, "r1", "next", 4*G, 0)
	mustWait(t, q, next, "memory")
	if a, b := toStop(t, q, 100), toStop(t, other, 200); a != "" || b != "old" {
		t.Fatalf("one waits: %q %q", a, b)
	}
	if err := other.Release(old, 3*G); err != nil {
		t.Fatal(err)
	}
	mustAdmit(t, q, next)

	// A session that needs memory gets it too; one that waits for the run's max does not.
	mustAdmit(t, q, force(t, q, "r3"))
	enq(t, q, "r3", "full", 2*G, 1)
	if got := toStop(t, q, 100); got != "" {
		t.Fatalf("a session behind its run's max: %q", got)
	}
	sess := enq(t, q, "r4", "sess", 2*G, 0)
	if err := q.Pause(e.clock.Now().Add(time.Second), "limit"); err != nil {
		t.Fatal(err)
	}
	if got := toStop(t, q, 100); got != "" {
		t.Fatalf("while paused: %q", got)
	}
	e.clock.Advance(time.Second)
	if got := toStop(t, q, 100); got != "young" {
		t.Fatalf("a session waits: %q", got)
	}
	if err := q.Release(young, 0); err != nil {
		t.Fatal(err)
	}
	mustAdmit(t, q, sess)
}

// force is a session of 1 GB that is admitted without the memory test.
func force(t *testing.T, q *Queue, run string) string {
	t.Helper()
	id, err := q.Enqueue(core.LeaseRequest{RunID: run, Project: "proj", Pkg: "forced", Kind: core.KindPackage, Estimate: 1, RunMax: 1, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestGuardTakesIdleStackFirst(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q, other := e.open(t, 100), e.open(t, 200)
	busy, held := admitted(t, e, other, "r2", "busy"), admitted(t, e, other, "r2", "held")
	old, young := admitted(t, e, other, "r2", "old"), admitted(t, e, other, "r2", "young")
	now := e.clock.Now()
	setIdle(t, other, held, now.Add(-2*time.Minute), now.Add(time.Hour))
	setIdle(t, other, old, now.Add(-time.Minute), time.Time{})
	setIdle(t, other, young, now, time.Time{})
	e.clock.Advance(time.Second)
	sess := enq(t, q, "r1", "sess", 2*G, 0)
	mustAdmit(t, q, sess)

	pick := func(want string) {
		t.Helper()
		if a, ok, err := Pick(q, "r1"); err != nil || a.Lease != want || ok != (want != "") {
			t.Fatalf("picked %+v %v %v; want %q", a, ok, err, want)
		}
	}
	pick(old)
	pick("") // one request at a time
	if got := toStop(t, other, 200); got != "old" {
		t.Fatalf("to stop %q", got)
	}
	pick("") // it is being stopped
	if err := other.Release(old, 0); err != nil {
		t.Fatal(err)
	}
	pick(young)
	// A check takes the stack before its owner saw the request: the next choice is a session, not a stack in use.
	setIdle(t, other, young, time.Time{}, time.Time{})
	if got := toStop(t, other, 200); got != "" {
		t.Fatalf("in use again, to stop %q", got)
	}
	if err := q.RequestStop(busy, "r1"); !errors.Is(err, errStackInUse) {
		t.Fatalf("a stack in use: %v", err)
	}
	pick(sess)
}

// The guard leaves the sessions alone while an idle stack is going down.
func TestGuardWaitsForAStoppingStack(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	sess := enq(t, q, "r1", "sess", 2*G, 0)
	mustAdmit(t, q, sess)
	id := admitted(t, e, q, "r1", "a")
	setIdle(t, q, id, e.clock.Now(), time.Time{})
	e.clock.Advance(DefaultIdle)
	if got := toStop(t, q, 100); got != "a" {
		t.Fatalf("to stop %q", got)
	}
	if a, ok, err := Pick(q, "r1"); ok || err != nil {
		t.Fatalf("picked %+v, %v", a, err)
	}
	if err := q.Release(id, 0); err != nil {
		t.Fatal(err)
	}
	if a, ok, err := Pick(q, "r1"); !ok || err != nil || a.Lease != sess {
		t.Fatalf("picked %+v %v %v", a, ok, err)
	}
}

// Peaks of containers are learned under their own kind; "bare" sessions have a lower default and floor.
func TestEstimatesOfContainersAndBare(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	est := func(kind, class string, fixed, want int64) {
		t.Helper()
		if got := q.Estimate("proj", kind, class, fixed); got != want {
			t.Errorf("%s %s: %d, want %d", kind, class, got, want)
		}
	}
	est(kindContainers, "svc:cache,db", 0, 2*G)
	est(kindContainers, core.ClassStack, 0, 6*G)
	est(core.KindPackage, "svc:cache,db", 0, 6*G)
	est(core.KindPackage, core.ClassBare, 0, G)
	est(core.KindPackage, core.ClassBare, 1, G/2)
	if err := q.Release(admitted(t, e, q, "r1", "a"), 3*G); err != nil {
		t.Fatal(err)
	}
	learned := int64(math.Ceil(LearnFactor * float64(3*G)))
	est(kindContainers, "svc:cache,db", 0, learned)
	est(core.KindPackage, "svc:cache,db", 0, 6*G)
	if p := readFile(t, e.home).Peaks["proj/containers#svc:cache,db"]; len(p) != 1 || p[0] != 3*G {
		t.Errorf("peaks %v", p)
	}
	if rows, err := q.Estimates(); err != nil || len(rows) != 1 || rows[0].Kind != kindContainers || rows[0].Estimate != learned {
		t.Errorf("rows %+v, %v", rows, err)
	}
	if err := q.Release(enqClass(t, q, "1.1", core.ClassBare, G), 100<<20); err != nil {
		t.Fatal(err)
	}
	est(core.KindPackage, core.ClassBare, 0, G/2)
}

// The file only gains fields: the leases of an older wavego read as before, a session's lease is written without
// the new fields, and what an older wavego leaves out of a container request does not make it go.
func TestQueueFileBeforeContainers(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	path := filepath.Join(e.home, FileName)
	old := `{"leases":[` +
		`{"ID":"l1","RunID":"run-a","Project":"proj","Pkg":"1.1","Kind":"package","Estimate":6442450944,"RunMax":3,"Force":false,"Class":"","State":"running","EnqueuedAt":"2026-12-04T09:00:00Z","StartedAt":"2026-12-04T09:01:00Z","OwnerPID":100,"Reason":"","OwnerStart":1},` +
		`{"ID":"l2","RunID":"run-b","Project":"proj","Pkg":"2.1","Kind":"containers","Estimate":2147483648,"RunMax":0,"Force":false,"Class":"svc:db","State":"queued","EnqueuedAt":"2026-12-04T09:02:00Z","StartedAt":"0001-01-01T00:00:00Z","OwnerPID":100,"Reason":"waiting","OwnerStart":1}` +
		`],"peaks":{"proj/package":[1073741824]}}`
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	q := e.open(t, 100)
	ls, err := q.Snapshot()
	if err != nil || len(ls) != 2 || ls[0].ID != "l1" || !ls[0].Idle.IsZero() || ls[0].OwnerPID != 100 || ls[1].ID != "l2" {
		t.Fatalf("snapshot %+v, %v", ls, err)
	}
	e.clock.Advance(TouchLimit)
	if ls, _ := q.Snapshot(); len(ls) != 1 {
		t.Fatalf("untouched since it was first seen: %+v", ls)
	}
	var raw struct {
		Leases []map[string]any `json:"leases"`
	}
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &raw); err != nil || len(raw.Leases) != 1 {
		t.Fatalf("%s: %v", data, err)
	}
	if raw.Leases[0]["OwnerPID"] != float64(100) || raw.Leases[0]["OwnerStart"] != float64(1) {
		t.Errorf("owner in %v", raw.Leases[0])
	}
	for _, k := range []string{"Services", "Idle", "HoldUntil", "Touched", "Stopping"} {
		if v, ok := raw.Leases[0][k]; ok {
			t.Errorf("%s %v of a session's lease", k, v)
		}
	}
}

// The lease of a run's shared services is in use until its release: no time, no waiting request and no guard makes it
// a spare stack, whatever SetIdle said. It counts as one of the stacks at once.
func TestSharedServicesAreNeverSpare(t *testing.T) {
	e := newEnv(t, 40*G, 64*G)
	q := e.open(t, 100)
	q.SetContainers(1, time.Minute)
	id := admitted(t, e, q, "run-a", string(SharedPkg))
	setIdle(t, q, id, e.clock.Now(), time.Time{})
	wait := enqStack(t, e, q, "run-b", "2.1", 2*G, 0)
	e.clock.Advance(2 * time.Minute)
	if ok, why, err := q.TryAdmit(wait); ok || err != nil || !strings.Contains(why, "containers.max") {
		t.Fatalf("admitted %v: %s %v", ok, why, err)
	}
	if got := toStop(t, q, 100); got != "" {
		t.Fatalf("named for stopping: %s", got)
	}
	if adm, err := q.Admitted(); err != nil || len(adm) != 0 {
		t.Fatalf("the guard may choose %+v, %v", adm, err)
	}
	if err := q.RequestStop(id, "run-b"); err == nil {
		t.Fatal("the guard could ask for its stop")
	}
	if err := q.Release(id, 0); err != nil {
		t.Fatal(err)
	}
	if ok, why, err := q.TryAdmit(wait); !ok || err != nil {
		t.Fatalf("still waits after the release: %s %v", why, err)
	}
}
