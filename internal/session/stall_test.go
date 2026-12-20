package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// fakeSignals are signals a test sets: the CPU used so far, the newest change and the head.
type fakeSignals struct {
	mu     sync.Mutex
	cpu    time.Duration
	cpuFn  func() time.Duration // when set, the CPU used so far
	newest time.Time
	head   string
	walks  int
}

func (f *fakeSignals) CPU() (time.Duration, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cpuFn != nil {
		return f.cpuFn(), true
	}
	return f.cpu, true
}

func (f *fakeSignals) Newest() (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.walks++
	return f.newest, true
}

func (f *fakeSignals) Head() (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.head, true
}

func (f *fakeSignals) set(fn func(f *fakeSignals)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// stallRig is a stall watch on a fake clock and fake signals, sampled as the supervisor samples it.
type stallRig struct {
	clock *core.FakeClock
	sig   *fakeSignals
	w     *stallWatch
}

func newStallRig(stall time.Duration) *stallRig {
	clock := core.NewFakeClock(t0)
	sig := &fakeSignals{newest: t0.Add(-time.Hour), head: "c0"}
	return &stallRig{clock: clock, sig: sig, w: newStallWatch(clock.Now, stall, sig)}
}

// run samples every SampleEvery for d, calling each before every sample, and returns the reason of the first
// stall, or "".
func (r *stallRig) run(d time.Duration, each func(elapsed time.Duration)) string {
	for el := SampleEvery; el <= d; el += SampleEvery {
		r.clock.Advance(SampleEvery)
		if each != nil {
			each(el)
		}
		r.w.sample()
		if stalled, why := r.w.check(); stalled {
			return why
		}
	}
	return ""
}

func TestStallCPUKeepsSilentSessionAlive(t *testing.T) {
	r := newStallRig(15 * time.Minute)
	// 0.5 s of CPU every 15 s is 3.3% of one core; no output, no file change, for an hour.
	if why := r.run(time.Hour, func(time.Duration) { r.sig.set(func(f *fakeSignals) { f.cpu += 500 * time.Millisecond }) }); why != "" {
		t.Fatalf("stopped although its CPU ran: %s", why)
	}
	if p := r.w.Progress(); p.Kind != core.ProgressCPU || !p.At.Equal(r.clock.Now()) {
		t.Fatalf("progress %+v", p)
	}
	// Under 2% of one core is no progress: 0.2 s every 15 s is 1.3%.
	r = newStallRig(15 * time.Minute)
	why := r.run(time.Hour, func(time.Duration) { r.sig.set(func(f *fakeSignals) { f.cpu += 200 * time.Millisecond }) })
	if why != "stalled: no output, no CPU and no file change for 15m" || r.clock.Now().Sub(t0) != 15*time.Minute {
		t.Fatalf("got %q at %s", why, r.clock.Now().Sub(t0))
	}
}

func TestStallFileChangeKeepsSessionAlive(t *testing.T) {
	r := newStallRig(15 * time.Minute)
	why := r.run(time.Hour, func(el time.Duration) {
		if el%(10*time.Minute) == 0 { // a file written every 10 minutes
			r.sig.set(func(f *fakeSignals) { f.newest = t0.Add(el) })
		}
	})
	if why != "" {
		t.Fatalf("stopped although files changed: %s", why)
	}
	if p := r.w.Progress(); p.Kind != core.ProgressFiles {
		t.Fatalf("progress %+v", p)
	}
}

func TestStallCommitIsProgress(t *testing.T) {
	r := newStallRig(15 * time.Minute)
	why := r.run(time.Hour, func(el time.Duration) {
		if el%(10*time.Minute) == 0 {
			r.sig.set(func(f *fakeSignals) { f.head = "c" + el.String() })
		}
	})
	if why != "" || r.w.Progress().Kind != core.ProgressCommit {
		t.Fatalf("%q %+v", why, r.w.Progress())
	}
}

func TestStallNothingMovesNamesLastTool(t *testing.T) {
	r := newStallRig(15 * time.Minute)
	cmd := "cd /tmp/example-app &&\n  " + strings.Repeat("x", 100)
	r.w.Started("toolu_1", "Read", "a.go")
	r.w.Started("toolu_2", "Bash", cmd)
	r.w.Ended("toolu_2")
	if why := r.run(15*time.Minute-SampleEvery, nil); why != "" {
		t.Fatalf("stalled before 15m: %s", why)
	}
	why := r.run(SampleEvery, nil)
	first := []rune(strings.Join(strings.Fields(cmd), " "))[:80]
	want := "stalled: no output, no CPU and no file change for 15m (last tool: Bash: " + string(first) + ")"
	if why != want {
		t.Fatalf("why = %q, want %q", why, want)
	}
	if strings.Contains(why, "\n") {
		t.Fatal("a newline in the reason")
	}
	if p := r.w.Progress(); !p.At.IsZero() {
		t.Fatalf("progress without any: %+v", p)
	}
}

func TestStallOutputRestartsClock(t *testing.T) {
	r := newStallRig(15 * time.Minute)
	if why := r.run(10*time.Minute, nil); why != "" {
		t.Fatal(why)
	}
	r.w.Output()
	if p := r.w.Progress(); p.Kind != core.ProgressOutput || !p.At.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("progress %+v", p)
	}
	if why := r.run(15*time.Minute-SampleEvery, nil); why != "" {
		t.Fatalf("stalled less than 15m after output: %s", why)
	}
	if why := r.run(SampleEvery, nil); why == "" {
		t.Fatal("not stalled 15m after output")
	}
}

func TestStallWalkAtMostOnceAMinute(t *testing.T) {
	r := newStallRig(time.Hour)
	r.run(5*time.Minute, nil) // samples at 15 s .. 300 s; walks at 15, 75, 135, 195 and 255 s
	if r.sig.walks != 5 {
		t.Fatalf("%d walks in 5 minutes", r.sig.walks)
	}
}

func TestStallNoClock(t *testing.T) {
	r := newStallRig(0)
	if why := r.run(3*time.Hour, nil); why != "" {
		t.Fatalf("stalled without a stall clock: %s", why)
	}
}

func TestNewestChangeSkipsFoldersAndStops(t *testing.T) {
	dir := t.TempDir()
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	touch := func(rel string, at time.Time) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	want := old.Add(time.Hour)
	touch("src/a.go", want)
	newer := old.Add(48 * time.Hour)
	for _, skip := range []string{".git", "node_modules", ".gradle", "build", "dist", "target", ".dart_tool", "src/node_modules"} {
		touch(filepath.Join(skip, "x"), newer)
		if err := os.Chtimes(filepath.Join(dir, skip), old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"src", "."} {
		if err := os.Chtimes(filepath.Join(dir, d), old, old); err != nil {
			t.Fatal(err)
		}
	}
	got, ok := newestChange(dir, WalkLimit)
	if !ok || !got.Equal(want) {
		t.Fatalf("newest %s, %v; want %s", got, ok, want)
	}
	// The walk stops at its limit: with room for the root and src only, src/a.go is not seen.
	if got, ok := newestChange(dir, 2); !ok || !got.Equal(old) {
		t.Fatalf("limited walk: %s, %v", got, ok)
	}
	if WalkLimit != 20000 || WalkEvery != time.Minute || SampleEvery != 15*time.Second {
		t.Fatal("constants of SPEC §2")
	}
	if _, ok := newestChange(filepath.Join(dir, "missing"), WalkLimit); ok {
		t.Fatal("a missing worktree read")
	}
}

// --- through the launcher ---

const hungToolScript = `printf '%s\n' '{"type":"system","subtype":"init","session_id":"s"}' ` +
	`'{"type":"assistant","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"make test"}}]}}'; exec sleep 30`

// stallFixture is a fixture whose launcher samples sig and tells of every sample.
func stallFixture(t *testing.T, script string, sig *fakeSignals) (*fixture, chan struct{}) {
	f := newFixture(t, script)
	samples := make(chan struct{}, 1000)
	f.l.signals = func(*session) signals { return sig }
	f.l.sampled = func() { samples <- struct{}{} }
	return f, samples
}

func nextSample(t *testing.T, samples chan struct{}) {
	t.Helper()
	select {
	case <-samples:
	case <-time.After(waitLimit):
		t.Fatal("no sample")
	}
}

func TestLaunchStallStopsWithLastTool(t *testing.T) {
	sig := &fakeSignals{newest: t0, head: "c0"}
	f, _ := stallFixture(t, hungToolScript, sig)
	s := f.start(core.SessionSpec{IdleTimeout: 15 * time.Minute, Timeout: 4 * time.Hour})
	until(t, func() bool { return len(f.rec.of(core.EvToolStarted)) == 1 })
	if p, ok := ProgressOf(s); !ok || p.Kind != core.ProgressOutput {
		t.Fatalf("progress %+v %v", p, ok)
	}
	f.waiters(3) // the ceiling, its warning and the first sample
	f.clock.Advance(15 * time.Minute)
	f.term()
	r := f.wait(s)
	want := "stalled: no output, no CPU and no file change for 15m (last tool: Bash: make test)"
	if r.Timeout != "stall" || r.Error != want {
		t.Fatalf("result = %+v", r)
	}
	var xd core.SessionExitedData
	if ex := f.rec.of(core.EvSessionExited); len(ex) != 1 || ex[0].Decode(&xd) != nil || xd.StallReason != want ||
		xd.Timeout != "stall" {
		t.Fatalf("session.exited = %+v", xd)
	}
}

func TestLaunchBusySilentSessionRunsAnHour(t *testing.T) {
	sig := &fakeSignals{newest: t0, head: "c0"}
	f, samples := stallFixture(t, `exec sleep 30`, sig)
	sig.cpuFn = func() time.Duration { return f.clock.Since(t0) / 10 } // 10% of one core
	s := f.start(core.SessionSpec{IdleTimeout: 15 * time.Minute, Timeout: 4 * time.Hour})
	f.waiters(3)
	for i := 0; i < int(time.Hour/SampleEvery); i++ {
		f.clock.Advance(SampleEvery)
		nextSample(t, samples)
	}
	select {
	case <-f.terms:
		t.Fatal("a busy session was stopped")
	default:
	}
	if p, _ := ProgressOf(s); p.Kind != core.ProgressCPU || !p.At.Equal(t0.Add(time.Hour)) {
		t.Fatalf("progress %+v", p)
	}
	s.Stop(time.Second)
	f.term()
	if r := f.wait(s); r.Timeout != "" {
		t.Fatalf("result = %+v", r)
	}
}

func TestLaunchCeilingWarnsThenStops(t *testing.T) {
	sig := &fakeSignals{newest: t0, head: "c0"}
	f, samples := stallFixture(t, `exec sleep 30`, sig)
	sig.cpuFn = func() time.Duration { return f.clock.Since(t0) / 2 }
	s := f.start(core.SessionSpec{IdleTimeout: 15 * time.Minute, Timeout: 4 * time.Hour})
	f.waiters(3)
	for el := time.Duration(0); el < 4*time.Hour; el += 10 * time.Minute {
		if el == 3*time.Hour+10*time.Minute {
			if n := len(f.rec.of(core.EvWarning)); n != 0 {
				t.Fatalf("%d warnings before 80%%", n)
			}
		}
		f.clock.Advance(10 * time.Minute)
		if el+10*time.Minute < 4*time.Hour {
			nextSample(t, samples)
		}
		if el == 3*time.Hour+10*time.Minute {
			until(t, func() bool { return len(f.rec.of(core.EvWarning)) == 1 })
		}
	}
	f.term()
	r := f.wait(s)
	if r.Timeout != "ceiling" || r.Error != "ceiling: ran 4h" {
		t.Fatalf("result = %+v", r)
	}
	ws := f.rec.of(core.EvWarning)
	var wd core.WarningData
	if len(ws) != 1 || ws[0].Decode(&wd) != nil || !ws[0].Time.Equal(t0.Add(3*time.Hour+20*time.Minute)) ||
		!strings.Contains(wd.Text, "has run 3h12m, 80% of its ceiling run.timeout 4h") {
		b, _ := json.Marshal(ws)
		t.Fatalf("warnings %s", b)
	}
	var xd core.SessionExitedData
	if ex := f.rec.of(core.EvSessionExited); len(ex) != 1 || ex[0].Decode(&xd) != nil || xd.StallReason != "ceiling: ran 4h" {
		t.Fatalf("session.exited = %+v", xd)
	}
}

func TestSampleEvery(t *testing.T) {
	for stall, want := range map[time.Duration]time.Duration{15 * time.Minute: 15 * time.Second, time.Minute: 15 * time.Second,
		2 * time.Second: 500 * time.Millisecond, 0: 15 * time.Second} {
		if got := sampleEvery(stall); got != want {
			t.Errorf("%s: %s, want %s", stall, got, want)
		}
	}
}

func TestWalkEvery(t *testing.T) {
	for stall, want := range map[time.Duration]time.Duration{15 * time.Minute: time.Minute, time.Minute: time.Minute,
		6 * time.Second: 3 * time.Second, 0: time.Minute} {
		if got := walkEvery(stall); got != want {
			t.Errorf("%s: %s, want %s", stall, got, want)
		}
	}
}

func TestProgressOfOtherSession(t *testing.T) {
	if _, ok := ProgressOf(nil); ok {
		t.Fatal("nil session has progress")
	}
}
