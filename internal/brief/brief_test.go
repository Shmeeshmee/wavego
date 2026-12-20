package brief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const implMD = `# A plan

## Rules for every package

RULES-BODY

## Check sets

CHECKS-BODY

## Batch 1

### 1.1 First package

- **Reads:** INTERFACES.md §2, §4.
FIRST-BODY

### 1.2 Second package

SECOND-BODY

#### 1.2 detail

DETAIL-BODY

### 1.10 Tenth

TENTH-BODY
`

const ifaceMD = `# Interfaces

## §1 Layout

LAYOUT-BODY

## §2 Types

TYPES-BODY

## §4 Events

EVENTS-BODY
`

type fixture struct{ root, wt string }

func setup(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	write(t, filepath.Join(root, "docs/p/IMPLEMENTATION_PLAN.md"), implMD)
	write(t, filepath.Join(root, "docs/p/INTERFACES.md"), ifaceMD)
	return fixture{root: root, wt: filepath.Join(t.TempDir(), "wt")}
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) input(id string) PackageInput {
	return PackageInput{
		Plan:       &core.Plan{Dir: "docs/p", Prefix: "px"},
		Pkg:        core.Package{ID: core.PackageID(id), Title: "Title " + id},
		RepoRoot:   f.root,
		Worktree:   f.wt,
		Branch:     "wt/px/" + id,
		ReportPath: "/home/someone/.local/state/wavego/runs/20261204-101010-abcd/packages/" + id + "/report.md",
		BriefPath:  "/home/someone/.local/state/wavego/runs/20261204-101010-abcd/packages/" + id + "/brief.md",
	}
}

func mustPackage(t *testing.T, in PackageInput) Output {
	t.Helper()
	out, err := Package(in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOwnSectionOnly(t *testing.T) {
	f := setup(t)
	b := mustPackage(t, f.input("1.2")).Brief
	for _, want := range []string{"SECOND-BODY", "DETAIL-BODY", "RULES-BODY", "CHECKS-BODY", "# Runner rules"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief misses %q", want)
		}
	}
	for _, bad := range []string{"FIRST-BODY", "TENTH-BODY"} {
		if strings.Contains(b, bad) {
			t.Errorf("brief holds a neighbour's %q", bad)
		}
	}
	b = mustPackage(t, f.input("1.1")).Brief
	if strings.Contains(b, "SECOND-BODY") || strings.Contains(b, "TENTH-BODY") || !strings.Contains(b, "FIRST-BODY") {
		t.Errorf("1.1 brief has the wrong sections:\n%s", b)
	}
}

func TestOrder(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.root, ".wavego/RUNNER.md"), "REPO-RULES")
	write(t, filepath.Join(f.root, "docs/p/tickets/1.1.md"), "TICKET-BODY")
	write(t, filepath.Join(f.root, "docs/p/notes/1.1.txt"), "NOTES-BODY")
	b := mustPackage(t, f.input("1.1")).Brief
	order := []string{"# Runner rules", "REPO-RULES", "RULES-BODY", "CHECKS-BODY", "FIRST-BODY",
		"TYPES-BODY", "EVENTS-BODY", "TICKET-BODY", "NOTES-BODY"}
	last := -1
	for _, s := range order {
		i := strings.Index(b, s)
		if i < 0 {
			t.Fatalf("brief misses %q:\n%s", s, b)
		}
		if i < last {
			t.Errorf("%q is out of order", s)
		}
		last = i
	}
	if strings.Contains(b, "LAYOUT-BODY") {
		t.Error("brief holds an INTERFACES section the package does not name")
	}
	for _, p := range []string{f.wt, "wt/px/1.1", f.input("1.1").ReportPath} {
		if !strings.Contains(b, p) {
			t.Errorf("brief does not name %q", p)
		}
	}
	if !strings.Contains(b, "`pwd`") {
		t.Error("brief does not say to confirm the worktree with pwd")
	}
}

func TestAbsentPartsLeaveNoHeading(t *testing.T) {
	f := setup(t)
	b := mustPackage(t, f.input("1.1")).Brief
	for _, h := range []string{"Rules of this repository", "# Tickets", "# Notes", "This is a resume"} {
		if strings.Contains(b, h) {
			t.Errorf("brief holds the heading %q of an absent part", h)
		}
	}
	// Empty files count as absent.
	write(t, filepath.Join(f.root, ".wavego/RUNNER.md"), "  \n")
	write(t, filepath.Join(f.root, "docs/p/tickets/1.1.md"), "")
	b = mustPackage(t, f.input("1.1")).Brief
	if strings.Contains(b, "Rules of this repository") || strings.Contains(b, "# Tickets") {
		t.Error("an empty file left a heading behind")
	}
}

func TestLegacyTicketsAndNotesFile(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.root, ".claude/runs/px/1.2.tickets.md"), "LEGACY-TICKET")
	write(t, filepath.Join(f.root, "docs/p/notes/1.2.txt"), "PLAN-NOTES")
	notes := filepath.Join(t.TempDir(), "n.txt")
	write(t, notes, "FLAG-NOTES")
	in := f.input("1.2")
	in.NotesFile = notes
	b := mustPackage(t, in).Brief
	if !strings.Contains(b, "# Tickets\n\nLEGACY-TICKET") {
		t.Error("legacy tickets file missing")
	}
	if !strings.Contains(b, "FLAG-NOTES") || strings.Contains(b, "PLAN-NOTES") {
		t.Error("the --notes file should replace notes/<pkg>.txt")
	}
	in.NotesFile = filepath.Join(t.TempDir(), "missing.txt")
	if _, err := Package(in); err == nil || !strings.Contains(err.Error(), "missing.txt") {
		t.Errorf("a missing --notes file should be an error naming it, got %v", err)
	}
}

func TestInterfacesNoneNamed(t *testing.T) {
	f := setup(t)
	b := mustPackage(t, f.input("1.2")).Brief
	ip := filepath.Join(f.root, "docs/p/INTERFACES.md")
	if !strings.Contains(b, ip) || !strings.Contains(b, "- ## §4 Events") {
		t.Errorf("brief should list INTERFACES.md headings and path:\n%s", b)
	}
	if strings.Contains(b, "TYPES-BODY") {
		t.Error("brief holds an INTERFACES section nobody named")
	}
}

func TestMissingSection(t *testing.T) {
	f := setup(t)
	_, err := Package(f.input("9.9"))
	if err == nil || !strings.Contains(err.Error(), filepath.Join(f.root, "docs/p/IMPLEMENTATION_PLAN.md")) {
		t.Fatalf("want an error naming the plan file, got %v", err)
	}
	in := f.input("1.1")
	in.Plan.Dir = "docs/none"
	if _, err := Package(in); err == nil || !strings.Contains(err.Error(), "docs/none/IMPLEMENTATION_PLAN.md") {
		t.Fatalf("want an error naming the missing file, got %v", err)
	}
}

func TestRelativePathRefused(t *testing.T) {
	f := setup(t)
	in := f.input("1.1")
	in.ReportPath = "report.md"
	if _, err := Package(in); err == nil {
		t.Fatal("a relative report path should be refused")
	}
}

func TestPrompt(t *testing.T) {
	f := setup(t)
	in := f.input("1.2")
	p := mustPackage(t, in).Prompt
	for _, want := range []string{in.BriefPath, in.ReportPath, "1.2"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt misses %q: %s", want, p)
		}
	}
	if len(p) >= 600 {
		t.Errorf("prompt is %d characters, want under 600: %s", len(p), p)
	}

	in.Resume = "the report said STATUS: stopped because make check failed in the vet step " +
		strings.Repeat("and much more text ", 20)
	out := mustPackage(t, in)
	if !strings.Contains(out.Prompt, "resume") || !strings.Contains(out.Prompt, "make check failed") ||
		!strings.Contains(out.Prompt, "1.2") {
		t.Errorf("resume prompt should name the package and the reason: %s", out.Prompt)
	}
	if len(out.Prompt) >= 600 {
		t.Errorf("resume prompt is %d characters, want under 600", len(out.Prompt))
	}
	if !strings.Contains(out.Brief, "## This is a resume") || !strings.Contains(out.Brief, "and much more text and") {
		t.Error("resume brief should state the full reason")
	}
}

func TestIntegration(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.root, "docs/p/INTEGRATE.md"),
		"Batch {batch} of {prefix}: {packages}.\nRun {run_dir}, reports {reports_dir}, write {report}.\n")
	in := IntegrationInput{
		Plan: &core.Plan{Dir: "docs/p", Prefix: "px"}, Batch: 2,
		Packages:   []core.PackageID{"1.1", "1.2"},
		RepoRoot:   f.root,
		RunDir:     "/s/runs/r1",
		ReportsDir: "/s/runs/r1/packages",
		ReportPath: "/s/runs/r1/batches/2/report.md",
		Reports: map[core.PackageID]string{
			"1.1": "/s/runs/r1/packages/1.1/report.md",
			"1.2": "/s/runs/r1/packages/1.2/report.md",
		},
	}
	got, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Batch 2 of px: 1.1 1.2.\nRun /s/runs/r1, reports /s/runs/r1/packages, write /s/runs/r1/batches/2/report.md.") {
		t.Errorf("placeholders not filled:\n%s", got)
	}
	head := got[:strings.Index(got, "---")]
	for _, p := range []string{in.Reports["1.1"], in.Reports["1.2"], in.ReportPath, in.RunDir} {
		if !strings.Contains(head, p) {
			t.Errorf("header misses %q", p)
		}
	}
	if strings.Contains(got, "{") {
		t.Errorf("a placeholder is left:\n%s", got)
	}
}

func TestIntegrationOldFile(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.root, "docs/p/INTEGRATE.md"),
		"Batch {batch} ({prefix}): {packages}. Reports at `.claude/runs/{prefix}/<pkg>.report.md`.\n")
	in := IntegrationInput{
		Plan: &core.Plan{Dir: "docs/p", Prefix: "px"}, Batch: 1, Packages: []core.PackageID{"0.1"},
		RepoRoot: f.root, RunDir: "/s/r", ReportsDir: "/s/r/packages", ReportPath: "/s/r/batches/1/report.md",
		Reports: map[core.PackageID]string{"0.1": "/s/r/packages/0.1/report.md"},
	}
	got, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "# wavego: integration of batch 1") ||
		!strings.Contains(got, "/s/r/packages/0.1/report.md") || !strings.Contains(got, "/s/r/batches/1/report.md") {
		t.Errorf("old INTEGRATE.md should still get the header:\n%s", got)
	}
	if !strings.Contains(got, "Batch 1 (px): 0.1. Reports at `.claude/runs/px/<pkg>.report.md`.") {
		t.Errorf("old placeholders not filled:\n%s", got)
	}

	// v1.9 N7: a plan without INTEGRATE.md gets the built-in prompt.
	in.Plan.Dir = "docs/none"
	if got, err := Integration(in); err != nil || !strings.Contains(got, "px(batch 1): integrate 0.1") {
		t.Errorf("a missing INTEGRATE.md should give the built-in prompt, got %v:\n%s", err, got)
	}
}

func TestStatus(t *testing.T) {
	cases := map[string]string{
		"PACKAGE: 1.2 x\nSTATUS: done\nCOMMIT: abc":       "done",
		"PACKAGE: 1.2 x\nSTATUS: stopped\nSTOP REASON: y": "stopped",
		"PACKAGE: 1.2 x\nCOMMIT: none\n":                  "",
		"":                                                "",
		"Format:\n```\nSTATUS: done | stopped\n```\nSTATUS: stopped\n": "stopped",
		"```\nSTATUS: done\n```\n":                                     "done", // v2.5: one wrapping fence is stripped
		"~~~\nSTATUS: done\n~~~\nno status here":                       "done",
		"```\nSTATUS: done | stopped\n```\n":                           "",
		"**STATUS:** done\n":                                           "done",
		"STATUS: Done.\n":                                              "done",
		"STATUS: maybe\nSTATUS: done\n":                                "",
		"  STATUS: done  \r\n":                                         "done",
	}
	for in, want := range cases {
		if got := Status(in); got != want {
			t.Errorf("Status(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBytesAndBiggest(t *testing.T) {
	f := setup(t)
	out := mustPackage(t, f.input("1.1"))
	if out.Bytes != len(out.Brief) {
		t.Fatalf("Bytes = %d, len(Brief) = %d", out.Bytes, len(out.Brief))
	}
	if out.Biggest != PartRunner { // the built-in runner rules outweigh the small fixture
		t.Errorf("Biggest = %q, want %q", out.Biggest, PartRunner)
	}
	big := strings.Repeat("note ", 20000)
	write(t, filepath.Join(f.root, "docs/p/notes/1.1.txt"), big)
	out = mustPackage(t, f.input("1.1"))
	if out.Biggest != PartNotes || out.Bytes != len(out.Brief) {
		t.Errorf("with big notes: Biggest = %q, Bytes = %d, len = %d", out.Biggest, out.Bytes, len(out.Brief))
	}
	write(t, filepath.Join(f.root, "docs/p/notes/1.1.txt"), "small")
	write(t, filepath.Join(f.root, "docs/p/tickets/1.1.md"), big)
	if out = mustPackage(t, f.input("1.1")); out.Biggest != PartTickets {
		t.Errorf("with big tickets: Biggest = %q", out.Biggest)
	}
	write(t, filepath.Join(f.root, "docs/p/tickets/1.1.md"), "small")
	write(t, filepath.Join(f.root, "docs/p/INTERFACES.md"), strings.Replace(ifaceMD, "TYPES-BODY", big, 1))
	if out = mustPackage(t, f.input("1.1")); out.Biggest != PartInterfaces {
		t.Errorf("with big interfaces: Biggest = %q", out.Biggest)
	}
	write(t, filepath.Join(f.root, "docs/p/INTERFACES.md"), ifaceMD)
	write(t, filepath.Join(f.root, "docs/p/IMPLEMENTATION_PLAN.md"), strings.Replace(implMD, "FIRST-BODY", big, 1))
	if out = mustPackage(t, f.input("1.1")); out.Biggest != PartSection {
		t.Errorf("with a big section: Biggest = %q", out.Biggest)
	}
	write(t, filepath.Join(f.root, "docs/p/IMPLEMENTATION_PLAN.md"), strings.Replace(implMD, "RULES-BODY", big, 1))
	if out = mustPackage(t, f.input("1.1")); out.Biggest != PartRules {
		t.Errorf("with big shared rules: Biggest = %q", out.Biggest)
	}
}

const sampleReport = "PACKAGE: 1.1 Config\n" +
	"STATUS: done\n" +
	"COMMIT: abc1234\n" +
	"BUILT: the config reader\n" +
	"  and more of it\n" +
	"CHECKS: make check passed\n" +
	"READINGS: chose X\n" +
	"integration: go.mod drops the TOML library;\n" +
	"  run go mod tidy after the merge\n" +
	"this line is not indented and is dropped\n" +
	"integration: second note\n" +
	"\n" +
	"  indented after a blank line is dropped\n" +
	"- **wiring:** the supervisor calls config.Load\n" +
	"\tand passes the path\n" +
	"DEFERRED: nothing\n" +
	"QUESTIONS FOR A PERSON: none\n"

func TestDigest(t *testing.T) {
	got := Digest(sampleReport)
	want := "STATUS: done\n" +
		"COMMIT: abc1234\n" +
		"integration: go.mod drops the TOML library;\n" +
		"  run go mod tidy after the merge\n" +
		"integration: second note\n" +
		"wiring: the supervisor calls config.Load\n" +
		"\tand passes the path\n" +
		"QUESTIONS FOR A PERSON: none"
	if got != want {
		t.Fatalf("Digest =\n%s\nwant\n%s", got, want)
	}
	for _, drop := range []string{"PACKAGE", "BUILT", "and more of it", "CHECKS", "READINGS", "not indented", "after a blank", "DEFERRED"} {
		if strings.Contains(got, drop) {
			t.Errorf("digest keeps %q", drop)
		}
	}
	if Digest("") != "" || Digest("```\nSTATUS: stopped\n```") != "STATUS: stopped" {
		t.Error("empty report or fenced report")
	}
}

func TestIntegrationDigests(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.root, "docs/p/INTEGRATE.md"), "Read every report of {packages}.\n")
	in := IntegrationInput{
		Plan: &core.Plan{Dir: "docs/p", Prefix: "px"}, Batch: 2, Packages: []core.PackageID{"1.1", "1.2"},
		RepoRoot: f.root, RunDir: "/s/r", ReportsDir: "/s/r/packages", ReportPath: "/s/r/batches/2/report.md",
		Reports: map[core.PackageID]string{"1.1": "/s/r/packages/1.1/report.md", "1.2": "/s/r/packages/1.2/report.md"},
		Digests: map[core.PackageID]string{"1.1": Digest(sampleReport), "1.2": Digest("STATUS: stopped\nCOMMIT: none")},
	}
	got, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	head := got[:strings.Index(got, "\n---\n")]
	for _, s := range []string{Digest(sampleReport), "STATUS: stopped\nCOMMIT: none",
		"### 1.1 (`/s/r/packages/1.1/report.md`)", "### 1.2 (`/s/r/packages/1.2/report.md`)"} {
		if !strings.Contains(head, s) {
			t.Errorf("header misses %q:\n%s", s, head)
		}
	}
	if strings.Index(head, "### 1.1") > strings.Index(head, "### 1.2") {
		t.Error("digests are not in package order")
	}
	in.Digests = nil
	if got, _ := Integration(in); strings.Contains(got, "Digests of the reports") {
		t.Error("no digests given, yet a digest section")
	}
}

// SPEC §5: a "Rules for every package" section followed directly by package headings one level deeper gives a
// brief with the package's own section once and no other package's section.
func TestSharedSectionStopsAtPackageHeading(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.root, "docs/p/IMPLEMENTATION_PLAN.md"), "# A plan\n\n"+
		"## Rules for every package\n\nRULES-BODY\n\n### 1.1 First\n\nFIRST-BODY\n\n### 1.2 Second\n\nSECOND-BODY\n\n"+
		"## Definition of done\n\nDONE-BODY\n\n### 1.3 Third\n\nTHIRD-BODY\n")
	plan := &core.Plan{Dir: "docs/p", Prefix: "px", Packages: []core.Package{{ID: "1.1"}, {ID: "1.2"}, {ID: "1.3"}}}
	for _, c := range []struct{ id, own string }{{"1.1", "FIRST-BODY"}, {"1.2", "SECOND-BODY"}, {"1.3", "THIRD-BODY"}} {
		in := f.input(c.id)
		in.Plan = plan
		b := mustPackage(t, in).Brief
		for _, w := range []string{"RULES-BODY", "DONE-BODY"} {
			if strings.Count(b, w) != 1 {
				t.Errorf("%s: %q appears %d times", c.id, w, strings.Count(b, w))
			}
		}
		for _, other := range []string{"FIRST-BODY", "SECOND-BODY", "THIRD-BODY"} {
			want := 0
			if other == c.own {
				want = 1
			}
			if n := strings.Count(b, other); n != want {
				t.Errorf("%s: %q appears %d times, want %d", c.id, other, n, want)
			}
		}
	}
}
