package brief

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// memSource is a stored plan held in memory: no folder anywhere.
type memSource struct {
	name  string
	files map[string]string
}

func (m memSource) Kind() string { return core.PlanStore }
func (m memSource) Name() string { return m.name }
func (m memSource) Path() string { return "/nowhere/plans/" + m.name }
func (m memSource) ReadFile(name string) ([]byte, error) {
	s, ok := m.files[name]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return []byte(s), nil
}
func (m memSource) Files() ([]string, error) {
	var out []string
	for n := range m.files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

const srcImpl = `# A plan

## Rules for every package

RULES-BODY

## Check sets

CHECKS-BODY

## Batch 1

### 1.1 First package

- **Reads:** ` + "`INTERFACES.md §2`; `SPEC.md` §2; `notes/1.1.txt`, `internal/a.go`, `docs/v2/extra.md`, `v2/more.md`" + `.
- **Do:** FIRST-BODY
`

const srcSpec = `# Spec

## 1. One

ONE-BODY

## 2. Two

TWO-BODY
`

const srcRun = "# prefix: px\n# batch: 1.1\npackage\ttitle\n1.1\tFirst package\n"

// srcFiles are the files of the test plan, the same in a folder and in memory.
var srcFiles = map[string]string{
	"RUN.tsv":                srcRun,
	"IMPLEMENTATION_PLAN.md": srcImpl,
	"INTERFACES.md":          ifaceMD,
	"SPEC.md":                srcSpec,
	"notes/1.1.txt":          "NOTES-BODY\n",
	"tickets/1.1.md":         "TICKET-BODY\n",
	"extra.md":               "EXTRA-BODY\n",
	"more.md":                "MORE-BODY\n",
}

// twoSources writes the test plan into the folder v2 of a repository and keeps it in memory as the stored
// plan v2. The repository has internal/a.go, which the stored plan also has, with other text.
func twoSources(t *testing.T) (root string, folder, store core.PlanSource) {
	t.Helper()
	root = t.TempDir()
	for n, s := range srcFiles {
		write(t, filepath.Join(root, "v2", n), s)
	}
	write(t, filepath.Join(root, "internal/a.go"), "package a // REPO-COPY\n")
	files := map[string]string{"internal/a.go": "package a // PLAN-COPY\n"}
	for n, s := range srcFiles {
		files[n] = s
	}
	return root, plan.RepoDir(root, "v2"), memSource{name: "v2", files: files}
}

func srcInput(t *testing.T, root string, src core.PlanSource) PackageInput {
	t.Helper()
	p, err := plan.Load(src)
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := p.Package("1.1")
	return PackageInput{
		Plan: p, Pkg: pk, RepoRoot: root, Source: src,
		Worktree:   filepath.Join(root, "wt"),
		Branch:     "wt/px/1.1",
		ReportPath: "/home/user/.local/share/wavego/projects/example-app/runs/r1/packages/1.1/report.md",
		BriefPath:  "/home/user/.local/share/wavego/projects/example-app/runs/r1/packages/1.1/brief.md",
		InlineFile: 64 << 10, InlineTotal: 256 << 10,
	}
}

// TestSameBriefFromFolderAndStore: the same plan and the same package brief from a folder and from a source in
// memory, byte for byte except the line that names where the plan is.
func TestSameBriefFromFolderAndStore(t *testing.T) {
	root, folder, store := twoSources(t)
	pf, err := plan.Load(folder)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := plan.Load(store)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%+v", pf) != fmt.Sprintf("%+v", ps) {
		t.Fatalf("the plans differ:\n%+v\n%+v", pf, ps)
	}

	// The stored plan's own internal/a.go is never read: the repository's copy wins, so make the stored one
	// the same for the comparison. docs/v2/extra.md is in the repository too, as the folder plan finds it only
	// there.
	ms := store.(memSource)
	ms.files["internal/a.go"] = "package a // REPO-COPY\n"
	write(t, filepath.Join(root, "docs/v2/extra.md"), "EXTRA-BODY\n")
	a := mustPackage(t, srcInput(t, root, folder))
	in := srcInput(t, root, ms)
	copyDir := "/home/user/.local/share/wavego/projects/example-app/runs/r1/plan"
	in.PlanDir = copyDir
	b := mustPackage(t, in)

	al := strings.Split(a.Brief, "\n")
	bl := strings.Split(strings.ReplaceAll(b.Brief, copyDir, filepath.Join(root, "v2")), "\n")
	if len(al) != len(bl) {
		t.Fatalf("%d lines from the folder, %d from the store:\n%s\n----\n%s", len(al), len(bl), a.Brief, b.Brief)
	}
	var diff []int
	for i := range al {
		if al[i] != bl[i] {
			diff = append(diff, i)
		}
	}
	if len(diff) != 1 || !strings.HasPrefix(al[diff[0]], "- Plan: ") || !strings.HasPrefix(bl[diff[0]], "- Plan: ") {
		t.Fatalf("lines %v differ:\n%s\n----\n%s", diff, a.Brief, b.Brief)
	}
	line := strings.Split(b.Brief, "\n")[diff[0]]
	if !strings.Contains(line, "`"+copyDir+"`") || !strings.Contains(line, "outside the repository") ||
		!strings.Contains(line, "never copy") {
		t.Errorf("the plan line should name the run's copy and forbid copying it: %s", line)
	}
	if fmt.Sprint(a.Inlined, a.Outlined, a.Missing) != fmt.Sprint(b.Inlined, b.Outlined, b.Missing) {
		t.Errorf("the lists differ: %v %v %v, %v %v %v", a.Inlined, a.Outlined, a.Missing, b.Inlined, b.Outlined, b.Missing)
	}
}

// TestReadsResolvedFromSource: SPEC.md §N and notes/<pkg>.txt come from the plan source; a repository file
// from the repository; a path that names the stored plan falls back to the source (SPEC §3).
func TestReadsResolvedFromSource(t *testing.T) {
	root, _, store := twoSources(t)
	out := mustPackage(t, srcInput(t, root, store))
	b := out.Brief
	for _, want := range []string{"TWO-BODY", "NOTES-BODY", "REPO-COPY", "EXTRA-BODY", "MORE-BODY", "TICKET-BODY",
		"TYPES-BODY", "## `SPEC.md §2`", "Lines 7 to 9 of the file."} {
		if !strings.Contains(b, want) {
			t.Errorf("brief misses %q:\n%s", want, b)
		}
	}
	for _, not := range []string{"PLAN-COPY", "ONE-BODY"} {
		if strings.Contains(b, not) {
			t.Errorf("brief has %q:\n%s", not, b)
		}
	}
	want := []string{"SPEC.md §2", "notes/1.1.txt", "internal/a.go", "docs/v2/extra.md", "v2/more.md"}
	if fmt.Sprint(out.Inlined) != fmt.Sprint(want) || out.Missing != nil {
		t.Errorf("inlined %v, missing %v; want %v", out.Inlined, out.Missing, want)
	}
}

// TestFallbackOnlyForStoredPlan: a repository plan does not look a docs/ path up in its own folder, and a path
// found nowhere is missing.
func TestFallbackOnlyForStoredPlan(t *testing.T) {
	root, folder, store := twoSources(t)
	out := mustPackage(t, srcInput(t, root, folder))
	if fmt.Sprint(out.Missing) != "[docs/v2/extra.md]" {
		t.Errorf("repository plan: missing %v, want [docs/v2/extra.md]", out.Missing)
	}
	ms := store.(memSource)
	delete(ms.files, "extra.md")
	delete(ms.files, "SPEC.md")
	out = mustPackage(t, srcInput(t, root, ms))
	if fmt.Sprint(out.Missing) != "[SPEC.md §2 docs/v2/extra.md]" {
		t.Errorf("stored plan: missing %v", out.Missing)
	}
}

func TestPlanNames(t *testing.T) {
	store := memSource{name: "v2"}
	for rel, want := range map[string]string{
		"SPEC.md":             "[SPEC.md]",
		"v2/SPEC.md":          "[v2/SPEC.md SPEC.md]",
		"docs/v2/SPEC.md":     "[docs/v2/SPEC.md v2/SPEC.md SPEC.md]",
		"docs/other/notes.md": "[docs/other/notes.md other/notes.md notes.md]",
	} {
		if got := fmt.Sprint(planNames(store, rel)); got != want {
			t.Errorf("%s: %s, want %s", rel, got, want)
		}
	}
	if got := fmt.Sprint(planNames(plan.RepoDir("/r", "docs/v2"), "docs/v2/SPEC.md")); got != "[docs/v2/SPEC.md SPEC.md]" {
		t.Errorf("repository plan: %s", got)
	}
}

func TestCarriedAndNoProgress(t *testing.T) {
	root, _, store := twoSources(t)
	in := srcInput(t, root, store)
	b := mustPackage(t, in).Brief
	if strings.Contains(b, "# Notes carried from earlier batches") || strings.Contains(b, "No PROGRESS.md") {
		t.Errorf("carried notes or the progress line without being asked:\n%s", b)
	}
	in.Carried = []string{"1.3: wiring: register the tool", "2.1: wiring: call Load"}
	in.NoProgress = true
	b = mustPackage(t, in).Brief
	for _, want := range []string{"# Notes carried from earlier batches", "\n- 1.3: wiring: register the tool\n- 2.1: wiring: call Load",
		"This plan keeps no `PROGRESS.md`"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief misses %q:\n%s", want, b)
		}
	}
}

// TestStoredPlanWritesNothing: building a stored plan's briefs writes no file into the repository or the
// worktree.
func TestStoredPlanWritesNothing(t *testing.T) {
	root, _, store := twoSources(t)
	if err := os.MkdirAll(filepath.Join(root, "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	mustPackage(t, srcInput(t, root, store))
	p, _ := plan.Load(store)
	if _, err := Integration(IntegrationInput{Plan: p, Batch: 1, Packages: []core.PackageID{"1.1"}, RepoRoot: root,
		Source: store, RunDir: "/r", ReportsDir: "/r/packages", ReportPath: "/r/batches/1/report.md"}); err != nil {
		t.Fatal(err)
	}
	if after := tree(t, root); after != before {
		t.Errorf("files changed:\n%s\n----\n%s", before, after)
	}
}

func tree(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %d %v\n", p, fi.Size(), fi.ModTime())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func integrationIn(src core.PlanSource, batch int) IntegrationInput {
	return IntegrationInput{
		Plan:  &core.Plan{Dir: src.Name(), Prefix: "px", Packages: []core.Package{{ID: "2.1"}, {ID: "2.2"}}},
		Batch: batch, Packages: []core.PackageID{"2.1", "2.2"}, Source: src,
		RunDir: "/r", ReportsDir: "/r/packages", ReportPath: "/r/batches/2/report.md",
	}
}

// TestBuiltinIntegration: a plan without INTEGRATE.md gets the built-in prompt with every point of SPEC §3's
// list and every placeholder filled, and the plan's shared sections in the header.
func TestBuiltinIntegration(t *testing.T) {
	store := memSource{name: "v2", files: map[string]string{"IMPLEMENTATION_PLAN.md": srcImpl, "INTERFACES.md": ifaceMD}}
	in := integrationIn(store, 2)
	in.PlanDir, in.NoProgress = "/r/plan", true
	got, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"on `feat/px` with a clean tree",                            // the branch and a clean tree
		"must report `STATUS: done` and have its commit",            // every package done with its commit
		"`wt/px/<package>` with `--no-ff`, in the order of 2.1 2.2", // the merges
		"both changes are\n   plainly independent lines, or the reports or notes of the packages involved say what the result must be",
		"Otherwise do not guess: `git merge --abort` and stop", "how each conflict was resolved and why", // conflicts
		"`STATUS: stopped`", "`STOPPED FOR: <one sentence, a question when a person must choose>`", // a stop
		"Apply every `integration:` note. When two disagree, take the one that changes less", // notes
		"full check set once", "then run it once more", // the checks
		"Commit\n   `px(batch 2): integrate 2.1 2.2`", // the commit
		"write the batch report to /r/batches/2/report.md", "`STATUS: done` on its own line",
		"the checks with their durations", "the defaults the packages applied", "\"Next run\" list",
		"Leave the checkout clean and on `feat/px`",
		"Never: push",
		"RULES-BODY", "CHECKS-BODY", "LAYOUT-BODY", // the shared sections and the owners
		"This plan keeps no `PROGRESS.md`",
		"The whole plan is in `/r/plan`",
	} {
		if !strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
			t.Errorf("the integration prompt misses %q", want)
		}
	}
	if strings.ContainsAny(got, "{}") {
		t.Errorf("a placeholder is left:\n%s", got)
	}
	if strings.Contains(got, "TYPES-BODY") || strings.Contains(got, "FIRST-BODY") {
		t.Errorf("more than the shared sections:\n%s", got)
	}
	for _, ph := range []string{"{batch}", "{prefix}", "{packages}", "{report}"} {
		if !strings.Contains(BuiltinIntegrate(), ph) {
			t.Errorf("the built-in prompt does not use %s", ph)
		}
	}
}

func TestIntegrateExtra(t *testing.T) {
	extra := "ALWAYS-EXTRA\n\n## Batch 2 only\n\nTWO-ONLY\n\n## Batch 3 only (the last batch)\n\nTHREE-ONLY\n\n## Afterwards\n\nAFTER-ALL\n"
	store := memSource{name: "v2", files: map[string]string{"INTEGRATE_EXTRA.md": extra}}
	for batch, want := range map[int][]string{1: {"ALWAYS-EXTRA", "AFTER-ALL"}, 2: {"ALWAYS-EXTRA", "TWO-ONLY", "AFTER-ALL"},
		3: {"ALWAYS-EXTRA", "THREE-ONLY", "AFTER-ALL"}} {
		text, builtin, err := IntegratePrompt(store, batch)
		if err != nil || !builtin || !strings.HasPrefix(text, BuiltinIntegrate()) {
			t.Fatalf("batch %d: %v %v", batch, builtin, err)
		}
		var found []string
		for _, w := range []string{"ALWAYS-EXTRA", "TWO-ONLY", "THREE-ONLY", "AFTER-ALL"} {
			if strings.Contains(text, w) {
				found = append(found, w)
			}
		}
		if fmt.Sprint(found) != fmt.Sprint(want) {
			t.Errorf("batch %d got %v, want %v", batch, found, want)
		}
	}
	if got := ForBatch("```\n## Batch 9 only\n```\nX\n", 1); !strings.Contains(got, "Batch 9 only") {
		t.Errorf("a heading in a code fence is text: %q", got)
	}

	// The plan's own INTEGRATE.md replaces the built-in prompt and its extra, whole.
	store.files["INTEGRATE.md"] = "OWN {packages}\n"
	text, builtin, err := IntegratePrompt(store, 2)
	if err != nil || builtin || text != "OWN {packages}\n" {
		t.Errorf("%q %v %v", text, builtin, err)
	}
}
