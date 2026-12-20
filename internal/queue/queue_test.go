package queue

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

const G = int64(1 << 30)

var t0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

type fakeProbe struct {
	mu           sync.Mutex
	avail, total int64
}

func (p *fakeProbe) Available() (int64, error) { p.mu.Lock(); defer p.mu.Unlock(); return p.avail, nil }
func (p *fakeProbe) Total() (int64, error)     { p.mu.Lock(); defer p.mu.Unlock(); return p.total, nil }
func (p *fakeProbe) Cgroup(string) (int64, int64, error) {
	return 0, 0, core.ErrNotImplemented
}
func (p *fakeProbe) Tree(int) (int64, error) { return 0, nil }
func (p *fakeProbe) ScopesAvailable() bool   { return false }

type owners struct {
	mu   sync.Mutex
	dead map[int]bool
}

func (o *owners) alive(pid int, _ int64) bool { o.mu.Lock(); defer o.mu.Unlock(); return !o.dead[pid] }
func (o *owners) kill(pid int)                { o.mu.Lock(); defer o.mu.Unlock(); o.dead[pid] = true }

type env struct {
	home  string
	cfg   config.Memory
	probe *fakeProbe
	clock *core.FakeClock
	own   *owners
}

func newEnv(t *testing.T, avail, total int64) *env {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	return &env{
		home:  home,
		cfg:   config.Memory{Reserve: 6 * G, DefaultEstimate: 6 * G, MaxSessions: 4, Cap: true},
		probe: &fakeProbe{avail: avail, total: total},
		clock: core.NewFakeClock(t0),
		own:   &owners{dead: map[int]bool{}},
	}
}

func (e *env) open(t *testing.T, pid int) *Queue {
	t.Helper()
	q, err := OpenOptions(e.home, e.cfg, e.probe, Options{
		Clock: e.clock, PID: pid, Alive: e.own.alive, StartTime: func(int) int64 { return 1 },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	return q
}

func enq(t *testing.T, q *Queue, run string, pkg string, est int64, runMax int) string {
	t.Helper()
	id, err := q.Enqueue(core.LeaseRequest{RunID: run, Project: "proj", Pkg: core.PackageID(pkg), Kind: core.KindPackage, Estimate: est, RunMax: runMax})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func admit(t *testing.T, q *Queue, id string) (bool, string) {
	t.Helper()
	ok, reason, err := q.TryAdmit(id)
	if err != nil {
		t.Fatal(err)
	}
	return ok, reason
}

func mustAdmit(t *testing.T, q *Queue, id string) {
	t.Helper()
	if ok, reason := admit(t, q, id); !ok {
		t.Fatalf("lease %s waits: %s", id, reason)
	}
}

func mustWait(t *testing.T, q *Queue, id, want string) string {
	t.Helper()
	ok, reason := admit(t, q, id)
	if ok {
		t.Fatalf("lease %s granted; want a wait with %q", id, want)
	}
	if !strings.Contains(reason, want) {
		t.Fatalf("lease %s waits with %q; want %q in it", id, reason, want)
	}
	return reason
}

func TestEstimate(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	if got := q.Estimate("proj", core.KindPackage, "stack", 0); got != 6*G {
		t.Fatalf("default = %s", config.FormatSize(got))
	}
	if got := q.Estimate("proj", core.KindPackage, "stack", 3*G); got != 3*G {
		t.Fatalf("plan-fixed 3G = %s", config.FormatSize(got))
	}
	if got := q.Estimate("proj", core.KindPackage, "stack", G); got != 2*G {
		t.Fatalf("plan-fixed 1G = %s, want the 2G floor", config.FormatSize(got))
	}
	e.cfg.DefaultEstimate = G
	if got := e.open(t, 100).Estimate("proj", core.KindPackage, "stack", 0); got != 2*G {
		t.Fatalf("default of 1G = %s, want the 2G floor", config.FormatSize(got))
	}

	// Twelve peaks: 100G, 100G, then 1G..10G. Only the last ten count: p90 is 9G.
	for _, p := range []int64{100, 100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10} {
		id := enq(t, q, "r1", "1.1", 2*G, 0)
		if err := q.Release(id, p*G); err != nil {
			t.Fatal(err)
		}
	}
	want := int64(11113227879) // ceil(1.15 x 9G)
	if got := q.Estimate("proj", core.KindPackage, "stack", 0); got < want-1 || got > want {
		t.Fatalf("learned = %d, want 1.15 x 9G = %d", got, want)
	}
	if got := q.Estimate("proj", core.KindPackage, "stack", 4*G); got != 4*G {
		t.Fatalf("plan-fixed beats learned: got %s", config.FormatSize(got))
	}
	if got := q.Estimate("proj", core.KindIntegration, "stack", 0); got != 6*G {
		t.Fatalf("integration learns apart from packages: got %s", config.FormatSize(got))
	}
	if got := q.Estimate("other", core.KindPackage, "stack", 0); got != 6*G {
		t.Fatalf("another project learns apart: got %s", config.FormatSize(got))
	}

	// Small peaks: the learned estimate is held at 2 GB.
	for i := 0; i < 10; i++ {
		id, _ := q.Enqueue(core.LeaseRequest{RunID: "r", Project: "small", Pkg: "1.1", Kind: core.KindIntegration, Estimate: 2 * G})
		if err := q.Release(id, 100<<20); err != nil {
			t.Fatal(err)
		}
	}
	if got := q.Estimate("small", core.KindIntegration, "stack", 0); got != 2*G {
		t.Fatalf("learned from small peaks = %s, want 2G", config.FormatSize(got))
	}
	st := readFile(t, e.home)
	if n := len(st.Peaks["proj/package"]); n != LearnWindow {
		t.Fatalf("%d peaks kept, want %d", n, LearnWindow)
	}
}

func TestGrantAndMemoryWait(t *testing.T) {
	e := newEnv(t, 20*G, 64*G) // free: 20 - 6 = 14G
	q := e.open(t, 100)
	a := enq(t, q, "r1", "1.1", 10*G, 3)
	mustAdmit(t, q, a)
	if ok, _ := admit(t, q, a); !ok {
		t.Fatal("a running lease must stay admitted")
	}
	b := enq(t, q, "r1", "1.2", 6*G, 3)
	r := mustWait(t, q, b, "memory: needs 6G, 4G free")
	if !strings.Contains(r, "headroom") {
		t.Fatalf("reason %q does not name the headroom", r)
	}
	// The snapshot shows the running lease first and the reason of the waiting one.
	ls, err := q.Snapshot()
	if err != nil || len(ls) != 2 || ls[0].ID != a || ls[0].State != StateRunning || ls[1].ID != b || ls[1].Reason != r {
		t.Fatalf("snapshot = %+v, %v", ls, err)
	}
	if ls[0].StartedAt.IsZero() || !ls[1].StartedAt.IsZero() || !ls[1].EnqueuedAt.Equal(t0) || ls[0].OwnerPID != 100 {
		t.Fatalf("snapshot times/owner: %+v", ls)
	}
	if err := q.Release(a, 9*G); err != nil {
		t.Fatal(err)
	}
	mustAdmit(t, q, b)
}

func TestHeadroomOfRunningLeases(t *testing.T) {
	e := newEnv(t, 20*G, 64*G)
	q := e.open(t, 100)
	a := enq(t, q, "r1", "1.1", 8*G, 0)
	mustAdmit(t, q, a)
	b := enq(t, q, "r1", "1.2", 7*G, 0)
	mustWait(t, q, b, "memory") // 20 - 6 - 8 headroom = 6G free
	// a now uses 8G of its 8G: MemAvailable already shows it and no headroom is left.
	if err := q.Used(a, 8*G); err != nil {
		t.Fatal(err)
	}
	mustAdmit(t, q, b)
	if err := q.Used("nope", 1); err == nil {
		t.Fatal("Used of an unknown lease: no error")
	}
}

func TestMaxSessionsAndRunMax(t *testing.T) {
	e := newEnv(t, 200*G, 256*G)
	e.cfg.MaxSessions = 2
	q := e.open(t, 100)
	a := enq(t, q, "r1", "1.1", 2*G, 1)
	mustAdmit(t, q, a)
	b := enq(t, q, "r1", "1.2", 2*G, 1)
	mustWait(t, q, b, "run max: 1 of 1")
	c := enq(t, q, "r2", "1.1", 2*G, 3)
	mustAdmit(t, q, c) // b's run is full: b holds nobody up
	d := enq(t, q, "r3", "1.1", 2*G, 3)
	mustWait(t, q, d, "max_sessions: 2 of 2")
	q.Release(c, 0)
	mustAdmit(t, q, d)
}

func TestFirstComeFirstServedAcrossRuns(t *testing.T) {
	e := newEnv(t, 30*G, 64*G)
	qa := e.open(t, 100)
	qb := e.open(t, 200)
	a := enq(t, qa, "runA", "1.1", 6*G, 3)
	e.clock.Advance(time.Second)
	b := enq(t, qb, "runB", "1.1", 6*G, 3)
	mustWait(t, qb, b, "first come, first served: behind "+a)
	mustAdmit(t, qa, a)
	mustAdmit(t, qb, b)
}

func TestTenMinuteRule(t *testing.T) {
	e := newEnv(t, 16*G, 64*G) // free: 10G
	q := e.open(t, 100)
	head := enq(t, q, "r1", "1.1", 20*G, 0)
	mustWait(t, q, head, "memory: needs 20G")
	e.clock.Advance(time.Minute)
	small := enq(t, q, "r2", "2.1", 4*G, 0)
	mustAdmit(t, q, small) // head does not fit, small does, head waited 1 minute
	e.clock.Advance(9 * time.Minute)
	small2 := enq(t, q, "r2", "2.2", 4*G, 0)
	mustWait(t, q, small2, "which has waited 10m0s for memory; nothing passes it now")
	// Once the head is released, small2 goes.
	q.Release(head, 0)
	mustAdmit(t, q, small2)
}

func TestDeadOwnerReleased(t *testing.T) {
	e := newEnv(t, 20*G, 64*G)
	dying := e.open(t, 111)
	a := enq(t, dying, "r1", "1.1", 12*G, 0)
	mustAdmit(t, dying, a)
	waiting := enq(t, dying, "r1", "1.2", 12*G, 0)
	other := e.open(t, 222)
	b := enq(t, other, "r2", "1.1", 12*G, 0)
	mustWait(t, other, b, "")
	e.own.kill(111)
	mustAdmit(t, other, b)
	ls, err := other.Snapshot()
	if err != nil || len(ls) != 1 || ls[0].ID != b {
		t.Fatalf("snapshot after the owner died = %+v, %v", ls, err)
	}
	if _, _, err := other.TryAdmit(waiting); err == nil {
		t.Fatal("TryAdmit of a released lease: no error")
	}
	if err := other.Release(a, 0); err == nil {
		t.Fatal("Release of a released lease: no error")
	}
}

func TestProcAlive(t *testing.T) {
	pid := os.Getpid()
	st := procStart(pid)
	if st == 0 {
		t.Skip("no /proc on this machine")
	}
	if !procAlive(pid, st) {
		t.Fatal("this process is not alive")
	}
	if procAlive(pid, st+1) {
		t.Fatal("same pid, other start time: alive")
	}
	if procAlive(0, 0) || procAlive(1<<30, 0) {
		t.Fatal("no such process: alive")
	}
}

func TestNever(t *testing.T) {
	e := newEnv(t, 16*G, 16*G)
	q := e.open(t, 100)
	big := enq(t, q, "r1", "1.1", 12*G, 0)
	r := mustWait(t, q, big, "never: needs 12G")
	if !strings.HasPrefix(r, "never") {
		t.Fatalf("reason %q does not start with never", r)
	}
	// A never-fitting request holds nobody up.
	small := enq(t, q, "r1", "1.2", 4*G, 0)
	e.clock.Advance(time.Hour)
	mustAdmit(t, q, small)
}

func TestForce(t *testing.T) {
	e := newEnv(t, 8*G, 16*G) // free: 2G
	e.cfg.MaxSessions = 1
	q := e.open(t, 100)
	// Without Force, 30G never fits a 16G machine.
	plain := enq(t, q, "r0", "1.0", 30*G, 3)
	mustWait(t, q, plain, "never")
	q.Release(plain, 0)
	// Forced: granted although memory says no.
	id, err := q.Enqueue(core.LeaseRequest{RunID: "r1", Project: "p", Pkg: "1.1", Kind: core.KindPackage, Estimate: 30 * G, RunMax: 3, Force: true})
	if err != nil {
		t.Fatal(err)
	}
	mustAdmit(t, q, id)
	// Forced, but max_sessions (1) still holds.
	id2, _ := q.Enqueue(core.LeaseRequest{RunID: "r1", Project: "p", Pkg: "1.2", Kind: core.KindPackage, Estimate: 2 * G, RunMax: 3, Force: true})
	mustWait(t, q, id2, "max_sessions")
	ls, _ := q.Snapshot()
	if len(ls) != 2 || !ls[0].Force || !ls[1].Force {
		t.Fatalf("Force is not kept in the file: %+v", ls)
	}
	q.Release(id, 0)
	mustAdmit(t, q, id2)
}

func TestEnqueueNeedsEstimate(t *testing.T) {
	e := newEnv(t, 8*G, 16*G)
	if _, err := e.open(t, 100).Enqueue(core.LeaseRequest{RunID: "r", Pkg: "1.1"}); err == nil {
		t.Fatal("no estimate: no error")
	}
}

func TestOpenDefault(t *testing.T) {
	home := t.TempDir()
	q, err := Open(filepath.Join(home, "sub"), config.Default().Memory, &fakeProbe{avail: 64 * G, total: 64 * G})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	id, err := q.Enqueue(core.LeaseRequest{RunID: "r", Project: "p", Pkg: "1.1", Kind: core.KindPackage, Estimate: 2 * G, RunMax: 3})
	if err != nil {
		t.Fatal(err)
	}
	if ok, r, err := q.TryAdmit(id); !ok || err != nil {
		t.Fatalf("own process as owner: %v %q %v", ok, r, err)
	}
	for _, f := range []string{FileName, LockName} {
		if _, err := os.Stat(filepath.Join(home, "sub", f)); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, home string) *state {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, FileName))
	if err != nil {
		t.Fatal(err)
	}
	st := &state{}
	if err := json.Unmarshal(b, st); err != nil {
		t.Fatalf("queue.json does not parse: %v\n%s", err, b)
	}
	return st
}

func TestFileFormat(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	a := enq(t, q, "r1", "1.1", 3*G, 2)
	mustAdmit(t, q, a)
	if err := q.Used(a, G); err != nil {
		t.Fatal(err)
	}
	b := enq(t, q, "r1", "1.2", 3*G, 2)
	if err := q.Release(b, 5*G); err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Leases []map[string]any   `json:"leases"`
		Peaks  map[string][]int64 `json:"peaks"`
	}
	data, _ := os.ReadFile(filepath.Join(e.home, FileName))
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw.Leases) != 1 || raw.Leases[0]["ID"] != a || raw.Leases[0]["RunID"] != "r1" || raw.Leases[0]["State"] != StateRunning {
		t.Fatalf("leases = %v", raw.Leases)
	}
	if p := raw.Peaks["proj/package"]; len(p) != 1 || p[0] != 5*G {
		t.Fatalf("peaks = %v", raw.Peaks)
	}
	// A second queue on the same home sees the same file.
	ls, err := e.open(t, 200).Snapshot()
	if err != nil || len(ls) != 1 || ls[0].ID != a || ls[0].RunMax != 2 || !ls[0].EnqueuedAt.Equal(t0) {
		t.Fatalf("snapshot from another queue = %+v, %v", ls, err)
	}
}

func TestOldDatabaseDeleted(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	for _, f := range []string{"queue.db", "queue.db-wal", "queue.db-shm"} {
		if err := os.WriteFile(filepath.Join(e.home, f), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.open(t, 100)
	left, _ := filepath.Glob(filepath.Join(e.home, "queue.db*"))
	if len(left) != 0 {
		t.Fatalf("old database files left: %v", left)
	}
}

func TestDamagedFile(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	var warned []string
	q, err := OpenOptions(e.home, e.cfg, e.probe, Options{
		Clock: e.clock, PID: 100, Alive: e.own.alive, StartTime: func(int) int64 { return 1 },
		Warn: func(m string) { warned = append(warned, m) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	a := enq(t, q, "r1", "1.1", 3*G, 0)
	mustAdmit(t, q, a)
	queued := enq(t, q, "r1", "1.2", 3*G, 0)
	bad := []byte(`{"leases": [{"ID": "L1"`)
	if err := os.WriteFile(filepath.Join(e.home, FileName), bad, 0o644); err != nil {
		t.Fatal(err)
	}
	// Any look at the queue moves the damaged file aside and starts a new one.
	ls, err := q.Snapshot()
	if err != nil || len(ls) != 0 {
		t.Fatalf("snapshot after damage = %+v, %v", ls, err)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], BadName) {
		t.Fatalf("warnings = %q", warned)
	}
	if got, _ := os.ReadFile(filepath.Join(e.home, BadName)); string(got) != string(bad) {
		t.Fatalf("queue.json.bad = %q", got)
	}
	readFile(t, e.home) // the new file parses
	// The running lease samples memory: it is back in the file, running, with its use.
	if err := q.Used(a, 2*G); err != nil {
		t.Fatal(err)
	}
	st := readFile(t, e.home)
	if len(st.Leases) != 1 || st.Leases[0].ID != a || st.Leases[0].State != StateRunning || st.Leases[0].Used != 2*G {
		t.Fatalf("after the sample: %+v", st.Leases)
	}
	// The waiting lease asks again and is back too.
	mustAdmit(t, q, queued)
	if ls, _ := q.Snapshot(); len(ls) != 2 {
		t.Fatalf("after TryAdmit: %+v", ls)
	}
	// A lease of another queue is not invented.
	if err := e.open(t, 200).Used("Lnope", 1); err == nil {
		t.Fatal("Used of an unknown lease: no error")
	}
}

// A reader that reads queue.json without the lock never sees half of it.
func TestConcurrentReader(t *testing.T) {
	e := newEnv(t, 1024*G, 1024*G)
	e.cfg.MaxSessions = 1000
	q := e.open(t, 100)
	mustAdmit(t, q, enq(t, q, "r0", "0.0", 2*G, 0))
	stop := make(chan struct{})
	done := make(chan error)
	go func() {
		reads := 0
		for {
			select {
			case <-stop:
				if reads == 0 {
					done <- fmt.Errorf("the reader never read")
				} else {
					done <- nil
				}
				return
			default:
			}
			b, err := os.ReadFile(filepath.Join(e.home, FileName))
			if err != nil {
				done <- err
				return
			}
			var st state
			if err := json.Unmarshal(b, &st); err != nil {
				done <- fmt.Errorf("half a file (%d bytes): %v", len(b), err)
				return
			}
			reads++
		}
	}()
	for i := 0; i < 300; i++ {
		id := enq(t, q, "r1", strconv.Itoa(i), 2*G, 0)
		mustAdmit(t, q, id)
		if i%2 == 0 {
			q.Release(id, int64(i+1)*G)
		}
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Two (here eight) processes admitting at once never grant more than fits.
const helperEnv = "WAVEGO_QUEUE_HELPER"

func TestHelperProcess(t *testing.T) {
	spec := os.Getenv(helperEnv)
	if spec == "" {
		t.Skip("helper for TestConcurrentProcesses")
	}
	parts := strings.Split(spec, "|") // home|run|gate
	cfg := config.Memory{Reserve: 6 * G, DefaultEstimate: 6 * G, MaxSessions: 100}
	q, err := Open(parts[0], cfg, &fakeProbe{avail: 6*G + 25*G, total: 64 * G})
	if err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	id, err := q.Enqueue(core.LeaseRequest{RunID: parts[1], Project: "p", Pkg: "1.1", Kind: core.KindPackage, Estimate: 10 * G, RunMax: 100})
	if err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	granted := false
	for i := 0; i < 200 && !granted; i++ {
		ok, _, err := q.TryAdmit(id)
		if err != nil {
			fmt.Println("error", err)
			os.Exit(1)
		}
		granted = ok
		if !ok {
			time.Sleep(2 * time.Millisecond)
		}
	}
	fmt.Println("granted", granted)
	// Hold the lease until the parent has read every answer, so no lease is released as dead meanwhile.
	for i := 0; i < 5000; i++ {
		if _, err := os.Stat(parts[2]); err == nil {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	os.Exit(0)
}

func TestConcurrentProcesses(t *testing.T) {
	home := t.TempDir()
	gate := filepath.Join(home, "gate")
	// Open once first, as the parent of a run would.
	q, err := Open(home, config.Memory{Reserve: 6 * G}, &fakeProbe{avail: 64 * G, total: 64 * G})
	if err != nil {
		t.Fatal(err)
	}
	q.Close()
	const n = 8
	var cmds []*exec.Cmd
	var outs []*bufio.Reader
	for i := 0; i < n; i++ {
		c := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		c.Env = append(os.Environ(), helperEnv+"="+home+"|run"+strconv.Itoa(i)+"|"+gate)
		out, err := c.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		c.Stderr = os.Stderr
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, c)
		outs = append(outs, bufio.NewReader(out))
	}
	granted := 0
	for i, r := range outs {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("child %d: %v", i, err)
		}
		switch strings.TrimSpace(line) {
		case "granted true":
			granted++
		case "granted false":
		default:
			t.Errorf("child %d: %s", i, line)
		}
	}
	os.WriteFile(gate, nil, 0o644)
	for _, c := range cmds {
		c.Wait()
	}
	// 25G free and 10G each: exactly two fit.
	if granted != 2 {
		t.Fatalf("%d of %d processes granted; want exactly 2", granted, n)
	}
}

func TestZeroPeakNotLearned(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	for i := 0; i < 3; i++ {
		if err := q.Release(enq(t, q, "r1", "1.1", 6*G, 0), 0); err != nil {
			t.Fatal(err)
		}
	}
	if got := q.Estimate("proj", core.KindPackage, "stack", 0); got != 6*G {
		t.Fatalf("after zero peaks: %s, want the 6G default", config.FormatSize(got))
	}
	if p := readFile(t, e.home).Peaks["proj/package"]; len(p) != 0 {
		t.Fatalf("zero peaks recorded: %v", p)
	}
	// Zeros after a real peak change nothing either.
	q.Release(enq(t, q, "r1", "1.2", 6*G, 0), 4*G)
	learned := q.Estimate("proj", core.KindPackage, "stack", 0)
	q.Release(enq(t, q, "r1", "1.3", 6*G, 0), 0)
	if got := q.Estimate("proj", core.KindPackage, "stack", 0); got != learned {
		t.Fatalf("zero peak changed the estimate: %d, was %d", got, learned)
	}
}

func TestNextEnqueueUsesLearnedFigure(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	// Two packages of one run: the first finishes with a 3G peak before the second is enqueued.
	est := q.Estimate("proj", core.KindPackage, "stack", 0)
	if est != 6*G {
		t.Fatalf("first estimate %s", config.FormatSize(est))
	}
	first := enq(t, q, "r1", "1.1", est, 0)
	mustAdmit(t, q, first)
	if err := q.Release(first, 3*G); err != nil {
		t.Fatal(err)
	}
	want := int64(math.Ceil(LearnFactor * float64(3*G)))
	est = q.Estimate("proj", core.KindPackage, "stack", 0)
	second := enq(t, q, "r1", "1.2", est, 0)
	leases, _ := q.Snapshot()
	if len(leases) != 1 || leases[0].ID != second || leases[0].Estimate != want {
		t.Fatalf("second lease = %+v; want estimate %d learned from one peak", leases, want)
	}
	// Another process sees it too.
	if got := e.open(t, 200).Estimate("proj", core.KindPackage, "stack", 0); got != want {
		t.Fatalf("another process: %d, want %d", got, want)
	}
}

func TestEstimates(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	q := e.open(t, 100)
	if rows, err := q.Estimates(); err != nil || len(rows) != 0 {
		t.Fatalf("empty queue: %v %v", rows, err)
	}
	for i := 1; i <= 12; i++ {
		q.Release(enq(t, q, "r1", "1.1", 6*G, 0), int64(i)*G)
	}
	q.Release(enq(t, q, "r1", "1.1", 6*G, 0), 0) // not counted
	waiting, _ := q.Enqueue(core.LeaseRequest{RunID: "r2", Project: "example-app", Pkg: "1.1", Kind: core.KindIntegration, Estimate: 6 * G})
	rows, err := q.Estimates()
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	app, proj := rows[0], rows[1]
	if app.Project != "example-app" || app.Kind != core.KindIntegration || app.Source != core.EstimateDefault ||
		app.Estimate != 6*G || len(app.Peaks) != 0 {
		t.Fatalf("default row = %+v", app)
	}
	if proj.Project != "proj" || proj.Kind != core.KindPackage || proj.Source != core.EstimateLearned ||
		len(proj.Peaks) != LearnWindow || proj.Peaks[0] != 3*G || proj.Peaks[9] != 12*G {
		t.Fatalf("learned row = %+v", proj)
	}
	if proj.Estimate != q.Estimate("proj", core.KindPackage, "stack", 0) {
		t.Fatalf("row estimate %d, Estimate %d", proj.Estimate, q.Estimate("proj", core.KindPackage, "stack", 0))
	}
	q.Release(waiting, 0)
	if rows, _ := q.Estimates(); len(rows) != 1 {
		t.Fatalf("after release: %+v", rows)
	}
}
