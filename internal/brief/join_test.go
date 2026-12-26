package brief

import (
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

func TestIntegrationNotes(t *testing.T) {
	for _, tc := range []struct {
		name, report string
		want         []string
	}{
		{"none", "STATUS: done\nintegration: none\nwiring: x", nil},
		{"none with a stop, then text", "integration: None.\nThe rest is prose.", nil},
		{"one per line", "integration: a.go: call X\nintegration: b.go: call Y\nDEFERRED: none", []string{"a.go: call X", "b.go: call Y"}},
		{"continued", "integration: a.go: call X\n  after Y\nand Z\nwiring: no", []string{"a.go: call X after Y and Z"}},
		{"nested items", "integration: two changes:\n  - one\n  - two\n\nprose", []string{"two changes: - one - two"}},
		{"list under a bare key", "**integration:**\n\n- a.go: call X\n  after Y\n- b.go\n\nprose\n- not a note", []string{"a.go: call X after Y", "b.go"}},
		{"key as a list item", "- integration: a.go\n- DEFERRED: b\n- other", []string{"a.go"}},
		{"sibling item", "- integration: a.go\n- other", []string{"a.go"}},
		{"heading", "## integration:\n\nCall X in a.go.\n\nCall Y.\n\n## Next\n\ntext", []string{"Call X in a.go.", "Call Y."}},
		{"code", "integration: a.go gets:\n```go\nx()\n\ny()\n```\nthen b.go\n\nend", []string{"a.go gets: x() y() then b.go"}},
		{"whole report fenced", "```\nSTATUS: done\nintegration: a.go\n```\n", []string{"a.go"}},
		{"none of is a note", "integration: none of the callers passes X; add it", []string{"none of the callers passes X; add it"}},
	} {
		if got := IntegrationNotes(tc.report); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCheckLine(t *testing.T) {
	for in, want := range map[string]string{
		"make check":           "wavego check -- make check",
		"make a && make b":     "wavego check -- sh -c 'make a && make b'",
		"echo 'x'":             `wavego check -- sh -c 'echo '\''x'\'''`,
		"CGO_ENABLED=0 go vet": "wavego check -- sh -c 'CGO_ENABLED=0 go vet'",
	} {
		if got := CheckLine(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestFullCheck(t *testing.T) {
	for _, tc := range []struct {
		name, sets, makefile string
		want                 []string
	}{
		{"the plan's line", "- Package: `wavego check -- make check PKG=./internal/<pkg>/...` for each.\n" +
			"- Integration: `wavego check -- make check-full`.", "", []string{"make check-full"}},
		{"wrapped, two commands", "- **Integrations get the full set**: first\n  `wavego check -- make a`, then `wavego check -- make b` (see `docs/x.md`).",
			"", []string{"make a", "make b"}},
		{"no wavego check", "- Full set: `make all`", "", []string{"make all"}},
		{"only a package set", "- **Package set**: `wavego check -- make test`.", "check:\n\ttrue\n", nil},
		{"a placeholder", "- Integration: `make check PKG=<pkg>`", "", nil},
		{"flags", "- Integration: `wavego check --mem 8G -- make all`", "", nil},
		{"no section, check-full", "", "check:\n\ttrue\ncheck-full: check\n", []string{"make check-full"}},
		{"no section, check", "", "check:\n\ttrue\nx-check-full:\n", []string{"make check"}},
		{"nothing", "", "", nil},
	} {
		dir, repo := t.TempDir(), t.TempDir()
		impl := "# A plan\n\n## Rules for every package\n\nRULES\n"
		if tc.sets != "" {
			impl += "\n## Check sets\n\n" + tc.sets + "\n"
		}
		write(t, filepath.Join(dir, "IMPLEMENTATION_PLAN.md"), impl)
		if tc.makefile != "" {
			write(t, filepath.Join(repo, "Makefile"), tc.makefile)
		}
		got, ok := FullCheck(plan.Dir(dir), &core.Plan{}, repo)
		if !reflect.DeepEqual(got, tc.want) || ok != (tc.want != nil) {
			t.Errorf("%s: %q %t, want %q", tc.name, got, ok, tc.want)
		}
	}
}

func joinInput(t *testing.T) JoinInput {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "IMPLEMENTATION_PLAN.md"), implMD)
	return JoinInput{Plan: &core.Plan{Dir: "p", Prefix: "px", MergeCheck: "make check",
		Packages: []core.Package{{ID: "1.1"}, {ID: "1.2"}}}, K: 2, Merge: []core.PackageID{"1.2"},
		Notes: []string{"1.1: integration: call X"}, FailedLog: "/run/checks/1-make-check.log", Checkout: "/src/app-px-run",
		RunDir: "/run", ReportPath: "/run/join/report.md", Reports: map[core.PackageID]string{"1.1": "/run/1.1.md"},
		Source: plan.Dir(dir), ServicesSet: true, Services: []string{core.ServicesNone}, NoteFromOwner: "take care"}
}

func TestJoinPrompt(t *testing.T) {
	got, err := Join(joinInput(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# wavego: join 2\n", "`/src/app-px-run`", "- Report of 1.1: `/run/1.1.md`",
		"`/run/join/report.md`", "- Merge check: `wavego check -- make check`", "- 1.2: `wt/px/1.2`\n",
		"/run/checks/1-make-check.log", "- 1.1: integration: call X\n", "Start no container", "take care", "RULES-BODY",
		"You are join session 2", "`px(join 2): <what>`", "STOPPED FOR:"} {
		if !strings.Contains(got, want) {
			t.Errorf("the prompt has no %q:\n%s", want, got)
		}
	}
	if left := regexp.MustCompile(`\{[a-z_]+\}`).FindString(got); left != "" {
		t.Errorf("placeholder %s is left", left)
	}
	in := joinInput(t)
	in.Merge, in.Notes, in.FailedLog, in.Plan.MergeCheck = nil, nil, "", ""
	if got, err = Join(in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Nothing: every finished package") || !strings.Contains(got, "## Open notes\n\nNone.") ||
		!strings.Contains(got, "the plan names none") || strings.Contains(got, "## The merge check failed") {
		t.Errorf("an empty join:\n%s", got)
	}
	if _, err := Join(JoinInput{}); err == nil {
		t.Error("no plan gives no error")
	}
}

// The finishing session gets the integration prompt with what is done already said first.
func TestFinishingSection(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "IMPLEMENTATION_PLAN.md"), implMD)
	in := IntegrationInput{Plan: &core.Plan{Prefix: "px"}, Batch: 1, Packages: []core.PackageID{"1.1"}, Source: plan.Dir(dir)}
	before, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	in.Finish = &Finishing{Notes: []string{"1.1: integration: call X"}, FailedCheck: "make check-full", FailedLog: "/run/x.log"}
	got, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"- Every package is merged", "- 1.1: integration: call X\n", "`make check-full`", "`/run/x.log`"} {
		if !strings.Contains(got, want) || strings.Contains(before, want) {
			t.Errorf("%q is not only in the finishing prompt", want)
		}
	}
	if strings.Index(got, "This is the finishing session") > strings.Index(got, "You are the integration step") {
		t.Error("the section comes after the prompt")
	}

}
