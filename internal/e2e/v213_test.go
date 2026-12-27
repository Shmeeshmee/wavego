package e2e

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/detach"
)

// fakeUnitSystemdRun stands in for `systemd-run --user` (v2.13 SPEC D1): it records its argv (NUL separated, one
// file per call) and starts the command after its options in a session of its own, with only the --setenv
// variables as its environment and its output appended to the StandardOutput file, as a transient user
// service would. A --scope call fails: the tests have no user scopes.
const fakeUnitSystemdRun = `#!/bin/sh
dir=$(dirname "$0")
printf '%s\0' "$@" > "$dir/calls/.run.$$"
mv "$dir/calls/.run.$$" "$dir/calls/run.$(date +%s%N).$$"
q() { printf "'%s' " "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }
log=/dev/null
cmd=
while [ $# -gt 0 ]; do
	case $1 in
	--scope) echo "systemd-run: no user scopes in this test" >&2; exit 1 ;;
	--user|--collect|--quiet|--same-dir|--unit=*) ;;
	-p) shift; case $1 in StandardOutput=append:*) log=${1#StandardOutput=append:} ;; esac ;;
	--setenv=*) cmd="$cmd$(q "${1#--setenv=}")" ;;
	-*) echo "systemd-run: unexpected option $1" >&2; exit 1 ;;
	*) break ;;
	esac
	shift
done
[ $# -gt 0 ] || { echo "systemd-run: no command" >&2; exit 1; }
for a in "$@"; do cmd="$cmd$(q "$a")"; done
setsid -f sh -c "exec env -i $cmd" </dev/null >>"$log" 2>&1
`

// fakeUserSystemctl stands in for `systemctl --user`: the manager answers, and no unit is active.
const fakeUserSystemctl = `#!/bin/sh
dir=$(dirname "$0")
printf '%s\0' "$@" > "$dir/calls/.ctl.$$"
mv "$dir/calls/.ctl.$$" "$dir/calls/ctl.$(date +%s%N).$$"
case " $* " in *" is-active "*) exit 3 ;; esac
exit 0
`

// withFakeSystemd puts the fake systemd on PATH and gives the commands h runs a user session (XDG_RUNTIME_DIR),
// so detached starts take the unit path. The starter's environment also gets variables of its own unit, which
// must not reach the new one. It returns the fakes' folder.
func withFakeSystemd(t *testing.T, h *Harness) string {
	t.Helper()
	dir := fakeSystemdOnPath(t, h)
	runtime := filepath.Join(h.Root, "runtime")
	if err := os.MkdirAll(runtime, 0o700); err != nil {
		t.Fatal(err)
	}
	h.Env = append(h.Env, "XDG_RUNTIME_DIR="+runtime, "INVOCATION_ID=e2e-starter-unit", "MANAGERPID=1")
	return dir
}

// fakeSystemdOnPath puts the fake systemd-run and systemctl first on PATH of every command h runs, and nothing
// that says where the user's manager is. It returns the fakes' folder.
func fakeSystemdOnPath(t *testing.T, h *Harness) string {
	t.Helper()
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("the fake systemd-run needs setsid")
	}
	dir := filepath.Join(h.Root, "fake-systemd")
	if err := os.MkdirAll(filepath.Join(dir, "calls"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.WriteExecutable(filepath.Join(dir, "systemd-run"), []byte(fakeUnitSystemdRun))
	h.WriteExecutable(filepath.Join(dir, "systemctl"), []byte(fakeUserSystemctl))
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + dir + string(os.PathListSeparator) + v
		}
	}
	return dir
}

// fakeCalls returns the recorded calls of one fake ("run" or "ctl"), oldest first.
func fakeCalls(t *testing.T, dir, kind string) [][]string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "calls", kind+".*"))
	sort.Strings(files)
	var out [][]string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"))
	}
	return out
}

// assertUnitCall checks one systemd-run argv: the run's unit, its log, KillMode=mixed, the harness's
// environment passed with --setenv without the starter's own unit variables, and the supervisor of id last.
func assertUnitCall(t *testing.T, h *Harness, argv []string, id string) {
	t.Helper()
	logPath := filepath.Join(onlyRun(t, h), "supervisor.log")
	for _, want := range []string{"--user", "--unit=wavego-" + id, "--collect", "--quiet", "--same-dir",
		"StandardOutput=append:" + logPath, "StandardError=append:" + logPath, "KillMode=mixed",
		"--setenv=WAVEGO_HOME=" + h.Home, "--setenv=" + harnessMark + "=" + h.Root} {
		if !slices.Contains(argv, want) {
			t.Errorf("systemd-run argv lacks %q: %q", want, argv)
		}
	}
	for _, a := range argv {
		if strings.HasPrefix(a, "--setenv=INVOCATION_ID=") || strings.HasPrefix(a, "--setenv=MANAGERPID=") {
			t.Errorf("systemd-run passes the starter's unit variable %q", a)
		}
	}
	if n := len(argv); n < 3 || filepath.Base(argv[n-3]) != "wavego" || argv[n-2] != "--_supervise" || argv[n-1] != id {
		t.Errorf("systemd-run argv does not end with wavego --_supervise %s: %q", id, argv)
	}
}

// startedPIDs returns the supervisor pid of every run.started event of the one run.
func startedPIDs(t *testing.T, h *Harness) []int {
	t.Helper()
	return pidsOf(readEvents(t, onlyRun(t, h)))
}

// pidsOf are the processes a run's events say ran it.
func pidsOf(evs []core.Event) []int {
	var pids []int
	for _, e := range evs {
		var d core.RunStartedData
		if e.Type == core.EvRunStarted && e.Decode(&d) == nil && d.PID > 0 {
			pids = append(pids, d.PID)
		}
	}
	return pids
}

// waitGonePID waits until pid has exited; the test fails after runWait.
func waitGonePID(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(runWait)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("process %d did not exit", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitSupervisorsGone waits for every supervisor of the one run to exit: one still writes history.jsonl
// after run.finished.
func waitSupervisorsGone(t *testing.T, h *Harness) {
	t.Helper()
	for _, pid := range startedPIDs(t, h) {
		waitGonePID(t, pid)
	}
}

// warnings returns the texts of the run's warning events.
func warnings(evs []core.Event) []string {
	var out []string
	for _, e := range evs {
		var d core.WarningData
		if e.Type == core.EvWarning && e.Decode(&d) == nil {
			out = append(out, d.Text)
		}
	}
	return out
}

// assertNoFallback checks no warning of the fallback is in the run.
func assertNoFallback(t *testing.T, evs []core.Event) {
	t.Helper()
	for _, w := range warnings(evs) {
		if strings.HasPrefix(w, detach.Warning) {
			t.Errorf("the run records the fallback warning although systemd-run was used: %q", w)
		}
	}
}

// TestE2EV213DetachThroughUnit: with systemd-run on PATH and a user manager, `run --detach` starts the
// supervisor through `systemd-run --user --unit=wavego-<id>`, says so, and the run finishes (SPEC D1).
func TestE2EV213DetachThroughUnit(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	fake := withFakeSystemd(t, h)
	out := mustRun(t, h, 0, "run", Plan, "--all", "--detach")
	m := startedID.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no run id in %q", out)
	}
	id := m[1]
	if !strings.Contains(out, "(unit wavego-"+id+")") {
		t.Errorf("the start message does not name the unit: %q", out)
	}
	if strings.Contains(h.Stderr, detach.Warning) {
		t.Errorf("run --detach warned although systemd-run was used: %q", h.Stderr)
	}
	calls := fakeCalls(t, fake, "run")
	if len(calls) != 1 {
		t.Fatalf("%d systemd-run calls, want 1: %q", len(calls), calls)
	}
	assertUnitCall(t, h, calls[0], id)
	asked := false
	for _, c := range fakeCalls(t, fake, "ctl") {
		if slices.Contains(c, "is-active") && slices.Contains(c, "wavego-"+id) {
			asked = true
		}
	}
	if !asked {
		t.Error("systemctl was not asked whether the run's unit is active before the start")
	}

	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	assertFinished(t, h)
	assertNoFallback(t, evs)
	waitSupervisorsGone(t, h)
}

// TestE2EV213StarterKilled: the starter of `run --detach` exits with its whole process group killed while
// the run's sessions work; the supervisor, started through systemd-run, is outside that group and the run
// finishes (SPEC D1).
func TestE2EV213StarterKilled(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	fake := withFakeSystemd(t, h)
	for _, p := range Batches[0] {
		h.Script(p, donePkg(p, Step{"sleep_ms": 1500}))
	}
	// The starter: a shell in a process group of its own that runs `wavego run --detach` and then waits.
	cmd := exec.Command("sh", "-c", `"$0" run "$1" --all --detach && exec sleep 300`, h.Wavego, Plan)
	cmd.Dir, cmd.Env = h.Repo, h.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	killed := false
	kill := func() {
		if !killed {
			killed = true
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}
	t.Cleanup(kill)
	ids := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if m := startedID.FindStringSubmatch(sc.Text()); m != nil {
				ids <- m[1]
			}
		}
		close(ids)
	}()
	var id string
	select {
	case got, ok := <-ids:
		if !ok {
			kill()
			t.Fatalf("the starter ended without starting a run\n%s", dump(t, h))
		}
		id = got
	case <-time.After(runWait):
		kill()
		t.Fatal("the starter did not start a run")
	}
	waitFor(t, h, "a session to start", has(core.EvSessionStarted, ""))
	pids := startedPIDs(t, h)
	if len(pids) != 1 {
		kill()
		t.Fatalf("supervisor pids %v, want one", pids)
	}
	if g, err := syscall.Getpgid(pids[0]); err != nil || g == pgid {
		t.Errorf("the supervisor %d is in process group %d (%v), the starter's is %d", pids[0], g, err, pgid)
	}
	kill()
	if syscall.Kill(pgid, 0) == nil {
		t.Error("the starter still runs after its group was killed")
	}

	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	assertFinished(t, h)
	if n := count(evs, core.EvRunStopping, ""); n != 0 {
		t.Errorf("%d run.stopping events: killing the starter stopped the run", n)
	}
	if calls := fakeCalls(t, fake, "run"); len(calls) != 1 {
		t.Errorf("%d systemd-run calls, want 1", len(calls))
	} else {
		assertUnitCall(t, h, calls[0], id)
	}
	assertNoFallback(t, evs)
	waitSupervisorsGone(t, h)
}

// TestE2EV213FallbackWarning: without a usable systemd-run (the harness gives no user session, and no fake
// is on PATH) `run --detach` starts the supervisor in a session of its own, prints the warning and records
// it in the run, and the run finishes (SPEC D1).
func TestE2EV213FallbackWarning(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	out := mustRun(t, h, 0, "run", Plan, "--all", "--detach")
	if startedID.FindStringSubmatch(out) == nil || !strings.Contains(out, "(pid ") {
		t.Errorf("the start message does not name the supervisor's pid: %q", out)
	}
	if !strings.Contains(h.Stderr, "warning: "+detach.Warning) {
		t.Errorf("run --detach did not print the fallback warning: %q", h.Stderr)
	}
	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	assertFinished(t, h)
	found := 0
	for _, w := range warnings(evs) {
		if strings.HasPrefix(w, detach.Warning+" (") && strings.Contains(w, "XDG_RUNTIME_DIR") {
			found++
		}
	}
	if found != 1 {
		t.Errorf("%d fallback warnings in the run, want 1 that says why: %q", found, warnings(evs))
	}
	waitSupervisorsGone(t, h)
}

// TestE2EV213KilledWhileQueuedResumes: a detached run whose supervisor is killed while its packages wait in
// the memory queue (no pkg.worktree) resumes with `resume --detach`, through the unit again: the packages
// start fresh, with no disagreement between the events and git, and the run finishes (SPEC D1, D3).
func TestE2EV213KilledWhileQueuedResumes(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	fake := withFakeSystemd(t, h)
	h.SetMemAvailable(1536 << 20) // reserve 1G + estimate 1G does not fit
	id := detached(t, h, "run", Plan, "--all")
	waitFor(t, h, "a queued package", has(core.EvPkgQueued, ""))
	waitFor(t, h, "the queue to hold a package for memory", func([]core.Event) bool {
		out, _ := h.Run("queue")
		return strings.Contains(out, "memory: needs")
	})
	pids := startedPIDs(t, h)
	if len(pids) != 1 {
		t.Fatalf("supervisor pids %v, want one\n%s", pids, dump(t, h))
	}
	if err := syscall.Kill(pids[0], syscall.SIGKILL); err != nil {
		t.Fatalf("kill the supervisor %d: %v", pids[0], err)
	}
	waitGonePID(t, pids[0])
	evs := readEvents(t, onlyRun(t, h))
	if n := count(evs, core.EvPkgWorktree, ""); n != 0 || len(h.Calls()) != 0 || count(evs, core.EvRunFinished, "") != 0 {
		t.Fatalf("after the kill: %d pkg.worktree, %d sessions, %d run.finished; want none (killed while queued)\n%s",
			n, len(h.Calls()), count(evs, core.EvRunFinished, ""), dump(t, h))
	}

	h.SetMemAvailable(48 << 30)
	out := mustRun(t, h, 0, "resume", id, "--detach")
	if !strings.Contains(out, "(unit wavego-"+id+")") {
		t.Errorf("resume --detach does not name the unit: %q", out)
	}
	calls := fakeCalls(t, fake, "run")
	if len(calls) != 2 {
		t.Fatalf("%d systemd-run calls, want 2 (run and resume): %q", len(calls), calls)
	}
	assertUnitCall(t, h, calls[1], id)

	evs = waitFor(t, h, "the resumed run to end", finishedRuns(1))
	assertFinished(t, h)
	for _, b := range Batches {
		for _, p := range b {
			if c := callsOf(h, p); len(c) != 1 || c[0].Resume != "" {
				t.Errorf("%s calls %+v: want one fresh session", p, c)
			}
		}
	}
	for _, w := range warnings(evs) {
		if strings.Contains(w, "disagree") {
			t.Errorf("the resume reports a disagreement: %q", w)
		}
	}
	assertNoFallback(t, evs)
	waitSupervisorsGone(t, h)
}
