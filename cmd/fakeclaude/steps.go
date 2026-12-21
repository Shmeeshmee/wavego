package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// step is one step of a script: {"write": "a.txt", "text": "x"}, {"commit": "msg"}, {"tool": "Bash", ...}.
type step map[string]json.RawMessage

type script struct {
	Steps []step `json:"steps"`
}

// loadScript reads $FAKECLAUDE_DIR/<name>.json (<name>.resume.json for a resume) or returns the default.
func loadScript(c place, resumed bool) ([]step, error) {
	if c.fakeDir != "" && c.name != "" {
		file := c.name + ".json"
		if resumed {
			file = c.name + ".resume.json"
		}
		path := filepath.Join(c.fakeDir, file)
		b, err := os.ReadFile(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return nil, err
		default:
			var sc script
			if err := json.Unmarshal(b, &sc); err != nil {
				return nil, fmt.Errorf("%s: %v; write it as {\"steps\": [...]}", path, err)
			}
			return sc.Steps, nil
		}
	}
	return defaultScript(c, resumed), nil
}

func mk(kv ...any) step {
	st := step{}
	for i := 0; i+1 < len(kv); i += 2 {
		b, _ := json.Marshal(kv[i+1])
		st[kv[i].(string)] = b
	}
	return st
}

// defaultScript: a package writes one file, commits it and reports done; an integration merges the
// wt/<prefix>/ branches of its run not yet merged into HEAD with --no-ff and reports done; a resume only reports done, and a
// package's resume first records the prompt it got in $FAKECLAUDE_DIR/<name>.resumed.md (the answer to a
// question, v2.12 SPEC Q3).
func defaultScript(c place, resumed bool) []step {
	if c.kind == "integration" {
		report := fmt.Sprintf("BATCH: %s\nSTATUS: done\n", c.batch)
		if resumed {
			return []step{mk("report", report)}
		}
		return []step{mk("merge", []string{}), mk("report", report)}
	}
	report := fmt.Sprintf("PACKAGE: %s\nSTATUS: done\n", c.pkg)
	if c.findings != "" && !resumed {
		// A test session: it tests, finds nothing and changes nothing in its worktree.
		return []step{mk("findings", []any{}), mk("report", report)}
	}
	if resumed && c.pkg != "" && c.fakeDir != "" {
		return []step{mk("record_prompt", c.name+".resumed.md"), mk("report", report)}
	}
	if resumed || c.pkg == "" {
		return []step{mk("report", report)}
	}
	return []step{
		mk("write", filepath.Join("fake", c.pkg+".txt"), "text", "fake change for "+c.pkg+"\n"),
		mk("commit", fmt.Sprintf("%s(%s): fake change", c.prefix, c.pkg)),
		mk("report", report),
	}
}

// reportTarget is the value of the script's report_in step, wherever it stands: store (the default,
// $WAVEGO_REPORT), main (the legacy path in the main checkout) or worktree (the legacy path here).
func reportTarget(steps []step) string {
	for _, st := range steps {
		if raw, ok := st["report_in"]; ok {
			var v string
			_ = json.Unmarshal(raw, &v)
			return v
		}
	}
	return "store"
}

// executor runs the steps of a script.
type executor struct {
	s        *stream
	ctx      place
	reportIn string
	final    string
	usage    *usage
	turns    int
	prompt   string // the prompt the session got
	ended    bool   // an ask step ended the session
}

// runAll runs the steps and prints the final result. It returns the exit status.
func (e *executor) runAll(steps []step) int {
	for _, st := range steps {
		if code, stop := e.do(st, sub{}); stop {
			return code
		}
		if e.ended {
			break
		}
	}
	text := e.final
	if text == "" {
		text = "done"
	}
	e.s.text(text)
	e.s.rateLimit()
	u := defaultUsage
	if e.usage != nil {
		u = *e.usage
	}
	e.s.result(text, u, e.turns+1, false)
	return 0
}

func str(raw json.RawMessage) string {
	var v string
	_ = json.Unmarshal(raw, &v)
	return v
}

func (e *executor) toolID() string { return "toolu_" + randHex(12) }

// do runs one step. stop is true when the session ends with code.
func (e *executor) do(st step, c sub) (code int, stop bool) {
	top := c.parentTool == ""
	countTurn := func() {
		if top {
			e.turns++
		}
	}
	switch {
	case st["write"] != nil:
		countTurn()
		e.write(str(st["write"]), str(st["text"]), c)
	case st["commit"] != nil:
		countTurn()
		e.bash(c, "git add -A && git commit -m "+quote(str(st["commit"])),
			[]string{"add", "-A"}, []string{"commit", "-q", "-m", str(st["commit"])})
	case st["tool"] != nil:
		countTurn()
		var ms int
		var isErr bool
		_ = json.Unmarshal(st["ms"], &ms)
		_ = json.Unmarshal(st["error"], &isErr)
		e.tool(str(st["tool"]), str(st["summary"]), time.Duration(ms)*time.Millisecond, isErr, c)
	case st["turns"] != nil:
		// {"turns": 40, "files": ["a.go", "b.go"], "tool": "Read", "ms": 200}: the session takes that many
		// main-thread turns, each one tool call (Read by default) on the next of the files in turn, and waits ms
		// between turns with every call returned, at a turn boundary, so a turn budget can be passed and the
		// session stopped between two turns. The files are named as given (relative to the worktree or not).
		var n, ms int
		var files []string
		_ = json.Unmarshal(st["turns"], &n)
		_ = json.Unmarshal(st["ms"], &ms)
		if raw := st["files"]; raw != nil {
			if err := json.Unmarshal(raw, &files); err != nil {
				warn("fakeclaude: turns step: files: %v", err)
				return 2, true
			}
		}
		e.turnsOn(n, files, str(st["tool"]), time.Duration(ms)*time.Millisecond, c)
	case st["report"] != nil:
		e.report(str(st["report"]), c)
	case st["findings"] != nil:
		// {"findings": [{"title": ..., "area": ..., "evidence": ["shot.png"]}], "files": {"shot.png": "..."}}: a
		// test session's result (v2.23 T2): each file is written relative to the folder of $WAVEGO_FINDINGS, as
		// the evidence the findings name, then the findings as findings.json at $WAVEGO_FINDINGS.
		countTurn()
		if err := e.findings(st["findings"], st["files"], c); err != nil {
			warn("fakeclaude: findings step: %v", err)
			return 2, true
		}
	case st["ask"] != nil:
		// {"ask": ["question", ...], "default": "what it would do"}: the session writes a report with
		// STATUS: question, QUESTION: (numbered) and DEFAULT:, and ends there (v2.12 SPEC Q2). Commit first
		// with a commit step for a checkpoint.
		var qs []string
		if err := json.Unmarshal(st["ask"], &qs); err != nil {
			warn("fakeclaude: ask step: %v", err)
			return 2, true
		}
		e.report(e.askReport(qs, str(st["default"])), c)
		e.ended = top
	case st["record_prompt"] != nil:
		// {"record_prompt": "file"}: the prompt the session got is written to the file (relative to
		// $FAKECLAUDE_DIR), with no tool call shown, so a test reads what a resumed session was told.
		if err := e.recordPrompt(str(st["record_prompt"])); err != nil {
			warn("fakeclaude: record_prompt step: %v", err)
			return 2, true
		}
	case st["report_in"] != nil:
		// read before the run by reportTarget
	case st["sleep_ms"] != nil:
		var ms int
		_ = json.Unmarshal(st["sleep_ms"], &ms)
		time.Sleep(time.Duration(ms) * time.Millisecond)
	case st["burn_ms"] != nil:
		// {"burn_ms": 8000}: the session keeps one core busy that long and prints nothing, as a long
		// computation does, so only its CPU shows it is working.
		var ms int
		_ = json.Unmarshal(st["burn_ms"], &ms)
		burn(time.Duration(ms) * time.Millisecond)
	case st["touch"] != nil:
		// {"touch": "out.txt", "every_ms": 2000, "for_ms": 85000}: the session appends a line to the file every
		// every_ms for for_ms and prints nothing, so only its worktree's changes show it is working.
		var every, total int
		_ = json.Unmarshal(st["every_ms"], &every)
		_ = json.Unmarshal(st["for_ms"], &total)
		if err := e.touch(str(st["touch"]), time.Duration(every)*time.Millisecond, time.Duration(total)*time.Millisecond); err != nil {
			warn("fakeclaude: touch step: %v", err)
			return 2, true
		}
	case st["hold_mb"] != nil:
		// {"hold_mb": 64}: the session allocates that many MiB and keeps them resident until it exits, so a
		// sample of its process tree's memory sees them; follow it with sleep_ms to be sampled.
		var mb int
		_ = json.Unmarshal(st["hold_mb"], &mb)
		hold(mb)
	case st["hang"] != nil:
		for {
			time.Sleep(time.Hour)
		}
	case st["exit"] != nil:
		var n int
		_ = json.Unmarshal(st["exit"], &n)
		return n, true
	case st["kill"] != nil:
		sig, err := parseSignal(str(st["kill"]))
		if err != nil {
			warn("fakeclaude: %v", err)
			return 2, true
		}
		_ = syscall.Kill(os.Getpid(), sig)
		for {
			time.Sleep(time.Hour)
		}
	case st["merge"] != nil:
		countTurn()
		var pkgs []string
		_ = json.Unmarshal(st["merge"], &pkgs)
		e.merge(pkgs, c)
	case st["usage"] != nil:
		var u usage
		if err := json.Unmarshal(st["usage"], &u); err != nil {
			warn("fakeclaude: usage step: %v", err)
			return 2, true
		}
		if e.usage == nil {
			e.usage = &usage{}
		}
		e.usage.add(u)
	case st["agent"] != nil:
		countTurn()
		var inner []step
		if err := json.Unmarshal(st["agent"], &inner); err != nil {
			warn("fakeclaude: agent step: %v", err)
			return 2, true
		}
		return e.agent(inner, str(st["description"]))
	case st["api_error"] != nil:
		msg := fmt.Sprintf("There's an issue with the selected model (%s). It may not exist or you may not have access to it. Run --model to pick a different model.", e.s.model)
		e.s.apiErrorMessage(msg)
		e.s.result(msg, usage{}, 1, true)
		warn("[claude-code:unrecognized_model] {\"model\":%q}", e.s.model)
		return 1, true
	case st["rate_limit"] != nil:
		// {"rate_limit": {"resets_in_ms": 50}}: the session hits its usage limit, which resets that much later
		// (rounded up to the second, as the stream gives it).
		var rl struct {
			ResetsInMS int64 `json:"resets_in_ms"`
		}
		_ = json.Unmarshal(st["rate_limit"], &rl)
		at := time.Now().Add(time.Duration(rl.ResetsInMS) * time.Millisecond)
		if at.Truncate(time.Second) != at {
			at = at.Truncate(time.Second).Add(time.Second)
		}
		e.s.apiStatus, e.s.apiType = 429, "rate_limit_error"
		msg := fmt.Sprintf("You've hit your limit · resets %s (UTC)", at.UTC().Format("3:04:05pm"))
		e.s.rateLimited(at)
		e.s.syntheticError(msg, "rate_limit")
		e.s.result(msg, usage{}, e.turns+1, true)
		return 1, true
	default:
		keys := make([]string, 0, len(st))
		for k := range st {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		warn("fakeclaude: unknown step with keys %v; see cmd/fakeclaude for the steps", keys)
		return 2, true
	}
	return 0, false
}

// burnSink keeps the result of burn, so the loop is not optimized away.
var burnSink uint64

// burn keeps one core busy for d.
func burn(d time.Duration) {
	x := uint64(1)
	for deadline := time.Now().Add(d); time.Now().Before(deadline); {
		for i := 0; i < 100000; i++ {
			x = x*6364136223846793005 + 1442695040888963407
		}
	}
	burnSink = x
}

// touch appends a numbered line to rel (relative to the session's folder) every every, for total, without a
// word on the stream. every <= 0 is one second.
func (e *executor) touch(rel string, every, total time.Duration) error {
	if every <= 0 {
		every = time.Second
	}
	path := rel
	if !filepath.IsAbs(path) {
		path = filepath.Join(e.s.cwd, rel)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	deadline := time.Now().Add(total)
	for n := 1; ; n++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(f, "line %d\n", n)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil
		}
		time.Sleep(min(every, left))
	}
}

// held keeps the memory of hold_mb steps reachable until the process exits.
var held [][]byte

// hold allocates mb MiB and writes every page, so the memory is resident and not only reserved.
func hold(mb int) {
	if mb <= 0 {
		return
	}
	b := make([]byte, mb<<20)
	for i := 0; i < len(b); i += 4096 {
		b[i] = 1
	}
	held = append(held, b)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// toolInput builds the input of a tool call so the summary is where the real tool puts it.
func toolInput(name, summary string) obj {
	switch name {
	case "Bash":
		return obj{"command": summary, "description": summary}
	case "Read", "Write", "Edit":
		return obj{"file_path": summary}
	case "Grep", "Glob":
		return obj{"pattern": summary}
	default:
		return obj{"description": summary}
	}
}

func (e *executor) tool(name, summary string, d time.Duration, isErr bool, c sub) {
	id := e.toolID()
	e.s.toolUse(id, name, toolInput(name, summary), c)
	time.Sleep(d)
	out := "ok"
	if isErr {
		out = "Exit code 1\nfakeclaude: " + summary + " failed"
	}
	e.s.toolResult(id, out, isErr, name, c)
}

// turnsOn takes n turns, each one call of tool (Read when "") on the next of files ("." without files), and
// sleeps pause after each call returned.
func (e *executor) turnsOn(n int, files []string, tool string, pause time.Duration, c sub) {
	if tool == "" {
		tool = "Read"
	}
	if len(files) == 0 {
		files = []string{"."}
	}
	for i := 0; i < n; i++ {
		if c.parentTool == "" {
			e.turns++
		}
		e.tool(tool, files[i%len(files)], 0, false, c)
		time.Sleep(pause)
	}
}

func (e *executor) write(rel, text string, c sub) {
	path := rel
	if !filepath.IsAbs(path) {
		path = filepath.Join(e.s.cwd, rel)
	}
	id := e.toolID()
	e.s.toolUse(id, "Write", obj{"file_path": path, "content": text}, c)
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		err = os.WriteFile(path, []byte(text), 0o644)
	}
	if err != nil {
		e.s.toolResult(id, err.Error(), true, "Write", c)
		return
	}
	e.s.toolResult(id, "File created successfully at: "+path, false, "Write", c)
}

// findings writes the evidence files next to $WAVEGO_FINDINGS, then the findings there, each as a Write call.
func (e *executor) findings(list, files json.RawMessage, c sub) error {
	path := e.ctx.findings
	if path == "" {
		return errors.New("$WAVEGO_FINDINGS is not set: only a test session writes findings")
	}
	var fs []json.RawMessage
	if err := json.Unmarshal(list, &fs); err != nil {
		return fmt.Errorf("findings: want a list: %v", err)
	}
	var evidence map[string]string
	if files != nil {
		if err := json.Unmarshal(files, &evidence); err != nil {
			return fmt.Errorf("files: want an object of relative path to text: %v", err)
		}
	}
	names := make([]string, 0, len(evidence))
	for name := range evidence {
		if filepath.IsAbs(name) || !filepath.IsLocal(name) {
			return fmt.Errorf("files: %q is not a path inside the findings folder", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e.write(filepath.Join(filepath.Dir(path), name), evidence[name], c)
	}
	if fs == nil {
		fs = []json.RawMessage{}
	}
	b, err := json.MarshalIndent(fs, "", "  ")
	if err != nil {
		return err
	}
	e.write(path, string(b)+"\n", c)
	return nil
}

// bash shows one Bash call and runs the git commands behind it in order.
func (e *executor) bash(c sub, shown string, cmds ...[]string) bool {
	id := e.toolID()
	e.s.toolUse(id, "Bash", obj{"command": shown, "description": shown}, c)
	var out []string
	for _, cmd := range cmds {
		o, err := git(e.s.cwd, cmd...)
		if o != "" {
			out = append(out, o)
		}
		if err != nil {
			out = append(out, err.Error())
			e.s.toolResult(id, strings.Join(out, "\n"), true, "Bash", c)
			return false
		}
	}
	e.s.toolResult(id, strings.Join(out, "\n"), false, "Bash", c)
	return true
}

// merge merges wt/<prefix>/<pkg> for each package with --no-ff; with no packages, every wt/<prefix>/
// branch of this run not yet merged into HEAD, so two runs of one repository never mix. A conflict is
// aborted and shown as a failed tool call.
func (e *executor) merge(pkgs []string, c sub) {
	var branches []string
	if len(pkgs) == 0 {
		out, _ := git(e.s.cwd, "for-each-ref", "--no-merged=HEAD", "--format=%(refname:short)", "refs/heads/wt/"+e.ctx.prefix+"/")
		for _, b := range strings.Split(out, "\n") {
			if b != "" {
				branches = append(branches, b)
			}
		}
	}
	for _, p := range pkgs {
		out, _ := git(e.s.cwd, "for-each-ref", "--format=%(refname:short)", "refs/heads/wt/*/"+p)
		b, _, _ := strings.Cut(out, "\n")
		if b == "" {
			b = "wt/" + e.ctx.prefix + "/" + p
		}
		branches = append(branches, b)
	}
	sort.Strings(branches)
	for _, b := range branches {
		if !e.bash(c, "git merge --no-ff --no-edit "+b, []string{"merge", "--no-ff", "--no-edit", "-q", b}) {
			_, _ = git(e.s.cwd, "merge", "--abort")
		}
	}
}

// report writes the report where report_in says and makes it the final result text.
func (e *executor) report(text string, c sub) {
	e.final = text
	legacy := filepath.Join(".claude", "runs", e.ctx.prefix, e.ctx.pkg+".report.md")
	var path string
	switch e.reportIn {
	case "main":
		path = filepath.Join(e.ctx.mainTop, legacy)
	case "worktree":
		path = filepath.Join(e.ctx.top, legacy)
	default:
		path = e.ctx.reportTo
	}
	if path != "" {
		e.write(path, text, c)
	}
}

// askReport is a package report that asks the questions.
func (e *executor) askReport(qs []string, def string) string {
	var b strings.Builder
	commit, err := git(e.s.cwd, "rev-parse", "--short", "HEAD")
	if err != nil {
		commit = "none"
	}
	fmt.Fprintf(&b, "PACKAGE: %s\nSTATUS: question\nCOMMIT: %s\nQUESTION:\n", e.ctx.pkg, commit)
	for i, q := range qs {
		fmt.Fprintf(&b, "%d. %s\n", i+1, q)
	}
	if def != "" {
		fmt.Fprintf(&b, "DEFAULT: %s\n", def)
	}
	b.WriteString("QUESTIONS FOR A PERSON: none\n")
	return b.String()
}

// recordPrompt writes the session's prompt to file, relative to $FAKECLAUDE_DIR (or the working directory
// without one).
func (e *executor) recordPrompt(file string) error {
	if !filepath.IsAbs(file) {
		base := e.ctx.fakeDir
		if base == "" {
			base = e.s.cwd
		}
		file = filepath.Join(base, file)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(e.prompt), 0o644)
}

func (e *executor) agent(inner []step, desc string) (int, bool) {
	if desc == "" {
		desc = "fake subagent"
	}
	id := e.toolID()
	c := sub{parentTool: id, agentID: randHex(9)[:17], agentType: "general-purpose", desc: desc}
	e.s.toolUse(id, "Agent", obj{"description": desc, "prompt": desc, "subagent_type": c.agentType}, sub{})
	e.s.system("task_started", obj{"task_id": c.agentID, "tool_use_id": id, "description": desc,
		"subagent_type": c.agentType, "task_type": "local_agent"})
	start := time.Now()
	for _, st := range inner {
		if code, stop := e.do(st, c); stop {
			return code, true
		}
	}
	e.s.system("task_notification", obj{"task_id": c.agentID, "tool_use_id": id, "description": desc,
		"status": "completed", "usage": obj{"total_tokens": 1000, "tool_uses": len(inner),
			"duration_ms": time.Since(start).Milliseconds()}})
	e.s.toolResult(id, []any{obj{"type": "text", "text": "subagent done"}}, false, "Agent", sub{})
	return 0, false
}

func parseSignal(name string) (syscall.Signal, error) {
	switch strings.TrimPrefix(strings.ToUpper(name), "SIG") {
	case "KILL":
		return syscall.SIGKILL, nil
	case "TERM":
		return syscall.SIGTERM, nil
	case "INT":
		return syscall.SIGINT, nil
	case "HUP":
		return syscall.SIGHUP, nil
	case "SEGV":
		return syscall.SIGSEGV, nil
	case "ABRT":
		return syscall.SIGABRT, nil
	}
	return 0, fmt.Errorf("kill step: unknown signal %q; use SIGKILL, SIGTERM, SIGINT, SIGHUP, SIGSEGV or SIGABRT", name)
}

// git runs git in dir and returns its trimmed output.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	out := strings.TrimSpace(buf.String())
	if err != nil {
		return out, fmt.Errorf("git %s: %v", strings.Join(args, " "), err)
	}
	return out, nil
}
