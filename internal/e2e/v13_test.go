package e2e

// The end-to-end scenarios of docs/v1.3/SPEC.md: sessions without scopes are measured from their process tree
// and said to be uncapped, the queue learns from them at once, --require-cap refuses, the pressure guard stops
// the youngest session and the run still finishes, a budget stops a run that resume --budget finishes, the
// owner's notify command gets its variables, and `wavego allow` reaches wave_projects without a restart.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// holdMB and holdMS make a fake session hold memory long enough to be sampled: the first sample after the
// start is one second in (v1.3 SPEC §3), the next ones every 2.5s (a quarter of the harness's 10s stall
// timeout). The memory is taken first, before any git command, which can take a second on a busy machine; a
// hold longer than one period is sampled even when the session starts late and misses the first sample.
const (
	holdMB = 32
	holdMS = 4000
)

// heldPkg is a package that holds memory a while, then writes, commits and reports done.
func heldPkg(pkg string) []Step {
	return append([]Step{{"hold_mb": holdMB}, {"sleep_ms": holdMS}}, donePkg(pkg)...)
}

// heldIntegration is the integration of batch n that holds memory a while, merges the batch and reports done.
func heldIntegration(n int) []Step {
	return []Step{{"hold_mb": holdMB}, {"sleep_ms": holdMS}, {"merge": []string{}},
		{"report": fmt.Sprintf("BATCH: %d\nSTATUS: done\n", n)}}
}

// holdEverySession gives every package and integration of Batches a session that is long enough to measure.
func holdEverySession(h *Harness) {
	for n, b := range Batches {
		for _, p := range b {
			h.Script(p, heldPkg(p))
		}
		h.Script(fmt.Sprintf("integrate-%d", n+1), heldIntegration(n+1))
	}
}

// sessions lists every package and integration of Batches.
func sessions() []string {
	var out []string
	for n, b := range Batches {
		out = append(out, b...)
		out = append(out, string(core.IntegrationPkg(n+1)))
	}
	return out
}

// peaks returns the mem.peak events of pkg.
func peaks(t *testing.T, evs []core.Event, pkg string) []core.MemPeakData {
	t.Helper()
	var out []core.MemPeakData
	for _, e := range evs {
		if e.Type == core.EvMemPeak && string(e.Pkg) == pkg {
			var d core.MemPeakData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
	}
	return out
}

// TestE2EUncappedMeasuredAndLearned: with memory.cap on and no scopes, every session runs uncapped and says
// so (session.started, one warning, status), is measured from its process tree with a peak above zero, and the
// queue learns from the first batch at once: the second batch already gets a lower estimate, and `wavego queue`
// shows the learned figure after the run (v1.3 G1, G2, G3, G5).
func TestE2EUncappedMeasuredAndLearned(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.NoScopes()
	h.EditConfig("default_estimate = \"1G\"\n", "default_estimate = \"4G\"\n")
	h.EditConfig("cap = false\n", "cap = true\n")
	holdEverySession(h)

	if out := mustRun(t, h, 0, "queue"); strings.Contains(out, "learned from") {
		t.Fatalf("the queue learned something before any run:\n%s", out)
	}
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	st, evs := state(t, h)

	for _, pkg := range sessions() {
		ps := peaks(t, evs, pkg)
		if len(ps) != 1 {
			t.Errorf("%s: %d mem.peak events, want 1\n%s", pkg, len(ps), dump(t, h))
			continue
		}
		if ps[0].CgroupBytes < holdMB<<20 {
			t.Errorf("%s: peak %d bytes, want at least the %d MiB the session held", pkg, ps[0].CgroupBytes, holdMB)
		}
	}
	for _, e := range evs {
		if e.Type != core.EvSessionStarted {
			continue
		}
		var d core.SessionStartedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		if d.Capped || d.Measured != core.MeasuredTree || d.UncappedWhy == "" {
			t.Errorf("session.started of %s: capped %v, measured %q, why %q; want uncapped, tree and a reason",
				e.Pkg, d.Capped, d.Measured, d.UncappedWhy)
		}
	}
	warned := 0
	for _, e := range evs {
		if e.Type == core.EvWarning && strings.Contains(string(e.Data), "without a memory cap") {
			warned++
		}
	}
	if warned != 1 {
		t.Errorf("%d warnings that a session runs without a memory cap, want one per run\n%s", warned, dump(t, h))
	}
	if out := mustRun(t, h, 0, "status", st.ID); !strings.Contains(out, "uncapped") {
		t.Errorf("status does not mark the uncapped sessions:\n%s", out)
	}

	// The first batch was estimated at the default; 2.1, after it, at what the first batch measured.
	first, later := peaks(t, evs, "1.1"), peaks(t, evs, "2.1")
	if len(first) == 1 && first[0].Estimate != 4<<30 {
		t.Errorf("1.1 estimated at %d, want the default 4G", first[0].Estimate)
	}
	if len(first) == 1 && len(later) == 1 && later[0].Estimate >= first[0].Estimate {
		t.Errorf("2.1 estimated at %d, want below the first batch's %d: learned from its peaks", later[0].Estimate, first[0].Estimate)
	}
	out := mustRun(t, h, 0, "queue")
	learned := false
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 3 && f[1] == "package" && strings.Contains(l, "learned from") {
			learned = true
			if f[2] == "4G" || f[2] == "4.0G" {
				t.Errorf("the learned estimate is still the default: %q", l)
			}
		}
	}
	if !learned {
		t.Errorf("wavego queue shows no learned estimate for the project's packages:\n%s", out)
	}
}

// TestE2ERequireCapRefuses: with --require-cap and no scopes, no session starts and the run says why.
func TestE2ERequireCapRefuses(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.NoScopes()
	h.EditConfig("cap = false\n", "cap = true\n")
	out, code := h.Run("run", Plan, "--all", "--require-cap")
	if code == 0 {
		t.Fatalf("a run with --require-cap and no scopes exited 0\n%s\n%s", out, dump(t, h))
	}
	if c := h.Calls(); len(c) != 0 {
		t.Errorf("%d sessions started although a cap was required and none can be made", len(c))
	}
	all := out + h.Stderr + dump(t, h)
	if !strings.Contains(all, "cap is required") {
		t.Errorf("the refusal does not say a cap is required:\n%s", all)
	}
}

// TestE2EPressureStopsYoungest: with available memory below memory.floor, the guard stops the youngest
// session, its package goes back to the queue and is resumed with the note, and once memory is back the run
// finishes (v1.3 G4).
func TestE2EPressureStopsYoungest(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.EditConfig("cap = false\n", "cap = false\nfloor = \"50G\"\n") // above the 48G the fake meminfo has
	h.Script("1.2", []Step{
		{"write": "fake/1.2.txt", "text": "change for 1.2\n"},
		{"commit": Prefix + "(1.2): change"},
		{"hold_mb": 16},
		{"sleep_ms": 30000}, // stopped by the guard long before
		{"report": "PACKAGE: 1.2\nSTATUS: done\n"},
	})
	id, _ := background(t, h, "run", Plan, "--all", "--detach")
	evs := waitRun(t, h, id, "a pressure stop", has(core.EvMemPressure, ""))
	h.SetMemAvailable(60 << 30)
	evs = waitRun(t, h, id, "the end", ended(core.EvRunFinished))
	assertFinished(t, h)
	st := core.Fold(evs)

	var stops []core.MemPressureData
	for _, e := range evs {
		if e.Type == core.EvMemPressure {
			var d core.MemPressureData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			stops = append(stops, d)
		}
	}
	if len(stops) != 1 || stops[0].StoppedPkg != "1.2" || stops[0].Floor != 50<<30 || stops[0].Available >= stops[0].Floor {
		t.Fatalf("mem.pressure %+v, want one stop of 1.2 below the 50G floor\n%s", stops, dump(t, h))
	}
	pressured := false
	for _, e := range evs {
		if e.Type == core.EvSessionExited && e.Pkg == "1.2" {
			var d core.SessionExitedData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			pressured = pressured || d.Pressure
		}
	}
	if !pressured {
		t.Errorf("no session.exited of 1.2 says the guard stopped it")
	}
	calls := callsOf(h, "1.2")
	if len(calls) != 2 {
		t.Fatalf("%d sessions of 1.2, want 2 (the stopped one and its resume)", len(calls))
	}
	if calls[1].Resume != calls[0].SessionID || calls[1].Prompt != sched.PressureNote {
		t.Errorf("1.2 resumed with %q and %q, want session %q and the note %q", calls[1].Resume, calls[1].Prompt,
			calls[0].SessionID, sched.PressureNote)
	}
	if p := pkgState(st, "1.2"); p == nil || p.Pressure != 1 {
		t.Errorf("1.2: %+v, want one pressure stop", p)
	}
	if c := callsOf(h, "1.1"); len(c) != 1 {
		t.Errorf("1.1 ran %d times, want once: only the youngest session is stopped", len(c))
	}
}

// TestE2EBudgetStopsThenResume: a budget below the plan's cost drains the run after the first batch, no
// integration starts and the run ends stopped with the reason; resume --budget with more finishes it (v1.3 G9).
func TestE2EBudgetStopsThenResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	// Every fake session costs $0.01: the two packages of batch 1 reach $0.015.
	out, code := h.Run("run", Plan, "--all", "--budget", "0.015")
	if code == 0 {
		t.Fatalf("a run over its budget exited 0\n%s\n%s", out, dump(t, h))
	}
	st, evs := state(t, h)
	if st.Status != core.RunStopped || !strings.Contains(st.Reason, "budget") {
		t.Fatalf("run %s (%q), want stopped by the budget\n%s", st.Status, st.Reason, dump(t, h))
	}
	if !strings.Contains(st.Reason, "wavego resume") {
		t.Errorf("the reason %q does not say how to continue", st.Reason)
	}
	drained := false
	for _, e := range evs {
		if e.Type == core.EvRunDraining {
			var d core.ByData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			drained = drained || d.By == "budget"
		}
	}
	if !drained {
		t.Errorf("no run.draining by budget\n%s", dump(t, h))
	}
	if n := count(evs, core.EvIntegrationStarted, ""); n != 0 {
		t.Errorf("%d integrations started after the budget was reached", n)
	}
	for _, p := range []string{"1.1", "1.2"} {
		if ps := pkgState(st, p); ps == nil || ps.Status != core.PkgDone {
			t.Errorf("%s: %+v, want done: running sessions finish", p, ps)
		}
	}

	// The same budget is refused; a larger one finishes the run.
	if _, code := h.Run("resume", st.ID); code == 0 {
		t.Errorf("resume without a larger budget exited 0")
	}
	mustRun(t, h, 0, "resume", st.ID, "--budget", "1")
	assertFinished(t, h)
}

// TestE2ENotifyCommand: the owner's notify command runs when the run ends, with the run's variables set, and
// a notify.sent event records it (v1.3 G7).
func TestE2ENotifyCommand(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	got := filepath.Join(h.Root, "notified.env")
	script := filepath.Join(h.Root, "notify.sh")
	h.WriteExecutable(script, []byte("#!/bin/sh\nenv | grep '^WAVEGO_' | sort >> "+got+"\necho --- >> "+got+"\n"))
	h.EditConfig("desktop = false\n", "desktop = false\ncommand = \""+script+"\"\n")
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	st, evs := state(t, h)

	b, err := os.ReadFile(got)
	if err != nil {
		t.Fatalf("the notify command did not run: %v\n%s", err, dump(t, h))
	}
	first, _, _ := strings.Cut(string(b), "---\n")
	vars := map[string]string{}
	for _, l := range strings.Split(first, "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			vars[k] = v
		}
	}
	want := map[string]string{"WAVEGO_RUN_ID": st.ID, "WAVEGO_STATUS": core.RunFinished, "WAVEGO_COST": "0.05"}
	for k, v := range want {
		if vars[k] != v {
			t.Errorf("%s = %q, want %q\n%s", k, vars[k], v, b)
		}
	}
	if vars["WAVEGO_PROJECT"] == "" {
		t.Errorf("WAVEGO_PROJECT is empty\n%s", b)
	}
	if _, ok := vars["WAVEGO_REASON"]; !ok {
		t.Errorf("WAVEGO_REASON is not set\n%s", b)
	}
	if r := vars["WAVEGO_REPORT"]; filepath.Base(r) != "RUN-REPORT.md" || !strings.HasPrefix(r, h.Home) {
		t.Errorf("WAVEGO_REPORT = %q, want the run report in the store", r)
	}
	sent := false
	for _, e := range evs {
		if e.Type == core.EvNotifySent {
			var d core.NotifySentData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			if d.Kind == "desktop" {
				t.Errorf("a desktop notification was tried with notify.desktop = false")
			}
			sent = sent || (d.Kind == "command" && d.OK)
		}
	}
	if !sent {
		t.Errorf("no notify.sent of the command with ok\n%s", dump(t, h))
	}
}

// mcpClient talks to one `wavego mcp` process over its stdin and stdout.
type mcpClient struct {
	t    *testing.T
	in   io.WriteCloser
	out  *bufio.Scanner
	next int
}

// startMCP starts `wavego mcp` with the harness's environment; it is stopped when the test ends.
func startMCP(t *testing.T, h *Harness) *mcpClient {
	t.Helper()
	cmd := exec.Command(h.Wavego, "mcp")
	cmd.Dir = h.Root
	cmd.Env = h.Env
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	c := &mcpClient{t: t, in: in, out: sc}
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return c
}

func (c *mcpClient) send(msg map[string]any) {
	c.t.Helper()
	b, err := json.Marshal(msg)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.in.Write(append(b, '\n')); err != nil {
		c.t.Fatalf("writing to wavego mcp: %v", err)
	}
}

// call sends a request and returns its result; the test fails on an error answer.
func (c *mcpClient) call(method string, params any) json.RawMessage {
	c.t.Helper()
	c.next++
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.next, "method": method, "params": params})
	for c.out.Scan() {
		var resp struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(c.out.Bytes(), &resp); err != nil {
			c.t.Fatalf("wavego mcp wrote a line that is not JSON: %q", c.out.Text())
		}
		if resp.ID != c.next {
			continue
		}
		if resp.Error != nil {
			c.t.Fatalf("%s: %s", method, resp.Error.Message)
		}
		return resp.Result
	}
	c.t.Fatalf("wavego mcp ended before answering %s: %v", method, c.out.Err())
	return nil
}

// tool calls a tool and returns the text of its answer.
func (c *mcpClient) tool(name string, args map[string]any) string {
	c.t.Helper()
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(c.call("tools/call", map[string]any{"name": name, "arguments": args}), &r); err != nil {
		c.t.Fatal(err)
	}
	var b strings.Builder
	for _, x := range r.Content {
		b.WriteString(x.Text)
	}
	if r.IsError {
		c.t.Fatalf("%s answered an error: %s", name, b.String())
	}
	return b.String()
}

// TestE2EAllowThenProjects: `wavego allow --parent` on the folder holding the repository makes it appear in
// wave_projects of a server that was already running, with its plan; --remove takes it out again (v1.3 G6).
func TestE2EAllowThenProjects(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	mcp := startMCP(t, h)
	if out := mcp.tool("wave_projects", map[string]any{}); strings.Contains(out, h.Repo) {
		t.Fatalf("wave_projects lists the repository before it is allowed:\n%s", out)
	}

	mustRun(t, h, 0, "allow", h.Root, "--parent")
	list := mustRun(t, h, 0, "allow", "--list")
	if !strings.Contains(list, h.Root) || !strings.Contains(list, h.Repo) {
		t.Errorf("allow --list does not show the folder and the repository it covers:\n%s", list)
	}
	out := mcp.tool("wave_projects", map[string]any{})
	if !strings.Contains(out, h.Repo) || !strings.Contains(out, Plan) {
		t.Errorf("wave_projects does not list the allowed repository and its plan without a restart:\n%s", out)
	}
	cfg, err := os.ReadFile(h.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), "stall_timeout = \"10s\"") || !strings.Contains(string(cfg), "[notify]") {
		t.Errorf("allow changed more than the [mcp] table:\n%s", cfg)
	}

	mustRun(t, h, 0, "allow", h.Root, "--parent", "--remove")
	if out := mcp.tool("wave_projects", map[string]any{}); strings.Contains(out, h.Repo) {
		t.Errorf("wave_projects still lists the repository after --remove:\n%s", out)
	}
}
