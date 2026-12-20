package check

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// fakeScopes replaces the scope runner for one test: check answers ok and why, argv records the unit and
// the limit and runs the command through env (which keeps the niceness and the environment), result
// answers res. It returns the record of the calls.
type scopeCalls struct {
	checks, results int
	units           []string
	limits          []int64
}

func fakeScopes(t *testing.T, ok bool, why, res string) *scopeCalls {
	t.Helper()
	c := &scopeCalls{}
	old := scopes
	t.Cleanup(func() { scopes = old })
	scopes = scopeRunner{
		check: func() (bool, string) { c.checks++; return ok, why },
		argv: func(unit string, limit int64, argv []string) []string {
			c.units, c.limits = append(c.units, unit), append(c.limits, limit)
			return append([]string{"env", "WAVEGO_TEST_SCOPE=" + unit, "WAVEGO_TEST_LIMIT=" + strconv.FormatInt(limit, 10)}, argv...)
		},
		result: func(unit string) string { c.results++; return res },
	}
	return c
}

// runCheck runs o in a fresh package folder and returns the exit, the output, the event and the log.
func runCheck(t *testing.T, o Options) (int, string, core.CheckFinishedData, string) {
	t.Helper()
	o.PkgDir = t.TempDir()
	var out bytes.Buffer
	exit := Run(context.Background(), o, &out)
	var d core.CheckFinishedData
	if err := events(t, o.PkgDir)[0].Decode(&d); err != nil {
		t.Fatal(err)
	}
	return exit, out.String(), d, readFile(t, d.Log)
}

// TestMemLimitOrder: the flag, then WAVEGO_CHECK_MEM, then check.memory, whose default is 4G; 0 and off
// give no cap; a bad variable warns and falls back, a bad flag is an error.
func TestMemLimitOrder(t *testing.T) {
	def := config.Default().Check.Memory
	if def != 4<<30 {
		t.Fatalf("default check.memory %d, want 4G", def)
	}
	for _, c := range []struct {
		flag    string
		flagSet bool
		env     string
		cfg     int64
		want    int64
	}{
		{"1G", true, "2G", 3 << 30, 1 << 30},
		{"", false, "2G", 3 << 30, 2 << 30},
		{"", false, "", 3 << 30, 3 << 30},
		{"", false, " ", def, 4 << 30},
		{"0", true, "2G", def, 0},
		{"off", true, "2G", def, 0},
		{"", false, "OFF", def, 0},
		{"", false, "0", def, 0},
		{"512M", true, "", 0, 512 << 20},
	} {
		got, warning, err := MemLimit(c.flag, c.flagSet, c.env, c.cfg)
		if err != nil || warning != "" || got != c.want {
			t.Errorf("%+v: %d %q %v, want %d", c, got, warning, err, c.want)
		}
	}
	got, warning, err := MemLimit("", false, "lots", 3<<30)
	if err != nil || got != 3<<30 || !strings.Contains(warning, "WAVEGO_CHECK_MEM=\"lots\"") || !strings.Contains(warning, "check.memory (3G)") {
		t.Errorf("bad variable: %d %q %v", got, warning, err)
	}
	if _, _, err := MemLimit("lots", true, "2G", 3<<30); err == nil || !strings.Contains(err.Error(), "--mem") {
		t.Errorf("bad flag: %v", err)
	}
}

// TestScopeArgv: the real wrapper is the systemd-run line of SPEC v2.7 §1 C1, not collected so its result
// can be read.
func TestScopeArgv(t *testing.T) {
	got := scopeArgv("wavego-check-1-2.scope", 64<<20, []string{"make", "test"})
	want := []string{"systemd-run", "--user", "--scope", "--quiet", "--unit=wavego-check-1-2.scope",
		"-p", "MemoryMax=67108864", "-p", "MemorySwapMax=0", "--", "make", "test"}
	if !slices.Equal(got, want) {
		t.Fatalf("argv %q", got)
	}
	if a, b := scopeUnit(), scopeUnit(); a == b || !strings.HasPrefix(a, "wavego-check-") || !strings.HasSuffix(a, ".scope") {
		t.Errorf("units %q %q", a, b)
	}
}

// TestCappedCheckIsWrapped: a check with a cap runs wrapped with that limit, keeps its niceness and core
// limit, passes with one line and records the cap; without a cap nothing is wrapped and no scope is asked
// for.
func TestCappedCheckIsWrapped(t *testing.T) {
	inDir(t)
	t.Setenv("GOMAXPROCS", "")
	t.Setenv("GOFLAGS", "")
	calls := fakeScopes(t, true, "", "")
	own := childNice(t, 0)
	exit, out, d, log := runCheck(t, Options{Argv: []string{"sh", "-c", `echo "$WAVEGO_TEST_LIMIT|$GOMAXPROCS"; cat /proc/self/stat`},
		Mem: 64 << 20, Nice: 7, Procs: 3})
	if exit != 0 || !strings.HasPrefix(out, "ok  ") {
		t.Fatalf("exit %d %q", exit, out)
	}
	first, stat, _ := strings.Cut(log, "\n")
	if first != "67108864|3" {
		t.Errorf("first log line %q", first)
	}
	if n, err := strconv.Atoi(statNice(stat)); err != nil || n != max(own, 7) {
		t.Errorf("niceness in the scope %d %v, want %d", n, err, max(own, 7))
	}
	if len(calls.units) != 1 || calls.limits[0] != 64<<20 || calls.results != 0 {
		t.Errorf("calls %+v", calls)
	}
	if d.MemCap != 64<<20 || d.OOM {
		t.Errorf("event %+v", d)
	}

	*calls = scopeCalls{}
	exit, _, d, log = runCheck(t, Options{Argv: []string{"sh", "-c", `echo "[$WAVEGO_TEST_SCOPE]"`}})
	if exit != 0 || log != "[]\n" || calls.checks != 0 || len(calls.units) != 0 || d.MemCap != 0 {
		t.Errorf("uncapped: exit %d log %q calls %+v event %+v", exit, log, calls, d)
	}
}

// TestCappedCheckFailsPlain: a capped check that fails for another reason fails as before, with its cap in
// the event and no OOM.
func TestCappedCheckFailsPlain(t *testing.T) {
	inDir(t)
	calls := fakeScopes(t, true, "", "exit-code")
	exit, out, d, _ := runCheck(t, Options{Name: "t", Argv: []string{"sh", "-c", "echo oops; exit 3"}, Mem: 1 << 30})
	if exit != 3 || !strings.HasPrefix(out, "FAIL t (exit 3, ") || !strings.Contains(out, "oops") || calls.results != 1 {
		t.Errorf("exit %d %q %+v", exit, out, calls)
	}
	if d.OOM || d.MemCap != 1<<30 || d.Exit != 3 {
		t.Errorf("event %+v", d)
	}
}

// TestCappedCommandNotFound: a command that does not exist fails with 127 and its line, without a scope.
func TestCappedCommandNotFound(t *testing.T) {
	inDir(t)
	calls := fakeScopes(t, true, "", "")
	exit, out, _, _ := runCheck(t, Options{Argv: []string{"wavego-no-such-command"}, Mem: 1 << 30})
	if exit != ExitNotFound || !strings.Contains(out, "command not found: wavego-no-such-command") || calls.checks != 0 {
		t.Errorf("exit %d %q %+v", exit, out, calls)
	}
}

// TestOOMFaked: when the scope's result is oom-kill the check fails with the C4 status line, the log keeps
// what the command wrote and the line, and the event has OOM and the cap.
func TestOOMFaked(t *testing.T) {
	inDir(t)
	fakeScopes(t, true, "", "oom-kill")
	exit, out, d, log := runCheck(t, Options{Name: "go test ./big", Argv: []string{"sh", "-c", "echo partial output; kill -9 $$"}, Mem: 64 << 20})
	if exit != 137 {
		t.Fatalf("exit %d %q", exit, out)
	}
	checkOOM(t, "go test ./big", "64M", out, d, log)
	if !strings.Contains(log, "partial output\n") {
		t.Errorf("log lost the output: %q", log)
	}
}

// checkOOM checks the C4 status line on stdout and in the log, and the event.
func checkOOM(t *testing.T, name, limit, out string, d core.CheckFinishedData, log string) {
	t.Helper()
	prefix := "FAIL " + name + ": killed by the memory cap of " + limit + " after "
	suffix := "s; the command used more memory than that. Run the failing test alone to find it, or raise the cap with --mem."
	first, _, _ := strings.Cut(out, "\n")
	if !strings.HasPrefix(first, prefix) || !strings.HasSuffix(first, suffix) {
		t.Errorf("status line %q", first)
	}
	if !strings.Contains(log, first+"\n") {
		t.Errorf("the log lacks the status line: %q", log)
	}
	if !strings.Contains(out, "log: "+d.Log) {
		t.Errorf("no log path: %q", out)
	}
	if !d.OOM || d.OK || d.MemCap == 0 {
		t.Errorf("event %+v", d)
	}
}

// TestNoScopeRunsUncapped: when no scope can be made the check runs uncapped with one warning in its log,
// and passes.
func TestNoScopeRunsUncapped(t *testing.T) {
	inDir(t)
	calls := fakeScopes(t, false, "no user manager", "")
	exit, out, d, log := runCheck(t, Options{Argv: []string{"sh", "-c", `echo "[$WAVEGO_TEST_SCOPE]"`}, Mem: 4 << 30})
	if exit != 0 || !strings.HasPrefix(out, "ok  ") {
		t.Fatalf("exit %d %q", exit, out)
	}
	if want := "wavego check: warning: no memory cap (no user manager); the check runs uncapped\n[]\n"; log != want {
		t.Errorf("log %q, want %q", log, want)
	}
	if d.MemCap != 0 || d.OOM || len(calls.units) != 0 {
		t.Errorf("event %+v calls %+v", d, calls)
	}
}

// userScopes skips the test unless a systemd user manager makes scopes here.
func userScopes(t *testing.T) {
	t.Helper()
	if err := exec.Command("systemd-run", "--user", "--scope", "--quiet", "true").Run(); err != nil {
		t.Skip("no systemd user manager here (systemd-run --user --scope --quiet true fails): " + err.Error())
	}
}

// TestRealOOM: under a real 64M cap a shell that grows without end is killed alone, and the check says so.
func TestRealOOM(t *testing.T) {
	userScopes(t)
	inDir(t)
	exit, out, d, log := runCheck(t, Options{Name: "grow", Argv: []string{"sh", "-c", `echo started; x=a; while :; do x="$x$x"; done`}, Mem: 64 << 20})
	if exit == 0 {
		t.Fatalf("passed: %q", out)
	}
	checkOOM(t, "grow", "64M", out, d, log)
	if !strings.HasPrefix(log, "started\n") || d.MemCap != 64<<20 {
		t.Errorf("log %q event %+v", log, d)
	}
}

// TestRealScopeKeepsLimits: in a real scope the command has its own wavego-check cgroup, outside the caller's,
// the niceness and the core limit.
func TestRealScopeKeepsLimits(t *testing.T) {
	userScopes(t)
	inDir(t)
	t.Setenv("GOMAXPROCS", "")
	t.Setenv("GOFLAGS", "")
	own := childNice(t, 0)
	exit, out, d, log := runCheck(t, Options{Argv: []string{"sh", "-c", `echo "$GOMAXPROCS"; cat /proc/self/cgroup; cat /proc/self/stat`},
		Mem: 256 << 20, Nice: 7, Procs: 3})
	if exit != 0 {
		t.Fatalf("exit %d %q", exit, out)
	}
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) < 3 || lines[0] != "3" || !strings.Contains(lines[1], "/wavego-check-") {
		t.Fatalf("log %q", log)
	}
	if n, err := strconv.Atoi(statNice(lines[len(lines)-1])); err != nil || n != max(own, 7) {
		t.Errorf("niceness %d %v, want %d", n, err, max(own, 7))
	}
	if d.MemCap != 256<<20 || d.OOM {
		t.Errorf("event %+v", d)
	}
	// The check's scope is its own, not inside the scope of whoever ran it (C6).
	if cg, err := os.ReadFile("/proc/self/cgroup"); err == nil {
		own := strings.TrimPrefix(strings.TrimSpace(string(cg)), "0::")
		if child := strings.TrimPrefix(lines[1], "0::"); strings.HasPrefix(child, own+"/") {
			t.Errorf("the check's cgroup %s is inside the caller's %s", child, own)
		}
	}
}
