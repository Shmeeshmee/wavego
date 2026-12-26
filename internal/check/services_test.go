package check

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

const gb = int64(1 << 30)

// svcDocker is a Docker with the compose services cache, db and web, all with a health check.
type svcDocker struct {
	core.Docker // nil: any other call is a test failure
	mu          sync.Mutex
	state       map[string]string // service: healthy, unhealthy or exited
	ups         []string
	stops       int
	upErr       error
	onUp        func(ctx context.Context)
}

func (d *svcDocker) ComposeServices(string) ([]string, error) {
	return []string{"cache", "db", "web"}, nil
}

func (d *svcDocker) Containers(string, string) ([]core.Container, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []core.Container
	for s, h := range d.state {
		c := core.Container{Service: s, State: "running", Health: h}
		if h == "exited" {
			c.State, c.Health = "exited", ""
		}
		out = append(out, c)
	}
	return out, nil
}

func (d *svcDocker) Up(ctx context.Context, _ string, services []string, wait time.Duration) error {
	if d.onUp != nil {
		d.onUp(ctx)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ups = append(d.ups, strings.Join(services, ",")+" "+wait.String())
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if services == nil {
		services = []string{"cache", "db", "web"}
	}
	for _, s := range services {
		d.state[s] = "healthy"
		if d.upErr != nil {
			d.state[s] = "unhealthy"
		}
	}
	return d.upErr
}

func (d *svcDocker) StopServices(string, string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stops++
	for s := range d.state {
		d.state[s] = "exited"
	}
	return nil
}

func (d *svcDocker) calls() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.ups, "; ")
}

type svcProbe struct{ core.MemProbe }

func (svcProbe) Available() (int64, error) { return 10 * gb, nil }
func (svcProbe) Total() (int64, error)     { return 10 * gb, nil }

// svcEnv is a machine with room for five stacks, a fake clock and one package's folder.
type svcEnv struct {
	t      *testing.T
	home   string
	pkg    string
	clock  *core.FakeClock
	docker *svcDocker
	max    int // containers.max
}

const (
	testOwner   = 4242
	testService = "db"
)

func newSvcEnv(t *testing.T) *svcEnv {
	return &svcEnv{t: t, home: t.TempDir(), pkg: t.TempDir(), clock: core.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		docker: &svcDocker{state: map[string]string{}}}
}

func (e *svcEnv) queue() *queue.Queue {
	e.t.Helper()
	q, err := queue.OpenOptions(e.home, config.Memory{Reserve: 0, MaxSessions: 4, DefaultEstimate: 2 * gb}, svcProbe{},
		queue.Options{Clock: e.clock, Alive: func(int, int64) bool { return true }, StartTime: func(int) int64 { return 1 }})
	if err != nil {
		e.t.Fatal(err)
	}
	q.SetContainers(e.max, 3*time.Minute)
	return q
}

// options is a check of the package in a session.
func (e *svcEnv) options(names []string, argv ...string) Options {
	return Options{Name: "it", Argv: argv, PkgDir: e.pkg, Services: &Services{Names: names, Worktree: "/work/example-app-1.1",
		Main: "/work/example-app", StateDir: e.pkg, Session: true, Run: "r1", Pkg: "1.1", Project: "example-app",
		OwnerPID: testOwner, OwnerStart: 1, Wait: 4 * time.Minute, Start: 2 * time.Minute, Docker: e.docker,
		Queue: func() (core.ContainerQueue, error) { return e.queue(), nil }, Clock: e.clock}}
}

func (e *svcEnv) run(o Options) (int, string) {
	e.t.Helper()
	var out strings.Builder
	return Run(context.Background(), o, &out), out.String()
}

// leases is every lease in the queue.
func (e *svcEnv) leases() []core.Lease {
	e.t.Helper()
	q := e.queue()
	defer q.Close()
	ls, err := q.Snapshot()
	if err != nil {
		e.t.Fatal(err)
	}
	return ls
}

func (e *svcEnv) lease() core.Lease {
	e.t.Helper()
	ls := e.leases()
	if len(ls) != 1 {
		e.t.Fatalf("leases %+v, want one", ls)
	}
	return ls[0]
}

// fill makes another package's stack take the only place, and returns its lease.
func (e *svcEnv) fill() string {
	e.t.Helper()
	e.max = 1
	q := e.queue()
	defer q.Close()
	id, err := q.Enqueue(core.LeaseRequest{RunID: "r2", Project: "p", Pkg: "9.9", Kind: core.KindContainers, Class: "svc:db", Estimate: 2 * gb})
	if err != nil {
		e.t.Fatal(err)
	}
	if ok, why, err := q.TryAdmit(id); !ok || err != nil {
		e.t.Fatal(why, err)
	}
	return id
}

func (e *svcEnv) release(id string) {
	e.t.Helper()
	q := e.queue()
	defer q.Close()
	if err := q.Release(id, 0); err != nil {
		e.t.Fatal(err)
	}
}

// tick moves the clock on while a check waits on it, until stop.
func (e *svcEnv) tick() (stop func()) {
	done, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Millisecond):
				if e.clock.Waiters() > 0 {
					e.clock.Advance(servicesPoll)
				}
			}
		}
	}()
	return func() { close(done); <-ended }
}

// states is the containers events of the package, such as "up idle".
func (e *svcEnv) states() (string, []core.ContainersData) {
	e.t.Helper()
	var s []string
	var ds []core.ContainersData
	for _, ev := range events(e.t, e.pkg) {
		var d core.ContainersData
		if ev.Type != core.EvContainers {
			continue
		}
		if err := ev.Decode(&d); err != nil {
			e.t.Fatal(err)
		}
		s, ds = append(s, d.State), append(ds, d)
	}
	return strings.Join(s, " "), ds
}

func TestServicesStartRunIdleAndReuse(t *testing.T) {
	e := newSvcEnv(t)
	probe := filepath.Join(t.TempDir(), "ran")
	e.docker.onUp = func(context.Context) {
		if exists(probe) {
			t.Error("the command ran before its services were ready")
		}
		if l := e.lease(); l.State != queue.StateRunning || !l.Idle.IsZero() {
			t.Errorf("started without a lease in use: %+v", l)
		}
	}
	code, out := e.run(e.options([]string{"cache", testService}, "touch", probe))
	if code != 0 || !strings.HasPrefix(out, "ok  it  (") || strings.Count(out, "\n") != 1 || !exists(probe) {
		t.Fatalf("exit %d, %q", code, out)
	}
	l := e.lease()
	if l.Kind != core.KindContainers || l.Class != "svc:cache,db" || l.OwnerPID != testOwner || l.RunID != "r1" || l.Pkg != "1.1" ||
		l.Project != "example-app" || !l.Idle.Equal(e.clock.Now()) || !l.HoldUntil.IsZero() {
		t.Fatalf("lease %+v", l)
	}
	if st := readFile(t, filepath.Join(e.pkg, StackFile)); !strings.Contains(st, `"lease":"`+l.ID+`","services":["cache","db"],"project":"example-app-1-1"`) {
		t.Fatalf("%s", st)
	}
	// The second check uses the stack as it is, and one more service starts alone.
	e.docker.onUp = nil
	e.clock.Advance(time.Minute)
	if code, out := e.run(e.options([]string{testService}, "true")); code != 0 {
		t.Fatal(code, out)
	}
	if got := e.docker.calls(); got != "cache,db 2m0s" {
		t.Fatalf("up calls %q", got)
	}
	if code, out := e.run(e.options(nil, "true")); code != 0 {
		t.Fatal(code, out)
	}
	if got := e.docker.calls(); got != "cache,db 2m0s; web 2m0s" {
		t.Fatalf("up calls %q", got)
	}
	if got := e.lease(); got.ID != l.ID || !got.Idle.Equal(e.clock.Now()) || e.docker.stops != 0 {
		t.Fatalf("lease %+v, %d stops", got, e.docker.stops)
	}
	if s, _ := e.states(); s != "up idle up idle up idle" {
		t.Fatalf("events %q", s)
	}
}

func TestServicesWaitEndsWith75AndKeepsThePlace(t *testing.T) {
	e := newSvcEnv(t)
	other := e.fill()
	stop := e.tick()
	defer stop()
	began := e.clock.Now()
	code, out := e.run(e.options([]string{testService}, "true"))
	if code != ExitWaiting || out != "waiting for containers: place 1 of 1, about 2 min; run the same command again\n" {
		t.Fatalf("exit %d, %q", code, out)
	}
	if w := e.clock.Since(began); w < 4*time.Minute || w > 4*time.Minute+10*time.Second {
		t.Fatalf("waited %s", w)
	}
	if logs, _ := filepath.Glob(filepath.Join(e.pkg, "checks", "*.log")); len(logs) != 0 || e.docker.calls() != "" {
		t.Fatalf("logs %v, up calls %q", logs, e.docker.calls())
	}
	var mine core.Lease
	for _, l := range e.leases() {
		if l.ID != other {
			mine = l
		}
	}
	if mine.State != queue.StateQueued {
		t.Fatalf("the request is gone: %+v", e.leases())
	}
	// Somebody else asks after it; the next call is still first.
	q := e.queue()
	defer q.Close()
	if _, err := q.Enqueue(core.LeaseRequest{RunID: "r3", Pkg: "8.8", Kind: core.KindContainers, Estimate: 2 * gb}); err != nil {
		t.Fatal(err)
	}
	e.release(other)
	if code, out := e.run(e.options([]string{testService}, "true")); code != 0 {
		t.Fatal(code, out)
	}
	s, ds := e.states()
	if s != "waiting up idle" || ds[0].Place != 1 || ds[1].Lease != mine.ID || ds[1].WaitedMS < (4*time.Minute).Milliseconds() {
		t.Fatalf("events %q %+v", s, ds)
	}
}

func TestServicesRefused(t *testing.T) {
	e := newSvcEnv(t)
	for _, c := range []struct {
		allowed, names []string
		want           string
	}{
		{[]string{"cache", "web"}, []string{"db", "web"}, "FAIL it: the plan does not let this package start db; it may start: cache, web\n"},
		{[]string{"cache", "web"}, nil, "FAIL it: the plan does not let this package start all; it may start: cache, web\n"},
		{[]string{"none"}, []string{"db"}, "FAIL it: the plan lets this package start no services, not db\n"},
		{[]string{"db"}, []string{"db"}, ""},
		{[]string{"all"}, nil, ""},
	} {
		o := e.options(c.names, "true")
		o.Services.Allowed = c.allowed
		if c.want == "" {
			if err := o.Services.refused(); err != nil {
				t.Errorf("%v of %v: %v", c.names, c.allowed, err)
			}
			continue
		}
		if code, out := e.run(o); code != core.ExitUsage || out != c.want {
			t.Errorf("%v of %v: exit %d, %q", c.names, c.allowed, code, out)
		}
	}
	if e.docker.calls() != "" || len(e.leases()) != 0 {
		t.Fatalf("up calls %q, leases %v", e.docker.calls(), e.leases())
	}
}

func TestServicesUnhealthy(t *testing.T) {
	e := newSvcEnv(t)
	e.docker.upErr = errors.New("services not ready (limit 2m0s): db (unhealthy)\ndb, the end of its log:\nno space left")
	ran := filepath.Join(t.TempDir(), "ran")
	code, out := e.run(e.options([]string{testService}, "touch", ran))
	if code != core.ExitStopped || exists(ran) || !strings.HasPrefix(out, "FAIL it: the services did not start: services not ready") ||
		!strings.Contains(out, "\nno space left\n") || !strings.Contains(out, "\nlog: ") {
		t.Fatalf("exit %d, %q", code, out)
	}
	s, ds := e.states()
	if s != "up failed" || ds[1].Why != "services not ready (limit 2m0s): db (unhealthy)" {
		t.Fatalf("events %q %+v", s, ds)
	}
	if l := e.lease(); l.Idle.IsZero() {
		t.Fatalf("a failed stack counts as in use: %+v", l)
	}
	// The next check tries again.
	e.docker.upErr = nil
	if code, out := e.run(e.options([]string{testService}, "true")); code != 0 {
		t.Fatal(code, out)
	}
}

func TestServicesTwoChecksAtOnce(t *testing.T) {
	e := newSvcEnv(t)
	dir := t.TempDir()
	codes := make(chan int, 2)
	for _, id := range []string{"a", "b"} {
		go func() {
			var out strings.Builder
			codes <- Run(context.Background(), e.options([]string{testService}, blocker(dir, id)...), &out)
		}()
	}
	waitFor(t, "both commands", func() bool { m, _ := filepath.Glob(filepath.Join(dir, "*")); return len(m) == 2 })
	if got := e.docker.calls(); got != "db 2m0s" {
		t.Fatalf("up calls %q", got)
	}
	marks, _ := filepath.Glob(filepath.Join(dir, "*"))
	end := func(mark string) {
		release := strings.Replace(filepath.Base(mark), "started-", "release-", 1)
		if err := os.WriteFile(filepath.Join(dir, release), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if code := <-codes; code != 0 {
			t.Fatal(code)
		}
	}
	end(marks[0])
	if l := e.lease(); !l.Idle.IsZero() {
		t.Fatalf("idle while the other check runs: %+v", l)
	}
	end(marks[1])
	if l := e.lease(); l.Idle.IsZero() {
		t.Fatalf("not idle after the last: %+v", l)
	}
}

func TestServicesHold(t *testing.T) {
	e := newSvcEnv(t)
	o := e.options([]string{testService}, "true")
	o.Services.Hold = 10 * time.Minute
	if code, out := e.run(o); code != 0 {
		t.Fatal(code, out)
	}
	until := e.clock.Now().Add(10 * time.Minute)
	if l := e.lease(); !l.HoldUntil.Equal(until) {
		t.Fatalf("held until %s, want %s", l.HoldUntil, until)
	}
	// Another check in that time does not shorten it; one after it does not renew it.
	e.clock.Advance(4 * time.Minute)
	e.run(e.options([]string{testService}, "true"))
	if l := e.lease(); !l.HoldUntil.Equal(until) {
		t.Fatalf("held until %s, want %s", l.HoldUntil, until)
	}
	e.clock.Advance(7 * time.Minute)
	e.run(e.options([]string{testService}, "true"))
	if l := e.lease(); !l.HoldUntil.IsZero() {
		t.Fatalf("still held until %s", l.HoldUntil)
	}
}

func TestServicesLeaseGone(t *testing.T) {
	e := newSvcEnv(t)
	e.run(e.options([]string{testService}, "true"))
	old := e.lease()
	// The supervisor is stopping the idle stack: the check waits until it is gone and asks for a new one.
	e.clock.Advance(3 * time.Minute)
	q := e.queue()
	defer q.Close()
	if ls, err := q.IdleToStop(testOwner); err != nil || len(ls) != 1 {
		t.Fatal(ls, err)
	}
	done := make(chan string, 1)
	go func() {
		var out strings.Builder
		Run(context.Background(), e.options([]string{testService}, "true"), &out)
		done <- out.String()
	}()
	waitFor(t, "the check to wait", func() bool { return e.clock.Waiters() > 0 })
	if got := e.docker.calls(); got != "db 2m0s" {
		t.Fatalf("started on a stack that goes down: %q", got)
	}
	_ = e.docker.StopServices("", "")
	e.release(old.ID)
	e.clock.Advance(servicesPoll)
	if out := <-done; !strings.HasPrefix(out, "ok  it") || strings.Count(out, "\n") != 1 {
		t.Fatalf("%q", out)
	}
	if l := e.lease(); l.ID == old.ID || l.Idle.IsZero() || e.docker.calls() != "db 2m0s; db 2m0s" {
		t.Fatalf("lease %+v, up calls %q", l, e.docker.calls())
	}
}

func TestServicesInterrupted(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		e := newSvcEnv(t)
		other := e.fill()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan int, 1)
		go func() { done <- Run(ctx, e.options([]string{testService}, "true"), &strings.Builder{}) }()
		waitFor(t, "the check to wait", func() bool { return e.clock.Waiters() > 0 })
		cancel()
		if code := <-done; code != core.ExitInterrupted {
			t.Fatal(code)
		}
		if l := e.lease(); l.ID != other || exists(filepath.Join(e.pkg, StackFile)) {
			t.Fatalf("a request is left: %+v", l)
		}
	})
	t.Run("starting", func(t *testing.T) {
		e := newSvcEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		e.docker.onUp = func(context.Context) { cancel() }
		if code := Run(ctx, e.options([]string{testService}, "true"), &strings.Builder{}); code != core.ExitInterrupted {
			t.Fatal(code)
		}
		if l := e.lease(); l.Idle.IsZero() {
			t.Fatalf("in use: %+v", l)
		}
	})
	t.Run("running", func(t *testing.T) {
		e := newSvcEnv(t)
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan int, 1)
		o := e.options([]string{testService}, blocker(dir, "a")...)
		o.Services.Hold = time.Minute
		go func() { done <- Run(ctx, o, &strings.Builder{}) }()
		waitFor(t, "the command", func() bool { m, _ := filepath.Glob(filepath.Join(dir, "*")); return len(m) == 1 })
		cancel()
		if code := <-done; code != core.ExitInterrupted {
			t.Fatal(code)
		}
		if l := e.lease(); l.Idle.IsZero() || !l.HoldUntil.IsZero() {
			t.Fatalf("in use or held: %+v", l)
		}
	})
}

// outside makes o a check outside a session.
func (e *svcEnv) outside(o Options) Options {
	o.PkgDir = ""
	o.Services.Session, o.Services.OwnerPID, o.Services.OwnerStart = false, 0, 0
	o.Services.StateDir = filepath.Join(e.home, "checks", "stacks", "x")
	return o
}

func TestServicesOutsideASession(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	e := newSvcEnv(t)
	state := filepath.Join(e.home, "checks", "stacks", "x", StackFile)
	e.docker.onUp = func(context.Context) {
		if l := e.lease(); l.OwnerPID != os.Getpid() {
			t.Errorf("lease %+v", l)
		}
	}
	if code, out := e.run(e.outside(e.options([]string{testService}, "true"))); code != 0 {
		t.Fatal(code, out)
	}
	if e.docker.calls() != "db 2m0s" || e.docker.stops != 1 || len(e.leases()) != 0 || exists(state) {
		t.Fatalf("up %q, %d stops, leases %v", e.docker.calls(), e.docker.stops, e.leases())
	}
	// A stack that ran before stays up, whether the check had to add a service or not.
	e.docker.state["db"] = "healthy"
	for _, names := range [][]string{{"db"}, {"cache", "db"}} {
		if code, out := e.run(e.outside(e.options(names, "true"))); code != 0 {
			t.Fatal(code, out)
		}
	}
	if e.docker.calls() != "db 2m0s; cache 2m0s" || e.docker.stops != 1 || len(e.leases()) != 0 || exists(state) {
		t.Fatalf("up %q, %d stops, leases %v", e.docker.calls(), e.docker.stops, e.leases())
	}
	// A wait that ends leaves nothing: the request would die with its owner.
	e.docker.state = map[string]string{}
	other := e.fill()
	stop := e.tick()
	defer stop()
	if code, _ := e.run(e.outside(e.options([]string{testService}, "true"))); code != ExitWaiting {
		t.Fatal(code)
	}
	if l := e.lease(); l.ID != other || e.docker.stops != 1 {
		t.Fatalf("lease %+v, %d stops", l, e.docker.stops)
	}
}

// In a session whose own lease counts its containers the check starts what is missing and asks for no lease.
func TestServicesCountedBySession(t *testing.T) {
	e := newSvcEnv(t)
	o := e.options([]string{testService}, "true")
	o.Services.Counted, o.Services.Queue = true, nil
	if code, out := e.run(o); code != 0 {
		t.Fatal(code, out)
	}
	if e.docker.calls() != "db 2m0s" || e.docker.stops != 0 || len(e.leases()) != 0 {
		t.Fatalf("up %q, %d stops", e.docker.calls(), e.docker.stops)
	}
}

func TestParseServices(t *testing.T) {
	for v, want := range map[string][]string{"db": {"db"}, "db, cache,db": {"cache", "db"}, "all": nil, "db,all": nil, "own:db,db": {"db"}} {
		if got, err := ParseServices(v); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %v, %v", v, got, err)
		}
	}
	for _, v := range []string{"", ",", "--", "none", "a b", "own:", "own:all", "own:none"} {
		if got, err := ParseServices(v); err == nil {
			t.Errorf("%q: %v", v, got)
		}
	}
}

func TestServicesFor(t *testing.T) {
	cfg := config.Default()
	home, wt := t.TempDir(), filepath.Join(t.TempDir(), "example-app-1.1")
	if err := os.Mkdir(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(wt)
	pkg := filepath.Join(home, "projects", "example-app", "runs", "r1", "packages", "1.1")
	for k, v := range map[string]string{"WAVEGO_HOME": home, "WAVEGO_PKG_DIR": pkg, "WAVEGO_RUN_ID": "r1", "WAVEGO_PKG": "1.1",
		OwnerEnv: "77:88", ServicesEnv: "cache,db", MainEnv: "/work/example-app"} {
		t.Setenv(k, v)
	}
	s, err := ServicesFor("db", time.Minute, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Session || s.Counted || s.OwnerPID != 77 || s.OwnerStart != 88 || s.Project != "example-app" || s.Run != "r1" || s.Pkg != "1.1" ||
		s.StateDir != pkg || s.Main != "/work/example-app" || filepath.Base(s.Worktree) != "example-app-1.1" ||
		!slices.Equal(s.Allowed, []string{"cache", "db"}) || s.Wait != 4*time.Minute || s.Start != 2*time.Minute {
		t.Fatalf("%+v", s)
	}
	cfg.Containers.Mode = "session"
	if s, err := ServicesFor("db", 0, cfg, nil); err != nil || !s.Counted {
		t.Fatalf("mode session: %+v, %v", s, err)
	}
	cfg.Containers.Mode = "check"
	t.Setenv(OwnerEnv, "x")
	if _, err := ServicesFor("db", 0, cfg, nil); err == nil {
		t.Fatal("a bad owner was taken")
	}
	t.Setenv(OwnerEnv, "")
	if s, err := ServicesFor("db", 0, cfg, nil); err != nil || !s.Counted {
		t.Fatalf("no owner: %+v, %v", s, err)
	}
	if _, err := ServicesFor("db", 31*time.Minute, cfg, nil); err == nil || !strings.Contains(err.Error(), "30m") {
		t.Fatal(err)
	}
	t.Setenv("WAVEGO_PKG_DIR", "")
	if s, err := ServicesFor("db", 0, cfg, nil); err != nil || s.Session || s.Counted || s.OwnerPID != 0 ||
		!strings.HasPrefix(s.StateDir, filepath.Join(home, "checks", "stacks", "example-app-1-1-")) {
		t.Fatalf("outside: %+v, %v", s, err)
	}
	if _, err := ServicesFor("db", time.Minute, cfg, nil); err == nil || !strings.Contains(err.Error(), "--hold") {
		t.Fatal(err)
	}
}

// A batch's and a join's folder are not as deep as each other; the peak is learned under the project all the same.
func TestProjectOf(t *testing.T) {
	run := filepath.Join("/h", "projects", "example-app", "runs", "r1")
	for _, dir := range []string{filepath.Join(run, "packages", "1.1"), filepath.Join(run, "batches", "2"), core.JoinDir(run, 3)} {
		if got := projectOf(dir); got != "example-app" {
			t.Errorf("%s: %q", dir, got)
		}
	}
	if got := projectOf("/tmp/x"); got != "" {
		t.Errorf("outside a run: %q", got)
	}
}

// The slot comes before the lease and goes back after it is idle.
func TestServicesTakeTheSlotFirst(t *testing.T) {
	e := newSvcEnv(t)
	o := e.options([]string{testService}, "true")
	o.Slots, o.SlotDir = 1, t.TempDir()
	held, _, warning := takeSlot(context.Background(), o.SlotDir, 1)
	if held == nil {
		t.Fatal(warning)
	}
	done := make(chan int, 1)
	go func() { done <- Run(context.Background(), o, &strings.Builder{}) }()
	waitFor(t, "the log", func() bool { m, _ := filepath.Glob(filepath.Join(e.pkg, "checks", "*.log")); return len(m) == 1 })
	time.Sleep(3 * slotPoll)
	if ls := e.leases(); len(ls) != 0 || e.docker.calls() != "" {
		t.Fatalf("asked for containers without a slot: %+v", ls)
	}
	held.release()
	if code := <-done; code != 0 {
		t.Fatal(code)
	}
	if e.lease().Idle.IsZero() {
		t.Fatal("not idle")
	}
}
