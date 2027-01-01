package detach

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/mem"
)

// TestMain keeps the tests away from the user manager of the machine they run on: the folder that stands for
// /run/user/<uid> has no bus.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "wavego-detach-")
	if err != nil {
		panic(err)
	}
	os.Setenv(mem.RuntimeDirEnv, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// fake records every command Start runs; fail says which fail (by "name arg1 arg2").
type fake struct {
	calls [][]string
	fail  map[string]bool
}

func (f *fake) run(name string, args ...string) error {
	f.calls = append(f.calls, append([]string{name}, args...))
	key := name
	if len(args) > 1 {
		key += " " + args[0] + " " + args[1]
	}
	if f.fail[key] {
		return errors.New("exit status 1")
	}
	return nil
}

func found(string) (string, error)   { return "/usr/bin/systemd-run", nil }
func missing(string) (string, error) { return "", errors.New("not found") }

var starterEnv = []string{
	"PATH=/usr/bin:/bin", "HOME=/home/u", "XDG_RUNTIME_DIR=/run/user/1000", "WAVEGO_HOME=/tmp/w",
	"NOTIFY_SOCKET=/run/n", "INVOCATION_ID=abc", "JOURNAL_STREAM=8:9", "SYSTEMD_EXEC_PID=12", "MANAGERPID=3",
	"LISTEN_PID=4", "LISTEN_FDS=1", "LISTEN_FDNAMES=x", "WATCHDOG_USEC=100", "WATCHDOG_PID=5", "NOEQUALS",
	"A=b=c",
}

func opts(f *fake) Options {
	return Options{
		Unit: "wavego-wgo-20261215-100000", Argv: []string{"/opt/wavego", "--_supervise", "wgo-20261215-100000"},
		Dir: "/repo", LogPath: "/runs/r/supervisor.log", Env: starterEnv, LookPath: found, Run: f.run,
	}
}

func TestStartInUnit(t *testing.T) {
	f := &fake{fail: map[string]bool{"systemctl --user is-active": true}} // no such unit
	how, warning, err := Start(opts(f))
	if err != nil || how != HowUnit || warning != "" {
		t.Fatalf("Start = %q %q %v", how, warning, err)
	}
	want := []string{"systemd-run", "--user", "--unit=wavego-wgo-20261215-100000", "--collect", "--quiet", "--same-dir",
		"-p", "StandardOutput=append:/runs/r/supervisor.log", "-p", "StandardError=append:/runs/r/supervisor.log",
		"-p", "KillMode=mixed",
		"--setenv=PATH=/usr/bin:/bin", "--setenv=HOME=/home/u", "--setenv=XDG_RUNTIME_DIR=/run/user/1000",
		"--setenv=WAVEGO_HOME=/tmp/w", "--setenv=A=b=c",
		"/opt/wavego", "--_supervise", "wgo-20261215-100000"}
	last := f.calls[len(f.calls)-1]
	if !reflect.DeepEqual(last, want) {
		t.Fatalf("systemd-run argv\n got %q\nwant %q", last, want)
	}
	if got := f.calls[0]; !reflect.DeepEqual(got, []string{"systemctl", "--user", "is-system-running"}) {
		t.Fatalf("first call %q", got)
	}
	if got := f.calls[len(f.calls)-2]; !reflect.DeepEqual(got, []string{"systemctl", "--user", "is-active", "--quiet", "wavego-wgo-20261215-100000"}) {
		t.Fatalf("active check %q", got)
	}
}

func TestEnvironExcludesTheStartersUnit(t *testing.T) {
	got := Environ(starterEnv)
	want := []string{"PATH=/usr/bin:/bin", "HOME=/home/u", "XDG_RUNTIME_DIR=/run/user/1000", "WAVEGO_HOME=/tmp/w", "A=b=c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Environ = %q", got)
	}
}

func TestSecondStartOfTheSameUnitRefused(t *testing.T) {
	f := &fake{} // every call succeeds: the unit is active
	how, _, err := Start(opts(f))
	if err == nil || how != "" || !strings.Contains(err.Error(), "wavego-wgo-20261215-100000 is still active") {
		t.Fatalf("Start = %q %v", how, err)
	}
	for _, c := range f.calls {
		if c[0] == "systemd-run" {
			t.Fatalf("systemd-run ran: %q", c)
		}
	}
}

func TestDegradedManagerStillUsesAUnit(t *testing.T) {
	f := &fake{fail: map[string]bool{"systemctl --user is-system-running": true, "systemctl --user is-active": true}}
	if how, _, err := Start(opts(f)); err != nil || how != HowUnit {
		t.Fatalf("Start = %q %v", how, err)
	}
}

func TestSystemdRunFailureIsAnError(t *testing.T) {
	f := &fake{fail: map[string]bool{"systemctl --user is-active": true, "systemd-run --user --unit=wavego-wgo-20261215-100000": true}}
	if how, _, err := Start(opts(f)); err == nil || how != "" {
		t.Fatalf("Start = %q %v", how, err)
	}
}

// fallback starts a real process (sh) in a session of its own and checks its output reached the log.
func fallback(t *testing.T, o Options, why string) {
	t.Helper()
	dir := t.TempDir()
	o.LogPath = filepath.Join(dir, "supervisor.log")
	o.Dir = dir
	o.Argv = []string{"/bin/sh", "-c", "echo started in $PWD; echo $WAVEGO_HOME"}
	var pid int
	o.Started = func(p int) { pid = p }
	how, warning, err := Start(o)
	if err != nil || how != HowSetsid {
		t.Fatalf("Start = %q %v", how, err)
	}
	if want := Warning + " (" + why + ")"; warning != want {
		t.Fatalf("warning %q, want %q", warning, want)
	}
	if pid <= 0 {
		t.Fatalf("pid %d", pid)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(o.LogPath)
		if strings.Contains(string(b), "started in "+dir) && strings.Contains(string(b), "/tmp/w") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("log %q", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestFallbackWithoutSystemdRun(t *testing.T) {
	f := &fake{}
	o := opts(f)
	o.LookPath = missing
	fallback(t, o, "systemd-run is not installed")
	if len(f.calls) != 0 {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestFallbackWhenTheUserManagerIsDown(t *testing.T) {
	f := &fake{fail: map[string]bool{"systemctl --user is-system-running": true, "systemctl --user show-environment": true}}
	fallback(t, opts(f), "the user's systemd manager does not answer (systemctl --user is-system-running failed)")
	for _, c := range f.calls {
		if c[0] == "systemd-run" {
			t.Fatalf("systemd-run ran: %q", c)
		}
	}
}

func TestFallbackWithoutRuntimeDir(t *testing.T) {
	f := &fake{}
	o := opts(f)
	o.Env = []string{"PATH=/usr/bin:/bin", "WAVEGO_HOME=/tmp/w"}
	fallback(t, o, "no user session: XDG_RUNTIME_DIR is not set and "+filepath.Join(os.Getenv(mem.RuntimeDirEnv), "bus")+" does not exist")
	if len(f.calls) != 0 {
		t.Fatalf("calls %q", f.calls)
	}
}

// userBus makes a runtime folder with a bus for the test and puts first on PATH a systemd-run and a systemctl
// that append their name, first two arguments and user-session variables to the returned file; no unit is active
// unless its name begins with "active". The test's own environment has no user session.
func userBus(t *testing.T) (runtime, calls string) {
	t.Helper()
	runtime, bin := t.TempDir(), t.TempDir()
	calls = filepath.Join(bin, "calls")
	const script = `#!/bin/sh
echo "${0##*/} $1 $2 $XDG_RUNTIME_DIR $DBUS_SESSION_BUS_ADDRESS" >> "${0%/*}/calls"
[ -n "$XDG_RUNTIME_DIR" ] && [ -n "$DBUS_SESSION_BUS_ADDRESS" ] || exit 1
case "$2 $4" in "is-active active"*) ;; is-active*) exit 3 ;; esac
`
	for _, name := range []string{"systemd-run", "systemctl"} {
		tmp := filepath.Join(bin, "."+name)
		if err := os.WriteFile(tmp, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(runtime, "bus"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv(mem.RuntimeDirEnv, runtime)
	return runtime, calls
}

// TestMissingVariablesFound: with the user's bus there, Start, Usable and Active reach the manager from an
// environment that names no user session, their own or the caller's Env, and the new service gets both variables
// (v2.37 SPEC S2).
func TestMissingVariablesFound(t *testing.T) {
	runtime, calls := userBus(t)
	session := runtime + " unix:path=" + runtime + "/bus"
	short := []string{"PATH=" + os.Getenv("PATH"), "WAVEGO_HOME=/tmp/w"}
	for _, env := range [][]string{nil, short} {
		if why := Usable(Options{Env: env}); why != "" {
			t.Errorf("Usable with Env %q: %q", env, why)
		}
	}
	if !Active("active-unit", nil) || Active("ended-unit", nil) {
		t.Error("Active does not tell an active unit from an ended one")
	}
	how, warning, err := Start(Options{Unit: "wavego-r", Argv: []string{"/opt/wavego"}, Dir: t.TempDir(), LogPath: "/runs/r/supervisor.log", Env: short})
	if err != nil || how != HowUnit || warning != "" {
		t.Errorf("Start = %q %q %v", how, warning, err)
	}
	b, _ := os.ReadFile(calls)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, l := range lines {
		if !strings.HasSuffix(l, " "+session) {
			t.Errorf("a call without the user session: %q", l)
		}
	}
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "systemd-run --user --unit=wavego-r ") {
		t.Errorf("last call %q", last)
	}

	f := &fake{fail: map[string]bool{"systemctl --user is-active": true}}
	o := opts(f)
	o.Env = short
	if _, _, err := Start(o); err != nil {
		t.Fatal(err)
	}
	argv := strings.Join(f.calls[len(f.calls)-1], " ")
	if want := "--setenv=XDG_RUNTIME_DIR=" + runtime + " --setenv=DBUS_SESSION_BUS_ADDRESS=unix:path=" + runtime + "/bus /opt/wavego"; !strings.Contains(argv, want) {
		t.Errorf("systemd-run argv %q lacks %q", argv, want)
	}
	if len(short) != 2 {
		t.Errorf("the caller's Env changed: %q", short)
	}
}

// TestSetVariablesKept: a variable the starter has is not replaced, although the user's bus is there.
func TestSetVariablesKept(t *testing.T) {
	userBus(t)
	f := &fake{fail: map[string]bool{"systemctl --user is-active": true}}
	o := opts(f)
	o.Env = []string{"XDG_RUNTIME_DIR=/elsewhere", "DBUS_SESSION_BUS_ADDRESS=unix:path=/elsewhere/bus"}
	if how, _, err := Start(o); err != nil || how != HowUnit {
		t.Fatalf("Start = %q %v", how, err)
	}
	var got []string
	for _, a := range f.calls[len(f.calls)-1] {
		if v, ok := strings.CutPrefix(a, "--setenv="); ok {
			got = append(got, v)
		}
	}
	if !reflect.DeepEqual(got, o.Env) {
		t.Fatalf("the service gets %q, want %q", got, o.Env)
	}
}

func TestActive(t *testing.T) {
	f := &fake{}
	if !Active("wavego-land-1", f.run) {
		t.Fatal("active unit not active")
	}
	f = &fake{fail: map[string]bool{"systemctl --user is-active": true}}
	if Active("wavego-land-1", f.run) {
		t.Fatal("ended unit active")
	}
	if want := []string{"systemctl", "--user", "is-active", "--quiet", "wavego-land-1"}; !reflect.DeepEqual(f.calls[0], want) {
		t.Fatalf("call %q", f.calls[0])
	}
}

func TestNothingToStart(t *testing.T) {
	if _, _, err := Start(Options{}); err == nil {
		t.Fatal("no error")
	}
}
