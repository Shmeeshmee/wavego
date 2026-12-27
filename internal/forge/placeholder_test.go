package forge

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"strconv"
	"strings"
	"testing"
)

// rawPlaceholders returns where the files give a raw field (-f, --raw-field) a value with {owner} or {repo},
// which gh fills in only in -F values, and how many raw fields it looked at. It walks every argument list and
// slice literal, and follows the package's string constants.
func rawPlaceholders(fset *token.FileSet, files []*ast.File) (bad []string, seen int) {
	consts := map[string]ast.Expr{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || (g.Tok != token.CONST && g.Tok != token.VAR) {
				continue
			}
			for _, s := range g.Specs {
				v := s.(*ast.ValueSpec)
				for i, n := range v.Names {
					if i < len(v.Values) {
						consts[n.Name] = v.Values[i]
					}
				}
			}
		}
	}
	text := func(e ast.Expr) string {
		var b strings.Builder
		visited := map[string]bool{}
		var walk func(ast.Node)
		walk = func(n ast.Node) {
			ast.Inspect(n, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if s, err := strconv.Unquote(n.Value); err == nil && n.Kind == token.STRING {
						b.WriteString(s)
					}
				case *ast.Ident:
					if v, ok := consts[n.Name]; ok && !visited[n.Name] {
						visited[n.Name] = true
						walk(v)
					}
				}
				return true
			})
		}
		walk(e)
		return b.String()
	}
	list := func(args []ast.Expr) {
		for i, a := range args {
			lit, ok := a.(*ast.BasicLit)
			if !ok || (lit.Value != `"-f"` && lit.Value != `"--raw-field"`) || i+1 >= len(args) {
				continue
			}
			seen++
			if s := text(args[i+1]); strings.Contains(s, "{owner}") || strings.Contains(s, "{repo}") {
				bad = append(bad, fset.Position(a.Pos()).String())
			}
		}
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				list(n.Args)
			case *ast.CompositeLit:
				list(n.Elts)
			}
			return true
		})
	}
	return bad, seen
}

// TestNoPlaceholderInRawField: no gh call of this package has {owner} or {repo} in a -f value (v2.32 SPEC S2).
func TestNoPlaceholderInRawField(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(i fs.FileInfo) bool { return !strings.HasSuffix(i.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, p := range pkgs {
		for _, f := range p.Files {
			files = append(files, f)
		}
	}
	bad, seen := rawPlaceholders(fset, files)
	if seen < 5 {
		t.Fatalf("only %d raw fields found; the walk no longer sees the calls", seen)
	}
	for _, b := range bad {
		t.Errorf("%s: a placeholder in a -f value stays as it is; use -F", b)
	}
}

// TestRawPlaceholdersFinds: the walk finds a placeholder in a call, in a slice and behind a constant, not in -F.
func TestRawPlaceholdersFinds(t *testing.T) {
	const src = `package x
const owner = "owner={owner}"
func f() {
	run("api", "graphql", "-f", "name={repo}", "-F", "name={repo}")
	_ = []string{"api", "-f", owner}
	run("api", "repos/{owner}/{repo}/x", "-f", "body=b")
}`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if bad, seen := rawPlaceholders(fset, []*ast.File{f}); len(bad) != 2 || seen != 3 {
		t.Fatalf("bad %v of %d raw fields, want 2 of 3", bad, seen)
	}
}
