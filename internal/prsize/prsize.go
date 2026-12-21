// Package prsize measures a pull request: which of its files are low-risk (tests, docs, lock files: the
// pr.auto_viewed globs) and how many lines of real code it changes (v2.22).
package prsize

import (
	"path"
	"strconv"
	"strings"
)

// Match tells whether path matches one of globs. In a glob, * and ? stay within a path segment, a segment of
// ** matches any number of segments (none too), and a glob with no / matches the file name in any folder.
// A malformed glob matches nothing.
func Match(globs []string, p string) bool {
	p = strings.TrimPrefix(strings.TrimSpace(p), "./")
	if p == "" {
		return false
	}
	segs := strings.Split(p, "/")
	for _, g := range globs {
		g = strings.TrimPrefix(strings.TrimSpace(g), "./")
		if g == "" {
			continue
		}
		if !strings.Contains(g, "/") {
			if ok, err := path.Match(g, segs[len(segs)-1]); err == nil && ok {
				return true
			}
			continue
		}
		if matchSegs(strings.Split(g, "/"), segs) {
			return true
		}
	}
	return false
}

// matchSegs matches the segments of a glob against the segments of a path.
func matchSegs(glob, segs []string) bool {
	for len(glob) > 0 {
		if glob[0] == "**" {
			for len(glob) > 0 && glob[0] == "**" {
				glob = glob[1:]
			}
			if len(glob) == 0 {
				return true
			}
			for i := 0; i <= len(segs); i++ {
				if matchSegs(glob, segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, err := path.Match(glob[0], segs[0]); err != nil || !ok {
			return false
		}
		glob, segs = glob[1:], segs[1:]
	}
	return len(segs) == 0
}

// BadGlob returns why a glob cannot be used, "" when it can: an absolute glob, or a segment path.Match refuses.
func BadGlob(g string) string {
	g = strings.TrimSpace(g)
	if strings.HasPrefix(g, "/") {
		return "it starts with /; write it from the repository's root without the /"
	}
	for _, s := range strings.Split(g, "/") {
		if _, err := path.Match(s, ""); err != nil {
			return "its segment " + strconv.Quote(s) + " is malformed"
		}
	}
	return ""
}

// RealLines reads `git diff --numstat` output and adds up the changed lines (added plus removed): real for
// the files that match no glob, other for the ones that do. A binary file ("-" for both counts) adds 0. A
// renamed file is judged by its new path.
func RealLines(numstat string, globs []string) (real, other int) {
	for _, line := range strings.Split(numstat, "\n") {
		f := strings.SplitN(strings.TrimRight(line, "\r"), "\t", 3)
		if len(f) != 3 {
			continue
		}
		add, err1 := strconv.Atoi(f[0])
		del, err2 := strconv.Atoi(f[1])
		if err1 != nil || err2 != nil {
			continue // binary, or not a numstat line
		}
		if Match(globs, renamedTo(f[2])) {
			other += add + del
		} else {
			real += add + del
		}
	}
	return real, other
}

// renamedTo returns the new path of a numstat path: "old => new" or "dir/{old => new}/file".
func renamedTo(p string) string {
	if i := strings.Index(p, "{"); i >= 0 {
		if j := strings.Index(p[i:], "}"); j >= 0 {
			inner := p[i+1 : i+j]
			if _, to, ok := strings.Cut(inner, " => "); ok {
				return strings.ReplaceAll(p[:i]+to+p[i+j+1:], "//", "/")
			}
		}
	}
	if _, to, ok := strings.Cut(p, " => "); ok {
		return to
	}
	return p
}
