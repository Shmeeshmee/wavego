package brief

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/testrun"
)

func testInput(t *testing.T) TestInput {
	dir := t.TempDir()
	return TestInput{
		Area: testrun.Area{Name: "Sign-in", Kind: testrun.KindBrowser, Text: "Sign in; the dashboard shows the user's name."},
		File: testrun.File{Staging: "https://staging.example.test", Browser: "npx playwright", Seed: "make seed",
			Accounts: []string{"APP_USER", "APP_PASSWORD"}},
		Where: testrun.WhereStaging, BaseURL: "https://staging.example.test", Commit: "abc1234",
		Changes:      "abc1234 fix the sign-in form\n\nM web/login.html\n",
		FindingsPath: filepath.Join(dir, "out", testrun.FindingsFile),
		ReportPath:   filepath.Join(dir, "report.md"), BriefPath: filepath.Join(dir, "brief.md"), Worktree: filepath.Join(dir, "wt"),
	}
}

// TestTestBrief: the brief carries the area, the URL, the account names, the seed, the browser command, the
// change list and the findings path, and the rules with every placeholder filled.
func TestTestBrief(t *testing.T) {
	in := testInput(t)
	out, err := Test(in)
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Dir(in.FindingsPath)
	for _, want := range []string{
		"# Test brief: area Sign-in (browser)", "Sign in; the dashboard shows the user's name.",
		"https://staging.example.test", "`APP_USER`", "`APP_PASSWORD`", "make seed", "`npx playwright`",
		"abc1234 fix the sign-in form", "M web/login.html", "`" + in.FindingsPath + "`", "evidence in `" + folder + "`",
		"`" + in.ReportPath + "`", "`" + in.Worktree + "`", "STATUS: done | stopped", `"area": "Sign-in"`,
	} {
		if !strings.Contains(out.Brief, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	for _, p := range []string{"{area}", "{url}", "{worktree}", "{commit}", "{findings}", "{folder}", "{report}"} {
		if strings.Contains(out.Brief, p) {
			t.Errorf("the placeholder %s is left", p)
		}
	}
	if out.Bytes != len(out.Brief) || out.Biggest != PartRunner {
		t.Errorf("bytes %d biggest %q", out.Bytes, out.Biggest)
	}
	for _, want := range []string{in.BriefPath, in.Worktree, in.FindingsPath, in.ReportPath, "do not commit", `"Sign-in"`} {
		if !strings.Contains(out.Prompt, want) {
			t.Errorf("the prompt lacks %q: %s", want, out.Prompt)
		}
	}
}

// TestTestBriefNoValues: the brief names the accounts' variables, never a value of the environment.
func TestTestBriefNoValues(t *testing.T) {
	t.Setenv("APP_PASSWORD", "hunter2")
	out, err := Test(testInput(t))
	if err != nil || strings.Contains(out.Brief, "hunter2") || strings.Contains(out.Prompt, "hunter2") {
		t.Fatalf("%v: a value is in the brief", err)
	}
}

// TestTestBriefAPI: an api area has no browser part; no change list says to test the whole area; a findings
// folder gets findings.json.
func TestTestBriefAPI(t *testing.T) {
	in := testInput(t)
	in.Area = testrun.Area{Name: "Documents", Kind: testrun.KindAPI}
	in.File.Browser, in.File.Accounts, in.Changes = "", nil, ""
	in.Where, in.BaseURL = testrun.WhereLocal, "http://localhost:8003"
	in.FindingsPath = filepath.Dir(in.FindingsPath)
	out, err := Test(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"local, the app at http://localhost:8003", "test the whole area", "None: TESTS.md names no accounts",
		filepath.Join(in.FindingsPath, testrun.FindingsFile), "gives no text for this area"} {
		if !strings.Contains(out.Brief, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	if strings.Contains(out.Brief, "# The browser") {
		t.Error("an api area has a browser part")
	}
}

// TestTestBriefChangesCut: a change list longer than MaxChangesBytes is cut on a line, with a note.
func TestTestBriefChangesCut(t *testing.T) {
	in := testInput(t)
	in.Changes = strings.Repeat("M some/changed/file.go\n", 1000)
	out, err := Test(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.Brief, "bytes are cut ...]") || out.Biggest != PartChanges || len(out.Brief) > MaxChangesBytes+12000 {
		t.Errorf("not cut: %d bytes, biggest %q", len(out.Brief), out.Biggest)
	}
	if strings.Contains(out.Brief, "M some/chan\n") {
		t.Error("cut inside a line")
	}
}

// TestTestBriefRefused: missing or wrong input is refused.
func TestTestBriefRefused(t *testing.T) {
	for name, change := range map[string]func(*TestInput){
		"no area":          func(in *TestInput) { in.Area.Name = " " },
		"bad kind":         func(in *TestInput) { in.Area.Kind = "cli" },
		"browser, no cmd":  func(in *TestInput) { in.File.Browser = "" },
		"bad where":        func(in *TestInput) { in.Where = "production" },
		"no url":           func(in *TestInput) { in.BaseURL = "" },
		"relative report":  func(in *TestInput) { in.ReportPath = "report.md" },
		"relative finding": func(in *TestInput) { in.FindingsPath = "out/findings.json" },
	} {
		in := testInput(t)
		change(&in)
		if _, err := Test(in); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
