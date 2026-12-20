package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) { Main(m) }

const smokeSession = "0b6a3c52-2d5e-4c1a-9f3e-6d1f0c9a7e21"

// lastResult returns the result line of a stream-json output.
func lastResult(t *testing.T, out string) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &m); err != nil || m["type"] != "result" {
		t.Fatalf("last line is not a result: %v %q", err, lines[len(lines)-1])
	}
	return m
}

func sessionArgs(model string) []string {
	return []string{"-p", "--permission-mode", "auto", "--permission-prompts", "none", "--output-format", "stream-json",
		"--verbose", "--model", model, "--effort", "medium", "--session-id", smokeSession, "--name", "wavego-smoke", "go"}
}

// TestSmokeFakeclaudeInWorktrees runs fakeclaude by hand for two packages and the integration of their batch.
func TestSmokeFakeclaudeInWorktrees(t *testing.T) {
	t.Parallel()
	h := New(t)
	if got := h.Git("branch", "--show-current"); got != Feature {
		t.Fatalf("main checkout on %q, want %q", got, Feature)
	}
	if _, err := os.Stat(filepath.Join(h.Repo, Plan, "RUN.tsv")); err != nil {
		t.Fatal(err)
	}
	h.Script("1.2", []Step{
		{"write": "b.txt", "text": "b\n"},
		{"tool": "Bash", "summary": "go test ./...", "ms": 5},
		{"commit": "e2e(1.2): add b"},
		{"report": "PACKAGE: 1.2\nSTATUS: done\n"},
	})
	for _, pkg := range Batches[0] {
		wt := h.Worktree(pkg)
		report := filepath.Join(h.Home, "reports", pkg+".md")
		out, code := h.Fake(wt, []string{"WAVEGO_PKG=" + pkg, "WAVEGO_REPORT=" + report}, sessionArgs("claude-opus-5-5")...)
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", pkg, code, h.Stderr)
		}
		if res := lastResult(t, out); !strings.Contains(res["result"].(string), "STATUS: done") || res["session_id"] != smokeSession {
			t.Errorf("%s: result %v", pkg, res)
		}
		if n := h.GitIn(wt, "rev-list", "--count", Feature+"..HEAD"); n != "1" {
			t.Errorf("%s: %s commits, want 1", pkg, n)
		}
		if _, err := os.Stat(report); err != nil {
			t.Errorf("%s: report: %v", pkg, err)
		}
	}
	out, code := h.Fake(h.Repo, []string{"WAVEGO_PKG=batch-1"}, sessionArgs("claude-sonnet-5")...)
	if code != 0 {
		t.Fatalf("integration: exit %d: %s", code, h.Stderr)
	}
	if res := lastResult(t, out); !strings.Contains(res["result"].(string), "STATUS: done") {
		t.Errorf("integration result %v", res)
	}
	if n := h.Git("rev-list", "--count", "--merges", Base+".."+Feature); n != "2" {
		t.Errorf("%s merges on the feature branch, want 2", n)
	}
	calls := h.Calls()
	if len(calls) != 3 {
		t.Fatalf("%d calls, want 3", len(calls))
	}
	if calls[0].Script != "1.1" || calls[1].Script != "1.2" || calls[2].Script != "integrate-1" || calls[2].Kind != "integration" {
		t.Errorf("scripts %q %q %q", calls[0].Script, calls[1].Script, calls[2].Script)
	}
	if calls[2].Model != "claude-sonnet-5" || calls[0].Effort != "medium" || calls[0].Env["WAVEGO_HOME"] != h.Home ||
		calls[0].Env["WAVEGO_CONFIG"] != h.ConfigPath() {
		t.Errorf("calls %+v", calls)
	}
}

// TestSmokeWavegoRuns checks the wavego binary starts with the harness environment.
func TestSmokeWavegoRuns(t *testing.T) {
	t.Parallel()
	h := New(t)
	out, code := h.Run("--help")
	if code != 0 || strings.TrimSpace(out) == "" {
		t.Errorf("wavego --help: exit %d, stdout %q, stderr %q", code, out, h.Stderr)
	}
}
