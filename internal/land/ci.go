package land

import (
	"strings"
	"time"
)

// FirstFailures returns the first failure lines of a check's log, at most max of them (v2.25 SPEC L2): the
// lines that start, after their indentation, with "--- FAIL", "FAIL" (as a word) or "panic:", in order, each
// once. The job and step columns and the timestamp gh run view --log-failed puts before each line are
// dropped. max <= 0 returns none.
func FirstFailures(log string, max int) []string {
	if max <= 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(log, "\n") {
		line := strings.TrimSpace(logText(strings.TrimRight(raw, "\r")))
		if !isFailure(line) || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
		if len(out) == max {
			break
		}
	}
	return out
}

// isFailure reports whether a trimmed log line is a failure line of a Go test run.
func isFailure(line string) bool {
	switch {
	case strings.HasPrefix(line, "--- FAIL"), strings.HasPrefix(line, "panic:"):
		return true
	case strings.HasPrefix(line, "FAIL"):
		rest := line[len("FAIL"):]
		return rest == "" || rest[0] == ' ' || rest[0] == '\t'
	}
	return false
}

// logText drops what gh run view --log-failed writes before a line of the job's output: "job<TAB>step<TAB>"
// and an RFC 3339 timestamp with a space after it.
func logText(line string) string {
	if parts := strings.SplitN(line, "\t", 3); len(parts) == 3 {
		rest := parts[2]
		if sp := strings.IndexByte(rest, ' '); sp > 0 {
			if _, err := time.Parse(time.RFC3339Nano, rest[:sp]); err == nil {
				return rest[sp+1:]
			}
		}
		if _, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(rest)); err == nil {
			return ""
		}
	}
	return line
}
