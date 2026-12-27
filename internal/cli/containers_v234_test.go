package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// containerLeases is a session that runs, one that waits, two stacks and two requests for containers.
func containerLeases(now time.Time) []core.Lease {
	l := func(id, pkg, kind, class, state string, est int64, ago time.Duration) core.Lease {
		o := core.Lease{ID: id, LeaseRequest: core.LeaseRequest{RunID: "demo-r1", Project: "example-app", Pkg: core.PackageID(pkg),
			Kind: kind, Class: class, Estimate: est}, State: state, OwnerPID: 42, EnqueuedAt: now.Add(-ago)}
		if state == queue.StateRunning {
			o.StartedAt = now.Add(-ago)
		}
		return o
	}
	ls := []core.Lease{
		l("L1", "1.1", core.KindPackage, core.ClassBare, queue.StateRunning, 1<<30, 20*time.Minute),
		l("L2", "1.1", core.KindContainers, "svc:cache,db", queue.StateRunning, 2<<30, 5*time.Minute),
		l("L3", "1.2", core.KindContainers, core.ClassStack, queue.StateRunning, 6<<30, 9*time.Minute),
		l("L4", "1.3", core.KindContainers, "svc:db", queue.StateQueued, 2<<30, 90*time.Second),
		l("L5", "1.4", core.KindContainers, "svc:db", queue.StateQueued, 2<<30, 10*time.Second),
		l("L6", "1.5", core.KindPackage, core.ClassBare, queue.StateQueued, 1<<30, time.Minute),
	}
	ls[2].Idle, ls[2].HoldUntil = now.Add(-2*time.Minute), now.Add(8*time.Minute)
	ls[3].Reason = "memory: needs 2G, 1G free"
	return ls
}

// v2.34 SPEC C6: `wavego queue` with stacks, and the same sessions without.
func TestQueueContainersGolden(t *testing.T) {
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	all := containerLeases(now)
	cfg := config.Default()
	probe := doctorProbe{total: 32 << 30, avail: 12 << 30}
	var with, without bytes.Buffer
	if err := printQueue(&with, cfg, probe, all, core.ContainerUse{Stacks: 2, Bytes: 5 << 30, Waiting: 2}, nil, now); err != nil {
		t.Fatal(err)
	}
	golden(t, "queue-containers.golden", with.String())
	if err := printQueue(&without, cfg, probe, []core.Lease{all[0], all[5]}, core.ContainerUse{}, nil, now); err != nil {
		t.Fatal(err)
	}
	golden(t, "queue-sessions.golden", without.String())
	cfg.Containers.Max = 4
	with.Reset()
	if err := printQueue(&with, cfg, probe, all[1:2], containerUse(nil, all[1:2]), nil, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(with.String(), "containers: 1 stack of 4 at most, 2G, 0 waiting\n") {
		t.Errorf("containers.max: %s", with.String())
	}
}

// `wavego watch` tells checks that wait for containers from sessions, and shows the wait of a package.
func TestWatchContainers(t *testing.T) {
	got := strings.Join(queueLines(watchQueueState{Waiting: queue.Waiting(containerLeases(watchNow))}, watchNow, 200, false), "\n")
	want := "queue: 2 checks wait for containers:\n" +
		"  example-app 1.3 of run demo-r1: memory: needs 2G, 1G free (for 1m30s)\n" +
		"  example-app 1.4 of run demo-r1: waits its turn (for 10s)\n" +
		"queue: 1 session waits:\n" +
		"  example-app 1.5 of run demo-r1: waits its turn (for 1m00s)"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	v := &report.View{State: core.RunState{Status: core.RunRunning, Batches: []core.BatchState{{N: 1, Packages: []core.PkgState{{ID: "1.3",
		Status: core.PkgRunning, Containers: core.PkgContainers{State: core.ContainersWaiting, Services: []string{"db"}, Since: watchNow.Add(-90 * time.Second)}}}}}}}
	if s := strings.Join(packageTable(v, watchNow, 200, false), "\n"); !strings.Contains(s, "waits for containers (db) for 1m30s") {
		t.Errorf("the package does not say that it waits:\n%s", s)
	}
}

func TestDoctorCompose(t *testing.T) {
	learned := func() ([]core.EstimateRow, error) {
		return []core.EstimateRow{
			{Project: "example-app", Kind: core.KindContainers, Class: "svc:db", Estimate: 3 << 30, Source: core.EstimateLearned},
			{Project: "example-app", Kind: core.KindContainers, Class: "stack", Estimate: 9 << 30, Source: core.EstimateDefault},
			{Project: "example-app", Kind: core.KindPackage, Class: core.ClassBare, Estimate: 2 << 30, Source: core.EstimateLearned},
		}, nil
	}
	for name, c := range map[string]struct {
		mod   func(*doctorEnv, *core.FakeRunner)
		level string
		want  string
	}{
		"default": {func(e *doctorEnv, _ *core.FakeRunner) { e.Cfg.Run.Max = 3 }, levelOK, // 40G - 6G - 3 x 1G = 31G
			"docker compose has --wait; 15 stacks of 2G (the default, nothing learned yet) fit now beside 3 session(s) of 1G"},
		"learned": {func(e *doctorEnv, _ *core.FakeRunner) { e.Cfg.Run.Max, e.Estimates = 3, learned }, levelOK, // 28G
			"docker compose has --wait; 9 stacks of 3G (the largest learned size) fit now beside 3 session(s) of 2G"},
		"max": {func(e *doctorEnv, _ *core.FakeRunner) { e.Cfg.Run.Max, e.Cfg.Containers.Max = 3, 4 }, levelOK,
			"docker compose has --wait; 4 stacks of 2G (the default, nothing learned yet) fit now beside 3 session(s) of 1G, 4 at most (containers.max)"},
		"none fits": {func(e *doctorEnv, _ *core.FakeRunner) {
			e.Cfg.Run.Max, e.Probe = 3, doctorProbe{total: 64 << 30, avail: 10 << 30, scopes: true}
		}, levelWarning, "docker compose has --wait; 0 stacks of 2G (the default, nothing learned yet) fit now beside 3 session(s) of 1G: " +
			"a check that needs containers waits until sessions end; lower run.max or memory.reserve"},
		"session": {func(e *doctorEnv, _ *core.FakeRunner) { e.Cfg.Containers.Mode = "session" }, levelOK,
			"docker compose has --wait; containers.mode = session: a session holds its containers from its start to its end"},
		"old": {func(_ *doctorEnv, r *core.FakeRunner) {
			r.On("docker compose up --help", core.Response{Stdout: "  -d, --detach\n"})
		}, levelWarning, "this docker compose has no --wait and --wait-timeout; `wavego check --services` cannot start services; update the Docker Compose plugin"},
		"no plugin": {func(_ *doctorEnv, r *core.FakeRunner) {
			r.On("docker compose up --help", core.Response{Stderr: "unknown command", Exit: 1})
		}, levelWarning, "docker compose up --help failed: unknown command; `wavego check --services` cannot start services; install the Docker Compose plugin"},
	} {
		t.Run(name, func(t *testing.T) {
			env, r := okEnv(t)
			c.mod(&env, r)
			if l := lineOf(t, doctor(env), "compose"); l.Level != c.level || l.Text != c.want {
				t.Errorf("got %+v\nwant %s %s", l, c.level, c.want)
			}
		})
	}
	env, r := okEnv(t)
	env.Docker = func() bool { return false }
	for _, l := range doctor(env) {
		if l.Item == "compose" {
			t.Errorf("a compose line without docker: %+v", l)
		}
	}
	if strings.Contains(strings.Join(r.Lines(), "\n"), "docker compose") {
		t.Error("doctor ran docker compose without docker")
	}
}
