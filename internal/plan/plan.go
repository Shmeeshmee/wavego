// Package plan reads a plan folder: RUN.tsv, its batches, and the sections of the plan's markdown files.
package plan

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// RunFile is the name of the run file inside a plan folder.
const RunFile = "RUN.tsv"

// defaultColumns are the columns of a RUN.tsv without a column header line.
var defaultColumns = []string{"package", "tickets", "title", "hold"}

// headerKey matches a "# key: value" header line.
var headerKey = regexp.MustCompile(`^#\s*([A-Za-z][A-Za-z0-9-]*)\s*:\s*(.*)$`)

// Load reads the plan's RUN.tsv from src. Plan.Dir is src.Name(): for a repository folder, the folder relative
// to the repository root; for a stored plan, its name. Nothing else of src is assumed: no folder is read.
func Load(src core.PlanSource) (*core.Plan, error) {
	path := filepath.Join(src.Path(), RunFile)
	data, err := src.ReadFile(RunFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if src.Kind() == core.PlanStore {
				return nil, fmt.Errorf("the stored plan %s has no RUN.tsv; put the plan again with one", src.Name())
			}
			return nil, fmt.Errorf("%s: no such file; a plan folder needs a RUN.tsv (check the plan path)", path)
		}
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	p, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	p.Dir = src.Name()
	return p, nil
}

// lines records where Parse found what CheckServices names in its errors.
type lines struct {
	row                     map[core.PackageID]int // the line of each package's row
	services, integrateSvcs int                    // the lines of "# services:" and "# integrate-services:"
}

// Parse reads the text of a RUN.tsv; Dir is left empty. Errors name the line.
func Parse(data []byte) (*core.Plan, error) {
	p, _, err := parse(data)
	return p, err
}

// parse is Parse that also returns the lines of the rows and the services headers.
func parse(data []byte) (*core.Plan, *lines, error) {
	p := &core.Plan{Base: "main"}
	ln := &lines{}
	servicesColumn := false
	var columns []string
	type batchLine struct {
		line int
		ids  []core.PackageID
	}
	var batches []batchLine
	rowLine := map[core.PackageID]int{}
	prLine := 0 // the line of "# pr:"

	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimRight(sc.Text(), "\r")
		if n == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			body := strings.TrimLeft(strings.TrimPrefix(line, "#"), " ")
			if columns == nil && strings.Contains(body, "\t") && strings.TrimSpace(strings.Split(body, "\t")[0]) == "package" {
				for _, f := range strings.Split(body, "\t") {
					c := strings.ToLower(strings.TrimSpace(f))
					columns = append(columns, c)
					servicesColumn = servicesColumn || c == "services"
					p.Graph = p.Graph || c == "after"
				}
				continue
			}
			m := headerKey.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			key, val := strings.ToLower(m[1]), strings.TrimSpace(m[2])
			if err := setHeader(p, key, val); err != nil {
				return nil, nil, fmt.Errorf("line %d: %w", n, err)
			}
			switch key {
			case "services":
				ln.services = n
			case "integrate-services":
				ln.integrateSvcs = n
			case "pr":
				prLine = n
			}
			if key == "batch" {
				var ids []core.PackageID
				for _, f := range strings.Fields(val) {
					ids = append(ids, core.PackageID(f))
				}
				if len(ids) == 0 {
					return nil, nil, fmt.Errorf("line %d: empty batch; list its packages like \"# batch: 1.1 1.2\" or remove the line", n)
				}
				batches = append(batches, batchLine{n, ids})
			}
			continue
		}
		cols := columns
		if cols == nil {
			cols = defaultColumns
		}
		pk, err := parseRow(line, cols)
		if err != nil {
			return nil, nil, fmt.Errorf("line %d: %w", n, err)
		}
		if first, ok := rowLine[pk.ID]; ok {
			return nil, nil, fmt.Errorf("line %d: package %s has a second row (the first is on line %d); keep one", n, pk.ID, first)
		}
		rowLine[pk.ID] = n
		p.Packages = append(p.Packages, pk)
	}
	if err := sc.Err(); err != nil {
		return nil, nil, fmt.Errorf("line %d: %w", n+1, err)
	}
	if err := oneTicket(data); err != nil {
		return nil, nil, err
	}
	if p.Prefix == "" {
		return nil, nil, errors.New("no \"# prefix:\" line; add one such as \"# prefix: abc1\" before the rows")
	}
	if p.Graph {
		if len(batches) > 0 {
			return nil, nil, fmt.Errorf("line %d: the plan has both an after column and a \"# batch:\" line; "+
				"keep the column and remove every \"# batch:\" line, or remove the column", batches[0].line)
		}
		if err := checkGraph(p, rowLine, prLine); err != nil {
			return nil, nil, err
		}
		// Inside, a graph run is one batch of every package (v2.33 SPEC G1).
		if all := packageIDs(p); len(all) > 0 {
			p.Batches = [][]core.PackageID{all}
		}
	}
	inBatch := map[core.PackageID]int{}
	for _, b := range batches {
		for _, id := range b.ids {
			if first, ok := inBatch[id]; ok {
				if first == b.line {
					return nil, nil, fmt.Errorf("line %d: package %s is named twice in this batch; name it once", b.line, id)
				}
				return nil, nil, fmt.Errorf("line %d: package %s is already in the batch on line %d; a package belongs to one batch", b.line, id, first)
			}
			if _, ok := rowLine[id]; !ok {
				return nil, nil, fmt.Errorf("line %d: batch names package %s, which has no row; add its row or remove it from the batch", b.line, id)
			}
			inBatch[id] = b.line
		}
		p.Batches = append(p.Batches, b.ids)
	}
	// A plan with the services column but no "# services:" header uses the setting with "none" as its
	// default (v1.4 SPEC §6).
	if servicesColumn && p.Services == nil {
		p.Services = []string{core.ServicesNone}
	}
	ln.row = rowLine
	return p, ln, nil
}

// setHeader applies one "# key: value" line; unknown keys are ignored.
func setHeader(p *core.Plan, key, val string) error {
	switch key {
	case "prefix":
		if val == "" {
			return errors.New("empty prefix; write it like \"# prefix: abc1\"")
		}
		p.Prefix = val
	case "title":
		p.Title = val
	case "base":
		if val != "" {
			p.Base = val
		}
	case "model":
		p.Defaults.Model = unset(val)
	case "effort":
		p.Defaults.Effort = unset(val)
	case "integrate-model":
		p.Integrate.Model = unset(val)
	case "integrate-effort":
		p.Integrate.Effort = unset(val)
	case "timeout", "idle-timeout":
		var d time.Duration
		if v := unset(val); v != "" {
			x, err := config.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			d = x
		}
		if key == "timeout" {
			p.Timeout = d
		} else {
			p.IdleTimeout = d
		}
	case "mem":
		p.MemEstimate = 0
		if v := unset(val); v != "" {
			x, err := config.ParseSize(v)
			if err != nil {
				return fmt.Errorf("mem: %w", err)
			}
			p.MemEstimate = x
		}
	case "check-mem":
		p.CheckMem = ""
		if v := unset(val); v != "" {
			if _, err := config.ParseCheckMemory(v); err != nil {
				return fmt.Errorf("check-mem: %w", err)
			}
			p.CheckMem = v
		}
	case "budget":
		p.Budget = 0
		if v := strings.TrimSpace(strings.TrimPrefix(unset(val), "$")); v != "" {
			x, err := strconv.ParseFloat(v, 64)
			if err != nil || x < 0 || math.IsNaN(x) || math.IsInf(x, 0) {
				return fmt.Errorf("budget: %q is not an amount; write it like 25 or $25", val)
			}
			p.Budget = x
		}
	case "pr":
		m := core.PRMode(strings.ToLower(unset(val)))
		if !m.Valid() {
			return fmt.Errorf("pr: %q is not a mode; use none, plan or batch", val)
		}
		p.PR = m
	case "merge-check":
		p.MergeCheck = unset(val)
	case "mcp":
		v := strings.ToLower(unset(val))
		if v != "" && v != "none" && v != "inherit" {
			return fmt.Errorf("mcp: %q is not a setting; use none or inherit", val)
		}
		p.MCP = v
	case "services":
		v, err := parseServices(val, true)
		if err != nil {
			return fmt.Errorf("services: %w", err)
		}
		p.Services = v
	case "integrate-services":
		v, err := parseServices(val, false)
		if err != nil {
			return fmt.Errorf("integrate-services: %w", err)
		}
		p.IntegrateServices = v
	case "type":
		p.DefaultType = typeWord(val)
	case "turns":
		n, err := turnsValue(val)
		if err != nil {
			return fmt.Errorf("turns: %w", err)
		}
		p.DefaultTurns = n
	case "issue":
		if _, err := issueNumber(val); err != nil {
			return err
		}
	case "jira":
		if _, _, err := jiraValue(val); err != nil {
			return err
		}
	case "purge":
		v := strings.ToLower(unset(val))
		if v != "" && v != "plan" && v != "keep" {
			return fmt.Errorf("purge: %q is not a setting; use plan or keep", val)
		}
		p.Purge = v
	}
	return nil
}

// parseRow reads one row with the given column names.
func parseRow(line string, cols []string) (core.Package, error) {
	var pk core.Package
	fields := strings.Split(line, "\t")
	for i, f := range fields {
		if i >= len(cols) {
			break
		}
		v := unset(f)
		switch cols[i] {
		case "package":
			pk.ID = core.PackageID(v)
		case "tickets":
			for _, t := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
				pk.Tickets = append(pk.Tickets, t)
			}
		case "title":
			pk.Title = v
		case "hold":
			pk.Hold = strings.EqualFold(v, "hold")
		case "model":
			pk.Model = v
		case "effort":
			pk.Effort = v
		case "services":
			s, err := parseServices(v, false)
			if err != nil {
				return pk, fmt.Errorf("services column: %w", err)
			}
			pk.Services = s
		case "type":
			pk.Type = typeWord(v)
		case "turns":
			n, err := turnsValue(v)
			if err != nil {
				return pk, fmt.Errorf("turns column: %w", err)
			}
			pk.Turns = n
		case "after":
			pk.After = afterIDs(v)
		}
	}
	if pk.ID == "" {
		return pk, errors.New("row without a package id; put the id in the package column")
	}
	if strings.ContainsAny(string(pk.ID), " /\\") {
		return pk, fmt.Errorf("package id %q has a space or slash; use ids such as 1.3", pk.ID)
	}
	return pk, nil
}

// parseServices reads a services value: "none", "all" or a list of compose service names separated by commas
// or spaces. Empty or "-" gives nil (the plan's default), or {"none"} with emptyIsNone: a "# services:"
// header without a value still says the plan uses the setting. "none" and "all" are read in any case and win
// over names given with them ("all" over "none"). "own:db" is the service db as the package's own server (v2.35
// SPEC H3); it stays beside "all", which would share db.
func parseServices(val string, emptyIsNone bool) ([]string, error) {
	var names, own []string
	seen := map[string]bool{}
	none, all := false, false
	for _, f := range strings.FieldsFunc(unset(val), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == ';' }) {
		if n := len(core.OwnPrefix); len(f) >= n && strings.EqualFold(f[:n], core.OwnPrefix) {
			name := f[n:]
			if name == "" || name == "-" || strings.EqualFold(name, core.ServicesAll) || strings.EqualFold(name, core.ServicesNone) {
				return nil, fmt.Errorf("%q names no service; write it like own:db, without a space", f)
			}
			if f = core.OwnPrefix + name; !seen[f] {
				own = append(own, f)
			}
		}
		switch {
		case strings.EqualFold(f, core.ServicesAll):
			all = true
		case strings.EqualFold(f, core.ServicesNone):
			none = true
		case f == "-" || seen[f]:
		default:
			seen[f] = true
			names = append(names, f)
		}
	}
	switch {
	case all:
		return append([]string{core.ServicesAll}, own...), nil
	case none:
		return []string{core.ServicesNone}, nil
	case len(names) > 0:
		return names, nil
	case emptyIsNone:
		return []string{core.ServicesNone}, nil
	}
	return nil, nil
}

// typeWord reads a type value (v1.7 SPEC §4): a free word, kept in lower case; empty or "-" is none.
func typeWord(val string) string {
	return strings.ToLower(unset(val))
}

// turnsValue reads a turn budget (v2.20 SPEC B1): a whole number of turns; empty, "-" or 0 is unset.
func turnsValue(val string) (int, error) {
	v := unset(val)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%q is not a number of turns; write a whole number such as 40, or - for none", val)
	}
	return n, nil
}

// TypeOf is the type of package id: its own from the type column, else the plan's "# type:", else "" (none).
// A package the plan does not have (an integration session) has none.
func TypeOf(p *core.Plan, id core.PackageID) string {
	if p == nil {
		return ""
	}
	pk, ok := p.Package(id)
	switch {
	case !ok:
		return ""
	case pk.Type != "":
		return pk.Type
	}
	return p.DefaultType
}

// unset trims a field and reads "-" as empty.
func unset(s string) string {
	s = strings.TrimSpace(s)
	if s == "-" {
		return ""
	}
	return s
}

// ---- Markdown sections ----

// heading is one ATX heading of a markdown file.
type heading struct {
	level int
	text  string
	start int // byte offset of the heading line
}

// headings returns the ATX headings of md outside fenced code blocks.
func headings(md []byte) []heading {
	var hs []heading
	fence := ""
	off := 0
	for off < len(md) {
		end := bytes.IndexByte(md[off:], '\n')
		next := len(md)
		if end >= 0 {
			next = off + end + 1
		}
		line := strings.TrimRight(string(md[off:next]), "\r\n")
		trim := strings.TrimLeft(line, " ")
		indent := len(line) - len(trim)
		if indent <= 3 {
			if fence != "" {
				if strings.HasPrefix(trim, fence) && strings.TrimSpace(strings.TrimLeft(trim, fence[:1])) == "" {
					fence = ""
				}
			} else if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
				c := trim[:1]
				k := len(trim) - len(strings.TrimLeft(trim, c))
				fence = strings.Repeat(c, k)
			} else if lvl, text, ok := parseHeading(trim); ok {
				hs = append(hs, heading{lvl, text, off})
			}
		}
		off = next
	}
	return hs
}

// parseHeading reads "### text" into its level and text.
func parseHeading(s string) (int, string, bool) {
	lvl := 0
	for lvl < len(s) && s[lvl] == '#' {
		lvl++
	}
	if lvl == 0 || lvl > 6 {
		return 0, "", false
	}
	rest := s[lvl:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	text := strings.TrimSpace(rest)
	// A closing run of '#' preceded by a space is not part of the text.
	if t := strings.TrimRight(text, "#"); t != text && (t == "" || strings.HasSuffix(t, " ")) {
		text = strings.TrimSpace(t)
	}
	return lvl, text, true
}

// body returns the section of heading i: its line up to the next heading of the same or a higher level.
func body(md []byte, hs []heading, i int) string {
	end := len(md)
	for _, h := range hs[i+1:] {
		if h.level <= hs[i].level {
			end = h.start
			break
		}
	}
	return strings.TrimRight(string(md[hs[i].start:end]), " \t\r\n") + "\n"
}

// Section returns the section of IMPLEMENTATION_PLAN.md for package id.
func Section(md []byte, id core.PackageID) (string, error) {
	want := string(id)
	if strings.TrimSpace(want) == "" {
		return "", errors.New("empty package id; name a package such as 1.3")
	}
	hs := headings(md)
	for i, h := range hs {
		if h.text == want || strings.HasPrefix(h.text, want+" ") || strings.HasPrefix(h.text, want+"\t") {
			return body(md, hs, i), nil
		}
	}
	return "", fmt.Errorf("no section for package %s in the plan; add a heading such as \"### %s <title>\" to IMPLEMENTATION_PLAN.md", id, id)
}

// Named returns the section with the given heading. The heading may carry its '#' marks, which then fix the level.
// The section also stops at the first heading inside it whose text starts with one of ids, the plan's package
// ids, so a shared section followed directly by deeper package headings never carries a package's section.
func Named(md []byte, heading string, ids []core.PackageID) (string, bool) {
	want := strings.TrimSpace(heading)
	level := 0
	if lvl, text, ok := parseHeading(want); ok {
		level, want = lvl, text
	}
	hs := headings(md)
	for i, h := range hs {
		if (level == 0 || h.level == level) && strings.EqualFold(h.text, want) {
			end := len(md)
			for _, n := range hs[i+1:] {
				if n.level <= h.level || startsWithID(n.text, ids) {
					end = n.start
					break
				}
			}
			return strings.TrimRight(string(md[h.start:end]), " \t\r\n") + "\n", true
		}
	}
	return "", false
}

// startsWithID reports whether a heading's text is a package id or starts with one followed by a space or tab.
func startsWithID(text string, ids []core.PackageID) bool {
	for _, id := range ids {
		s := string(id)
		if s == "" {
			continue
		}
		if text == s || strings.HasPrefix(text, s+" ") || strings.HasPrefix(text, s+"\t") {
			return true
		}
	}
	return false
}

var (
	sectionRef = regexp.MustCompile(`^\s*(?:,|;|and|&|or|/|to|-|–)?\s*§\s*(\d+(?:\.\d+)*)(\s*\([^()\n]*\))?`)
)

// InterfaceRefs returns the N of every "INTERFACES.md §N" in a section, in order, once each. A list such as
// "INTERFACES.md §2, §3 (environment) and §8" gives all three; "§4 to §8" gives 4, 5, 6, 7, 8.
func InterfaceRefs(section string) []string { return SectionRefs(section, "INTERFACES.md") }

// SectionRefs returns the N of every "<file> §N" in a section, in order, once each, read as InterfaceRefs
// reads "INTERFACES.md §N": SectionRefs(s, "SPEC.md") gives the SPEC sections s names.
func SectionRefs(section, file string) []string {
	fileRef := regexp.MustCompile(regexp.QuoteMeta(file) + "`?")
	var out []string
	seen := map[string]bool{}
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, loc := range fileRef.FindAllStringIndex(section, -1) {
		rest := section[loc[1]:]
		prev := ""
		for {
			m := sectionRef.FindStringSubmatchIndex(rest)
			if m == nil {
				break
			}
			n := rest[m[2]:m[3]]
			sep := strings.TrimSpace(rest[:m[2]])
			sep = strings.TrimSpace(strings.TrimSuffix(sep, "§"))
			if prev != "" && (sep == "to" || sep == "-" || sep == "–") {
				a, errA := strconv.Atoi(prev)
				b, errB := strconv.Atoi(n)
				if errA == nil && errB == nil && a < b && b-a <= 50 {
					for k := a + 1; k < b; k++ {
						add(strconv.Itoa(k))
					}
				}
			}
			if prev == "" && sep != "" {
				break // the first § must follow the file name directly
			}
			add(n)
			prev = n
			rest = rest[m[1]:]
		}
	}
	return out
}

// NumberedSection returns the section whose heading contains "§N".
func NumberedSection(md []byte, n string) (string, bool) {
	n = strings.TrimPrefix(strings.TrimSpace(n), "§")
	if n == "" {
		return "", false
	}
	re := regexp.MustCompile(`§\s*` + regexp.QuoteMeta(n) + `(?:[^0-9.]|\.[^0-9]|\.?$)`)
	hs := headings(md)
	for i, h := range hs {
		if re.MatchString(h.text) {
			return body(md, hs, i), true
		}
	}
	return "", false
}

// IntegrationServices returns what a batch's integration session may start: "# integrate-services:", else
// the plan's default, else {"none"}. set is false for a plan that does not use the setting.
func IntegrationServices(p *core.Plan) (services []string, set bool) {
	if _, set = p.ServicesFor(""); !set {
		return nil, false
	}
	switch {
	case p.IntegrateServices != nil:
		return p.IntegrateServices, true
	case p.Services != nil:
		return p.Services, true
	}
	return []string{core.ServicesNone}, true
}

// CheckServices checks every service name the plan gives (the rows of ids, or every row when ids is empty,
// and both headers) against known, the services of the repository's compose file. The first name the file
// does not have is an error that names RUN.tsv's line. known nil means no compose file could be read: every
// name is taken as given.
func CheckServices(repoRoot string, p *core.Plan, known []string, ids []core.PackageID) error {
	if known == nil {
		return nil
	}
	have := map[string]bool{}
	for _, k := range known {
		have[k] = true
	}
	path := filepath.Join(repoRoot, filepath.FromSlash(p.Dir), RunFile)
	ln := &lines{row: map[core.PackageID]int{}}
	if data, err := os.ReadFile(path); err == nil {
		if _, l, err := parse(data); err == nil {
			ln = l
		}
	}
	list := strings.Join(known, ", ")
	if list == "" {
		list = "none"
	}
	bad := func(line int, what string, names []string) error {
		for _, s := range names {
			s, _ = core.OwnService(s)
			if s == core.ServicesAll || s == core.ServicesNone || have[s] {
				continue
			}
			where := path
			if line > 0 {
				where = fmt.Sprintf("%s line %d", path, line)
			}
			return fmt.Errorf("%s: %s names the service %q, which the compose file does not have (it has %s); "+
				"fix the name or use none or all", where, what, s, list)
		}
		return nil
	}
	if err := bad(ln.services, "# services:", p.Services); err != nil {
		return err
	}
	if err := bad(ln.integrateSvcs, "# integrate-services:", p.IntegrateServices); err != nil {
		return err
	}
	want := map[core.PackageID]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for _, pk := range p.Packages {
		if len(ids) > 0 && !want[pk.ID] {
			continue
		}
		if err := bad(ln.row[pk.ID], "package "+string(pk.ID), pk.Services); err != nil {
			return err
		}
	}
	return nil
}

// SectionNumber returns section N of a markdown file such as SPEC.md: the heading that contains "§N", else
// the one whose text starts with the number, as "## 3. Loading" or "## 3 Loading".
func SectionNumber(md []byte, n string) (string, bool) {
	if s, ok := NumberedSection(md, n); ok {
		return s, true
	}
	n = strings.TrimPrefix(strings.TrimSpace(n), "§")
	if n == "" {
		return "", false
	}
	hs := headings(md)
	for i, h := range hs {
		rest, ok := strings.CutPrefix(h.text, n)
		if !ok {
			continue
		}
		rest = strings.TrimPrefix(rest, ".")
		if rest == "" || rest[0] == ' ' || rest[0] == '\t' {
			return body(md, hs, i), true
		}
	}
	return "", false
}
