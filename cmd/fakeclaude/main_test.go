package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain lets the test binary act as fakeclaude when re-executed by run helpers below.
func TestMain(m *testing.M) {
	if os.Getenv("FAKECLAUDE_AS_MAIN") == "1" {
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

const sid = "3f6b2c1e-7a4d-4e8b-9c2f-5d1a0b7e6c94"

// fixture is a repository with a feature branch, two package worktrees and a FAKECLAUDE_DIR.
type fixture struct {
	t       *testing.T
	root    string
	main    string
	fakeDir string
	env     []string
}

func gitT(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{t: t, root: root, main: filepath.Join(root, "repo"), fakeDir: filepath.Join(root, "fake")}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "WAVEGO_") || strings.HasPrefix(k, "FAKECLAUDE_") || strings.HasPrefix(k, "GIT_") ||
			strings.HasPrefix(k, "CLAUDE") || k == "HOME" {
			continue
		}
		f.env = append(f.env, kv)
	}
	f.env = append(f.env, "HOME="+root, "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "FAKECLAUDE_DIR="+f.fakeDir)
	if err := os.MkdirAll(f.main, 0o755); err != nil {
		t.Fatal(err)
	}
	gitT(t, f.main, f.env, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(f.main, "README.md"), []byte("test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, f.main, f.env, "add", "-A")
	gitT(t, f.main, f.env, "commit", "-q", "-m", "setup")
	gitT(t, f.main, f.env, "checkout", "-q", "-b", "feat/t")
	return f
}

func (f *fixture) worktree(pkg string) string {
	dir := filepath.Join(f.root, "repo-t-"+pkg)
	gitT(f.t, f.main, f.env, "worktree", "add", "-q", "-b", "wt/t/"+pkg, dir)
	return dir
}

func (f *fixture) script(name string, steps string) {
	f.t.Helper()
	if err := os.MkdirAll(f.fakeDir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.fakeDir, name), []byte(`{"steps": `+steps+`}`), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// result of one fakeclaude run.
type result struct {
	stdout, stderr string
	code           int
	lines          []map[string]any
	state          *os.ProcessState
}

func (f *fixture) command(dir string, env []string, args ...string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer) {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append(append(slices.Clone(f.env), "FAKECLAUDE_AS_MAIN=1"), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	return cmd, &out, &errb
}

func (f *fixture) run(dir string, env []string, args ...string) result {
	f.t.Helper()
	cmd, out, errb := f.command(dir, env, args...)
	err := cmd.Run()
	r := result{stdout: out.String(), stderr: errb.String(), state: cmd.ProcessState}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		f.t.Fatal(err)
	}
	r.code = cmd.ProcessState.ExitCode()
	sc := bufio.NewScanner(strings.NewReader(r.stdout))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if !strings.HasPrefix(sc.Text(), "{") {
			continue // text output
		}
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			f.t.Fatalf("line is not JSON: %v: %s", err, sc.Text())
		}
		r.lines = append(r.lines, m)
	}
	return r
}

// streamArgs is the command line of the stream sample (CLAUDE_CLI.md).
func streamArgs(extra ...string) []string {
	a := []string{"-p", "--permission-mode", "auto", "--permission-prompts", "none", "--output-format", "stream-json",
		"--verbose", "--model", "claude-opus-5-5", "--effort", "low"}
	a = append(a, extra...)
	return append(a, "do the package")
}

func (r result) last() map[string]any {
	if len(r.lines) == 0 {
		return nil
	}
	return r.lines[len(r.lines)-1]
}

func kind(m map[string]any) string {
	k, _ := m["type"].(string)
	if st, ok := m["subtype"].(string); ok && k == "system" {
		k += "/" + st
	}
	return k
}

func kinds(lines []map[string]any) []string {
	var out []string
	for _, l := range lines {
		out = append(out, kind(l))
	}
	return out
}

func readSample(t *testing.T, name string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "claude-cli", name))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

type keyset map[string]map[string]bool

func (k keyset) add(where string, m map[string]any) {
	if k[where] == nil {
		k[where] = map[string]bool{}
	}
	for key := range m {
		k[where][key] = true
	}
}

// shapes collects the field names the samples use, per line kind and nested object.
func shapes(t *testing.T) keyset {
	ks := keyset{}
	for _, name := range []string{"stream-sample.jsonl", "resume-sample.jsonl", "error-sample.jsonl", "rate-limit-sample.jsonl"} {
		for _, l := range readSample(t, name) {
			walkShape(ks, l, func(where string, m map[string]any) { ks.add(where, m) })
		}
	}
	return ks
}

// walkShape visits a line, its message, the content items, usage and modelUsage entries.
func walkShape(ks keyset, l map[string]any, visit func(string, map[string]any)) {
	k := kind(l)
	visit(k, l)
	if msg, ok := l["message"].(map[string]any); ok {
		visit(k+".message", msg)
		if items, ok := msg["content"].([]any); ok {
			for _, it := range items {
				if im, ok := it.(map[string]any); ok {
					visit("content."+im["type"].(string), im)
				}
			}
		}
	}
	if u, ok := l["usage"].(map[string]any); ok && k == "result" {
		visit("result.usage", u)
	}
	if mu, ok := l["modelUsage"].(map[string]any); ok {
		for _, v := range mu {
			visit("result.modelUsage", v.(map[string]any))
		}
	}
}

// checkShape fails when fakeclaude prints a line kind or a field name the samples do not have.
func checkShape(t *testing.T, lines []map[string]any) {
	t.Helper()
	ks := shapes(t)
	for _, l := range lines {
		walkShape(ks, l, func(where string, m map[string]any) {
			allowed, ok := ks[where]
			if !ok {
				t.Errorf("%s: not in the samples", where)
				return
			}
			for key := range m {
				if !allowed[key] {
					t.Errorf("%s: field %q is not in the samples", where, key)
				}
			}
		})
		if l["session_id"] == nil {
			t.Errorf("%s line without session_id", kind(l))
		}
	}
}

func TestDefaultPackage(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	report := filepath.Join(f.root, "store", "1.1", "report.md")
	r := f.run(wt, []string{"WAVEGO_PKG=1.1", "WAVEGO_REPORT=" + report}, streamArgs("--session-id", sid, "--name", "wavego-1.1")...)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if n := gitT(t, wt, f.env, "rev-list", "--count", "feat/t..HEAD"); n != "1" {
		t.Errorf("commits beyond the feature branch = %s, want 1", n)
	}
	if msg := gitT(t, wt, f.env, "log", "-1", "--format=%s"); msg != "t(1.1): fake change" {
		t.Errorf("commit message %q", msg)
	}
	if st := gitT(t, wt, f.env, "status", "--porcelain"); st != "" {
		t.Errorf("worktree not clean: %s", st)
	}
	res := r.last()
	if kind(res) != "result" || res["is_error"] != false || !strings.Contains(res["result"].(string), "STATUS: done") {
		t.Fatalf("final line %v", res)
	}
	if b, err := os.ReadFile(report); err != nil || !strings.Contains(string(b), "STATUS: done") {
		t.Errorf("report file: %v %q", err, b)
	}
	k := kinds(r.lines)
	if k[0] != "system/session_title_changed" || k[1] != "system/init" {
		t.Errorf("first lines %v", k[:2])
	}
	if r.lines[1]["session_id"] != sid || r.lines[1]["model"] != "claude-opus-5-5" {
		t.Errorf("init %v", r.lines[1])
	}
	var uses, results int
	for _, l := range r.lines {
		if l["session_id"] != sid {
			t.Errorf("session_id %v", l["session_id"])
		}
		msg, _ := l["message"].(map[string]any)
		items, _ := msg["content"].([]any)
		for _, it := range items {
			switch it.(map[string]any)["type"] {
			case "tool_use":
				uses++
			case "tool_result":
				results++
			}
		}
	}
	if uses == 0 || uses != results {
		t.Errorf("tool uses %d, results %d", uses, results)
	}
	if res["modelUsage"].(map[string]any)["claude-opus-5-5"] == nil || res["total_cost_usd"].(float64) <= 0 {
		t.Errorf("usage missing: %v", res)
	}
	checkShape(t, r.lines)
}

func TestDefaultIntegrationMergesBranches(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"1.1", "1.2"} {
		if r := f.run(f.worktree(p), []string{"WAVEGO_PKG=" + p}, streamArgs()...); r.code != 0 {
			t.Fatalf("%s: exit %d %s", p, r.code, r.stderr)
		}
	}
	r := f.run(f.main, []string{"WAVEGO_PKG=batch-1"}, streamArgs()...)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	merges := gitT(t, f.main, f.env, "log", "--merges", "--format=%s", "main..HEAD")
	if strings.Count(merges, "\n")+1 != 2 || !strings.Contains(merges, "wt/t/1.1") || !strings.Contains(merges, "wt/t/1.2") {
		t.Errorf("merges:\n%s", merges)
	}
	if !strings.Contains(r.last()["result"].(string), "STATUS: done") {
		t.Errorf("result %v", r.last())
	}
	// A second integration finds nothing left to merge.
	gitT(t, f.main, f.env, "rev-parse", "HEAD")
	if r := f.run(f.main, []string{"WAVEGO_PKG=batch-2"}, streamArgs()...); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if n := gitT(t, f.main, f.env, "rev-list", "--count", "--merges", "main..HEAD"); n != "2" {
		t.Errorf("merges after a second integration: %s", n)
	}
}

func TestMergeStep(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"1.1", "1.2", "1.3"} {
		f.run(f.worktree(p), []string{"WAVEGO_PKG=" + p}, streamArgs()...)
	}
	f.script("integrate-1.json", `[{"merge": ["1.1", "1.2"]}, {"report": "STATUS: done\n"}]`)
	r := f.run(f.main, []string{"WAVEGO_PKG=batch-1"}, streamArgs()...)
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	for _, p := range []string{"1.1", "1.2"} {
		if parents := gitT(t, f.main, f.env, "log", "-1", "--format=%P", "--grep", "wt/t/"+p); len(strings.Fields(parents)) != 2 {
			t.Errorf("%s: merge commit parents %q", p, parents)
		}
	}
	if out := gitT(t, f.main, f.env, "branch", "--merged", "HEAD", "--list", "wt/t/1.3"); out != "" {
		t.Errorf("1.3 merged although the script did not name it")
	}
}

func TestHang(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"tool": "Bash", "summary": "go test ./..."}, {"hang": true}, {"report": "STATUS: done"}]`)
	cmd, out, _ := f.command(wt, nil, streamArgs()...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("exited while it should hang: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	_ = cmd.Process.Kill()
	<-done
	if strings.Contains(out.String(), `"type":"result"`) {
		t.Errorf("a hanging session printed a result")
	}
}

// TestHoldMB: a hold_mb step keeps that much memory resident while the session runs.
func TestHoldMB(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"hold_mb": 48}, {"hang": true}]`)
	cmd, _, _ := f.command(wt, nil, streamArgs()...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	var rss int64
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if rss = vmRSS(t, cmd.Process.Pid); rss >= 48<<20 {
			return
		}
	}
	t.Errorf("resident memory %d bytes, want at least 48 MiB", rss)
}

// vmRSS reads VmRSS of a process in bytes, or 0.
func vmRSS(t *testing.T, pid int) int64 {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "VmRSS:"); ok {
			fs := strings.Fields(v)
			if len(fs) > 0 {
				n, _ := strconv.ParseInt(fs[0], 10, 64)
				return n << 10
			}
		}
	}
	return 0
}

func TestExit(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"tool": "Bash", "summary": "x"}, {"exit": 3}, {"report": "STATUS: done"}]`)
	r := f.run(wt, nil, streamArgs()...)
	if r.code != 3 {
		t.Errorf("exit %d, want 3", r.code)
	}
	if kind(r.last()) == "result" {
		t.Errorf("printed a result before exiting")
	}
}

func TestKill(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"kill": "SIGKILL"}]`)
	r := f.run(wt, nil, streamArgs()...)
	ws := r.state.Sys().(syscall.WaitStatus)
	if !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
		t.Errorf("wait status %v, want killed by SIGKILL", ws)
	}
}

func TestReportInMain(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	store := filepath.Join(f.root, "store.md")
	f.script("1.1.json", `[{"report": "PACKAGE: 1.1\nSTATUS: done\n"}, {"report_in": "main"}]`)
	r := f.run(wt, []string{"WAVEGO_REPORT=" + store}, streamArgs()...)
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	stray := filepath.Join(f.main, ".claude", "runs", "t", "1.1.report.md")
	if b, err := os.ReadFile(stray); err != nil || !strings.Contains(string(b), "STATUS: done") {
		t.Errorf("report in the main checkout: %v %q", err, b)
	}
	if _, err := os.Stat(store); err == nil {
		t.Errorf("report also written to WAVEGO_REPORT")
	}
	if st := gitT(t, f.main, f.env, "status", "--porcelain"); !strings.Contains(st, "?? .claude/") {
		t.Errorf("main checkout status %q, want an untracked .claude/", st)
	}
}

func TestCallsRecorded(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	env := []string{"WAVEGO_RUN_ID=t-1", "WAVEGO_PKG=1.1", "WAVEGO_PKG_DIR=/x/1.1", "WAVEGO_REPORT=" + filepath.Join(f.root, "r.md"),
		"WAVEGO_HOME=" + f.root, "CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1"}
	f.run(wt, env, streamArgs("--session-id", sid)...)
	f.run(wt, env, "-p", "--output-format", "stream-json", "--verbose", "--resume", sid, "--effort", "high",
		"--strict-mcp-config", "again")
	b, err := os.ReadFile(filepath.Join(f.fakeDir, "calls.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var calls []call
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var c call
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	c := calls[0]
	if !slices.Equal(c.Argv, streamArgs("--session-id", sid)) || c.Model != "claude-opus-5-5" || c.Effort != "low" ||
		c.SessionID != sid || c.Prompt != "do the package" || c.Script != "1.1" {
		t.Errorf("call %+v", c)
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if c.Env[k] != v {
			t.Errorf("env %s = %q, want %q", k, c.Env[k], v)
		}
	}
	if c.StrictMCP {
		t.Errorf("strict_mcp recorded without --strict-mcp-config: %+v", c)
	}
	if !strings.Contains(lines(b)[1], `"strict_mcp":true`) {
		t.Errorf("second call does not record strict_mcp: true: %s", lines(b)[1])
	}
	if calls[1].Resume != sid || calls[1].Effort != "high" || !calls[1].StrictMCP || calls[1].Prompt != "again" {
		t.Errorf("resume call %+v", calls[1])
	}
}

func lines(b []byte) []string { return strings.Split(strings.TrimSpace(string(b)), "\n") }

func TestToolErrorAgentAndUsage(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[
		{"tool": "Bash", "summary": "go vet", "error": true},
		{"agent": [{"tool": "Read", "summary": "a.txt"}, {"tool": "Bash", "summary": "ls", "ms": 5}]},
		{"usage": {"input": 1200, "output": 300}},
		{"report": "STATUS: done"}]`)
	r := f.run(wt, nil, streamArgs("--name", "x")...)
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	checkShape(t, r.lines)
	var vetErr bool
	var agentID string
	var inAgent int
	for _, l := range r.lines {
		msg, _ := l["message"].(map[string]any)
		items, _ := msg["content"].([]any)
		for _, it := range items {
			im := it.(map[string]any)
			if im["type"] == "tool_use" && im["name"] == "Agent" {
				agentID = im["id"].(string)
			}
			if im["type"] == "tool_result" && im["is_error"] == true {
				vetErr = true
			}
		}
		if p, _ := l["parent_tool_use_id"].(string); p != "" {
			if p != agentID || l["agent_id"] == "" || l["agent_id"] == nil {
				t.Errorf("subagent line %v", l)
			}
			inAgent++
		}
	}
	if !vetErr {
		t.Errorf("no tool result with is_error: true")
	}
	if inAgent != 4 {
		t.Errorf("%d subagent lines, want 4 (two calls, two results)", inAgent)
	}
	k := kinds(r.lines)
	if !slices.Contains(k, "system/task_started") || !slices.Contains(k, "system/task_notification") {
		t.Errorf("task lines missing: %v", k)
	}
	res := r.last()
	mu := res["modelUsage"].(map[string]any)["claude-opus-5-5"].(map[string]any)
	u := res["usage"].(map[string]any)
	if mu["inputTokens"] != 1200.0 || mu["outputTokens"] != 300.0 || u["input_tokens"] != 1200.0 || u["output_tokens"] != 300.0 {
		t.Errorf("usage %v / %v", mu, u)
	}
}

func TestAPIErrorMatchesSample(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"api_error": true}, {"report": "STATUS: done"}]`)
	r := f.run(wt, nil, "-p", "--output-format", "stream-json", "--verbose", "--model", "no-such-model-xyz", "x")
	if r.code != 1 {
		t.Errorf("exit %d, want 1", r.code)
	}
	want := readSample(t, "error-sample.jsonl")
	if !slices.Equal(kinds(r.lines), kinds(want)) {
		t.Errorf("lines %v, sample %v", kinds(r.lines), kinds(want))
	}
	checkShape(t, r.lines)
	res := r.last()
	if res["is_error"] != true || res["subtype"] != "success" || res["terminal_reason"] != "api_error" {
		t.Errorf("result %v", res)
	}
	if r.lines[1]["error"] != "model_not_found" {
		t.Errorf("synthetic line %v", r.lines[1])
	}
}

func TestResumeMatchesSample(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	r := f.run(wt, nil, "-p", "--output-format", "stream-json", "--verbose", "--name", "wavego-sample", "--resume", sid,
		"--effort", "high", "go on")
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	want := readSample(t, "resume-sample.jsonl")
	if !slices.Equal(kinds(r.lines), kinds(want)) {
		t.Errorf("lines %v, sample %v", kinds(r.lines), kinds(want))
	}
	checkShape(t, r.lines)
	for _, l := range r.lines {
		if l["session_id"] != sid {
			t.Errorf("session id %v, want the resumed one", l["session_id"])
		}
	}
	if n := gitT(t, wt, f.env, "rev-list", "--count", "feat/t..HEAD"); n != "0" {
		t.Errorf("a default resume committed")
	}
	if r.last()["num_turns"] != 1.0 {
		t.Errorf("num_turns %v", r.last()["num_turns"])
	}
}

func TestCommandLine(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name string
		args []string
		code int
		err  string
	}{
		{"stream without verbose", []string{"-p", "--output-format", "stream-json", "x"}, 1, "requires --verbose"},
		{"unknown flag", []string{"-p", "--bogus", "x"}, 1, "unknown option '--bogus'"},
		{"bad session id", []string{"-p", "--session-id", "nope", "x"}, 1, "valid UUID"},
		{"no prompt", []string{"-p", "--verbose"}, 1, "Input must be provided"},
		{"bad effort warns", []string{"-p", "--effort", "bogus", "x"}, 0, "Unknown --effort value 'bogus'"},
		{"version", []string{"--version"}, 0, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := f.run(f.root, nil, c.args...)
			if r.code != c.code || !strings.Contains(r.stderr, c.err) {
				t.Errorf("exit %d stderr %q", r.code, r.stderr)
			}
		})
	}
	r := f.run(f.root, nil, "-p", "--output-format", "text", "--add-dir", "/a", "/b", "--", "the prompt")
	if r.code != 0 || strings.TrimSpace(r.stdout) == "" {
		t.Errorf("text output: %d %q %q", r.code, r.stdout, r.stderr)
	}
	a, err := parseArgs([]string{"-p", "--add-dir", "/a", "/b", "--name=n", "--resume", sid, "prompt"})
	if err != nil || !slices.Equal(a.all("--add-dir"), []string{"/a", "/b"}) || a.get("--name") != "n" ||
		a.get("--resume") != sid || a.prompt != "prompt" {
		t.Errorf("parse %+v %v", a, err)
	}
}

func TestRateLimitStep(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"tool": "Bash", "summary": "go test"}, {"rate_limit": {"resets_in_ms": 50}}, {"write": "after.txt", "text": "x"}]`)
	before := time.Now()
	r := f.run(wt, nil, streamArgs("--session-id", sid)...)
	if r.code != 1 {
		t.Fatalf("exit %d, want 1: %s", r.code, r.stderr)
	}
	checkShape(t, r.lines)
	k := kinds(r.lines)
	if n := len(k); n < 3 || k[n-3] != "rate_limit_event" || k[n-2] != "assistant" || k[n-1] != "result" {
		t.Fatalf("lines %v", k)
	}
	info := r.lines[len(r.lines)-3]["rate_limit_info"].(map[string]any)
	resets, _ := info["resetsAt"].(float64)
	if info["status"] != "rejected" || resets < float64(before.Unix()) || resets > float64(before.Unix()+2) {
		t.Fatalf("rate_limit_info %v", info)
	}
	if syn := r.lines[len(r.lines)-2]; syn["error"] != "rate_limit" || syn["api_error_status"] != float64(429) {
		t.Fatalf("synthetic line %v", syn)
	}
	res := r.last()
	if res["is_error"] != true || res["api_error_status"] != float64(429) || res["api_error_type"] != "rate_limit_error" ||
		!strings.Contains(res["result"].(string), "hit your limit") {
		t.Fatalf("result %v", res)
	}
	if _, err := os.Stat(filepath.Join(wt, "after.txt")); err == nil {
		t.Fatal("steps after the limit ran")
	}
}

func TestTranscriptFiles(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	projects := filepath.Join(f.root, "projects")
	cwd := wt
	if real, err := filepath.EvalSymlinks(wt); err == nil {
		cwd = real
	}
	want := filepath.Join(projects, strings.ReplaceAll(cwd, "/", "-"), sid+".jsonl")
	if r := f.run(wt, nil, streamArgs("--session-id", sid)...); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if _, err := os.Stat(want); err == nil {
		t.Fatal("transcript written without FAKECLAUDE_PROJECTS")
	}
	env := []string{"FAKECLAUDE_PROJECTS=" + projects}
	if r := f.run(wt, env, streamArgs("--session-id", sid)...); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if st, err := os.Stat(want); err != nil || st.Size() != 0 {
		t.Fatalf("transcript %s: %v", want, err)
	}
	// A resume keeps the same file.
	if r := f.run(wt, env, "-p", "--output-format", "stream-json", "--verbose", "--resume", sid, "go on"); r.code != 0 {
		t.Fatalf("resume exit %d: %s", r.code, r.stderr)
	}
	entries, _ := os.ReadDir(filepath.Dir(want))
	if len(entries) != 1 {
		t.Fatalf("%d files", len(entries))
	}
}

// sameKeys fails when got and want do not have the same field names, nested objects included.
func sameKeys(t *testing.T, where string, got, want map[string]any) {
	t.Helper()
	for k, wv := range want {
		gv, ok := got[k]
		if !ok {
			t.Errorf("%s: field %q missing", where, k)
			continue
		}
		if wm, ok := wv.(map[string]any); ok {
			gm, _ := gv.(map[string]any)
			sameKeys(t, where+"."+k, gm, wm)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("%s: field %q is not in the sample", where, k)
		}
	}
}

// TestRateLimitLinesMatchSample: fakeclaude's allowed and hit rate-limit lines have the fields of the two
// lines of rate-limit-sample.jsonl.
func TestRateLimitLinesMatchSample(t *testing.T) {
	sample := readSample(t, "rate-limit-sample.jsonl")
	if len(sample) != 2 {
		t.Fatalf("rate-limit-sample.jsonl: %d lines, want 2", len(sample))
	}
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"rate_limit": {"resets_in_ms": 50}}]`)
	f.script("1.2.json", `[{"report": "STATUS: done\n"}]`)
	limited := f.run(wt, nil, streamArgs("--session-id", sid)...)
	fine := f.run(f.worktree("1.2"), []string{"WAVEGO_PKG=1.2"}, streamArgs("--session-id", sid)...)
	for i, r := range []result{fine, limited} {
		var line map[string]any
		for _, l := range r.lines {
			if kind(l) == "rate_limit_event" {
				line = l
			}
		}
		if line == nil {
			t.Fatalf("run %d printed no rate_limit_event", i)
		}
		info, _ := line["rate_limit_info"].(map[string]any)
		want := sample[i]["rate_limit_info"].(map[string]any)
		if info["status"] != want["status"] {
			t.Errorf("status %v, want %v", info["status"], want["status"])
		}
		sameKeys(t, "rate_limit_info", info, want)
	}
}

// TestBurnAndTouchSilent: a burn_ms step uses CPU and a touch step appends to a file now and then, and
// neither prints a line: the stream is the same as a script with only the report.
func TestBurnAndTouchSilent(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"report": "PACKAGE: 1.1\nSTATUS: done\n"}]`)
	plain := f.run(wt, nil, streamArgs()...)
	f.script("1.1.json", `[{"burn_ms": 400}, {"touch": "out/t.txt", "every_ms": 50, "for_ms": 220}, {"report": "PACKAGE: 1.1\nSTATUS: done\n"}]`)
	start := time.Now()
	r := f.run(wt, nil, streamArgs()...)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if took := time.Since(start); took < 600*time.Millisecond {
		t.Errorf("the session took %s, want the burn and the touches (at least 620ms)", took)
	}
	// a shared CI runner gives the burn only part of a core: there the bound only checks that it burned at all
	low := 300 * time.Millisecond
	if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" {
		low = 150 * time.Millisecond
	}
	if cpu := r.state.UserTime() + r.state.SystemTime(); cpu < low {
		t.Errorf("the session used %s of CPU, want about 400ms (at least %s)", cpu, low)
	}
	if len(r.lines) != len(plain.lines) || strings.Contains(r.stdout, "t.txt") {
		t.Errorf("%d stream lines, want %d as without the steps:\n%s", len(r.lines), len(plain.lines), r.stdout)
	}
	b, err := os.ReadFile(filepath.Join(wt, "out", "t.txt"))
	if n := strings.Count(string(b), "\n"); err != nil || n < 4 || n > 6 {
		t.Errorf("out/t.txt: %v, %d lines %q; want about 5", err, n, b)
	}
	f.script("1.1.json", `[{"touch": "README.md/x/t.txt", "for_ms": 10}]`)
	if r := f.run(wt, nil, streamArgs()...); r.code != 2 || !strings.Contains(r.stderr, "touch step") {
		t.Errorf("an unwritable touch: exit %d, stderr %q", r.code, r.stderr)
	}
}

// TestTurnsStep: a turns step takes n main-thread turns, each one Read on the next file in turn, and the
// result counts them.
func TestTurnsStep(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"turns": 5, "files": ["a.go", "b/c.go"]}, {"report": "STATUS: done"}]`)
	r := f.run(wt, nil, streamArgs()...)
	if r.code != 0 {
		t.Fatal(r.stderr)
	}
	checkShape(t, r.lines)
	var read []string
	for _, l := range r.lines {
		msg, _ := l["message"].(map[string]any)
		items, _ := msg["content"].([]any)
		for _, it := range items {
			im := it.(map[string]any)
			if im["type"] == "tool_use" && im["name"] == "Read" {
				in, _ := im["input"].(map[string]any)
				p, _ := in["file_path"].(string)
				read = append(read, p)
			}
		}
	}
	if want := []string{"a.go", "b/c.go", "a.go", "b/c.go", "a.go"}; !slices.Equal(read, want) {
		t.Errorf("read %v, want %v", read, want)
	}
	if n := r.last()["num_turns"]; n != 6.0 {
		t.Errorf("num_turns %v, want 6 (five turns and the final message)", n)
	}
}
