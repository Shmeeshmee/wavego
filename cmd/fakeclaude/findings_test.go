package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testSession runs fakeclaude as a test session (v2.23) does: in a detached worktree, with WAVEGO_PKG the
// area's package and WAVEGO_FINDINGS and WAVEGO_REPORT in the run's package folder.
func testSession(t *testing.T, f *fixture, pkg string) (result, string, string) {
	t.Helper()
	wt := filepath.Join(f.root, "repo-test-"+pkg)
	gitT(t, f.main, f.env, "worktree", "add", "-q", "--detach", wt, "HEAD")
	dir := filepath.Join(f.root, "store", pkg)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	findings := filepath.Join(dir, "findings.json")
	r := f.run(wt, []string{"WAVEGO_PKG=" + pkg, "WAVEGO_FINDINGS=" + findings, "WAVEGO_REPORT=" + filepath.Join(dir, "report.md")},
		streamArgs("--name", "wavego-test-"+pkg)...)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if st := gitT(t, wt, f.env, "status", "--porcelain"); st != "" {
		t.Errorf("the test session changed its worktree: %s", st)
	}
	return r, wt, findings
}

// TestTestSessionDefault: a test session with no script writes an empty findings.json and reports done, and
// commits nothing.
func TestTestSessionDefault(t *testing.T) {
	f := newFixture(t)
	r, wt, findings := testSession(t, f, "users-api")
	b, err := os.ReadFile(findings)
	if err != nil || strings.TrimSpace(string(b)) != "[]" {
		t.Errorf("findings.json %q (%v), want []", b, err)
	}
	if head, base := gitT(t, wt, f.env, "rev-parse", "HEAD"), gitT(t, f.main, f.env, "rev-parse", "HEAD"); head != base {
		t.Errorf("the test session committed")
	}
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(findings), "report.md")); err != nil || !strings.Contains(string(b), "STATUS: done") {
		t.Errorf("report %q (%v)", b, err)
	}
	checkShape(t, r.lines)
}

// TestFindingsStep: the findings step writes its evidence files next to findings.json and the findings in it.
func TestFindingsStep(t *testing.T) {
	f := newFixture(t)
	f.script("checkout.json", `[{"findings": [{"title": "Total is wrong", "area": "Checkout", "severity": "high",
		"steps": ["add two items"], "expected": "20", "actual": "10", "evidence": ["logs/api.log", "cart.png"]}],
		"files": {"logs/api.log": "GET /cart 500\n", "cart.png": "png"}},
		{"report": "PACKAGE: checkout\nSTATUS: done\n"}]`)
	_, _, findings := testSession(t, f, "checkout")
	var got []map[string]any
	b, err := os.ReadFile(findings)
	if err == nil {
		err = json.Unmarshal(b, &got)
	}
	if err != nil || len(got) != 1 || got[0]["title"] != "Total is wrong" || got[0]["severity"] != "high" {
		t.Fatalf("findings.json %s (%v)", b, err)
	}
	for name, want := range map[string]string{"logs/api.log": "GET /cart 500\n", "cart.png": "png"} {
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(findings), name)); err != nil || string(b) != want {
			t.Errorf("%s: %q (%v), want %q", name, b, err, want)
		}
	}
}

// TestFindingsStepRefused: outside a test session, or with an evidence path out of the folder, the step fails.
func TestFindingsStepRefused(t *testing.T) {
	f := newFixture(t)
	wt := f.worktree("1.1")
	f.script("1.1.json", `[{"findings": []}]`)
	if r := f.run(wt, nil, streamArgs()...); r.code != 2 || !strings.Contains(r.stderr, "WAVEGO_FINDINGS") {
		t.Errorf("without WAVEGO_FINDINGS: exit %d %q, want 2", r.code, r.stderr)
	}
	f.script("1.1.json", `[{"findings": [], "files": {"../out.txt": "x"}}]`)
	env := []string{"WAVEGO_FINDINGS=" + filepath.Join(f.root, "store", "findings.json")}
	if r := f.run(wt, env, streamArgs()...); r.code != 2 || !strings.Contains(r.stderr, "not a path inside") {
		t.Errorf("with ../out.txt: exit %d %q, want 2", r.code, r.stderr)
	}
}
