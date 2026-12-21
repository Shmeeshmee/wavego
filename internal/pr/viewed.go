package pr

import (
	"fmt"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/prsize"
)

// MarkViewed marks viewed, for the signed-in user, every file of the pull request that matches one of globs
// and is not viewed already (v2.22 SPEC V1). A file changed since its mark reads unviewed and is marked again.
// marked counts the matching files viewed after the call (those already viewed and those marked now), total
// all the pull request's files, matched the globs that matched a file, in the order of globs. No globs: no
// call at all. err tells about a list or a mark that failed; the callers make it a warning.
func MarkViewed(f core.Forge, number int, globs []string) (marked, total int, matched []string, err error) {
	if len(globs) == 0 || f == nil {
		return 0, 0, nil, nil
	}
	files, err := f.PRFiles(number)
	if err != nil {
		return 0, 0, nil, err
	}
	used := map[string]bool{}
	var todo []string
	for _, file := range files {
		hit := false
		for _, g := range globs {
			if prsize.Match([]string{g}, file.Path) {
				used[g], hit = true, true
			}
		}
		if !hit {
			continue
		}
		if file.Viewed {
			marked++
		} else {
			todo = append(todo, file.Path)
		}
	}
	for _, g := range globs {
		if used[g] {
			matched = append(matched, g)
			used[g] = false // a glob listed twice is named once
		}
	}
	if len(todo) > 0 {
		n, merr := f.MarkViewed(number, todo)
		marked += n
		err = merr
	}
	return marked, len(files), matched, err
}

// ViewedLine is the last line of a pull request's body after its matching files were marked viewed, such as
// "Marked 23 of 31 files as viewed (tests, docs, lock files): *_test.go, *.md, go.sum". It is "" when
// nothing is marked.
func ViewedLine(marked, total int, matched []string) string {
	if marked <= 0 {
		return ""
	}
	noun := "files"
	if total == 1 {
		noun = "file"
	}
	return fmt.Sprintf("Marked %d of %d %s as viewed (tests, docs, lock files): %s", marked, total, noun, strings.Join(matched, ", "))
}

// withLine ends body with line, after a blank line; an empty line leaves body as it is.
func withLine(body, line string) string {
	if line == "" {
		return body
	}
	body = strings.TrimRight(body, "\n")
	if body == "" {
		return line + "\n"
	}
	return body + "\n\n" + line + "\n"
}
