package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// writeModelPlan writes a plan folder whose RUN.tsv is tsv and returns its path.
func writeModelPlan(t *testing.T, tsv string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "v2.3")
	for n, s := range map[string]string{"RUN.tsv": tsv, "IMPLEMENTATION_PLAN.md": cliImpl} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// v2.3 SPEC §4: put compares a package's model with the plan's own "# model:".
func TestPlanPutModelWarnings(t *testing.T) {
	fakePlanEnv(t, newFakeStore())
	head := "# prefix: sp\n# title: a stored plan\n# model: claude-opus-5-5\n# effort: high\n# batch: 1.1\n# batch: 1.2\n" +
		"# package\ttickets\ttitle\tmodel\teffort\n"

	// Packages on the plan's own model, or with an empty model column: no warning.
	same := writeModelPlan(t, head+"1.1\t-\tone\tclaude-opus-5-5\thigh\n1.2\t-\ttwo\t\t\n")
	out, errOut, code := run(t, "plan", "put", same, "--name", "same")
	if code != 0 || strings.Contains(out, "warning") {
		t.Fatalf("same model: %d %s%s", code, out, errOut)
	}

	// A package on another model: one warning naming the package and both models.
	other := writeModelPlan(t, head+"1.1\t-\tone\t\t\n1.2\t-\ttwo\tclaude-sonnet-5-5\t\n")
	out, errOut, code = run(t, "plan", "put", other, "--name", "other")
	if code != 0 {
		t.Fatalf("other model: %d %s%s", code, out, errOut)
	}
	if n := strings.Count(out, "warning:"); n != 1 ||
		!strings.Contains(out, "warning: package 1.2 runs on the model claude-sonnet-5-5, not the plan's claude-opus-5-5") {
		t.Fatalf("other model warnings: %s", out)
	}
}

// v2.3 SPEC §3: wavego resume --unhold takes package ids, repeated or comma-separated; the release is by the cli.
func TestResumeUnholdFlag(t *testing.T) {
	var got resumeRequest
	old := startResume
	startResume = func(cmd *cobra.Command, r resumeRequest) error {
		got = r
		return nil
	}
	t.Cleanup(func() { startResume = old })
	if _, errOut, code := run(t, "resume", "x", "--unhold", "1.1,1.2", "--unhold", "all"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if strings.Join(got.Options.UnholdPkgs, " ") != "1.1 1.2 all" || got.Options.UnholdBy != "cli" {
		t.Fatalf("options %+v", got.Options)
	}
	if _, _, code := run(t, "resume", "x", "--unhold", "1.1", "--unhold-by", "chat"); code != 0 || got.Options.UnholdBy != "chat" {
		t.Fatalf("--unhold-by: %d %+v", code, got.Options)
	}
}
