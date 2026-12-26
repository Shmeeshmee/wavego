package dockerx

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const upLine = "docker compose -p shop-wgo1-1-9 up -d --wait --wait-timeout 120"

func TestUpCommands(t *testing.T) {
	for _, c := range []struct {
		services []string
		wait     time.Duration
		want     string
	}{
		{[]string{"db", "cache"}, 2 * time.Minute, upLine + " db cache"},
		{nil, 2 * time.Minute, upLine},
		{nil, 1500 * time.Millisecond, "docker compose -p shop-wgo1-1-9 up -d --wait --wait-timeout 2"},
		{nil, 0, "docker compose -p shop-wgo1-1-9 up -d --wait --wait-timeout 1"},
	} {
		f := &core.FakeRunner{}
		if err := NewWith(f, found).Up(context.Background(), wtDir, c.services, c.wait); err != nil {
			t.Fatal(err)
		}
		if l := f.Calls(); len(l) != 1 || l[0].Line() != c.want || l[0].Dir != wtDir {
			t.Errorf("Up(%v, %s) ran %+v, want %q in %s", c.services, c.wait, l, c.want, wtDir)
		}
	}
}

func TestUpRefusesWithoutACall(t *testing.T) {
	f := &core.FakeRunner{}
	d := NewWith(f, found)
	for _, s := range [][]string{{}, {""}, {"db", "--volumes"}} {
		if err := d.Up(context.Background(), wtDir, s, time.Minute); err == nil {
			t.Errorf("Up(%q) did not fail", s)
		}
	}
	if err := d.Up(context.Background(), "", nil, time.Minute); err == nil {
		t.Error("Up without a folder did not fail")
	}
	if err := NewWith(f, missing).Up(context.Background(), wtDir, nil, time.Minute); err == nil || !strings.Contains(err.Error(), "docker command") {
		t.Errorf("without docker: %v", err)
	}
	if l := f.Lines(); len(l) != 0 {
		t.Fatalf("calls: %v", l)
	}
}

func TestUpOldCompose(t *testing.T) {
	for _, stderr := range []string{"unknown flag: --wait\n", "unknown flag: --wait-timeout\n",
		"unknown shorthand flag: 'p' in -p\n", "docker: 'compose' is not a docker command.\n"} {
		f := &core.FakeRunner{}
		f.On("docker compose", core.Response{Exit: 16, Stderr: stderr})
		err := NewWith(f, found).Up(context.Background(), wtDir, nil, time.Minute)
		if err == nil || !strings.Contains(err.Error(), "update the Docker Compose plugin") {
			t.Errorf("%q: %v", stderr, err)
		}
		if l := f.Lines(); len(l) != 1 {
			t.Errorf("calls: %v", l)
		}
	}
}

// upRows: the db is unhealthy, the cache is fine, the queue the db depends on crashed, a finished one-off job
// and a service stopped earlier are there too.
const upRows = "aaaa\t/shop-wgo1-1-9-db-1\tdb\tshop-wgo1-1-9\tpostgres:16\trunning\tunhealthy\t0\t0\t2026-12-05T08:00:00Z\n" +
	"bbbb\t/shop-wgo1-1-9-cache-1\tcache\tshop-wgo1-1-9\tredis:7\trunning\t\t0\t0\t2026-12-05T08:00:00Z\n" +
	"cccc\t/shop-wgo1-1-9-queue-1\tqueue\tshop-wgo1-1-9\tnats:2\texited\t\t0\t1\t2026-12-05T08:00:00Z\n" +
	"dddd\t/shop-wgo1-1-9-init-1\tinit\tshop-wgo1-1-9\tbusybox\texited\t\t0\t0\t2026-12-05T08:00:00Z\n" +
	"eeee\t/shop-wgo1-1-9-web-1\tweb\tshop-wgo1-1-9\tnginx\texited\t\t0\t137\t2026-12-05T07:00:00Z\n"

func unhealthyFake() *core.FakeRunner {
	f := &core.FakeRunner{}
	f.On("docker compose", core.Response{Exit: 1, Stderr: " Container shop-wgo1-1-9-init-1  Exited\n" +
		" Container shop-wgo1-1-9-queue-1  Started\ncontainer shop-wgo1-1-9-db-1 is unhealthy\n"})
	f.On("docker ps -aq --filter label=com.docker.compose.project=shop-wgo1-1-9", core.Response{Stdout: "aaaa\nbbbb\ncccc\ndddd\neeee\n"})
	f.On("docker inspect", core.Response{Stdout: upRows})
	f.On("docker logs --timestamps --tail 20 aaaa", core.Response{Stderr: "2026-12-05T08:00:01Z FATAL: no space left\n"})
	return f
}

func TestUpUnhealthy(t *testing.T) {
	f := unhealthyFake()
	err := NewWith(f, found).Up(context.Background(), wtDir, []string{"db", "cache"}, 2*time.Minute)
	if err == nil {
		t.Fatal("no error")
	}
	want := "services not ready (limit 2m0s): db (unhealthy), queue (exited 1); docker compose said: container shop-wgo1-1-9-db-1 is unhealthy\n" +
		"db, the end of its log:\nFATAL: no space left\n" +
		"queue: its log is empty"
	if err.Error() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", err, want)
	}
	wantCalls := []string{
		upLine + " db cache",
		"docker ps -aq --filter label=com.docker.compose.project=shop-wgo1-1-9",
		"docker logs --timestamps --tail 20 aaaa",
		"docker logs --timestamps --tail 20 cccc",
	}
	got := slices.DeleteFunc(f.Lines(), func(l string) bool { return strings.HasPrefix(l, "docker inspect ") })
	if !slices.Equal(got, wantCalls) {
		t.Fatalf("calls %q, want %q", got, wantCalls)
	}

	// Of the whole file every service that is not ready counts, a stopped one too.
	err = NewWith(unhealthyFake(), found).Up(context.Background(), wtDir, nil, 2*time.Minute)
	if err == nil || !strings.Contains(err.Error(), ": db (unhealthy), queue (exited 1), init (exited 0), web (exited 137);") {
		t.Fatalf("all: %v", err)
	}
}

func TestUpOtherFailures(t *testing.T) {
	// Nothing was created: compose's own words are the error.
	f := &core.FakeRunner{}
	f.On("docker compose", core.Response{Exit: 14, Stderr: "no configuration file provided: not found\n"})
	err := NewWith(f, found).Up(context.Background(), wtDir, nil, time.Minute)
	if err == nil || err.Error() != "docker compose up failed: no configuration file provided: not found" {
		t.Fatalf("no compose file: %v", err)
	}
	// Out of time: the logs still say why. Cancelled: nothing more is asked.
	f = unhealthyFake()
	f.On("docker compose", core.Response{Exit: -1, Err: context.DeadlineExceeded})
	err = NewWith(f, found).Up(context.Background(), wtDir, []string{"db"}, time.Minute)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "no space left") {
		t.Fatalf("deadline: %v", err)
	}
	f = unhealthyFake()
	f.On("docker compose", core.Response{Exit: -1, Err: context.Canceled})
	err = NewWith(f, found).Up(context.Background(), wtDir, []string{"db"}, time.Minute)
	if !errors.Is(err, context.Canceled) || len(f.Lines()) != 1 {
		t.Fatalf("cancelled: %v after %v", err, f.Lines())
	}
}

func TestStopServicesRemovesNothing(t *testing.T) {
	f := fake()
	f.On("docker ps -q --filter label=com.docker.compose.project=shop-wgo1-1-9", core.Response{Stdout: "aaaa\nbbbb\n"})
	if err := NewWith(f, found).StopServices(wtDir, mainDir); err != nil {
		t.Fatal(err)
	}
	stops := 0
	for _, l := range f.Lines() {
		switch {
		case l == "docker stop aaaa bbbb":
			stops++
		case !strings.HasPrefix(l, "docker ps "):
			t.Errorf("unexpected call %q", l)
		}
	}
	if stops != 1 {
		t.Fatalf("calls: %v", f.Lines())
	}
	f.On("docker stop", core.Response{Exit: 1, Stderr: "boom"})
	if err := NewWith(f, found).StopServices(wtDir, mainDir); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("a failed stop: %v", err)
	}
}

func TestServicesBytes(t *testing.T) {
	f := fake()
	f.On("docker ps -q --filter label=com.docker.compose.project=shop-wgo1-1-9", core.Response{Stdout: "aaaa\nbbbb\n"})
	f.On("docker stats", core.Response{Stdout: "1GiB / 8GiB\n512MiB / 8GiB\n"})
	if b := NewWith(f, found).ServicesBytes(wtDir, mainDir); b != 3<<29 {
		t.Fatalf("ServicesBytes = %d", b)
	}
}
