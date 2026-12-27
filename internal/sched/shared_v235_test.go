package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/shared"
)

// sharedProj is the compose project of the shared services of the runs in w.
func (w *world) sharedProj() string { return shared.ServerProject("repo", prefix, w.root) }

// shareDB lets the repository share db. Its drop command writes a line to the file whose lines dropped returns.
func shareDB(t *testing.T, w *world) (dropped func() string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "drops")
	w.dock.compose = []string{"db", "web"}
	w.dock.version, w.dock.config = "2.24.6", `{"services":{"db":{"ports":[{"target":5432}]},"web":{}}}`
	writeFile(t, filepath.Join(w.root, ".wavego", "services.conf"), "# shared: db\n"+
		"# env: DATABASE_URL=127.0.0.1:{port:db:5432}/{name}\n# create: true {name}\n"+
		"# drop: echo {name} $DATABASE_URL >> "+log+"\n")
	atStart, err := os.ReadFile(filepath.Join(w.root, ".wavego", "services.conf"))
	if err != nil {
		t.Fatal(err)
	}
	loadSharedAt = func(string, string) (*shared.File, error) { return shared.Parse(atStart, nil) }
	t.Cleanup(func() { loadSharedAt = shared.LoadAt })
	return func() string {
		b, _ := os.ReadFile(log)
		return strings.TrimSpace(string(b))
	}
}

// sharedWorld is a stackWorld whose packages share db; sessions in the run checkout may use nothing.
func sharedWorld(t *testing.T, svc map[core.PackageID]string, batches ...string) (*world, *queue.Queue, func() string) {
	t.Helper()
	w := newWorld(t, batches...)
	withServices(t, w, "db", svc)
	planHeader(t, w, "# integrate-services: none")
	w.launc.gate = true
	q := sharedQueue(t, w)
	return w, q, shareDB(t, w)
}

func planHeader(t *testing.T, w *world, line string) {
	t.Helper()
	path := filepath.Join(w.root, planDir, "RUN.tsv")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, line+"\n"+string(b))
}

// useShared does what a check in the session with the folder dir does by INTERFACES §4: under the lock it starts the
// services when they are not up, with a lease of the supervisor's, and makes the package's database when it has
// none. It returns what it did.
func (w *world) useShared(q *queue.Queue, pkg core.PackageID, dir string) (did string) {
	run := w.store.only(w.t)
	home := filepath.Join(run.Dir(), sharedDir)
	if err := os.MkdirAll(home, 0o755); err != nil {
		w.t.Error(err)
	}
	unlock, err := lockFile(w.clock, filepath.Join(home, sharedLockFile), 0)
	if err != nil {
		w.t.Error(err)
	}
	defer unlock()
	if readShared(run).State != core.SharedUp {
		id, err := q.Enqueue(core.LeaseRequest{RunID: run.ID(), Project: "repo", Pkg: queue.SharedPkg,
			Kind: core.KindContainers, Estimate: 2 << 30, Class: "svc:db", Services: []string{"db"}, OwnerPID: os.Getpid()})
		if err != nil {
			w.t.Error(err)
		}
		if ok, why, err := q.TryAdmit(id); !ok || err != nil {
			w.t.Errorf("the shared services wait: %s %v", why, err)
		}
		_ = w.dock.UpProject(context.Background(), w.root, w.sharedProj(), "", []string{"db"}, 0)
		b, _ := json.Marshal(map[string]any{"state": core.SharedUp, "lease": id, "prepared": true})
		if err := os.WriteFile(filepath.Join(home, sharedStateFile), b, 0o644); err != nil {
			w.t.Error(err)
		}
		_ = run.Emit(core.NewEvent(core.EvShared, core.SharedData{State: core.SharedUp, Services: []string{"db"}, Project: w.sharedProj()}))
		did = "up "
	}
	note := filepath.Join(dir, sharedNoteFile)
	if _, err := os.Stat(note); err != nil {
		if err := os.WriteFile(note, []byte("{}\n"), 0o644); err != nil {
			w.t.Error(err)
		}
		_ = run.Emit(core.NewEvent(core.EvShared, core.SharedData{State: core.SharedCreated, Package: pkg}))
		did += "created"
	}
	return strings.TrimSpace(did)
}

func (w *world) use(q *queue.Queue, pkg core.PackageID) string {
	return w.useShared(q, pkg, w.store.only(w.t).PkgDir(pkg))
}

func (w *world) gone() string {
	w.dock.mu.Lock()
	defer w.dock.mu.Unlock()
	return strings.Join(w.dock.gone, " ")
}

// sharedEvents is the shared events as "<state> <package>".
func (w *world) sharedEvents() string {
	var out []string
	for _, e := range eventsOf(w.t, w.store.only(w.t), core.EvShared) {
		var d core.SharedData
		_ = e.Decode(&d)
		out = append(out, strings.TrimSpace(d.State+" "+string(d.Package)))
	}
	return strings.Join(out, ", ")
}

// wantSharedGone fails unless nothing is left of the shared services: project, lease and files.
func (w *world) wantSharedGone(q *queue.Queue) {
	w.t.Helper()
	run := w.store.only(w.t)
	if w.gone() != w.sharedProj() {
		w.t.Errorf("removed the projects %q, want %s once", w.gone(), w.sharedProj())
	}
	if got := stackLeases(w.t, q); got != "" {
		w.t.Errorf("leases of %q", got)
	}
	notes, _ := filepath.Glob(filepath.Join(run.Dir(), "packages", "*", sharedNoteFile))
	if sharedLeft(run) || len(notes) > 0 {
		w.t.Errorf("the run folder still says the services are up; notes %v", notes)
	}
}

func startedAre(t *testing.T, w *world, n int) {
	t.Helper()
	until(t, fmt.Sprintf("%d sessions", n), func() bool { return w.launc.started() == n })
}

// The drop command runs when a package ends, whether it is done, left or stopped, with the variables and the name of
// that package, and once; a package that made nothing drops nothing.
func TestSharedDropAtAPackagesEnd(t *testing.T) {
	want := "wgo_tp_1_1 127.0.0.1:45432/wgo_tp_1_1"
	t.Run("done", func(t *testing.T) {
		w, q, dropped := sharedWorld(t, nil, "1.1 1.2")
		ch := w.start(w.opts())
		startedAre(t, w, 2)
		if did := w.use(q, "1.1"); did != "up created" {
			t.Fatalf("the check did %q", did)
		}
		w.launc.finish("1.1")
		until(t, "the drop", func() bool { return strings.Contains(w.sharedEvents(), "dropped 1.1") })
		if dropped() != want || w.gone() != "" || stackLeases(t, q) != string(queue.SharedPkg) {
			t.Fatalf("dropped %q, removed %q, leases of %q", dropped(), w.gone(), stackLeases(t, q))
		}
		w.launc.finish("1.2")
		startedAre(t, w, 3)
		w.launc.finish("batch-1")
		if err := w.wait(ch); err != nil {
			t.Fatal(err)
		}
		if dropped() != want {
			t.Fatalf("dropped %q", dropped())
		}
		if got := w.sharedEvents(); got != "up, created 1.1, dropped 1.1, stopped" {
			t.Fatalf("events %s", got)
		}
		w.wantSharedGone(q)
	})
	t.Run("left", func(t *testing.T) {
		w, q, dropped := sharedWorld(t, nil, "1.1")
		w.repo.verdicts["1.1"] = core.Verdict{Stage: core.StageVerify, Reason: "dirty tree"}
		ch := w.start(w.opts())
		startedAre(t, w, 1)
		w.use(q, "1.1")
		w.launc.finish("1.1")
		if err := w.wait(ch); !errors.Is(err, core.ErrStopped) {
			t.Fatalf("err %v", err)
		}
		if dropped() != want {
			t.Fatalf("dropped %q", dropped())
		}
		w.wantSharedGone(q)
	})
	t.Run("stopped", func(t *testing.T) {
		w, q, dropped := sharedWorld(t, nil, "1.1")
		ch := w.start(w.opts())
		startedAre(t, w, 1)
		w.use(q, "1.1")
		w.stopAll(t, ch)
		if dropped() != want {
			t.Fatalf("dropped %q", dropped())
		}
		w.wantSharedGone(q)
	})
	t.Run("integration", func(t *testing.T) {
		w, q, dropped := sharedWorld(t, map[core.PackageID]string{"1.1": "none"}, "1.1")
		path := filepath.Join(w.root, planDir, "RUN.tsv")
		b, _ := os.ReadFile(path)
		writeFile(t, path, strings.Replace(string(b), "integrate-services: none", "integrate-services: db", 1))
		ch := w.start(w.opts())
		startedAre(t, w, 1)
		w.launc.finish("1.1")
		startedAre(t, w, 2)
		w.useShared(q, "batch-1", w.store.only(t).BatchDir(1))
		w.launc.finish("batch-1")
		if err := w.wait(ch); err != nil {
			t.Fatal(err)
		}
		if name := shared.Name(prefix, "batch-1"); !strings.HasPrefix(dropped(), name+" ") {
			t.Fatalf("dropped %q, want %s", dropped(), name)
		}
		w.wantSharedGone(q)
	})
}

// The worktree's own drop command is the one that runs; one that fails is an event with its last lines, and the
// services stay for the others.
func TestSharedDropThatFails(t *testing.T) {
	w, q, dropped := sharedWorld(t, nil, "1.1 1.2")
	ch := w.start(w.opts())
	startedAre(t, w, 2)
	w.use(q, "1.1")
	writeFile(t, filepath.Join(w.repo.WorktreePath(prefix, "1.1"), ".wavego", "services.conf"),
		"# shared: db\n# drop: echo no such database {name}; exit 3\n")
	w.launc.finish("1.1")
	until(t, "the event", func() bool { return strings.Contains(w.sharedEvents(), "failed 1.1") })
	evs := eventsOf(t, w.store.only(t), core.EvShared)
	var d core.SharedData
	_ = evs[len(evs)-1].Decode(&d)
	if !strings.Contains(d.Why, "exit status 3") || !strings.Contains(d.Why, "no such database wgo_tp_1_1") || dropped() != "" {
		t.Fatalf("event %+v, dropped %q", d, dropped())
	}
	st := core.Fold(w.events())
	if p := st.Pkg("1.1"); p.Status != core.PkgDone || st.Shared.State != core.SharedUp || w.gone() != "" {
		t.Fatalf("package %s, services %s, removed %q", p.Status, st.Shared.State, w.gone())
	}
	w.stopAll(t, ch)
}

// A package's file that shares more than the run does: the line with a port of the service that is not up is left out.
func TestSharedDropLeavesOutServicesTheRunDoesNotShare(t *testing.T) {
	w, q, dropped := sharedWorld(t, nil, "1.1 1.2")
	ch := w.start(w.opts())
	startedAre(t, w, 2)
	w.use(q, "1.1")
	path := filepath.Join(w.repo.WorktreePath(prefix, "1.1"), ".wavego", "services.conf")
	conf, err := os.ReadFile(filepath.Join(w.root, ".wavego", "services.conf"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, strings.Replace(string(conf), "# shared: db\n", "# shared: db web\n# env: WEB_URL=127.0.0.1:{port:web:80}\n", 1))
	w.dock.mu.Lock()
	w.dock.noPort = "web"
	w.dock.mu.Unlock()
	w.launc.finish("1.1")
	until(t, "the drop", func() bool {
		return strings.Contains(w.sharedEvents(), "dropped 1.1") || strings.Contains(w.sharedEvents(), "failed 1.1")
	})
	if got := dropped(); !strings.HasPrefix(got, "wgo_tp_1_1 ") || strings.Contains(w.sharedEvents(), "failed") {
		t.Fatalf("dropped %q, events %s", got, w.sharedEvents())
	}
	w.stopAll(t, ch)
}

// The drop command is the package's own: it gets a copy of the owner's settings and not the file itself.
func TestSharedDropGetsACopyOfTheSettings(t *testing.T) {
	w, q, dropped := sharedWorld(t, nil, "1.1 1.2")
	owner := filepath.Join(t.TempDir(), "owner.toml")
	writeFile(t, owner, "# mine\n")
	t.Setenv("WAVEGO_CONFIG", owner)
	ch := w.start(w.opts())
	startedAre(t, w, 2)
	w.use(q, "1.1")
	writeFile(t, filepath.Join(w.repo.WorktreePath(prefix, "1.1"), ".wavego", "services.conf"),
		"# shared: db\n# drop: echo changed > \"$WAVEGO_CONFIG\"\n")
	w.launc.finish("1.1")
	until(t, "the drop", func() bool { return strings.Contains(w.sharedEvents(), "dropped 1.1") })
	if b, err := os.ReadFile(owner); err != nil || string(b) != "# mine\n" {
		t.Errorf("the owner's file is %q, %v; %s", b, err, dropped())
	}
	w.stopAll(t, ch)
}

// The services stay up, whoever else waits for room, until every package that may use them is merged; then they go
// while the run goes on.
func TestSharedStopWhenNobodyIsLeft(t *testing.T) {
	w, q, _ := sharedWorld(t, map[core.PackageID]string{"1.2": "none", "2.1": "own:db"}, "1.1 1.2", "2.1")
	ch := w.start(w.opts())
	startedAre(t, w, 2)
	w.use(q, "1.1")
	// Not even a lease that a check marked as idle makes the services a spare stack.
	w.idle(q, readShared(w.store.only(t)).Lease, time.Time{})
	if _, err := q.Enqueue(core.LeaseRequest{RunID: "other-run", Project: "example-app", Pkg: "2.1",
		Kind: core.KindContainers, Estimate: 60 << 30, Class: "svc:db"}); err != nil {
		t.Fatal(err)
	}
	w.pass(queue.DefaultIdle + 10*time.Second)
	w.launc.finish("1.1")
	until(t, "the drop", func() bool { return strings.Contains(w.sharedEvents(), "dropped") })
	w.pass(20 * time.Second)
	w.launc.finish("1.2")
	startedAre(t, w, 3) // the integration: 1.1 is done and not merged
	w.pass(20 * time.Second)
	if w.gone() != "" || strings.Contains(w.sharedEvents(), "stopped") {
		t.Fatalf("removed %q before 1.1 was merged; events %s", w.gone(), w.sharedEvents())
	}
	w.launc.finish("batch-1")
	startedAre(t, w, 4)
	advanceUntil(t, w, "the end of the services", func() bool { return strings.Contains(w.sharedEvents(), "stopped") })
	until(t, "the release", func() bool { return !strings.Contains(stackLeases(t, q), string(queue.SharedPkg)) })
	var d core.SharedData
	evs := eventsOf(t, w.store.only(t), core.EvShared)
	_ = evs[len(evs)-1].Decode(&d)
	if w.gone() != w.sharedProj() || d.Why != sharedWhyUnused || d.Project != w.sharedProj() || !reflect.DeepEqual(d.Services, []string{"db"}) {
		t.Fatalf("removed %q, event %+v", w.gone(), d)
	}
	w.stopAll(t, ch)
	if w.gone() != w.sharedProj() {
		t.Fatalf("removed again at the end: %q", w.gone())
	}
}

// Who counts as left: a package of a graph that is not merged, unless it is on hold, ended badly or waits on one
// that did.
func TestSharedWanted(t *testing.T) {
	g := newGraph(t, "a", "b a", "c", "d")
	path := filepath.Join(g.root, planDir, "RUN.tsv")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	plan := string(b)
	sharedQueue(t, g.world)
	shareDB(t, g.world)
	runner := func(t *testing.T, services string) *runner {
		g.store.runs = nil
		writeFile(t, path, "# services: db\n# integrate-services: "+services+"\n"+plan)
		r := settingsRunner(t, g.world, g.opts())
		r.startShared()
		return r
	}
	r := runner(t, "none")
	steps := []struct {
		do   func()
		want bool
	}{
		{func() {}, true},
		{func() { r.setGraphMerged([]core.PackageID{"c"}) }, true},
		{func() { r.overShared("d") }, true},
		{func() { r.overShared("a") }, false}, // b waits on it
	}
	for i, s := range steps {
		if s.do(); r.sharedWanted() != s.want {
			t.Fatalf("step %d: wanted %v", i, !s.want)
		}
	}
	if r = runner(t, "db"); true {
		r.setGraphMerged([]core.PackageID{"a", "b", "c", "d"})
		if !r.sharedWanted() {
			t.Fatal("the finishing session may still use them")
		}
	}
}

// However a run ends, the project is removed with its volumes, the lease is given back and run.finished comes last.
func TestSharedIsRemovedAtTheEndOfTheRun(t *testing.T) {
	ends := map[string]func(w *world, q *queue.Queue, ch <-chan error) error{
		"finished": func(w *world, q *queue.Queue, ch <-chan error) error {
			w.launc.finish("1.1")
			startedAre(t, w, 2)
			w.launc.finish("batch-1")
			return w.wait(ch)
		},
		"stopped": func(w *world, q *queue.Queue, ch <-chan error) error {
			w.ints <- Interrupt{Now: true}
			return w.wait(ch)
		},
		"drained": func(w *world, q *queue.Queue, ch <-chan error) error {
			w.ints <- Interrupt{}
			until(t, "the drain", func() bool { return w.has(core.EvRunDraining) })
			w.launc.finish("1.1")
			return w.wait(ch)
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			w, q, _ := sharedWorld(t, nil, "1.1")
			ch := w.start(w.opts())
			startedAre(t, w, 1)
			w.use(q, "1.1")
			if err := end(w, q, ch); (err == nil) != (name == "finished") {
				t.Fatalf("err %v", err)
			}
			w.wantSharedGone(q)
			types := w.types()
			last := 0
			for i, typ := range types {
				if typ == core.EvShared {
					last = i
				}
			}
			if !strings.HasSuffix(w.sharedEvents(), "stopped") || last > len(types)-2 {
				t.Fatalf("events %s; the last of %d is number %d", w.sharedEvents(), len(types), last)
			}
		})
	}
}

// killedRun is a run whose supervisor was killed in package 1.1 with the shared services up; its lease died with it.
func killedRun(t *testing.T, w *world) *fakeRun {
	t.Helper()
	r := w.store.add(t,
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Repo: w.root, Prefix: prefix, Plan: planDir, Feature: feature, PID: 99,
			Batches: [][]core.PackageID{{"1.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}, BaseHead: "base000"}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l"}),
		ev(core.EvShared, 0, "", core.SharedData{State: core.SharedUp, Services: []string{"db"}, Project: w.sharedProj()}))
	writeFile(t, filepath.Join(r.Dir(), sharedDir, sharedStateFile), `{"state":"up","lease":"dead","prepared":true}`)
	writeFile(t, filepath.Join(r.PkgDir("1.1"), sharedNoteFile), "{}")
	return r
}

// A resume removes what the killed supervisor left up; the next check starts the services again and makes the
// package's database, whose volume is gone.
func TestSharedResumeStartsAgain(t *testing.T) {
	w, q, dropped := sharedWorld(t, nil, "1.1")
	w.launc.gate = false
	run := killedRun(t, w)
	var before, did string
	w.launc.scripts["1.1"] = func(sp core.SessionSpec) core.SessionResult {
		before, did = w.gone(), w.use(q, "1.1")
		writeReport(sp, "STATUS: done")
		return core.SessionResult{}
	}
	if err := Resume(context.Background(), w.deps(), run.ID(), Options{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	if before != w.sharedProj() || did != "up created" {
		t.Fatalf("removed %q before the first session, whose check did %q", before, did)
	}
	if !strings.HasPrefix(dropped(), "wgo_tp_1_1 ") || w.gone() != w.sharedProj()+" "+w.sharedProj() || sharedLeft(run) {
		t.Fatalf("dropped %q, removed %q", dropped(), w.gone())
	}
	if got := stackLeases(t, q); got != "" {
		t.Fatalf("leases of %q", got)
	}
}

// A resumed run shares what it shared at its start, as its checks do, whatever the file says by then.
func TestSharedResumeKeepsWhatTheRunStartedWith(t *testing.T) {
	w, _, _ := sharedWorld(t, nil, "1.1")
	w.launc.gate = false
	run := killedRun(t, w)
	writeFile(t, filepath.Join(w.root, ".wavego", "services.conf"), "# shared: web\n")
	var env []string
	w.launc.scripts["1.1"] = func(sp core.SessionSpec) core.SessionResult {
		env = sp.Env
		writeReport(sp, "STATUS: done")
		return core.SessionResult{}
	}
	if err := Resume(context.Background(), w.deps(), run.ID(), Options{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	if !slices.Contains(env, "WAVEGO_SHARED=db") {
		t.Fatalf("the session was not told that db is shared: %q", env)
	}
}

// A run that replaces a killed one removes its services too: both have the same compose project.
func TestSharedReplacedRunIsCleanedUp(t *testing.T) {
	w, _, _ := sharedWorld(t, nil, "1.1")
	w.launc.gate = false
	old := killedRun(t, w)
	if _, err := Run(context.Background(), w.deps(), w.opts()); err != nil {
		t.Fatal(err)
	}
	if w.gone() != w.sharedProj() || sharedLeft(old) {
		t.Fatalf("removed %q, left %v", w.gone(), sharedLeft(old))
	}
}

// A rollback removes what a killed supervisor left up.
func TestSharedRollbackRemoves(t *testing.T) {
	w, _, _ := sharedWorld(t, nil, "1.1")
	run := killedRun(t, w)
	writeFile(t, filepath.Join(run.BatchDir(1), preHeadFile), "pre000\n")
	if err := Rollback(w.deps(), run.ID(), 1, true, strings.NewReader("")); err != nil {
		t.Fatalf("rollback: %v\n%s", err, w.out.String())
	}
	if len(w.repo.resets) != 1 || w.gone() != w.sharedProj() || sharedLeft(run) {
		t.Fatalf("resets %v, removed %q", w.repo.resets, w.gone())
	}
}

// SweepShared, for gc, finds and removes what killed runs left up, and nothing while a run of the same plan is alive.
func TestSweepShared(t *testing.T) {
	w := newWorld(t, "1.1")
	run := killedRun(t, w)
	sweep := func(dry bool, want ...string) {
		t.Helper()
		got, err := SweepShared(w.store, w.dock, dry)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("swept %v, %v; want %v", got, err, want)
		}
	}
	alive = func(int, time.Time) bool { return true }
	sweep(false)
	alive = func(int, time.Time) bool { return false }
	sweep(true, run.ID())
	if w.gone() != "" || !sharedLeft(run) {
		t.Fatal("a dry run removed something")
	}
	w.dock.goneErr = errors.New("docker is away")
	if got, err := SweepShared(w.store, w.dock, false); err == nil || len(got) != 0 || !sharedLeft(run) {
		t.Fatalf("swept %v, %v", got, err)
	}
	w.dock.goneErr = nil
	sweep(false, run.ID())
	if w.gone() != w.sharedProj() || sharedLeft(run) {
		t.Fatalf("removed %q", w.gone())
	}
	sweep(false)
}

// Services that cannot be removed are warned of once and stay on record for the resume or gc; the lease is given back.
func TestSharedRemovalFails(t *testing.T) {
	w, q, _ := sharedWorld(t, nil, "1.1")
	w.dock.goneErr = errors.New("docker is away")
	ch := w.start(w.opts())
	startedAre(t, w, 1)
	w.use(q, "1.1")
	w.stopAll(t, ch)
	if n := len(w.warnings("docker is away")); n != 1 || !sharedLeft(w.store.only(t)) || stackLeases(t, q) != "" {
		t.Fatalf("%d warnings, left %v, leases of %q", n, sharedLeft(w.store.only(t)), stackLeases(t, q))
	}
}

// Before the supervisor removes the services it takes the lock under which a check starts them.
func TestSharedEndWaitsForTheLock(t *testing.T) {
	w, q, _ := sharedWorld(t, nil, "1.1")
	r := settingsRunner(t, w, w.opts())
	r.startShared()
	w.use(q, "1.1")
	unlock, err := lockFile(w.clock, r.sharedPath(sharedLockFile), 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); r.endShared() }()
	until(t, "the wait", func() bool { return w.clock.Waiters() > 0 })
	if w.gone() != "" {
		t.Fatal("removed under the lock of a check")
	}
	unlock()
	w.clock.Advance(stackLockPoll)
	<-done
	w.wantSharedGone(q)
}

// The sessions are told what is shared. With a compose that is too old, or a broken file, there is one warning and
// nothing is shared.
func TestSharedEnvironment(t *testing.T) {
	for name, change := range map[string]func(w *world){
		"shared":      func(*world) {},
		"old compose": func(w *world) { w.dock.version = "2.20.0" },
		"broken file": func(w *world) {
			writeFile(t, filepath.Join(w.root, ".wavego", "services.conf"), "# shared: nosuch\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			w, _, _ := sharedWorld(t, nil, "1.1")
			w.launc.gate = false
			change(w)
			if err := w.wait(w.start(w.opts())); err != nil {
				t.Fatal(err)
			}
			want, checkout, warned := "db", w.root, 0
			if name != "shared" {
				want, checkout, warned = "", "", 1
			}
			s := w.launc.specs[0]
			if envOf(s, "WAVEGO_SHARED") != want || envOf(s, "WAVEGO_RUN_CHECKOUT") != checkout {
				t.Fatalf("environment %q", s.Env)
			}
			if got := w.warnings("every package gets its own"); len(got) != warned {
				t.Fatalf("warnings %q", got)
			}
			if w.gone() != "" {
				t.Fatalf("removed %q although nothing was up", w.gone())
			}
		})
	}
}
