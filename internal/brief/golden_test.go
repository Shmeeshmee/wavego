package brief

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

var update = flag.Bool("update", false, "rewrite the golden files of internal/brief/testdata")

// golden compares got with testdata/<name>, or writes it there under -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s changed; got:\n%s", name, got)
	}
}

// goldenImpl is a plan whose package names files to read, so the golden brief shows that inlining off
// leaves them out.
const goldenImpl = `# A plan

## Rules for every package

RULES-BODY

## Batch 1

### 1.1 First package

- **Reads:** ` + "`INTERFACES.md §2`; `internal/a.go`, `docs/b.md` (the intro)" + `.
- **Do:** FIRST-BODY
`

// TestGoldenPackageInlineOff: with run.inline_file 0 the brief is the v1.6 brief with the batching rule, in the
// shared-prefix order of v2.20 SPEC C1, byte for byte, even when the Reads line names files that exist.
func TestGoldenPackageInlineOff(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "docs/p/IMPLEMENTATION_PLAN.md"), goldenImpl)
	write(t, filepath.Join(root, "docs/p/INTERFACES.md"), ifaceMD)
	write(t, filepath.Join(root, "internal/a.go"), "package a\n")
	write(t, filepath.Join(root, "docs/b.md"), "# B\n")
	in := PackageInput{
		Plan:       &core.Plan{Dir: "docs/p", Prefix: "px"},
		Pkg:        core.Package{ID: "1.1", Title: "First package"},
		RepoRoot:   root,
		Worktree:   "/home/user/github.com/example-app-px-1.1",
		Branch:     "wt/px/1.1",
		ReportPath: "/home/user/.local/share/wavego/projects/example-app/runs/r1/packages/1.1/report.md",
		BriefPath:  "/home/user/.local/share/wavego/projects/example-app/runs/r1/packages/1.1/brief.md",
	}
	out := mustPackage(t, in)
	golden(t, "package_inline_off.golden", strings.ReplaceAll(out.Brief, root, "/ROOT"))
	if out.Bytes != len(out.Brief) || out.BytesWithInlined != out.Bytes {
		t.Errorf("sizes %d and %d, want both %d", out.Bytes, out.BytesWithInlined, len(out.Brief))
	}
	if len(out.Inlined)+len(out.Outlined)+len(out.Missing) != 0 {
		t.Errorf("inlining off still listed files: %v %v %v", out.Inlined, out.Outlined, out.Missing)
	}
}

// TestGoldenIntegration: the integration prompt as in v1.7, with the plan's shared sections that v1.9 adds
// to the header (N8).
func TestGoldenIntegration(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "docs/p/IMPLEMENTATION_PLAN.md"), implMD)
	write(t, filepath.Join(root, "docs/p/INTERFACES.md"), ifaceMD)
	write(t, filepath.Join(root, "docs/p/INTEGRATE.md"), "Integrate {packages} of batch {batch} ({prefix}); "+
		"reports in {reports_dir}, run {run_dir}, write {report}.\n")
	run := "/home/user/.local/share/wavego/projects/example-app/runs/r1"
	got, err := Integration(IntegrationInput{
		Plan: &core.Plan{Dir: "docs/p", Prefix: "px"}, Batch: 2, Packages: []core.PackageID{"2.1", "2.2"},
		RepoRoot: root, RunDir: run, ReportsDir: run + "/packages", ReportPath: run + "/batches/2/report.md",
		Reports: map[core.PackageID]string{"2.1": run + "/packages/2.1/report.md"},
		Digests: map[core.PackageID]string{"2.1": "STATUS: done\nCOMMIT: abc1234"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// v2.11: the supervisor names the run checkout as the folder to work in.
	got = WithCheckout(got, "/home/user/src/example-app-px-run")
	golden(t, "integration.golden", got)
}

// TestGoldenLand: the land brief as v1.8 left it (the detached worktree and the local checks).
func TestGoldenLand(t *testing.T) {
	out := mustLand(t, landInput())
	golden(t, "land.golden", out.Brief+"\n---- prompt ----\n"+out.Prompt)
}
