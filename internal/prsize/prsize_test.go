package prsize_test

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	. "github.com/Shmeeshmee/wavego/internal/prsize"
)

func TestMatchDefaultGlobs(t *testing.T) {
	g := config.DefaultAutoViewed
	for _, p := range []string{"a/b_test.go", "docs/x/y.md", "web/tests/z.js", "go.sum", "README.md", "internal/x/testdata/in.txt",
		"test/fixture.json", "web/src/app.test.ts", "web/a.spec.js", "web/pnpm-lock.yaml", "img/logo.svg", "docs/guide.txt"} {
		if !Match(g, p) {
			t.Errorf("%s does not match the default globs", p)
		}
	}
	for _, p := range []string{"main.go", "internal/sched/run.go", "web/src/app.ts", "go.mod", "testing/x.go", "mydocs/a.go", ""} {
		if Match(g, p) {
			t.Errorf("%s matches the default globs", p)
		}
	}
}

func TestMatchGlobs(t *testing.T) {
	for _, c := range []struct {
		glob, path string
		want       bool
	}{
		{"a/**/z.go", "a/z.go", true},
		{"a/**/z.go", "a/b/c/d/z.go", true},
		{"a/**/z.go", "b/a/z.go", false},
		{"**/gen/*.go", "x/y/gen/f.go", true},
		{"**/gen/*.go", "gen/f.go", true},
		{"**/gen/*.go", "gen/sub/f.go", false},
		{"a/*.go", "a/b/c.go", false}, // * stays within a segment
		{"a/*.go", "a/c.go", true},
		{"*.go", "deep/down/c.go", true}, // no /: the file name in any folder
		{"cmd/*", "cmd/x/main.go", false},
		{"cmd/**", "cmd/x/main.go", true},
		{"./docs/**", "docs/a.md", true},
		{"[", "[", false}, // malformed: matches nothing
	} {
		if got := Match([]string{c.glob}, c.path); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.glob, c.path, got, c.want)
		}
	}
	if Match(nil, "a_test.go") {
		t.Error("no globs match")
	}
}

func TestBadGlob(t *testing.T) {
	for _, g := range []string{"*_test.go", "docs/**", "**/x/*.y"} {
		if why := BadGlob(g); why != "" {
			t.Errorf("%s: %s", g, why)
		}
	}
	for _, g := range []string{"/abs/*.go", "a/[b"} {
		if BadGlob(g) == "" {
			t.Errorf("%s is taken", g)
		}
	}
}

func TestRealLines(t *testing.T) {
	numstat := "10\t2\tinternal/a/a.go\n" +
		"30\t5\tinternal/a/a_test.go\n" +
		"7\t0\tdocs/x/y.md\n" +
		"-\t-\tweb/logo.png\n" +
		"-\t-\tbin/tool\n" + // binary, not a glob: still 0
		"4\t4\tgo.sum\n" +
		"3\t1\tinternal/{old => new}/b.go\n" +
		"2\t2\tnotes.txt => docs/notes.txt\n" +
		"\n"
	real, other := RealLines(numstat, config.DefaultAutoViewed)
	if real != 12+4 || other != 35+7+8+4 {
		t.Fatalf("real %d other %d, want 16 and 54", real, other)
	}
	if r, o := RealLines(numstat, nil); r != 16+35+7+8+4 || o != 0 {
		t.Fatalf("without globs: real %d other %d", r, o)
	}
	if r, o := RealLines("", config.DefaultAutoViewed); r != 0 || o != 0 {
		t.Fatalf("empty: %d %d", r, o)
	}
}

// A renamed file is judged by its new path.
func TestRealLinesRenames(t *testing.T) {
	for in, test := range map[string]bool{
		"a.go => b_test.go":      true,
		"a_test.go => b.go":      false,
		"x/{a => docs}/c.txt":    false,
		"{src => docs}/c.txt":    true,
		"x/{ => tests}/c.go":     true,
		"x/{tests => }/c.go":     false,
		"{old => new}/f_test.go": true,
	} {
		real, other := RealLines("1\t1\t"+in+"\n", config.DefaultAutoViewed)
		if (other == 2) != test || real+other != 2 {
			t.Errorf("%q: real %d other %d", in, real, other)
		}
	}
}
