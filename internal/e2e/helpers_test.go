package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// fullSet skips a test under -short. The fast set (`make check`, go test -short) runs only the smoke tests
// and TestNoPersonalStrings of this package; every other test is in the full set (`make check-full`).
// TestSmokeShortSet checks that each other test starts with it.
func fullSet(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("end-to-end scenario: in the full set only (make check-full), skipped with -short")
	}
}

// runDirs returns the run folders in the harness's store.
func runDirs(h *Harness) []string {
	files, _ := filepath.Glob(filepath.Join(h.Home, "projects", "*", "runs", "*", "events.jsonl"))
	var dirs []string
	for _, f := range files {
		dirs = append(dirs, filepath.Dir(f))
	}
	return dirs
}

// onlyRun returns the folder of the one run in the store; the test fails when there is not exactly one.
func onlyRun(t *testing.T, h *Harness) string {
	t.Helper()
	dirs := runDirs(h)
	if len(dirs) != 1 {
		t.Fatalf("%d runs in the store, want 1", len(dirs))
	}
	return dirs[0]
}

// readEvents reads a run folder's events.jsonl; a missing file or a torn last line gives what is there.
func readEvents(t *testing.T, dir string) []core.Event {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []core.Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var e core.Event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Type != "" {
			out = append(out, e)
		}
	}
	return out
}

// state folds the one run's events.
func state(t *testing.T, h *Harness) (core.RunState, []core.Event) {
	t.Helper()
	evs := readEvents(t, onlyRun(t, h))
	return core.Fold(evs), evs
}

// pkgState returns the latest state of a package in any batch.
func pkgState(st core.RunState, id string) *core.PkgState {
	for i := range st.Batches {
		for j := range st.Batches[i].Packages {
			if p := &st.Batches[i].Packages[j]; string(p.ID) == id {
				return p
			}
		}
	}
	return nil
}

// count returns how many events of a type (and package, when pkg is not "") there are.
func count(evs []core.Event, typ, pkg string) int {
	n := 0
	for _, e := range evs {
		if e.Type == typ && (pkg == "" || string(e.Pkg) == pkg) {
			n++
		}
	}
	return n
}

// dump is the run's events and supervisor log, for a failure message.
func dump(t *testing.T, h *Harness) string {
	t.Helper()
	var b strings.Builder
	for _, dir := range runDirs(h) {
		ev, _ := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		log, _ := os.ReadFile(filepath.Join(dir, "supervisor.log"))
		b.WriteString(string(ev))
		b.WriteString(string(log))
	}
	return b.String()
}

// mustRun runs wavego and fails the test unless it exits with want.
func mustRun(t *testing.T, h *Harness, want int, args ...string) string {
	t.Helper()
	out, code := h.Run(args...)
	if code != want {
		t.Fatalf("wavego %s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s\nevents:\n%s",
			strings.Join(args, " "), code, want, out, h.Stderr, dump(t, h))
	}
	return out
}

var startedID = regexp.MustCompile(`run (\S+) started in the background`)

// detached starts a run in the background with args and returns its id.
func detached(t *testing.T, h *Harness, args ...string) string {
	t.Helper()
	out := mustRun(t, h, 0, append(args, "--detach")...)
	m := startedID.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no run id in %q", out)
	}
	return m[1]
}

// waitFor polls the one run's events until ok holds; the test fails after runWait.
func waitFor(t *testing.T, h *Harness, what string, ok func([]core.Event) bool) []core.Event {
	t.Helper()
	deadline := time.Now().Add(runWait)
	for {
		if dirs := runDirs(h); len(dirs) == 1 {
			if evs := readEvents(t, dirs[0]); ok(evs) {
				return evs
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s\n%s", what, dump(t, h))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// has returns a predicate: there is an event of typ for pkg ("" any).
func has(typ, pkg string) func([]core.Event) bool {
	return func(evs []core.Event) bool { return count(evs, typ, pkg) > 0 }
}

// finishedRuns returns a predicate: the run has n run.finished events.
func finishedRuns(n int) func([]core.Event) bool {
	return func(evs []core.Event) bool { return count(evs, core.EvRunFinished, "") >= n }
}

// callsOf returns the fakeclaude calls of one script name, oldest first.
func callsOf(h *Harness, script string) []Call {
	var out []Call
	for _, c := range h.Calls() {
		if c.Script == script {
			out = append(out, c)
		}
	}
	return out
}

// donePkg is the script of a package that writes, commits and reports done.
func donePkg(pkg string, extra ...Step) []Step {
	steps := []Step{
		{"write": "fake/" + pkg + ".txt", "text": "change for " + pkg + "\n"},
		{"commit": Prefix + "(" + pkg + "): change"},
	}
	steps = append(steps, extra...)
	return append(steps, Step{"report": "PACKAGE: " + pkg + "\nSTATUS: done\n"})
}

// assertFinished checks the run finished with every package done and every batch integrated, and the main
// checkout clean.
func assertFinished(t *testing.T, h *Harness) {
	t.Helper()
	assertRunFinished(t, h)
	if st := h.Git("status", "--porcelain"); st != "" {
		t.Errorf("main checkout not clean:\n%s", st)
	}
}

// assertRunFinished checks the run finished with every package done and every batch integrated.
func assertRunFinished(t *testing.T, h *Harness) {
	t.Helper()
	st, _ := state(t, h)
	if st.Status != core.RunFinished {
		t.Fatalf("run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, h))
	}
	for _, b := range Batches {
		for _, p := range b {
			if ps := pkgState(st, p); ps == nil || ps.Status != core.PkgDone {
				t.Errorf("%s: %+v, want done", p, ps)
			}
		}
	}
	if n := h.Git("rev-list", "--count", "--merges", Base+".."+Feature); n != "3" {
		t.Errorf("%s merges on %s, want 3", n, Feature)
	}
}

// leave starts sh in the harness's environment, which detaches script in the background and exits, as wavego
// detaches a supervisor; it returns the pid of the detached process.
func leave(t *testing.T, h *Harness, script string) int {
	t.Helper()
	cmd := exec.Command("sh", "-c", script+" >/dev/null 2>&1 & echo $!")
	cmd.Env = h.Env
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("no pid in %q", out)
	}
	return pid
}

// TestE2EHarnessReapsLeftProcesses: a process the harness's commands detached and the test left running is a
// failure that names it; the harness stops it before the test's folder is removed, and one that ends by itself
// within the grace time is no failure (SPEC R8).
func TestE2EHarnessReapsLeftProcesses(t *testing.T) {
	fullSet(t)
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the harness finds its processes in /proc")
	}
	h := New(t)
	pid := leave(t, h, "exec sleep 300")
	deadline := time.Now().Add(5 * time.Second)
	for len(h.processes()) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	var failures []string
	fail := func(format string, args ...any) { failures = append(failures, fmt.Sprintf(format, args...)) }
	start := time.Now()
	h.reap(200*time.Millisecond, 2*time.Second, fail)
	if len(failures) != 1 || !strings.Contains(failures[0], fmt.Sprintf("pid %d (sleep 300)", pid)) {
		t.Errorf("reap reported %q, want one failure naming pid %d (sleep 300)", failures, pid)
	}
	if left := h.processes(); len(left) != 0 {
		t.Errorf("processes left after reap: %v", left)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("reap took %s for a process that ends on SIGTERM", d)
	}

	failures = nil
	leave(t, h, "exec sleep 0.3")
	h.reap(5*time.Second, 2*time.Second, fail)
	if len(failures) != 0 {
		t.Errorf("reap reported %q for a process that ended by itself within the grace time", failures)
	}

	failures = nil
	leave(t, h, "trap '' TERM; while :; do sleep 0.1; done")
	h.reap(100*time.Millisecond, 300*time.Millisecond, fail)
	if len(failures) != 1 || len(h.processes()) != 0 {
		t.Errorf("a process that ignores SIGTERM: reported %q, left %v; want one failure and it killed", failures, h.processes())
	}
}
