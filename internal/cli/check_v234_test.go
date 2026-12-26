package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// upDocker is a Docker whose services start at once.
type upDocker struct {
	core.Docker // nil: any other call is a test failure
	up          []string
	stops       int
}

func (d *upDocker) Containers(string, string) ([]core.Container, error) {
	var out []core.Container
	for _, s := range d.up {
		out = append(out, core.Container{Service: s, State: "running"})
	}
	return out, nil
}

func (d *upDocker) Up(_ context.Context, _ string, services []string, _ time.Duration) error {
	d.up = append(d.up, services...)
	return nil
}

func (d *upDocker) StopServices(string, string) error { d.up = nil; d.stops++; return nil }

func TestCheckServicesFlag(t *testing.T) {
	noConfig(t)
	t.Setenv("WAVEGO_HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("WAVEGO_PKG_DIR", "")
	t.Setenv("WAVEGO_MAIN", "")
	t.Chdir(t.TempDir())
	made := 0
	d := &upDocker{}
	old := checkDocker
	checkDocker = func() core.Docker { made++; return d }
	defer func() { checkDocker = old }()

	if out, _, code := run(t, "check", "--", "true"); code != 0 || made != 0 {
		t.Fatalf("without the flag: exit %d, %q, Docker asked for %d times", code, out, made)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--services", "", "--", "true"}, "--services needs"},
		{[]string{"--services", "--", "true"}, "not the name of a compose service"},
		{[]string{"--hold", "5m", "--", "true"}, "--hold needs --services"},
		{[]string{"--fresh", "--", "true"}, "--fresh needs --services"},
		{[]string{"--services", "db", "--hold", "31m", "--", "true"}, "up to 30m"},
		{[]string{"--services", "db", "--hold", "0s", "--", "true"}, "above 0"},
	} {
		if out, _, code := run(t, append([]string{"check"}, c.args...)...); code != core.ExitUsage || !strings.Contains(out, c.want) {
			t.Errorf("%v: exit %d, %q", c.args, code, out)
		}
	}
	// The value of --services is given with and without a sign between them; the lease needs real memory, so the
	// services run already here.
	d.up = []string{"cache", "db"}
	for _, args := range [][]string{{"--services", "db,cache"}, {"--services=db"}} {
		out, errOut, code := run(t, append(append([]string{"check"}, args...), "--", "true")...)
		if code != 0 || errOut != "" || !strings.HasPrefix(out, "ok  true  (") || d.stops != 0 {
			t.Fatalf("%v: exit %d, %q %q, %d stops", args, code, out, errOut, d.stops)
		}
	}
	// Outside a session nothing is shared, and the person is told so.
	out, _, code := run(t, "check", "--services", "db", "--fresh", "--", "true")
	if code != 0 || !strings.Contains(out, "warning: --fresh changed nothing") || !strings.Contains(out, "\nok  true  (") {
		t.Fatalf("--fresh: exit %d, %q", code, out)
	}
	if m, _ := filepath.Glob("*"); len(m) != 0 {
		t.Fatalf("written into the working directory: %v", m)
	}
}

// A check with services that is told to end ends its command and exits by itself, so that it lets go of them.
func TestCheckServicesInterrupted(t *testing.T) {
	noConfig(t)
	t.Setenv("WAVEGO_HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("WAVEGO_PKG_DIR", "")
	t.Setenv("WAVEGO_MAIN", "")
	t.Chdir(t.TempDir())
	old := checkDocker
	checkDocker = func() core.Docker { return &upDocker{up: []string{"db"}} }
	defer func() { checkDocker = old }()
	mark := filepath.Join(t.TempDir(), "started")
	go func() {
		for range 1000 {
			if _, err := os.Stat(mark); err == nil {
				_ = syscall.Kill(os.Getpid(), syscall.SIGTERM) // caught by the check, which runs the command by now
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	out, _, code := run(t, "check", "--services", "db", "--", "sh", "-c", "touch "+mark+"; exec sleep 20")
	if code != core.ExitInterrupted || !strings.HasPrefix(out, "FAIL ") {
		t.Fatalf("exit %d, %q", code, out)
	}
}
