package report_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// planEvents is a finished two-batch run of plan; batch 1 carries notes, finishing twice after a resume.
func planEvents(plan string, wiring ...string) []core.Event {
	return []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Plan: plan, Prefix: "sp", Feature: "feat/sp",
			Batches: [][]core.PackageID{{"1.1"}, {"2.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}}),
		ev(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111111111"}),
		ev(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true, Wiring: wiring}),
		ev(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true, Wiring: wiring}),
		ev(core.EvBatchStarted, 2, "", core.BatchStartedData{Packages: []core.PackageID{"2.1"}}),
		ev(core.EvPkgFinalized, 2, "2.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "2222222222"}),
		ev(core.EvBatchFinished, 2, "", core.BatchFinishedData{OK: true}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished}),
	}
}

// runDir is a run folder whose run.json says json.
func runDir(t *testing.T, json string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "run.json"), []byte(json), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestReportPlanLine: the "Plan:" line names a stored plan as such, and a repository plan, new or old, by its
// folder as before.
func TestReportPlanLine(t *testing.T) {
	for _, c := range []struct{ name, runJSON, plan, want string }{
		{"stored", `{"plan_dir":"","plan_kind":"store","plan_name":"demo"}`, "demo",
			"- Plan: stored plan demo, prefix sp, feature branch feat/sp\n"},
		{"repo", `{"plan_dir":"docs/demo","plan_kind":"repo","plan_name":"docs/demo"}`, "docs/demo",
			"- Plan: docs/demo, prefix sp, feature branch feat/sp\n"},
		{"older run", `{"plan_dir":"docs/demo"}`, "docs/demo",
			"- Plan: docs/demo, prefix sp, feature branch feat/sp\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := report.FromEvents("sp-1", runDir(t, c.runJSON), planEvents(c.plan))
			if md := v.Markdown(now); !strings.Contains(md, c.want) {
				t.Errorf("no %q in\n%s", c.want, md)
			}
		})
	}
}

// TestReportCarriedNotes: the notes carried between batches get their section, under the batch they came from
// and each once; a run without notes has no such section.
func TestReportCarriedNotes(t *testing.T) {
	dir := runDir(t, `{"plan_kind":"store","plan_name":"demo"}`)
	md := report.FromEvents("sp-1", dir, planEvents("demo", "1.1: wiring: call Register from main", "1.1: wiring: add the route")).Markdown(now)
	want := "\n## Notes carried between batches\n\nFrom batch 1:\n\n" +
		"- 1.1: wiring: call Register from main\n" +
		"- 1.1: wiring: add the route\n" +
		"\n## Totals per model\n"
	if !strings.Contains(md, want) {
		t.Errorf("no carried notes section:\n%s", md)
	}
	md = report.FromEvents("sp-1", dir, planEvents("demo")).Markdown(now)
	if strings.Contains(md, "Notes carried") {
		t.Errorf("a run without notes has the section:\n%s", md)
	}
}

// TestReportOfStoredPlanStaysInRunFolder: writing the report of a stored plan's run writes RUN-REPORT.md in the
// run folder and nothing else.
func TestReportOfStoredPlanStaysInRunFolder(t *testing.T) {
	dir := runDir(t, `{"plan_kind":"store","plan_name":"demo"}`)
	v := report.FromEvents("sp-1", dir, planEvents("demo", "1.1: wiring: x"))
	if _, err := v.WriteFile(now); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "RUN-REPORT.md,run.json" {
		t.Errorf("the run folder holds %v", names)
	}
}
