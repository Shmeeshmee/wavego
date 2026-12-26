package report

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// MergeStop is a batch whose integration failed and left a batch report (v2.32 SPEC S8).
type MergeStop struct {
	Batch  int
	For    string // the report's STOPPED FOR: sentence, "" without one
	Report string // the path of the batch report
}

// StoppedMerge is the failed integration of a run that left a batch report not saying STATUS: done, and
// whether there is one. runDir is the run folder.
func StoppedMerge(st core.RunState, runDir string) (MergeStop, bool) {
	if st.Kind == core.RunKindLand {
		return MergeStop{}, false
	}
	for _, b := range st.Batches {
		if b.Status != core.BatchFailed {
			continue
		}
		path := filepath.Join(runDir, "batches", fmt.Sprint(b.N), "report.md")
		t, ok := readText(path)
		if !ok || strings.TrimSpace(t) == "" || brief.Status(t) == "done" {
			continue
		}
		return MergeStop{Batch: b.N, For: brief.StoppedFor(t), Report: path}, true
	}
	return MergeStop{}, false
}

// Text says what the merge stopped for and where its report is; the sentence is left out when the run's reason
// already has it.
func (m MergeStop) Text(reason string) string {
	where := "batch report: " + m.Report
	if m.For == "" || strings.Contains(oneLineText(reason), m.For) {
		return fmt.Sprintf("The merge of batch %d stopped; %s", m.Batch, where)
	}
	return fmt.Sprintf("The merge of batch %d stopped for: %s (%s)", m.Batch, m.For, where)
}

// EndSentence ends s with a full stop unless it ends a sentence already.
func EndSentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "?") || strings.HasSuffix(s, "!") {
		return s
	}
	return s + "."
}
