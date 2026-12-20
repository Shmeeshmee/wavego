package session

import (
	"context"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
)

// The sampling of a session's progress (v2.5 SPEC §2).
const (
	// SampleEvery is how often a session's signals are sampled.
	SampleEvery = 15 * time.Second
	// WalkEvery is the least time between two walks of the worktree.
	WalkEvery = time.Minute
	// WalkLimit is the most entries one walk of the worktree looks at.
	WalkLimit = 20000
	// CPUShare is the share of one core a session must use between two samples for its CPU to count as
	// progress.
	CPUShare = 0.02
	// CeilingWarnAt is the share of run.timeout at which a warning is written.
	CeilingWarnAt = 0.8
)

// sampleEvery is the sampling period for a stall timeout: SampleEvery, or a quarter of a stall timeout
// shorter than a minute (a test's), so that the stall is seen in time.
func sampleEvery(stall time.Duration) time.Duration {
	if q := stall / 4; q > 0 && q < SampleEvery {
		return q
	}
	return SampleEvery
}

// walkEvery is the least time between two walks of the worktree for a stall timeout: WalkEvery, or half of a
// stall timeout shorter than a minute (a test's), so that a file change can count before the stall.
func walkEvery(stall time.Duration) time.Duration {
	if h := stall / 2; stall < time.Minute && h > 0 && h < WalkEvery {
		return h
	}
	return WalkEvery
}

// walkSkip are the folders the worktree walk does not enter: git's own and build output.
var walkSkip = map[string]bool{".git": true, "node_modules": true, ".gradle": true, "build": true, "dist": true,
	"target": true, ".dart_tool": true}

// signals are what the stall clock samples besides the stream: the CPU time used so far, the newest change
// under the worktree and the branch head. Each returns ok false when it cannot be read now.
type signals interface {
	CPU() (used time.Duration, ok bool)
	Newest() (at time.Time, ok bool) // called at most once every walkEvery
	Head() (head string, ok bool)    // called with Newest
}

// liveSignals are the signals of a running session: its scope or process tree, and its worktree.
type liveSignals struct {
	scope string
	pid   int
	dir   string
}

func (l liveSignals) CPU() (time.Duration, bool) {
	d, err := mem.CPU(l.scope, l.pid)
	return d, err == nil
}

func (l liveSignals) Newest() (time.Time, bool) {
	if l.dir == "" {
		return time.Time{}, false
	}
	return newestChange(l.dir, WalkLimit)
}

func (l liveSignals) Head() (string, bool) {
	if l.dir == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = l.dir
	b, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(b)), true
}

// newestChange returns the newest modification time under dir, without entering walkSkip, after looking at
// no more than limit entries.
func newestChange(dir string, limit int) (time.Time, bool) {
	var newest time.Time
	n := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			return nil
		}
		if n >= limit {
			return fs.SkipAll
		}
		n++
		if d.IsDir() && path != dir && walkSkip[d.Name()] {
			return fs.SkipDir
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		return nil
	})
	return newest, err == nil
}

// stallWatch is the stall clock of one session (v2.5 SPEC §2): any progress restarts it, output as it
// arrives, CPU, a file change and a new branch head at the samples. It also keeps the last tool started, for
// the stall reason.
type stallWatch struct {
	now   func() time.Time
	stall time.Duration // run.stall_timeout; <= 0: no stall clock
	sig   signals

	mu       sync.Mutex
	start    time.Time
	last     core.Progress // the last progress; zero before any
	lastTool string        // "Bash: <command cut to 80>"
	turns    int           // the main-thread turns so far (v2.20)
	boundary bool          // the session is between turns: its last tool calls have all returned

	sampled   bool // a sample was taken: prev* hold its values
	prevAt    time.Time
	prevCPU   time.Duration
	cpuOK     bool
	walkedAt  time.Time
	walked    bool
	newest    time.Time
	newestOK  bool
	head      string
	headKnown bool
}

var _ ToolWatch = (*stallWatch)(nil)

func newStallWatch(now func() time.Time, stall time.Duration, sig signals) *stallWatch {
	return &stallWatch{now: now, stall: stall, sig: sig, start: now()}
}

// progress keeps kind at now as the last progress; the lock is held.
func (w *stallWatch) progress(kind string, at time.Time) {
	if !at.Before(w.last.At) {
		w.last = core.Progress{At: at, Kind: kind}
	}
}

// Output says the session wrote something to its stream.
func (w *stallWatch) Output() {
	w.mu.Lock()
	w.progress(core.ProgressOutput, w.now())
	w.mu.Unlock()
}

// Started says a tool call began: it becomes the last tool.
func (w *stallWatch) Started(_, name, summary string) {
	tool := name
	if c := strings.Join(strings.Fields(summary), " "); c != "" {
		r := []rune(c)
		if len(r) > 80 {
			r = r[:80]
		}
		tool += ": " + string(r)
	}
	w.mu.Lock()
	w.lastTool = tool
	w.mu.Unlock()
}

// Ended says a tool call ended; the stream line that said so is output already.
func (w *stallWatch) Ended(string) {}

// Turn says the session's main-thread turns so far and whether it is at a turn boundary (v2.20 SPEC B2).
func (w *stallWatch) Turn(turns int, boundary bool) {
	w.mu.Lock()
	w.turns, w.boundary = turns, boundary
	w.mu.Unlock()
}

// Progress returns the last progress of the session, zero before any, with its turns and turn boundary.
func (w *stallWatch) Progress() core.Progress {
	w.mu.Lock()
	defer w.mu.Unlock()
	p := w.last
	p.Turns, p.Boundary = w.turns, w.boundary
	return p
}

// sample reads the signals once: CPU at every sample, the worktree and the branch head at most once every
// walkEvery. The first reading of each is the baseline, not progress.
func (w *stallWatch) sample() {
	if w.sig == nil {
		return
	}
	now := w.now()
	cpu, cpuOK := w.sig.CPU()
	var newest time.Time
	var head string
	var newestOK, headOK, walk bool
	w.mu.Lock()
	walk = !w.walked || now.Sub(w.walkedAt) >= walkEvery(w.stall)
	w.mu.Unlock()
	if walk {
		newest, newestOK = w.sig.Newest()
		head, headOK = w.sig.Head()
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if cpuOK {
		if w.sampled && w.cpuOK {
			if d := cpu - w.prevCPU; d > 0 && float64(d) >= CPUShare*float64(now.Sub(w.prevAt)) {
				w.progress(core.ProgressCPU, now)
			}
		}
		w.prevCPU = cpu
	}
	w.cpuOK = cpuOK
	w.prevAt, w.sampled = now, true
	if !walk {
		return
	}
	w.walkedAt, w.walked = now, true
	if newestOK {
		if w.newestOK && newest.After(w.newest) {
			w.progress(core.ProgressFiles, now)
		}
		if !w.newestOK || newest.After(w.newest) {
			w.newest = newest
		}
		w.newestOK = true
	}
	if headOK {
		if w.headKnown && head != w.head {
			w.progress(core.ProgressCommit, now)
		}
		w.head, w.headKnown = head, true
	}
}

// check says whether the session is stalled now, and if so the reason of its stop.
func (w *stallWatch) check() (stalled bool, why string) {
	if w.stall <= 0 {
		return false, ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	base := w.start
	if w.last.At.After(base) {
		base = w.last.At
	}
	if w.now().Sub(base) < w.stall {
		return false, ""
	}
	why = "stalled: no output, no CPU and no file change for " + config.FormatDuration(w.stall)
	if w.lastTool != "" {
		why += " (last tool: " + w.lastTool + ")"
	}
	return true, why
}

// ceilingReason is the reason of a session stopped at run.timeout.
func ceilingReason(timeout time.Duration) string {
	return "ceiling: ran " + config.FormatDuration(timeout)
}

// ceilingWarning is the warning written at CeilingWarnAt of run.timeout.
func ceilingWarning(timeout time.Duration) string {
	at := time.Duration(CeilingWarnAt * float64(timeout)).Round(time.Minute)
	return "the session has run " + config.FormatDuration(at) + ", 80% of its ceiling run.timeout " +
		config.FormatDuration(timeout) + "; it will be stopped when it reaches it"
}

// ProgressOf returns the last progress of a session this package started (v2.5 SPEC §2), for the
// supervisor's RunState.SetProgress; ok is false for any other core.Session.
func ProgressOf(s core.Session) (p core.Progress, ok bool) {
	x, ok := s.(interface{ Progress() core.Progress })
	if !ok {
		return core.Progress{}, false
	}
	return x.Progress(), true
}
