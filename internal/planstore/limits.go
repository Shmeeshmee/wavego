package planstore

import (
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// The limits of a stored plan (SPEC §2).
const (
	MaxFileBytes = 512 * 1024      // one file
	MaxPlanBytes = 4 * 1024 * 1024 // all files together
	MaxFiles     = 200
)

// topFiles are the files a plan may hold at its top level.
var topFiles = map[string]bool{
	"RUN.tsv":                true,
	"IMPLEMENTATION_PLAN.md": true,
	"SPEC.md":                true,
	"INTERFACES.md":          true,
	"INTEGRATE.md":           true,
	"INTEGRATE_EXTRA.md":     true,
	"README.md":              true,
}

// subFolders are the two folders a plan may hold, with the extension of their files.
var subFolders = map[string]string{"notes": ".txt", "tickets": ".md"}

// checkName says what is wrong with the file name of a plan, or "" when it is accepted.
func checkName(name string) string {
	switch {
	case name == "":
		return "a file without a name; give every file its name relative to the plan, such as RUN.tsv"
	case strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) || filepath.IsAbs(name) || filepath.VolumeName(name) != "":
		return fmt.Sprintf("%s is an absolute path; give the name relative to the plan, such as RUN.tsv", name)
	case strings.Contains(name, `\`):
		return fmt.Sprintf("%s has a backslash; separate folders with '/'", name)
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return fmt.Sprintf("%s has '..'; a plan's files stay inside the plan", name)
		}
	}
	if path.Clean(name) != name {
		return fmt.Sprintf("%s is not a plain relative name; write it as %s", name, path.Clean(name))
	}
	if topFiles[name] {
		return ""
	}
	if dir, file, ok := strings.Cut(name, "/"); ok {
		if ext, known := subFolders[dir]; known {
			if !strings.Contains(file, "/") && !strings.HasPrefix(file, ".") && strings.HasSuffix(file, ext) && len(file) > len(ext) {
				return ""
			}
			return fmt.Sprintf("%s is not accepted in %s/; that folder holds only <package>%s files", name, dir, ext)
		}
	}
	return fmt.Sprintf("%s is not a file a plan may hold; use %s, notes/<package>.txt or tickets/<package>.md",
		name, strings.Join(sortedTop(), ", "))
}

func sortedTop() []string {
	out := make([]string, 0, len(topFiles))
	for n := range topFiles {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// checkLimits checks the names and sizes of a plan's files and returns every problem, in name order. The
// accepted names are returned sorted.
func checkLimits(sizes map[string]int64) (accepted []string, problems []Problem) {
	names := make([]string, 0, len(sizes))
	for n := range sizes {
		names = append(names, n)
	}
	sort.Strings(names)
	var total int64
	for _, n := range names {
		total += sizes[n]
		if msg := checkName(n); msg != "" {
			problems = append(problems, Problem{File: n, Message: msg})
			continue
		}
		if sizes[n] > MaxFileBytes {
			problems = append(problems, Problem{File: n, Message: fmt.Sprintf("%s is %s; a file may be at most %s",
				n, kb(sizes[n]), kb(MaxFileBytes))})
			continue
		}
		accepted = append(accepted, n)
	}
	if len(names) > MaxFiles {
		problems = append(problems, Problem{Message: fmt.Sprintf("the plan has %d files; a plan may have at most %d files",
			len(names), MaxFiles)})
	}
	if total > MaxPlanBytes {
		problems = append(problems, Problem{Message: fmt.Sprintf("the plan is %s in all; a plan may be at most %s",
			kb(total), kb(MaxPlanBytes))})
	}
	if _, ok := sizes["RUN.tsv"]; !ok {
		problems = append(problems, Problem{File: "RUN.tsv", Message: "the plan has no RUN.tsv; every plan needs one"})
	}
	return accepted, problems
}

// kb writes a size in KB, rounded up so that a size just over a limit never reads as the limit.
func kb(n int64) string {
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}
