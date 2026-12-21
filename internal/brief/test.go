package brief

import (
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/testrun"
)

//go:embed test.md
var testRules string

// PartChanges is the part of a test brief with the change under test, for Output.Biggest, besides PartRunner
// (the header and the test rules) and PartSection (the area, the accounts, the seed and the browser command).
const PartChanges = "changes"

// MaxChangesBytes is how much of the change under test a test brief carries: the start, cut on a line end
// (v2.23 SPEC T2). The caller cuts it already; the brief cuts again so that it never carries more.
const MaxChangesBytes = 8 * 1024

// TestInput is what the brief of a test run's session for one area is made from (v2.23 SPEC T2).
type TestInput struct {
	Area                testrun.Area
	File                testrun.File
	Where, BaseURL      string // "local" | "staging", and the app's base URL there
	Commit              string // the commit under test
	Changes             string // commits and changed files since the previous tested or deployed commit, cut to 8 KB
	FindingsPath        string // the session's findings.json; a path that does not end in findings.json is its folder
	ReportPath          string
	BriefPath, Worktree string
}

// Test builds the brief and prompt of a test session: the area's text, the base URL, the accounts' variable
// names (never values), the seed line, the browser command for a browser area, the change under test, where
// the findings go, and the rules of test.md. The caller writes them to disk.
func Test(in TestInput) (Output, error) {
	name := strings.TrimSpace(in.Area.Name)
	if name == "" {
		return Output{}, errors.New("brief: the test brief needs an area; give the area of TESTS.md it tests")
	}
	switch in.Area.Kind {
	case testrun.KindAPI:
	case testrun.KindBrowser:
		if strings.TrimSpace(in.File.Browser) == "" {
			return Output{}, fmt.Errorf("brief: the area %q is a browser area and TESTS.md has no browser: command; add one", name)
		}
	default:
		return Output{}, fmt.Errorf("brief: the area %q has kind %q; it is api or browser", name, in.Area.Kind)
	}
	if in.Where != testrun.WhereLocal && in.Where != testrun.WhereStaging {
		return Output{}, fmt.Errorf("brief: where %q is not %s or %s", in.Where, testrun.WhereLocal, testrun.WhereStaging)
	}
	url := strings.TrimSpace(in.BaseURL)
	if url == "" {
		return Output{}, errors.New("brief: the test brief needs the app's base URL")
	}
	for what, p := range map[string]string{"worktree": in.Worktree, "findings path": in.FindingsPath,
		"report path": in.ReportPath, "brief path": in.BriefPath} {
		if !filepath.IsAbs(p) {
			return Output{}, fmt.Errorf("brief: the %s %q is not an absolute path; pass an absolute one", what, p)
		}
	}
	findings := filepath.Clean(in.FindingsPath)
	if filepath.Base(findings) != testrun.FindingsFile {
		findings = filepath.Join(findings, testrun.FindingsFile)
	}
	folder := filepath.Dir(findings)
	commit := strings.TrimSpace(in.Commit)
	if commit == "" {
		commit = "(the worktree's HEAD)"
	}

	var b strings.Builder
	sizes := map[string]int{}
	part := func(p, s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(s)
		sizes[p] += len(s)
	}

	// The header.
	var h strings.Builder
	fmt.Fprintf(&h, "# Test brief: area %s (%s)\n\n", oneLine(name), in.Area.Kind)
	fmt.Fprintf(&h, "- Where: %s, the app at %s\n", in.Where, url)
	fmt.Fprintf(&h, "- Commit under test: `%s`\n", commit)
	fmt.Fprintf(&h, "- Worktree: `%s` (detached; do not commit)\n", in.Worktree)
	fmt.Fprintf(&h, "- Findings: `%s`; evidence in `%s`\n", findings, folder)
	fmt.Fprintf(&h, "- Report: `%s`\n- This brief: `%s`\n", in.ReportPath, in.BriefPath)
	part(PartRunner, h.String())

	// The test rules.
	part(PartRunner, strings.NewReplacer(
		"{area}", oneLine(name),
		"{url}", url,
		"{worktree}", in.Worktree,
		"{commit}", commit,
		"{findings}", findings,
		"{folder}", folder,
		"{report}", in.ReportPath,
	).Replace(testRules))

	// The area and what the session needs to test it.
	text := strings.TrimSpace(in.Area.Text)
	if text == "" {
		text = "(TESTS.md gives no text for this area: test what its name says, and say so in the report)"
	}
	part(PartSection, "# The area\n\n## "+oneLine(name)+"\n\n"+text)
	var a strings.Builder
	a.WriteString("# Accounts\n\n")
	if len(in.File.Accounts) == 0 {
		a.WriteString("None: TESTS.md names no accounts. Test what can be tested without signing in.")
	} else {
		a.WriteString("These environment variables of your session hold the test credentials; read the values from " +
			"the environment, never write them anywhere:\n")
		for _, n := range in.File.Accounts {
			fmt.Fprintf(&a, "\n- `%s`", n)
		}
	}
	part(PartSection, a.String())
	if s := strings.TrimSpace(in.File.Seed); s != "" {
		part(PartSection, "# Test data\n\nHow the test data is set up (from TESTS.md): "+oneLine(s))
	}
	if in.Area.Kind == testrun.KindBrowser {
		part(PartSection, "# The browser\n\nThis is a browser area: drive a headless browser with `"+oneLine(in.File.Browser)+
			"`, as TESTS.md says. Save screenshots of what is wrong in `"+folder+"`.")
	}

	// The change under test.
	var c strings.Builder
	fmt.Fprintf(&c, "# The change under test\n\nThe commit under test is `%s`. ", commit)
	if ch := strings.TrimSpace(in.Changes); ch != "" {
		ch = head(ch, MaxChangesBytes)
		f := fence(ch)
		c.WriteString("The commits and changed files since the previous tested or deployed commit:\n\n" + f + "\n" + ch + "\n" + f)
	} else {
		c.WriteString("What changed since the previous test is not known: test the whole area.")
	}
	part(PartChanges, c.String())

	out := b.String() + "\n"
	best, n := "", -1
	for _, p := range []string{PartRunner, PartSection, PartChanges} {
		if sizes[p] > n {
			best, n = p, sizes[p]
		}
	}
	prompt := fmt.Sprintf("Test the area %q of the app at %s (test run, %s). Read the brief at %s and follow it. "+
		"Work only in %s and do not commit. Write the findings to %s and the report to %s; your final message is "+
		"the whole report.", oneLine(name), url, in.Where, in.BriefPath, in.Worktree, findings, in.ReportPath)
	return Output{Brief: out, Prompt: prompt, Bytes: len(out), Biggest: best}, nil
}

// head returns the first max bytes of s, ending on a line, with a note that the rest was cut.
func head(s string, max int) string {
	if len(s) <= max {
		return s
	}
	h := s[:max]
	if i := strings.LastIndexByte(h, '\n'); i > 0 {
		h = h[:i]
	} else {
		// One long line: end on a rune start.
		for len(h) > 0 && s[len(h)]&0xC0 == 0x80 {
			h = h[:len(h)-1]
		}
	}
	return h + fmt.Sprintf("\n[... the last %d bytes are cut ...]", len(s)-len(h))
}
