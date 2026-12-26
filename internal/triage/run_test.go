package triage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// fakeRun is a run folder and its event log in memory; Emit appends.
type fakeRun struct {
	core.Run
	id, dir string
	mu      sync.Mutex
	evs     []core.Event
}

func (r *fakeRun) ID() string  { return r.id }
func (r *fakeRun) Dir() string { return r.dir }
func (r *fakeRun) Emit(e core.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.evs = append(r.evs, e)
	return nil
}
func (r *fakeRun) Events() ([]core.Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]core.Event(nil), r.evs...), nil
}

type fakeStore struct {
	core.Store
	run *fakeRun
}

func (s fakeStore) OpenRun(id string) (core.Run, error) {
	if id != s.run.id {
		return nil, fmt.Errorf("no run %s", id)
	}
	return s.run, nil
}

// fakeRepo is the run checkout (the main checkout too, unless main is set): changed says whether the session
// left a file behind. Any other call of core.Repo panics, so a test also proves nothing is restored.
type fakeRepo struct {
	core.Repo
	root    string
	main    string
	mu      sync.Mutex
	changed bool
}

func (r *fakeRepo) Root() string { return r.root }
func (r *fakeRepo) MainCheckout() string {
	if r.main != "" {
		return r.main
	}
	return r.root
}
func (r *fakeRepo) Head(string) (string, error) { return "abc1234", nil }
func (r *fakeRepo) Branch() (string, error)     { return "feat/demo", nil }
func (r *fakeRepo) Dirty(string) ([]string, []string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.changed {
		return []string{"internal/x/x.go"}, []string{"notes.txt", "stray.log"}, nil
	}
	return nil, []string{"notes.txt"}, nil
}

type fakeQueue struct {
	core.Queue
	mu       sync.Mutex
	req      []core.LeaseRequest
	released int
	waits    int // TryAdmit says no this many times first
}

func (q *fakeQueue) Estimate(project, kind, class string, fixed int64) int64 { return 2 << 30 }
func (q *fakeQueue) Enqueue(r core.LeaseRequest) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.req = append(q.req, r)
	return "lease-1", nil
}
func (q *fakeQueue) TryAdmit(string) (bool, string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.waits > 0 {
		q.waits--
		return false, "waiting for memory", nil
	}
	return true, "", nil
}
func (q *fakeQueue) Release(string, int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.released++
	return nil
}

// call is what the fake session was started with.
type call struct {
	dir      string
	argv     []string
	env      []string
	deadline time.Duration
}

const runID = "demo-20261208-120000"

const diagnosis = `## Cause

The test TestExport fails because export.go writes the header twice (internal/export/export.go:42): the
check log says "--- FAIL: TestExport".

## Kind

code error

## Next step

Fix this first: remove the second header write.
Delete line 42 of internal/export/export.go, then resume.

## Confidence

high
`

type world struct {
	t     *testing.T
	run   *fakeRun
	repo  *fakeRepo
	queue *fakeQueue
	calls []call
	d     Deps
}

// newWorld is a run that stopped on package 1.2 with a report, a stream, a failing check and a plan.
func newWorld(t *testing.T) *world {
	t.Helper()
	t.Setenv("WAVEGO_HOME", t.TempDir())
	t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	dir := filepath.Join(t.TempDir(), "runs", runID)
	root := t.TempDir()
	w := &world{t: t, run: &fakeRun{id: runID, dir: dir}, repo: &fakeRepo{root: root}, queue: &fakeQueue{}}
	ev := func(typ string, batch int, pkg core.PackageID, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = batch, pkg
		_ = w.run.Emit(e)
	}
	ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: runID, Project: "example-app", Repo: root, Plan: "docs/demo",
		Prefix: "demo", Feature: "feat/demo", Max: 2, Batches: [][]core.PackageID{{"1.1", "1.2"}}})
	ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}})
	ev(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111111111"})
	ev(core.EvCheckFinished, 1, "1.2", core.CheckFinishedData{Name: "go test", OK: false, Exit: 1,
		Log: filepath.Join(dir, "packages", "1.2", "checks", "1-go-test.log")})
	ev(core.EvPkgFinalized, 1, "1.2", core.PkgFinalizedData{Verdict: core.VerdictFailed, Stage: core.StageVerify,
		Reason: "go test failed"})
	ev(core.EvWarning, 0, "", core.WarningData{Text: "a warning of the run"})
	ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "1.2 failed"})

	write(t, filepath.Join(dir, "packages", "1.1", "report.md"), "PACKAGE: 1.1 First\nSTATUS: done\n")
	write(t, filepath.Join(dir, "packages", "1.2", "report.md"), "PACKAGE: 1.2 Export\nSTATUS: stopped\nSTOP REASON: go test fails\n")
	write(t, filepath.Join(dir, "packages", "1.2", "checks", "1-go-test.log"), "=== RUN TestExport\n--- FAIL: TestExport\nFAIL\n")
	var stream strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&stream, `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"m%d","content":[{"type":"text","text":"step %d"}]}}`+"\n", i, i)
	}
	stream.WriteString(`{"type":"result","is_error":false,"result":"stopped: go test fails","total_cost_usd":1.5}` + "\n")
	write(t, filepath.Join(dir, "packages", "1.2", "stream.jsonl"), stream.String())
	write(t, filepath.Join(root, "docs", "demo", "IMPLEMENTATION_PLAN.md"),
		"# Plan\n\n### 1.1 First\n\nDo the first.\n\n### 1.2 Export\n\nAdd the export of the table.\n\n### 1.3 Third\n\nLater.\n")

	cfg := config.Default()
	cfg.Home = t.TempDir()
	cfg.Claude = "/usr/local/bin/claude-for-tests"
	cfg.Run.Model, cfg.Run.Effort = "claude-opus-5-5", "medium"
	w.d = Deps{Cfg: cfg, Repo: w.repo, Store: fakeStore{run: w.run}, Queue: w.queue, Clock: core.RealClock{}}
	return w
}

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// session sets the fake session: lines are its stream; it records how it was started.
func (w *world) session(lines ...string) {
	w.d.Exec = func(ctx context.Context, dir string, argv, env []string, line func([]byte)) (int, string, error) {
		c := call{dir: dir, argv: argv, env: env}
		if dl, ok := ctx.Deadline(); ok {
			c.deadline = time.Until(dl)
		}
		w.calls = append(w.calls, c)
		for _, l := range lines {
			if ctx.Err() != nil {
				return -1, "", nil
			}
			line([]byte(l + "\n"))
		}
		return 0, "", nil
	}
}

func resultLine(text string, cost float64) string {
	b, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": text, "total_cost_usd": cost,
		"num_turns": 3})
	return string(b)
}

func assistant(id string) string {
	return `{"type":"assistant","parent_tool_use_id":null,"message":{"id":"` + id + `","content":[{"type":"text","text":"looking"}]}}`
}

// events returns the run's events of the given types after the run's own.
func (w *world) events(types ...string) []core.Event {
	evs, _ := w.run.Events()
	var out []core.Event
	for _, e := range evs {
		for _, t := range types {
			if e.Type == t {
				out = append(out, e)
			}
		}
	}
	return out
}

func (w *world) warnings() []string {
	var out []string
	for _, e := range w.events(core.EvWarning) {
		var d core.WarningData
		_ = e.Decode(&d)
		out = append(out, d.Text)
	}
	return out
}

func (w *world) finished() core.TriageFinishedData {
	w.t.Helper()
	evs := w.events(core.EvTriageFinished)
	if len(evs) != 1 {
		w.t.Fatalf("%d triage.finished events", len(evs))
	}
	var d core.TriageFinishedData
	if err := evs[0].Decode(&d); err != nil {
		w.t.Fatal(err)
	}
	return d
}

// TestRunWritesTheDiagnosis: one session in the main checkout, under the queue as kind triage, with the
// timeout; triage.md written; the two events with the cost; the state folded from them.
func TestRunWritesTheDiagnosis(t *testing.T) {
	w := newWorld(t)
	w.d.Cfg.Triage = config.Triage{Mode: "on", Timeout: 7 * time.Minute, MaxTurns: 25}
	w.session(assistant("a1"), assistant("a2"), resultLine(diagnosis, 0.42))
	res, err := Run(context.Background(), w.d, runID)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Finished || res.Kind != KindCode || res.Confidence != "high" || res.Cost != 0.42 ||
		!strings.Contains(res.Cause, "export.go:42") || !strings.HasPrefix(res.Next, "Fix this first") {
		t.Fatalf("result %+v", res)
	}
	if len(w.calls) != 1 {
		t.Fatalf("%d sessions", len(w.calls))
	}
	c := w.calls[0]
	if c.dir != w.repo.root {
		t.Errorf("started in %s, want the main checkout %s", c.dir, w.repo.root)
	}
	if want := "WAVEGO_CONFIG=" + filepath.Join(w.run.dir, "config.toml"); !slices.Contains(c.env, want) {
		t.Errorf("env %q, want %s: its own copy of the settings", c.env, want)
	}
	if c.deadline <= 6*time.Minute || c.deadline > 7*time.Minute {
		t.Errorf("deadline in %s, want the 7m timeout", c.deadline)
	}
	md, err := os.ReadFile(filepath.Join(w.run.dir, core.TriageFile))
	if err != nil || !strings.Contains(string(md), "## Kind\n\ncode error") {
		t.Fatalf("triage.md: %v\n%s", err, md)
	}
	if b, err := os.ReadFile(filepath.Join(w.run.dir, StreamFile)); err != nil || strings.Count(string(b), "\n") != 3 {
		t.Errorf("stream: %v %q", err, b)
	}

	started := w.events(core.EvTriageStarted)
	var sd core.TriageStartedData
	if len(started) != 1 || started[0].Decode(&sd) != nil || len(sd.Session) != 36 {
		t.Fatalf("triage.started %+v", started)
	}
	if !contains(c.argv, sd.Session) {
		t.Errorf("the session id %s is not on the command line %q", sd.Session, c.argv)
	}
	want := core.TriageFinishedData{Kind: KindCode, Next: "Fix this first: remove the second header write.",
		Confidence: "high", Finished: true, CostUSD: 0.42}
	if got := w.finished(); got != want {
		t.Fatalf("triage.finished %+v, want %+v", got, want)
	}
	evs, _ := w.run.Events()
	st := core.Fold(evs)
	if st.Triage == nil || !st.Triage.Done || !st.Triage.Finished || st.Triage.CostUSD != 0.42 || st.Triage.Session != sd.Session {
		t.Fatalf("state %+v", st.Triage)
	}

	// The queue: one lease of kind triage, given back.
	if len(w.queue.req) != 1 || w.queue.req[0].Kind != core.KindTriage || w.queue.req[0].RunID != runID ||
		w.queue.released != 1 {
		t.Fatalf("queue %+v, released %d", w.queue.req, w.queue.released)
	}
	if ws := w.warnings(); len(ws) != 1 || ws[0] != "a warning of the run" {
		t.Fatalf("warnings %q", ws)
	}
}

// TestSessionFlagsReadOnly: the recorded command line allows reading only, with flags all in the captured
// help of docs/CLAUDE_CLI.md, and none of the package sessions' auto mode.
func TestSessionFlagsReadOnly(t *testing.T) {
	w := newWorld(t)
	w.session(resultLine(diagnosis, 0.1))
	if _, err := Run(context.Background(), w.d, runID); err != nil {
		t.Fatal(err)
	}
	argv := w.calls[0].argv
	if argv[0] != "/usr/local/bin/claude-for-tests" {
		t.Errorf("command %q", argv[0])
	}
	help, err := os.ReadFile(filepath.Join("..", "..", "testdata", "claude-cli", "claude-help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range argv[1:] {
		if strings.HasPrefix(a, "-") && !strings.Contains(string(help), a+" ") && !strings.Contains(string(help), a+",") {
			t.Errorf("flag %s is not in the captured help", a)
		}
	}
	for _, pair := range [][2]string{{"--permission-mode", "plan"}, {"--permission-prompts", "none"},
		{"--tools", "Read,Grep,Glob"}, {"--allowedTools", "Read,Grep,Glob"}, {"--output-format", "stream-json"},
		{"--model", "claude-opus-5-5"}, {"--effort", "medium"}, {"--add-dir", w.run.dir}, {"--name", "wavego-triage"}} {
		if i := index(argv, pair[0]); i < 0 || i+1 >= len(argv) || argv[i+1] != pair[1] {
			t.Errorf("%s %s missing from %q", pair[0], pair[1], argv)
		}
	}
	for _, flag := range []string{"-p", "--verbose", "--strict-mcp-config", "--session-id"} {
		if !contains(argv, flag) {
			t.Errorf("%s missing from %q", flag, argv)
		}
	}
	for _, bad := range []string{"auto", "bypassPermissions", "acceptEdits", "--dangerously-skip-permissions", "Bash", "Edit", "Write"} {
		for _, a := range argv[1 : len(argv)-1] {
			if a == bad || strings.Contains(a, bad+",") || strings.HasSuffix(a, ","+bad) {
				t.Errorf("%q on the command line %q", bad, argv)
			}
		}
	}
	prompt := argv[len(argv)-1]
	if !strings.Contains(prompt, filepath.Join(w.run.dir, BriefFile)) || !strings.Contains(prompt, "only") {
		t.Errorf("prompt %q", prompt)
	}
	b, err := os.ReadFile(filepath.Join(w.run.dir, BriefFile))
	if err != nil || !strings.Contains(string(b), "you may only read") || !strings.Contains(string(b), "at most 25 turns and 10 minutes") {
		t.Fatalf("brief: %v\n%s", err, b)
	}
}

// TestTurnLimitStopsTheSession: past max_turns the session's context ends; triage did not finish.
func TestTurnLimitStopsTheSession(t *testing.T) {
	w := newWorld(t)
	w.d.Cfg.Triage.MaxTurns = 3
	var lines []string
	for i := 0; i < 30; i++ {
		lines = append(lines, assistant(fmt.Sprintf("m%d", i)))
		// Two lines of one message are one turn; a subagent's are none.
		lines = append(lines, assistant(fmt.Sprintf("m%d", i)),
			`{"type":"assistant","parent_tool_use_id":"toolu_1","message":{"id":"sub`+fmt.Sprint(i)+`"}}`)
	}
	lines = append(lines, resultLine(diagnosis, 2))
	w.session(lines...)
	res, err := Run(context.Background(), w.d, runID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Finished {
		t.Fatalf("finished past the turn limit: %+v", res)
	}
	b, _ := os.ReadFile(filepath.Join(w.run.dir, StreamFile))
	if n := strings.Count(string(b), "\n"); n > 12 {
		t.Errorf("the session went on for %d lines after the limit", n)
	}
	if d := w.finished(); d.Finished || d.Kind != "" {
		t.Fatalf("triage.finished %+v", d)
	}
	if ws := w.warnings(); !containsText(ws, "triage did not finish: it reached its limit of 3 turns") {
		t.Fatalf("warnings %q", ws)
	}
	if _, err := os.Stat(filepath.Join(w.run.dir, core.TriageFile)); !os.IsNotExist(err) {
		t.Errorf("triage.md written: %v", err)
	}
}

// TestTimeoutEndsTheSession: a session that does not end in triage.timeout is stopped.
func TestTimeoutEndsTheSession(t *testing.T) {
	w := newWorld(t)
	w.d.Cfg.Triage.Timeout = 50 * time.Millisecond
	w.d.Exec = func(ctx context.Context, dir string, argv, env []string, line func([]byte)) (int, string, error) {
		<-ctx.Done()
		return -1, "", nil
	}
	res, err := Run(context.Background(), w.d, runID)
	if err != nil || res.Finished {
		t.Fatalf("%+v %v", res, err)
	}
	if ws := w.warnings(); !containsText(ws, "triage did not finish: it ran past its time limit of 50ms") {
		t.Fatalf("warnings %q", ws)
	}
}

// TestSessionThatWritesNothing: Finished false, no triage.md (an earlier one removed), the warning.
func TestSessionThatWritesNothing(t *testing.T) {
	for name, lines := range map[string][]string{
		"no result":    {assistant("a1")},
		"empty result": {resultLine("", 0.05)},
		"no cause":     {resultLine("## Kind\n\ncode error\n", 0.05)},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			write(t, filepath.Join(w.run.dir, core.TriageFile), diagnosis) // of an earlier end
			w.session(lines...)
			res, err := Run(context.Background(), w.d, runID)
			if err != nil || res.Finished {
				t.Fatalf("%+v %v", res, err)
			}
			d := w.finished()
			if d.Finished || d.Kind != "" || d.Next != "" {
				t.Fatalf("triage.finished %+v", d)
			}
			if _, err := os.Stat(filepath.Join(w.run.dir, core.TriageFile)); !os.IsNotExist(err) {
				t.Errorf("triage.md left: %v", err)
			}
			if ws := w.warnings(); !containsText(ws, "triage did not finish: ") {
				t.Fatalf("warnings %q", ws)
			}
			evs, _ := w.run.Events()
			if st := core.Fold(evs); st.Triage == nil || !st.Triage.Done || st.Triage.Finished {
				t.Fatalf("state %+v", st.Triage)
			}
		})
	}
}

// TestChangedCheckoutIsAWarning: paths changed by the session are named, and nothing is restored (any call
// to restore would panic on the fake repository).
func TestChangedCheckoutIsAWarning(t *testing.T) {
	w := newWorld(t)
	w.session(resultLine(diagnosis, 0.1))
	inner := w.d.Exec
	w.d.Exec = func(ctx context.Context, dir string, argv, env []string, line func([]byte)) (int, string, error) {
		w.repo.mu.Lock()
		w.repo.changed = true
		w.repo.mu.Unlock()
		return inner(ctx, dir, argv, env, line)
	}
	res, err := Run(context.Background(), w.d, runID)
	if err != nil || !res.Finished {
		t.Fatalf("%+v %v", res, err)
	}
	ws := w.warnings()
	if !containsText(ws, "triage changed the run checkout "+w.repo.root+", and wavego restored nothing: these paths changed: internal/x/x.go, stray.log") {
		t.Fatalf("warnings %q", ws)
	}
	if containsText(ws, "notes.txt") {
		t.Errorf("a path dirty before triage is named: %q", ws)
	}
}

// TestNoExecStartsNothing: without an Exec, Run writes no event and says why.
func TestNoExecStartsNothing(t *testing.T) {
	w := newWorld(t)
	n := len(w.events(core.EvWarning))
	_, err := Run(context.Background(), w.d, runID)
	if err == nil || len(w.events(core.EvTriageStarted, core.EvTriageFinished)) != 0 || len(w.events(core.EvWarning)) != n {
		t.Fatalf("err %v", err)
	}
}

// TestQueueWait: a session waits for its place; one that can never fit does not start.
func TestQueueWait(t *testing.T) {
	old := admitPoll
	admitPoll = time.Millisecond
	t.Cleanup(func() { admitPoll = old })
	w := newWorld(t)
	w.queue.waits = 3
	w.session(resultLine(diagnosis, 0.1))
	if res, err := Run(context.Background(), w.d, runID); err != nil || !res.Finished {
		t.Fatalf("%+v %v", res, err)
	}
}

// TestBriefOfTheRun: the brief holds the summary, the unfinished package's report, the last 200 lines of
// its log, the failing check's tail and its section of the plan, and not the finished package's report.
func TestBriefOfTheRun(t *testing.T) {
	w := newWorld(t)
	evs, _ := w.run.Events()
	st := core.Fold(evs)
	in := Gather(st, evs, w.run.dir, w.repo.root)
	in.Run, in.Repo = runID, w.repo.root
	in.BriefPath, in.OutPath = filepath.Join(w.run.dir, BriefFile), filepath.Join(w.run.dir, core.TriageFile)
	out, err := brief.Triage(in)
	if err != nil {
		t.Fatal(err)
	}
	b := out.Brief
	for _, want := range []string{"# The run's summary", "- Run: " + runID + ", stopped (1.2 failed)",
		"| 1 | 1.2 | failed | - | verify: go test failed |", "a warning of the run",
		"## Package 1.2 (failed, at verify: go test failed)", "STOP REASON: go test fails",
		"step 299", "the first 101 lines of the log are cut", "### Failing check `go test`", "--- FAIL: TestExport",
		"Add the export of the table."} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q", want)
		}
	}
	for _, not := range []string{"\nstep 99\n", "\nstep 100\n", "## Package 1.1", "PACKAGE: 1.1", "Do the first.", "Later."} {
		if strings.Contains(b, not) {
			t.Errorf("brief has %q", not)
		}
	}
}

func index(a []string, s string) int {
	for i, x := range a {
		if x == s {
			return i
		}
	}
	return -1
}

func contains(a []string, s string) bool { return index(a, s) >= 0 }

func containsText(a []string, s string) bool {
	for _, x := range a {
		if strings.Contains(x, s) {
			return true
		}
	}
	return false
}

// TestRunInTheRunCheckout (v2.11 SPEC R4): with a run checkout apart from the main checkout, the session starts
// in the run checkout, the brief names it, its guard reads it and the warning names it; the plan section is
// still read from the main checkout's plan folder.
func TestRunInTheRunCheckout(t *testing.T) {
	w := newWorld(t)
	main := w.repo.root
	work := t.TempDir()
	w.repo.root, w.repo.main = work, main
	w.session(resultLine(diagnosis, 0.1))
	inner := w.d.Exec
	w.d.Exec = func(ctx context.Context, dir string, argv, env []string, line func([]byte)) (int, string, error) {
		w.repo.mu.Lock()
		w.repo.changed = true
		w.repo.mu.Unlock()
		return inner(ctx, dir, argv, env, line)
	}
	res, err := Run(context.Background(), w.d, runID)
	if err != nil || !res.Finished {
		t.Fatalf("%+v %v", res, err)
	}
	if len(w.calls) != 1 || w.calls[0].dir != work {
		t.Fatalf("calls %+v, want one in the run checkout %s", w.calls, work)
	}
	b, err := os.ReadFile(filepath.Join(w.run.dir, BriefFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "- Checkout: `"+work+"`") || strings.Contains(string(b), "- Checkout: `"+main+"`") {
		t.Errorf("the brief does not name the run checkout %s:\n%s", work, b)
	}
	if !strings.Contains(string(b), "Add the export of the table.") {
		t.Errorf("the plan section was not read from the main checkout:\n%s", b)
	}
	if ws := w.warnings(); !containsText(ws, "triage changed the run checkout "+work+",") {
		t.Fatalf("warnings %q", ws)
	}
}
