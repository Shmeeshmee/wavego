package plan

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// issueNumber reads the value of a "# issue:" line: a positive whole number, with or without a leading "#".
func issueNumber(val string) (int, error) {
	v := strings.TrimPrefix(strings.TrimSpace(val), "#")
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("issue: %q is not an issue number; write it like \"# issue: 12\"", val)
	}
	return n, nil
}

// IssueOf returns the issue number of the "# issue:" line of a RUN.tsv text, or 0 when it has none. A value
// that is not a positive number is an error naming the line, as Parse gives it; the last such line wins.
func IssueOf(data []byte) (int, error) {
	n := 0
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if i == 0 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		m := headerKey.FindStringSubmatch(line)
		if m == nil || strings.ToLower(m[1]) != "issue" {
			continue
		}
		x, err := issueNumber(m[2])
		if err != nil {
			return 0, fmt.Errorf("line %d: %w", i+1, err)
		}
		n = x
	}
	return n, nil
}

// jiraKey is a Jira issue key: the project key, a dash and the issue's number ("APP-12").
var jiraKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[1-9][0-9]*$`)

// jiraValue reads the value of a "# jira:" line: the issue's key and, after a space, its address, which is
// optional for a plan written by hand (v2.15 SPEC J4).
func jiraValue(val string) (key, url string, err error) {
	f := strings.Fields(val)
	if len(f) == 0 || len(f) > 2 || !jiraKey.MatchString(f[0]) {
		return "", "", fmt.Errorf("jira: %q is not a Jira issue; write it like \"# jira: APP-12 https://example.atlassian.net/browse/APP-12\"", val)
	}
	if len(f) == 2 {
		if !strings.HasPrefix(f[1], "https://") && !strings.HasPrefix(f[1], "http://") {
			return "", "", fmt.Errorf("jira: %q is not an address; give the issue's https:// link after the key", f[1])
		}
		url = f[1]
	}
	return f[0], url, nil
}

// headerLines returns the lines (1-based) and values of the RUN.tsv headers named key, in order.
func headerLines(data []byte, key string) (lines []int, vals []string) {
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if i == 0 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if m := headerKey.FindStringSubmatch(line); m != nil && strings.ToLower(m[1]) == key {
			lines, vals = append(lines, i+1), append(vals, m[2])
		}
	}
	return lines, vals
}

// JiraOf returns the Jira issue of the "# jira:" line of a RUN.tsv text, "" and "" when it has none. A value
// that is not a key, optionally followed by an address, is an error naming the line; the last such line wins.
func JiraOf(data []byte) (key, url string, err error) {
	lines, vals := headerLines(data, "jira")
	for i, v := range vals {
		k, u, err := jiraValue(v)
		if err != nil {
			return "", "", fmt.Errorf("line %d: %w", lines[i], err)
		}
		key, url = k, u
	}
	return key, url, nil
}

// oneTicket refuses a RUN.tsv with both a "# issue:" and a "# jira:" line: a plan comes from one ticket, of
// one source (v2.15 SPEC J4).
func oneTicket(data []byte) error {
	issues, _ := headerLines(data, "issue")
	jiras, _ := headerLines(data, "jira")
	if len(issues) == 0 || len(jiras) == 0 {
		return nil
	}
	first, second := issues[0], jiras[0]
	if second < first {
		first, second = second, first
	}
	return fmt.Errorf("line %d: the plan has both a \"# issue:\" and a \"# jira:\" line (the other is on line %d); a plan comes from one ticket, so keep only the line of its ticket", second, first)
}

// Jira returns the Jira issue a plan comes from (its RUN.tsv's "# jira:" line, "" when none), its address and
// the plan's one-sentence summary, as Issue gives it.
func Jira(src core.PlanSource) (key, url, summary string, err error) {
	data, err := src.ReadFile(RunFile)
	if err != nil {
		return "", "", "", fmt.Errorf("read %s of %s: %w", RunFile, src.Name(), err)
	}
	key, url, err = JiraOf(data)
	if err != nil || key == "" {
		return key, url, "", err
	}
	summary, err = summaryOf(src)
	return key, url, summary, err
}

// Issue returns the issue a plan closes (its RUN.tsv's "# issue:" line, 0 when none) and the plan's
// one-sentence summary: the first non-empty line of its README.md without heading marks, "" when the plan has
// no README.md (SPEC v2.8 §5 C1).
func Issue(src core.PlanSource) (int, string, error) {
	data, err := src.ReadFile(RunFile)
	if err != nil {
		return 0, "", fmt.Errorf("read %s of %s: %w", RunFile, src.Name(), err)
	}
	n, err := IssueOf(data)
	if err != nil || n == 0 {
		return n, "", err
	}
	summary, err := summaryOf(src)
	return n, summary, err
}

// summaryOf is the plan's one-sentence summary: the first line of its README.md, "" when it has none.
func summaryOf(src core.PlanSource) (string, error) {
	readme, err := src.ReadFile("README.md")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("read README.md of %s: %w", src.Name(), err)
	}
	return readmeSummary(readme), nil
}

// readmeSummary is the first non-empty line of a Markdown text, without its heading marks.
func readmeSummary(md []byte) string {
	for _, line := range strings.Split(strings.TrimPrefix(string(md), "\ufeff"), "\n") {
		if l := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#")); l != "" {
			return l
		}
	}
	return ""
}
