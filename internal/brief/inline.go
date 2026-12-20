package brief

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// ReadRef is one file reference of a package section's Reads line (v1.7 INTERFACES §2).
type ReadRef struct {
	Path     string // relative to the repository
	From, To int    // a line range; 0, 0: the whole file
	Note     string // the text in parentheses after the path
}

// pathToken is a relative path with a file extension, and an optional line range: "a/b.go", "c.md:40-120".
var pathToken = regexp.MustCompile(`(?:\./)?[A-Za-z0-9_][A-Za-z0-9_./-]*\.[a-z][a-z0-9]{0,7}(?::(\d+)(?:-(\d+))?)?`)

// notPaths are words that look like a path with an extension.
var notPaths = map[string]bool{"e.g": true, "i.e": true, "etc": true}

// ParseReads takes a package section's Reads line and returns the file references in it, in order. A path
// has a file extension; text in parentheses right after it is its note; `X.md §N` references are left to the
// interface sections and not returned; text in other parentheses is not searched. Backticks, commas and
// semicolons around paths do not matter, nor does a leading "- **Reads:**".
func ParseReads(line string) []ReadRef {
	s := line
	if i := strings.Index(s, "Reads:"); i >= 0 {
		s = s[i+len("Reads:"):]
	}
	var out []ReadRef
	for i := 0; i < len(s); {
		if s[i] == '(' {
			i = closeParen(s, i)
			continue
		}
		loc := pathToken.FindStringSubmatchIndex(s[i:])
		if loc == nil {
			break
		}
		// Skip any parentheses before the match first: their content is not a read.
		if p := strings.IndexByte(s[i:i+loc[0]], '('); p >= 0 {
			i = closeParen(s, i+p)
			continue
		}
		start, end := i+loc[0], i+loc[1]
		tok := s[start:end]
		i = end
		if start > 0 && (s[start-1] == ':' || s[start-1] == '/' || s[start-1] == '.' || isWord(s[start-1])) {
			continue // a URL, an absolute path or the middle of a word
		}
		if end < len(s) && (isWord(s[end]) || s[end] == '/') {
			continue // the match stopped inside a longer word or a folder
		}
		ref := ReadRef{Path: tok}
		if loc[2] >= 0 {
			ref.Path = tok[:strings.IndexByte(tok, ':')]
			ref.From, _ = strconv.Atoi(s[i-loc[1]+loc[2] : i-loc[1]+loc[3]])
			ref.To = ref.From
			if loc[4] >= 0 {
				ref.To, _ = strconv.Atoi(s[i-loc[1]+loc[4] : i-loc[1]+loc[5]])
			}
			if ref.From < 1 || ref.To < ref.From {
				ref.From, ref.To = 0, 0
			}
		}
		ref.Path = strings.TrimPrefix(ref.Path, "./")
		// What follows: a closing backtick, spaces, then maybe "§" (a section reference) or "(" (a note).
		j := i
		for j < len(s) && (s[j] == '`' || s[j] == ' ' || s[j] == '\t' || s[j] == '\n') {
			j++
		}
		if strings.HasPrefix(s[j:], "§") {
			continue
		}
		if j < len(s) && s[j] == '(' {
			k := closeParen(s, j)
			ref.Note = strings.Join(strings.Fields(strings.TrimSuffix(s[j+1:k], ")")), " ")
			i = k
		}
		if notPaths[strings.ToLower(ref.Path)] || strings.Contains(ref.Path, "..") || strings.HasSuffix(ref.Path, "/") {
			continue
		}
		out = append(out, ref)
	}
	return out
}

func isWord(c byte) bool {
	return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// closeParen returns the index after the parenthesis that closes the one at i, or the end of s.
func closeParen(s string, i int) int {
	depth := 0
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return j + 1
			}
		}
	}
	return len(s)
}

// ReadsLine returns a package section's Reads item with its continuation lines, joined by spaces; empty
// when the section has none.
func ReadsLine(section string) string {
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

// maxInlineSource is the size over which a file is neither inlined nor outlined (SPEC §8).
const maxInlineSource = 1 << 20

// inlined is the outcome of a package's reads: the brief part and the lists of Output.
type inlined struct {
	text                       string
	inlined, outlined, missing []string
}

// readItem is one file, or one section of a plan file, that a Reads line names, as found.
type readItem struct {
	ref   ReadRef // Path gives the fence language; From and To a line range
	name  string  // as the brief lists it: "a.go", "a.go:10-20", "SPEC.md §3"
	at    string  // the path the outline tells the session to read
	data  []byte  // nil for a file over maxInlineSource
	size  int64
	found bool
	err   error
}

// inlineReads builds the part of the brief that holds what a Reads line names: the plan sections secs, then
// the files refs, each whole while it is at most perFile bytes and all of them stay within total, else an
// outline. A path is looked up by look.
func inlineReads(secs []readItem, refs []ReadRef, look lookup, perFile, total int64) inlined {
	items := secs
	seen := map[ReadRef]bool{}
	for _, r := range refs {
		key := ReadRef{Path: r.Path, From: r.From, To: r.To}
		if seen[key] {
			continue
		}
		seen[key] = true
		it := look.file(r.Path)
		it.ref, it.name = r, r.Path
		if r.From > 0 {
			it.name = fmt.Sprintf("%s:%d-%d", r.Path, r.From, r.To)
		}
		items = append(items, it)
	}

	var res inlined
	var body strings.Builder
	var skipped []string
	var used int64
	full := false // a file passed the total: this one and the rest are outlines
	for _, it := range items {
		r, name := it.ref, it.name
		if !it.found || it.err != nil {
			res.missing = append(res.missing, name)
			continue
		}
		if it.size > maxInlineSource {
			skipped = append(skipped, fmt.Sprintf("`%s` (%s, over 1 MB)", name, size(it.size)))
			continue
		}
		src := it.data
		if isBinary(src) {
			skipped = append(skipped, fmt.Sprintf("`%s` (a binary file, %s)", name, size(int64(len(src)))))
			continue
		}
		lines := splitLines(src)
		from, to := 1, len(lines)
		part := src
		if r.From > 0 {
			from, to = r.From, min(r.To, len(lines))
			part = nil
			if from <= to {
				part = []byte(strings.Join(lines[from-1:to], "\n") + "\n")
			}
		}
		n := int64(len(part))
		if !full && n <= perFile && used+n <= total && from <= to {
			used += n
			res.inlined = append(res.inlined, name)
			writeInlined(&body, r, name, from, to, part)
			continue
		}
		if !full && n <= perFile && from <= to {
			full = true
		}
		res.outlined = append(res.outlined, name)
		writeOutline(&body, r, it.at, len(lines), src)
	}
	if len(res.inlined)+len(res.outlined)+len(res.missing)+len(skipped) == 0 {
		return res
	}

	var b strings.Builder
	b.WriteString("# Files of the Reads line\n")
	if len(res.inlined) > 0 {
		fmt.Fprintf(&b, "\nThese are in this brief. Do not read them again: %s.\n", ticks(res.inlined))
	}
	if len(res.outlined) > 0 {
		fmt.Fprintf(&b, "\nThese are given as an outline with line numbers; read only the ranges you need: %s.\n",
			ticks(res.outlined))
	}
	if len(res.missing) > 0 {
		fmt.Fprintf(&b, "\nThese do not exist yet; a package before this one may create them: %s.\n",
			ticks(res.missing))
	}
	if len(skipped) > 0 {
		fmt.Fprintf(&b, "\nThese are not put in, being binary or over 1 MB: %s.\n", strings.Join(skipped, ", "))
	}
	b.WriteString(body.String())
	res.text = b.String()
	return res
}

// lookup finds the paths of a Reads line (v1.9 SPEC §3): in the folders dirs first (the worktree, then the
// repository), then in the plan source; for a stored plan, a path that starts with the plan's name or with
// "docs/" is also tried without that start.
type lookup struct {
	dirs  []string
	src   core.PlanSource
	shown string // the plan folder the brief names: the run's copy, else the source's folder
}

// file finds rel; the outline of a file found in the plan source names it under l.shown.
func (l lookup) file(rel string) readItem {
	for _, d := range l.dirs {
		if d == "" {
			continue
		}
		p := filepath.Join(d, filepath.FromSlash(rel))
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		it := readItem{at: rel, size: fi.Size(), found: true}
		if fi.Size() <= maxInlineSource {
			it.data, it.err = os.ReadFile(p)
		}
		return it
	}
	if name, data, ok := l.inSource(rel); ok {
		return readItem{at: filepath.Join(l.shown, filepath.FromSlash(name)), data: data, size: int64(len(data)), found: true}
	}
	return readItem{at: rel}
}

// inSource reads rel from the plan source, or one of the shorter names SPEC §3 allows; name is the one found.
func (l lookup) inSource(rel string) (name string, data []byte, ok bool) {
	if l.src == nil {
		return "", nil, false
	}
	for _, c := range planNames(l.src, rel) {
		if d, err := l.src.ReadFile(c); err == nil {
			return c, d, true
		}
	}
	return "", nil, false
}

// planNames are the names rel may have in the plan source: itself; without the plan's name in front; and,
// for a stored plan, without a leading "docs/" and the folder after it.
func planNames(src core.PlanSource, rel string) []string {
	out := []string{rel}
	add := func(s string) {
		if s == "" {
			return
		}
		for _, o := range out {
			if o == s {
				return
			}
		}
		out = append(out, s)
	}
	if name := strings.Trim(src.Name(), "/"); name != "" {
		if rest, ok := strings.CutPrefix(rel, name+"/"); ok {
			add(rest)
		}
	}
	if src.Kind() == core.PlanStore {
		if rest, ok := strings.CutPrefix(rel, "docs/"); ok {
			add(rest)
			if name := strings.Trim(src.Name(), "/"); name != "" {
				if r2, ok := strings.CutPrefix(rest, name+"/"); ok {
					add(r2)
				}
			}
			if i := strings.IndexByte(rest, '/'); i >= 0 {
				add(rest[i+1:])
			}
		}
	}
	return out
}

// sectionFile matches a markdown file followed by a section sign: "SPEC.md §3", "`docs/v1/SPEC.md` §1".
var sectionFile = regexp.MustCompile("([A-Za-z0-9_][A-Za-z0-9_./-]*\\.md)`?\\s*§")

// sections returns the numbered sections of plan files other than INTERFACES.md that a Reads line names
// ("SPEC.md §3"), each as the line range of the file found in the plan source.
func (l lookup) sections(line string) []readItem {
	var out []readItem
	seen := map[string]bool{}
	for _, m := range sectionFile.FindAllStringSubmatchIndex(line, -1) {
		if m[2] > 0 && (isWord(line[m[2]-1]) || line[m[2]-1] == '/' || line[m[2]-1] == '.') {
			continue
		}
		file := strings.TrimPrefix(line[m[2]:m[3]], "./")
		if seen[file] || path.Base(file) == "INTERFACES.md" || strings.Contains(file, "..") {
			continue
		}
		seen[file] = true
		name, data, found := l.inSource(file)
		for _, n := range plan.SectionRefs(line, file) {
			it := readItem{name: file + " §" + n, ref: ReadRef{Path: file}}
			if found {
				if from, to, ok := sectionLines(data, n); ok {
					it.ref.From, it.ref.To = from, to
					it.at, it.data, it.size, it.found = filepath.Join(l.shown, filepath.FromSlash(name)), data, int64(len(data)), true
				}
			}
			out = append(out, it)
		}
	}
	return out
}

// sectionLines returns the lines of section §n of a markdown file, first and last.
func sectionLines(data []byte, n string) (from, to int, ok bool) {
	sec, ok := plan.SectionNumber(data, n)
	if !ok {
		return 0, 0, false
	}
	sec = strings.TrimRight(sec, "\n")
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	i := strings.Index(text, sec)
	if i < 0 {
		return 0, 0, false
	}
	from = strings.Count(text[:i], "\n") + 1
	return from, from + strings.Count(sec, "\n"), true
}

func ticks(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "`" + n + "`"
	}
	return strings.Join(q, ", ")
}

// size writes a byte count for a person: "812 bytes", "14.2 KB", "1.3 MB".
func size(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d bytes", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// isBinary: a NUL byte in the first 8 KB, or text that is not UTF-8.
func isBinary(src []byte) bool {
	head := src
	if len(head) > 8<<10 {
		head = head[:8<<10]
	}
	return bytes.IndexByte(head, 0) >= 0 || !utf8.Valid(src)
}

func heading(r ReadRef, name string) string {
	h := "\n## `" + name + "`"
	if r.Note != "" {
		h += " (" + r.Note + ")"
	}
	return h + "\n\n"
}

// writeInlined puts a file or a range of it in a fenced block. Every tenth line of the file carries its
// number in a comment at the end, where the language has comments.
func writeInlined(b *strings.Builder, r ReadRef, name string, from, to int, src []byte) {
	b.WriteString(heading(r, name))
	if r.From > 0 {
		fmt.Fprintf(b, "Lines %d to %d of the file.\n\n", from, to)
	}
	lang, open, close := language(r.Path)
	text := string(src)
	if open != "" {
		lines := splitLines(src)
		for i, l := range lines {
			if n := from + i; n%10 == 0 && !strings.HasSuffix(l, "\\") {
				lines[i] = l + "  " + open + " " + strconv.Itoa(n) + close
			}
		}
		text = strings.Join(lines, "\n") + "\n"
	}
	f := fenceFor(text)
	b.WriteString(f + lang + "\n" + text)
	if !strings.HasSuffix(text, "\n") {
		b.WriteString("\n")
	}
	b.WriteString(f + "\n")
}

// writeOutline gives a file's parts with their line ranges, or its line count, and how to read a range.
func writeOutline(b *strings.Builder, r ReadRef, at string, n int, src []byte) {
	b.WriteString(heading(r, r.Path))
	parts, ok := Outline(r.Path, src)
	if !ok {
		fmt.Fprintf(b, "%d lines (%s); no parts found to outline.\n", n, size(int64(len(src))))
	} else {
		fmt.Fprintf(b, "Outline, %d lines (%s):\n\n```\n%s\n```\n", n, size(int64(len(src))), strings.Join(parts, "\n"))
	}
	fmt.Fprintf(b, "\nTo read lines 40 to 80: `sed -n '40,80p' %s`, or the Read tool with offset 40 and limit 41.\n", at)
}

// fenceFor returns a backtick fence longer than any run of backticks in text.
func fenceFor(text string) string {
	longest, run := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

// language returns the fence language of a file and its line comment: an opening and a closing mark.
func language(p string) (lang, open, close string) {
	base := path.Base(filepath.ToSlash(p))
	if base == "Makefile" || base == "Dockerfile" {
		return strings.ToLower(base), "#", ""
	}
	switch ext := strings.ToLower(path.Ext(base)); ext {
	case ".go":
		return "go", "//", ""
	case ".js", ".mjs", ".ts", ".tsx", ".jsx":
		return strings.TrimPrefix(ext, "."), "//", ""
	case ".c", ".h", ".cc", ".cpp", ".java", ".rs", ".swift", ".kt":
		return strings.TrimPrefix(ext, "."), "//", ""
	case ".css":
		return "css", "/*", " */"
	case ".html", ".htm", ".tmpl", ".xml", ".svg":
		return strings.TrimPrefix(ext, "."), "<!--", " -->"
	case ".py", ".sh", ".bash", ".rb", ".yaml", ".yml", ".toml", ".mk", ".tf", ".r":
		return strings.TrimPrefix(ext, "."), "#", ""
	case ".sql":
		return "sql", "--", ""
	case ".md", ".markdown":
		return "markdown", "", ""
	case ".json":
		return "json", "", ""
	}
	return "", "", ""
}
