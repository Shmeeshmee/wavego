package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// textSetup seeds a home, points the text commands at it and fixes their seams.
func textSetup(t *testing.T) (home string, ids []string) {
	t.Helper()
	home = t.TempDir()
	ids = storetest.Seed(t, home)
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("DISPLAY", "")
	oldNow, oldEvery, oldFollow, oldClip, oldRepo, oldClear := textNow, textEvery, textFollowEvery, textClipboard, textRepo, clearScreen
	textNow = func() time.Time { return storetest.Start.Add(9*24*time.Hour + time.Hour) }
	textEvery, textFollowEvery = time.Millisecond, time.Millisecond
	textClipboard = report.Clipboard{LookPath: func(string) (string, error) { return "/bin/true", nil },
		Pipe: func(string, string, ...string) error { t.Error("the clipboard was used without a display"); return nil }}
	textRepo = func() string { return "" }
	clearScreen = "<clear>"
	oldQueue := textQueue
	textQueue = func() (core.Queue, error) { return pausedQueue{}, nil }
	t.Cleanup(func() {
		textNow, textEvery, textFollowEvery, textClipboard, textRepo, clearScreen = oldNow, oldEvery, oldFollow, oldClip, oldRepo, oldClear
		textQueue = oldQueue
	})
	return home, ids
}

// pausedQueue is a queue that is paused while pauseUntil is set; only Paused and Close are used.
type pausedQueue struct{ core.Queue }

var pauseUntil time.Time

func (pausedQueue) Paused() (time.Time, string, bool) {
	return pauseUntil, "rate limit", !pauseUntil.IsZero()
}
func (pausedQueue) Close() error { return nil }

func textRun(args ...string) (string, string, int) {
	var o, e bytes.Buffer
	code := Main("test", args, &o, &e)
	return o.String(), e.String(), code
}

func TestStatusCommand(t *testing.T) {
	_, ids := textSetup(t)

	out, errOut, code := textRun("status", ids[0])
	if code != 0 || !strings.Contains(out, "run "+ids[0]) || !strings.Contains(out, "status finished") {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	// By plan folder.
	out, _, code = textRun("status", "docs/a2")
	if code != 0 || !strings.Contains(out, "run "+ids[1]) {
		t.Fatalf("by plan: exit %d\n%s", code, out)
	}
	// No argument: the runs still going.
	out, _, code = textRun("status")
	if code != 0 || !strings.Contains(out, "run "+ids[3]) || strings.Contains(out, ids[0]) {
		t.Fatalf("active: exit %d\n%s", code, out)
	}
	out, _, _ = textRun("status", "--json")
	var docs []report.StatusDoc
	if err := json.Unmarshal([]byte(out), &docs); err != nil || len(docs) != 1 || docs[0].ID != ids[3] {
		t.Fatalf("active json: %v\n%s", err, out)
	}
	out, _, _ = textRun("status", ids[2], "--json")
	var doc report.StatusDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.ID != ids[2] || doc.Status != core.RunFinished {
		t.Fatalf("json: %v\n%s", err, out)
	}
	out, _, _ = textRun("status", "--all")
	for _, id := range ids {
		if !strings.Contains(out, id) {
			t.Fatalf("--all lacks %s\n%s", id, out)
		}
	}
	out, _, _ = textRun("status", "--all", "--json")
	var rows []report.RunDoc
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("--all --json: %v\n%s", err, out)
	}
	if _, errOut, code := textRun("status", "nothing-like-this"); code == 0 || !strings.Contains(errOut, "neither a run id nor a plan") {
		t.Fatalf("unknown: exit %d %s", code, errOut)
	}
	// --watch on a finished run draws once and returns.
	out, _, code = textRun("status", ids[0], "--watch")
	if code != 0 || strings.Count(out, "<clear>") != 1 {
		t.Fatalf("watch: exit %d\n%s", code, out)
	}
}

func TestStatusWatchUntilEnd(t *testing.T) {
	home, ids := textSetup(t)
	done := make(chan string)
	go func() {
		out, _, _ := textRun("status", ids[3], "--watch")
		done <- out
	}()
	time.Sleep(20 * time.Millisecond)
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.OpenRun(ids[3])
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Emit(core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunInterrupted})); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-done:
		if strings.Count(out, "<clear>") < 2 || !strings.Contains(out, "status interrupted") {
			t.Fatalf("watch:\n%s", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("--watch did not stop when the run ended")
	}
}

func TestReportCommand(t *testing.T) {
	home, ids := textSetup(t)
	out, errOut, code := textRun("report", ids[0], "--mark-read")
	if code != 0 || !strings.Contains(out, "# Run report: "+ids[0]) || !strings.Contains(out, "## Totals per model") {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "clipboard: skipped, no display") || !strings.Contains(errOut, "marked "+ids[0]+" read") {
		t.Fatalf("stderr: %s", errOut)
	}
	if m, _ := filepath.Glob(filepath.Join(home, "projects", "*", "runs", ids[0], report.FileName)); len(m) != 1 {
		t.Fatal("RUN-REPORT.md not written")
	}
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	unread, _ := st.Runs(core.RunFilter{Unread: true})
	st.Close()
	for _, r := range unread {
		if r.ID == ids[0] {
			t.Fatal("--mark-read did not mark the run read")
		}
	}
	// No argument: the newest run.
	out, _, code = textRun("report")
	if code != 0 || !strings.Contains(out, "# Run report: "+ids[3]) || !strings.Contains(out, "--watch`") {
		t.Fatalf("newest: exit %d\n%s", code, out)
	}
	// With a display the clipboard is used.
	var copied string
	textClipboard = report.Clipboard{Getenv: func(k string) string { return map[string]string{"DISPLAY": ":0"}[k] },
		LookPath: func(string) (string, error) { return "/usr/bin/xclip", nil },
		Pipe:     func(in, name string, _ ...string) error { copied = in; return nil }}
	out, errOut, _ = textRun("report", ids[1])
	if copied != out || !strings.Contains(errOut, "copied with xclip") {
		t.Fatalf("copy: %q\n%s", errOut, copied)
	}
}

func TestTraceCommand(t *testing.T) {
	_, ids := textSetup(t)
	out, errOut, code := textRun("trace", ids[0], "--package", "1.2")
	if code != 0 || !strings.Contains(out, "Edit") || strings.Contains(out, "Bash") || !strings.Contains(out, "run "+ids[0]) {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if _, errOut, code := textRun("trace", ids[0], "--package", "7.7"); code == 0 || !strings.Contains(errOut, "no package 7.7") {
		t.Fatalf("exit %d %s", code, errOut)
	}
}

func TestLogsCommand(t *testing.T) {
	home, ids := textSetup(t)
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := st.OpenRun(ids[0])
	st.Close()
	stream := `{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hmm"},{"type":"tool_use","id":"x","name":"Bash","input":{"command":"make check"}}]}}` + "\n"
	for _, dir := range []string{filepath.Join(r.Dir(), "packages", "1.1"), filepath.Join(r.Dir(), "batches", "1")} {
		os.MkdirAll(dir, 0o755)
		if err := os.WriteFile(filepath.Join(dir, "stream.jsonl"), []byte(stream), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, errOut, code := textRun("logs", ids[0], "1.1")
	if code != 0 || out != "> Bash: make check\n" {
		t.Fatalf("exit %d %q %s", code, out, errOut)
	}
	out, _, code = textRun("logs", ids[0], "batch-1", "--raw")
	if code != 0 || out != stream {
		t.Fatalf("raw: exit %d %q", code, out)
	}
	// -f on a finished run prints what is there and returns.
	out, _, code = textRun("logs", ids[0], "1.1", "-f")
	if code != 0 || out != "> Bash: make check\n" {
		t.Fatalf("follow: exit %d %q", code, out)
	}
	if _, errOut, code := textRun("logs", ids[0], "9.9"); code != core.ExitUsage || !strings.Contains(errOut, "no package 9.9") {
		t.Fatalf("unknown package: exit %d %s", code, errOut)
	}
	if _, errOut, code := textRun("logs", ids[0], "1.2"); code == 0 || !strings.Contains(errOut, "no transcript yet") {
		t.Fatalf("no stream: exit %d %s", code, errOut)
	}
}

func TestStatusShowsPauseAndWaitingRuns(t *testing.T) {
	home, ids := textSetup(t)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	w, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/w2", Prefix: "w2", Feature: "feat/w2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Emit(core.NewEvent(core.EvRunWaiting, core.RunWaitingData{After: ids[3], Branch: "feat/w2"})); err != nil {
		t.Fatal(err)
	}

	// No pause: no pause line.
	out, _, code := textRun("status")
	if code != 0 || strings.Contains(out, "queue paused") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	pauseUntil = textNow().Add(10 * time.Minute)
	t.Cleanup(func() { pauseUntil = time.Time{} })

	// The runs still going, under the pause: the running one, then the waiting one under its own heading with
	// what it waits for (v2.3 SPEC §2).
	out, errOut, code := textRun("status")
	head := strings.Index(out, "waiting runs (1; each starts when the run it waits for has finished):")
	if code != 0 || !strings.HasPrefix(out, "queue paused until ") || !strings.Contains(out, "rate limit") ||
		!strings.Contains(out, "run "+ids[3]) || head < strings.Index(out, "run "+ids[3]) ||
		!regexp.MustCompile(`(?m)^`+w.ID()+` +`+storetest.ProjectA+` +docs/w2 +`+ids[3]+` +feat/w2 `).MatchString(out[head:]) {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	// --all names what the waiting run waits for.
	out, _, _ = textRun("status", "--all")
	if !strings.Contains(out, "queue paused until ") || !strings.Contains(out, "waiting for "+ids[3]) {
		t.Fatalf("--all:\n%s", out)
	}
	out, _, _ = textRun("status", "--all", "--json")
	var docs []report.RunDoc
	if err := json.Unmarshal([]byte(out), &docs); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	found := false
	for _, d := range docs {
		found = found || d.ID == w.ID() && d.Status == core.RunWaiting && d.After == ids[3]
	}
	if !found {
		t.Fatalf("--all --json lacks the waiting run:\n%s", out)
	}
	// One run, --json: the waiting run with what it waits for.
	out, _, _ = textRun("status", w.ID(), "--json")
	var doc report.StatusDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.After != ids[3] || doc.Branch != "feat/w2" {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestStatusRunEndedOnlyWhenSupervisorExited(t *testing.T) {
	home, _ := textSetup(t)
	alive := true
	old := report.Alive
	report.Alive = func(int, time.Time) bool { return alive }
	t.Cleanup(func() { report.Alive = old })
	st, err := store.OpenWith(home, store.Options{NoSync: true, Clock: core.NewFakeClock(textNow().Add(-time.Minute))})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/sv", Prefix: "sv", Feature: "feat/sv"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []core.Event{core.NewEvent(core.EvRunStarted, core.RunStartedData{Prefix: "sv", PID: os.Getpid()}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished})} {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	if out, _, _ := textRun("status"); !strings.Contains(out, "run "+r.ID()) {
		t.Fatalf("a finished run whose supervisor runs is not among the runs going:\n%s", out)
	}
	alive = false
	if out, _, _ := textRun("status"); strings.Contains(out, "run "+r.ID()) {
		t.Fatalf("a run whose supervisor exited is still going:\n%s", out)
	}
}

// TestReportSummary: --summary prints the short report, writes no RUN-REPORT.md and leaves the clipboard alone.
func TestReportSummary(t *testing.T) {
	home, ids := textSetup(t)
	textClipboard = report.Clipboard{Getenv: func(k string) string { return map[string]string{"DISPLAY": ":0"}[k] },
		LookPath: func(string) (string, error) { return "/usr/bin/xclip", nil },
		Pipe:     func(string, string, ...string) error { t.Error("--summary used the clipboard"); return nil }}
	out, errOut, code := textRun("report", ids[0], "--summary")
	if code != 0 || strings.Contains(out, "# Run report: ") || !strings.Contains(out, "Reports: ") {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if m, _ := filepath.Glob(filepath.Join(home, "projects", "*", "runs", ids[0], report.FileName)); len(m) != 0 {
		t.Fatal("--summary wrote RUN-REPORT.md")
	}
}
