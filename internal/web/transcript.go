package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// The kinds of transcript entry.
const (
	EntryThinking   = "thinking"
	EntryText       = "text"
	EntryToolUse    = "tool_use"
	EntryToolResult = "tool_result"
	EntryPrompt     = "prompt"
	EntrySystem     = "system"
	EntryResult     = "result"
)

// Entry is one block of a session's transcript (stream.jsonl), as the page shows it.
type Entry struct {
	Kind  string `json:"kind"`
	Agent string `json:"agent,omitempty"` // set inside a subagent
	Title string `json:"title,omitempty"`
	Text  string `json:"text"`
	Error bool   `json:"error,omitempty"`
}

const maxEntryText = 8000

// streamLine is the part of a stream-JSON line the transcript shows (docs/CLAUDE_CLI.md, "The stream").
type streamLine struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Model   string `json:"model"`
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	AgentID       string  `json:"agent_id"`
	ParentToolUse *string `json:"parent_tool_use_id"`
	Description   string  `json:"description"`
	Status        string  `json:"status"`
	// result
	Result         string  `json:"result"`
	IsError        bool    `json:"is_error"`
	NumTurns       int     `json:"num_turns"`
	DurationMS     int64   `json:"duration_ms"`
	TotalCostUSD   float64 `json:"total_cost_usd"`
	TerminalReason string  `json:"terminal_reason"`
}

type contentItem struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// PageSize is how many transcript entries one page shows (?from= moves through them).
const PageSize = 200

// transcriptPage is one page of a transcript: Entries from From on, and Next, the index of the first entry of
// the next page, or -1 when there is none.
type transcriptPage struct {
	Entries []Entry
	From    int
	Next    int
}

// readTranscriptPage reads a session's stream.jsonl line by line and keeps only the n entries from entry from
// on, so a transcript of any size costs one page of memory. A line it cannot read is skipped. Reading stops
// as soon as it is known whether another page follows.
func readTranscriptPage(path string, from, n int) (transcriptPage, error) {
	pg := transcriptPage{Entries: []Entry{}, From: from, Next: -1}
	f, err := os.Open(path)
	if err != nil {
		return pg, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	seen := 0 // entries met so far
	for {
		b, err := br.ReadBytes('\n')
		if b = bytes.TrimSpace(b); len(b) > 0 {
			for _, e := range entries(b) {
				switch {
				case seen < from:
				case seen < from+n:
					pg.Entries = append(pg.Entries, e)
				default:
					pg.Next = from + n
					return pg, nil
				}
				seen++
			}
		}
		if err == io.EOF {
			return pg, nil
		}
		if err != nil {
			return pg, fmt.Errorf("read %s: %w", path, err)
		}
	}
}

func entries(b []byte) []Entry {
	var l streamLine
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	agent := l.AgentID
	switch l.Type {
	case "system":
		switch l.Subtype {
		case "init":
			return []Entry{{Kind: EntrySystem, Title: "init", Text: "model " + l.Model}}
		case "task_started", "task_notification":
			t := strings.TrimSpace(l.Subtype + " " + l.Description + " " + l.Status)
			return []Entry{{Kind: EntrySystem, Title: "subagent", Text: t}}
		}
		return nil
	case "result":
		t := fmt.Sprintf("%d turns, %s, $%.4f, %s", l.NumTurns, fmtDur(time.Duration(l.DurationMS)*time.Millisecond),
			l.TotalCostUSD, l.TerminalReason)
		return []Entry{{Kind: EntryResult, Title: t, Text: clip(l.Result, maxEntryText), Error: l.IsError}}
	case "assistant", "user":
	default:
		return nil
	}
	var items []contentItem
	if json.Unmarshal(l.Message.Content, &items) != nil {
		var s string
		if json.Unmarshal(l.Message.Content, &s) == nil && s != "" {
			return []Entry{{Kind: EntryPrompt, Agent: agent, Text: clip(s, maxEntryText)}}
		}
		return nil
	}
	var out []Entry
	for _, it := range items {
		switch it.Type {
		case "thinking", "redacted_thinking":
			t := it.Thinking
			if t == "" {
				t = "(the thinking text is not in the stream)"
			}
			out = append(out, Entry{Kind: EntryThinking, Agent: agent, Text: clip(t, maxEntryText)})
		case "text":
			k := EntryText
			if l.Type == "user" {
				k = EntryPrompt
			}
			out = append(out, Entry{Kind: k, Agent: agent, Text: clip(it.Text, maxEntryText)})
		case "tool_use":
			out = append(out, Entry{Kind: EntryToolUse, Agent: agent, Title: it.Name, Text: clip(compact(it.Input), maxEntryText)})
		case "tool_result":
			out = append(out, Entry{Kind: EntryToolResult, Agent: agent, Title: it.ToolUseID,
				Text: clip(resultText(it.Content), maxEntryText), Error: it.IsError})
		}
	}
	return out
}

func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// resultText is a tool result's content: a string, or a list of text blocks.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type, Text string
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			if p.Text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(p.Text)
			}
		}
		return b.String()
	}
	return compact(raw)
}

// memSample is one line of mem.jsonl. The fields read are the ones of mem.peak (cgroup_bytes, docker_bytes);
// a line with only "bytes" or "current" is read too.
type memSample struct {
	TS          time.Time `json:"ts"`
	Time        time.Time `json:"time"`
	CgroupBytes int64     `json:"cgroup_bytes"`
	DockerBytes int64     `json:"docker_bytes"`
	Bytes       int64     `json:"bytes"`
	Current     int64     `json:"current"`
}

// readMem reads a session's memory samples; a missing file or a bad line gives fewer points, not an error.
func readMem(path string) []MemPoint {
	out := []MemPoint{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	var t0 time.Time
	for sc.Scan() {
		var m memSample
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		t := m.TS
		if t.IsZero() {
			t = m.Time
		}
		if t.IsZero() {
			continue
		}
		if t0.IsZero() {
			t0 = t
		}
		n := m.CgroupBytes + m.DockerBytes
		if n == 0 {
			n = m.Bytes + m.Current
		}
		out = append(out, MemPoint{T: t.Sub(t0).Seconds(), Time: fmtTime(t), Bytes: n})
	}
	return out
}
