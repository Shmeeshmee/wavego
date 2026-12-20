package web

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// The numbers of v2.20 on the run and package pages: a package's main-thread turns against its turn budget
// (SPEC B3), the cache share of a batch (C1) and the inlined files a session never used (U1).

// turnMargin is run.turn_budget_margin of the config file when one is set and reads, else the default.
func (s *Server) turnMargin() float64 {
	if s.cfg == "" {
		return config.DefaultTurnBudgetMargin
	}
	c, err := config.LoadFile(s.cfg)
	if err != nil {
		return config.DefaultTurnBudgetMargin
	}
	return c.Run.TurnBudgetMargin
}

// pkgBudget is what the events say of one package's turns and budget.
type pkgBudget struct {
	turns     int // main-thread turns of its ended sessions
	budget    int
	source    string
	wrappedUp bool
	wrapUpAt  string // the time of its pkg.wrapup, written in the page's zone
	used      []string
	unused    []string
	counted   bool // a pkg.finalized carried the inlined lists
}

// budgetsOf reads every package's turns, turn budget, wrap-up and inlined use from the run's events.
func (s *Server) budgetsOf(evs []core.Event) map[core.PackageID]*pkgBudget {
	out := map[core.PackageID]*pkgBudget{}
	get := func(id core.PackageID) *pkgBudget {
		b := out[id]
		if b == nil {
			b = &pkgBudget{}
			out[id] = b
		}
		return b
	}
	for _, e := range evs {
		if e.Pkg == "" {
			continue
		}
		switch e.Type {
		case core.EvSessionExited:
			var d core.SessionExitedData
			if e.Decode(&d) == nil {
				get(e.Pkg).turns += d.Turns
			}
		case core.EvPkgQueued:
			var d core.PkgQueuedData
			if e.Decode(&d) == nil && d.TurnBudget > 0 {
				b := get(e.Pkg)
				b.budget, b.source = d.TurnBudget, d.TurnBudgetSource
			}
		case core.EvPkgWrapUp:
			b := get(e.Pkg)
			b.wrappedUp, b.wrapUpAt = true, fmtTimeIn(e.Time, s.loc)
		case core.EvPkgFinalized:
			var d core.PkgFinalizedData
			if e.Decode(&d) == nil && (d.InlinedUsed != nil || d.InlinedUnused != nil) {
				b := get(e.Pkg)
				b.used, b.unused, b.counted = d.InlinedUsed, d.InlinedUnused, true
			}
		}
	}
	return out
}

// noteBudget fills the row's turns, budget and marks: the turns of the ended sessions plus those of the running
// one, red past budget times margin, and whether wavego wrapped it up.
func (r *PkgRow) noteBudget(b *pkgBudget, ps core.PkgState, margin float64) {
	if b == nil {
		b = &pkgBudget{}
	}
	r.Turns = b.turns
	if ps.Status == core.PkgRunning {
		r.Turns += ps.Progress.Turns
	}
	r.TurnBudget, r.WrappedUp = b.budget, b.wrappedUp
	r.OverBudget = budget.Over(r.Turns, budget.Budget{Turns: b.budget}, margin)
}

// cacheShareText is the cache read input tokens over all input tokens (input, cache creation and cache read)
// of the usage, as a percentage; "" when there is no input.
func cacheShareText(u core.Usage) string {
	all := u.Input + u.CacheRead + u.CacheWrite
	if all <= 0 {
		return ""
	}
	return strconv.FormatFloat(float64(u.CacheRead)/float64(all)*100, 'f', 1, 64) + "%"
}

// UnusedFile is one inlined file a package's sessions never used, with its size in the brief.
type UnusedFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	// SizeText is Size for a person: "12.5 KB", "-" when it is not known.
	SizeText string `json:"-"`
}

// unusedFiles gives each unused path its size: the inlined text in the brief, else the file in the repository;
// 0 when neither is found.
func unusedFiles(unused []string, brief, repo string) []UnusedFile {
	sizes := inlinedSizes(brief)
	out := []UnusedFile{}
	for _, p := range unused {
		n, ok := sizes[p]
		if !ok && repo != "" {
			if fi, err := os.Stat(filepath.Join(repo, filepath.FromSlash(p))); err == nil && fi.Mode().IsRegular() {
				n = fi.Size()
			}
		}
		f := UnusedFile{Path: p, Size: n, SizeText: "-"}
		if ok || n > 0 {
			f.SizeText = fmtKB(n)
		}
		out = append(out, f)
	}
	return out
}

// inlinedSizes reads the size of each file a brief puts in whole: the text between the fences under its
// "## `<path>`" heading (internal/brief writes it so, with a fence longer than any in the text).
func inlinedSizes(brief string) map[string]int64 {
	out := map[string]int64{}
	lines := strings.Split(brief, "\n")
	for i := 0; i < len(lines); i++ {
		name, ok := inlinedHeading(lines[i])
		if !ok {
			continue
		}
		j := i + 1
		for j < len(lines) && j <= i+4 && !strings.HasPrefix(lines[j], "```") && !strings.HasPrefix(lines[j], "~~~") {
			j++
		}
		if j >= len(lines) || j > i+4 {
			continue
		}
		fence := fencePrefix(lines[j])
		var n int64
		k := j + 1
		for ; k < len(lines) && lines[k] != fence; k++ {
			n += int64(len(lines[k])) + 1
		}
		if k < len(lines) {
			out[name] = n
			i = k
		}
	}
	return out
}

// inlinedHeading reads the path of a "## `<path>`" heading, with or without a note after it.
func inlinedHeading(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "## `")
	if !ok {
		return "", false
	}
	end := strings.Index(rest, "`")
	if end <= 0 {
		return "", false
	}
	if tail := rest[end+1:]; tail != "" && !strings.HasPrefix(tail, " (") {
		return "", false
	}
	return rest[:end], true
}

// fencePrefix is the fence characters that open a fenced block, without its language.
func fencePrefix(line string) string {
	c := line[0]
	n := 0
	for n < len(line) && line[n] == c {
		n++
	}
	return line[:n]
}

// fmtKB writes a size in KB with one decimal: "12.5 KB".
func fmtKB(n int64) string {
	return strconv.FormatFloat(float64(n)/1024, 'f', 1, 64) + " KB"
}

// readBrief is the brief of a package of the run in folder dir; "" when it cannot be read.
func readBrief(dir string, pkg core.PackageID) string {
	b, err := os.ReadFile(filepath.Join(dir, "packages", string(pkg), "brief.md"))
	if err != nil {
		return ""
	}
	return string(b)
}
