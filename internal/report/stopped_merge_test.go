package report_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// TestReportSaysWhatTheMergeStoppedFor: the run report's head has the batch report's STOPPED FOR sentence and
// its path; the sentence once when the run's reason has it; nothing once the batch is integrated.
func TestReportSaysWhatTheMergeStoppedFor(t *testing.T) {
	const q = "Should api.go keep the name of 1.1 or of 1.2?"
	run := func(reason string, more ...core.Event) []core.Event {
		return append([]core.Event{
			ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "ms", Batches: [][]core.PackageID{{"1.1"}}}),
			ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}}),
			ev(core.EvIntegrationStarted, 1, core.IntegrationPkg(1), core.IntegrationStartedData{PreHead: "aaaa"}),
			ev(core.EvIntegrationFinished, 1, core.IntegrationPkg(1), core.IntegrationFinishedData{Stage: core.StageReport, Reason: reason}),
			ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "the integration of batch 1 failed: " + reason}),
		}, more...)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "batches", "1", "report.md")
	head := func(events []core.Event) string {
		h, _, _ := strings.Cut(report.FromEvents("ms-20261205-090000", dir, events).Markdown(now), "\n## ")
		return h
	}
	if h := head(run("it failed")); strings.Contains(h, "The merge of batch") {
		t.Errorf("no batch report, yet:\n%s", h)
	}
	writeFile(t, path, "STATUS: stopped\nSTOPPED FOR: "+q+"\n")
	if h := head(run("it failed")); !strings.Contains(h, "- The merge of batch 1 stopped for: "+q+" (batch report: "+path+")\n") {
		t.Errorf("the head misses the sentence:\n%s", h)
	}
	if h := head(run(q)); strings.Count(h, q) != 1 || !strings.Contains(h, "- The merge of batch 1 stopped; batch report: "+path+"\n") {
		t.Errorf("the sentence once and the path:\n%s", h)
	}
	done := ev(core.EvIntegrationFinished, 1, core.IntegrationPkg(1), core.IntegrationFinishedData{OK: true, Head: "bbbb"})
	batch := ev(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true})
	if h := head(run(q, done, batch)); strings.Contains(h, "The merge of batch") {
		t.Errorf("integrated, yet:\n%s", h)
	}
}
