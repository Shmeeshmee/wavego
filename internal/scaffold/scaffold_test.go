package scaffold

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// chdir moves into dir for the test, so Write can be given a relative folder as `wavego init` is.
func chdir(t *testing.T, dir string) {
	t.Helper()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
}

func TestWriteGivesAPlanThatLoads(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	root := t.TempDir()
	chdir(t, root)
	paths, err := Write("docs/demo", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 4 {
		t.Fatalf("paths: %v", paths)
	}
	for i, f := range Files {
		if paths[i] != filepath.Join("docs/demo", f) {
			t.Errorf("path %d: %s", i, paths[i])
		}
	}
	p, err := plan.Load(plan.RepoDir(root, "docs/demo"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Prefix != "demo" || p.Title != "demo" || p.Base != "main" {
		t.Errorf("header: prefix %q title %q base %q", p.Prefix, p.Title, p.Base)
	}
	if len(p.Batches) != 1 || len(p.Batches[0]) != 2 || len(p.Packages) != 2 {
		t.Fatalf("want one batch of two packages: %+v", p)
	}
	// No model or effort anywhere (F7).
	if p.Defaults != (core.Settings{}) || p.Integrate != (core.Settings{}) {
		t.Errorf("settings: %+v %+v", p.Defaults, p.Integrate)
	}
	impl, err := os.ReadFile(filepath.Join(root, "docs/demo/IMPLEMENTATION_PLAN.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, pk := range p.Packages {
		if pk.Settings != (core.Settings{}) {
			t.Errorf("%s settings: %+v", pk.ID, pk.Settings)
		}
		s, err := plan.Section(impl, pk.ID)
		if err != nil || !strings.Contains(s, "Done when") {
			t.Errorf("%s section: %q %v", pk.ID, s, err)
		}
		// The brief built from it carries the package's section once and its neighbour's not at all.
		out, err := brief.Package(brief.PackageInput{Plan: p, Pkg: pk, RepoRoot: root, Worktree: "/tmp/wt",
			Branch: "wt/demo/" + string(pk.ID), ReportPath: "/tmp/r.md", BriefPath: "/tmp/b.md"})
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(out.Brief, "### "+string(pk.ID)+" "); n != 1 {
			t.Errorf("%s: own heading %d times", pk.ID, n)
		}
		for _, other := range p.Packages {
			if other.ID != pk.ID && strings.Contains(out.Brief, "### "+string(other.ID)+" ") {
				t.Errorf("%s: brief holds %s", pk.ID, other.ID)
			}
		}
		for _, w := range []string{"Rules for every package", "Check sets", "Definition of done"} {
			if strings.Count(out.Brief, "## "+w) != 1 {
				t.Errorf("%s: %q not once", pk.ID, w)
			}
		}
	}
	// The integration prompt fills its placeholders.
	prompt, err := brief.Integration(brief.IntegrationInput{Plan: p, Batch: 1, Packages: p.Batches[0], RepoRoot: root,
		RunDir: "/tmp/run", ReportsDir: "/tmp/run/packages", ReportPath: "/tmp/run/batch-1.md"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prompt, "feat/demo") || !strings.Contains(prompt, "1.1 1.2") || strings.Contains(prompt, "{") {
		t.Errorf("integration prompt:\n%s", prompt)
	}
	for _, w := range []string{"plainly independent lines, or when the reports or notes of the packages involved say what the\n   result must be",
		"how each conflict was resolved and why", "`STOPPED FOR: <one sentence, a question when a person must choose>`"} {
		if !strings.Contains(prompt, w) {
			t.Errorf("the integration prompt misses %q", w)
		}
	}
	readme, _ := os.ReadFile(filepath.Join(root, "docs/demo/README.md"))
	if !strings.Contains(string(readme), "wavego run docs/demo --all") {
		t.Errorf("README:\n%s", readme)
	}
}

func TestWriteOptions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "My Plan_2")
	if _, err := Write(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	p, err := plan.Load(plan.Dir(dir))
	if err != nil {
		t.Fatal(err)
	}
	if p.Prefix != "myplan2" || p.Title != "My Plan_2" {
		t.Errorf("defaults from the folder: %q %q", p.Prefix, p.Title)
	}
	// An absolute folder is not written into the files.
	for _, f := range Files {
		data, _ := os.ReadFile(filepath.Join(dir, f))
		if strings.Contains(string(data), dir) {
			t.Errorf("%s names the absolute folder", f)
		}
	}
	dir2 := filepath.Join(t.TempDir(), "x")
	if _, err := Write(dir2, Options{Prefix: "ab1", Title: "A title"}); err != nil {
		t.Fatal(err)
	}
	p, err = plan.Load(plan.RepoDir(filepath.Dir(dir2), "x"))
	if err != nil || p.Prefix != "ab1" || p.Title != "A title" {
		t.Errorf("given: %+v %v", p, err)
	}
	for _, bad := range []string{"a b", "a/b", "-a", "a..b"} {
		if _, err := Write(filepath.Join(t.TempDir(), "y"), Options{Prefix: bad}); err == nil {
			t.Errorf("prefix %q accepted", bad)
		}
	}
	if _, err := Write(filepath.Join(t.TempDir(), "y"), Options{Title: "a\nb"}); err == nil {
		t.Error("title with a line break accepted")
	}
	if _, err := Write("", Options{}); err == nil {
		t.Error("empty folder accepted")
	}
}

func TestWriteRefusesAnExistingPlan(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "RUN.tsv"), []byte("# prefix: old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, Options{}); err == nil || !strings.Contains(err.Error(), "RUN.tsv") {
		t.Fatalf("existing plan: %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "RUN.tsv")); string(data) != "# prefix: old\n" {
		t.Error("RUN.tsv changed")
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err == nil {
		t.Error("README.md written next to an existing plan")
	}
	// Another of its files already there: refused too, nothing overwritten.
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, Options{}); err == nil {
		t.Fatal("existing README.md overwritten")
	}
	if _, err := os.Stat(filepath.Join(dir, "RUN.tsv")); err == nil {
		t.Error("RUN.tsv written next to an existing README.md")
	}
}

// The scaffold names nothing private: no home path but /home/user, no e-mail address, no ticket-like key, no
// model name.
func TestScaffoldNamesNothingPrivate(t *testing.T) {
	root := t.TempDir()
	chdir(t, root)
	if _, err := Write("docs/demo", Options{}); err != nil {
		t.Fatal(err)
	}
	bad := []*regexp.Regexp{
		regexp.MustCompile(`/home/[^u/\s]`),
		regexp.MustCompile(`/Users/`),
		regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`),
		regexp.MustCompile(`\b[A-Z][A-Z0-9]+-[0-9]+\b`),
		regexp.MustCompile(`(?i)\b(opus|sonnet|haiku|fable)\b`),
		regexp.MustCompile(`~/`),
	}
	for _, f := range Files {
		data, err := os.ReadFile(filepath.Join(root, "docs/demo", f))
		if err != nil {
			t.Fatal(err)
		}
		for _, re := range bad {
			if m := re.FindString(string(data)); m != "" {
				t.Errorf("%s holds %q", f, m)
			}
		}
	}
}
