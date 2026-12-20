package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// noConfig points the config file at a missing one, so a test never reads the real one, and runs checks
// without a memory cap, so they need no systemd scope.
func noConfig(t *testing.T) {
	t.Helper()
	t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	t.Setenv("WAVEGO_CHECK_MEM", "off")
}

func TestCheckCommandPasses(t *testing.T) {
	noConfig(t)
	pkg := t.TempDir()
	t.Setenv("WAVEGO_PKG_DIR", pkg)
	out, errOut, code := run(t, "check", "--name", "echo", "--", "sh", "-c", "echo hi")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, "ok  echo  (") {
		t.Fatalf("stdout %q", out)
	}
	if _, err := os.Stat(filepath.Join(pkg, "checks", "events.jsonl")); err != nil {
		t.Fatal(err)
	}
}

func TestCheckCommandFailsWithExitStatus(t *testing.T) {
	noConfig(t)
	t.Setenv("WAVEGO_PKG_DIR", "")
	t.Setenv("TMPDIR", t.TempDir())
	out, errOut, code := run(t, "check", "--tail", "1", "--", "sh", "-c", "echo a; echo b; exit 5")
	if code != 5 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "FAIL sh -c echo a; echo b; exit 5 (exit 5, ") ||
		lines[1] != "b" || !strings.HasPrefix(lines[2], "log: ") {
		t.Fatalf("stdout %q", out)
	}
}

// checkIn runs wavego check with WAVEGO_HOME at home, the package folder at pkg and no memory cap, and returns
// the check.finished data it recorded.
func checkIn(t *testing.T, home, pkg string, args ...string) (string, core.CheckFinishedData) {
	t.Helper()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_PKG_DIR", pkg)
	t.Setenv("WAVEGO_CHECK_MEM", "off") // no systemd scope
	var o, e bytes.Buffer
	if code := Main("test", append([]string{"check"}, args...), &o, &e); code != 0 || e.String() != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, o.String(), e.String())
	}
	b, err := os.ReadFile(filepath.Join(pkg, "checks", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	var ev core.Event
	var d core.CheckFinishedData
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &ev); err != nil || ev.Decode(&d) != nil {
		t.Fatalf("event %q: %v", lines[len(lines)-1], err)
	}
	return o.String(), d
}

// holdSlots takes the first n slot files of home with an flock, as other wavego checks would, and returns them;
// closing one lets its slot go.
func holdSlots(t *testing.T, home string, n int) []*os.File {
	t.Helper()
	dir := filepath.Join(home, "checks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var held []*os.File
	for i := 1; i <= n; i++ {
		f, err := os.OpenFile(filepath.Join(dir, "slot-"+strconv.Itoa(i)+".lock"), os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		held = append(held, f)
	}
	return held
}

// TestCheckReadsTheConfigAtEachCall: the niceness and cores come from the [check] table as it is at the call.
func TestCheckReadsTheConfigAtEachCall(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc on this system")
	}
	t.Setenv("GOMAXPROCS", "")
	t.Setenv("GOFLAGS", "")
	cfg := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("WAVEGO_CONFIG", cfg)
	home := t.TempDir()
	// The niceness is field 19 of /proc/self/stat; "cat" has no space in its name.
	script := `echo "$GOMAXPROCS|$GOFLAGS|$(cut -d' ' -f19 /proc/self/stat)"`
	for _, c := range []struct{ toml, want string }{
		{"[check]\nnice = 19\nprocs = 3\n", "3|-p=3|19\n"},
		{"[check]\nnice = 18\nprocs = 5\n", "5|-p=5|"},
	} {
		if err := os.WriteFile(cfg, []byte(c.toml), 0o644); err != nil {
			t.Fatal(err)
		}
		_, d := checkIn(t, home, t.TempDir(), "--", "sh", "-c", script)
		log, err := os.ReadFile(d.Log)
		if err != nil || !strings.HasPrefix(string(log), c.want) {
			t.Fatalf("%q: log %q, want %q", c.toml, log, c.want)
		}
	}
}

// TestCheckWaitsForASlotAndNoSlotDoesNot: with every slot held elsewhere, --no-slot runs at once, while a
// check without it waits (it is let go after a moment) and records the wait.
func TestCheckWaitsForASlotAndNoSlotDoesNot(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("[check]\nmax = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAVEGO_CONFIG", cfg)
	home := t.TempDir()
	held := holdSlots(t, home, 1)

	start := time.Now()
	out, d := checkIn(t, home, t.TempDir(), "--no-slot", "--name", "tiny", "--", "true")
	if !strings.HasPrefix(out, "ok  tiny  (") || strings.Count(out, "\n") != 1 || d.WaitMS != 0 || time.Since(start) > 5*time.Second {
		t.Fatalf("%q %+v", out, d)
	}

	// Let the slot go after 300ms: the check waits for it.
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = held[0].Close()
	}()
	_, d = checkIn(t, home, t.TempDir(), "--", "true")
	if !d.OK || d.WaitMS < 300 {
		t.Fatalf("%+v", d)
	}
}
