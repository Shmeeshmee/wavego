package session

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/Shmeeshmee/wavego/internal/mem"
)

// sysProcAttr puts the session in its own process group and sends it SIGTERM if wavego dies.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
}

// ScopesAvailable reports whether user-level systemd scopes can be made now (see ScopeCheck).
func ScopesAvailable() bool {
	ok, _ := ScopeCheck()
	return ok
}

// ScopeCheck works out, in this process, whether a session can run in a memory-capped user scope, and if
// not, why: systemd-run is installed, the user's manager can be reached with the environment mem.SessionEnv
// supplies (so a wavego started without a user session still finds it), cgroup v2 delegates the memory
// controller, and a trial scope starts.
func ScopeCheck() (bool, string) {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return false, "systemd-run is not installed"
	}
	rt := lastEnv(mem.SessionEnv(os.Environ()), "XDG_RUNTIME_DIR")
	if rt == "" {
		return false, fmt.Sprintf("no user session: XDG_RUNTIME_DIR is not set and /run/user/%d/bus does not exist", os.Getuid())
	}
	if _, err := os.Stat(filepath.Join(rt, "systemd", "private")); err != nil {
		return false, "the user's systemd manager does not run (no " + filepath.Join(rt, "systemd", "private") + ")"
	}
	return mem.CheckScopes()
}

// lastEnv returns the value of name in env, the last entry counting.
func lastEnv(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], name+"="); ok {
			return v
		}
	}
	return ""
}

// checkOOM reads the oom_kill count of the session's cgroup (cgroup v2), remembering the cgroup's path.
func (s *session) checkOOM() {
	if p := cgroupOf(s.pid); p != "" {
		s.cgroupPath = p
	}
	if s.cgroupPath == "" {
		return
	}
	if n, ok := oomKills(filepath.Join("/sys/fs/cgroup", s.cgroupPath, "memory.events")); ok && n > s.oomKills {
		s.oomKills = n
	}
}

// cgroupOf returns the cgroup v2 path of a process, or "".
func cgroupOf(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(l, "0::"); ok {
			return rest
		}
	}
	return ""
}

// oomKills returns the oom_kill count of a memory.events file.
func oomKills(path string) (int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), " "); ok && k == "oom_kill" {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

var signalNames = map[syscall.Signal]string{
	syscall.SIGHUP: "SIGHUP", syscall.SIGINT: "SIGINT", syscall.SIGQUIT: "SIGQUIT", syscall.SIGILL: "SIGILL",
	syscall.SIGABRT: "SIGABRT", syscall.SIGBUS: "SIGBUS", syscall.SIGFPE: "SIGFPE", syscall.SIGKILL: "SIGKILL",
	syscall.SIGSEGV: "SIGSEGV", syscall.SIGPIPE: "SIGPIPE", syscall.SIGALRM: "SIGALRM", syscall.SIGTERM: "SIGTERM",
	syscall.SIGUSR1: "SIGUSR1", syscall.SIGUSR2: "SIGUSR2", syscall.SIGXCPU: "SIGXCPU", syscall.SIGXFSZ: "SIGXFSZ",
}

// SignalName returns a signal's name such as "SIGKILL".
func SignalName(sig syscall.Signal) string {
	if n, ok := signalNames[sig]; ok {
		return n
	}
	return "SIG" + strconv.Itoa(int(sig))
}
