package report

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// streamLine is the part of a stream-JSON line the transcript shows (docs/CLAUDE_CLI.md, "The stream").
type streamLine struct {
	Type            string  `json:"type"`
	Subtype         string  `json:"subtype"`
	SessionID       string  `json:"session_id"`
	Model           string  `json:"model"`
	ParentToolUseID *string `json:"parent_tool_use_id"`
	Message         *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	IsError        bool    `json:"is_error"`
	Result         string  `json:"result"`
	NumTurns       int     `json:"num_turns"`
	TotalCostUSD   float64 `json:"total_cost_usd"`
	TerminalReason string  `json:"terminal_reason"`
}

type streamItem struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   *bool           `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

// Transcript renders stream-JSON lines readably: the session start, assistant text, one line per tool call
// (a subagent's calls indented under it), failed tool results and the result. Thinking is left out. With
// Raw every line is printed unchanged.
type Transcript struct {
	W   io.Writer
	Raw bool
}

// Line renders one line of the stream (without its newline).
func (t Transcript) Line(b []byte) error {
	if t.Raw {
		_, err := fmt.Fprintf(t.W, "%s\n", b)
		return err
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	var l streamLine
	if json.Unmarshal(b, &l) != nil {
		_, err := fmt.Fprintf(t.W, "?? %s\n", clipLine(string(b), 200))
		return err
	}
	indent := ""
	if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
		indent = "    "
	}
	var out strings.Builder
	switch l.Type {
	case "system":
		if l.Subtype == "init" {
			fmt.Fprintf(&out, "== session %s, model %s\n", l.SessionID, l.Model)
		}
	case "assistant":
		for _, c := range items(l) {
			switch c.Type {
			case "text":
				if txt := strings.TrimRight(c.Text, "\n"); strings.TrimSpace(txt) != "" {
					for _, ln := range strings.Split(txt, "\n") {
						out.WriteString(strings.TrimRight(indent+ln, " ") + "\n")
					}
				}
			case "tool_use":
				sum := session.Summary(c.Name, c.Input)
				if sum != "" {
					fmt.Fprintf(&out, "%s> %s: %s\n", indent, c.Name, sum)
				} else {
					fmt.Fprintf(&out, "%s> %s\n", indent, c.Name)
				}
			}
		}
	case "user":
		for _, c := range items(l) {
			if c.Type == "tool_result" && c.IsError != nil && *c.IsError {
				fmt.Fprintf(&out, "%s  ! failed: %s\n", indent, clipLine(resultText(c.Content), 160))
			}
		}
	case "result":
		res := "ok"
		if l.IsError {
			res = "error"
		}
		fmt.Fprintf(&out, "== result: %s, %d turns, %s", res, l.NumTurns, Cost(l.TotalCostUSD))
		if l.TerminalReason != "" {
			fmt.Fprintf(&out, ", %s", l.TerminalReason)
		}
		out.WriteString("\n")
		if l.IsError && strings.TrimSpace(l.Result) != "" {
			fmt.Fprintf(&out, "   %s\n", clipLine(l.Result, 200))
		}
	}
	_, err := io.WriteString(t.W, out.String())
	return err
}

func items(l streamLine) []streamItem {
	if l.Message == nil || len(l.Message.Content) == 0 || l.Message.Content[0] != '[' {
		return nil
	}
	var it []streamItem
	if json.Unmarshal(l.Message.Content, &it) != nil {
		return nil
	}
	return it
}

// resultText is the text of a tool result: a string or a list of text parts.
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []streamItem
	if json.Unmarshal(raw, &parts) == nil {
		var b []string
		for _, p := range parts {
			if p.Text != "" {
				b = append(b, p.Text)
			}
		}
		return strings.Join(b, " ")
	}
	return string(raw)
}

func clipLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// Render renders a whole stream from r.
func (t Transcript) Render(r io.Reader) error {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if werr := t.Line(bytes.TrimRight(line, "\r\n")); werr != nil {
				return werr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// PageSize is how many entries `wavego logs --from` prints: an entry is one line of the stream.
const PageSize = 200

// RenderPage renders the n entries (non-empty lines of the stream) from entry from on, reading line by line,
// and returns the index of the first entry of the next page, or -1 when there is none.
func (t Transcript) RenderPage(r io.Reader, from, n int) (int, error) {
	br := bufio.NewReader(r)
	seen := 0
	for {
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimRight(line, "\r\n"); len(bytes.TrimSpace(line)) > 0 {
			switch {
			case seen < from:
			case seen < from+n:
				if werr := t.Line(line); werr != nil {
					return -1, werr
				}
			default:
				return from + n, nil
			}
			seen++
		}
		if errors.Is(err, io.EOF) {
			return -1, nil
		}
		if err != nil {
			return -1, err
		}
	}
}

// PurgedAt is the time of the run's last purge.done, and whether there is one.
func PurgedAt(evs []core.Event) (time.Time, bool) {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == core.EvPurgeDone {
			return evs[i].Time, true
		}
	}
	return time.Time{}, false
}

// Follow renders the file at path and keeps rendering what is appended, checking every `every`, until done
// reports true and nothing more is there, or ctx ends. The file may appear after Follow starts.
func (t Transcript) Follow(ctx context.Context, path string, done func() bool, every time.Duration) error {
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var br *bufio.Reader
	var partial []byte
	for {
		if f == nil {
			var err error
			f, err = os.Open(path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if f != nil {
				br = bufio.NewReader(f)
			}
		}
		if br != nil {
			for {
				chunk, err := br.ReadBytes('\n')
				partial = append(partial, chunk...)
				if err == nil {
					if werr := t.Line(bytes.TrimRight(partial, "\r\n")); werr != nil {
						return werr
					}
					partial = partial[:0]
					continue
				}
				if !errors.Is(err, io.EOF) {
					return err
				}
				break
			}
		}
		// Ask done before the last read so that a line written just before the end is not lost.
		if done() {
			if br != nil {
				rest, _ := io.ReadAll(br)
				partial = append(partial, rest...)
				for _, ln := range bytes.Split(partial, []byte("\n")) {
					if len(bytes.TrimSpace(ln)) > 0 {
						if err := t.Line(bytes.TrimRight(ln, "\r")); err != nil {
							return err
						}
					}
				}
			} else {
				return fmt.Errorf("%s does not exist: the session wrote no transcript", path)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// SessionOver tells whether the latest session of pkg (a package or "batch-<n>") has ended, or the run has
// ended; false while the session has not started yet in a run that is still going.
func SessionOver(evs []core.Event, pkg core.PackageID) bool {
	runEnded, pkgOver := false, false
	for _, e := range evs {
		switch {
		case e.Type == core.EvRunStarted:
			runEnded = false
		case e.Type == core.EvRunFinished:
			runEnded = true
		case e.Pkg != pkg && !(strings.HasPrefix(e.Type, "integration.") && e.Batch > 0 && core.IntegrationBatch(pkg) == e.Batch):
		case e.Type == core.EvSessionStarted || e.Type == core.EvPkgQueued || e.Type == core.EvIntegrationStarted:
			pkgOver = false
		case e.Type == core.EvSessionExited || e.Type == core.EvPkgFinalized || e.Type == core.EvIntegrationFinished:
			pkgOver = true
		}
	}
	return runEnded || pkgOver
}
