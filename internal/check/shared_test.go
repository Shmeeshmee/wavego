package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/shared"
)

// sharedProject is the compose project of the shared services of the run, whose main checkout is sharedRepo.
var sharedProject = shared.ServerProject("example-app", "x1", sharedRepo)

const (
	sharedRepo = "/work/example-app"
	sharedConf = `# shared: db cache
# env: DATABASE_URL=postgres://127.0.0.1:{port:db:5432}/{name}
# env: CACHE_URL=redis://127.0.0.1:{port:cache:6379}
# env: CACHE_PREFIX={name}:
# create: echo "create {name} $DATABASE_URL" >> "$CALLS"
# drop: echo "drop {name}" >> "$CALLS"
# prepare: echo "prepare $CACHE_URL" >> "$CALLS"
`
	showVars = `echo "$DATABASE_URL $CACHE_URL $CACHE_PREFIX" > "$0"`
)

// sharedDocker is svcDocker with the project of the shared services. Its ports are new at each start.
type sharedDocker struct {
	*svcDocker
	version string
	up      bool
	starts  int
	project []string // the calls, such as "up cache,db"
	projErr error
}

func (d *sharedDocker) ComposeVersion() (string, error) { return d.version, nil }

func (d *sharedDocker) ComposeConfig(string) ([]byte, error) {
	return []byte(`{"services":{"db":{"ports":[{"target":5432}]},"cache":{"ports":[{"target":6379}]},"web":{}}}`), nil
}

func (d *sharedDocker) UpProject(ctx context.Context, dir, project, override string, services []string, _ time.Duration) error {
	if d.onUp != nil {
		d.onUp(ctx)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if project != sharedProject || filepath.Base(dir) != "example-app-x1-run" || !exists(override) {
		return fmt.Errorf("UpProject(%s, %s, %s)", dir, project, override)
	}
	d.starts++
	d.up = d.projErr == nil
	d.project = append(d.project, "up "+strings.Join(services, ","))
	return d.projErr
}

func (d *sharedDocker) Port(project, service string, port int) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.up || project != sharedProject {
		return 0, errors.New("no container")
	}
	return port + d.starts*10000, nil
}

func (d *sharedDocker) RemoveProject(project string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.up = false
	d.project = append(d.project, "remove")
	return nil
}

func (d *sharedDocker) projectCalls() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.project, "; ")
}

// sharedEnv is a run of the packages 1.1 and 1.2, each with a worktree of one repository.
type sharedEnv struct {
	*svcEnv
	d     *sharedDocker
	root  string // the folder of the checkouts
	run   string // the run folder
	calls string // what the file's commands wrote
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newSharedEnv makes the run; conf is services.conf at its start, "" for none.
func newSharedEnv(t *testing.T, conf string) *sharedEnv {
	t.Helper()
	e := &sharedEnv{svcEnv: newSvcEnv(t), root: t.TempDir()}
	e.d = &sharedDocker{svcDocker: e.docker, version: "2.24.6"}
	main := filepath.Join(e.root, "example-app")
	write(t, filepath.Join(main, "compose.yml"), "services: {}\n")
	if conf != "" {
		write(t, filepath.Join(main, filepath.FromSlash(shared.Path)), conf)
	}
	gitIn(t, main, "init", "-q")
	gitIn(t, main, "add", "-A")
	gitIn(t, main, "commit", "-q", "-m", "start")
	for _, w := range []string{"1.1", "1.2"} {
		gitIn(t, main, "worktree", "add", "-q", "--detach", e.worktree(w))
	}
	e.run = filepath.Join(e.home, "projects", "example-app", "runs", "r1")
	var lines []string
	for _, ev := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "r1", Prefix: "x1", Repo: sharedRepo}),
		core.NewEvent(core.EvRunCheckout, core.RunCheckoutData{Path: filepath.Join(e.root, "example-app-x1-run")}),
		core.NewEvent(core.EvBatchStarted, core.BatchStartedData{BaseHead: gitIn(t, main, "rev-parse", "--short", "HEAD")}),
		core.NewEvent(core.EvBatchStarted, core.BatchStartedData{BaseHead: "0000000"}), // a later batch
	} {
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	write(t, filepath.Join(e.run, "events.jsonl"), strings.Join(lines, "\n")+"\n")
	e.calls = filepath.Join(t.TempDir(), "calls")
	t.Setenv("CALLS", e.calls)
	t.Setenv("WAVEGO_HOME", e.home)
	t.Setenv("WAVEGO_RUN_ID", "r1")
	t.Setenv(OwnerEnv, fmt.Sprintf("%d:1", testOwner))
	t.Setenv(MainEnv, main)
	t.Setenv(SharedEnv, "db,cache")
	for _, v := range []string{"DATABASE_URL", "CACHE_URL", "CACHE_PREFIX"} {
		t.Setenv(v, "") // restored at the end
		os.Unsetenv(v)
	}
	return e
}

func (e *sharedEnv) worktree(pkg string) string { return filepath.Join(e.root, "example-app-"+pkg) }
func (e *sharedEnv) pkgDir(pkg string) string   { return filepath.Join(e.run, "packages", pkg) }

// services is ServicesFor in a session of pkg, which the plan gives the services plan.
func (e *sharedEnv) services(pkg, plan, list string) (*Services, error) {
	e.t.Helper()
	e.t.Chdir(e.worktree(pkg))
	e.t.Setenv("WAVEGO_PKG", pkg)
	e.t.Setenv("WAVEGO_PKG_DIR", e.pkgDir(pkg))
	e.t.Setenv(ServicesEnv, plan)
	s, err := ServicesFor(list, 0, config.Default(), e.d)
	if err == nil {
		s.Queue, s.Clock = func() (core.ContainerQueue, error) { return e.queue(), nil }, e.clock
	}
	return s, err
}

// check is a check of pkg that writes the variables it sees to the file it returns.
func (e *sharedEnv) check(pkg, plan, list string) (o Options, vars string) {
	e.t.Helper()
	s, err := e.services(pkg, plan, list)
	if err != nil {
		e.t.Fatal(err)
	}
	vars = filepath.Join(e.t.TempDir(), "vars")
	return Options{Name: "it", Argv: []string{"sh", "-c", showVars, vars}, PkgDir: e.pkgDir(pkg), Services: s}, vars
}

// pass runs a check that must pass, and returns the variables its command saw.
func (e *sharedEnv) pass(pkg, plan, list string) string {
	e.t.Helper()
	o, vars := e.check(pkg, plan, list)
	if code, out := e.svcEnv.run(o); code != 0 || strings.Count(out, "\n") != 1 {
		e.t.Fatalf("exit %d, %q", code, out)
	}
	return strings.TrimSpace(readFile(e.t, vars))
}

func (e *sharedEnv) ran() string {
	b, _ := os.ReadFile(e.calls)
	return string(b)
}

// states is the shared events of pkg, such as "up created".
func (e *sharedEnv) states(pkg string) (string, []core.SharedData) {
	e.t.Helper()
	var s []string
	var ds []core.SharedData
	for _, ev := range events(e.t, e.pkgDir(pkg)) {
		var d core.SharedData
		if ev.Type != core.EvShared {
			continue
		}
		if err := ev.Decode(&d); err != nil {
			e.t.Fatal(err)
		}
		s, ds = append(s, d.State), append(ds, d)
	}
	return strings.Join(s, " "), ds
}

func (e *sharedEnv) state() (st SharedState) {
	e.t.Helper()
	if err := json.Unmarshal([]byte(readFile(e.t, filepath.Join(e.run, SharedDir, SharedStateFile))), &st); err != nil {
		e.t.Fatal(err)
	}
	return st
}

func TestSharedTwoPackagesAtOnce(t *testing.T) {
	e := newSharedEnv(t, sharedConf)
	e.d.onUp = func(context.Context) { time.Sleep(200 * time.Millisecond) } // the other check comes meanwhile
	one, vars1 := e.check("1.1", "db,cache", "db,cache")
	two, vars2 := e.check("1.2", "db", "db")
	codes := make(chan string, 2)
	for _, o := range []Options{one, two} {
		go func() {
			var out strings.Builder
			Run(context.Background(), o, &out)
			codes <- out.String()
		}()
	}
	for range 2 {
		if out := <-codes; !strings.HasPrefix(out, "ok  it  (") || strings.Count(out, "\n") != 1 {
			t.Fatalf("%q", out)
		}
	}
	if got := e.d.projectCalls(); got != "remove; up db,cache" {
		t.Fatalf("calls %q", got)
	}
	for vars, name := range map[string]string{vars1: "wgo_x1_1_1", vars2: "wgo_x1_1_2"} {
		want := "postgres://127.0.0.1:15432/" + name + " redis://127.0.0.1:16379 " + name + ":\n"
		if got := readFile(t, vars); got != want {
			t.Errorf("variables %q, want %q", got, want)
		}
		if line := "create " + name + " postgres://127.0.0.1:15432/" + name + "\n"; strings.Count(e.ran(), line) != 1 {
			t.Errorf("%q not once in %q", line, e.ran())
		}
	}
	if !strings.HasPrefix(e.ran(), "prepare redis://127.0.0.1:16379\n") || strings.Count(e.ran(), "\n") != 3 {
		t.Fatalf("ran %q", e.ran())
	}
	l := e.lease()
	if l.Kind != core.KindContainers || l.Class != "svc:cache,db" || l.Pkg != SharedPkg || l.RunID != "r1" || l.Project != "example-app" ||
		l.OwnerPID != testOwner || l.State != queue.StateRunning || !l.Idle.IsZero() {
		t.Fatalf("lease %+v", l)
	}
	if st := e.state(); st.State != core.SharedUp || st.Lease != l.ID || !st.Prepared || st.Ports["db:5432"] != 15432 || st.Ports["cache:6379"] != 16379 {
		t.Fatalf("state %+v", st)
	}
	s1, d1 := e.states("1.1")
	s2, d2 := e.states("1.2")
	if both := []string{s1, s2}; !slices.Contains(both, "up created") || !slices.Contains(both, "created") {
		t.Fatalf("events %q", both)
	}
	for _, d := range append(d1, d2...) {
		if d.State == core.SharedUp && (d.Project != sharedProject || !slices.Equal(d.Services, []string{"db", "cache"}) || d.Package != "") {
			t.Fatalf("%+v", d)
		}
	}
	if e.docker.calls() != "" {
		t.Fatalf("own services were started: %s", e.docker.calls())
	}

	// The second check of a package makes nothing.
	before := e.ran()
	if got := e.pass("1.1", "db,cache", "cache"); !strings.Contains(got, "/wgo_x1_1_1 redis://") {
		t.Fatalf("variables %q", got)
	}
	if e.ran() != before || e.d.projectCalls() != "remove; up db,cache" || len(e.leases()) != 1 {
		t.Fatalf("ran %q, calls %q", e.ran(), e.d.projectCalls())
	}
}

func TestSharedFresh(t *testing.T) {
	e := newSharedEnv(t, sharedConf)
	e.pass("1.1", "db", "db")
	os.Remove(e.calls)
	o, _ := e.check("1.1", "db", "db")
	o.Services.Fresh = true
	if code, out := e.svcEnv.run(o); code != 0 {
		t.Fatal(code, out)
	}
	if got := e.ran(); got != "drop wgo_x1_1_1\ncreate wgo_x1_1_1 postgres://127.0.0.1:15432/wgo_x1_1_1\n" {
		t.Fatalf("ran %q", got)
	}
	if s, _ := e.states("1.1"); s != "up created dropped created" || e.d.starts != 1 {
		t.Fatalf("events %q, %d starts", s, e.d.starts)
	}
	// At its first use there is nothing to drop.
	os.Remove(e.calls)
	o, _ = e.check("1.2", "db", "db")
	o.Services.Fresh = true
	if code, out := e.svcEnv.run(o); code != 0 || strings.Contains(e.ran(), "drop") {
		t.Fatal(code, out, e.ran())
	}
}

// --fresh waits for the package's other check, which uses what it drops.
func TestSharedFreshWaitsForTheOtherCheck(t *testing.T) {
	e := newSharedEnv(t, sharedConf)
	dir := t.TempDir()
	first, _ := e.check("1.1", "db", "db")
	first.Argv = blocker(dir, "a")
	fresh, _ := e.check("1.1", "db", "db")
	fresh.Services.Fresh = true
	codes := make(chan int, 2)
	go func() { codes <- Run(context.Background(), first, &strings.Builder{}) }()
	waitFor(t, "the first command", func() bool { return exists(filepath.Join(dir, "started-a")) })
	go func() { codes <- Run(context.Background(), fresh, &strings.Builder{}) }()
	time.Sleep(4 * upLockPoll)
	if strings.Contains(e.ran(), "drop") {
		t.Fatal("dropped what another check uses")
	}
	write(t, filepath.Join(dir, "release-a"), "")
	if a, b := <-codes, <-codes; a != 0 || b != 0 || !strings.Contains(e.ran(), "drop") {
		t.Fatal(a, b, e.ran())
	}
}

func TestSharedAndOwnTogether(t *testing.T) {
	e := newSharedEnv(t, sharedConf)
	if got := e.pass("1.1", "all", "web,db"); !strings.HasPrefix(got, "postgres://127.0.0.1:15432/wgo_x1_1_1 ") {
		t.Fatalf("variables %q", got)
	}
	if e.docker.calls() != "web 2m0s" || e.d.projectCalls() != "remove; up db,cache" {
		t.Fatalf("own %q, shared %q", e.docker.calls(), e.d.projectCalls())
	}
	var classes []string
	for _, l := range e.leases() {
		classes = append(classes, fmt.Sprintf("%s %s idle=%v", l.Pkg, l.Class, !l.Idle.IsZero()))
	}
	slices.Sort(classes)
	if got := strings.Join(classes, "; "); got != string(SharedPkg)+" svc:cache,db idle=false; 1.1 svc:web idle=true" {
		t.Fatalf("leases %s", got)
	}
	// "all" is every shared service, and the rest as the package's own.
	e.pass("1.2", "all", "all")
	if e.docker.calls() != "web 2m0s" || e.d.starts != 1 { // the fake has one web for both worktrees
		t.Fatalf("own %q, %d starts", e.docker.calls(), e.d.starts)
	}
}

func TestSharedOwnInThePlan(t *testing.T) {
	e := newSharedEnv(t, sharedConf)
	for _, list := range []string{"db", "own:db"} {
		if got := e.pass("1.1", "own:db,cache", list); got != "" {
			t.Fatalf("%s: variables %q", list, got)
		}
	}
	if e.docker.calls() != "db 2m0s" || e.d.projectCalls() != "" || e.ran() != "" || e.lease().Pkg != "1.1" {
		t.Fatalf("own %q, shared %q, ran %q", e.docker.calls(), e.d.projectCalls(), e.ran())
	}
	// With the shared cache beside it the command finds its own db as without the file; the file's commands work on
	// the shared one.
	if got := e.pass("1.1", "own:db,cache", "db,cache"); got != "redis://127.0.0.1:16379 wgo_x1_1_1:" {
		t.Fatalf("variables %q", got)
	}
	if !strings.Contains(e.ran(), "create wgo_x1_1_1 postgres://127.0.0.1:15432/wgo_x1_1_1\n") {
		t.Fatalf("ran %q", e.ran())
	}
	if _, err := e.services("1.2", "db", "own:db"); err == nil || !strings.Contains(err.Error(), "own:db in the plan") {
		t.Fatalf("own:db without the plan's word: %v", err)
	}
}

func TestSharedCommandsFail(t *testing.T) {
	const said = `echo "first"; echo "the reason" >&2; test -e "$FIXED" || exit 3`
	for _, key := range []string{"prepare", "create"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv("FIXED", filepath.Join(t.TempDir(), "fixed"))
			e := newSharedEnv(t, "# shared: db\n# "+key+": "+said+"\n# drop: echo drop >> \"$CALLS\"\n")
			o, vars := e.check("1.1", "db", "db")
			code, out := e.svcEnv.run(o)
			if code != core.ExitStopped || exists(vars) ||
				!strings.HasPrefix(out, "FAIL it: the "+key+" command of .wavego/services.conf failed (exit status 3): echo ") ||
				!strings.Contains(out, "\nfirst\nthe reason\nlog: ") {
				t.Fatalf("exit %d, %q", code, out)
			}
			want, pkg := "failed", core.PackageID("")
			if key == "create" {
				want, pkg = "up failed", "1.1"
			}
			s, ds := e.states("1.1")
			if d := ds[len(ds)-1]; s != want || d.Package != pkg || !strings.Contains(d.Why, "exit status 3") || strings.Contains(d.Why, "\n") {
				t.Fatalf("events %q %+v", s, ds)
			}
			// The next check tries again, on what a half-done command cannot have left behind.
			write(t, os.Getenv("FIXED"), "")
			e.pass("1.1", "db", "db")
			if key == "prepare" && (e.d.projectCalls() != "remove; up db; remove; up db" || e.ran() != "") {
				t.Fatalf("calls %q, ran %q", e.d.projectCalls(), e.ran())
			}
			if key == "create" && (e.d.projectCalls() != "remove; up db" || e.ran() != "drop\n") {
				t.Fatalf("calls %q, ran %q", e.d.projectCalls(), e.ran())
			}
			if len(e.leases()) != 1 {
				t.Fatalf("leases %+v", e.leases())
			}
		})
	}
}

func TestSharedDoesNotStart(t *testing.T) {
	e := newSharedEnv(t, sharedConf)
	e.d.projErr = errors.New("services not ready: db (unhealthy)\ndb, the end of its log:\nno space left")
	o, _ := e.check("1.1", "db", "db")
	code, out := e.svcEnv.run(o)
	if code != core.ExitStopped || !strings.HasPrefix(out, "FAIL it: the services did not start: services not ready") || !strings.Contains(out, "\nno space left\n") {
		t.Fatalf("exit %d, %q", code, out)
	}
	if st := e.state(); st.State != core.SharedFailed || st.Prepared || st.Lease != e.lease().ID {
		t.Fatalf("state %+v", st)
	}
	e.d.projErr = nil
	e.pass("1.2", "db", "db")
	if len(e.leases()) != 1 {
		t.Fatalf("leases %+v", e.leases())
	}
}

// A variable that is not set is one worktree's mistake: it starts nothing.
func TestSharedVariableNotSet(t *testing.T) {
	e := newSharedEnv(t, "# shared: db\n# env: X=$NOT_SET_HERE\n")
	o, _ := e.check("1.1", "db", "db")
	if code, out := e.svcEnv.run(o); code != core.ExitStopped || !strings.HasPrefix(out, "FAIL it: .wavego/services.conf: env X uses $NOT_SET_HERE") {
		t.Fatalf("exit %d, %q", code, out)
	}
	if e.d.projectCalls() != "" || len(e.leases()) != 0 {
		t.Fatalf("calls %q, leases %+v", e.d.projectCalls(), e.leases())
	}
}

// A start is from nothing: after the services went down, or their supervisor did, every package's part is made again.
func TestSharedStartsAgain(t *testing.T) {
	for name, down := range map[string]func(e *sharedEnv){
		"crashed":         func(e *sharedEnv) { e.d.up = false },
		"lease gone":      func(e *sharedEnv) { e.release(e.lease().ID) },
		"stopped":         func(e *sharedEnv) { e.stopShared() },
		"state file gone": func(e *sharedEnv) { e.release(e.lease().ID); os.RemoveAll(filepath.Join(e.run, SharedDir)) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newSharedEnv(t, sharedConf)
			e.pass("1.1", "db", "db")
			down(e)
			if got := e.pass("1.1", "db", "db"); !strings.HasPrefix(got, "postgres://127.0.0.1:25432/") {
				t.Fatalf("variables %q", got)
			}
			if e.d.projectCalls() != "remove; up db,cache; remove; up db,cache" || strings.Count(e.ran(), "prepare") != 2 ||
				strings.Count(e.ran(), "create") != 2 || strings.Contains(e.ran(), "drop") || len(e.leases()) != 1 {
				t.Fatalf("calls %q, ran %q, leases %+v", e.d.projectCalls(), e.ran(), e.leases())
			}
		})
	}
}

// stopShared is what a supervisor does with services that nobody needs.
func (e *sharedEnv) stopShared() {
	e.t.Helper()
	e.release(e.lease().ID)
	e.d.up = false
	b, _ := json.Marshal(SharedState{State: core.SharedStopped})
	write(e.t, filepath.Join(e.run, SharedDir, SharedStateFile), string(b))
}

// Services that went down while another check uses them are not removed under it.
func TestSharedDownWhileInUse(t *testing.T) {
	e := newSharedEnv(t, sharedConf)
	dir := t.TempDir()
	first, _ := e.check("1.1", "db", "db")
	first.Argv = blocker(dir, "a")
	second, _ := e.check("1.2", "db", "db")
	done, code2 := make(chan int, 1), make(chan int, 1)
	go func() { done <- Run(context.Background(), first, &strings.Builder{}) }()
	waitFor(t, "the first command", func() bool { return exists(filepath.Join(dir, "started-a")) })
	e.d.mu.Lock()
	e.d.up = false
	e.d.mu.Unlock()
	go func() { code2 <- Run(context.Background(), second, &strings.Builder{}) }()
	waitFor(t, "the second check to wait", func() bool { return e.clock.Waiters() > 0 })
	if got := e.d.projectCalls(); got != "remove; up db,cache" {
		t.Fatalf("calls %q", got)
	}
	write(t, filepath.Join(dir, "release-a"), "")
	if code := <-done; code != 0 {
		t.Fatal(code)
	}
	e.clock.Advance(servicesPoll)
	if code := <-code2; code != 0 || e.d.projectCalls() != "remove; up db,cache; remove; up db,cache" {
		t.Fatal(code, e.d.projectCalls())
	}
}

func TestSharedWaitsForRoom(t *testing.T) {
	e := newSharedEnv(t, sharedConf)
	other := e.fill()
	stop := e.tick()
	defer stop()
	for _, pkg := range []string{"1.1", "1.2"} {
		o, _ := e.check(pkg, "db", "db")
		if code, out := e.svcEnv.run(o); code != ExitWaiting || out != "waiting for containers: place 1 of 1, about 2 min; run the same command again\n" {
			t.Fatalf("exit %d, %q", code, out)
		}
	}
	if len(e.leases()) != 2 || e.d.projectCalls() != "" { // one request for both packages
		t.Fatalf("leases %+v, calls %q", e.leases(), e.d.projectCalls())
	}
	e.release(other)
	e.pass("1.2", "db", "db")
}

func TestSharedInterrupted(t *testing.T) {
	e := newSharedEnv(t, "# shared: db\n# create: touch \"$MARK\"; sleep 20\n")
	mark := filepath.Join(t.TempDir(), "mark")
	t.Setenv("MARK", mark)
	o, vars := e.check("1.1", "db", "db")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	began := time.Now()
	go func() { done <- Run(ctx, o, &strings.Builder{}) }()
	waitFor(t, "create", func() bool { return exists(mark) })
	cancel()
	if code := <-done; code != core.ExitInterrupted || exists(vars) || time.Since(began) > 10*time.Second {
		t.Fatalf("exit %d after %s", code, time.Since(began))
	}
	if s, _ := e.states("1.1"); s != "up" {
		t.Fatalf("events %q", s)
	}
}

// The ways in which a check goes as it did before the file: every service is the package's own.
func TestSharedNotUsed(t *testing.T) {
	for name, c := range map[string]struct {
		base, worktree string
		set            func(e *sharedEnv)
		log            string
	}{
		"no file":                 {},
		"the supervisor says no":  {base: sharedConf, set: func(e *sharedEnv) { e.t.Setenv(SharedEnv, "") }},
		"the run began without":   {worktree: sharedConf},
		"the worktree removed it": {base: sharedConf, worktree: "-"},
		"another service":         {base: "# shared: cache\n"},
		"broken at the start":     {base: "# shared: db\n# nonsense: x\n", worktree: sharedConf, log: "at the run's start: line 2"},
		"old compose": {base: sharedConf, set: func(e *sharedEnv) { e.d.version = "2.23.3" },
			log: "Docker Compose 2.24 or newer"},
		"no word of the run": {base: sharedConf, set: func(e *sharedEnv) { os.Remove(filepath.Join(e.run, "events.jsonl")) },
			log: "warning: "},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSharedEnv(t, c.base)
			conf := filepath.Join(e.worktree("1.1"), filepath.FromSlash(shared.Path))
			switch c.worktree {
			case "":
			case "-":
				os.Remove(conf)
			default:
				write(t, conf, c.worktree)
			}
			if c.set != nil {
				c.set(e)
			}
			if got := e.pass("1.1", "db", "db"); got != "" {
				t.Fatalf("variables %q", got)
			}
			if l := e.lease(); e.docker.calls() != "db 2m0s" || l.Pkg != "1.1" || l.Class != "svc:db" || l.Idle.IsZero() || e.ran() != "" || e.d.starts != 0 {
				t.Fatalf("own %q, lease %+v, ran %q", e.docker.calls(), l, e.ran())
			}
			if s, _ := e.svcStates("1.1"); s != "up idle" {
				t.Fatalf("containers events %q", s)
			}
			logs, _ := filepath.Glob(filepath.Join(e.pkgDir("1.1"), "checks", "*.log"))
			if got := readFile(t, logs[0]); (c.log == "") != (got == "") || !strings.Contains(got, c.log) {
				t.Fatalf("log %q", got)
			}
		})
	}
}

// svcStates is svcEnv.states for a package of the run.
func (e *sharedEnv) svcStates(pkg string) (string, []core.ContainersData) {
	e.t.Helper()
	e.svcEnv.pkg = e.pkgDir(pkg)
	return e.svcEnv.states()
}

// The file of the worktree counts, except for which services are shared.
func TestSharedWorktreeFile(t *testing.T) {
	e := newSharedEnv(t, "# shared: db\n# env: DATABASE_URL=old\n")
	conf := filepath.Join(e.worktree("1.1"), filepath.FromSlash(shared.Path))
	write(t, conf, sharedConf)
	if got := e.pass("1.1", "db,cache", "db,cache"); got != "postgres://127.0.0.1:15432/wgo_x1_1_1  wgo_x1_1_1:" {
		t.Fatalf("variables %q", got) // CACHE_URL would be the port of a service that the run does not share
	}
	if e.docker.calls() != "cache 2m0s" || e.d.projectCalls() != "remove; up db" {
		t.Fatalf("own %q, shared %q", e.docker.calls(), e.d.projectCalls())
	}
	write(t, conf, "# shared: db\n# creat: x\n")
	if _, err := e.services("1.1", "db", "db"); err == nil || !strings.Contains(err.Error(), "services.conf: line 2: unknown key") {
		t.Fatal(err)
	}
	// Outside a session, and in one whose lease counts its containers, nothing is shared.
	t.Setenv(OwnerEnv, "")
	if s, err := e.servicesAsIs("1.1", "db"); err != nil || s.shared != nil {
		t.Fatal(s, err)
	}
	t.Setenv("WAVEGO_PKG_DIR", "")
	if s, err := e.servicesAsIs("1.1", "db"); err != nil || s.shared != nil {
		t.Fatal(s, err)
	}
}

func (e *sharedEnv) servicesAsIs(pkg, list string) (*Services, error) {
	e.t.Chdir(e.worktree(pkg))
	return ServicesFor(list, 0, config.Default(), e.d)
}
