package flow

import (
	"errors"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/prsize"
)

// interfacesFile is the plan file whose §1 table gives each package's files.
const interfacesFile = "INTERFACES.md"

// rootFolder is the folder a glob at the top of the repository (such as "*.md") stands for: it contains every
// path.
const rootFolder = "./"

// notReadable opens every reason a plan's footprint is "everything" for (SPEC F2).
const notReadable = "INTERFACES §1 not readable"

// backticked matches one backticked token.
var backticked = regexp.MustCompile("`([^`]+)`")

// FootprintOf reads the footprint of a plan (SPEC F2): the paths of its INTERFACES.md §1 table and the services
// its RUN.tsv may start. A plan whose §1 table cannot be read, or one of whose rows names no path, is
// "everything", with the reason in Why.
func FootprintOf(src core.PlanSource) Footprint {
	paths, skipped, why := footprintPaths(src)
	if why != "" {
		return Footprint{Everything: true, Why: why, Skipped: skipped}
	}
	p, err := plan.Load(src)
	if err != nil {
		return Footprint{Everything: true, Why: "RUN.tsv not readable: " + err.Error(), Skipped: skipped}
	}
	return Footprint{Paths: paths, Services: planServices(p), Skipped: skipped}
}

// footprintPaths returns the paths of the §1 table of src's INTERFACES.md and the backticked tokens of its files
// cells not read as paths (in order, once each), or why the paths cannot be read.
func footprintPaths(src core.PlanSource) ([]string, []string, string) {
	md, err := src.ReadFile(interfacesFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, notReadable + ": no " + interfacesFile
	case err != nil:
		return nil, nil, notReadable + ": " + err.Error()
	}
	sec, ok := plan.NumberedSection(md, "1")
	if !ok {
		return nil, nil, notReadable + ": " + interfacesFile + " has no §1"
	}
	rows := tableRows(sec)
	if len(rows) == 0 {
		return nil, nil, notReadable + ": §1 has no table"
	}
	seen, seenSkip := map[string]bool{}, map[string]bool{}
	var paths, skipped []string
	for _, r := range rows {
		found, skip := tokenPaths(r.files)
		for _, t := range skip {
			if !seenSkip[t] {
				seenSkip[t] = true
				skipped = append(skipped, t)
			}
		}
		if len(found) == 0 {
			return nil, skipped, notReadable + ": the row for " + r.name + " names no path"
		}
		for _, p := range found {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	sort.Strings(paths)
	return paths, skipped, ""
}

// row is one body row of a §1 table: its first cell and its files cell.
type row struct {
	name, files string
}

// tableRows returns the body rows of every markdown table of sec. The files column is the one whose header
// names files or paths, else the last one.
func tableRows(sec string) []row {
	var rows []row
	var header []string
	col := -1
	for _, line := range strings.Split(sec, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			header, col = nil, -1
			continue
		}
		cells := splitCells(line)
		switch {
		case header == nil:
			header = cells
			col = len(cells) - 1
			for i, c := range cells {
				c = strings.ToLower(c)
				if strings.Contains(c, "file") || strings.Contains(c, "path") {
					col = i
					break
				}
			}
		case isSeparator(cells):
		default:
			r := row{}
			if len(cells) > 0 {
				r.name = strings.Trim(cells[0], " `*")
			}
			if col >= 0 && col < len(cells) {
				r.files = cells[col]
			}
			if r.name == "" {
				r.name = "an unnamed package"
			}
			rows = append(rows, r)
		}
	}
	return rows
}

// splitCells splits a table line into its trimmed cells; an escaped "\|" stays inside its cell.
func splitCells(line string) []string {
	line = strings.TrimPrefix(line, "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = strings.TrimSuffix(line, "|")
	}
	var cells []string
	var b strings.Builder
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && line[i+1] == '|':
			b.WriteByte('|')
			i++
		case line[i] == '|':
			cells = append(cells, strings.TrimSpace(b.String()))
			b.Reset()
		default:
			b.WriteByte(line[i])
		}
	}
	return append(cells, strings.TrimSpace(b.String()))
}

// isSeparator reports whether cells are a table's "|---|:---:|" line.
func isSeparator(cells []string) bool {
	for _, c := range cells {
		if strings.Trim(c, "-: ") != "" || !strings.Contains(c, "-") {
			return false
		}
	}
	return len(cells) > 0
}

// tokenPaths returns the paths of the backticked tokens of a files cell (see looksLikePath), and the other
// tokens, trimmed, as skipped.
func tokenPaths(cell string) (paths, skipped []string) {
	for _, m := range backticked.FindAllStringSubmatch(cell, -1) {
		if p, ok := cleanPath(m[1]); ok {
			paths = append(paths, p)
		} else if t := strings.TrimSpace(m[1]); t != "" {
			skipped = append(skipped, t)
		}
	}
	return paths, skipped
}

// looksLikePath reports whether a trimmed backticked token reads as a path (SPEC S2): no space; a "/", or a file
// extension of 1 to 6 letters or digits (at least one letter) after its last "." with something before that
// "."; not a dotted Go or JS identifier (an upper-case letter right after a "." of its last segment, or, with no
// "/", a mixed-case name starting with an upper-case letter before the dot, such as "CreateOut.Estimates" or
// "core.Forge"); and not a lone ".css"-like token starting with "." without a "/".
func looksLikePath(tok string) bool {
	if tok == "" || strings.ContainsAny(tok, " \t") {
		return false
	}
	last := tok[strings.LastIndex(tok, "/")+1:]
	for i := 0; i+1 < len(last); i++ {
		if last[i] == '.' && isUpper(last[i+1]) {
			return false
		}
	}
	if strings.Contains(tok, "/") {
		return true
	}
	dot := strings.LastIndex(tok, ".")
	if dot <= 0 || !isExtension(tok[dot+1:]) {
		return false
	}
	stem := tok[:dot]
	return !(isUpper(stem[0]) && strings.ToUpper(stem) != stem)
}

// isExtension reports whether ext is 1 to 6 letters or digits with at least one letter.
func isExtension(ext string) bool {
	if len(ext) == 0 || len(ext) > 6 {
		return false
	}
	letter := false
	for i := 0; i < len(ext); i++ {
		c := ext[i]
		switch {
		case c >= 'a' && c <= 'z' || isUpper(c):
			letter = true
		case c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return letter
}

func isUpper(c byte) bool { return c >= 'A' && c <= 'Z' }

// cleanPath turns a backticked token into a footprint path: a glob counts as the folder before its first "*"
// (or "?" or "["), a trailing "/..." is the folder, a trailing "/" marks a folder, and the result is cleaned.
func cleanPath(tok string) (string, bool) {
	tok = strings.TrimSpace(tok)
	if !looksLikePath(tok) {
		return "", false
	}
	if strings.HasSuffix(tok, "/...") {
		tok = strings.TrimSuffix(tok, "...")
	}
	if i := strings.IndexAny(tok, "*?["); i >= 0 {
		tok = tok[:strings.LastIndex(tok[:i], "/")+1]
		if tok == "" {
			return rootFolder, true
		}
	}
	folder := strings.HasSuffix(tok, "/")
	p := path.Clean(tok)
	if p == "." || p == "/" {
		return rootFolder, true
	}
	if folder {
		p += "/"
	}
	return p, true
}

// planServices returns the services a plan may start: its "services" and "integrate-services" headers and
// the services column of its rows, without "none"; {"all"} when any of them says all.
func planServices(p *core.Plan) []string {
	lists := [][]string{p.Services, p.IntegrateServices}
	for _, pk := range p.Packages {
		lists = append(lists, pk.Services)
	}
	seen := map[string]bool{}
	var out []string
	for _, l := range lists {
		for _, s := range l {
			s, _ = core.OwnService(strings.TrimSpace(s))
			switch {
			case strings.EqualFold(s, core.ServicesAll):
				return []string{core.ServicesAll}
			case s == "" || s == "-" || strings.EqualFold(s, core.ServicesNone) || seen[s]:
			default:
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

// contains reports whether footprint path a is b or a folder that contains it, by whole path segments.
func contains(a, b string) bool {
	if a == b || a == rootFolder {
		return true
	}
	return strings.HasSuffix(a, "/") && strings.HasPrefix(b, a)
}

// Overlap reports whether two plans may not run side by side (SPEC F2), with the reason: the "everything"
// footprint's Why, "shares <path>" (the inner path when one is a folder of the other), "shares the service
// <name>" or "may start all services". It is OverlapWith with no shared files.
func Overlap(a, b Footprint) (bool, string) {
	ok, why, _ := OverlapWith(a, b, nil)
	return ok, why
}

// OverlapWith is Overlap with the globs of flow.shared_ok (v2.26 SPEC S1): a path that matches them, or a
// folder they match whole, is left out on both sides, and shared lists the paths the two plans share only
// through such paths (the inner path when one is a folder of the other), in order and once each. Services are
// unchanged. With an "everything" footprint shared is nil.
func OverlapWith(a, b Footprint, sharedOK []string) (overlap bool, why string, shared []string) {
	switch {
	case a.Everything:
		return true, a.Why, nil
	case b.Everything:
		return true, b.Why, nil
	}
	okA, okB := sharedOf(a.Paths, sharedOK), sharedOf(b.Paths, sharedOK)
	seen := map[string]bool{}
	for i, p := range a.Paths {
		for j, q := range b.Paths {
			inner := ""
			switch {
			case contains(p, q):
				inner = q
			case contains(q, p):
				inner = p
			default:
				continue
			}
			if okA[i] || okB[j] {
				if !seen[inner] {
					seen[inner] = true
					shared = append(shared, inner)
				}
				continue
			}
			if !overlap {
				overlap, why = true, "shares "+inner
			}
		}
	}
	if overlap {
		return true, why, shared
	}
	if hasAll(a.Services) || hasAll(b.Services) {
		return true, "may start all services", shared
	}
	for _, s := range a.Services {
		for _, t := range b.Services {
			if s == t {
				return true, "shares the service " + s, shared
			}
		}
	}
	return false, "", shared
}

// sharedOf tells for each footprint path whether flow.shared_ok leaves it out: a file that matches a glob, or
// a folder that a glob matches whole ("docs/" for "docs/**": the glob with its trailing ** matching nothing).
func sharedOf(paths, sharedOK []string) []bool {
	out := make([]bool, len(paths))
	if len(sharedOK) == 0 {
		return out
	}
	for i, p := range paths {
		if dir, ok := strings.CutSuffix(p, "/"); ok {
			out[i] = dir != "" && dir != "." && wholeFolder(sharedOK, dir)
			continue
		}
		out[i] = prsize.Match(sharedOK, p)
	}
	return out
}

// wholeFolder reports whether a glob of globs matches every path under the folder dir: a glob with a / that
// ends in a ** segment and matches dir itself, its ** standing for none of the segments.
func wholeFolder(globs []string, dir string) bool {
	for _, g := range globs {
		g = strings.TrimSpace(g)
		if strings.Contains(g, "/") && strings.HasSuffix(g, "/**") && prsize.Match([]string{g}, dir) {
			return true
		}
	}
	return false
}

// hasAll reports whether services include "all".
func hasAll(services []string) bool {
	for _, s := range services {
		if strings.EqualFold(s, core.ServicesAll) {
			return true
		}
	}
	return false
}

// Plan orders the plans of a flow (SPEC F2): each plan depends on every earlier plan it overlaps, and is put in
// a lane for display: a plan with no dependency opens a lane, any other joins the lane of its latest
// dependency. A plan missing from prints counts as "everything". The reasons read "shares internal/x.go with
// v2.13", "shares the service db with v2.13", "may start all services with v2.13"; when the earlier plan is
// "everything", "v2.13: INTERFACES §1 not readable: …"; when the plan itself is, its own Why. It is PlanWith
// with no shared files.
func Plan(names []string, prints map[string]Footprint) Lanes {
	return PlanWith(names, prints, nil)
}

// PlanWith is Plan with the globs of flow.shared_ok (v2.26 SPEC S1): paths they match do not order plans, and
// a plan that shares only such paths with an earlier plan it is not ordered after, even through other plans,
// gets one note per path in Shared: "also changes docs/COMMANDS.md with v2.18 (merged at its land)".
func PlanWith(names []string, prints map[string]Footprint, sharedOK []string) Lanes {
	l := Lanes{Deps: map[string][]string{}, Why: map[string][]string{}, Shared: map[string][]string{}}
	fp := func(name string) Footprint {
		if f, ok := prints[name]; ok {
			return f
		}
		return Footprint{Everything: true, Why: "no footprint"}
	}
	lane := map[string]int{}
	after := map[string]map[string]bool{} // plan -> every earlier plan it waits for, directly or not
	for i, name := range names {
		me := fp(name)
		deps, why := []string{}, []string{}
		type note struct{ plan, path string }
		var notes []note
		for _, earlier := range names[:i] {
			other := fp(earlier)
			ok, reason, shared := OverlapWith(me, other, sharedOK)
			if !ok {
				for _, p := range shared {
					notes = append(notes, note{earlier, p})
				}
				continue
			}
			switch {
			case me.Everything:
				reason = me.Why
			case other.Everything:
				reason = earlier + ": " + other.Why
			default:
				reason += " with " + earlier
			}
			deps = append(deps, earlier)
			why = append(why, reason)
		}
		l.Deps[name], l.Why[name] = deps, why
		after[name] = map[string]bool{}
		for _, d := range deps {
			after[name][d] = true
			for e := range after[d] {
				after[name][e] = true
			}
		}
		for _, n := range notes {
			if !after[name][n.plan] {
				l.Shared[name] = append(l.Shared[name], "also changes "+n.path+" with "+n.plan+" (merged at its land)")
			}
		}
		if len(deps) == 0 {
			lane[name] = len(l.Lanes)
			l.Lanes = append(l.Lanes, []string{name})
			continue
		}
		k := lane[deps[len(deps)-1]]
		lane[name] = k
		l.Lanes[k] = append(l.Lanes[k], name)
	}
	return l
}
