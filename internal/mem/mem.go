// Package mem reads the machine's memory, the cgroups of sessions and the memory of their process trees.
package mem

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// MeminfoEnv names the variable that replaces /proc/meminfo, for tests.
const MeminfoEnv = "WAVEGO_TEST_MEMINFO"

// RuntimeDirEnv names the variable that replaces /run/user/<uid>, for tests: SessionEnv, and with it everything
// that looks for the user's systemd manager, then finds only the bus in that folder.
const RuntimeDirEnv = "WAVEGO_TEST_RUNTIME_DIR"

// NewProbe returns the probe of this machine: /proc/meminfo (or $WAVEGO_TEST_MEMINFO) and cgroup v2.
func NewProbe() core.MemProbe {
	p := &probe{meminfo: "/proc/meminfo", cgroupRoot: "/sys/fs/cgroup", uid: os.Getuid(), trial: trialScope, proc: "/proc"}
	if f := os.Getenv(MeminfoEnv); f != "" {
		p.meminfo = f
	}
	return p
}

type probe struct {
	meminfo    string
	cgroupRoot string
	uid        int
	trial      func() bool // starts a trivial user scope; true when it works
	proc       string      // the /proc folder; "" is /proc

	once sync.Once
	why  string // why scopes cannot be made; "" when they can
}

// Available returns MemAvailable in bytes.
func (p *probe) Available() (int64, error) { return p.field("MemAvailable") }

// Total returns MemTotal in bytes.
func (p *probe) Total() (int64, error) { return p.field("MemTotal") }

func (p *probe) field(name string) (int64, error) {
	f, err := os.Open(p.meminfo)
	if err != nil {
		return 0, fmt.Errorf("cannot read memory of this machine: %w; wavego needs Linux with /proc", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok || k != name {
			continue
		}
		fs := strings.Fields(v)
		if len(fs) == 0 {
			break
		}
		n, err := strconv.ParseInt(fs[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s: bad %s line %q; check the file", p.meminfo, name, sc.Text())
		}
		if len(fs) > 1 && strings.EqualFold(fs[1], "kB") {
			n *= 1024
		}
		return n, nil
	}
	if err := sc.Err(); err != nil {
		return 0, fmt.Errorf("reading %s: %w", p.meminfo, err)
	}
	return 0, fmt.Errorf("%s has no %s line; wavego needs Linux 3.14 or newer", p.meminfo, name)
}

// Cgroup returns memory.current and memory.peak of the cgroup v2 of scope. The scope is a unit name such as
// "wavego-x.scope", found under the user's systemd manager, or a path below the cgroup root. Without
// memory.peak (older kernels) the peak is the current value.
func (p *probe) Cgroup(scope string) (int64, int64, error) {
	dir, err := p.scopeDir(scope)
	if err != nil {
		return 0, 0, err
	}
	cur, err := readInt(filepath.Join(dir, "memory.current"))
	if err != nil {
		return 0, 0, err
	}
	peak, err := readInt(filepath.Join(dir, "memory.peak"))
	if err != nil || peak < cur {
		peak = cur
	}
	return cur, peak, nil
}

func (p *probe) scopeDir(scope string) (string, error) {
	if scope == "" {
		return "", fmt.Errorf("no scope given; the session runs without a cgroup of its own")
	}
	if strings.Contains(scope, "..") {
		return "", fmt.Errorf("bad scope %q", scope)
	}
	if strings.Contains(scope, "/") {
		d := filepath.Join(p.cgroupRoot, strings.TrimPrefix(scope, "/"))
		if isFile(filepath.Join(d, "memory.current")) {
			return d, nil
		}
		return "", fmt.Errorf("no cgroup %s; is the session still running?", d)
	}
	user := filepath.Join(p.cgroupRoot, "user.slice", fmt.Sprintf("user-%d.slice", p.uid), fmt.Sprintf("user@%d.service", p.uid))
	for _, pat := range []string{
		filepath.Join(user, "*", scope),
		filepath.Join(user, scope),
		filepath.Join(p.cgroupRoot, "*", scope),
		filepath.Join(p.cgroupRoot, "user.slice", "*", "*", "*", scope),
	} {
		m, _ := filepath.Glob(pat)
		for _, d := range m {
			if isFile(filepath.Join(d, "memory.current")) {
				return d, nil
			}
		}
	}
	return "", fmt.Errorf("no cgroup for scope %s under %s; is the session still running?", scope, p.cgroupRoot)
}

// ScopesAvailable tells whether sessions can run in user-level systemd scopes with a memory cap: cgroup v2,
// the memory controller delegated to the user's manager, systemd-run on PATH and a trial scope that starts.
// The answer is worked out once per probe, that is once per process: nothing remembers it across processes.
func (p *probe) ScopesAvailable() bool {
	p.once.Do(func() { p.why = p.scopesWhy() })
	return p.why == ""
}

// scopesWhy returns why scopes cannot be made, or "" when they can.
func (p *probe) scopesWhy() string {
	if !isFile(filepath.Join(p.cgroupRoot, "cgroup.controllers")) {
		return "the machine does not use cgroup v2"
	}
	user := filepath.Join(p.cgroupRoot, "user.slice", fmt.Sprintf("user-%d.slice", p.uid), fmt.Sprintf("user@%d.service", p.uid))
	b, err := os.ReadFile(filepath.Join(user, "cgroup.controllers"))
	if err != nil || !hasWord(string(b), "memory") {
		return "the memory controller is not delegated to the user's systemd manager (" + user + ")"
	}
	if p.trial == nil {
		return ""
	}
	if !p.trial() {
		return "a trial scope (systemd-run --user --scope true) did not start"
	}
	return ""
}

// CheckScopes works out, now and in this process, whether a session can run in a memory-capped user scope,
// and if not, why. It runs the trial scope with SessionEnv's environment.
func CheckScopes() (ok bool, why string) {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return false, "systemd-run is not installed"
	}
	p := &probe{cgroupRoot: "/sys/fs/cgroup", uid: os.Getuid(), trial: trialScope}
	if !p.ScopesAvailable() {
		return false, p.why
	}
	return true, ""
}

// trialScope runs `systemd-run --user --scope true` to see that user scopes start, with the user-session
// environment SessionEnv supplies.
func trialScope() bool {
	path, err := exec.LookPath("systemd-run")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--user", "--scope", "--quiet", "-p", "MemoryMax=1G", "true")
	cmd.Env = SessionEnv(os.Environ())
	return cmd.Run() == nil
}

// RuntimeDir is the user's runtime folder, /run/user/<uid> (or $WAVEGO_TEST_RUNTIME_DIR).
func RuntimeDir() string {
	if d := os.Getenv(RuntimeDirEnv); d != "" {
		return d
	}
	return fmt.Sprintf("/run/user/%d", os.Getuid())
}

// NoUserSession says why SessionEnv gives an environment without XDG_RUNTIME_DIR.
func NoUserSession() string {
	return "no user session: XDG_RUNTIME_DIR is not set and " + filepath.Join(RuntimeDir(), "bus") + " does not exist"
}

// SessionEnv returns env with XDG_RUNTIME_DIR=/run/user/<uid> and
// DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/<uid>/bus added, each only when env lacks it (or has it
// empty), and only when that bus socket exists. A process started by a desktop application or a service
// often has neither, and then systemd-run --user cannot reach the user's manager.
func SessionEnv(env []string) []string {
	return sessionEnv(env, RuntimeDir())
}

func sessionEnv(env []string, runtimeDir string) []string {
	bus := filepath.Join(runtimeDir, "bus")
	if st, err := os.Stat(bus); err != nil || st.IsDir() {
		return env
	}
	has := func(name string) bool {
		for i := len(env) - 1; i >= 0; i-- {
			if v, ok := strings.CutPrefix(env[i], name+"="); ok {
				return v != ""
			}
		}
		return false
	}
	out := append([]string(nil), env...)
	if !has("XDG_RUNTIME_DIR") {
		out = append(out, "XDG_RUNTIME_DIR="+runtimeDir)
	}
	if !has("DBUS_SESSION_BUS_ADDRESS") {
		out = append(out, "DBUS_SESSION_BUS_ADDRESS=unix:path="+bus)
	}
	return out
}

func hasWord(s, w string) bool {
	for _, f := range strings.Fields(s) {
		if f == w {
			return true
		}
	}
	return false
}

func readInt(path string) (int64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("cannot read %s: %w", path, err)
	}
	s := strings.TrimSpace(string(b))
	if s == "max" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: bad number %q", path, s)
	}
	return n, nil
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// Tree returns the resident memory (VmRSS) of pid and every descendant, from /proc. A process that is gone
// counts zero, without an error: the session ended between two samples.
func (p *probe) Tree(pid int) (int64, error) {
	root, pids, err := p.tree(pid)
	var sum int64
	for _, n := range pids {
		sum += rssOf(root, n)
	}
	return sum, err
}

// tree returns the /proc folder and pid with every descendant; none when pid is gone.
func (p *probe) tree(pid int) (string, []int, error) {
	root := p.proc
	if root == "" {
		root = "/proc"
	}
	if pid <= 0 {
		return root, nil, nil
	}
	if _, err := os.Stat(filepath.Join(root, strconv.Itoa(pid))); err != nil {
		return root, nil, nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return root, nil, fmt.Errorf("cannot read %s: %w; wavego needs Linux with /proc", root, err)
	}
	children := map[int][]int{}
	for _, e := range ents {
		n, err := strconv.Atoi(e.Name())
		if err != nil || n <= 0 {
			continue
		}
		if pp, ok := parentOf(root, n); ok {
			children[pp] = append(children[pp], n)
		}
	}
	var out []int
	seen := map[int]bool{}
	for todo := []int{pid}; len(todo) > 0; {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
		todo = append(todo, children[n]...)
	}
	return root, out, nil
}

// clockTicks is USER_HZ, the unit of the times in /proc/<pid>/stat: 100 on every Linux wavego runs on.
const clockTicks = 100

// CPU returns the CPU time a session has used so far (v2.5 SPEC §2): usage_usec of the cpu.stat of its
// scope when it has one, else the summed user and system time of pid and every descendant, the time of
// children they waited for included. A tree that is gone counts zero.
func CPU(scope string, pid int) (time.Duration, error) {
	p := &probe{cgroupRoot: "/sys/fs/cgroup", uid: os.Getuid(), proc: "/proc"}
	return p.CPU(scope, pid)
}

// CPU is the package's CPU for this probe's folders.
func (p *probe) CPU(scope string, pid int) (time.Duration, error) {
	if scope != "" {
		if d, err := p.CgroupCPU(scope); err == nil {
			return d, nil
		}
	}
	return p.TreeCPU(pid)
}

// CgroupCPU returns usage_usec of the cpu.stat of scope's cgroup.
func (p *probe) CgroupCPU(scope string) (time.Duration, error) {
	dir, err := p.scopeDir(scope)
	if err != nil {
		return 0, err
	}
	path := filepath.Join(dir, "cpu.stat")
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("cannot read %s: %w", path, err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) == 2 && f[0] == "usage_usec" {
			n, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil {
				return 0, fmt.Errorf("%s: bad usage_usec %q", path, f[1])
			}
			return time.Duration(n) * time.Microsecond, nil
		}
	}
	return 0, fmt.Errorf("%s has no usage_usec line", path)
}

// TreeCPU returns the summed utime, stime, cutime and cstime of pid and every descendant, from /proc.
func (p *probe) TreeCPU(pid int) (time.Duration, error) {
	root, pids, err := p.tree(pid)
	var ticks int64
	for _, n := range pids {
		ticks += ticksOf(root, n)
	}
	return time.Duration(ticks) * time.Second / clockTicks, err
}

// ticksOf returns fields 14 to 17 of /proc/<n>/stat summed, in clock ticks; 0 when it cannot be read.
func ticksOf(root string, n int) int64 {
	b, err := os.ReadFile(filepath.Join(root, strconv.Itoa(n), "stat"))
	if err != nil {
		return 0
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:]) // f[0] is field 3, the state
	if len(f) < 15 {
		return 0
	}
	var sum int64
	for _, x := range f[11:15] {
		v, err := strconv.ParseInt(x, 10, 64)
		if err != nil {
			return 0
		}
		sum += v
	}
	return sum
}

// parentOf returns the parent pid of n: field 4 of /proc/<n>/stat.
func parentOf(root string, n int) (int, bool) {
	b, err := os.ReadFile(filepath.Join(root, strconv.Itoa(n), "stat"))
	if err != nil {
		return 0, false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 2 {
		return 0, false
	}
	pp, err := strconv.Atoi(f[1])
	return pp, err == nil
}

// rssOf returns VmRSS of /proc/<n>/status in bytes, or 0 (gone, a zombie or a kernel thread).
func rssOf(root string, n int) int64 {
	b, err := os.ReadFile(filepath.Join(root, strconv.Itoa(n), "status"))
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		v, ok := strings.CutPrefix(l, "VmRSS:")
		if !ok {
			continue
		}
		fs := strings.Fields(v)
		if len(fs) == 0 {
			return 0
		}
		k, err := strconv.ParseInt(fs[0], 10, 64)
		if err != nil {
			return 0
		}
		if len(fs) > 1 && strings.EqualFold(fs[1], "kB") {
			k *= 1024
		}
		return k
	}
	return 0
}
