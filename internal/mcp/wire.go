package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
)

// The MCP wire (docs/MCP.md): newline-delimited JSON-RPC 2.0, one object per line. Requests
// carry an id and get exactly one answer; notifications carry none and are never answered.

// ProtocolVersions are the MCP protocol versions wavego knows, newest first. initialize answers with the
// version the client asked for when it is one of these, else with the first.
var ProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// maxLine is the longest line the server reads; a longer one is answered as a parse error.
const maxLine = 4 << 20

// toolDef is one tool as tools/list gives it.
type toolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// toolDefs are the tools in the order of Tools, with their input schemas written by hand.
var toolDefs = []toolDef{
	{ToolProjects, "List the repositories wavego may run in (mcp.allow_repos) and their plans that have a " +
		"RUN.tsv, with each plan's active run and its waiting runs; each repository carries wavego_version, the " +
		"build of wavego that answers.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"repo":{"type":"string","description":"only this repository (absolute path); default every allowed one"}` +
			`},"additionalProperties":false}`)},
	{ToolStart, "Start a detached run of a plan: every batch, or the packages named as one batch. With after, " +
		"the run waits for an earlier run (a run id or a plan folder) to finish, then merges its branch and starts. " +
		"Returns the run id at once; follow it with wave_status.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"repo":{"type":"string","description":"the repository, an absolute path listed in mcp.allow_repos"},` +
			`"plan":{"type":"string","description":"the plan folder relative to the repository, such as docs/demo, or the name of a stored plan (wave_plan); store:<name> when a folder has the same name"},` +
			`"packages":{"type":"array","items":{"type":"string"},"description":"packages to run as one batch; empty runs every batch (--all)"},` +
			`"pr":{"type":"string","enum":["none","plan","batch"],"description":"pull requests: none, plan or batch; default the plan's"},` +
			`"max":{"type":"integer","minimum":0,"description":"sessions of this run at once; default run.max of the config"},` +
			`"after":{"type":"string","description":"start once this run (a run id or a plan folder) finishes; the new run waits until then and runs every batch"},` +
			`"branch":{"type":"string","description":"with after: the branch the waiting run works on, which must exist; default feat/<prefix>"},` +
			`"prepare":{"type":"boolean","description":"first make the branch feat/<prefix> and commit the plan folder alone (a stored plan: only the branch); refused when anything outside the plan folder is uncommitted"}` +
			`},"required":["repo","plan"],"additionalProperties":false}`)},
	planDef,
	{ToolStatus, "The state of one run, or of every active or waiting run: batches with the state of their " +
		"integration, packages, states, queue positions, what a waiting run waits for, and for an active run the " +
		"forecast finish and cost (or why there is none); with no run, a last line of the totals of the active runs. " +
		"Small; never waits.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"run":{"type":"string","description":"a run id; default every active or waiting run"},` +
			`"repo":{"type":"string","description":"only the active or waiting runs of this repository"}` +
			`},"additionalProperties":false}`)},
	{ToolReport, "The run summary: status, outcome, the package table, totals, warnings, questions for a " +
		"person, what is left to do, and the list of reports that can be asked for. With full the whole run report " +
		"(RUN-REPORT.md); with pkg one package's report. Reading a finished run's report marks the run read.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"run":{"type":"string","description":"the run id"},` +
			`"pkg":{"type":"string","description":"one package's report (such as 1.2, or batch-1 for an integration); default the run summary"},` +
			`"full":{"type":"boolean","description":"the whole run report (RUN-REPORT.md) instead of the summary"}` +
			`},"required":["run"],"additionalProperties":false}`)},
	{ToolStop, "Stop a run: drain (finish the running sessions, start no more), or with now=true stop the " +
		"sessions at once. A waiting run is cancelled.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"run":{"type":"string","description":"the run id"},` +
			`"now":{"type":"boolean","description":"stop the sessions now instead of draining"}` +
			`},"required":["run"],"additionalProperties":false}`)},
	{ToolResume, "Resume a stopped run in the background. Returns at once; follow it with wave_status. Set " +
		"reload_plan after wave_plan put revised a stored plan whose run stopped: the run takes the stored plan " +
		"again instead of its own copy; refused for a run of a plan folder in the repository.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"run":{"type":"string","description":"the run id of a stopped run"},` +
			`"max":{"type":"integer","minimum":0,"description":"sessions at once; default as the run started"},` +
			`"unhold":{"type":"array","items":{"type":"string"},"description":"package ids of the run whose hold to release, or [\"all\"]; the plan is not changed"},` +
			`"reload_plan":{"type":"boolean","description":"for a run of a stored plan: take the stored plan again (after wave_plan put revised it) instead of the run's copy; refused for a plan folder of the repository"},` +
			`"note":{"type":"string","description":"the owner's own note, in the owner's words from this conversation, given to every session this resume starts or continues under \"A note from the owner\"; never write one for the owner"},` +
			`"mem":{"type":"array","items":{"type":"string"},"description":"a higher memory cap for a package's session in this resume, as package=size, such as 2.1=16G; only when its work really needs the memory, never for a command that runs away"}` +
			`},"required":["run"],"additionalProperties":false}`)},
	{ToolQueue, "The machine's session queue: what runs, what waits and why, the containers that are up or waited for, a pause with its end time, and " +
		"the memory estimate per project, kind and class of session.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"repo":{"type":"string","description":"only the sessions of this repository's runs"}` +
			`},"additionalProperties":false}`)},
	{ToolLand, "Land pull requests: call it when the owner asked in this conversation to land or merge them. wavego " +
		"fixes the open comments and failing checks, waits for CI and merges. The owner's word to land is enough: " +
		"set reviewed then, and do not ask whether they reviewed; whether to review is theirs to decide. Without " +
		"reviewed a pull request with no answer on GitHub is skipped; an answer on GitHub, such as /hold, always wins. With " +
		"dry_run it returns what would happen to each pull request; otherwise it starts a detached land run and " +
		"returns its run id at once; follow it with wave_status and wave_report. note carries the owner's own words " +
		"from this conversation to every fix session, such as \"keep the old function name\"; never write one for " +
		"the owner.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"repo":{"type":"string","description":"the repository, an absolute path listed in mcp.allow_repos"},` +
			`"prs":{"type":"array","items":{"type":"integer","minimum":1},"description":"pull request numbers; default the open ones wavego recorded for this repository"},` +
			`"all":{"type":"boolean","description":"every open pull request of the signed-in user instead"},` +
			`"dry_run":{"type":"boolean","description":"only say what would happen to each pull request; changes nothing"},` +
			`"no_merge":{"type":"boolean","description":"do everything except the merge"},` +
			`"reviewed":{"type":"boolean","description":"the owner's say-so: set it when the owner asked in this conversation to land these pull requests, whether or not they reviewed them; never on your own idea. A pull request with no answer on GitHub is then landed"},` +
			`"note":{"type":"string","description":"the owner's own words from this conversation, given to every fix session of the land under \"A note from the owner\"; never write one for the owner; at most 2000 characters"}` +
			`},"required":["repo"],"additionalProperties":false}`)},
	answerDef,
	{ToolFlow, "Flows: an ordered list of stored plans of one repository that wavego runs and lands on its own, " +
		"each plan starting once the earlier plans it overlaps have merged. Use create only on the owner's word in " +
		"this conversation: making a flow is the owner's blessing, and every land it starts counts as reviewed; with " +
		"dry_run create checks the plans and returns the lanes without writing anything. Use status for one flow and to answer \"when will this flow be done?\" (finish_line says it), " +
		"list for the flows of a repository, stop to start no new run or land, resume to take a stopped flow up again. " +
		"Use add, also only on the owner's word in this conversation, to put more stored plans at the end of a flow " +
		"that has not ended: each waits for the plans of the flow it overlaps that have not merged; with dry_run add " +
		"returns the new lanes without writing anything.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"action":{"type":"string","enum":["create","status","list","stop","resume","add"],"description":"create, status, list, stop, resume or add"},` +
			`"repo":{"type":"string","description":"the repository, an absolute path listed in mcp.allow_repos; create and list"},` +
			`"plans":{"type":"array","items":{"type":"string"},"description":"create and add: the stored plans' names (wave_plan), in the order they should land"},` +
			`"name":{"type":"string","description":"create: the flow's name; default the date and time of its id"},` +
			`"branch":{"type":"boolean","description":"create: run and land every plan into a new branch flow/<name> and open one pull request from it at the end, never landed by the flow"},` +
			`"dry_run":{"type":"boolean","description":"create and add: check the plans and return the lanes; writes and starts nothing"},` +
			`"flow":{"type":"string","description":"status, stop, resume and add: the flow id"}` +
			`},"required":["action"],"additionalProperties":false}`)},
	{ToolSync, "Bring a repository's main folder up to date: switch it to the branch (default the remote's " +
		"default branch), fetch and fast-forward it to the remote's. It never stashes, discards, resets or forces: " +
		"it refuses and changes nothing when it finds changes, a merge or rebase in progress, local commits not on " +
		"the remote, or a run or land working in the main folder, and names what it found.",
		json.RawMessage(`{"type":"object","properties":{` +
			`"repo":{"type":"string","description":"the repository, an absolute path listed in mcp.allow_repos"},` +
			`"branch":{"type":"string","description":"the branch to switch to and fast-forward; default the remote's default branch"}` +
			`},"required":["repo"],"additionalProperties":false}`)},
	ticketsDef,
	testDef,
	lookDef,
	tidyDef,
	progressDef,
}

// call runs one tool with its raw arguments. ok is false when the tool does not exist.
func (s *server) call(ctx context.Context, name string, args json.RawMessage) (out []content, ok bool, err error) {
	if !slices.Contains(Tools, name) {
		return nil, false, nil
	}
	if err := s.reload(); err != nil {
		return nil, true, err
	}
	switch name { // the tools that answer more than text
	case ToolLook:
		return run(ctx, args, s.look)
	case ToolProgress:
		return run(ctx, args, s.progress)
	}
	text, ok, err := s.callText(ctx, name, args)
	out = []content{{Text: text}}
	if err == nil {
		if note := s.staleNote(ctx, name); note != "" {
			out = append(out, content{Text: note})
		}
	}
	return out, ok, err
}

// callText runs a tool that answers one text.
func (s *server) callText(ctx context.Context, name string, args json.RawMessage) (out string, ok bool, err error) {
	switch name {
	case ToolProjects:
		return run(ctx, args, s.projects)
	case ToolStart:
		return run(ctx, args, s.start)
	case ToolPlan:
		return run(ctx, args, s.plan)
	case ToolStatus:
		return run(ctx, args, s.status)
	case ToolReport:
		return run(ctx, args, s.report)
	case ToolStop:
		return run(ctx, args, s.stop)
	case ToolResume:
		return run(ctx, args, s.resume)
	case ToolQueue:
		return run(ctx, args, s.queue)
	case ToolLand:
		return run(ctx, args, s.land)
	case ToolAnswer:
		return run(ctx, args, s.answer)
	case ToolFlow:
		return run(ctx, args, s.flow)
	case ToolSync:
		return run(ctx, args, s.sync)
	case ToolTickets:
		return run(ctx, args, s.tickets)
	case ToolTest:
		return run(ctx, args, s.test)
	case ToolTidy:
		return run(ctx, args, s.tidy)
	}
	return "", false, nil
}

// run decodes the arguments into T, refusing unknown fields, and calls the tool.
func run[T, R any](ctx context.Context, args json.RawMessage, f func(context.Context, T) (R, error)) (R, bool, error) {
	var in T
	if len(bytes.TrimSpace(args)) > 0 && !bytes.Equal(bytes.TrimSpace(args), []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(args))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			var none R
			return none, true, fmt.Errorf("invalid arguments: %v; tools/list gives the input schema", err)
		}
	}
	out, err := f(ctx, in)
	return out, true, err
}

// ---- messages ----

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// content is one part of a tool's answer: a JPEG when Image is set, else Text.
type content struct {
	Text  string `json:"text"`
	Image []byte `json:"-"`
}

// MarshalJSON writes the part as MCP's text or image content.
func (c content) MarshalJSON() ([]byte, error) {
	if c.Image != nil {
		return json.Marshal(struct {
			Type     string `json:"type"`
			Data     []byte `json:"data"` // base64, as encoding/json writes bytes
			MimeType string `json:"mimeType"`
		}{"image", c.Image, "image/jpeg"})
	}
	return json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{"text", c.Text})
}

type callResult struct {
	Content []content `json:"content"`
	IsError bool      `json:"isError"`
}

var nullID = json.RawMessage("null")

// Serve speaks MCP on in and out until in ends or ctx is done. Nothing but protocol lines is written to out.
func Serve(ctx context.Context, d Deps, in io.Reader, out io.Writer) error {
	if d.Store == nil {
		return errors.New("mcp: no store; this is a bug in wavego")
	}
	s := newServer(d)
	s.repairPlans()
	lines := make(chan []byte)
	readErr := make(chan error, 1)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		r := bufio.NewReaderSize(in, 64<<10)
		for {
			line, err := readLine(r)
			if line != nil {
				select {
				case lines <- line:
				case <-stop:
					return
				}
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()
	w := bufio.NewWriter(out)
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readErr:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("mcp: read: %w", err)
		case line := <-lines:
			resp := s.handle(ctx, line)
			if resp == nil {
				continue
			}
			b, err := json.Marshal(resp)
			if err != nil {
				b, _ = json.Marshal(response{JSONRPC: "2.0", ID: resp.ID,
					Error: &rpcError{Code: codeInternal, Message: "encode the answer: " + err.Error()}})
			}
			// json.Marshal escapes every control character, so b is one line.
			w.Write(b)
			w.WriteByte('\n')
			if err := w.Flush(); err != nil {
				return fmt.Errorf("mcp: write: %w", err)
			}
		}
	}
}

// readLine reads one line without its newline. A line longer than maxLine is skipped and returned as a
// single zero byte, which handle answers as a parse error.
func readLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	tooLong := false
	for {
		chunk, err := r.ReadSlice('\n')
		if !tooLong {
			buf = append(buf, chunk...)
			if len(buf) > maxLine {
				tooLong, buf = true, nil
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if tooLong {
			// a line the server cannot read: answer it as unparsable
			return []byte{0}, err
		}
		if len(buf) == 0 && err != nil {
			return nil, err
		}
		return bytes.TrimRight(buf, "\r\n"), err
	}
}

// handle answers one line; nil means no answer (a notification, a blank line, a response from the client).
func (s *server) handle(ctx context.Context, line []byte) *response {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil
	}
	if line[0] == '[' {
		return &response{JSONRPC: "2.0", ID: nullID,
			Error: &rpcError{Code: codeInvalidRequest, Message: "batches are not supported; send one request per line"}}
	}
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		return &response{JSONRPC: "2.0", ID: nullID, Error: &rpcError{Code: codeParse, Message: "parse error: " + err.Error()}}
	}
	isRequest := len(m.ID) > 0 && !bytes.Equal(m.ID, nullID)
	if !isRequest {
		return nil // a notification, or a response to nothing we asked
	}
	if m.Method == "" {
		return nil // a response from the client; the server never asks
	}
	r := &response{JSONRPC: "2.0", ID: m.ID}
	if m.JSONRPC != "2.0" {
		r.Error = &rpcError{Code: codeInvalidRequest, Message: `jsonrpc must be "2.0"`}
		return r
	}
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(m.Params) > 0 {
			if err := json.Unmarshal(m.Params, &p); err != nil {
				r.Error = &rpcError{Code: codeInvalidParams, Message: "initialize: " + err.Error()}
				return r
			}
		}
		v := ProtocolVersions[0]
		if slices.Contains(ProtocolVersions, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		r.Result = map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]string{"name": "wavego", "version": s.d.Version},
		}
	case "ping":
		r.Result = map[string]any{}
	case "tools/list":
		r.Result = map[string]any{"tools": toolDefs}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil || p.Name == "" {
			r.Error = &rpcError{Code: codeInvalidParams, Message: "tools/call needs params with a tool name"}
			return r
		}
		out, ok, err := s.call(ctx, p.Name, p.Arguments)
		if !ok {
			r.Error = &rpcError{Code: codeInvalidParams, Message: fmt.Sprintf("unknown tool %q; tools/list gives them", p.Name)}
			return r
		}
		if err != nil {
			r.Result = callResult{Content: []content{{Text: err.Error()}}, IsError: true}
		} else {
			r.Result = callResult{Content: out}
		}
	default:
		r.Error = &rpcError{Code: codeMethodNotFound, Message: "method not found: " + m.Method}
	}
	return r
}
