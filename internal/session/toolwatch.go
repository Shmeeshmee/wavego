package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
)

// ToolWatch is told by the stream reader when a tool starts and ends, so that the idle watcher does not count
// a tool in progress as silence (v2.1). id is the tool_use id; summary is a short form of its input, such
// as the command of a Bash call.
type ToolWatch interface {
	Started(id, name, summary string)
	Ended(id string)
}

// ToolCall is one tool call of a session: the tool's name and its whole input, as the stream gave it.
type ToolCall struct {
	Name  string
	Input json.RawMessage
}

// ToolCalls returns every tool call in a session's stream file, in order: the main thread's and its
// subagents', of every session that appended to it (a package's resumes write to the same file), so that
// wavego can tell which inlined reads a package referred to (v2.20 SPEC U1). A missing file has none; lines
// that are not stream JSON are skipped, as the parser skips them.
func ToolCalls(streamPath string) ([]ToolCall, error) {
	f, err := os.Open(streamPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var calls []ToolCall
	rd := bufio.NewReaderSize(f, 64<<10)
	for {
		b, err := rd.ReadBytes('\n')
		calls = append(calls, toolCallsOf(b)...)
		if err == io.EOF {
			return calls, nil
		}
		if err != nil {
			return calls, err
		}
	}
}

// toolCallsOf returns the tool calls of one assistant line of the stream.
func toolCallsOf(b []byte) []ToolCall {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '{' || !bytes.Contains(b, []byte(`"tool_use"`)) {
		return nil
	}
	var l line
	if json.Unmarshal(b, &l) != nil || l.Type != "assistant" {
		return nil
	}
	var calls []ToolCall
	for _, c := range (&parser{}).content(l) {
		if c.Type == "tool_use" && c.Name != "" {
			calls = append(calls, ToolCall{Name: c.Name, Input: c.Input})
		}
	}
	return calls
}
