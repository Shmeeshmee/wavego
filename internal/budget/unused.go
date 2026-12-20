package budget

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// UnusedRuns is how many of a project's last runs that inlined a file must all have left it unused before a
// plan check warns about it (SPEC U1).
const UnusedRuns = 3

// UnusedReads gives, for each package of reads, the entries that were inlined and never used in each of the
// project's last three runs that inlined them (SPEC U1). A run inlined a file when one of its packages lists
// it in InlinedUsed or InlinedUnused, and used it when one of them lists it in InlinedUsed. An entry's line
// range is dropped, so "a.go:10-20" matches the history's "a.go"; the result names the file, once, in the
// order of the entries. A file inlined in fewer than three of the project's runs is never named, so neither
// is anything of a project with fewer than three runs.
func UnusedReads(project string, runs []store.HistoryLine, reads map[core.PackageID][]string) map[core.PackageID][]string {
	var mine []store.HistoryLine
	for _, l := range runs {
		if l.Project == project {
			mine = append(mine, l)
		}
	}
	if len(mine) < UnusedRuns {
		return nil
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].Started.Before(mine[j].Started) })

	// verdict caches each file's answer: unused in each of its last three runs that inlined it.
	verdict := map[string]bool{}
	unused := func(file string) bool {
		if v, ok := verdict[file]; ok {
			return v
		}
		seen, all := 0, true
		for i := len(mine) - 1; i >= 0 && seen < UnusedRuns; i-- {
			inlined, used := false, false
			for _, p := range mine[i].Packages {
				if contains(p.InlinedUsed, file) {
					inlined, used = true, true
					break
				}
				if contains(p.InlinedUnused, file) {
					inlined = true
				}
			}
			if !inlined {
				continue
			}
			seen++
			if used {
				all = false
				break
			}
		}
		verdict[file] = seen == UnusedRuns && all
		return verdict[file]
	}

	var out map[core.PackageID][]string
	for id, entries := range reads {
		done := map[string]bool{}
		for _, e := range entries {
			file := readFile(e)
			if file == "" || done[file] {
				continue
			}
			done[file] = true
			if unused(file) {
				if out == nil {
					out = map[core.PackageID][]string{}
				}
				out[id] = append(out[id], file)
			}
		}
	}
	return out
}

// readFile is a Reads entry or a history path as UnusedReads compares them: in slash form, cleaned, without
// a line range.
func readFile(entry string) string {
	s := filepath.ToSlash(filepath.Clean(lineRange.ReplaceAllString(strings.TrimSpace(entry), "")))
	if s == "." {
		return ""
	}
	return strings.TrimPrefix(s, "./")
}

func contains(paths []string, file string) bool {
	for _, p := range paths {
		if readFile(p) == file {
			return true
		}
	}
	return false
}

// UnusedWarning is the plan check's warning about a Reads entry UnusedReads named (SPEC U1).
func UnusedWarning(id core.PackageID, file string) string {
	return fmt.Sprintf("package %s: %s was inlined and never used in the last %d runs; name a line range or drop it",
		id, file, UnusedRuns)
}

// UnusedWarnings are the warnings about the plan's Reads entries that the project's runs inlined and never
// used, in the order of the plan's packages.
func UnusedWarnings(src core.PlanSource, p *core.Plan, project string, runs []store.HistoryLine) []string {
	if len(runs) == 0 {
		return nil
	}
	unused := UnusedReads(project, runs, PlanReads(src, p))
	var out []string
	for _, pk := range p.Packages {
		for _, f := range unused[pk.ID] {
			out = append(out, UnusedWarning(pk.ID, f))
		}
	}
	return out
}

// PlanReads are the file entries of each package's Reads line in the plan's IMPLEMENTATION_PLAN.md, as
// brief.ParseReads finds them, a line range kept as ":from-to". A package with no section or no Reads line
// has none.
func PlanReads(src core.PlanSource, p *core.Plan) map[core.PackageID][]string {
	if src == nil || p == nil {
		return nil
	}
	md, err := src.ReadFile("IMPLEMENTATION_PLAN.md")
	if err != nil {
		return nil
	}
	out := map[core.PackageID][]string{}
	for _, pk := range p.Packages {
		sec, err := plan.Section(md, pk.ID)
		if err != nil {
			continue
		}
		for _, r := range brief.ParseReads(readsItem(sec)) {
			e := r.Path
			if r.From > 0 {
				e = fmt.Sprintf("%s:%d-%d", r.Path, r.From, r.To)
			}
			out[pk.ID] = append(out[pk.ID], e)
		}
	}
	return out
}

// readsItem is a package section's Reads item with its continuation lines, joined by spaces; empty when the
// section has none. It finds the item as the brief does (brief's readsLine).
func readsItem(section string) string {
	lines := strings.Split(section, "\n")
	for i, l := range lines {
		if !strings.Contains(l, "**Reads:**") && !strings.HasPrefix(strings.TrimLeft(l, "-* "), "Reads:") {
			continue
		}
		parts := []string{strings.TrimSpace(l)}
		for _, c := range lines[i+1:] {
			t := strings.TrimSpace(c)
			if t == "" || c[0] != ' ' && c[0] != '\t' || strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
				break
			}
			parts = append(parts, t)
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// ReadRuns reads the history lines of the history file under home (history.jsonl; none when it is missing),
// in the file's order. A line it cannot read is skipped, and a later line of the same run replaces an earlier
// one, as the store reads it.
func ReadRuns(home string) ([]store.HistoryLine, error) {
	f, err := os.Open(filepath.Join(home, "history.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var order []string
	byID := map[string]store.HistoryLine{}
	br := bufio.NewReader(f)
	for {
		line, rerr := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var l store.HistoryLine
			if json.Unmarshal(line, &l) == nil && l.ID != "" {
				if _, ok := byID[l.ID]; !ok {
					order = append(order, l.ID)
				}
				byID[l.ID] = l
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	lines := make([]store.HistoryLine, len(order))
	for i, id := range order {
		lines[i] = byID[id]
	}
	return lines, nil
}
