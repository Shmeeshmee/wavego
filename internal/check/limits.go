package check

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// SlotLimit is how long a check waits for a slot before it runs without one (SPEC §10).
const SlotLimit = 10 * time.Minute

// slotLimit and slotPoll are variables so a test can shorten them.
var (
	slotLimit = SlotLimit
	slotPoll  = 100 * time.Millisecond
)

// slot is a held check slot: an open lock file with an flock on it. A nil slot holds nothing.
type slot struct{ f *os.File }

func (s *slot) release() {
	if s != nil && s.f != nil {
		_ = s.f.Close() // closing the file drops the flock
	}
}

// takeSlot takes one of n slots in dir, waiting while all are held. It returns the time waited and, when the
// check has to run without a slot, a warning for its log. It writes nothing while it waits.
func takeSlot(ctx context.Context, dir string, n int) (*slot, time.Duration, string) {
	start := time.Now()
	if dir == "" {
		return nil, 0, "wavego check: warning: there is no folder for the check slots (set WAVEGO_HOME); the check runs without a slot"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, 0, fmt.Sprintf("wavego check: warning: the check slots in %s cannot be used: %v; the check runs without a slot", dir, err)
	}
	files := make([]*os.File, 0, n)
	defer func() {
		for _, f := range files {
			if f != nil {
				_ = f.Close()
			}
		}
	}()
	for i := 1; i <= n; i++ {
		path := filepath.Join(dir, "slot-"+strconv.Itoa(i)+".lock")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return nil, 0, fmt.Sprintf("wavego check: warning: the check slot %s cannot be used: %v; the check runs without a slot", path, err)
		}
		files = append(files, f)
	}
	deadline := start.Add(slotLimit)
	for {
		for i, f := range files {
			err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
			if err == nil {
				files[i] = nil // kept open: it holds the slot
				return &slot{f: f}, time.Since(start), ""
			}
			if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
				return nil, time.Since(start), fmt.Sprintf("wavego check: warning: the check slot %s cannot be locked: %v; the check runs without a slot", f.Name(), err)
			}
		}
		if !time.Now().Before(deadline) {
			waited := time.Since(start)
			return nil, waited, fmt.Sprintf("wavego check: warning: waited %s for one of %d check slots; the check runs without a slot", waited.Round(time.Second), n)
		}
		select {
		case <-ctx.Done():
			return nil, time.Since(start), "wavego check: warning: stopped while waiting for a check slot; the check runs without a slot"
		case <-time.After(slotPoll):
		}
	}
}

// ProcsFor returns the cores a check's Go commands get: procs when it is above 0, else half of cores, at
// least 2.
func ProcsFor(procs, cores int) int {
	if procs > 0 {
		return procs
	}
	return max(cores/2, 2)
}

// DefaultProcs is ProcsFor on this machine.
func DefaultProcs(procs int) int { return ProcsFor(procs, runtime.NumCPU()) }

// limitEnv returns env with GOMAXPROCS and a -p in GOFLAGS of procs where env sets neither; procs 0 or less
// returns env unchanged.
func limitEnv(env []string, procs int) []string {
	if procs <= 0 {
		return env
	}
	n := strconv.Itoa(procs)
	out := make([]string, 0, len(env)+2)
	maxprocs, goflags := false, false
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "GOMAXPROCS":
			if v == "" {
				continue // set below
			}
			maxprocs = true
		case "GOFLAGS":
			if strings.TrimSpace(v) == "" {
				continue
			}
			goflags = true
			if !hasPFlag(v) {
				kv = "GOFLAGS=" + v + " -p=" + n
			}
		}
		out = append(out, kv)
	}
	if !maxprocs {
		out = append(out, "GOMAXPROCS="+n)
	}
	if !goflags {
		out = append(out, "GOFLAGS=-p="+n)
	}
	return out
}

// hasPFlag reports whether GOFLAGS already gives -p.
func hasPFlag(goflags string) bool {
	for _, f := range strings.Fields(goflags) {
		f = strings.TrimPrefix(strings.TrimPrefix(f, "-"), "-")
		if f == "p" || strings.HasPrefix(f, "p=") {
			return true
		}
	}
	return false
}

// nicedStarts has, by niceness, the channel of the thread that starts commands with it.
var nicedStarts = struct {
	sync.Mutex
	by map[int]chan func()
}{by: map[int]chan func(){}}

// onNicedThread runs fn on the thread kept for the niceness nice. That thread never ends: Linux sends the
// parent-death signal of a process when the thread that started it ends, and a supervisor's sessions, which have
// that signal, may have been started from this one before it was locked.
func onNicedThread(nice int, fn func()) {
	nicedStarts.Lock()
	ch, ok := nicedStarts.by[nice]
	if !ok {
		ch = make(chan func())
		nicedStarts.by[nice] = ch
		go func() {
			runtime.LockOSThread() // never unlocked: its niceness cannot be lowered again
			for f := range ch {
				f()
			}
		}()
	}
	nicedStarts.Unlock()
	done := make(chan struct{})
	ch <- func() { defer close(done); fn() }
	<-done
}

// startNiced starts cmd with the niceness nice, or the niceness wavego already has when that is higher. On
// Linux the niceness belongs to a thread and a forked process inherits its thread's, so the command is
// started from a thread of its own that is given the niceness. The returned warning is set when the niceness
// could not be given; the command then starts at the usual priority.
func startNiced(cmd *exec.Cmd, nice int) (warning string, err error) {
	if nice <= 0 {
		return "", cmd.Start()
	}
	onNicedThread(nice, func() {
		cur, perr := threadNice()
		if perr == nil && cur < nice {
			perr = syscall.Setpriority(syscall.PRIO_PROCESS, 0, nice)
		}
		if perr != nil {
			warning = fmt.Sprintf("wavego check: warning: the niceness %d could not be set: %v; the check runs at the usual priority", nice, perr)
		}
		err = cmd.Start()
	})
	return warning, err
}

// threadNice returns the niceness of the calling thread. The raw getpriority call returns 20 minus it.
func threadNice() (int, error) {
	p, err := syscall.Getpriority(syscall.PRIO_PROCESS, 0)
	if err != nil {
		return 0, err
	}
	return 20 - p, nil
}
