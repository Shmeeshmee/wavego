package cli

import (
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// repoRoot is the repository root, seen from this package's folder.
func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// skipDir tells the folders whose Markdown files are not the repository's documentation: git's, build output,
// test data, and plan folders (a folder with a RUN.tsv), which are removed when their run finishes.
func skipDir(path string, d fs.DirEntry) bool {
	switch d.Name() {
	case ".git", "bin", ".check", "testdata", "node_modules":
		return true
	}
	if filepath.Base(filepath.Dir(path)) == ".claude" && d.Name() == "runs" {
		return true // ignored by git: reports of local runs
	}
	_, err := os.Stat(filepath.Join(path, "RUN.tsv"))
	return err == nil
}

// markdownFiles lists the documentation's Markdown files under root.
func markdownFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && skipDir(p, d) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".md") {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var (
	mdLink     = regexp.MustCompile(`\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	mdRefLink  = regexp.MustCompile(`(?m)^\s*\[[^\]]+\]:\s*(\S+)`)
	inlineCode = regexp.MustCompile("`[^`]*`")
	hasScheme  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
)

// relativeLinks returns the relative link targets of a Markdown text, outside code blocks and code spans,
// without their #fragment.
func relativeLinks(text string) []string {
	var out []string
	inFence := false
	var prose []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if !inFence {
			prose = append(prose, inlineCode.ReplaceAllString(line, ""))
		}
	}
	body := strings.Join(prose, "\n")
	var targets []string
	for _, m := range mdLink.FindAllStringSubmatch(body, -1) {
		targets = append(targets, m[1])
	}
	for _, m := range mdRefLink.FindAllStringSubmatch(body, -1) {
		targets = append(targets, m[1])
	}
	for _, target := range targets {
		target = strings.Trim(target, "<>")
		if hasScheme.MatchString(target) || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "/") {
			continue
		}
		target, _, _ = strings.Cut(target, "#")
		if target != "" {
			out = append(out, target)
		}
	}
	return out
}

func TestRelativeLinks(t *testing.T) {
	text := "See [a](docs/A.md#x), [b](<B.md>), [web](https://example.com), [top](#top), [c](C.md \"title\").\n" +
		"`[not](code.md)`\n```\n[not](fenced.md)\n```\n[ref]: refs/R.md\n"
	got := strings.Join(relativeLinks(text), " ")
	if got != "docs/A.md B.md C.md refs/R.md" {
		t.Errorf("relativeLinks = %q", got)
	}
}

// TestMarkdownLinks: every relative link in the repository's Markdown files points at a file that exists.
func TestMarkdownLinks(t *testing.T) {
	root := repoRoot(t)
	files := markdownFiles(t, root)
	for _, want := range []string{"README.md", "LICENSE", "CONTRIBUTING.md", "SECURITY.md", "CLAUDE.md",
		"docs/DESIGN.md", "docs/PLAN_FORMAT.md", "docs/MCP.md", "docs/COMMANDS.md", "docs/PAGE.md", "docs/SETTINGS.md",
		"docs/LANDING.md", "docs/SETUP.md", "docs/PUBLISHING.md", "skills/wavego/SKILL.md",
		".github/workflows/check.yml"} {
		if _, err := os.Stat(filepath.Join(root, want)); err != nil {
			t.Errorf("%s is missing", want)
		}
	}
	links := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, f)
		for _, target := range relativeLinks(string(b)) {
			links++
			if _, err := os.Stat(filepath.Join(filepath.Dir(f), filepath.FromSlash(target))); err != nil {
				t.Errorf("%s links to %s, which does not exist", rel, target)
			}
		}
	}
	if links == 0 {
		t.Error("no relative link found in any Markdown file; the walk found none")
	}
}

// TestPublicDocsOwnNothingPrivate: the public documents of the repository name no plan folder of its own
// history and no home folder other than /home/user.
func TestPublicDocsOwnNothingPrivate(t *testing.T) {
	root := repoRoot(t)
	home := regexp.MustCompile(`/home/([A-Za-z0-9._-]+)/`)
	for _, f := range markdownFiles(t, root) {
		rel, _ := filepath.Rel(root, f)
		if strings.HasPrefix(filepath.ToSlash(rel), "docs/v1/") {
			continue // the captured CLI notes, moved by their own package
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range home.FindAllStringSubmatch(string(b), -1) {
			if m[1] != "user" {
				t.Errorf("%s names %s", rel, m[0])
			}
		}
		for _, bad := range []string{"docs/v1/", "docs/v1.1/", "~/.local/bin/wave ", ".claude/agents"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s names %s", rel, bad)
			}
		}
	}
}

// TestSkillCovers: the skill explains when to use it, every RUN.tsv header key and column, packages that can run
// at the same time, each MCP tool, that tools return at once, after, the report, and what never to do.
func TestSkillCovers(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "skills", "wavego", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	_, keys, _ := strings.Cut(s, "Header keys:")
	keys, cols, _ := strings.Cut(keys, "Columns, found by name")
	if !strings.HasPrefix(s, "---\nname: wavego\ndescription: ") {
		t.Error("the skill does not start with its name and description")
	}
	for _, key := range []string{"prefix", "title", "base", "model", "effort", "integrate-model",
		"integrate-effort", "timeout", "idle-timeout", "mem", "pr", "mcp", "purge", "type", "batch"} {
		if !strings.Contains(s, "# "+key+": ") || !strings.Contains(keys, "`"+key+"`") {
			t.Errorf("header key %s is not in the example and the list", key)
		}
	}
	if !strings.Contains(s, "# package\ttickets\ttitle\thold\tmodel\teffort\n") &&
		!strings.Contains(s, "# package\ttickets\ttitle\thold\tmodel\teffort\ttype\n") {
		t.Error("the example has no column header line")
	}
	if !strings.Contains(s, "\teffort\ttype\n") {
		t.Error("no example has the type column")
	}
	for _, col := range []string{"package", "tickets", "title", "hold", "model", "effort", "type"} {
		if !strings.Contains(cols, "`"+col+"`") {
			t.Errorf("column %s is not explained", col)
		}
	}
	for _, tool := range []string{"wave_projects", "wave_start", "wave_status", "wave_report", "wave_stop",
		"wave_resume", "wave_queue"} {
		if !strings.Contains(s, "| `"+tool+"` |") {
			t.Errorf("tool %s has no row saying when to call it", tool)
		}
	}
	for _, want := range []string{"## When to use it", "## The plan folder", "## Packages that can run at the same time",
		"Every tool returns at once", "No tool waits for a run", "`after`", "--after", "## What a report holds",
		"STATUS: done | stopped", "QUESTIONS FOR A PERSON", "## Never", "Never merge a pull request",
		"Never start a run in a repository that `wave_projects` does not list", "INTEGRATE.md", "IMPLEMENTATION_PLAN.md"} {
		if !strings.Contains(s, want) {
			t.Errorf("the skill does not say %q", want)
		}
	}
}

// copyTree copies the files of src into dst, leaving out git's folder and build output.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			switch d.Name() {
			case ".git", "bin", ".check":
				if p != src {
					return filepath.SkipDir
				}
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		// In a worktree .git is a file that names the real git folder: with it, git in the copy would write there.
		if !d.Type().IsRegular() || d.Name() == ".git" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(filepath.Join(dst, rel), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestMakeModule: `make module MODULE=example.com/x/wavego` in a temporary copy rewrites go.mod and every import,
// and gofmt, go vet (which compiles the tests too) and go build pass there. The copy does not run the test
// suite again: what a rename can break is the formatting and the compilation. Slow: skipped with -short.
func TestMakeModule(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("renames the module in a copy and runs make check there; skipped with -short")
	}
	if os.Getenv("WAVEGO_MODULE_COPY") != "" {
		t.Skip("inside the copy of TestMakeModule")
	}
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not on PATH")
	}
	dir := filepath.Join(t.TempDir(), "wavego")
	copyTree(t, repoRoot(t), dir)
	// wavego's own tests need a git work tree with the files tracked; the copy leaves .git out.
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("make", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "WAVEGO_MODULE_COPY=1", "GOPROXY=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	if out, err := exec.Command("make", "-C", dir, "module").CombinedOutput(); err == nil || !strings.Contains(string(out), "usage") {
		t.Errorf("make module without MODULE: %v\n%s", err, out)
	}
	run("module", "MODULE=example.com/x/wavego")
	mod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(mod), "module example.com/x/wavego\n") {
		t.Errorf("go.mod starts %q", strings.SplitN(string(mod), "\n", 2)[0])
	}
	old := regexp.MustCompile(`(?m)^\s*(\w+ )?"github.com/Shmeeshmee/wavego/`)
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") {
			if b, _ := os.ReadFile(p); old.Match(b) {
				t.Errorf("%s still imports wavego/", p)
			}
		}
		return nil
	})
	run("fmt", "vet", "build-check")
}

// goVersion returns the major.minor of go.mod's go directive ("1.27" for "go 1.27.0"), or "".
func goVersion(gomod string) string {
	m := regexp.MustCompile(`(?m)^go\s+(\d+)\.(\d+)`).FindStringSubmatch(gomod)
	if m == nil {
		return ""
	}
	return m[1] + "." + m[2]
}

// goVersionMismatch returns what is wrong between go.mod and README's requirements line, or "".
func goVersionMismatch(gomod, readme string) string {
	v := goVersion(gomod)
	if v == "" {
		return "go.mod has no go directive"
	}
	line := regexp.MustCompile(`Go (\d+\.\d+) or newer, only to build from source`).FindStringSubmatch(readme)
	if line == nil {
		return "README has no line \"Go <X.Y> or newer, only to build from source\""
	}
	if line[1] != v {
		return "README asks for Go " + line[1] + ", go.mod's go directive is " + v
	}
	return ""
}

// TestGoVersionLine: README's requirements line names the Go version of go.mod's go directive (v2.10 SPEC Q1).
func TestGoVersionLine(t *testing.T) {
	root := repoRoot(t)
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if msg := goVersionMismatch(string(mod), string(readme)); msg != "" {
		t.Error(msg)
	}
}

// TestGoVersionMismatch: the comparison of TestGoVersionLine fails when the two differ.
func TestGoVersionMismatch(t *testing.T) {
	mod := "module x\n\ngo 1.27.0\n"
	if msg := goVersionMismatch(mod, "- Go 1.27 or newer, only to build from source.\n"); msg != "" {
		t.Errorf("equal versions: %s", msg)
	}
	if msg := goVersionMismatch(mod, "- Go 1.26 or newer, only to build from source.\n"); msg == "" {
		t.Error("1.26 against 1.27 is not a mismatch")
	}
	if msg := goVersionMismatch(mod, "- Go 1.27 or newer to build it.\n"); msg == "" {
		t.Error("the old wording is not reported")
	}
	if msg := goVersionMismatch("module x\n", "- Go 1.27 or newer, only to build from source.\n"); msg == "" {
		t.Error("a go.mod without a go directive is not reported")
	}
}

// TestReadmeSize: the README stays short; the reference lives in docs/ (v2.10 SPEC Q10).
func TestReadmeSize(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot(t), "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > 12000 {
		t.Errorf("README.md is %d bytes, at most 12000 allowed; move reference into docs/", len(b))
	}
}

// TestCommandsDocListsHelp: docs/COMMANDS.md lists exactly the commands `wavego --help` shows.
func TestCommandsDocListsHelp(t *testing.T) {
	listed := readmeCommands(t)
	for _, c := range NewRoot("test").Commands() {
		if c.Hidden || c.Name() == "help" {
			continue
		}
		if _, ok := listed[c.Name()]; !ok {
			t.Errorf("docs/COMMANDS.md does not list %s", c.Name())
		}
		delete(listed, c.Name())
	}
	for name := range listed {
		t.Errorf("docs/COMMANDS.md lists %s, which --help does not show", name)
	}
}
