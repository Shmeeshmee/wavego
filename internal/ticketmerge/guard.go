// Package ticketmerge holds what stands between a ticket's reviewed pull request and a merge without a
// person (v2.8 SPEC §6): the guard on its size and its files, and the start of a detached land with the
// owner's say-so.
package ticketmerge

import (
	"fmt"
	"path"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// DefaultMaxLines is the line limit when the caller gives none (tickets.max_lines, SPEC L1).
const DefaultMaxLines = 400

// maxNamed is how many sensitive files a reason names before "and N more".
const maxNamed = 5

// Guard says whether pull request pr may be landed without a person: at most maxLines changed lines (added
// plus removed; 0 or less means DefaultMaxLines) and no changed file matching a glob of sensitive. When it
// may not, reason says why in sentences that name the line count or the files. err is a failed forge call or
// a malformed glob; ok is then false.
func Guard(f core.IssueForge, pr int, maxLines int, sensitive []string) (ok bool, reason string, err error) {
	if maxLines <= 0 {
		maxLines = DefaultMaxLines
	}
	for _, g := range sensitive {
		if _, err := Match(g, "x"); err != nil {
			return false, "", fmt.Errorf("tickets.sensitive: %w", err)
		}
	}
	lines, files, err := f.DiffStat(pr)
	if err != nil {
		return false, "", fmt.Errorf("read the diff of pull request #%d: %w", pr, err)
	}
	var reasons []string
	if lines > maxLines {
		reasons = append(reasons, fmt.Sprintf("The pull request changes %d lines, more than the %d a merge without a person may have.",
			lines, maxLines))
	}
	var hit []string
	for _, file := range files {
		if Sensitive(file, sensitive) {
			hit = append(hit, clean(file))
		}
	}
	if len(hit) > 0 {
		reasons = append(reasons, fmt.Sprintf("The pull request touches %s: %s.",
			plural(len(hit), "a sensitive file that needs a person", "sensitive files that need a person"), named(hit)))
	}
	return len(reasons) == 0, strings.Join(reasons, " "), nil
}

// Sensitive says whether file matches one of globs. A malformed glob matches nothing.
func Sensitive(file string, globs []string) bool {
	file = clean(file)
	for _, g := range globs {
		if ok, _ := Match(g, file); ok {
			return true
		}
	}
	return false
}

// Match reports whether the slash-separated path name matches pattern. A segment "**" matches zero or more
// whole segments; any other segment matches one segment as path.Match does (*, ?, [...]). A pattern is
// anchored at the repository's root: "go.mod" is only the root's go.mod, "**/go.mod" is any.
func Match(pattern, name string) (bool, error) {
	pattern = strings.Trim(clean(pattern), "/")
	if pattern == "" {
		return false, fmt.Errorf("empty glob")
	}
	ps := strings.Split(pattern, "/")
	for _, p := range ps {
		if p == "**" {
			continue
		}
		if strings.Contains(p, "**") {
			return false, fmt.Errorf("glob %q: ** must be a whole path segment", pattern)
		}
		if _, err := path.Match(p, ""); err != nil {
			return false, fmt.Errorf("glob %q: %w", pattern, err)
		}
	}
	return matchSegs(ps, strings.Split(strings.Trim(clean(name), "/"), "/")), nil
}

// matchSegs matches the segments of a checked pattern against the segments of a path.
func matchSegs(ps, ns []string) bool {
	for len(ps) > 0 {
		if ps[0] == "**" {
			for len(ps) > 1 && ps[1] == "**" {
				ps = ps[1:]
			}
			for i := 0; i <= len(ns); i++ {
				if matchSegs(ps[1:], ns[i:]) {
					return true
				}
			}
			return false
		}
		if len(ns) == 0 {
			return false
		}
		if ok, _ := path.Match(ps[0], ns[0]); !ok {
			return false
		}
		ps, ns = ps[1:], ns[1:]
	}
	return len(ns) == 0
}

// clean makes a path of the diff slash-separated without a leading "./".
func clean(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	return p
}

// named lists files, at most maxNamed of them, then "and N more".
func named(files []string) string {
	if len(files) <= maxNamed {
		return strings.Join(files, ", ")
	}
	return strings.Join(files[:maxNamed], ", ") + fmt.Sprintf(" and %d more", len(files)-maxNamed)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
