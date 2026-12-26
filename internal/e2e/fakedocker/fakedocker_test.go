package fakedocker

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
)

// TestMain lets the test binary act as docker when the tests below run it as one.
func TestMain(m *testing.M) {
	if os.Getenv("FAKEDOCKER_BE") == "1" {
		os.Exit(Main(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Exit(m.Run())
}

// world is a worktree with a compose file, and wavego's own Docker reading this one.
func world(t *testing.T) (dir, wt string, d core.Docker) {
	t.Helper()
	root := t.TempDir()
	dir, wt = filepath.Join(root, "docker"), filepath.Join(root, "example-app-1.1")
	for _, p := range []string{dir, wt, filepath.Join(root, "bin")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wt, "compose.yaml"), []byte("services:\n  db:\n    image: db\n  cache:\n    image: cache\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(root, "bin", "docker")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKEDOCKER_BE", "1")
	t.Setenv(DirEnv, dir)
	return dir, wt, dockerx.New()
}

func read(t *testing.T, dir string) State {
	t.Helper()
	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Unknown) > 0 {
		t.Fatalf("calls it does not know: %q", s.Unknown)
	}
	return s
}

func behave(t *testing.T, dir string, services map[string]Service) {
	t.Helper()
	if err := Update(dir, func(s *State) error { s.Services = services; return nil }); err != nil {
		t.Fatal(err)
	}
}

// wavego's own reading of Docker gets everything it asks for: a slow service is waited for, a stopped container
// keeps its id when it starts again, and a removed one is gone.
func TestAnswersWavego(t *testing.T) {
	dir, wt, d := world(t)
	behave(t, dir, map[string]Service{"db": {ReadyMS: 300, MemMB: 64, Log: []string{"one", "two"}}})
	if !d.Available() {
		t.Fatal("not available")
	}
	if got, err := d.ComposeServices(wt); err != nil || !reflect.DeepEqual(got, []string{"cache", "db"}) {
		t.Fatalf("services %v %v", got, err)
	}
	begun := time.Now()
	if err := d.Up(context.Background(), wt, []string{"db"}, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(begun); took < 300*time.Millisecond {
		t.Errorf("up after %s, before the service was healthy", took)
	}
	cs, err := d.Containers(wt, "")
	if err != nil || len(cs) != 1 || cs[0].Service != "db" || cs[0].State != "running" || cs[0].Health != "healthy" || cs[0].MemBytes != 64<<20 {
		t.Fatalf("containers %+v %v", cs, err)
	}
	if b := d.ServicesBytes(wt, ""); b != 64<<20 {
		t.Errorf("%d bytes, want 64 MiB", b)
	}
	if log, err := d.Logs(cs[0].ID, 1); err != nil || string(log) != "two\n" {
		t.Errorf("log %q %v", log, err)
	}
	if err := d.StopServices(wt, ""); err != nil {
		t.Fatal(err)
	}
	if up := (&State{Containers: read(t, dir).Containers}).Up(); len(up) != 0 {
		t.Fatalf("up after the stop: %v", up)
	}
	if err := d.Up(context.Background(), wt, nil, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	s := read(t, dir)
	if len(s.Containers) != 2 || s.Containers[0].ID != cs[0].ID || s.Containers[0].Starts != 2 || s.MostUp() != 1 {
		t.Fatalf("after the second start: %+v", s)
	}
	if n, _, _, err := d.Remove(wt, ""); err != nil || n != 2 || len(read(t, dir).Containers) != 0 {
		t.Fatalf("removed %d, %v", n, err)
	}
}

// A service that is unhealthy, and one that takes longer than the limit, fail `compose up` with their log.
func TestNotReady(t *testing.T) {
	dir, wt, d := world(t)
	behave(t, dir, map[string]Service{"db": {Unhealthy: true, Log: []string{"no space left"}}, "cache": {ReadyMS: 60000}})
	err := d.Up(context.Background(), wt, []string{"db"}, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "db (unhealthy)") || !strings.Contains(err.Error(), "no space left") {
		t.Errorf("unhealthy: %v", err)
	}
	err = d.Up(context.Background(), wt, []string{"cache"}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "cache (starting)") {
		t.Errorf("slow: %v", err)
	}
	read(t, dir)
}

// exec runs its command only in a healthy container, keeps the data over a stop, and fails when the container was
// stopped under it.
func TestExec(t *testing.T) {
	dir, wt, d := world(t)
	run := func(args ...string) (int, string) {
		var out bytes.Buffer
		return Main(append([]string{"exec", "example-app-1-1-db-1"}, args...), &out, &out), out.String()
	}
	if code, _ := run("true"); code == 0 {
		t.Error("exec without a container passed")
	}
	up := func() {
		t.Helper()
		if err := d.Up(context.Background(), wt, []string{"db"}, 10*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	up()
	if code, out := run("sh", "-c", "echo kept > $"+DataEnv+"/row"); code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if code, _ := run("sh", "-c", "exit 3"); code != 3 {
		t.Errorf("exit %d, want the command's 3", code)
	}
	if code, out := run("docker", "stop", "example-app-1-1-db-1"); code != 137 {
		t.Errorf("exit %d for a container stopped under the command, want 137: %s", code, out)
	}
	if code, _ := run("true"); code == 0 {
		t.Error("exec in a stopped container passed")
	}
	up()
	if code, out := run("sh", "-c", "cat $"+DataEnv+"/row"); code != 0 || out != "kept\n" {
		t.Errorf("the data after a stop: exit %d, %q", code, out)
	}
	read(t, dir)
}

// A call it does not know fails and is recorded.
func TestUnknownCall(t *testing.T) {
	dir, _, _ := world(t)
	var out bytes.Buffer
	if code := Main([]string{"swarm", "init"}, &out, &out); code == 0 {
		t.Error("an unknown call passed")
	}
	if s, err := Read(dir); err != nil || !reflect.DeepEqual(s.Unknown, []string{"swarm init"}) {
		t.Errorf("recorded %+v %v", s, err)
	}
}
