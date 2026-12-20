package brief

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func triageInput(n int, logLines, lineBytes int) TriageInput {
	in := TriageInput{Run: "demo-20261208-120000", Status: "stopped", Repo: "/home/user/example-app",
		BriefPath: "/home/user/runs/demo/triage-brief.md", OutPath: "/home/user/runs/demo/triage.md",
		MaxTurns: 25, Timeout: 10 * time.Minute, Summary: "- Run: demo-20261208-120000, stopped (1.2 failed)\n"}
	for i := 1; i <= n; i++ {
		var log strings.Builder
		for l := 0; l < logLines; l++ {
			fmt.Fprintf(&log, "line %d of 1.%d %s\n", l, i, strings.Repeat("x", lineBytes))
		}
		in.Packages = append(in.Packages, TriagePackage{ID: core.PackageID(fmt.Sprintf("1.%d", i)), Status: "failed",
			FailedAt: "verify: go test failed", Report: "PACKAGE: 1." + fmt.Sprint(i) + "\nSTATUS: stopped\n" + strings.Repeat("report text\n", 2000),
			Log: log.String(), CheckName: "go test", Check: strings.Repeat("check output\n", 5000) + "--- FAIL: TestLast\n",
			Section: "### 1." + fmt.Sprint(i) + " Title\n\nDo it.\n" + strings.Repeat("plan text\n", 3000)})
	}
	return in
}

// TestTriageBriefParts: the rules (read only, the form), the summary and each package's parts.
func TestTriageBriefParts(t *testing.T) {
	out, err := Triage(triageInput(1, 10, 5))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Triage brief: run demo-20261208-120000", "you may only read", "Read, Grep, Glob",
		"at most 25 turns and 10 minutes", "## Cause", "## Kind", "plan error, code error, flaky test, environment, memory, rate limit, unknown",
		"## Next step", "## Confidence", "/home/user/runs/demo/triage.md", "# The run's summary", "stopped (1.2 failed)",
		"## Package 1.1 (failed, at verify: go test failed)", "### Report", "PACKAGE: 1.1", "### Log, the last 200 lines",
		"line 9 of 1.1", "### Failing check `go test`", "--- FAIL: TestLast", "### Its section of the plan", "Do it."} {
		if !strings.Contains(out.Brief, want) {
			t.Errorf("brief lacks %q", want)
		}
	}
	if !strings.Contains(out.Prompt, "/home/user/runs/demo/triage-brief.md") || out.Bytes != len(out.Brief) {
		t.Errorf("prompt %q, bytes %d", out.Prompt, out.Bytes)
	}
}

// TestTriageBriefStaysUnder60KB: long logs, reports, checks and sections are cut, the logs to their last 200
// lines first; past what fits, the packages are named instead.
func TestTriageBriefStaysUnder60KB(t *testing.T) {
	for _, n := range []int{1, 3, 12, 40} {
		out, err := Triage(triageInput(n, 5000, 300))
		if err != nil {
			t.Fatal(err)
		}
		if out.Bytes >= MaxTriageBytes {
			t.Fatalf("%d packages: %d bytes, want under %d", n, out.Bytes, MaxTriageBytes)
		}
		if !strings.Contains(out.Brief, "line 4999 of 1.1") || strings.Contains(out.Brief, "line 4799 of 1.1 ") {
			t.Errorf("%d packages: the log is not its last lines", n)
		}
		for _, want := range []string{"bytes of the log are cut", "--- FAIL: TestLast", "bytes are cut"} {
			if !strings.Contains(out.Brief, want) {
				t.Errorf("%d packages: brief lacks %q", n, want)
			}
		}
		if n == 40 && !strings.Contains(out.Brief, "more did not finish and are left out") {
			t.Errorf("40 packages: the left-out ones are not named")
		}
	}
}

func TestTriageBriefNoPackagesAndBadInput(t *testing.T) {
	in := triageInput(0, 0, 0)
	out, err := Triage(in)
	if err != nil || !strings.Contains(out.Brief, "None: every package finished") {
		t.Fatalf("%v\n%s", err, out.Brief)
	}
	in.Repo = "relative"
	if _, err := Triage(in); err == nil {
		t.Fatal("a relative checkout must be refused")
	}
	in = triageInput(0, 0, 0)
	in.Run = ""
	if _, err := Triage(in); err == nil {
		t.Fatal("no run id must be refused")
	}
}
