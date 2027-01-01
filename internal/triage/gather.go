package triage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// The most of a log or a stream Gather reads: the tail of a bigger file.
const (
	maxStreamRead = 8 << 20
	maxCheckRead  = 64 << 10
)

// Gather reads what the triage brief of a run is made from, out of its state, its events and its folder: the
// run's summary and every package and integration that did not finish, with its report, its log rendered,
// its last failing check's log and its section of the plan. The paths, the limits and the run id are the
// caller's to set; root is the main checkout, where a repository plan folder is read from.
func Gather(st core.RunState, evs []core.Event, dir, root string) brief.TriageInput {
	in := brief.TriageInput{Status: st.Status, Summary: Summary(st, evs)}
	intFail := map[int]core.IntegrationFinishedData{}
	for _, e := range evs {
		if e.Type != core.EvIntegrationFinished {
			continue
		}
		var d core.IntegrationFinishedData
		if e.Decode(&d) == nil {
			if d.OK {
				delete(intFail, e.Batch)
			} else {
				intFail[e.Batch] = d
			}
		}
	}
	md := planText(st, dir, root)
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			if !unfinished(p.Status) {
				continue
			}
			pd := filepath.Join(dir, "packages", string(p.ID))
			tp := brief.TriagePackage{ID: p.ID, Status: p.Status, FailedAt: failedAt(p.Stage, p.Reason),
				Report: readFile(filepath.Join(pd, "report.md")), Log: renderStream(filepath.Join(pd, "stream.jsonl"))}
			tp.CheckName, tp.Check = failingCheck(evs, p.ID, pd)
			tp.Memory = memoryEvidence(evs, p.ID)
			tp.Section = section(md, filepath.Join(pd, "brief.md"), p.ID)
			in.Packages = append(in.Packages, tp)
		}
		if f, ok := intFail[b.N]; ok {
			id := core.IntegrationPkg(b.N)
			bd := filepath.Join(dir, "batches", fmt.Sprint(b.N))
			tp := brief.TriagePackage{ID: id, Status: "integration failed", FailedAt: failedAt(f.Stage, f.Reason),
				Report: readFile(filepath.Join(bd, "report.md")), Log: renderStream(filepath.Join(bd, "stream.jsonl")),
				Section: fmt.Sprintf("(an integration has no section of its own: it merges the packages of batch %d)", b.N)}
			tp.CheckName, tp.Check = failingCheck(evs, id, bd)
			tp.Memory = memoryEvidence(evs, id)
			in.Packages = append(in.Packages, tp)
		}
	}
	return in
}

// unfinished says whether a package with this status did not finish.
func unfinished(status string) bool {
	switch status {
	case core.PkgFailed, core.PkgLeft, core.PkgInterrupted:
		return true
	}
	return false
}

// Summary is the short summary of a run a triage brief begins with: status, plan, the package table and the
// warnings.
func Summary(st core.RunState, evs []core.Event) string {
	var b strings.Builder
	status := st.Status
	if st.Reason != "" {
		status += " (" + oneLineText(st.Reason) + ")"
	}
	fmt.Fprintf(&b, "- Run: %s, %s\n", st.ID, status)
	fmt.Fprintf(&b, "- Project: %s (%s)\n", st.Project, st.Repo)
	fmt.Fprintf(&b, "- Plan: %s, prefix %s, feature branch %s\n", st.Plan, st.Prefix, st.Feature)
	b.WriteString("\n| Batch | Package | Result | Commit | Failed at |\n|---|---|---|---|---|\n")
	for _, bt := range st.Batches {
		for _, p := range bt.Packages {
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", bt.N, p.ID, cell(p.Status), cell(shortHash(p.Commit)),
				cell(clip(failedAt(p.Stage, p.Reason), 200)))
		}
		fmt.Fprintf(&b, "| %d | integration | %s | %s | - |\n", bt.N, cell(bt.Status), cell(shortHash(bt.Head)))
	}
	var warn []string
	for _, e := range evs {
		if e.Type != core.EvWarning {
			continue
		}
		var d core.WarningData
		if e.Decode(&d) == nil && d.Text != "" {
			w := clip(d.Text, 300)
			if e.Pkg != "" {
				w = string(e.Pkg) + ": " + w
			}
			warn = append(warn, w)
		}
	}
	b.WriteString("\nWarnings:")
	if len(warn) == 0 {
		b.WriteString(" none.\n")
	} else {
		b.WriteString("\n\n")
		for i, w := range warn {
			if i == 20 {
				fmt.Fprintf(&b, "- and %d more\n", len(warn)-20)
				break
			}
			b.WriteString("- " + w + "\n")
		}
	}
	return b.String()
}

// planText is the plan's IMPLEMENTATION_PLAN.md: the run's archive first, then the plan folder of the main
// checkout root; nil when neither has it.
func planText(st core.RunState, dir, root string) []byte {
	cands := []string{filepath.Join(dir, "plan", "IMPLEMENTATION_PLAN.md")}
	if st.Plan != "" {
		p := st.Plan
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		cands = append(cands, filepath.Join(p, "IMPLEMENTATION_PLAN.md"))
	}
	for _, c := range cands {
		if b, err := os.ReadFile(c); err == nil {
			return b
		}
	}
	return nil
}

// section is a package's section of the plan, else of its brief in the run folder; "" when neither has one.
func section(md []byte, briefPath string, id core.PackageID) string {
	if md != nil {
		if s, err := plan.Section(md, id); err == nil {
			return s
		}
	}
	if b, err := os.ReadFile(briefPath); err == nil {
		if s, err := plan.Section(b, id); err == nil {
			return s
		}
	}
	return ""
}

// memoryEvidence is what the events of pkg's last session say of kills; nil when nothing was killed.
func memoryEvidence(evs []core.Event, pkg core.PackageID) *brief.MemoryEvidence {
	var m brief.MemoryEvidence
	for _, e := range evs {
		if e.Pkg != pkg {
			continue
		}
		switch e.Type {
		case core.EvSessionStarted:
			m = brief.MemoryEvidence{}
		case core.EvMemKill:
			var d core.MemKillData
			if e.Decode(&d) == nil {
				m.Kills = append(m.Kills, d)
			}
		case core.EvSessionExited:
			var d core.SessionExitedData
			if e.Decode(&d) != nil {
				continue
			}
			if m.Cause = d.KillCause; m.Cause == "" && d.OOM {
				m.Cause = core.KillCap // recorded before the cause was
			}
			if m.Cause != "" {
				m.End = d.Error
			}
		}
	}
	if m.Cause == "" && len(m.Kills) == 0 {
		return nil
	}
	return &m
}

// failingCheck is the name and the log of the last check of pkg that failed; "", "" when none did.
func failingCheck(evs []core.Event, pkg core.PackageID, pkgDir string) (name, log string) {
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		if e.Type != core.EvCheckFinished || e.Pkg != pkg {
			continue
		}
		var d core.CheckFinishedData
		if e.Decode(&d) != nil || d.OK {
			continue
		}
		p := d.Log
		if p != "" && !filepath.IsAbs(p) {
			p = filepath.Join(pkgDir, p)
		}
		if p == "" {
			return d.Name, ""
		}
		return d.Name, readTail(p, maxCheckRead)
	}
	return "", ""
}

func readFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

// readTail reads the last max bytes of a file, from a line start.
func readTail(p string, max int64) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	cut := false
	if fi.Size() > max {
		if _, err := f.Seek(fi.Size()-max, io.SeekStart); err != nil {
			return ""
		}
		cut = true
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	if cut {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return string(b)
}

// renderStream renders a session's stream readably, one line per entry: its text, its tool calls (a
// subagent's indented), the failed tool results and the result. "" when there is no stream.
func renderStream(p string) string {
	raw := readTail(p, maxStreamRead)
	if raw == "" {
		return ""
	}
	var out strings.Builder
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for sc.Scan() {
		renderLine(&out, sc.Bytes())
	}
	return out.String()
}

func renderLine(out *strings.Builder, b []byte) {
	var l struct {
		Type            string  `json:"type"`
		Subtype         string  `json:"subtype"`
		Model           string  `json:"model"`
		ParentToolUseID *string `json:"parent_tool_use_id"`
		Message         *struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return
	}
	if json.Unmarshal(b, &l) != nil {
		out.WriteString(clip(string(b), 300) + "\n")
		return
	}
	indent := ""
	if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
		indent = "    "
	}
	var items []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Name    string          `json:"name"`
		Input   json.RawMessage `json:"input"`
		IsError *bool           `json:"is_error"`
		Content json.RawMessage `json:"content"`
	}
	if l.Message != nil {
		_ = json.Unmarshal(l.Message.Content, &items)
	}
	switch l.Type {
	case "system":
		if l.Subtype == "init" {
			fmt.Fprintf(out, "== session started, model %s\n", l.Model)
		}
	case "assistant":
		for _, it := range items {
			switch it.Type {
			case "text":
				if t := clip(it.Text, 400); t != "" {
					out.WriteString(indent + t + "\n")
				}
			case "tool_use":
				fmt.Fprintf(out, "%s> %s %s\n", indent, it.Name, toolSummary(it.Input))
			}
		}
	case "user":
		for _, it := range items {
			if it.Type == "tool_result" && it.IsError != nil && *it.IsError {
				fmt.Fprintf(out, "%s! tool failed: %s\n", indent, clip(contentText(it.Content), 400))
			}
		}
	case "result":
		what := "ok"
		if l.IsError {
			what = "error"
		}
		fmt.Fprintf(out, "== result (%s): %s\n", what, clip(l.Result, 600))
	}
}

// toolSummary is the input of a tool call in a few words: its command, file, pattern or description.
func toolSummary(raw json.RawMessage) string {
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil {
		return ""
	}
	for _, k := range []string{"command", "file_path", "pattern", "path", "description", "prompt"} {
		if s, ok := in[k].(string); ok && s != "" {
			return clip(s, 200)
		}
	}
	return ""
}

// contentText is the text of a tool result: a string or a list of text items.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var t []string
		for _, p := range parts {
			t = append(t, p.Text)
		}
		return strings.Join(t, " ")
	}
	return string(raw)
}

func failedAt(stage, reason string) string {
	switch {
	case stage != "" && reason != "":
		return stage + ": " + reason
	case stage != "":
		return stage
	default:
		return reason
	}
}

func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }

func shortHash(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func cell(s string) string {
	if s == "" {
		return "-"
	}
	return strings.ReplaceAll(oneLineText(s), "|", `\|`)
}
