// Command fakeclaude stands in for the `claude` command in tests.
//
// It accepts the flags of the captured `claude --help`, prints stream-JSON lines shaped like the samples in
// testdata/claude-cli (docs/CLAUDE_CLI.md), and acts by a script in $FAKECLAUDE_DIR/<name>.json, where
// name is the package id of the current branch wt/<prefix>/<pkg>, or integrate-<n> in the main checkout
// (n from WAVEGO_PKG=batch-<n>), or triage for a session named wavego-triage. A resumed session reads <name>.resume.json first. Every call is
// appended to $FAKECLAUDE_DIR/calls.jsonl. A {"rate_limit": {"resets_in_ms": n}} step makes the session hit
// its usage limit, as the second line of rate-limit-sample.jsonl shows it. A {"hold_mb": n} step keeps n MiB
// resident until the session exits, and {"sleep_ms": n} waits, so the session's memory can be sampled. {"burn_ms": n}
// keeps one core busy and {"touch": file, "every_ms": n, "for_ms": m} appends to a file now and then, both
// printing nothing, so only the session's CPU or its worktree shows it is working. With $FAKECLAUDE_PROJECTS set, an
// empty transcript file is made per session where Claude Code keeps its own. `claude mcp get|add|remove` keeps
// its servers in $FAKECLAUDE_DIR/mcp.json (mcp.go). {"ask": [questions], "default": text} ends a package with a
// STATUS: question report; a resumed package, by default, records its prompt in $FAKECLAUDE_DIR/<name>.resumed.md
// and reports done ({"record_prompt": file} does the same in any script). A test session (v2.23: $WAVEGO_FINDINGS
// set) writes findings.json there: by default an empty list, or what a {"findings": [...], "files": {...}} step
// gives, with the evidence files written next to it (steps.go). {"turns": n, "files": [...], "ms": m}
// takes n turns, each a tool call (Read, or "tool") on the next file, pausing m ms at each turn boundary.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

// version is printed by --version, in the shape of testdata/claude-cli/claude-version.txt.
const version = "2.1.337 (Claude Code; fakeclaude)"

// defaultModel is used when --model is not given.
const defaultModel = "claude-opus-5-5"

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

var efforts = []string{"low", "medium", "high", "xhigh", "max"}

func main() { os.Exit(run(os.Args[1:])) }

func run(argv []string) int {
	if len(argv) > 0 && argv[0] == "mcp" {
		cwd, _ := os.Getwd()
		ctx := detect(cwd)
		record(argv, nil, cwd, ctx)
		return runMCP(argv[1:], ctx.fakeDir)
	}
	a, perr := parseArgs(argv)
	cwd, _ := os.Getwd()
	ctx := detect(cwd)
	if perr == nil && a.get("--name") == "wavego-triage" {
		// The triage session runs in the main checkout with no WAVEGO_PKG of its own: script "triage".
		ctx.kind, ctx.pkg, ctx.name = "package", "triage", "triage"
	}
	record(argv, a, cwd, ctx)
	if perr != nil {
		warn("%v", perr)
		return 1
	}
	if a.warning != "" {
		warn("%s", a.warning)
	}
	if a.has("--version") {
		fmt.Println(version)
		return 0
	}
	if a.has("--help") {
		fmt.Println("Usage: claude [options] [command] [prompt]  (fakeclaude: see testdata/claude-cli/claude-help.txt)")
		return 0
	}
	if !a.has("--print") {
		warn("fakeclaude: only print mode is supported; pass -p")
		return 2
	}
	format := a.get("--output-format")
	if format == "" {
		format = "text"
	}
	if format != "text" && format != "json" && format != "stream-json" {
		warn("Error: Invalid output format %q", format)
		return 1
	}
	if format == "stream-json" && !a.has("--verbose") {
		warn("Error: When using --print, --output-format=stream-json requires --verbose")
		return 1
	}
	if a.prompt == "" {
		warn("Error: Input must be provided either through stdin or as a prompt argument when using --print")
		return 1
	}
	if e := a.get("--effort"); e != "" && !slices.Contains(efforts, e) {
		warn("Warning: Unknown --effort value '%s' — ignoring it and using the default effort", e)
	}
	sessionID := a.get("--session-id")
	resume := a.get("--resume")
	switch {
	case resume != "":
		sessionID = resume
	case sessionID != "":
		if !uuidRE.MatchString(sessionID) {
			warn("Error: Invalid session ID. Must be a valid UUID.")
			return 1
		}
	default:
		sessionID = newUUID()
	}
	model := a.get("--model")
	if model == "" {
		model = defaultModel
	}
	transcript(cwd, sessionID)
	s := &stream{w: os.Stdout, format: format, sessionID: sessionID, model: model, cwd: cwd, started: time.Now()}

	steps, err := loadScript(ctx, resume != "")
	if err != nil {
		warn("fakeclaude: %v", err)
		return 2
	}
	if name := a.get("--name"); name != "" {
		s.title(name)
	}
	pm := a.get("--permission-mode")
	if pm == "" {
		pm = "default"
	}
	s.init(pm, a.all("--add-dir"))
	if len(steps) == 0 || steps[0]["api_error"] == nil {
		s.commandsChanged()
	}
	ex := &executor{s: s, ctx: ctx, reportIn: reportTarget(steps), prompt: a.prompt}
	return ex.runAll(steps)
}

// transcript creates the empty file <$FAKECLAUDE_PROJECTS>/<cwd with every / replaced by ->/<session>.jsonl,
// where Claude Code keeps its own transcript of a session. Nothing without FAKECLAUDE_PROJECTS.
func transcript(cwd, sessionID string) {
	root := os.Getenv("FAKECLAUDE_PROJECTS")
	if root == "" {
		return
	}
	dir := filepath.Join(root, strings.ReplaceAll(cwd, "/", "-"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		warn("fakeclaude: %v", err)
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, sessionID+".jsonl"), os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		warn("fakeclaude: %v", err)
		return
	}
	_ = f.Close()
}

// place is what fakeclaude found out about where it runs.
type place struct {
	kind     string // package | integration
	name     string // script name: the package id or integrate-<n>
	pkg      string // package id, or batch-<n>
	prefix   string
	top      string // the checkout it runs in
	mainTop  string // the main checkout
	batch    string // n of an integration
	fakeDir  string
	reportTo string // $WAVEGO_REPORT
	findings string // $WAVEGO_FINDINGS: set for a test session (v2.23), where its findings.json goes
}

var wtBranch = regexp.MustCompile(`^wt/([^/]+)/(.+)$`)
var batchPkg = regexp.MustCompile(`^batch-(\d+)$`)

func detect(cwd string) place {
	c := place{fakeDir: os.Getenv("FAKECLAUDE_DIR"), reportTo: os.Getenv("WAVEGO_REPORT"),
		findings: os.Getenv("WAVEGO_FINDINGS"), top: cwd, mainTop: cwd}
	if out, err := git(cwd, "rev-parse", "--show-toplevel"); err == nil {
		c.top = out
		c.mainTop = out
	}
	if out, err := git(cwd, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
		if filepath.Base(out) == ".git" {
			c.mainTop = filepath.Dir(out)
		}
	}
	branch, _ := git(cwd, "rev-parse", "--abbrev-ref", "HEAD")
	env := os.Getenv("WAVEGO_PKG")
	if m := wtBranch.FindStringSubmatch(branch); m != nil {
		c.kind, c.prefix, c.pkg, c.name = "package", m[1], m[2], m[2]
		return c
	}
	if m := batchPkg.FindStringSubmatch(env); m != nil {
		c.kind, c.pkg, c.batch, c.name = "integration", env, m[1], "integrate-"+m[1]
	} else {
		c.kind, c.pkg, c.name = "package", env, env
	}
	c.prefix = runPrefix(os.Getenv("WAVEGO_PLAN_DIR"))
	if out, err := git(cwd, "for-each-ref", "--format=%(refname:short)", "refs/heads/wt/"); err == nil && c.prefix == "" {
		for _, line := range strings.Split(out, "\n") {
			if m := wtBranch.FindStringSubmatch(line); m != nil {
				c.prefix = m[1]
				break
			}
		}
	}
	if c.prefix == "" {
		c.prefix = "wave"
	}
	return c
}

// runPrefix is the "# prefix:" line of RUN.tsv in the run's plan folder, or "" without one.
func runPrefix(planDir string) string {
	if planDir == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(planDir, "RUN.tsv"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "# prefix:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// call is one line of calls.jsonl.
type call struct {
	Time      string            `json:"time"`
	Argv      []string          `json:"argv"`
	Cwd       string            `json:"cwd"`
	Env       map[string]string `json:"env"`
	Script    string            `json:"script"`
	Kind      string            `json:"kind"`
	Model     string            `json:"model"`
	Effort    string            `json:"effort"`
	SessionID string            `json:"session_id"`
	Resume    string            `json:"resume"`
	Name      string            `json:"name"`
	Prompt    string            `json:"prompt"`
	StrictMCP bool              `json:"strict_mcp"` // --strict-mcp-config was given
}

// record appends this call to $FAKECLAUDE_DIR/calls.jsonl under an exclusive lock.
func record(argv []string, a *args, cwd string, ctx place) {
	if ctx.fakeDir == "" {
		return
	}
	c := call{Time: now(), Argv: argv, Cwd: cwd, Env: map[string]string{}, Script: ctx.name, Kind: ctx.kind}
	if c.Argv == nil {
		c.Argv = []string{}
	}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "WAVEGO_") || k == "WAVE_CLAUDE" || k == "CLAUDE_CODE_DISABLE_TERMINAL_TITLE" || k == "CLAUDE_CODE_EFFORT_LEVEL" {
			c.Env[k] = v
		}
	}
	if a != nil {
		c.Model, c.Effort, c.SessionID = a.get("--model"), a.get("--effort"), a.get("--session-id")
		c.Resume, c.Name, c.Prompt = a.get("--resume"), a.get("--name"), a.prompt
		c.StrictMCP = a.has("--strict-mcp-config")
	}
	b, err := json.Marshal(c)
	if err != nil {
		return
	}
	if err := os.MkdirAll(ctx.fakeDir, 0o755); err != nil {
		warn("fakeclaude: %v", err)
		return
	}
	f, err := os.OpenFile(filepath.Join(ctx.fakeDir, "calls.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		warn("fakeclaude: %v", err)
		return
	}
	defer f.Close()
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_, _ = f.Write(append(b, '\n'))
}
