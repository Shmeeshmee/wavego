package brief

import "strings"

const stoppedForKey = "stopped for:"

// StoppedFor returns the text of the first STOPPED FOR: line of a batch report on one line, with its indented
// continuation lines; "" when there is none or it says none (v2.32 SPEC S8). List, quote, heading and bold
// marks are dropped. A line inside a code fence is a quotation and does not count, unless the whole report sits
// in a fence: no STATUS line is outside one then.
func StoppedFor(report string) string {
	lines := strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n")
	_, plain := statusOutsideFences(lines)
	if s, found := stoppedForIn(lines, false); found || plain {
		return s
	}
	s, _ := stoppedForIn(lines, true)
	return s
}

// stoppedForIn reads the first STOPPED FOR: line; fenced also looks inside code fences.
func stoppedForIn(lines []string, fenced bool) (string, bool) {
	fence := false
	for i, line := range lines {
		if isFence(strings.TrimSpace(line)) {
			fence = !fence
			continue
		}
		if fence && !fenced {
			continue
		}
		t := strings.ReplaceAll(strings.TrimLeft(strings.TrimSpace(line), "-*#> \t"), "**", "")
		if len(t) < len(stoppedForKey) || !strings.EqualFold(t[:len(stoppedForKey)], stoppedForKey) {
			continue
		}
		parts := []string{t[len(stoppedForKey):]}
		for _, next := range lines[i+1:] {
			n := strings.TrimSpace(next)
			if n == "" || isFence(n) || (next[0] != ' ' && next[0] != '\t') {
				break
			}
			parts = append(parts, n)
		}
		s := oneLineText(strings.Join(parts, " "))
		switch strings.ToLower(strings.Trim(s, " .-()<>")) {
		case "", "none", "n/a":
			s = ""
		}
		return s, true
	}
	return "", false
}
