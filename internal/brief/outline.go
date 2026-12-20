package brief

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
)

// Outline lists the top-level parts of a file with their line ranges; ok is false when it found none.
// A Go file is parsed (types, functions with their receivers, const and var blocks); other files go by
// simple rules: Markdown headings, HTML ids, and top-level `function`, `class` and `def` lines. Each line
// reads "12-40 func (*runner) start".
func Outline(path string, src []byte) (lines []string, ok bool) {
	var parts []outlinePart
	switch strings.ToLower(filepath.Ext(path)) {
	case ".go":
		var good bool
		if parts, good = goOutline(path, src); !good {
			parts = defOutline(src)
		}
	case ".md", ".markdown":
		parts = mdOutline(src)
	default:
		parts = defOutline(src)
	}
	for _, p := range parts {
		lines = append(lines, fmt.Sprintf("%d-%d %s", p.from, p.to, p.name))
	}
	return lines, len(lines) > 0
}

type outlinePart struct {
	from, to int
	name     string
}

// goOutline lists a Go file's top-level declarations; false when the file does not parse.
func goOutline(path string, src []byte) ([]outlinePart, bool) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, false
	}
	var out []outlinePart
	for _, d := range f.Decls {
		from := fset.Position(d.Pos()).Line
		to := fset.Position(d.End()).Line
		var name string
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Doc != nil {
				from = fset.Position(d.Doc.Pos()).Line
			}
			name = "func " + d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				name = "func (" + exprString(d.Recv.List[0].Type) + ") " + d.Name.Name
			}
		case *ast.GenDecl:
			if d.Doc != nil {
				from = fset.Position(d.Doc.Pos()).Line
			}
			if d.Tok == token.IMPORT {
				name = "import"
				break
			}
			name = d.Tok.String() + " " + specNames(d.Specs)
			if d.Lparen.IsValid() {
				name = d.Tok.String() + " (" + specNames(d.Specs) + ")"
			}
		}
		out = append(out, outlinePart{from, to, name})
	}
	return out, true
}

// specNames joins the names a declaration's specs declare, at most six of them.
func specNames(specs []ast.Spec) string {
	var names []string
	for _, s := range specs {
		switch s := s.(type) {
		case *ast.TypeSpec:
			names = append(names, s.Name.Name)
		case *ast.ValueSpec:
			for _, n := range s.Names {
				names = append(names, n.Name)
			}
		}
	}
	if len(names) > 6 {
		return strings.Join(names[:6], ", ") + fmt.Sprintf(" and %d more", len(names)-6)
	}
	return strings.Join(names, ", ")
}

// exprString writes a receiver type: T, *T, T[K], *T[K, V].
func exprString(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return "*" + exprString(e.X)
	case *ast.IndexExpr:
		return exprString(e.X) + "[" + exprString(e.Index) + "]"
	case *ast.IndexListExpr:
		s := make([]string, len(e.Indices))
		for i, x := range e.Indices {
			s[i] = exprString(x)
		}
		return exprString(e.X) + "[" + strings.Join(s, ", ") + "]"
	case *ast.SelectorExpr:
		return exprString(e.X) + "." + e.Sel.Name
	case *ast.ParenExpr:
		return exprString(e.X)
	}
	return "?"
}

// splitLines splits a file into lines without the line breaks; a final break adds no empty line.
func splitLines(src []byte) []string {
	s := strings.ReplaceAll(string(src), "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// mdOutline lists Markdown headings outside code fences; a heading's part runs to the line before the next
// heading of the same or a higher level.
func mdOutline(src []byte) []outlinePart {
	lines := splitLines(src)
	type head struct{ line, level int }
	var heads []head
	var names []string
	fence := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if isFence(t) {
			fence = !fence
			continue
		}
		if fence || !strings.HasPrefix(l, "#") {
			continue
		}
		text := strings.TrimLeft(t, "#")
		if text == "" || text[0] != ' ' {
			continue
		}
		heads = append(heads, head{i + 1, len(t) - len(text)})
		names = append(names, t)
	}
	out := make([]outlinePart, len(heads))
	for i, h := range heads {
		to := len(lines)
		for _, n := range heads[i+1:] {
			if n.level <= h.level {
				to = n.line - 1
				break
			}
		}
		out[i] = outlinePart{h.line, trimBlank(lines, h.line, to), names[i]}
	}
	return out
}

var (
	htmlID  = regexp.MustCompile(`\bid\s*=\s*["']([^"']+)["']`)
	defLine = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:async\s+)?(?:function\*?\s+[\w$]+|class\s+[\w$]+|def\s+\w+)`)
)

// defOutline lists the lines of a file that carry an HTML id or start a top-level function or class; each
// part runs to the line before the next one.
func defOutline(src []byte) []outlinePart {
	lines := splitLines(src)
	var out []outlinePart
	for i, l := range lines {
		name := ""
		if m := defLine.FindString(l); m != "" {
			name = strings.Join(strings.Fields(m), " ")
		} else if m := htmlID.FindStringSubmatch(l); m != nil {
			name = "#" + m[1]
		}
		if name == "" {
			continue
		}
		if n := len(out); n > 0 {
			out[n-1].to = trimBlank(lines, out[n-1].from, i)
		}
		out = append(out, outlinePart{i + 1, len(lines), name})
	}
	if n := len(out); n > 0 {
		out[n-1].to = trimBlank(lines, out[n-1].from, len(lines))
	}
	return out
}

// trimBlank moves the end of a part (1-based, inclusive) back over blank lines, never before its start.
func trimBlank(lines []string, from, to int) int {
	for to > from && strings.TrimSpace(lines[to-1]) == "" {
		to--
	}
	return to
}
