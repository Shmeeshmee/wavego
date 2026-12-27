package e2e

import (
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fastSet names the tests of this package that run under -short (make check); every other test starts with
// fullSet(t).
var fastSet = regexp.MustCompile(`^(TestSmoke\w*|TestNoPersonalStrings)$`)

// TestSmokeShortSet: every test of this package outside the smoke tests and TestNoPersonalStrings starts with
// fullSet(t), so that under -short only those run; and none of those calls fullSet.
func TestSmokeShortSet(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(moduleRoot(), "internal", "e2e")
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files in %s: %v", dir, err)
	}
	fset := gotoken.NewFileSet()
	fast := 0
	for _, f := range files {
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Name.Name == "TestMain" {
				continue
			}
			name := fn.Name.Name
			first := len(fn.Body.List) > 0 && callsFullSet(fn.Body.List[0])
			calls := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "fullSet" {
						calls = true
					}
				}
				return true
			})
			switch {
			case fastSet.MatchString(name) && calls:
				t.Errorf("%s: %s is in the fast set but calls fullSet", filepath.Base(f), name)
			case fastSet.MatchString(name):
				fast++
			case !first:
				t.Errorf("%s: %s does not start with fullSet(t); under -short this package runs only the smoke tests and TestNoPersonalStrings",
					filepath.Base(f), name)
			}
		}
	}
	if fast < 2 {
		t.Errorf("%d tests in the fast set, want the smoke tests and TestNoPersonalStrings", fast)
	}
}

func callsFullSet(s ast.Stmt) bool {
	e, ok := s.(*ast.ExprStmt)
	if !ok {
		return false
	}
	c, ok := e.X.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := c.Fun.(*ast.Ident)
	return ok && id.Name == "fullSet" && len(c.Args) == 1
}

// TestSmokeHarnessBuildsOnce: two harnesses share one build of each binary, and each binary was renamed into
// place after go build wrote it.
func TestSmokeHarnessBuildsOnce(t *testing.T) {
	t.Parallel()
	h1, h2 := New(t), New(t)
	if h1.Wavego != h2.Wavego || h1.Fakeclaude != h2.Fakeclaude || h1.Fakegh != h2.Fakegh {
		t.Errorf("two harnesses use different binaries: %s %s", h1.Wavego, h2.Wavego)
	}
	b := Builds()
	for _, pkg := range []string{"./cmd/wavego", "./cmd/fakeclaude", "./cmd/fakegh", "./internal/e2e/fakeissues/gh", "./internal/e2e/fakedocker/docker"} {
		if b[pkg] != 1 {
			t.Errorf("%s built %d times, want once per test binary", pkg, b[pkg])
		}
	}
	if len(b) != 5 {
		t.Errorf("builds %v, want the five binaries", b)
	}
	for _, p := range []string{h1.Wavego, h1.Fakeclaude, h1.Fakegh} {
		if !Installed(p) {
			t.Errorf("%s was not renamed into place", p)
		}
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(h1.Wavego), ".*.build"))
	if len(left) > 0 {
		t.Errorf("build output left under its temporary name: %v", left)
	}
}

// recordTB records the first fatal message instead of ending the test.
type recordTB struct {
	testing.TB
	fatal string
}

func (r *recordTB) Fatalf(format string, args ...any) {
	if r.fatal == "" {
		r.fatal = fmt.Sprintf(format, args...)
	}
}

func (r *recordTB) Fatal(args ...any) {
	if r.fatal == "" {
		r.fatal = fmt.Sprint(args...)
	}
}

// TestSmokeHarnessRunsOnlyRenamedPrograms: the harness refuses to run a program a test wrote in place, and runs
// one written with WriteExecutable, which leaves no temporary file behind.
func TestSmokeHarnessRunsOnlyRenamedPrograms(t *testing.T) {
	t.Parallel()
	h := New(t)
	ran := filepath.Join(h.Root, "ran")
	script := []byte("#!/bin/sh\ntouch " + ran + "\n")

	inPlace := filepath.Join(h.Root, "bin", "in-place")
	if err := os.MkdirAll(filepath.Dir(inPlace), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inPlace, script, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := &recordTB{TB: t}
	h.T = rec
	if _, code := h.exec(h.Root, inPlace, nil); code != -1 || !strings.Contains(rec.fatal, "not renamed into place") {
		t.Errorf("a program written in place: exit %d, fatal %q; want it refused", code, rec.fatal)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the program written in place ran: %v", err)
	}

	h.T = t
	renamed := filepath.Join(h.Root, "bin", "renamed")
	h.WriteExecutable(renamed, script)
	if _, code := h.exec(h.Root, renamed, nil); code != 0 {
		t.Errorf("a program written with WriteExecutable: exit %d, stderr %q", code, h.Stderr)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("the renamed program did not run: %v", err)
	}
	if info, err := os.Stat(renamed); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("renamed program: %v %v", info, err)
	}
	if left, _ := filepath.Glob(filepath.Join(h.Root, "bin", ".*.tmp-*")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
}
