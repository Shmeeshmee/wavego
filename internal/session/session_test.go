package session

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

const (
	sampleDir  = "../../testdata/claude-cli"
	sampleSID  = "3f6b2c1e-7a4d-4e8b-9c2f-5d1a0b7e6c94"
	agentCall  = "toolu_011FDxgL3pZDbvv7CfrcuTUS"
	agentID    = "a3c9e1f20b7d4a6e5"
	waitLimit  = 5 * time.Second
	pollPeriod = 5 * time.Millisecond
)

var t0 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

// recorder collects emitted events.
type recorder struct {
	mu sync.Mutex
	ev []core.Event
}

func (r *recorder) emit(e core.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ev = append(r.ev, e)
}

func (r *recorder) of(typ string) []core.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []core.Event
	for _, e := range r.ev {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

// parseSample feeds a sample file to a parser, the fake clock moving one second per line.
func parseSample(t *testing.T, name string) (*recorder, *parser, []string) {
	t.Helper()
	f, err := os.Open(filepath.Join(sampleDir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rec := &recorder{}
	clock := core.NewFakeClock(t0)
	var starts []string
	p := newParser(rec.emit, clock.Now, func(model, sid string) { starts = append(starts, model+" "+sid) })
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 {
			p.Line(b)
			clock.Advance(time.Second)
		}
		if err != nil {
			break
		}
	}
	return rec, p, starts
}

func TestStreamSample(t *testing.T) {
	rec, p, starts := parseSample(t, "stream-sample.jsonl")
	if len(starts) != 1 || starts[0] != "claude-opus-5-5 "+sampleSID {
		t.Fatalf("session starts = %q, want one with the model and session id", starts)
	}
	started := map[string]core.ToolStartedData{}
	var order []string
	for _, e := range rec.of(core.EvToolStarted) {
		var d core.ToolStartedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		started[d.ID] = d
		order = append(order, d.Name)
	}
	if got := strings.Join(order, ","); got != "Bash,Agent,Read,SubagentHandback" {
		t.Fatalf("tool calls = %s", got)
	}
	for _, d := range started {
		switch d.Name {
		case "Bash":
			if d.ParentTool != "" || d.Summary != "echo hello" {
				t.Errorf("Bash: %+v", d)
			}
		case "Agent":
			if d.ParentTool != "" || d.Summary == "" {
				t.Errorf("Agent: %+v", d)
			}
		default:
			if d.ParentTool != agentCall || d.AgentID != agentID {
				t.Errorf("%s: parent_tool %q agent_id %q, want the Agent call's", d.Name, d.ParentTool, d.AgentID)
			}
		}
	}
	fin := rec.of(core.EvToolFinished)
	if len(fin) != 4 {
		t.Fatalf("tool.finished = %d, want 4", len(fin))
	}
	for _, e := range fin {
		var d core.ToolFinishedData
		_ = e.Decode(&d)
		if _, ok := started[d.ID]; !ok || !d.OK || d.DurationMS <= 0 {
			t.Errorf("tool.finished %+v: want a known id, ok (no is_error is ok), a duration", d)
		}
		if started[d.ID].Name == "Agent" && d.DurationMS != 13000 {
			t.Errorf("Agent duration = %d ms, want 13000 (line 5 to line 18)", d.DurationMS)
		}
	}
	res := p.res
	want := core.Usage{Input: 8, Output: 414, CacheRead: 58894, CacheWrite: 50199, CostUSD: 0.2871904}
	u := res.Usage
	if u.Input != want.Input || u.Output != want.Output || u.CacheRead != want.CacheRead ||
		u.CacheWrite != want.CacheWrite || u.CostUSD != want.CostUSD || len(u.ByModel) != 1 {
		t.Fatalf("usage = %+v, want %+v (the modelUsage sum, total_cost_usd)", u, want)
	}
	if !res.Seen || res.IsError || res.Text != "hello plum" || res.Turns != 3 || res.TerminalReason != "completed" {
		t.Fatalf("result = %+v", res)
	}
}

func TestUsageSumsModels(t *testing.T) {
	p := newParser(func(core.Event) {}, time.Now, func(string, string) {})
	p.Line([]byte(`{"type":"result","is_error":false,"total_cost_usd":3,"usage":{"input_tokens":99},` +
		`"modelUsage":{"a":{"inputTokens":1,"outputTokens":2,"cacheReadInputTokens":3,"cacheCreationInputTokens":4,"costUSD":1},` +
		`"b":{"inputTokens":10,"outputTokens":20,"cacheReadInputTokens":30,"cacheCreationInputTokens":40,"costUSD":2}}}`))
	u := p.res.Usage
	if u.Input != 11 || u.Output != 22 || u.CacheRead != 33 || u.CacheWrite != 44 || u.CostUSD != 3 || u.ByModel["b"].Input != 10 {
		t.Fatalf("usage = %+v", u)
	}
}

func TestToolError(t *testing.T) {
	rec := &recorder{}
	p := newParser(rec.emit, time.Now, func(string, string) {})
	p.Line([]byte(`{"type":"assistant","parent_tool_use_id":null,"message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go vet\n  ./..."}}]}}`))
	p.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"x"}]}}`))
	p.Line([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Read","input":{"file_path":"a.txt"}}]}}`))
	p.Line([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"x"}]}}`))
	var oks []bool
	for _, e := range rec.of(core.EvToolFinished) {
		var d core.ToolFinishedData
		_ = e.Decode(&d)
		oks = append(oks, d.OK)
	}
	if len(oks) != 2 || oks[0] || !oks[1] {
		t.Fatalf("ok = %v, want [false true]", oks)
	}
	var d core.ToolStartedData
	_ = rec.of(core.EvToolStarted)[0].Decode(&d)
	if d.Summary != "go vet ./..." {
		t.Fatalf("summary = %q, want one line", d.Summary)
	}
}

func TestSummaryClipped(t *testing.T) {
	s := Summary("Bash", []byte(`{"command":"`+strings.Repeat("é", 300)+`"}`))
	if n := len([]rune(s)); n != 120 {
		t.Fatalf("summary has %d characters, want 120", n)
	}
}

func TestErrorSampleParse(t *testing.T) {
	_, p, starts := parseSample(t, "error-sample.jsonl")
	if len(starts) != 1 || !strings.HasPrefix(starts[0], "no-such-model-xyz ") {
		t.Fatalf("starts = %q", starts)
	}
	if !p.res.IsError || p.res.TerminalReason != "api_error" {
		t.Fatalf("result = %+v, want is_error", p.res)
	}
}

func TestResumeSampleParse(t *testing.T) {
	rec, p, starts := parseSample(t, "resume-sample.jsonl")
	if len(starts) != 1 || starts[0] != "claude-opus-5-5 "+sampleSID || p.res.SessionID != sampleSID || p.sid != sampleSID {
		t.Fatalf("starts = %q, result session %q", starts, p.res.SessionID)
	}
	if len(rec.of(core.EvToolStarted)) != 0 || p.res.Turns != 1 {
		t.Fatalf("resume: %d tools, %d turns", len(rec.of(core.EvToolStarted)), p.res.Turns)
	}
}

func TestArgsFresh(t *testing.T) {
	spec := core.SessionSpec{Name: "wgo1-1.6", Prompt: "do it", Settings: core.Settings{Model: "m", Effort: "high"},
		SessionID: "sid", AddDirs: []string{"/a", "/b"}}
	args, warns := Args(Installed, spec)
	got := strings.Join(args, " ")
	want := "-p --output-format stream-json --verbose --add-dir /a /b --permission-mode auto --permission-prompts none " +
		"--model m --effort high --session-id sid --name wgo1-1.6 do it"
	if got != want || len(warns) != 0 {
		t.Fatalf("args = %q\nwant   %q (warnings %v)", got, want, warns)
	}
}

func TestArgsResume(t *testing.T) {
	args, _ := Args(Installed, core.SessionSpec{Prompt: "again", SessionID: "new", ResumeID: "old"})
	got := strings.Join(args, " ")
	if !strings.Contains(got, "--resume old") || strings.Contains(got, "--session-id") || args[len(args)-1] != "again" {
		t.Fatalf("args = %q", got)
	}
	if !strings.Contains(got, "--verbose") {
		t.Fatalf("args = %q, no --verbose", got)
	}
}

func TestArgsNoEffort(t *testing.T) {
	args, warns := Args(CLI{Effort: false}, core.SessionSpec{Prompt: "x", Settings: core.Settings{Effort: "max"}})
	if strings.Contains(strings.Join(args, " "), "--effort") || len(warns) != 1 {
		t.Fatalf("args = %q, warnings %q", args, warns)
	}
}

func TestArgsStrictMCP(t *testing.T) {
	with, warns := Args(Installed, core.SessionSpec{Prompt: "p", StrictMCP: true})
	if !strings.Contains(strings.Join(with, " "), " --strict-mcp-config ") || len(warns) != 0 || with[len(with)-1] != "p" {
		t.Fatalf("StrictMCP: args = %q, warnings %q", with, warns)
	}
	without, _ := Args(Installed, core.SessionSpec{Prompt: "p"})
	if strings.Contains(strings.Join(without, " "), "strict-mcp") {
		t.Fatalf("no StrictMCP: args = %q", without)
	}
	none, warns := Args(CLI{Effort: true}, core.SessionSpec{Prompt: "p", StrictMCP: true})
	if strings.Contains(strings.Join(none, " "), "strict-mcp") || len(warns) != 1 {
		t.Fatalf("CLI without the flag: args = %q, warnings %q", none, warns)
	}
	help, err := os.ReadFile(filepath.Join(sampleDir, "claude-help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(help, []byte(Installed.StrictMCP+" ")) {
		t.Fatalf("%s is not in claude-help.txt", Installed.StrictMCP)
	}
}

// TestInstalledMatchesDocs keeps Installed and the flags Args uses in line with the captured CLI.
func TestInstalledMatchesDocs(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "CLAUDE_CLI.md"))
	if err != nil {
		t.Fatal(err)
	}
	help, err := os.ReadFile(filepath.Join(sampleDir, "claude-help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if hasEffort := bytes.Contains(doc, []byte("`--effort <level>`")); hasEffort != Installed.Effort {
		t.Fatalf("CLAUDE_CLI.md --effort = %v, Installed.Effort = %v", hasEffort, Installed.Effort)
	}
	args, _ := Args(Installed, core.SessionSpec{Name: "n", Prompt: "p", Settings: core.Settings{Model: "m", Effort: "low"},
		SessionID: "s", AddDirs: []string{"/d"}})
	resume, _ := Args(Installed, core.SessionSpec{Prompt: "p", ResumeID: "r", StrictMCP: true})
	for _, a := range append(args, resume...) {
		if strings.HasPrefix(a, "-") && !bytes.Contains(help, []byte(a)) {
			t.Errorf("flag %s is not in claude-help.txt", a)
		}
	}
}

func TestCapFor(t *testing.T) {
	if CapFor(2<<30) != 8<<30 || CapFor(8<<30) != 12<<30 {
		t.Fatal("CapFor: want max(1.5 × estimate, 8 GB)")
	}
	// Never below the estimate.
	for _, est := range []int64{0, 1, 2 << 30, 5 << 30, 6 << 30, 40 << 30} {
		if CapFor(est) < est || CapFor(est) < 8<<30 {
			t.Errorf("CapFor(%d) = %d", est, CapFor(est))
		}
	}
	for survive, want := range map[bool]string{
		false: "systemd-run --user --scope --quiet --collect --unit=u.scope -p MemoryMax=123 -p MemorySwapMax=0 -- claude -p",
		true:  "systemd-run --user --scope --quiet --collect --unit=u.scope -p MemoryMax=123 -p MemorySwapMax=0 -p OOMPolicy=continue -- claude -p",
	} {
		if argv := strings.Join(ScopeArgv("u.scope", 123, survive, []string{"claude", "-p"}), " "); argv != want {
			t.Errorf("survive %v: scope argv = %q", survive, argv)
		}
	}
}

// --- the launcher, with a shell stub for claude ---

type fixture struct {
	t     *testing.T
	dir   string
	clock *core.FakeClock
	l     *launcher
	rec   *recorder
	terms chan struct{}
}

func newFixture(t *testing.T, script string) *fixture {
	t.Helper()
	dir := t.TempDir()
	stub := filepath.Join(dir, "claude")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Home: filepath.Join(dir, "home"), Claude: stub,
		Run: config.Run{Model: "claude-opus-5-5", Effort: "low"}}
	f := &fixture{t: t, dir: dir, clock: core.NewFakeClock(t0), rec: &recorder{}, terms: make(chan struct{}, 4)}
	f.l = &launcher{cfg: cfg, clock: f.clock, cli: Installed, scopes: func() (bool, string) { return false, "no scopes in tests" },
		afterTerm: func() { f.terms <- struct{}{} }}
	return f
}

func (f *fixture) start(spec core.SessionSpec) core.Session {
	f.t.Helper()
	if spec.Prompt == "" {
		spec.Prompt = "brief"
	}
	spec.Kind = core.KindPackage
	spec.Dir = f.dir
	spec.StreamPath = filepath.Join(f.dir, "run", "stream.jsonl")
	spec.StderrPath = filepath.Join(f.dir, "run", "stderr.log")
	if spec.SessionID == "" && spec.ResumeID == "" {
		spec.SessionID = sampleSID
	}
	s, err := f.l.Start(context.Background(), spec, f.rec.emit)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fixture) wait(s core.Session) core.SessionResult {
	f.t.Helper()
	ch := make(chan core.SessionResult, 1)
	go func() { ch <- s.Wait() }()
	select {
	case r := <-ch:
		return r
	case <-time.After(waitLimit):
		s.Stop(0)
		f.t.Fatal("session did not end")
		return core.SessionResult{}
	}
}

// waiters waits until the fake clock has at least n timers.
func (f *fixture) waiters(n int) {
	f.t.Helper()
	until(f.t, func() bool { return f.clock.Waiters() >= n })
}

// streamed waits until the stub has written a line.
func (f *fixture) streamed() {
	f.t.Helper()
	until(f.t, func() bool {
		b, _ := os.ReadFile(filepath.Join(f.dir, "run", "stream.jsonl"))
		return len(b) > 0
	})
}

func (f *fixture) term() {
	f.t.Helper()
	select {
	case <-f.terms:
	case <-time.After(waitLimit):
		f.t.Fatal("no SIGTERM sent")
	}
}

func until(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitLimit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(pollPeriod)
	}
}

func sample(name string) string {
	p, _ := filepath.Abs(filepath.Join(sampleDir, name))
	return p
}

func TestLaunchSample(t *testing.T) {
	f := newFixture(t, `echo "$@" > args.txt; env > env.txt; echo '{"type":"mystery_line","session_id":"x"}'; cat `+sample("stream-sample.jsonl"))
	s := f.start(core.SessionSpec{Env: []string{"WAVEGO_PKG=1.6"}})
	r := f.wait(s)
	if r.Exit != 0 || r.Error != "" || r.FinalText != "hello plum" || r.SessionID != sampleSID || r.Turns != 3 {
		t.Fatalf("result = %+v", r)
	}
	if r.Usage.CostUSD != 0.2871904 || r.Usage.CacheWrite != 50199 {
		t.Fatalf("usage = %+v", r.Usage)
	}
	got, _ := os.ReadFile(filepath.Join(f.dir, "run", "stream.jsonl"))
	want, _ := os.ReadFile(sample("stream-sample.jsonl"))
	if !bytes.Equal(got, append([]byte(`{"type":"mystery_line","session_id":"x"}`+"\n"), want...)) {
		t.Fatal("stream.jsonl is not every line as it arrived")
	}
	st := f.rec.of(core.EvSessionStarted)
	if len(st) != 1 {
		t.Fatalf("session.started = %d", len(st))
	}
	var sd core.SessionStartedData
	_ = st[0].Decode(&sd)
	if sd.PID != s.PID() || sd.Effort != "low" || sd.Model != "claude-opus-5-5" || sd.SessionID != sampleSID || sd.Resumed || sd.BriefBytes != 5 {
		t.Fatalf("session.started = %+v", sd)
	}
	if n := len(f.rec.of(core.EvToolStarted)); n != 4 {
		t.Fatalf("tool.started = %d", n)
	}
	ex := f.rec.of(core.EvSessionExited)
	var xd core.SessionExitedData
	if len(ex) != 1 || ex[0].Decode(&xd) != nil || xd.TerminalReason != "completed" || xd.Usage.Output != 414 {
		t.Fatalf("session.exited = %+v", xd)
	}
	args, _ := os.ReadFile(filepath.Join(f.dir, "args.txt"))
	if !strings.Contains(string(args), "--verbose") || !strings.Contains(string(args), "--session-id "+sampleSID) {
		t.Fatalf("argv = %s", args)
	}
	env, _ := os.ReadFile(filepath.Join(f.dir, "env.txt"))
	for _, kv := range []string{"WAVEGO_PKG=1.6", "CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1", "WAVEGO_HOME=" + f.l.cfg.Home} {
		if !strings.Contains(string(env), kv+"\n") {
			t.Errorf("environment lacks %s", kv)
		}
	}
}

func TestLaunchErrorSample(t *testing.T) {
	f := newFixture(t, `cat `+sample("error-sample.jsonl")+`; echo '[claude-code:unrecognized_model] {}' >&2; exit 1`)
	r := f.wait(f.start(core.SessionSpec{}))
	if r.Error == "" || r.Exit != 1 || !strings.Contains(r.Error, "no-such-model-xyz") {
		t.Fatalf("result = %+v, want failed although subtype is success", r)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "run", "stderr.log")); !strings.Contains(string(b), "unrecognized_model") {
		t.Fatal("stderr not kept")
	}
}

func TestLaunchErrorExitZero(t *testing.T) {
	f := newFixture(t, `cat `+sample("error-sample.jsonl"))
	if r := f.wait(f.start(core.SessionSpec{})); r.Error == "" || r.Exit != 0 {
		t.Fatalf("result = %+v, want an error from is_error alone", r)
	}
}

func TestLaunchResume(t *testing.T) {
	f := newFixture(t, `echo "$@" > args.txt; cat `+sample("resume-sample.jsonl"))
	r := f.wait(f.start(core.SessionSpec{ResumeID: sampleSID, Settings: core.Settings{Effort: "high"}}))
	if r.SessionID != sampleSID || r.Error != "" {
		t.Fatalf("result = %+v", r)
	}
	var sd core.SessionStartedData
	_ = f.rec.of(core.EvSessionStarted)[0].Decode(&sd)
	if !sd.Resumed || sd.Effort != "high" || sd.SessionID != sampleSID {
		t.Fatalf("session.started = %+v", sd)
	}
	args, _ := os.ReadFile(filepath.Join(f.dir, "args.txt"))
	if !strings.Contains(string(args), "--resume "+sampleSID) || strings.Contains(string(args), "--session-id") {
		t.Fatalf("argv = %s", args)
	}
}

func TestExit3(t *testing.T) {
	f := newFixture(t, `exit 3`)
	r := f.wait(f.start(core.SessionSpec{}))
	if r.Exit != 3 || r.Signal != "" || r.Timeout != "" || r.Error == "" || r.OOM {
		t.Fatalf("result = %+v", r)
	}
	if n := len(f.rec.of(core.EvSessionStarted)); n != 1 {
		t.Fatalf("session.started = %d, want 1 even without init", n)
	}
}

func TestKilledBySignal(t *testing.T) {
	f := newFixture(t, `kill -KILL $$`)
	r := f.wait(f.start(core.SessionSpec{}))
	if r.Signal != "SIGKILL" || r.Exit != -1 || r.Timeout != "" || r.OOM || r.Error == "" {
		t.Fatalf("result = %+v", r)
	}
}

// TestStallTimeout: output restarts the stall clock, which stops the session once nothing moved for
// the stall timeout (v2.5; the idle timeout of v2.1 before).
func TestStallTimeout(t *testing.T) {
	sig := &fakeSignals{newest: t0, head: "c0"}
	f, samples := stallFixture(t, `while [ ! -f go ]; do sleep 0.01; done; echo '{"type":"system","subtype":"init","session_id":"s"}'; exec sleep 30`, sig)
	s := f.start(core.SessionSpec{IdleTimeout: time.Minute, Timeout: time.Hour})
	f.waiters(3) // the ceiling, its warning and the first sample
	f.clock.Advance(30 * time.Second)
	nextSample(t, samples)
	if err := os.WriteFile(filepath.Join(f.dir, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	until(t, func() bool { p, _ := ProgressOf(s); return p.Kind == core.ProgressOutput })
	f.clock.Advance(45 * time.Second)
	nextSample(t, samples)
	select {
	case <-f.terms:
		t.Fatal("stopped although a line arrived 45 s ago")
	case <-time.After(50 * time.Millisecond):
	}
	f.clock.Advance(15 * time.Second)
	f.term()
	r := f.wait(s)
	if r.Timeout != "stall" || r.Signal != "SIGTERM" || r.Error != "stalled: no output, no CPU and no file change for 1m" || r.SessionID != "s" {
		t.Fatalf("result = %+v", r)
	}
}

func TestTotalTimeoutIgnoringSIGTERM(t *testing.T) {
	f := newFixture(t, `trap '' TERM; echo '{"type":"x"}'; while :; do sleep 0.05; done`)
	s := f.start(core.SessionSpec{Timeout: time.Hour, IdleTimeout: -1})
	f.streamed() // the trap is set
	f.waiters(1)
	f.clock.Advance(time.Hour)
	f.term()
	f.waiters(1) // the SIGKILL timer
	select {
	case <-waitCh(s):
		t.Fatal("a child that ignores SIGTERM ended before SIGKILL")
	case <-time.After(100 * time.Millisecond):
	}
	f.clock.Advance(TermGrace)
	r := f.wait(s)
	if r.Timeout != "ceiling" || r.Signal != "SIGKILL" || r.OOM || r.Error != "ceiling: ran 1h" {
		t.Fatalf("result = %+v", r)
	}
}

func TestStopKillsGroup(t *testing.T) {
	f := newFixture(t, `sleep 30 & echo $! > child.pid; wait`)
	s := f.start(core.SessionSpec{Timeout: -1, IdleTimeout: -1})
	pidFile := filepath.Join(f.dir, "child.pid")
	until(t, func() bool { b, _ := os.ReadFile(pidFile); return len(bytes.TrimSpace(b)) > 0 })
	b, _ := os.ReadFile(pidFile)
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	s.Stop(time.Second)
	f.term()
	r := f.wait(s)
	if r.Timeout != "" || r.Signal != "SIGTERM" {
		t.Fatalf("result = %+v", r)
	}
	until(t, func() bool { return gone(child) })
}

func TestStopEscalates(t *testing.T) {
	f := newFixture(t, `trap '' TERM; echo '{"type":"x"}'; while :; do sleep 0.05; done`)
	s := f.start(core.SessionSpec{Timeout: -1, IdleTimeout: -1})
	f.streamed()
	s.Stop(2 * time.Second)
	f.term()
	f.waiters(1)
	f.clock.Advance(2 * time.Second)
	if r := f.wait(s); r.Signal != "SIGKILL" || r.OOM {
		t.Fatalf("result = %+v", r)
	}
}

func waitCh(s core.Session) <-chan core.SessionResult {
	ch := make(chan core.SessionResult, 1)
	go func() { ch <- s.Wait() }()
	return ch
}

// gone reports whether a process no longer runs (absent or a zombie).
func gone(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return true
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	i := bytes.LastIndexByte(b, ')')
	return i > 0 && i+2 < len(b) && b[i+2] == 'Z'
}

func TestStartFailsWithAdvice(t *testing.T) {
	f := newFixture(t, "")
	f.l.cfg.Claude = filepath.Join(f.dir, "missing")
	_, err := f.l.Start(context.Background(), core.SessionSpec{StreamPath: filepath.Join(f.dir, "s.jsonl")}, f.rec.emit)
	if err == nil || !strings.Contains(err.Error(), "WAVE_CLAUDE") {
		t.Fatalf("err = %v", err)
	}
}

// --- memory: capped or measured by tree, and the cap required ---

func startedData(t *testing.T, rec *recorder) core.SessionStartedData {
	t.Helper()
	st := rec.of(core.EvSessionStarted)
	if len(st) != 1 {
		t.Fatalf("session.started = %d", len(st))
	}
	var sd core.SessionStartedData
	if err := st[0].Decode(&sd); err != nil {
		t.Fatal(err)
	}
	return sd
}

func TestUncappedSessionStartsMeasuredByTree(t *testing.T) {
	f := newFixture(t, `echo "$@" > args.txt; cat `+sample("stream-sample.jsonl"))
	f.l.cfg.Memory.Cap = true
	asked := 0
	f.l.scopes = func() (bool, string) { asked++; return false, "no user session" }
	r := f.wait(f.start(core.SessionSpec{MemMax: 8 << 30}))
	if r.Error != "" || asked != 1 {
		t.Fatalf("result %+v, scope probe asked %d times", r, asked)
	}
	sd := startedData(t, f.rec)
	if sd.Capped || sd.Measured != core.MeasuredTree || sd.Scope != "" || sd.UncappedWhy != "no user session" {
		t.Fatalf("session.started = %+v; want capped false, measured tree, the probe's reason", sd)
	}
	args, _ := os.ReadFile(filepath.Join(f.dir, "args.txt"))
	if strings.Contains(string(args), "systemd-run") {
		t.Fatalf("argv = %s", args)
	}
}

func TestRequireCapRefusesWithReason(t *testing.T) {
	f := newFixture(t, `echo started > started.txt; cat `+sample("stream-sample.jsonl"))
	f.l.cfg.Memory.Cap = true
	f.l.scopes = func() (bool, string) { return false, "no user session: /run/user/1000/bus does not exist" }
	spec := core.SessionSpec{Kind: core.KindPackage, Prompt: "brief", Dir: f.dir, MemMax: 8 << 30, RequireCap: true,
		StreamPath: filepath.Join(f.dir, "run", "stream.jsonl"), SessionID: sampleSID}
	s, err := f.l.Start(context.Background(), spec, f.rec.emit)
	if err == nil || s != nil {
		t.Fatal("started without a scope although a cap is required")
	}
	for _, want := range []string{"not started", "memory-capped scope", "/run/user/1000/bus does not exist", "--require-cap"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	if _, err := os.Stat(filepath.Join(f.dir, "started.txt")); err == nil {
		t.Fatal("the session ran")
	}
	if len(f.rec.of(core.EvSessionStarted)) != 0 {
		t.Fatal("session.started emitted")
	}
	// memory.cap off: the cap is still required, and the reason says what is off.
	f.l.cfg.Memory.Cap = false
	if _, err := f.l.Start(context.Background(), spec, f.rec.emit); err == nil || !strings.Contains(err.Error(), "memory.cap is off") {
		t.Fatalf("cap off: %v", err)
	}
}

func TestCappedSessionRunsInScope(t *testing.T) {
	bin := t.TempDir()
	// A stand-in for systemd-run: records its arguments, then runs what follows "--".
	fake := "#!/bin/sh\necho \"$@\" > \"$SCOPE_ARGS\"\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f := newFixture(t, `cat `+sample("stream-sample.jsonl"))
	t.Setenv("SCOPE_ARGS", filepath.Join(f.dir, "scope.txt"))
	f.l.cfg.Memory.Cap = true
	f.l.scopes = func() (bool, string) { return true, "" }
	s := f.start(core.SessionSpec{MemMax: 9 << 30, Scope: "wavego-test.scope", RequireCap: true})
	if r := f.wait(s); r.Error != "" {
		t.Fatalf("result %+v", r)
	}
	sd := startedData(t, f.rec)
	if !sd.Capped || sd.Measured != core.MeasuredCgroup || !scopeOf("wavego-test", sd.Scope) || s.Scope() != sd.Scope || sd.UncappedWhy != "" {
		t.Fatalf("session.started = %+v; want capped true, measured cgroup", sd)
	}
	got, _ := os.ReadFile(filepath.Join(f.dir, "scope.txt"))
	if !strings.Contains(string(got), "--unit="+sd.Scope+" ") || !strings.Contains(string(got), "MemoryMax=9663676416") {
		t.Fatalf("systemd-run args = %s", got)
	}
}

// scopeOf reports whether unit is base, a dash, eight hex digits and ".scope".
func scopeOf(base, unit string) bool {
	return regexp.MustCompile("^" + regexp.QuoteMeta(base) + `-[0-9a-f]{8}\.scope$`).MatchString(unit)
}

// TestResumeGetsItsOwnUnitName: systemd refuses a unit name that is still taken, so a session resumed under the
// scope name of its first start must ask for another one (v2.32 SPEC S3).
func TestResumeGetsItsOwnUnitName(t *testing.T) {
	bin := t.TempDir()
	// A stand-in for systemd-run that refuses a unit name it has seen: mkdir of one name works once.
	fake := `#!/bin/sh
while [ "$1" != "--" ]; do
	case "$1" in --unit=*) mkdir "$SEEN_UNITS/${1#--unit=}" 2>/dev/null || { echo "Unit ${1#--unit=} was already loaded" >&2; exit 1; } ;; esac
	shift
done
shift
exec "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SEEN_UNITS", t.TempDir())
	f := newFixture(t, `echo ran >> runs.txt; cat `+sample("stream-sample.jsonl"))
	f.l.cfg.Memory.Cap = true
	f.l.scopes = func() (bool, string) { return true, "" }
	first := f.start(core.SessionSpec{MemMax: 9 << 30, Scope: "wavego-run-1_2.scope"})
	if r := f.wait(first); r.Error != "" {
		t.Fatalf("first start: %+v", r)
	}
	second := f.start(core.SessionSpec{MemMax: 9 << 30, Scope: "wavego-run-1_2.scope", ResumeID: sampleSID})
	if r := f.wait(second); r.Error != "" {
		t.Fatalf("resume: %+v", r)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "runs.txt")); string(b) != "ran\nran\n" {
		t.Errorf("claude ran %q, want twice", b)
	}
	if a, b := first.Scope(), second.Scope(); a == b || !scopeOf("wavego-run-1_2", a) || !scopeOf("wavego-run-1_2", b) {
		t.Errorf("scopes %q and %q", a, b)
	}
	if s := uniqueScope(""); !scopeOf("wavego", s) {
		t.Errorf("without an asked name: %q", s)
	}
}

func TestLauncherAsksScopesOncePerProcess(t *testing.T) {
	calls := 0
	old := scopeCheck
	scopeCheck = func() (bool, string) { calls++; return false, "no" }
	defer func() { scopeCheck = old }()
	// A launcher asks once, at its first capped session, and keeps the answer for its process.
	a := NewLauncher(config.Config{}).(*launcher)
	if calls != 0 {
		t.Fatalf("asked before any session: %d", calls)
	}
	a.scopes()
	a.scopes()
	if calls != 1 {
		t.Fatalf("one launcher asked %d times", calls)
	}
	// A new process (a new launcher) asks again: nothing is remembered from the last one.
	b := NewLauncher(config.Config{}).(*launcher)
	if ok, why := b.scopes(); ok || why != "no" || calls != 2 {
		t.Fatalf("second launcher: %v %q after %d asks", ok, why, calls)
	}
}
