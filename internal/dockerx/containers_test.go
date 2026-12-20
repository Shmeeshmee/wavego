package dockerx

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// inspectRows is a recorded `docker inspect --format` answer for the worktree's two projects, plus a row of
// a foreign project that must never be listed.
const inspectRows = "bbbbbbbbbbbb2222\t/shop-wgo1-1-9-web-1\tweb\tshop-wgo1-1-9\tnginx:1.27\texited\t\t2\t137\t2026-12-05T08:00:00.5Z\n" +
	"aaaaaaaaaaaa1111\t/shop-wgo1-1-9-db-1\tdb\tshop-wgo1-1-9\tpostgres:16\trunning\thealthy\t0\t0\t2026-12-05T07:59:58.123456789Z\n" +
	"cccccccccccc3333\t/extra-cache-1\tcache\textra\tredis:7\trunning\t<no value>\t1\t0\t0001-01-01T00:00:00Z\n" +
	"dddddddddddd4444\t/shop-db-1\tdb\tshop\tpostgres:16\trunning\thealthy\t0\t0\t2026-12-01T00:00:00Z\n" +
	"broken row\n"

func containersFake() *core.FakeRunner {
	f := fake()
	f.On("docker ps -aq --filter label=com.docker.compose.project=shop-wgo1-1-9", core.Response{Stdout: "aaaaaaaaaaaa\nbbbbbbbbbbbb\n"})
	f.On("docker ps -aq --filter label=com.docker.compose.project=extra", core.Response{Stdout: "cccccccccccc\n"})
	f.On("docker inspect", core.Response{Stdout: inspectRows})
	f.On("docker stats", core.Response{Stdout: "aaaaaaaaaaaa\t56.5MiB / 7.6GiB\ncccccccccccc\t2MiB / 7.6GiB\n"})
	return f
}

func TestContainersParsesEveryField(t *testing.T) {
	f := containersFake()
	got, err := NewWith(f, found).Containers(wtDir, mainDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("Containers = %+v, want the three of the worktree's projects", got)
	}
	// Sorted by project, then service.
	if got[0].Project != "extra" || got[1].Service != "db" || got[2].Service != "web" {
		t.Fatalf("order: %+v", got)
	}
	db := got[1]
	want := core.Container{ID: "aaaaaaaaaaaa1111", Name: "shop-wgo1-1-9-db-1", Service: "db", Project: "shop-wgo1-1-9",
		Image: "postgres:16", State: "running", Health: "healthy", MemBytes: 56.5 * (1 << 20),
		StartedAt: time.Date(2026, 12, 5, 7, 59, 58, 123456789, time.UTC)}
	if db != want {
		t.Fatalf("db = %+v\nwant %+v", db, want)
	}
	web := got[2]
	if web.State != "exited" || web.ExitCode != 137 || web.Restarts != 2 || web.MemBytes != 0 || web.Health != "" {
		t.Fatalf("web = %+v", web)
	}
	cache := got[0]
	if cache.Health != "" || !cache.StartedAt.IsZero() || cache.Restarts != 1 || cache.MemBytes != 2<<20 {
		t.Fatalf("cache = %+v", cache)
	}
	for _, c := range got {
		if c.Project == "shop" {
			t.Fatalf("the main checkout's container is listed: %+v", c)
		}
	}
	// Memory is asked only of the running ones.
	for _, l := range f.Lines() {
		if strings.HasPrefix(l, "docker stats") && strings.Contains(l, "bbbbbbbbbbbb2222") {
			t.Fatalf("stats asked of a stopped container: %s", l)
		}
		if strings.Contains(l, "label=com.docker.compose.project=shop ") || strings.HasSuffix(l, "label=com.docker.compose.project=shop") {
			t.Fatalf("asked for the main checkout's project: %s", l)
		}
	}
}

func TestContainersWithoutDocker(t *testing.T) {
	f := containersFake()
	got, err := NewWith(f, missing).Containers(wtDir, mainDir)
	if err != nil || got != nil || len(f.Calls()) != 0 {
		t.Fatalf("Containers = %v, %v after %v; want nothing, no error, no call", got, err, f.Lines())
	}
}

func TestContainersNoneStarted(t *testing.T) {
	f := &core.FakeRunner{}
	got, err := NewWith(f, found).Containers(wtDir, mainDir)
	if err != nil || len(got) != 0 {
		t.Fatalf("Containers = %v, %v", got, err)
	}
	for _, l := range f.Lines() {
		if strings.HasPrefix(l, "docker inspect") {
			t.Fatalf("inspect without containers: %s", l)
		}
	}
}

func TestContainersDaemonDown(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("docker ps", core.Response{Exit: 1, Stderr: "Cannot connect to the Docker daemon"})
	if _, err := NewWith(f, found).Containers(wtDir, mainDir); err == nil || !strings.Contains(err.Error(), "daemon") {
		t.Fatalf("err = %v", err)
	}
}

func TestLogsTailAndLimit(t *testing.T) {
	for _, c := range []struct {
		ask  int
		want string
	}{{0, "300"}, {50, "50"}, {2000, "2000"}, {5000, "2000"}, {-3, "300"}} {
		f := &core.FakeRunner{}
		f.On("docker logs", core.Response{Stdout: "2026-12-05T08:00:00.000000001Z ready\n"})
		got, err := NewWith(f, found).Logs("aaaaaaaaaaaa", c.ask)
		if err != nil || string(got) != "ready\n" {
			t.Fatalf("Logs = %q, %v", got, err)
		}
		want := "docker logs --timestamps --tail " + c.want + " aaaaaaaaaaaa"
		if l := f.Lines(); len(l) != 1 || l[0] != want {
			t.Fatalf("tail %d: calls %v, want %q", c.ask, l, want)
		}
	}
}

func TestLogsMergesStreamsInOrder(t *testing.T) {
	f := &core.FakeRunner{}
	f.On("docker logs", core.Response{
		Stdout: "2026-12-05T08:00:01Z starting\n2026-12-05T08:00:03Z listening on :8080\n",
		Stderr: "2026-12-05T08:00:02Z ERROR: no config\n  at line 3\n",
	})
	got, err := NewWith(f, found).Logs("aaaaaaaaaaaa", 3)
	if err != nil {
		t.Fatal(err)
	}
	if want := "ERROR: no config\n  at line 3\nlistening on :8080\n"; string(got) != want {
		t.Fatalf("Logs = %q, want %q", got, want)
	}
}

func TestLogsRefusesBadIDAndMissingDocker(t *testing.T) {
	f := &core.FakeRunner{}
	for _, id := range []string{"", "--help", "a b", "../x"} {
		if _, err := NewWith(f, found).Logs(id, 10); err == nil {
			t.Errorf("Logs(%q) did not fail", id)
		}
	}
	if _, err := NewWith(f, missing).Logs("aaaaaaaaaaaa", 10); err == nil {
		t.Error("Logs without docker did not fail")
	}
	if len(f.Calls()) != 0 {
		t.Fatalf("calls: %v", f.Lines())
	}
	f.On("docker logs", core.Response{Exit: 1, Stderr: "No such container"})
	if _, err := NewWith(f, found).Logs("aaaaaaaaaaaa", 10); err == nil || !strings.Contains(err.Error(), "No such container") {
		t.Fatalf("err = %v", err)
	}
}
