package e2e

// The end-to-end tests of v1.9 (docs/v1.9/SPEC.md §2, §4, §5): a plan kept in wavego's plan store, outside the
// repository, put with `wavego plan put` or wave_plan and run by name; a put with an error stores nothing; a
// repository plan runs with --prepare as before.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	storedName = "demo"                                         // the stored plan's name
	wiringNote = "wiring: e2e note for the last batch from 1.1" // a wiring: line of 1.1's report
)

// builtinMark is a sentence only the built-in integration prompt has (internal/brief/integrate.md).
const builtinMark = "Do not apply `wiring:` notes: wavego carries them to the briefs of the last batch."

// storedPlanFiles is the harness plan as a stored plan: no INTEGRATE.md (the built-in prompt runs) and no
// PROGRESS.md (a stored plan keeps none).
func storedPlanFiles() map[string]string {
	files := planFiles(Batches)
	delete(files, "INTEGRATE.md")
	delete(files, "PROGRESS.md")
	return files
}

// noPlanInRepo puts the main checkout on the base branch with no plan folder and no feature branch: the
// repository of a chat that keeps its plans in the store.
func noPlanInRepo(h *Harness) {
	h.T.Helper()
	h.Git("checkout", "-q", Base)
	h.Git("branch", "-q", "-D", Feature)
	h.Git("rm", "-r", "-q", Plan)
	h.Git("commit", "-q", "-m", "e2e: no plan in the repository")
}

// writePlanFolder writes files into a folder outside the repository and returns it.
func writePlanFolder(h *Harness, name string, files map[string]string) string {
	h.T.Helper()
	dir := filepath.Join(h.Root, "plans", name)
	for n, text := range files {
		h.write(filepath.Join(dir, n), text)
	}
	return dir
}

// wiringScripts makes 1.1 report a wiring: note for the last batch, and keeps the session files (briefs
// among them) after the run so the test can read the briefs.
func wiringScripts(h *Harness) {
	h.EditConfig("[notify]\n", "[purge]\ntranscripts = \"keep\"\n\n[notify]\n")
	h.Script("1.1", []Step{
		{"write": "fake/1.1.txt", "text": "change for 1.1\n"},
		{"commit": Prefix + "(1.1): change"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n" + wiringNote + "\n"},
	})
}

var (
	pkgCommit   = regexp.MustCompile(`^` + Prefix + `\(\d+\.\d+\): `)
	mergeCommit = regexp.MustCompile(`^Merge branch 'wt/` + Prefix + `/\d+\.\d+'`)
)

// assertStoredRun checks a finished run of the stored plan: only package and integration commits on the
// feature branch, no plan file in any of them, the built-in integration prompt, the wiring note in the last
// batch's brief only, and the plan in the run folder.
func assertStoredRun(t *testing.T, h *Harness) {
	t.Helper()
	assertFinished(t, h)
	for _, s := range strings.Split(h.Git("log", "--format=%s", Base+".."+Feature), "\n") {
		if !pkgCommit.MatchString(s) && !mergeCommit.MatchString(s) {
			t.Errorf("commit %q on %s is neither a package commit nor an integration merge", s, Feature)
		}
	}
	for _, f := range strings.Split(h.Git("log", "--name-only", "--format=", Base+".."+Feature), "\n") {
		if f = strings.TrimSpace(f); f != "" && !strings.HasPrefix(f, "fake/") {
			t.Errorf("a commit on %s holds %s: nothing of a stored plan goes into a commit", Feature, f)
		}
	}
	if _, err := os.Stat(filepath.Join(h.Repo, "docs")); err == nil {
		t.Errorf("the checkout has a docs folder: nothing of a stored plan is written into a checkout")
	}

	for _, n := range []string{"integrate-1", "integrate-2"} {
		calls := callsOf(h, n)
		if len(calls) != 1 || !strings.Contains(calls[0].Prompt, builtinMark) {
			t.Errorf("%s: %d call(s); want one with the built-in integration prompt", n, len(calls))
		}
	}

	dir := onlyRun(t, h)
	last, err := os.ReadFile(filepath.Join(dir, "packages", "2.1", "brief.md"))
	if err != nil || !strings.Contains(string(last), "1.1") || !strings.Contains(string(last), wiringNote) {
		t.Errorf("the brief of 2.1 does not carry the wiring note of 1.1 (%v):\n%s", err, last)
	}
	if first, err := os.ReadFile(filepath.Join(dir, "packages", "1.2", "brief.md")); err != nil || strings.Contains(string(first), wiringNote) {
		t.Errorf("the brief of 1.2 (first batch) has the wiring note or cannot be read: %v", err)
	}
	if c := callsOf(h, "2.1"); len(c) != 1 || c[0].Env["WAVEGO_PLAN_DIR"] != filepath.Join(dir, "plan") {
		t.Errorf("2.1 calls %+v: want one with WAVEGO_PLAN_DIR set to the run's plan copy", c)
	}
	for name, text := range storedPlanFiles() {
		b, err := os.ReadFile(filepath.Join(dir, "plan", name))
		if err != nil || string(b) != text {
			t.Errorf("the run folder's plan copy of %s: %v", name, err)
		}
	}
}

// TestE2EStoredPlanRun: `wavego plan put` of a two-batch plan with no INTEGRATE.md, then `wavego run <name>
// --all` from the base branch: it finishes with nothing of the plan in the repository (v1.9 N1, N2, N4, N6, N7).
func TestE2EStoredPlanRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	wiringScripts(h)
	folder := writePlanFolder(h, "e2e-plan", storedPlanFiles())

	out := mustRun(t, h, 0, "plan", "put", folder, "--name", storedName)
	if !strings.Contains(out, "stored plan "+storedName) || !strings.Contains(out, "3 package(s) in 2 batch(es)") {
		t.Errorf("plan put said:\n%s", out)
	}
	if st := h.Git("status", "--porcelain"); st != "" {
		t.Fatalf("plan put wrote into the checkout:\n%s", st)
	}
	if out := mustRun(t, h, 0, "plan", "list"); !strings.Contains(out, storedName) || !strings.Contains(out, "never run") {
		t.Errorf("plan list before the run:\n%s", out)
	}

	mustRun(t, h, 0, "run", storedName, "--all")
	assertStoredRun(t, h)
	md, err := os.ReadFile(filepath.Join(onlyRun(t, h), "RUN-REPORT.md"))
	if err != nil || !strings.Contains(string(md), wiringNote) {
		t.Errorf("the run report does not list the carried note (%v):\n%s", err, md)
	}
	if out := mustRun(t, h, 0, "plan", "list"); !strings.Contains(out, "last run") {
		t.Errorf("plan list after the run names no last run:\n%s", out)
	}
	// doctor exits 1 here whatever the store holds: fakeclaude has no --help, so its flags line fails.
	if out, _ := h.Run("doctor"); !strings.Contains(out, "1 stored plan(s)") || !strings.Contains(out, storedName+" (3 package(s), last run") {
		t.Errorf("doctor does not show the stored plan and its last run:\n%s", out)
	}
}

// TestE2EStoredPlanThroughMCP: the same plan submitted with wave_plan and started with wave_start, as a chat
// does with no terminal (v1.9 SPEC §5).
func TestE2EStoredPlanThroughMCP(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	wiringScripts(h)
	mustRun(t, h, 0, "allow")
	mcp := startMCP(t, h)

	var put struct {
		Stored   bool       `json:"stored"`
		Packages int        `json:"packages"`
		Batches  [][]string `json:"batches"`
	}
	out := mcp.tool("wave_plan", map[string]any{"action": "put", "repo": h.Repo, "name": storedName, "files": storedPlanFiles()})
	if err := json.Unmarshal([]byte(out), &put); err != nil || !put.Stored || put.Packages != 3 || len(put.Batches) != 2 {
		t.Fatalf("wave_plan put answered %s (%v)", out, err)
	}
	if out := mcp.tool("wave_plan", map[string]any{"action": "list", "repo": h.Repo}); !strings.Contains(out, storedName) {
		t.Errorf("wave_plan list does not list %s:\n%s", storedName, out)
	}
	if st := h.Git("status", "--porcelain"); st != "" {
		t.Fatalf("wave_plan put wrote into the checkout:\n%s", st)
	}

	out = mcp.tool("wave_start", map[string]any{"repo": h.Repo, "plan": storedName})
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil || res["run"] == "" || res["run"] == nil {
		t.Fatalf("wave_start answered %q: %v", out, err)
	}
	waitFor(t, h, "the run to finish", finishedRuns(1))
	// The detached supervisor still writes after run.finished; the temporary home goes only once it exits.
	waitSupervisorExit(t, h.Home, time.Now().Add(runWait))
	assertStoredRun(t, h)
}

// TestE2EStoredPlanPutErrorStoresNothing: a plan with errors is refused whole, by `wavego plan put` and by
// wave_plan, with every error in one answer; nothing is stored and nothing is written into the checkout.
func TestE2EStoredPlanPutErrorStoresNothing(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	files := storedPlanFiles()
	files["RUN.tsv"] = strings.Replace(files["RUN.tsv"], "# batch: 2.1\n", "# batch: 2.1 2.9\n", 1)
	folder := writePlanFolder(h, "bad-plan", files)

	out, code := h.Run("plan", "put", folder, "--name", storedName)
	if code == 0 || !strings.Contains(out, "was not stored") || !strings.Contains(out+h.Stderr, "2.9") {
		t.Errorf("plan put of a bad plan: exit %d\nstdout:\n%s\nstderr:\n%s", code, out, h.Stderr)
	}

	mustRun(t, h, 0, "allow")
	mcp := startMCP(t, h)
	files = storedPlanFiles()
	files["../escape.md"] = "outside\n"
	files["IMPLEMENTATION_PLAN.md"] = strings.Replace(files["IMPLEMENTATION_PLAN.md"], "### 2.1 Package 2.1", "### 9.9 Other", 1)
	out = mcp.tool("wave_plan", map[string]any{"action": "put", "repo": h.Repo, "name": storedName, "files": files})
	var put struct {
		Stored   bool `json:"stored"`
		Problems []struct {
			File, Message string
		} `json:"problems"`
	}
	if err := json.Unmarshal([]byte(out), &put); err != nil || put.Stored || len(put.Problems) == 0 {
		t.Errorf("wave_plan put of a bad plan answered %s (%v)", out, err)
	}

	if out := mustRun(t, h, 0, "plan", "list"); !strings.Contains(out, "no plan is stored") {
		t.Errorf("plan list after two refused puts:\n%s", out)
	}
	dirs, _ := filepath.Glob(filepath.Join(h.Home, "projects", "*", "plans", "*"))
	for _, d := range dirs {
		if base := filepath.Base(d); !strings.HasPrefix(base, ".") {
			t.Errorf("a refused put left %s in the store", d)
		}
	}
	if st := h.Git("status", "--porcelain"); st != "" {
		t.Errorf("a refused put wrote into the checkout:\n%s", st)
	}
	if len(runDirs(h)) != 0 {
		t.Errorf("a refused put started a run")
	}
}

// TestE2ERepoPlanPrepareBesideStored: with a stored plan in the project, a repository plan still runs with
// --prepare exactly as before: the plan committed alone on the feature branch and its own INTEGRATE.md given
// to the integration (v1.9 N3).
func TestE2ERepoPlanPrepareBesideStored(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	other := writePlanFolder(h, "other", storedPlanFiles())
	mustRun(t, h, 0, "plan", "put", other, "--name", storedName)
	unplanned(h)

	mustRun(t, h, 0, "run", Plan, "--all", "--prepare")
	assertPrepared(t, h)
	for _, n := range []string{"integrate-1", "integrate-2"} {
		calls := callsOf(h, n)
		if len(calls) != 1 || !strings.Contains(calls[0].Prompt, "Merge the batch's wt/ branches with --no-ff") ||
			strings.Contains(calls[0].Prompt, builtinMark) {
			t.Errorf("%s: %d call(s); want one with the plan's own INTEGRATE.md", n, len(calls))
		}
	}
	if _, err := os.Stat(filepath.Join(onlyRun(t, h), "plan", "RUN.tsv")); err != nil {
		t.Errorf("the run folder holds no copy of the repository plan: %v", err)
	}
}
