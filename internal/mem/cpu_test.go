package mem

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// procStat is a /proc/<pid>/stat line with ppid and utime, stime, cutime, cstime in clock ticks.
func procStat(pid, ppid int, utime, stime, cutime, cstime int64) string {
	return fmt.Sprintf("%d (a (b) c) S %d %d %d 0 -1 4194560 100 0 0 0 %d %d %d %d 20 0 1 0 1000 1 1\n",
		pid, ppid, pid, pid, utime, stime, cutime, cstime)
}

// TestCgroupCPU: usage_usec of a fake cpu.stat is the scope's CPU, found as Cgroup finds the scope.
func TestCgroupCPU(t *testing.T) {
	root := t.TempDir()
	sc := filepath.Join(root, "user.slice", "user-1000.slice", "user@1000.service", "app.slice", "wavego-a.scope")
	writeFile(t, filepath.Join(sc, "memory.current"), "1000\n")
	writeFile(t, filepath.Join(sc, "cpu.stat"), "usage_usec 2500000\nuser_usec 2000000\nsystem_usec 500000\n")
	bad := filepath.Join(root, "user.slice", "user-1000.slice", "user@1000.service", "app.slice", "wavego-b.scope")
	writeFile(t, filepath.Join(bad, "memory.current"), "1000\n")
	writeFile(t, filepath.Join(bad, "cpu.stat"), "user_usec 1\n")
	p := &probe{cgroupRoot: root, uid: 1000, proc: t.TempDir()}
	if d, err := p.CgroupCPU("wavego-a.scope"); err != nil || d != 2500*time.Millisecond {
		t.Fatalf("CgroupCPU = %s, %v", d, err)
	}
	if d, err := p.CPU("wavego-a.scope", 1); err != nil || d != 2500*time.Millisecond {
		t.Fatalf("CPU = %s, %v", d, err)
	}
	for _, s := range []string{"wavego-b.scope", "nope.scope", ""} {
		if _, err := p.CgroupCPU(s); err == nil {
			t.Errorf("CgroupCPU(%q): no error", s)
		}
	}
}

// TestTreeCPU: the CPU of a fake process tree is the summed utime, stime, cutime and cstime of pid and its
// descendants; a scope that cannot be read falls back to the tree.
func TestTreeCPU(t *testing.T) {
	root := t.TempDir()
	for pid, line := range map[int]string{
		1:   procStat(1, 0, 9000, 9000, 0, 0),
		100: procStat(100, 1, 100, 50, 20, 30),  // 200 ticks
		101: procStat(101, 100, 300, 100, 0, 0), // 400
		102: procStat(102, 101, 1, 1, 0, 0),     // 2
		200: procStat(200, 1, 7000, 0, 0, 0),    // unrelated
		103: "103 (z) Z 100 1 1\n",              // a zombie with a short line: zero
	} {
		writeFile(t, filepath.Join(root, strconv.Itoa(pid), "stat"), line)
	}
	p := &probe{proc: root, cgroupRoot: t.TempDir(), uid: 1000}
	if d, err := p.TreeCPU(100); err != nil || d != 6020*time.Millisecond {
		t.Fatalf("TreeCPU(100) = %s, %v; want 6.02s", d, err)
	}
	if d, err := p.CPU("wavego-gone.scope", 100); err != nil || d != 6020*time.Millisecond {
		t.Fatalf("CPU without its scope = %s, %v", d, err)
	}
	if d, err := p.TreeCPU(999); err != nil || d != 0 {
		t.Fatalf("gone: %s, %v", d, err)
	}
}

func TestTreeCPUOfThisProcess(t *testing.T) {
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc")
	}
	// Spin until the kernel has counted at least one clock tick: a fixed loop can finish inside one tick.
	var d time.Duration
	var err error
	for deadline, x := time.Now().Add(10*time.Second), 0; time.Now().Before(deadline); {
		for i := 0; i < 1e7; i++ {
			x += i
		}
		if d, err = CPU("", os.Getpid()); err != nil || d > 0 {
			break
		}
	}
	if err != nil || d <= 0 {
		t.Fatalf("CPU(self) = %s, %v", d, err)
	}
}
