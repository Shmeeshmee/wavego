package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/term"
)

// storeT is the store the forecast seam takes.
type storeT = store.Store

var updateWatch = flag.Bool("update-watch", false, "rewrite the golden files of watch in testdata")

var (
	watchStart = time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	watchNow   = watchStart.Add(75 * time.Minute)
)

// toolEvent is a tool.started or tool.finished event of a package.
func toolEvent(t *testing.T, typ string, pkg core.PackageID, data any) core.Event {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return core.Event{Type: typ, Pkg: pkg, Data: b}
}

// activeSnap is a run in its second of three batches: two packages done and integrated, two running (each
// with a tool under way), one queued, one pending; with a forecast, and one session waiting in the queue.
func activeSnap(t *testing.T) watchSnap {
	u := func(in, out int64, cost float64) core.Usage {
		return core.Usage{Input: in, Output: out, CacheRead: 10 * in, CostUSD: cost}
	}
	done := func(id core.PackageID, d time.Duration, us core.Usage, peak int64) core.PkgState {
		return core.PkgState{ID: id, Status: core.PkgDone, Commit: "abcdef123456", StartedAt: watchStart, EndedAt: watchStart.Add(d),
			Session: core.SessionState{Model: "opus", Duration: d, Usage: us, PeakBytes: peak}}
	}
	v := &report.View{ID: "20260105-100000-demo", Started: watchStart, State: core.RunState{
		ID: "20260105-100000-demo", Project: "example-app", Prefix: "demo", Feature: "feat/demo", Status: core.RunRunning, Budget: 25,
		Batches: []core.BatchState{
			{N: 1, Status: "done", Head: "1234567890", Packages: []core.PkgState{
				done("1.1", 21*time.Minute, u(12000, 3400, 1.85), 3<<30),
				done("1.2", 34*time.Minute+5*time.Second, u(48000, 9100, 4.10), 5<<30),
			}, Integration: &core.SessionState{Model: "opus", Duration: 4 * time.Minute, Usage: u(5000, 800, 0.62), PeakBytes: 1 << 30}},
			{N: 2, Status: "running", Packages: []core.PkgState{
				{ID: "2.1", Status: core.PkgRunning, StartedAt: watchNow.Add(-12 * time.Minute), Session: core.SessionState{Usage: u(3000, 400, 0.31), PeakBytes: 2 << 30}},
				{ID: "2.2", Status: core.PkgRunning, StartedAt: watchNow.Add(-3 * time.Minute), Session: core.SessionState{Usage: u(800, 90, 0.05)}},
				{ID: "2.3", Status: core.PkgQueued},
			}},
			{N: 3, Status: "pending", Packages: []core.PkgState{{ID: "3.1", Status: core.PkgPending}}},
		}},
		Events: []core.Event{
			toolEvent(t, core.EvToolStarted, "2.1", core.ToolStartedData{ID: "a", Name: "Bash", Summary: "go test -short ./internal/sched/... ./internal/queue/... ./internal/land/..."}),
			toolEvent(t, core.EvToolStarted, "2.2", core.ToolStartedData{ID: "b", Name: "Read", Summary: "internal/core/state.go"}),
			toolEvent(t, core.EvToolFinished, "2.2", core.ToolFinishedData{ID: "b", OK: true}),
			toolEvent(t, core.EvToolStarted, "2.2", core.ToolStartedData{ID: "c", Name: "Edit", Summary: "internal/term/term.go"}),
		},
	}
	f := core.Forecast{Basis: 12, Remaining: 4, Finish: watchNow.Add(50 * time.Minute), FinishLow: watchNow.Add(35 * time.Minute),
		FinishHigh: watchNow.Add(80 * time.Minute), Cost: 11.4, CostLow: 9.8, CostHigh: 14.2}
	return watchSnap{Now: watchNow, Runs: []watchRun{{View: v, Forecast: &f}},
		Queue: watchQueueState{Waiting: []core.Lease{{ID: "l-2.3", State: "queued", EnqueuedAt: watchNow.Add(-3 * time.Minute),
			Reason:       "needs 4096M, 2150M free",
			LeaseRequest: core.LeaseRequest{RunID: "20260105-100000-demo", Project: "example-app", Pkg: "2.3", Kind: core.KindPackage}}}}}
}

// golden compares got with testdata/<name>, or rewrites it with -update-watch.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateWatch {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run the test with -update-watch to write it)", err)
	}
	if got != string(want) {
		t.Errorf("screen differs from %s:\n%s", path, got)
	}
}

// fits fails when a line of the screen is longer than width characters.
func fits(t *testing.T, screen string, width int) {
	t.Helper()
	for _, l := range strings.Split(screen, "\n") {
		if n := term.Width(l); n > width {
			t.Errorf("line of %d characters at width %d: %q", n, width, l)
		}
	}
}

// TestWatchScreenWidths: the screen of an active run at 200, 120 and 80 columns; the table drops columns from
// the right and no line is longer than the width.
func TestWatchScreenWidths(t *testing.T) {
	s := activeSnap(t)
	for _, c := range []struct {
		width int
		file  string
	}{{200, "watch-200.golden"}, {120, "watch-120.golden"}, {80, "watch-80.golden"}} {
		got := watchScreen(s, c.width, false)
		fits(t, got, c.width)
		golden(t, c.file, got)
		if strings.Contains(got, "\x1b") {
			t.Errorf("width %d: escape codes without colour", c.width)
		}
	}
	wide, narrow := watchScreen(s, 200, false), watchScreen(s, 80, false)
	for _, want := range []string{"MEMORY", "TOKENS", "go test -short ./internal/sched/... ./internal/queue/...", "Edit: internal/term/term.go",
		"batch 2 of 3", "cost $6.93 of $25.00 cap", "forecast: done about 12:05Z", "example-app 2.3 of run 20260105-100000-demo: needs 4096M"} {
		if !strings.Contains(wide, want) {
			t.Errorf("200 columns lack %q", want)
		}
	}
	if strings.Contains(narrow, "MEMORY") || strings.Contains(narrow, "TOKENS") || !strings.Contains(narrow, "TOOL") {
		t.Errorf("80 columns should drop MEMORY and TOKENS and keep TOOL:\n%s", narrow)
	}
	// The same snapshot gives the same bytes.
	if watchScreen(s, 120, true) != watchScreen(s, 120, true) {
		t.Error("the same screen twice differs")
	}
	coloured := watchScreen(s, 80, true)
	fits(t, coloured, 80)
	if !strings.Contains(coloured, term.Cyan+"running"+term.Reset) {
		t.Errorf("no colour on a running package:\n%s", coloured)
	}
	// Very narrow: still no line longer than the width.
	fits(t, watchScreen(s, 30, false), 30)
}

// TestWatchScreenWaiting: a waiting run shows its reason and the run it waits for, and no forecast.
func TestWatchScreenWaiting(t *testing.T) {
	v := &report.View{ID: "20260105-110000-other", Started: watchStart, State: core.RunState{
		ID: "20260105-110000-other", Project: "other-app", Prefix: "other", Feature: "feat/other", Status: core.RunWaiting,
		Reason: "waits for run 20260105-100000-demo to finish", After: "20260105-100000-demo", AfterBranch: "feat/other",
		Batches: []core.BatchState{{N: 1, Status: "pending", Packages: []core.PkgState{{ID: "1.1", Status: core.PkgPending}}}}}}
	got := watchScreen(watchSnap{Now: watchNow, Runs: []watchRun{{View: v}}}, 120, false)
	fits(t, got, 120)
	golden(t, "watch-waiting.golden", got)
	for _, want := range []string{"status waiting (waits for run 20260105-100000-demo to finish)",
		"waits for run 20260105-100000-demo, then branch feat/other", "forecast: none while the run waits", "queue: no session waits for memory."} {
		if !strings.Contains(got, want) {
			t.Errorf("waiting screen lacks %q:\n%s", want, got)
		}
	}
}

// TestWatchScreenNothing: with no run going or waiting the screen is one sentence.
func TestWatchScreenNothing(t *testing.T) {
	if got := watchScreen(watchSnap{Now: watchNow}, 80, true); got != noRunText {
		t.Errorf("empty screen = %q", got)
	}
}

func TestCurrentTools(t *testing.T) {
	evs := []core.Event{
		toolEvent(t, core.EvToolStarted, "1.1", core.ToolStartedData{ID: "a", Name: "Agent", Summary: "look\naround"}),
		toolEvent(t, core.EvToolStarted, "1.1", core.ToolStartedData{ID: "b", Name: "Grep", ParentTool: "a"}),
		toolEvent(t, core.EvToolFinished, "1.1", core.ToolFinishedData{ID: "b"}),
		toolEvent(t, core.EvToolStarted, "1.2", core.ToolStartedData{ID: "c", Name: "Bash"}),
		toolEvent(t, core.EvSessionExited, "1.2", struct{}{}),
	}
	got := currentTools(evs)
	if got["1.1"] != "Agent: look around" || got["1.2"] != "" {
		t.Errorf("currentTools = %q", got)
	}
}

// watchSetup is textSetup with the seams of watch fixed: no terminal, no forecast from history.
func watchSetup(t *testing.T) (string, []string) {
	home, ids := textSetup(t)
	oldLive, oldWidth, oldKeys, oldForecast := watchLive, watchWidth, watchKeys, watchForecast
	watchForecast = func(*storeT, string) (core.Forecast, error) {
		return core.Forecast{Reason: "no history in this test"}, nil
	}
	t.Cleanup(func() { watchLive, watchWidth, watchKeys, watchForecast = oldLive, oldWidth, oldKeys, oldForecast })
	return home, ids
}

// TestWatchOnceAndPiped: --once, and output that is not a terminal, print one plain snapshot of the run going.
func TestWatchOnceAndPiped(t *testing.T) {
	_, ids := watchSetup(t)
	for _, args := range [][]string{{"watch"}, {"watch", "--once"}, {"watch", ids[3], "--once"}} {
		out, errOut, code := textRun(args...)
		if code != 0 || strings.Contains(out, "\x1b") || !strings.Contains(out, "run "+ids[3]) ||
			!strings.Contains(out, "Bash: go test ./...") || strings.Count(out, "run "+ids[3]) != 1 {
			t.Fatalf("%v: exit %d\n%q%s", args, code, out, errOut)
		}
		fits(t, out, 80)
	}
	// A terminal with --once: still one plain snapshot.
	watchLive = func(io.Writer) bool { return true }
	out, _, code := textRun("watch", "--once")
	if code != 0 || strings.Contains(out, "\x1b") {
		t.Fatalf("--once on a terminal: exit %d %q", code, out)
	}
	if _, errOut, code := textRun("watch", "--every", "0s"); code == 0 || !strings.Contains(errOut, "more than 0s") {
		t.Errorf("--every 0s: exit %d %s", code, errOut)
	}
}

// TestWatchNoRun: with no run going, watch prints one sentence.
func TestWatchNoRun(t *testing.T) {
	watchSetup(t)
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	out, errOut, code := textRun("watch")
	if code != 0 || out != noRunText {
		t.Fatalf("exit %d %q %s", code, out, errOut)
	}
	// On a terminal too: the sentence, once, and the command ends without waiting for q.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	watchLive = func(io.Writer) bool { return true }
	watchKeys = func() io.Reader { return r }
	done := make(chan struct{})
	go func() { out, errOut, code = textRun("watch"); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("watch on a terminal with no run did not end")
	}
	if code != 0 || out != noRunText {
		t.Fatalf("on a terminal: exit %d %q %s", code, out, errOut)
	}
}

// frameWriter collects what the loop writes; at the second frame it types "q".
type frameWriter struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	keys *os.File
}

func (f *frameWriter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buf.Write(p)
	if bytes.Count(f.buf.Bytes(), []byte(term.ClearScreen)) == 2 && f.keys != nil {
		f.keys.Write([]byte("xq"))
		f.keys = nil
	}
	return len(p), nil
}

// liveWatch runs `wavego watch` as if on a terminal, with a pipe for the keyboard, until q.
func liveWatch(t *testing.T, args ...string) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	fw := &frameWriter{keys: w}
	watchLive = func(io.Writer) bool { return true }
	watchWidth = func(io.Writer) int { return 120 }
	watchKeys = func() io.Reader { return r }
	textEvery = time.Millisecond
	done := make(chan int)
	go func() {
		var e bytes.Buffer
		done <- Main("test", append([]string{"watch", "--every", "1ms"}, args...), fw, &e)
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("q did not end watch")
	}
	fw.mu.Lock()
	defer fw.mu.Unlock()
	return fw.buf.String()
}

// TestWatchRedrawAndQuit: on a terminal each redraw starts with the cursor-home and clear codes, the same
// screen gives the same bytes, and "q" on the keyboard ends it.
func TestWatchRedrawAndQuit(t *testing.T) {
	_, ids := watchSetup(t)
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm")
	out := liveWatch(t)
	frames := strings.Split(out, term.ClearScreen)
	if frames[0] != "" || len(frames) < 3 {
		t.Fatalf("want frames each after the clear codes, got %q", out)
	}
	for _, f := range frames[2:] {
		if f != frames[1] {
			t.Fatalf("the same screen gave other bytes:\n%q\n%q", frames[1], f)
		}
	}
	if !strings.Contains(frames[1], "run "+ids[3]) || !strings.Contains(frames[1], term.Reset) {
		t.Errorf("frame lacks the run or its colours: %q", frames[1])
	}
}

// TestWatchNoColor: NO_COLOR leaves out the colours, not the redraw.
func TestWatchNoColor(t *testing.T) {
	watchSetup(t)
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TERM", "xterm")
	out := liveWatch(t)
	if !strings.HasPrefix(out, term.ClearScreen) {
		t.Fatalf("no redraw: %q", out)
	}
	if rest := strings.ReplaceAll(out, term.ClearScreen, ""); strings.Contains(rest, "\x1b") {
		t.Errorf("colour with NO_COLOR: %q", rest)
	}
}

func TestHelpListsWatch(t *testing.T) {
	out, _, _ := run(t, "--help")
	if !strings.Contains(out, "\n  watch ") {
		t.Errorf("wavego --help lacks watch:\n%s", out)
	}
}

// TestWatchWritesNothing: watch reads a store it may not write: every folder and file read-only, it still
// shows the runs, and no file changes.
func TestWatchWritesNothing(t *testing.T) {
	home, ids := watchSetup(t)
	watchForecast = func(st *storeT, id string) (core.Forecast, error) { return st.Query().Forecast(id) }
	if err := os.WriteFile(filepath.Join(home, "queue.json"), []byte(`{"leases":[{"ID":"l-3.2","RunID":"`+ids[3]+
		`","Project":"beta","Pkg":"3.2","State":"queued","Reason":"needs 4096M"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	tree := func() string {
		var b strings.Builder
		filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			b.WriteString(p + " " + info.Mode().String() + " " + info.ModTime().String())
			if !d.IsDir() {
				data, _ := os.ReadFile(p)
				b.Write(data)
			}
			b.WriteString("\n")
			return nil
		})
		return b.String()
	}
	chmodTree(t, home, false)
	t.Cleanup(func() { chmodTree(t, home, true) })
	before := tree()
	for _, args := range [][]string{{"watch", "--once"}, {"watch", ids[3], "--once"}, {"watch", ids[0]}} {
		out, errOut, code := textRun(args...)
		if code != 0 || !strings.Contains(out, "run ") {
			t.Fatalf("%v on a read-only store: exit %d\n%s%s", args, code, out, errOut)
		}
		if args[1] == "--once" && !strings.Contains(out, "beta 3.2 of run "+ids[3]+": needs 4096M") {
			t.Errorf("the queue's reason is missing:\n%s", out)
		}
	}
	if after := tree(); after != before {
		t.Errorf("watch changed the store:\nbefore\n%s\nafter\n%s", before, after)
	}
}

// chmodTree makes every folder and file under root read-only, or writable again.
func chmodTree(t *testing.T, root string, writable bool) {
	t.Helper()
	var dirs []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, p)
			if writable {
				os.Chmod(p, 0o755)
			}
			return nil
		}
		mode := os.FileMode(0o444)
		if writable {
			mode = 0o644
		}
		os.Chmod(p, mode)
		return nil
	})
	if !writable {
		for i := len(dirs) - 1; i >= 0; i-- {
			os.Chmod(dirs[i], 0o555)
		}
	}
}
