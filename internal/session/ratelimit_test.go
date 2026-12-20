package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// sampleLines returns the lines of a sample file.
func sampleLines(t *testing.T, name string) [][]byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(sampleDir, name))
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 1<<22)
	for sc.Scan() {
		out = append(out, append([]byte(nil), sc.Bytes()...))
	}
	return out
}

// sampleLine returns the first line of a sample file whose type is typ.
func sampleLine(t *testing.T, name, typ string) []byte {
	t.Helper()
	for _, l := range sampleLines(t, name) {
		var v struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(l, &v) == nil && v.Type == typ {
			return l
		}
	}
	t.Fatalf("%s has no %s line", name, typ)
	return nil
}

// sampleReset is the resetsAt of the hit rate_limit_event line of rate-limit-sample.jsonl.
var sampleReset = time.Unix(1796745600, 0).UTC()

// rejected is the line of rate-limit-sample.jsonl saying the limit was hit (its second line).
func rejected(t *testing.T) []byte {
	l := sampleLines(t, "rate-limit-sample.jsonl")
	if len(l) != 2 || !bytes.Contains(l[1], []byte(`"status":"rejected"`)) {
		t.Fatalf("rate-limit-sample.jsonl: want an allowed line, then a rejected one")
	}
	return l[1]
}

func TestRateLimitSample(t *testing.T) {
	l := sampleLines(t, "rate-limit-sample.jsonl")
	if _, ok := RateLimit(l[0]); ok {
		t.Error("the allowed line taken for a hit limit")
	}
	if at, ok := RateLimit(l[1]); !ok || !at.Equal(sampleReset) {
		t.Errorf("the rejected line = %v %v, want limited, resets %v", at, ok, sampleReset)
	}
}

// rateLimitedResult is error-sample.jsonl's failed result, failed for a rate limit.
func rateLimitedResult(t *testing.T, isError bool) []byte {
	l := sampleLine(t, "error-sample.jsonl", "result")
	for old, repl := range map[string]string{
		`"api_error_status":404`:             `"api_error_status":429`,
		`"api_error_type":"not_found_error"`: `"api_error_type":"rate_limit_error"`,
	} {
		l = bytes.ReplaceAll(l, []byte(old), []byte(repl))
	}
	if !isError {
		l = bytes.Replace(l, []byte(`"is_error":true`), []byte(`"is_error":false`), 1)
	}
	return l
}

func TestRateLimitNotInSamples(t *testing.T) {
	for _, name := range []string{"stream-sample.jsonl", "resume-sample.jsonl", "error-sample.jsonl"} {
		for i, l := range sampleLines(t, name) {
			if _, ok := RateLimit(l); ok {
				t.Errorf("%s line %d taken for a hit limit: the samples hit none", name, i+1)
			}
		}
	}
}

func TestRateLimitLine(t *testing.T) {
	at, ok := RateLimit(rejected(t))
	if !ok || !at.Equal(sampleReset) {
		t.Fatalf("rejected line = %v %v, want limited, resets %v", at, ok, sampleReset)
	}
	noReset := []byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"rejected"}}`)
	if at, ok := RateLimit(noReset); !ok || !at.IsZero() {
		t.Fatalf("rejected without resetsAt = %v %v, want limited, zero reset", at, ok)
	}
	for _, l := range [][]byte{
		[]byte(`{"type":"rate_limit_event"}`),
		[]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed_warning","resetsAt":1796810400}}`),
		[]byte(`not json`),
	} {
		if _, ok := RateLimit(l); ok {
			t.Errorf("%s taken for a hit limit", l)
		}
	}
}

func TestRateLimitResult(t *testing.T) {
	if at, ok := RateLimit(rateLimitedResult(t, true)); !ok || !at.IsZero() {
		t.Fatalf("failed result = %v %v, want limited without a reset", at, ok)
	}
	if _, ok := RateLimit(rateLimitedResult(t, false)); ok {
		t.Fatal("a result that did not fail taken for a hit limit")
	}
	synthetic := []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"You've hit your limit"}]},"error":"rate_limit","is_api_error_message":true}`)
	if _, ok := RateLimit(synthetic); !ok {
		t.Fatal("the synthetic rate-limit message not recognised")
	}
}

// writeLines writes lines to a file in the fixture's folder and returns its path.
func (f *fixture) writeLines(name string, lines ...[]byte) string {
	f.t.Helper()
	p := filepath.Join(f.dir, name)
	if err := os.WriteFile(p, append(bytes.Join(lines, []byte("\n")), '\n'), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func TestLaunchRateLimited(t *testing.T) {
	f := newFixture(t, "")
	init := sampleLine(t, "stream-sample.jsonl", "system")
	synthetic := []byte(`{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"You've hit your limit"}]},"parent_tool_use_id":null,"error":"rate_limit","is_api_error_message":true,"api_error_status":429,"api_error_type":"rate_limit_error"}`)
	p := f.writeLines("limited.jsonl", init, rejected(t), rejected(t), synthetic, rateLimitedResult(t, true))
	f.newStub(`cat ` + p + `; exit 1`)
	r := f.wait(f.start(core.SessionSpec{}))
	if !r.RateLimited || !r.ResetsAt.Equal(sampleReset) || r.Error == "" {
		t.Fatalf("result = %+v, want rate limited, resets %v", r, sampleReset)
	}
	rl := f.rec.of(core.EvSessionRateLimited)
	if len(rl) != 1 {
		t.Fatalf("session.rate_limited = %d, want 1", len(rl))
	}
	var d core.SessionRateLimitedData
	if rl[0].Decode(&d) != nil || d.ResetsAt != sampleReset.Format(time.RFC3339) || !strings.Contains(d.Message, "seven_day") {
		t.Fatalf("session.rate_limited = %+v", d)
	}
	var xd core.SessionExitedData
	if ex := f.rec.of(core.EvSessionExited); len(ex) != 1 || ex[0].Decode(&xd) != nil || !xd.RateLimited {
		t.Fatalf("session.exited = %+v, want rate_limited", xd)
	}
	f.rec.mu.Lock()
	first := f.rec.ev[0].Type
	f.rec.mu.Unlock()
	if first != core.EvSessionStarted {
		t.Fatalf("first event = %s, want session.started", first)
	}
}

func TestLaunchRateLimitedResultOnly(t *testing.T) {
	f := newFixture(t, "")
	p := f.writeLines("limited.jsonl", sampleLine(t, "stream-sample.jsonl", "system"), rateLimitedResult(t, true))
	f.newStub(`cat ` + p + `; exit 1`)
	r := f.wait(f.start(core.SessionSpec{}))
	if !r.RateLimited || !r.ResetsAt.IsZero() {
		t.Fatalf("result = %+v, want rate limited, reset unknown", r)
	}
	rl := f.rec.of(core.EvSessionRateLimited)
	var d core.SessionRateLimitedData
	if len(rl) != 1 || rl[0].Decode(&d) != nil || d.ResetsAt != "" || !strings.Contains(d.Message, "no-such-model-xyz") {
		t.Fatalf("session.rate_limited = %d %+v", len(rl), d)
	}
}

func TestLaunchLimitPassedIsNotRateLimited(t *testing.T) {
	// A rejected line followed by a session that ended well: the limit did not end it.
	f := newFixture(t, "")
	lines := sampleLines(t, "stream-sample.jsonl")
	p := f.writeLines("ok.jsonl", append([][]byte{rejected(t)}, lines...)...)
	f.newStub(`cat ` + p)
	if r := f.wait(f.start(core.SessionSpec{})); r.RateLimited || r.Error != "" {
		t.Fatalf("result = %+v, want a success that is not rate limited", r)
	}
}

func TestLaunchSampleNotRateLimited(t *testing.T) {
	f := newFixture(t, `cat `+sample("stream-sample.jsonl"))
	if r := f.wait(f.start(core.SessionSpec{})); r.RateLimited || !r.ResetsAt.IsZero() {
		t.Fatalf("result = %+v, want not rate limited", r)
	}
	if n := len(f.rec.of(core.EvSessionRateLimited)); n != 0 {
		t.Fatalf("session.rate_limited = %d for an allowed line", n)
	}
}

// newStub replaces the fixture's claude stub with script.
func (f *fixture) newStub(script string) {
	f.t.Helper()
	if err := os.WriteFile(f.l.cfg.Claude, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

// childPath runs a stub that records its PATH, with the given PATH in the spec, and returns the child's PATH.
func childPath(t *testing.T, exeDir, path string) string {
	t.Helper()
	f := newFixture(t, `/usr/bin/env > env.txt`)
	f.l.exe = func() (string, error) { return filepath.Join(exeDir, "wavego"), nil }
	f.wait(f.start(core.SessionSpec{Env: []string{"PATH=" + path}}))
	b, err := os.ReadFile(filepath.Join(f.dir, "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, kv := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			got = append(got, v)
		}
	}
	if len(got) != 1 {
		t.Fatalf("child has %d PATH entries", len(got))
	}
	return got[0]
}

func TestChildPathHasBinaryFirst(t *testing.T) {
	const bin = "/home/user/example-app/bin"
	if got := childPath(t, bin, "/usr/bin:/bin"); got != bin+":/usr/bin:/bin" {
		t.Fatalf("PATH = %q, want the binary's folder first", got)
	}
	if got := childPath(t, bin, bin+":/usr/bin:/bin"); got != bin+":/usr/bin:/bin" {
		t.Fatalf("PATH = %q, want the binary's folder once", got)
	}
	if got := childPath(t, bin, "/usr/bin:"+bin); got != bin+":/usr/bin:"+bin {
		t.Fatalf("PATH = %q, want the folder put first", got)
	}
}

func TestNewLauncherUsesExecutable(t *testing.T) {
	l := NewLauncher(config.Config{}).(*launcher)
	exe, _ := os.Executable()
	env := l.withPath([]string{"PATH=/usr/bin"})
	if !slices.Contains(env, "PATH="+filepath.Dir(exe)+":/usr/bin") {
		t.Fatalf("env = %v, want the running binary's folder first", env)
	}
}

func TestStartedRecordsArgv(t *testing.T) {
	f := newFixture(t, `cat `+sample("stream-sample.jsonl"))
	const prompt = "the secret brief"
	f.wait(f.start(core.SessionSpec{Prompt: prompt, StrictMCP: true}))
	st := f.rec.of(core.EvSessionStarted)
	var sd core.SessionStartedData
	if len(st) != 1 || st[0].Decode(&sd) != nil {
		t.Fatal("no session.started")
	}
	if !sd.StrictMCP || len(sd.Argv) < 3 || sd.Argv[0] != f.l.cfg.Claude || sd.Argv[len(sd.Argv)-1] != core.PromptPlaceholder {
		t.Fatalf("session.started = %+v", sd)
	}
	if !slices.Contains(sd.Argv, StrictMCPFlag) || !slices.Contains(sd.Argv, "--session-id") {
		t.Fatalf("argv = %v", sd.Argv)
	}
	for _, a := range sd.Argv {
		if strings.Contains(a, prompt) {
			t.Fatalf("argv carries the prompt: %v", sd.Argv)
		}
	}
	// Without the flag in the CLI, strict_mcp is what was passed: false.
	f2 := newFixture(t, `cat `+sample("stream-sample.jsonl"))
	f2.l.cli = CLI{Effort: true}
	f2.wait(f2.start(core.SessionSpec{StrictMCP: true}))
	if st := f2.rec.of(core.EvSessionStarted); len(st) != 1 || st[0].Decode(&sd) != nil || sd.StrictMCP {
		t.Fatalf("session.started = %+v, want strict_mcp false", sd)
	}
}
