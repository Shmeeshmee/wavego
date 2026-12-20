package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// obj is one JSON object of the stream.
type obj = map[string]any

// usage is a token count in the shape of the fake's `usage` step.
type usage struct {
	Input      int64   `json:"input"`
	Output     int64   `json:"output"`
	CacheRead  int64   `json:"cache_read"`
	CacheWrite int64   `json:"cache_write"`
	Cost       float64 `json:"cost"`
}

func (u *usage) add(o usage) {
	u.Input += o.Input
	u.Output += o.Output
	u.CacheRead += o.CacheRead
	u.CacheWrite += o.CacheWrite
	u.Cost += o.Cost
}

// defaultUsage is reported when a script has no usage step.
var defaultUsage = usage{Input: 1000, Output: 200, CacheRead: 5000, CacheWrite: 2000, Cost: 0.01}

// stream writes lines shaped like testdata/claude-cli/stream-sample.jsonl.
type stream struct {
	w         io.Writer
	format    string // stream-json | json | text
	sessionID string
	model     string
	cwd       string
	started   time.Time
	// apiStatus and apiType are the error of a failed result: 404 not_found_error unless set.
	apiStatus int
	apiType   string
}

// apiErr returns the status and type of a failed result.
func (s *stream) apiErr() (int, string) {
	if s.apiStatus == 0 {
		return 404, "not_found_error"
	}
	return s.apiStatus, s.apiType
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// emit prints one stream line; only stream-json prints the intermediate lines.
func (s *stream) emit(o obj) {
	if s.format != "stream-json" {
		return
	}
	s.print(o)
}

func (s *stream) print(o obj) {
	o["session_id"] = s.sessionID
	if _, ok := o["uuid"]; !ok {
		o["uuid"] = newUUID()
	}
	b, err := json.Marshal(o)
	if err != nil {
		warn("fakeclaude: %v", err)
		return
	}
	_, _ = fmt.Fprintf(s.w, "%s\n", b)
}

func (s *stream) system(subtype string, fields obj) {
	o := obj{"type": "system", "subtype": subtype, "written_at": now()}
	for k, v := range fields {
		o[k] = v
	}
	s.emit(o)
}

func (s *stream) title(name string) { s.system("session_title_changed", obj{"title": name}) }

func (s *stream) init(permissionMode string, addDirs []string) {
	f := obj{
		"cwd":            s.cwd,
		"tools":          []string{"Task", "Bash", "Edit", "Read", "Write"},
		"mcp_servers":    []any{},
		"model":          s.model,
		"permissionMode": permissionMode,
		"slash_commands": []string{},
	}
	if len(addDirs) > 0 {
		f["additional_directories"] = addDirs
	}
	s.system("init", f)
}

// commandsChanged follows init, except when the model fails at once (as in error-sample.jsonl).
func (s *stream) commandsChanged() { s.system("commands_changed", obj{"commands": []any{}}) }

// rateLimit prints the rate-limit line of a session that may go on (the first line of rate-limit-sample.jsonl).
func (s *stream) rateLimit() {
	s.emit(obj{"type": "rate_limit_event", "written_at": now(),
		"rate_limit_info": rateLimitInfo("allowed", time.Now().Add(7*24*time.Hour), 0.22)})
}

// rateLimitInfo is the rate_limit_info of the lines of rate-limit-sample.jsonl, with every field they have.
func rateLimitInfo(status string, resetsAt time.Time, utilization float64) obj {
	return obj{"status": status, "resetsAt": resetsAt.Unix(), "rateLimitType": "seven_day",
		"overageStatus": "rejected", "overageDisabledReason": "org_level_disabled", "isUsingOverage": false,
		"unifiedWindows": obj{"seven_day": obj{"utilization": utilization, "resetsAt": resetsAt.Unix(), "status": status}}}
}

func msgUsage() obj {
	return obj{"input_tokens": 2, "output_tokens": 16, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}
}

// sub says which subagent a line belongs to; the zero value is the main thread.
type sub struct {
	parentTool string
	agentID    string
	agentType  string
	desc       string
}

func (s *stream) tag(o obj, c sub) {
	if c.parentTool == "" {
		o["parent_tool_use_id"] = nil
		return
	}
	o["parent_tool_use_id"] = c.parentTool
	o["agent_id"] = c.agentID
	o["subagent_type"] = c.agentType
	o["task_description"] = c.desc
}

func (s *stream) assistant(content obj, c sub) {
	o := obj{
		"type": "assistant",
		"message": obj{
			"model": s.model, "id": "msg_" + randHex(12), "type": "message", "role": "assistant",
			"content": []any{content}, "stop_reason": nil, "usage": msgUsage(),
		},
		"timestamp": now(),
	}
	s.tag(o, c)
	s.emit(o)
}

func (s *stream) toolUse(id, name string, input obj, c sub) {
	s.assistant(obj{"type": "tool_use", "id": id, "name": name, "input": input}, c)
}

func (s *stream) toolResult(id string, content any, isError bool, name string, c sub) {
	item := obj{"tool_use_id": id, "type": "tool_result", "content": content}
	if isError || name == "Bash" {
		item["is_error"] = isError
	}
	o := obj{"type": "user", "message": obj{"role": "user", "content": []any{item}}, "timestamp": now()}
	if name == "Bash" && c.parentTool == "" {
		text, _ := content.(string)
		o["tool_use_result"] = obj{"stdout": text, "stderr": "", "interrupted": false}
	}
	s.tag(o, c)
	s.emit(o)
}

func (s *stream) text(t string) { s.assistant(obj{"type": "text", "text": t}, sub{}) }

func plainUsage(u usage) obj {
	return obj{
		"input_tokens": u.Input, "output_tokens": u.Output,
		"cache_read_input_tokens": u.CacheRead, "cache_creation_input_tokens": u.CacheWrite,
		"output_tokens_details": obj{"thinking_tokens": 0},
	}
}

func modelUsage(u usage) obj {
	return obj{
		"inputTokens": u.Input, "outputTokens": u.Output,
		"cacheReadInputTokens": u.CacheRead, "cacheCreationInputTokens": u.CacheWrite,
		"costUSD": u.Cost, "thinkingTokens": 0, "webSearchRequests": 0,
		"contextWindow": 1000000, "maxOutputTokens": 128000,
	}
}

// result prints the last line. In text mode it prints only the result text.
func (s *stream) result(text string, u usage, turns int, apiError bool) {
	if s.format == "text" {
		_, _ = fmt.Fprintln(s.w, text)
		return
	}
	o := obj{
		"type": "result", "subtype": "success",
		"is_error":           apiError,
		"result":             text,
		"duration_ms":        time.Since(s.started).Milliseconds(),
		"duration_api_ms":    time.Since(s.started).Milliseconds(),
		"num_turns":          turns,
		"stop_reason":        "end_turn",
		"total_cost_usd":     u.Cost,
		"usage":              plainUsage(u),
		"modelUsage":         obj{s.model: modelUsage(u)},
		"permission_denials": []any{},
		"terminal_reason":    "completed",
		"api_error_status":   nil,
		"written_at":         now(),
	}
	if apiError {
		o["stop_reason"] = "stop_sequence"
		o["terminal_reason"] = "api_error"
		o["api_error_status"], o["api_error_type"] = s.apiErr()
		o["modelUsage"] = obj{}
		o["total_cost_usd"] = 0
		o["usage"] = plainUsage(usage{})
		o["duration_api_ms"] = 0
	}
	s.print(o)
}

// rateLimited prints the rate-limit line of a session that hit its limit, reset at resetsAt (the second line
// of rate-limit-sample.jsonl).
func (s *stream) rateLimited(resetsAt time.Time) {
	s.emit(obj{"type": "rate_limit_event", "written_at": now(), "rate_limit_info": rateLimitInfo("rejected", resetsAt, 1.0)})
}

// apiErrorMessage prints the synthetic assistant line of error-sample.jsonl.
func (s *stream) apiErrorMessage(text string) { s.syntheticError(text, "model_not_found") }

// syntheticError prints a synthetic assistant line in the shape of error-sample.jsonl with the given error.
func (s *stream) syntheticError(text, errName string) {
	status, typ := s.apiErr()
	s.emit(obj{
		"type": "assistant",
		"message": obj{
			"model": "<synthetic>", "id": newUUID(), "type": "message", "role": "assistant",
			"content": []any{obj{"type": "text", "text": text}}, "stop_reason": "stop_sequence",
			"usage": obj{"input_tokens": 0, "output_tokens": 0, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0},
		},
		"parent_tool_use_id":   nil,
		"timestamp":            now(),
		"error":                errName,
		"is_api_error_message": true,
		"api_error_status":     status,
		"api_error_type":       typ,
	})
}
