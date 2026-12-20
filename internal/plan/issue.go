package plan

import (
	"errors"
	"fmt"
	"io/fs"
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
	readme, err := src.ReadFile("README.md")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return n, "", nil
		}
		return n, "", fmt.Errorf("read README.md of %s: %w", src.Name(), err)
	}
	return n, readmeSummary(readme), nil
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
