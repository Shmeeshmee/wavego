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
	Join   int    // a graph run: the join session that failed; 0: its finishing session, or a run with batches
	Graph  bool   // a graph run (v2.33)
	For    string // the report's STOPPED FOR: sentence, "" without one
	Report string // the path of the batch report
}

// StoppedMerge is the failed integration of a run that left a batch report not saying STATUS: done, and
// whether there is one. runDir is the run folder.
func StoppedMerge(st core.RunState, runDir string) (MergeStop, bool) {
	if st.Kind == core.RunKindLand {
		return MergeStop{}, false
	}
	if j, failed := lastJoinFailed(st); failed {
		path := filepath.Join(core.JoinDir(runDir, j.K), "report.md")
		t, ok := readText(path)
		if !ok || strings.TrimSpace(t) == "" || brief.Status(t) == "done" {
			return MergeStop{}, false
		}
		return MergeStop{Batch: 1, Join: j.K, Graph: true, For: brief.StoppedFor(t), Report: path}, true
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
		return MergeStop{Batch: b.N, Graph: st.Graph != nil, For: brief.StoppedFor(t), Report: path}, true
	}
	return MergeStop{}, false
}

// Text says what the merge stopped for and where its report is; the sentence is left out when the run's reason
// already has it.
func (m MergeStop) Text(reason string) string {
	what, where := fmt.Sprintf("The merge of batch %d", m.Batch), "batch report: "+m.Report
	switch {
	case m.Join > 0:
		what, where = fmt.Sprintf("Join %d", m.Join), "its report: "+m.Report
	case m.Graph:
		what = "The finishing session"
	}
	if m.For == "" || strings.Contains(oneLineText(reason), m.For) {
		return fmt.Sprintf("%s stopped; %s", what, where)
	}
	return fmt.Sprintf("%s stopped for: %s (%s)", what, m.For, where)
}

// EndSentence ends s with a full stop unless it ends a sentence already.
func EndSentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "?") || strings.HasSuffix(s, "!") {
		return s
	}
	return s + "."
}
