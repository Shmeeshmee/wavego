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
	paths, why := footprintPaths(src)
	if why != "" {
		return Footprint{Everything: true, Why: why}
	}
	p, err := plan.Load(src)
	if err != nil {
		return Footprint{Everything: true, Why: "RUN.tsv not readable: " + err.Error()}
	}
	return Footprint{Paths: paths, Services: planServices(p)}
}

// footprintPaths returns the paths of the §1 table of src's INTERFACES.md, or why they cannot be read.
func footprintPaths(src core.PlanSource) ([]string, string) {
	md, err := src.ReadFile(interfacesFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, notReadable + ": no " + interfacesFile
	case err != nil:
		return nil, notReadable + ": " + err.Error()
	}
	sec, ok := plan.NumberedSection(md, "1")
	if !ok {
		return nil, notReadable + ": " + interfacesFile + " has no §1"
	}
	rows := tableRows(sec)
	if len(rows) == 0 {
		return nil, notReadable + ": §1 has no table"
	}
	seen := map[string]bool{}
	var paths []string
	for _, r := range rows {
		found := tokenPaths(r.files)
		if len(found) == 0 {
			return nil, notReadable + ": the row for " + r.name + " names no path"
		}
		for _, p := range found {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	sort.Strings(paths)
	return paths, ""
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

// tokenPaths returns the paths of the backticked tokens of a files cell: every token with a "/" or a "." and no
// space.
func tokenPaths(cell string) []string {
	var out []string
	for _, m := range backticked.FindAllStringSubmatch(cell, -1) {
		if p, ok := cleanPath(m[1]); ok {
			out = append(out, p)
		}
	}
	return out
}

// cleanPath turns a backticked token into a footprint path: a glob counts as the folder before its first "*"
// (or "?" or "["), a trailing "/..." is the folder, a trailing "/" marks a folder, and the result is cleaned.
func cleanPath(tok string) (string, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" || strings.ContainsAny(tok, " \t") || !strings.ContainsAny(tok, "/.") {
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
			s = strings.TrimSpace(s)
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
// <name>" or "may start all services".
func Overlap(a, b Footprint) (bool, string) {
	switch {
	case a.Everything:
		return true, a.Why
	case b.Everything:
		return true, b.Why
	}
	for _, p := range a.Paths {
		for _, q := range b.Paths {
			switch {
			case contains(p, q):
				return true, "shares " + q
			case contains(q, p):
				return true, "shares " + p
			}
		}
	}
	if hasAll(a.Services) || hasAll(b.Services) {
		return true, "may start all services"
	}
	for _, s := range a.Services {
		for _, t := range b.Services {
			if s == t {
				return true, "shares the service " + s
			}
		}
	}
	return false, ""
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
// "everything", "v2.13: INTERFACES §1 not readable: …"; when the plan itself is, its own Why.
func Plan(names []string, prints map[string]Footprint) Lanes {
	l := Lanes{Deps: map[string][]string{}, Why: map[string][]string{}}
	fp := func(name string) Footprint {
		if f, ok := prints[name]; ok {
			return f
		}
		return Footprint{Everything: true, Why: "no footprint"}
	}
	lane := map[string]int{}
	for i, name := range names {
		me := fp(name)
		deps, why := []string{}, []string{}
		for _, earlier := range names[:i] {
			other := fp(earlier)
			ok, reason := Overlap(me, other)
			if !ok {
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
