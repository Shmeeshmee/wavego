package check

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// waitFor polls until ok holds or fails the test after a few seconds.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// blocker is a command that marks it started and runs until its release file appears.
func blocker(dir, id string) []string {
	started, release := filepath.Join(dir, "started-"+id), filepath.Join(dir, "release-"+id)
	return []string{"sh", "-c", fmt.Sprintf("touch %q; while [ ! -f %q ]; do sleep 0.02; done", started, release)}
}

// runAsync runs a check in a goroutine and returns a channel with its check.finished data.
func runAsync(o Options) <-chan core.CheckFinishedData {
	ch := make(chan core.CheckFinishedData, 1)
	o.Emit = func(e core.Event) {
		var d core.CheckFinishedData
		_ = e.Decode(&d)
		ch <- d
	}
	go Run(context.Background(), o, io.Discard)
	return ch
}

// TestSlotsHoldBackTheThird: with 2 slots, a third check starts only when one of the first two ends, and its
// wait_ms is at least the time it waited.
func TestSlotsHoldBackTheThird(t *testing.T) {
	inDir(t)
	work, slots := t.TempDir(), t.TempDir()
	o := Options{Slots: 2, SlotDir: slots}
	a, b := o, o
	a.Argv, b.Argv = blocker(work, "a"), blocker(work, "b")
	doneA, doneB := runAsync(a), runAsync(b)
	waitFor(t, "the first two checks", func() bool {
		return exists(filepath.Join(work, "started-a")) && exists(filepath.Join(work, "started-b"))
	})

	c := o
	c.Argv = []string{"sh", "-c", "touch " + strconv.Quote(filepath.Join(work, "started-c"))}
	called := time.Now()
	doneC := runAsync(c)
	time.Sleep(300 * time.Millisecond)
	if exists(filepath.Join(work, "started-c")) {
		t.Fatal("the third check started while two held the slots")
	}
	if err := os.WriteFile(filepath.Join(work, "release-a"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	released := time.Since(called)
	if d := <-doneA; !d.OK || d.WaitMS > 200 {
		t.Fatalf("first check %+v", d)
	}
	d := <-doneC
	if !d.OK || !exists(filepath.Join(work, "started-c")) {
		t.Fatalf("third check %+v", d)
	}
	if d.WaitMS < released.Milliseconds() {
		t.Fatalf("wait_ms %d, but it waited at least %s", d.WaitMS, released)
	}
	_ = os.WriteFile(filepath.Join(work, "release-b"), nil, 0o644)
	<-doneB
}

// TestHelperHoldSlot is not a test: run by TestSlotsSharedBetweenProcesses as a separate process, it holds one
// slot of $WAVEGO_TEST_SLOT_DIR until its standard input closes.
func TestHelperHoldSlot(t *testing.T) {
	dir := os.Getenv("WAVEGO_TEST_SLOT_DIR")
	if dir == "" {
		t.Skip("helper process only")
	}
	held, _, warning := takeSlot(context.Background(), dir, 1)
	if held == nil {
		fmt.Println("no slot:", warning)
		os.Exit(3)
	}
	fmt.Println("held")
	_, _ = io.Copy(io.Discard, os.Stdin)
	held.release()
	os.Exit(0)
}

// TestSlotsSharedBetweenProcesses: a slot held by another process makes a check wait until it is let go.
func TestSlotsSharedBetweenProcesses(t *testing.T) {
	inDir(t)
	slots := t.TempDir()
	helper := exec.Command(os.Args[0], "-test.run=^TestHelperHoldSlot$")
	helper.Env = append(os.Environ(), "WAVEGO_TEST_SLOT_DIR="+slots)
	stdin, err := helper.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	var mu sync.Mutex
	helper.Stdout = writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return out.Write(p) })
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close(); _ = helper.Wait() }()
	waitFor(t, "the helper to hold the slot", func() bool { mu.Lock(); defer mu.Unlock(); return strings.Contains(out.String(), "held") })

	called := time.Now()
	done := runAsync(Options{Argv: []string{"true"}, Slots: 1, SlotDir: slots})
	time.Sleep(300 * time.Millisecond)
	select {
	case d := <-done:
		t.Fatalf("the check ran while the other process held the slot: %+v", d)
	default:
	}
	_ = stdin.Close()
	released := time.Since(called)
	d := <-done
	if !d.OK || d.WaitMS < released.Milliseconds() {
		t.Fatalf("%+v, released after %s", d, released)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// TestUnusableSlotFolder: a slot folder that cannot be made runs the check and says so in its log.
func TestUnusableSlotFolder(t *testing.T) {
	inDir(t)
	pkg := t.TempDir()
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	exit := Run(context.Background(), Options{Name: "t", Argv: []string{"true"}, PkgDir: pkg, Slots: 2, SlotDir: filepath.Join(file, "checks")}, &out)
	if exit != 0 || strings.Count(out.String(), "\n") != 1 || !strings.HasPrefix(out.String(), "ok  t  (") {
		t.Fatalf("exit %d, %q", exit, out.String())
	}
	log := readFile(t, strings.TrimSpace(out.String()[strings.Index(out.String(), "log: ")+5:]))
	if !strings.Contains(log, "warning: the check slots") || !strings.Contains(log, "runs without a slot") {
		t.Fatalf("log %q", log)
	}
}

// TestSlotWaitPastLimit: a wait longer than the limit runs the check without a slot and warns in its log.
func TestSlotWaitPastLimit(t *testing.T) {
	inDir(t)
	old := slotLimit
	slotLimit = 200 * time.Millisecond
	t.Cleanup(func() { slotLimit = old })
	slots := t.TempDir()
	held, _, warning := takeSlot(context.Background(), slots, 1)
	if held == nil {
		t.Fatal(warning)
	}
	defer held.release()
	pkg := t.TempDir()
	var out bytes.Buffer
	exit := Run(context.Background(), Options{Name: "t", Argv: []string{"true"}, PkgDir: pkg, Slots: 1, SlotDir: slots}, &out)
	if exit != 0 || !strings.HasPrefix(out.String(), "ok  t  (") {
		t.Fatalf("exit %d, %q", exit, out.String())
	}
	evs := events(t, pkg)
	var d core.CheckFinishedData
	if len(evs) != 1 || evs[0].Decode(&d) != nil || d.WaitMS < 200 {
		t.Fatalf("%+v %+v", evs, d)
	}
	if log := readFile(t, d.Log); !strings.Contains(log, "warning: waited") || !strings.Contains(log, "runs without a slot") {
		t.Fatalf("log %q", log)
	}
}

// TestNoSlotsTakesNone: Slots 0 neither waits nor creates slot files.
func TestNoSlotsTakesNone(t *testing.T) {
	inDir(t)
	slots := filepath.Join(t.TempDir(), "checks")
	d := <-runAsync(Options{Argv: []string{"true"}, SlotDir: slots})
	if !d.OK || d.WaitMS != 0 || exists(slots) {
		t.Fatalf("%+v, slot folder made: %v", d, exists(slots))
	}
}

// statNice returns field 19, the niceness, of a /proc/<pid>/stat line.
func statNice(stat string) string {
	rest := stat[strings.LastIndexByte(stat, ')')+2:] // after the command name, which may hold spaces
	return strings.Fields(rest)[16]                   // fields 3.. follow the name
}

// childNice runs a check with the given niceness and returns the niceness of a child of its command.
func childNice(t *testing.T, nice int) int {
	t.Helper()
	pkg := t.TempDir()
	var out bytes.Buffer
	if exit := Run(context.Background(), Options{Argv: []string{"sh", "-c", "cat /proc/self/stat"}, PkgDir: pkg, Nice: nice}, &out); exit != 0 {
		t.Fatalf("exit %d %q", exit, out.String())
	}
	var d core.CheckFinishedData
	_ = events(t, pkg)[0].Decode(&d)
	n, err := strconv.Atoi(statNice(readFile(t, d.Log)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestNiceness: the command's children run at the configured niceness (or wavego's own when that is higher),
// and 0 leaves it alone, before and after a check with a niceness. (wavego's own niceness is read through a
// child of nice 0: a thread that started a niced command never runs anything else.)
func TestNiceness(t *testing.T) {
	inDir(t)
	if _, err := os.Stat("/proc/self/stat"); err != nil {
		t.Skip("no /proc on this system")
	}
	own := childNice(t, 0)
	for range 3 {
		if got, want := childNice(t, 7), max(own, 7); got != want {
			t.Errorf("nice 7: child at %d, want %d", got, want)
		}
		if got := childNice(t, 0); got != own {
			t.Errorf("nice 0: child at %d, want %d", got, own)
		}
	}
}

// TestLimitEnv: GOMAXPROCS and GOFLAGS are set when absent, left alone when present, and -p is appended to a
// GOFLAGS without one.
func TestLimitEnv(t *testing.T) {
	get := func(env []string, k string) (string, int) {
		v, n := "", 0
		for _, kv := range env {
			if key, val, _ := strings.Cut(kv, "="); key == k {
				v, n = val, n+1
			}
		}
		return v, n
	}
	for _, c := range []struct {
		env             []string
		maxprocs, flags string
	}{
		{[]string{"PATH=/bin"}, "3", "-p=3"},
		{[]string{"GOMAXPROCS=8", "GOFLAGS=-p=5"}, "8", "-p=5"},
		{[]string{"GOFLAGS=-mod=mod"}, "3", "-mod=mod -p=3"},
		{[]string{"GOFLAGS=-mod=mod --p=1"}, "3", "-mod=mod --p=1"},
		{[]string{"GOMAXPROCS=", "GOFLAGS= "}, "3", "-p=3"},
	} {
		env := limitEnv(slices.Clone(c.env), 3)
		if v, n := get(env, "GOMAXPROCS"); v != c.maxprocs || n != 1 {
			t.Errorf("%v: GOMAXPROCS %q (%d times), want %q", c.env, v, n, c.maxprocs)
		}
		if v, n := get(env, "GOFLAGS"); v != c.flags || n != 1 {
			t.Errorf("%v: GOFLAGS %q (%d times), want %q", c.env, v, n, c.flags)
		}
		if v, _ := get(env, "PATH"); slices.Contains(c.env, "PATH=/bin") && v != "/bin" {
			t.Errorf("PATH lost: %v", env)
		}
	}
	if env := limitEnv([]string{"A=1"}, 0); !slices.Equal(env, []string{"A=1"}) {
		t.Errorf("procs 0 changed %v", env)
	}
}

// TestProcsReachTheCommand: the command sees the limits through its environment.
func TestProcsReachTheCommand(t *testing.T) {
	inDir(t)
	t.Setenv("GOMAXPROCS", "")
	t.Setenv("GOFLAGS", "-mod=mod")
	pkg := t.TempDir()
	var out bytes.Buffer
	Run(context.Background(), Options{Argv: []string{"sh", "-c", `echo "$GOMAXPROCS|$GOFLAGS"`}, PkgDir: pkg, Procs: 3}, &out)
	var d core.CheckFinishedData
	_ = events(t, pkg)[0].Decode(&d)
	if log := readFile(t, d.Log); log != "3|-mod=mod -p=3\n" {
		t.Fatalf("log %q", log)
	}
}

func TestProcsFor(t *testing.T) {
	for _, c := range [][3]int{{0, 12, 6}, {0, 2, 2}, {0, 1, 2}, {0, 3, 2}, {5, 12, 5}, {64, 2, 64}} {
		if got := ProcsFor(c[0], c[1]); got != c[2] {
			t.Errorf("ProcsFor(%d, %d cores) = %d, want %d", c[0], c[1], got, c[2])
		}
	}
}
