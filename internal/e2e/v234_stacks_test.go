package e2e

// The end-to-end scenarios of the v2.34 SPEC, with the real binary and a stand-in for Docker that keeps its
// containers in a file: packages that need a stack share the room for two (C2, C4), one that waits too long gets
// status 75 and comes back (C2), an idle stack gives way with its data kept (C3), a killed supervisor leaves
// nothing up after the resume, services that do not get healthy fail the check (C1), and a plan without the
// setting is as before (C4).

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/e2e/fakedocker"
)

// stacksHarness is a harness with the stand-in Docker, a compose file with db and cache, and a plan of one batch
// whose RUN.tsv has the header lines too. containers is the content of the [containers] table.
func stacksHarness(t *testing.T, pkgs []string, header, containers string) (*Harness, *Stacks) {
	t.Helper()
	h := New(t)
	d := h.Stacks()
	noTriage(h)
	// A script's wait for its containers prints nothing, and must not count as a stall.
	h.EditConfig("timeout = \"30s\"\nstall_timeout = \"10s\"\n", "timeout = \"110s\"\nstall_timeout = \"100s\"\n")
	h.EditConfig("[notify]\n", "[check]\nmax = 8\nmemory = \"off\"\n\n[containers]\n"+containers+"\n[notify]\n")
	h.write(filepath.Join(h.Repo, "compose.yaml"), "services:\n  db:\n    image: db:1\n  cache:\n    image: cache:1\n")
	files := planFiles([][]string{pkgs})
	files["RUN.tsv"] = header + files["RUN.tsv"]
	for name, text := range files {
		h.write(filepath.Join(h.Repo, Plan, name), text)
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "e2e: a plan with services")
	d.Service("db", fakedocker.Service{ReadyMS: 300, MemMB: 64})
	return h, d
}

// stackEventsOf is the containers events of pkg, oldest first.
func stackEventsOf(t *testing.T, evs []core.Event, pkg string) []core.ContainersData {
	t.Helper()
	var out []core.ContainersData
	for _, e := range evs {
		if e.Type != core.EvContainers || string(e.Pkg) != pkg {
			continue
		}
		var d core.ContainersData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

// stackStates is the events' states, each with its reason when it has one: "stopped wanted".
func stackStates(ds []core.ContainersData) []string {
	var out []string
	for _, d := range ds {
		out = append(out, strings.TrimSpace(d.State+" "+d.Why))
	}
	return out
}

// firstStack is the first of the events with the state.
func firstStack(ds []core.ContainersData, state string) (core.ContainersData, bool) {
	for _, d := range ds {
		if d.State == state {
			return d, true
		}
	}
	return core.ContainersData{}, false
}

// assertStacksDone checks that the run finished with every package done, and that no container and no container
// lease is left.
func assertStacksDone(t *testing.T, h *Harness, d *Stacks, pkgs []string) {
	t.Helper()
	st, _ := state(t, h)
	if st.Status != core.RunFinished {
		t.Errorf("run %s (%s), want finished", st.Status, st.Reason)
	}
	for _, p := range pkgs {
		if ps := pkgState(st, p); ps == nil || ps.Status != core.PkgDone {
			t.Errorf("%s: %+v, want done; its script printed:\n%s", p, ps, d.Out(p))
		}
	}
	if cs := d.State().Containers; len(cs) != 0 {
		t.Errorf("containers left after the run: %+v", cs)
	}
	if ls := stackLeasesLeft(t, h); len(ls) != 0 {
		t.Errorf("container leases left after the run: %+v", ls)
	}
	if t.Failed() {
		t.Log(dump(t, h))
	}
}

// stackLeasesLeft is the container leases in the queue's file.
func stackLeasesLeft(t *testing.T, h *Harness) []core.Lease {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.Home, "queue.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var q struct {
		Leases []core.Lease `json:"leases"`
	}
	if err == nil {
		err = json.Unmarshal(b, &q)
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []core.Lease
	for _, l := range q.Leases {
		if l.Kind == core.KindContainers {
			out = append(out, l)
		}
	}
	return out
}

// TestE2EV234TwoStacksFit: four packages work at once in memory that one session with a stack would fill by the
// old counting. Each needs a stack; two stacks fit, so the others wait, never more than two are up, and all four
// finish (C2, C4).
func TestE2EV234TwoStacksFit(t *testing.T) {
	fullSet(t)
	t.Parallel()
	pkgs := []string{"1.1", "1.2", "1.3", "1.4"}
	h, d := stacksHarness(t, pkgs, "# services: db\n", "")
	h.EditConfig("default_estimate = \"1G\"\n", "default_estimate = \"8G\"\n")
	// 9.5G less the reserve of 1G: four sessions of 1G and two stacks of 2G, with 0.5G over.
	h.SetMemAvailable(9728 << 20)
	for _, p := range pkgs {
		d.Session(p, `touch "$FAKEDOCKER_DIR/session.`+p+`"
await 4 session.
wavego check --services db -- `+InDB(p, `touch "$FAKEDOCKER_DIR/in.`+p+`"; await 2 in.; sleep 1`))
	}

	mustRun(t, h, 0, "run", Plan, "--all", "--max", "4")
	assertStacksDone(t, h, d, pkgs)
	if n := d.State().MostUp(); n != 2 {
		t.Errorf("at most %d stacks were up at once, want 2", n)
	}
	_, evs := state(t, h)
	waited := 0
	for _, p := range pkgs {
		ds := stackEventsOf(t, evs, p)
		up, ok := firstStack(ds, core.ContainersUp)
		if !ok || !reflect.DeepEqual(up.Services, []string{"db"}) {
			t.Errorf("%s: containers events %q, want db up", p, stackStates(ds))
		}
		if _, ok := firstStack(ds, core.ContainersWaiting); ok && up.WaitedMS > 0 {
			waited++
		}
	}
	if waited < 2 {
		t.Errorf("%d packages waited for their stack, want at least the two that did not fit\n%s", waited, dump(t, h))
	}
}

// TestE2EV234WaitsThenComesBack: 1.2 finds the only place taken and gets status 75 with one line after
// containers.wait; the same command, run again in the same session, has kept its place and passes (C2).
func TestE2EV234WaitsThenComesBack(t *testing.T) {
	fullSet(t)
	t.Parallel()
	pkgs := []string{"1.1", "1.2"}
	h, d := stacksHarness(t, pkgs, "# services: db\n", "max = 1\nwait = \"30s\"\n")
	d.Session("1.1", "wavego check --services db -- "+InDB("1.1", `touch "$FAKEDOCKER_DIR/in.1.1"; await 1 back.1.2`))
	d.Session("1.2", `await 1 in.1.1
code=0
wavego check --services db -- `+InDB("1.2", "true")+` || code=$?
echo "first: $code"
[ "$code" = 75 ]
touch "$FAKEDOCKER_DIR/back.1.2"
wavego check --services db -- `+InDB("1.2", "true")+`
echo "second: $?"`)

	mustRun(t, h, 0, "run", Plan, "--all")
	assertStacksDone(t, h, d, pkgs)
	lines := strings.Split(strings.TrimSpace(dropSessionCap(d.Out("1.2"))), "\n")
	if len(lines) != 4 || lines[0] != "waiting for containers: place 1 of 1, about 2 min; run the same command again" ||
		lines[1] != "first: 75" || !strings.HasPrefix(lines[2], "ok  ") || lines[3] != "second: 0" {
		t.Errorf("1.2 saw:\n%s", d.Out("1.2"))
	}
	_, evs := state(t, h)
	ds := stackEventsOf(t, evs, "1.2")
	wait, _ := firstStack(ds, core.ContainersWaiting)
	up, _ := firstStack(ds, core.ContainersUp)
	if wait.Lease == "" || wait.Lease != up.Lease || wait.Place != 1 {
		t.Errorf("waited as %+v, up as %+v; want one lease from place 1", wait, up)
	}
	if up.WaitedMS < 30000 {
		t.Errorf("waited %d ms, want the 30 s of the first call counted", up.WaitedMS)
	}
	if n := len(callsOf(h, "1.2")); n != 1 {
		t.Errorf("1.2 took %d sessions, want one", n)
	}
	if n := d.State().MostUp(); n != 1 {
		t.Errorf("%d stacks were up at once, want 1", n)
	}
}

// TestE2EV234IdleStackGivesWay: the stack of 1.1 is idle, well before containers.idle, when 1.2 needs the only
// place: it is stopped, not removed, and 1.1's next check starts the same container with its data (C3).
func TestE2EV234IdleStackGivesWay(t *testing.T) {
	fullSet(t)
	t.Parallel()
	pkgs := []string{"1.1", "1.2"}
	h, d := stacksHarness(t, pkgs, "# services: db\n", "max = 1\n")
	d.Session("1.1", "wavego check --services db -- "+InDB("1.1", `echo kept > "$FAKEDOCKER_DATA/row"`)+`
touch "$FAKEDOCKER_DIR/idle.1.1"
await 1 done.1.2
wavego check --services db -- `+InDB("1.1", `grep kept "$FAKEDOCKER_DATA/row"`))
	d.Session("1.2", `await 1 idle.1.1
wavego check --services db -- `+InDB("1.2", "true")+`
touch "$FAKEDOCKER_DIR/done.1.2"`)

	mustRun(t, h, 0, "run", Plan, "--all")
	assertStacksDone(t, h, d, pkgs)
	_, evs := state(t, h)
	want := []string{"up", "idle", "stopped wanted", "up"}
	var got []string
	for _, s := range stackStates(stackEventsOf(t, evs, "1.1")) {
		if s != core.ContainersWaiting && len(got) < len(want) { // the second check may wait for 1.2's end
			got = append(got, s)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("containers of 1.1: %q, want %q first\n%s", got, want, dump(t, h))
	}
	var ops []string
	ids := map[string]bool{}
	for _, c := range d.State().Changes {
		if c.Project == StackProject("1.1") {
			ops, ids[c.ID] = append(ops, c.Op), true
		}
	}
	if !reflect.DeepEqual(ops, []string{"start", "stop", "start", "stop", "remove"}) || len(ids) != 1 {
		t.Errorf("containers of 1.1: %q of %d container(s), want one stopped, started again and removed at the end", ops, len(ids))
	}
	if n := d.State().MostUp(); n != 1 {
		t.Errorf("%d stacks were up at once, want 1", n)
	}
}

// TestE2EV234KilledSupervisor: the supervisor is killed while 1.1 tests on its stack, the one of 1.2 is held and
// 1.3 waits. The containers outlive it; the resume stops them before any session goes on, their leases and the
// request are gone, and the run finishes with nothing up.
func TestE2EV234KilledSupervisor(t *testing.T) {
	fullSet(t)
	t.Parallel()
	pkgs := []string{"1.1", "1.2", "1.3"}
	h, d := stacksHarness(t, pkgs, "# services: db\n", "max = 2\n")
	// After the resume each session notes what is up before its own check. They note it together, so that none
	// sees the stack another one just started.
	again := func(p string) string {
		return `if [ -e "$FAKEDOCKER_DIR/killed" ]; then
	docker ps -q > "$FAKEDOCKER_DIR/up.` + p + `"
	touch "$FAKEDOCKER_DIR/noted.` + p + `"
	await 3 noted.
	wavego check --services db -- ` + InDB(p, "true") + `
	exit 0
fi
`
	}
	d.Session("1.1", again("1.1")+"wavego check --services db -- "+InDB("1.1", `touch "$FAKEDOCKER_DIR/in.1.1"; exec sleep 100`))
	d.Session("1.2", again("1.2")+"wavego check --services db --hold 10m -- "+InDB("1.2", "true")+`
touch "$FAKEDOCKER_DIR/in.1.2"
exec sleep 100`)
	d.Session("1.3", again("1.3")+`await 2 in.
wavego check --services db -- `+InDB("1.3", "true"))

	id := detached(t, h, "run", Plan, "--all")
	waitFor(t, h, "two stacks and a request", func(evs []core.Event) bool {
		_, waits := firstStack(stackEventsOf(t, evs, "1.3"), core.ContainersWaiting)
		_, held := firstStack(stackEventsOf(t, evs, "1.2"), core.ContainersIdle)
		return waits && held && d.Has("in.1.1")
	})
	if ls := stackLeasesLeft(t, h); len(ls) != 3 {
		t.Errorf("%d container leases before the kill, want 3: %+v", len(ls), ls)
	}
	pids := startedPIDs(t, h)
	if len(pids) != 1 {
		t.Fatalf("supervisor pids %v, want one", pids)
	}
	if err := syscall.Kill(pids[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitGonePID(t, pids[0])
	if left := h.waitGone(20 * time.Second); len(left) != 0 { // the sessions end with their supervisor
		t.Fatalf("still running after the kill: %v", left)
	}
	s := d.State()
	if up := s.Up(); !reflect.DeepEqual(up, []string{StackProject("1.1"), StackProject("1.2")}) {
		t.Fatalf("up after the kill: %v; want the stacks of 1.1 and 1.2, which nobody was there to stop", up)
	}
	before := len(s.Changes)
	h.write(filepath.Join(d.Dir, "killed"), "")

	mustRun(t, h, 0, "resume", id)
	assertStacksDone(t, h, d, pkgs)
	for _, p := range pkgs {
		if b, err := os.ReadFile(filepath.Join(d.Dir, "up."+p)); err != nil || len(b) != 0 {
			t.Errorf("up when the resumed session of %s started: %q (%v), want nothing", p, b, err)
		}
	}
	stopped := map[string]bool{}
	for _, c := range d.State().Changes[before:] {
		if c.Op != "stop" {
			break
		}
		stopped[c.Project] = true
	}
	if len(stopped) != 2 {
		t.Errorf("the resume first stopped %v, want both stacks", stopped)
	}
	_, evs := state(t, h)
	resumed := 0
	for i, e := range evs {
		if e.Type == core.EvRunStarted {
			resumed = i
		}
	}
	for _, p := range pkgs {
		ds := stackEventsOf(t, evs[resumed:], p)
		if len(ds) == 0 || ds[0].State != core.ContainersStopped || ds[0].Why != core.ContainersWhyEnded {
			t.Errorf("%s: containers events after the resume %q, want the old stack or wait ended first", p, stackStates(ds))
		}
	}
	if t.Failed() {
		t.Log(dump(t, h))
	}
}

// TestE2EV234PlanWithoutServices: a plan without the setting has one lease per session with everything in it: only
// one session of the default estimate fits, Docker's memory is in its peak, its own `docker compose up` and
// `wavego check --services` both work, and nothing about container leases is recorded (C4).
func TestE2EV234PlanWithoutServices(t *testing.T) {
	fullSet(t)
	t.Parallel()
	pkgs := []string{"1.1", "1.2"}
	h, d := stacksHarness(t, pkgs, "", "")
	h.EditConfig("default_estimate = \"1G\"\n", "default_estimate = \"8G\"\n")
	h.SetMemAvailable(10 << 30)
	d.Session("1.1", `docker compose up -d --wait db
wavego check -- `+InDB("1.1", "sleep 2"))
	d.Session("1.2", "wavego check --services db -- "+InDB("1.2", "sleep 2"))

	mustRun(t, h, 0, "run", Plan, "--all", "--max", "2")
	assertStacksDone(t, h, d, pkgs)
	if n := d.State().MostUp(); n != 1 {
		t.Errorf("%d stacks were up at once, want 1", n)
	}
	_, evs := state(t, h)
	if n := count(evs, core.EvContainers, ""); n != 0 {
		t.Errorf("%d containers events, want none", n)
	}
	queued, peaks := map[string]core.PkgQueuedData{}, map[string]int64{}
	for _, e := range evs {
		var q core.PkgQueuedData
		var m core.MemPeakData
		switch {
		case e.Type == core.EvPkgQueued && e.Decode(&q) == nil:
			queued[string(e.Pkg)] = q
		case e.Type == core.EvMemPeak && e.Decode(&m) == nil:
			peaks[string(e.Pkg)] = m.DockerBytes
		}
	}
	for _, p := range pkgs {
		if q := queued[p]; q.Class != "" || q.Estimate != 8<<30 {
			t.Errorf("%s queued as %+v, want no class and the default estimate", p, q)
		}
		if peaks[p] != 64<<20 {
			t.Errorf("%s: %d bytes of Docker in its peak, want its 64 MiB", p, peaks[p])
		}
	}
}

// TestE2EV234ServicesNotHealthy: outside a session, services that are unhealthy or too slow fail the check with the
// end of their log and the command does not run; a slow one that makes it is waited for. The stack is down after
// each (C1).
func TestE2EV234ServicesNotHealthy(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, d := stacksHarness(t, []string{"1.1"}, "", "start = \"10s\"\n")
	d.Service("db", fakedocker.Service{ReadyMS: 200, Unhealthy: true, Log: []string{"starting", "FATAL: no space left on device"}})
	d.Service("cache", fakedocker.Service{ReadyMS: 60000, Log: []string{"loading the snapshot"}})
	ran := filepath.Join(h.Root, "ran")
	fails := func(service string, wants ...string) {
		t.Helper()
		out := mustRun(t, h, core.ExitStopped, "check", "--services", service, "--", "touch", ran)
		for _, w := range wants {
			if !strings.Contains(out, w) {
				t.Errorf("--services %s does not say %q:\n%s", service, w, out)
			}
		}
		if _, err := os.Stat(ran); err == nil {
			t.Errorf("--services %s: the command ran", service)
		}
		if s := d.State(); len(s.Changes) == 0 || len(s.Up()) != 0 {
			t.Errorf("--services %s: up after the check: %v", service, s.Up())
		}
	}
	fails("db", "db (unhealthy)", "FATAL: no space left on device")
	fails("cache", "cache (starting)", "limit 10s", "loading the snapshot")

	d.Service("db", fakedocker.Service{ReadyMS: 1500})
	mustRun(t, h, 0, "check", "--services", "db", "--", "docker", "exec", "repo-db-1", "touch", ran)
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("the command did not run: %v", err)
	}
	if up := d.State().Up(); len(up) != 0 {
		t.Errorf("up after the check: %v", up)
	}
}
