// Package e2e runs the real wavego binary against cmd/fakeclaude in a temporary repository, and against
// cmd/fakegh as GitHub when a test asks for a forge (docs/DESIGN.md, "Tests"). The harness is here, in forge.go
// and in page.go (`wavego serve` and a fake docker); the end-to-end tests are in this package's test files.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/mem"
)

// Prefix, Plan, Feature and Base describe the plan of the temporary repository.
const (
	Prefix  = "e2e"           // the plan's commit prefix and wt/ branch prefix
	Plan    = "docs/e2e"      // the plan folder, relative to the repository
	Feature = "feat/e2e"      // the feature branch, checked out in the main checkout
	Base    = "main"          // the branch the feature branch was cut from
	runWait = 2 * time.Minute // longest a Run may take before it is killed
)

// Batches is the plan of the temporary repository: two batches.
var Batches = [][]string{{"1.1", "1.2"}, {"2.1"}}

// Step is one step of a fakeclaude script, such as {"commit": "e2e(1.1): add a"}.
type Step map[string]any

// Call is one call of fakeclaude, as recorded in $FAKECLAUDE_DIR/calls.jsonl.
type Call struct {
	Time      string            `json:"time"`
	Argv      []string          `json:"argv"`
	Cwd       string            `json:"cwd"`
	Env       map[string]string `json:"env"`
	Script    string            `json:"script"`
	Kind      string            `json:"kind"`
	Model     string            `json:"model"`
	Effort    string            `json:"effort"`
	SessionID string            `json:"session_id"`
	Resume    string            `json:"resume"`
	Name      string            `json:"name"`
	Prompt    string            `json:"prompt"`
	StrictMCP bool              `json:"strict_mcp"` // --strict-mcp-config was given
}

// Harness is one temporary repository, home and fakeclaude folder.
type Harness struct {
	T          testing.TB
	Root       string   // temporary folder holding everything below
	Repo       string   // the main checkout, on Feature
	Home       string   // WAVEGO_HOME
	UserHome   string   // HOME of every command the harness runs
	FakeDir    string   // FAKECLAUDE_DIR: scripts and calls.jsonl
	MemInfo    string   // WAVEGO_TEST_MEMINFO: a file in the format of /proc/meminfo
	RuntimeDir string   // WAVEGO_TEST_RUNTIME_DIR: an empty folder in place of /run/user/<uid>
	Wavego     string   // the built wavego binary
	Fakeclaude string   // the built fakeclaude binary
	Fakegh     string   // the built fakegh binary, named gh
	Env        []string // the environment of every command the harness runs
	Stderr     string   // stderr of the last Run or Fake
}

var (
	buildOnce sync.Once
	buildDir  string
	buildErr  error

	installMu sync.Mutex
	builds    = map[string]int{}  // go build runs per package in this test binary
	installed = map[string]bool{} // executables put in place by install, by final path
)

// moduleRoot is the folder holding go.mod, found from this file's path.
func moduleRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

func goCommand() string {
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	return filepath.Join(runtime.GOROOT(), "bin", "go")
}

// build compiles wavego, fakeclaude, fakegh, the issue fake and the stand-in Docker once per test binary, all at
// the same time, with a `claude` link to fakeclaude. fakegh is built as forge/gh, a folder that is on PATH only after
// Harness.Forge; the issue fake (internal/e2e/fakeissues) as tickets/gh, on PATH only in the ticket tests; the
// stand-in Docker (internal/e2e/fakedocker) as stacks/docker, on PATH only after Harness.Stacks.
func build() (string, error) {
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "wavego-e2e-bin-")
		if buildErr != nil {
			return
		}
		for _, d := range []string{"forge", "tickets", "stacks"} {
			if buildErr = os.MkdirAll(filepath.Join(buildDir, d), 0o755); buildErr != nil {
				return
			}
		}
		bins := []struct{ out, pkg string }{{"wavego", "./cmd/wavego"}, {"fakeclaude", "./cmd/fakeclaude"},
			{filepath.Join("forge", "gh"), "./cmd/fakegh"}, {filepath.Join("tickets", "gh"), "./internal/e2e/fakeissues/gh"},
			{filepath.Join("stacks", "docker"), "./internal/e2e/fakedocker/docker"}}
		errs := make([]error, len(bins))
		var wg sync.WaitGroup
		for i, b := range bins {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = buildBinary(b.pkg, filepath.Join(buildDir, b.out))
			}()
		}
		wg.Wait()
		if buildErr = errors.Join(errs...); buildErr != nil {
			return
		}
		buildErr = os.Symlink(filepath.Join(buildDir, "fakeclaude"), filepath.Join(buildDir, "claude"))
	})
	return buildDir, buildErr
}

// buildBinary builds pkg to a temporary name next to dst, then renames it to dst: the file go build wrote
// is closed before anything runs it, so no run of it can fail with "text file busy".
func buildBinary(pkg, dst string) error {
	installMu.Lock()
	builds[pkg]++
	installMu.Unlock()
	tmp := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".build")
	cmd := exec.Command(goCommand(), "build", "-o", tmp, pkg)
	cmd.Dir = moduleRoot()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s: %v\n%s", pkg, err, out)
	}
	return install(tmp, dst)
}

// install renames the closed file tmp to dst and records dst as safe to run.
func install(tmp, dst string) error {
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	installMu.Lock()
	installed[dst] = true
	installMu.Unlock()
	return nil
}

// Installed reports whether path was put in place by a rename after it was written and closed.
func Installed(path string) bool {
	installMu.Lock()
	defer installMu.Unlock()
	return installed[path]
}

// Builds returns how many times go build ran for each package in this test binary: at most once each.
func Builds() map[string]int {
	installMu.Lock()
	defer installMu.Unlock()
	out := make(map[string]int, len(builds))
	for k, v := range builds {
		out[k] = v
	}
	return out
}

// Main runs the tests of a package that uses the harness and removes the built binaries after them.
// It fails the test binary when a package was built more than once. Call it from TestMain.
func Main(m *testing.M) {
	code := m.Run()
	for pkg, n := range Builds() {
		if n > 1 {
			fmt.Fprintf(os.Stderr, "e2e: %s was built %d times in one test binary, want once\n", pkg, n)
			code = 1
		}
	}
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

// New builds the binaries (once), and makes a temporary repository with the plan on Feature, a
// temporary WAVEGO_HOME and HOME, a config with short timeouts, and a fake memory probe.
func New(t testing.TB) *Harness {
	t.Helper()
	bin, err := build()
	if err != nil {
		t.Fatalf("e2e: building the binaries failed; fix the build first: %v", err)
	}
	root := t.TempDir()
	h := &Harness{
		T: t, Root: root,
		Repo:       filepath.Join(root, "repo"),
		Home:       filepath.Join(root, "wavego-home"),
		UserHome:   filepath.Join(root, "home"),
		FakeDir:    filepath.Join(root, "fake"),
		MemInfo:    filepath.Join(root, "meminfo"),
		RuntimeDir: filepath.Join(root, "no-user-session"),
		Wavego:     filepath.Join(bin, "wavego"),
		Fakeclaude: filepath.Join(bin, "fakeclaude"),
		Fakegh:     filepath.Join(bin, "forge", "gh"),
	}
	for _, d := range []string{h.Repo, h.Home, h.FakeDir, h.RuntimeDir, filepath.Join(h.UserHome, ".config", "wavego")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.Env = h.environment(bin)
	// Registered after TempDir's cleanup, so it runs before it (cleanups run last first): every process of
	// the harness is gone before root is removed.
	t.Cleanup(func() { h.reap(reapGrace, reapStop, t.Errorf) })
	h.SetMemAvailable(48 << 30)
	h.write(h.ConfigPath(), configTOML)
	h.makeRepo()
	return h
}

// configTOML shortens the timeouts, turns off the memory cap, which needs systemd (SPEC §16 keys), and the
// desktop notification, which a test must never show.
const configTOML = `[run]
max = 3
timeout = "30s"
stall_timeout = "10s"

[memory]
reserve = "1G"
default_estimate = "1G"
max_sessions = 4
cap = false

[notify]
desktop = false
`

func (h *Harness) environment(bin string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(k, "WAVEGO_"), strings.HasPrefix(k, "FAKECLAUDE_"), strings.HasPrefix(k, "FAKEGH_"), strings.HasPrefix(k, "FAKEDOCKER_"), strings.HasPrefix(k, "GIT_"),
			strings.HasPrefix(k, "GH_"), strings.HasPrefix(k, "GITHUB_"),
			strings.HasPrefix(k, "CLAUDE"), strings.HasPrefix(k, "XDG_"), k == "WAVE_CLAUDE", k == "HOME", k == "PATH",
			k == "DISPLAY", k == "WAYLAND_DISPLAY": // no display: a run's report is never copied to the real clipboard
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"HOME="+h.UserHome,
		"XDG_CONFIG_HOME="+filepath.Join(h.UserHome, ".config"),
		"XDG_DATA_HOME="+filepath.Join(h.UserHome, ".local", "share"),
		"WAVEGO_HOME="+h.Home,
		"WAVEGO_CONFIG="+h.ConfigPath(), // wavego check reads its limits from the test config, never the real one
		"WAVE_CLAUDE="+h.Fakeclaude,
		"FAKECLAUDE_DIR="+h.FakeDir,
		"WAVEGO_TEST_MEMINFO="+h.MemInfo,
		mem.RuntimeDirEnv+"="+h.RuntimeDir, // no bus there: no command finds the real systemd manager
		harnessMark+"="+h.Root,             // inherited by every process wavego starts or detaches: reap finds them by it
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=e2e", "GIT_AUTHOR_EMAIL=e2e@example.com",
		"GIT_COMMITTER_NAME=e2e", "GIT_COMMITTER_EMAIL=e2e@example.com",
	)
}

// SetMemAvailable rewrites the fake /proc/meminfo with the given available memory (64 GiB total).
func (h *Harness) SetMemAvailable(bytes int64) {
	const total = 64 << 30
	h.write(h.MemInfo, fmt.Sprintf("MemTotal:       %d kB\nMemFree:        %d kB\nMemAvailable:   %d kB\n",
		total>>10, bytes>>10, bytes>>10))
}

// ShareHome makes h use the store and queue of other (its WAVEGO_HOME), as a second repository on the same
// machine does. h keeps its own repository, config, fakeclaude folder and memory file.
func (h *Harness) ShareHome(other *Harness) {
	h.Home = other.Home
	for i, kv := range h.Env {
		if strings.HasPrefix(kv, "WAVEGO_HOME=") {
			h.Env[i] = "WAVEGO_HOME=" + other.Home
		}
	}
}

// ConfigPath is the config file every command the harness runs reads.
func (h *Harness) ConfigPath() string {
	return filepath.Join(h.UserHome, ".config", "wavego", "config.toml")
}

// EditConfig replaces old with new in the config file; the test fails when old is not in it.
func (h *Harness) EditConfig(old, new string) {
	h.T.Helper()
	b, err := os.ReadFile(h.ConfigPath())
	if err != nil {
		h.T.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		h.T.Fatalf("e2e: the config has no %q:\n%s", old, b)
	}
	h.write(h.ConfigPath(), strings.Replace(string(b), old, new, 1))
}

// NoScopes makes systemd user scopes unavailable to every command the harness runs: a `systemd-run` that
// always fails comes first on PATH, so the scope probe's trial scope fails and no real systemd is touched.
func (h *Harness) NoScopes() {
	h.T.Helper()
	dir := filepath.Join(h.Root, "no-scopes")
	h.WriteExecutable(filepath.Join(dir, "systemd-run"), []byte("#!/bin/sh\necho 'systemd-run: no user scopes in this test' >&2\nexit 1\n"))
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + dir + string(os.PathListSeparator) + v
		}
	}
}

// WriteExecutable writes data to a temporary name next to path, closes it, and renames it to path with mode
// 0755. Every program a test writes and then runs goes through it: a file still open for writing when a
// parallel test forks cannot be run ("text file busy"); a renamed one can once that fork has exec'd, which
// exec waits for.
func (h *Harness) WriteExecutable(path string, data []byte) {
	h.T.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.T.Fatal(err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		h.T.Fatal(err)
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o755)
	}
	if err == nil {
		err = install(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		h.T.Fatal(err)
	}
}

func (h *Harness) write(path, text string) {
	h.T.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.T.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		h.T.Fatal(err)
	}
}

// planFiles is the plan folder of the temporary repository, with the given batches.
func planFiles(batches [][]string) map[string]string {
	var runTSV, sections strings.Builder
	fmt.Fprintf(&runTSV, "# prefix: %s\n# title: e2e test plan\n# base: %s\n# stack: no\n", Prefix, Base)
	for _, b := range batches {
		fmt.Fprintf(&runTSV, "# batch: %s\n", strings.Join(b, " "))
	}
	runTSV.WriteString("# package\ttickets\ttitle\thold\n")
	sections.WriteString("# e2e test plan: implementation plan\n\n## Rules for every package\n\nBuild only your package.\n\n")
	for _, b := range batches {
		for _, p := range b {
			fmt.Fprintf(&runTSV, "%s\t-\tPackage %s\t\n", p, p)
			fmt.Fprintf(&sections, "### %s Package %s\n\n- **Do:** write fake/%s.txt.\n- **Done when:** it is committed.\n\n", p, p, p)
		}
	}
	return map[string]string{
		"RUN.tsv":                runTSV.String(),
		"IMPLEMENTATION_PLAN.md": sections.String(),
		"README.md":              "# e2e test plan\n",
		"SPEC.md":                "# e2e test plan: specification\n\n## 1. Decisions\n\nNone.\n",
		"INTERFACES.md":          "# e2e test plan: interfaces\n",
		"PROGRESS.md":            "# e2e test plan: progress\n\n## Status\n\n## Record\n",
		"INTEGRATE.md":           "# Integration\n\nMerge the batch's wt/ branches with --no-ff and write the report.\n",
	}
}

func (h *Harness) makeRepo() {
	h.Git("init", "-q", "-b", Base)
	h.write(filepath.Join(h.Repo, "README.md"), "# e2e repository\n")
	h.write(filepath.Join(h.Repo, ".gitignore"), ".claude/runs/\n")
	for name, text := range planFiles(Batches) {
		h.write(filepath.Join(h.Repo, Plan, name), text)
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "setup: the e2e plan")
	h.Git("checkout", "-q", "-b", Feature)
}

// SetPlan rewrites the plan folder with other batches than Batches and commits it on Feature.
func (h *Harness) SetPlan(batches [][]string) {
	h.T.Helper()
	for name, text := range planFiles(batches) {
		h.write(filepath.Join(h.Repo, Plan, name), text)
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "e2e: another plan")
}

// within reports whether path is inside dir.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return dir != "" && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// exec runs bin. A program the tests made (under the build folder or the harness's root) must have been put
// in place by a rename, by build or WriteExecutable: a program is never run from the path it was written to.
func (h *Harness) exec(dir, bin string, extraEnv []string, args ...string) (string, int) {
	h.T.Helper()
	if (within(buildDir, bin) || within(h.Root, bin)) && !Installed(bin) {
		h.T.Fatalf("e2e: %s was not renamed into place after it was written; use WriteExecutable", bin)
		return "", -1
	}
	ctx, cancel := context.WithTimeout(context.Background(), runWait)
	defer cancel()
	var out, errb bytes.Buffer
	var err error
	// A child that a parallel test forked while bin was still open for writing holds that descriptor until
	// it execs, even after the rename; until then running bin fails with "text file busy". Try again briefly.
	for busyUntil := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = append(append([]string{}, h.Env...), extraEnv...)
		out.Reset()
		errb.Reset()
		cmd.Stdout, cmd.Stderr = &out, &errb
		err = cmd.Run()
		if !errors.Is(err, syscall.ETXTBSY) || time.Now().After(busyUntil) {
			break
		}
	}
	h.Stderr = errb.String()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return out.String(), 0
	case errors.As(err, &ee):
		return out.String(), ee.ExitCode()
	default:
		h.T.Fatalf("e2e: running %s failed: %v", filepath.Base(bin), err)
		return "", -1
	}
}

// Run runs wavego in the main checkout and returns its stdout and exit status (-1 when killed by a
// signal). Its stderr is in h.Stderr.
func (h *Harness) Run(args ...string) (stdout string, exit int) {
	h.T.Helper()
	return h.exec(h.Repo, h.Wavego, nil, args...)
}

// Fake runs fakeclaude directly in dir with extra environment entries ("K=V").
func (h *Harness) Fake(dir string, env []string, args ...string) (stdout string, exit int) {
	h.T.Helper()
	return h.exec(dir, h.Fakeclaude, env, args...)
}

// Script writes the fakeclaude script for name: a package id, or integrate-<n>. Add the suffix
// ".resume" to the name for the script a resumed session runs.
func (h *Harness) Script(name string, steps []Step) {
	h.T.Helper()
	b, err := json.MarshalIndent(map[string]any{"steps": steps}, "", "  ")
	if err != nil {
		h.T.Fatal(err)
	}
	h.write(filepath.Join(h.FakeDir, name+".json"), string(b))
}

// Calls returns every recorded fakeclaude call, oldest first.
func (h *Harness) Calls() []Call {
	h.T.Helper()
	b, err := os.ReadFile(filepath.Join(h.FakeDir, "calls.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		h.T.Fatal(err)
	}
	var calls []Call
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var c Call
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			h.T.Fatalf("e2e: calls.jsonl: %v", err)
		}
		calls = append(calls, c)
	}
	return calls
}

// Git runs git in the main checkout, fails the test when it fails, and returns its trimmed output.
func (h *Harness) Git(args ...string) string {
	h.T.Helper()
	return h.GitIn(h.Repo, args...)
}

// GitIn runs git in dir like Git.
func (h *Harness) GitIn(dir string, args ...string) string {
	h.T.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = h.Env
	out, err := cmd.CombinedOutput()
	if err != nil {
		h.T.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// Worktree adds the worktree of a package where wavego puts it (../repo-<prefix>-<pkg>, on branch
// wt/<prefix>/<pkg> from Feature) and returns its path.
func (h *Harness) Worktree(pkg string) string {
	h.T.Helper()
	dir := filepath.Join(h.Root, "repo-"+Prefix+"-"+pkg)
	h.Git("worktree", "add", "-q", "-b", "wt/"+Prefix+"/"+pkg, dir, Feature)
	return dir
}

// harnessMark is the environment entry that tags every process a harness starts, and every process those
// processes start or detach (a detached supervisor, its sessions, their checks): its value is the harness's
// root. reap finds them by it in /proc.
const harnessMark = "E2E_HARNESS_ROOT"

// reapGrace is how long reap lets a harness's processes end by themselves (a supervisor writing its last
// lines after run.finished) before it names them as left running; reapStop is how long it waits after
// SIGTERM before it kills them.
const (
	reapGrace = 5 * time.Second
	reapStop  = 10 * time.Second
)

// proc is a process of a harness: its pid and command line.
type proc struct {
	pid  int
	argv string
}

func (p proc) String() string { return fmt.Sprintf("pid %d (%s)", p.pid, p.argv) }

// processes returns the live processes tagged with h's mark, other than the test binary itself. Zombies
// (exited, not yet reaped) are not processes that run. Off Linux it returns none.
func (h *Harness) processes() []proc {
	if runtime.GOOS != "linux" || h.Root == "" {
		return nil
	}
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	mark := []byte(harnessMark + "=" + h.Root)
	var out []proc
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		if p, ok := h.tagged(pid, mark); ok {
			out = append(out, p)
		}
	}
	return out
}

// tagged reports whether pid is a live process whose environment holds mark.
func (h *Harness) tagged(pid int, mark []byte) (proc, bool) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	env, err := os.ReadFile(filepath.Join(dir, "environ"))
	if err != nil || !slices.ContainsFunc(bytes.Split(env, []byte{0}), func(kv []byte) bool { return bytes.Equal(kv, mark) }) {
		return proc{}, false
	}
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return proc{}, false
	}
	if i := bytes.LastIndexByte(stat, ')'); i < 0 || i+2 >= len(stat) || stat[i+2] == 'Z' || stat[i+2] == 'X' {
		return proc{}, false
	}
	argv, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
	return proc{pid: pid, argv: strings.TrimSpace(string(bytes.ReplaceAll(argv, []byte{0}, []byte{' '})))}, true
}

// waitGone polls until no process of h is left or the time is up, and returns those still there.
func (h *Harness) waitGone(d time.Duration) []proc {
	deadline := time.Now().Add(d)
	for {
		left := h.processes()
		if len(left) == 0 || time.Now().After(deadline) {
			return left
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// signal sends sig to each process of h, and to the process group each leads.
func (h *Harness) signal(sig syscall.Signal) {
	for _, p := range h.processes() {
		if pg, err := syscall.Getpgid(p.pid); err == nil && pg == p.pid {
			_ = syscall.Kill(-pg, sig)
		}
		_ = syscall.Kill(p.pid, sig)
	}
}

// reap is the harness's cleanup, registered after its TempDir, so that it runs before the folder is removed:
// a process still writing into wavego-home or a worktree would make that removal fail with "directory not
// empty". It lets the harness's processes end by themselves for grace; each one still running after it is a
// failure of the test, named through fail. Those get SIGTERM, then SIGKILL after stop, and reap returns only
// once none is left.
func (h *Harness) reap(grace, stop time.Duration, fail func(format string, args ...any)) {
	left := h.waitGone(grace)
	if len(left) == 0 {
		return
	}
	names := make([]string, len(left))
	for i, p := range left {
		names[i] = p.String()
	}
	fail("e2e: the test left %d process(es) running; stop each one before the test ends: %s",
		len(left), strings.Join(names, "; "))
	h.signal(syscall.SIGTERM)
	if len(h.waitGone(stop)) == 0 {
		return
	}
	for i := 0; i < 50; i++ { // processes a killed one started while it ended: kill them too
		h.signal(syscall.SIGKILL)
		if len(h.waitGone(time.Second)) == 0 {
			return
		}
	}
	fail("e2e: processes still running after SIGKILL: %v", h.processes())
}
