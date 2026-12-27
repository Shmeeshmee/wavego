package mem

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const meminfo = `MemTotal:       32000000 kB
MemFree:         1000000 kB
MemAvailable:   20000000 kB
`

func TestMeminfoFromEnv(t *testing.T) {
	f := filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(f, []byte(meminfo), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(MeminfoEnv, f)
	p := NewProbe()
	a, err := p.Available()
	if err != nil || a != 20000000*1024 {
		t.Fatalf("Available = %d, %v", a, err)
	}
	tot, err := p.Total()
	if err != nil || tot != 32000000*1024 {
		t.Fatalf("Total = %d, %v", tot, err)
	}
}

func TestMeminfoErrors(t *testing.T) {
	dir := t.TempDir()
	p := &probe{meminfo: filepath.Join(dir, "missing")}
	if _, err := p.Available(); err == nil {
		t.Fatal("missing file: no error")
	}
	f := filepath.Join(dir, "m")
	os.WriteFile(f, []byte("MemTotal: 10 kB\n"), 0o644)
	p.meminfo = f
	if _, err := p.Available(); err == nil {
		t.Fatal("no MemAvailable line: no error")
	}
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCgroup(t *testing.T) {
	root := t.TempDir()
	user := filepath.Join(root, "user.slice", "user-1000.slice", "user@1000.service")
	sc := filepath.Join(user, "app.slice", "wavego-a.scope")
	writeFile(t, filepath.Join(sc, "memory.current"), "1000\n")
	writeFile(t, filepath.Join(sc, "memory.peak"), "5000\n")
	old := filepath.Join(user, "app.slice", "wavego-b.scope")
	writeFile(t, filepath.Join(old, "memory.current"), "700\n")
	p := &probe{cgroupRoot: root, uid: 1000}

	cur, peak, err := p.Cgroup("wavego-a.scope")
	if err != nil || cur != 1000 || peak != 5000 {
		t.Fatalf("a: %d %d %v", cur, peak, err)
	}
	cur, peak, err = p.Cgroup("wavego-b.scope")
	if err != nil || cur != 700 || peak != 700 {
		t.Fatalf("b without memory.peak: %d %d %v", cur, peak, err)
	}
	cur, _, err = p.Cgroup("user.slice/user-1000.slice/user@1000.service/app.slice/wavego-a.scope")
	if err != nil || cur != 1000 {
		t.Fatalf("by path: %d %v", cur, err)
	}
	for _, s := range []string{"", "nope.scope", "../etc", "/no/such"} {
		if _, _, err := p.Cgroup(s); err == nil {
			t.Errorf("Cgroup(%q): no error", s)
		}
	}
}

func TestScopesAvailable(t *testing.T) {
	root := t.TempDir()
	trials := 0
	p := &probe{cgroupRoot: root, uid: 1000, trial: func() bool { trials++; return true }}
	if p.scopesWhy() == "" {
		t.Fatal("no cgroup v2: scopes available")
	}
	writeFile(t, filepath.Join(root, "cgroup.controllers"), "cpu memory io\n")
	user := filepath.Join(root, "user.slice", "user-1000.slice", "user@1000.service")
	writeFile(t, filepath.Join(user, "cgroup.controllers"), "cpu pids\n")
	if p.scopesWhy() == "" {
		t.Fatal("memory not delegated: scopes available")
	}
	writeFile(t, filepath.Join(user, "cgroup.controllers"), "cpu memory pids\n")
	if !p.ScopesAvailable() || !p.ScopesAvailable() || trials != 1 {
		t.Fatalf("delegated: want available once tried, trials %d", trials)
	}
	q := &probe{cgroupRoot: root, uid: 1000, trial: func() bool { return false }}
	if q.ScopesAvailable() {
		t.Fatal("trial fails: scopes available")
	}
}

// fakeProc writes a /proc with one process per entry: pid → parent and VmRSS in kB.
func fakeProc(t *testing.T, procs map[int][2]int) string {
	t.Helper()
	root := t.TempDir()
	for pid, v := range procs {
		d := filepath.Join(root, strconv.Itoa(pid))
		writeFile(t, filepath.Join(d, "stat"), fmt.Sprintf("%d (a (b) c) S %d 1 1 0 -1\n", pid, v[0]))
		writeFile(t, filepath.Join(d, "status"), fmt.Sprintf("Name:\tx\nVmPeak:\t999999 kB\nVmRSS:\t%d kB\n", v[1]))
	}
	writeFile(t, filepath.Join(root, "self", "stat"), "not a process\n")
	writeFile(t, filepath.Join(root, "meminfo"), meminfo)
	return root
}

func TestTreeSumsDescendants(t *testing.T) {
	// 100 → 101 → 102 (grandchild), 100 → 103; 200 is unrelated; 104 is a zombie child without VmRSS.
	root := fakeProc(t, map[int][2]int{
		1: {0, 50}, 100: {1, 1000}, 101: {100, 200}, 102: {101, 30}, 103: {100, 4}, 200: {1, 7000},
	})
	writeFile(t, filepath.Join(root, "104", "stat"), "104 (z) Z 100 1 1\n")
	writeFile(t, filepath.Join(root, "104", "status"), "Name:\tz\n")
	p := &probe{proc: root}
	got, err := p.Tree(100)
	if err != nil || got != (1000+200+30+4)*1024 {
		t.Fatalf("Tree(100) = %d, %v; want %d", got, err, (1000+200+30+4)*1024)
	}
	if got, err := p.Tree(102); err != nil || got != 30*1024 {
		t.Fatalf("Tree(102) = %d, %v", got, err)
	}
	if got, err := p.Tree(999); err != nil || got != 0 {
		t.Fatalf("gone process: Tree = %d, %v; want 0, nil", got, err)
	}
	if got, err := p.Tree(0); err != nil || got != 0 {
		t.Fatalf("pid 0: Tree = %d, %v", got, err)
	}
}

func TestTreeOfThisProcess(t *testing.T) {
	if _, err := os.Stat("/proc/self/status"); err != nil {
		t.Skip("no /proc")
	}
	got, err := NewProbe().Tree(os.Getpid())
	if err != nil || got <= 0 {
		t.Fatalf("Tree(self) = %d, %v; want above zero", got, err)
	}
}

func TestSessionEnv(t *testing.T) {
	rt := t.TempDir()
	base := []string{"PATH=/usr/bin", "HOME=/home/user"}
	// No bus socket: nothing is added.
	if got := sessionEnv(base, rt); strings.Join(got, " ") != strings.Join(base, " ") {
		t.Fatalf("no socket: %v", got)
	}
	writeFile(t, filepath.Join(rt, "bus"), "")
	got := sessionEnv(base, rt)
	want := []string{"PATH=/usr/bin", "HOME=/home/user", "XDG_RUNTIME_DIR=" + rt, "DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(rt, "bus")}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("missing both:\n got %v\nwant %v", got, want)
	}
	if strings.Join(base, " ") != "PATH=/usr/bin HOME=/home/user" {
		t.Fatalf("input changed: %v", base)
	}
	// Present ones are kept as they are; an empty one counts as missing.
	have := []string{"XDG_RUNTIME_DIR=/elsewhere", "DBUS_SESSION_BUS_ADDRESS="}
	got = sessionEnv(have, rt)
	want = []string{"XDG_RUNTIME_DIR=/elsewhere", "DBUS_SESSION_BUS_ADDRESS=", "DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(rt, "bus")}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("one present:\n got %v\nwant %v", got, want)
	}
	full := []string{"XDG_RUNTIME_DIR=/a", "DBUS_SESSION_BUS_ADDRESS=unix:path=/a/bus"}
	if got := sessionEnv(full, rt); len(got) != 2 {
		t.Fatalf("both present: %v", got)
	}
}

// TestSessionEnvRuntimeDirVariable: $WAVEGO_TEST_RUNTIME_DIR takes the place of /run/user/<uid>, whether it has a
// bus or not, and NoUserSession names the folder that was looked at (v2.37 SPEC S3).
func TestSessionEnvRuntimeDirVariable(t *testing.T) {
	t.Setenv(RuntimeDirEnv, "")
	if got, want := RuntimeDir(), fmt.Sprintf("/run/user/%d", os.Getuid()); got != want {
		t.Fatalf("RuntimeDir() = %q, want %q", got, want)
	}
	rt := t.TempDir()
	t.Setenv(RuntimeDirEnv, rt)
	base := []string{"PATH=/usr/bin"}
	if got := SessionEnv(base); len(got) != 1 {
		t.Fatalf("a folder without a bus: %q", got)
	}
	if got, want := NoUserSession(), "no user session: XDG_RUNTIME_DIR is not set and "+rt+"/bus does not exist"; got != want {
		t.Fatalf("NoUserSession() = %q, want %q", got, want)
	}
	writeFile(t, filepath.Join(rt, "bus"), "")
	want := "PATH=/usr/bin XDG_RUNTIME_DIR=" + rt + " DBUS_SESSION_BUS_ADDRESS=unix:path=" + rt + "/bus"
	if got := strings.Join(SessionEnv(base), " "); got != want {
		t.Fatalf("a folder with a bus: %q, want %q", got, want)
	}
}

func TestScopeProbeAskedPerProcess(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "cgroup.controllers"), "cpu memory io\n")
	writeFile(t, filepath.Join(root, "user.slice", "user-1000.slice", "user@1000.service", "cgroup.controllers"), "memory\n")
	trials := 0
	answer := false
	trial := func() bool { trials++; return answer }
	// Each process builds its own probe: the first one's "no" is not remembered by the next.
	first := &probe{cgroupRoot: root, uid: 1000, trial: trial}
	if first.ScopesAvailable() {
		t.Fatal("first process: available")
	}
	answer = true
	second := &probe{cgroupRoot: root, uid: 1000, trial: trial}
	if !second.ScopesAvailable() || trials != 2 {
		t.Fatalf("second process: available %v after %d trials; want true after 2", second.ScopesAvailable(), trials)
	}
	if !strings.Contains(first.why, "trial scope") {
		t.Fatalf("why = %q", first.why)
	}
}
