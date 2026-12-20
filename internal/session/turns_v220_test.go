package session

import (
	"fmt"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// assistantLine is one stream line of a main-thread (parent "") or subagent assistant message: its id, an
// optional text block and the ids of its tool calls.
func assistantLine(id, parent, text string, tools ...string) []byte {
	var content string
	if text != "" {
		content = fmt.Sprintf(`{"type":"text","text":%q}`, text)
	}
	for _, t := range tools {
		if content != "" {
			content += ","
		}
		content += fmt.Sprintf(`{"type":"tool_use","id":%q,"name":"Bash","input":{"command":"ls"}}`, t)
	}
	p := "null"
	if parent != "" {
		p = fmt.Sprintf("%q", parent)
	}
	return []byte(fmt.Sprintf(`{"type":"assistant","parent_tool_use_id":%s,"message":{"id":%q,"model":"claude-opus-5-5",`+
		`"content":[%s],"usage":{"input_tokens":1,"output_tokens":1}}}`, p, id, content))
}

func resultLine(parent string, ids ...string) []byte {
	var content string
	for _, id := range ids {
		if content != "" {
			content += ","
		}
		content += fmt.Sprintf(`{"type":"tool_result","tool_use_id":%q,"content":"ok"}`, id)
	}
	p := "null"
	if parent != "" {
		p = fmt.Sprintf("%q", parent)
	}
	return []byte(fmt.Sprintf(`{"type":"user","parent_tool_use_id":%s,"message":{"role":"user","content":[%s]}}`, p, content))
}

// TestTurnsAndBoundary: the stall watch's progress carries the main-thread turns as they arrive, and the
// boundary is true only once every tool call of the last main-thread message has returned; a subagent's
// messages and results neither count as turns nor move the boundary (v2.20 SPEC B2).
func TestTurnsAndBoundary(t *testing.T) {
	w := newStallWatch(time.Now, 0, nil)
	p := newParser(func(core.Event) {}, time.Now, func(string, string) {})
	p.turn = w.Turn
	step := func(what string, l []byte, turns int, boundary bool) {
		t.Helper()
		p.Line(l)
		if g := w.Progress(); g.Turns != turns || g.Boundary != boundary {
			t.Fatalf("after %s: turns %d boundary %v, want %d %v", what, g.Turns, g.Boundary, turns, boundary)
		}
	}
	if g := w.Progress(); g.Turns != 0 || g.Boundary {
		t.Fatalf("before any line: %+v", g)
	}
	step("message 1 text block", assistantLine("m1", "", "Looking."), 1, false)
	step("message 1 tool block", assistantLine("m1", "", "", "t1", "t2"), 1, false)
	step("one of two results", resultLine("", "t1"), 1, false)
	step("the second result", resultLine("", "t2"), 1, true)
	step("message 2 with a Task call", assistantLine("m2", "", "", "task"), 2, false)
	step("a subagent message", assistantLine("s1", "task", "", "st1"), 2, false)
	step("the subagent's tool result", resultLine("task", "st1"), 2, false)
	step("the Task result", resultLine("", "task"), 2, true)
	step("message 3 text only", assistantLine("m3", "", "Done."), 3, false)
	step("an unknown tool result", resultLine("", "nope"), 3, false)
}
