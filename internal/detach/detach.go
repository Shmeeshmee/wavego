// Package detach starts a wavego process that outlives its starter: the supervisor of a detached run, a
// background land, or a command the page, the chat or the ticket poll starts. It runs as a transient systemd
// user service of its own (`systemd-run --user`), so stopping the starter's unit (the ticket poll's service,
// a terminal's scope) does not stop it; without a user manager it starts in a session of its own, as before
// (v2.13 SPEC D1).
package detach

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/mem"
)

// Options is what Start starts and how.
type Options struct {
	Unit    string   // wavego-<run-id>
	Argv    []string // the binary and its arguments
	Dir     string
	LogPath string // supervisor.log
	// Env is os.Environ() of the starter; nil: this process's. XDG_RUNTIME_DIR and DBUS_SESSION_BUS_ADDRESS are
	// added when it lacks them and the user's bus exists (mem.SessionEnv), for systemd and for the new process.
	Env []string
	// LookPath finds systemd-run; nil: exec.LookPath.
	LookPath func(string) (string, error)
	// Run runs systemd-run and systemctl in Dir with Env; tests fake it. nil: the real commands, each bounded
	// by a time limit.
	Run func(name string, args ...string) error
	// Started is told the pid of a process started in a session of its own (the fallback); nil: nobody is.
	Started func(pid int)
}

// How Start started the process.
const (
	HowUnit   = "unit"
	HowSetsid = "setsid"
)

// Warning is what a fallback start records (SPEC D1); Start adds why in parentheses.
const Warning = "the supervisor runs in the starter's group; if the starter's unit stops, the run stops with it"

// callLimit bounds one systemd-run or systemctl call.
const callLimit = 30 * time.Second

// excluded are the variables of the starter's environment that belong to the starter's own unit and are not
// passed to the new one; a name ending in "_" is a prefix.
var excluded = []string{"NOTIFY_SOCKET", "INVOCATION_ID", "JOURNAL_STREAM", "SYSTEMD_EXEC_PID", "MANAGERPID",
	"LISTEN_PID", "LISTEN_FDS", "LISTEN_FDNAMES", "WATCHDOG_"}

// Start starts o.Argv detached and returns how: HowUnit, in the transient user service o.Unit, or HowSetsid,
// in a session of its own, with a warning that says why. A unit of that name still active is refused: it is
// a second supervisor of the same run.
func Start(o Options) (how, warning string, err error) {
	if len(o.Argv) == 0 {
		return "", "", errors.New("detach: nothing to start")
	}
	o = withDefaults(o)
	if why := Usable(o); why != "" {
		if err := startSetsid(o); err != nil {
			return "", "", err
		}
		return HowSetsid, Warning + " (" + why + ")", nil
	}
	if o.Run("systemctl", "--user", "is-active", "--quiet", o.Unit) == nil {
		return "", "", fmt.Errorf("unit %s is still active: a supervisor of it runs already (`systemctl --user status %s` shows it)", o.Unit, o.Unit)
	}
	if err := o.Run("systemd-run", UnitArgs(o)...); err != nil {
		return "", "", fmt.Errorf("start %s in unit %s: %w", o.Argv[0], o.Unit, err)
	}
	return HowUnit, "", nil
}

// Usable says why a transient user service cannot be started with o, or "" when it can: systemd-run is on
// PATH, the starter's environment names its runtime folder (XDG_RUNTIME_DIR) or the user's bus is where it
// belongs, and the user's manager answers.
func Usable(o Options) string {
	o = withDefaults(o)
	if _, err := o.LookPath("systemd-run"); err != nil {
		return "systemd-run is not installed"
	}
	if env(o.Env, "XDG_RUNTIME_DIR") == "" {
		return mem.NoUserSession()
	}
	// is-system-running also fails for a manager that runs but is degraded (a unit failed); a second
	// question that only needs the manager to answer tells the two apart.
	if o.Run("systemctl", "--user", "is-system-running") != nil && o.Run("systemctl", "--user", "show-environment") != nil {
		return "the user's systemd manager does not answer (systemctl --user is-system-running failed)"
	}
	return ""
}

// Active says whether the user service unit is active, asked with run (nil: the real systemctl).
func Active(unit string, run func(name string, args ...string) error) bool {
	if run == nil {
		run = runner("", mem.SessionEnv(os.Environ()))
	}
	return run("systemctl", "--user", "is-active", "--quiet", unit) == nil
}

// UnitArgs are the arguments of systemd-run that start o.Argv in the unit o.Unit.
func UnitArgs(o Options) []string {
	args := []string{"--user", "--unit=" + o.Unit, "--collect", "--quiet", "--same-dir",
		"-p", "StandardOutput=append:" + o.LogPath, "-p", "StandardError=append:" + o.LogPath,
		"-p", "KillMode=mixed"}
	for _, kv := range Environ(o.Env) {
		args = append(args, "--setenv="+kv)
	}
	return append(args, o.Argv...)
}

// Environ is env without the variables of the starter's own unit (excluded) and without malformed entries.
func Environ(env []string) []string {
	var out []string
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" || isExcluded(k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func isExcluded(k string) bool {
	for _, x := range excluded {
		if k == x || (strings.HasSuffix(x, "_") && strings.HasPrefix(k, x)) {
			return true
		}
	}
	return false
}

// env returns the value of name in env, the last entry counting.
func env(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], name+"="); ok {
			return v
		}
	}
	return ""
}

func withDefaults(o Options) Options {
	if o.LookPath == nil {
		o.LookPath = exec.LookPath
	}
	if o.Env == nil {
		o.Env = os.Environ()
	}
	o.Env = mem.SessionEnv(o.Env)
	if o.Run == nil {
		o.Run = runner(o.Dir, o.Env)
	}
	return o
}

// runner runs a command in dir with env, bounded by callLimit; its error carries the first line it printed.
func runner(dir string, env []string) func(name string, args ...string) error {
	return func(name string, args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), callLimit)
		defer cancel()
		c := exec.CommandContext(ctx, name, args...)
		c.Dir, c.Env = dir, env
		out, err := c.CombinedOutput()
		if err != nil {
			if line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); line != "" {
				return fmt.Errorf("%w: %s", err, line)
			}
			return err
		}
		return nil
	}
}

// startSetsid starts o.Argv in a session of its own, its output appended to o.LogPath, and reaps it in the
// background while this process lives.
func startSetsid(o Options) error {
	f, err := os.OpenFile(o.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	c := exec.Command(o.Argv[0], o.Argv[1:]...)
	c.Dir, c.Env = o.Dir, o.Env
	c.Stdout, c.Stderr = f, f
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return fmt.Errorf("start %s: %w", o.Argv[0], err)
	}
	if o.Started != nil {
		o.Started(c.Process.Pid)
	}
	go func() { _ = c.Wait() }()
	return nil
}
