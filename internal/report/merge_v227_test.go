package report_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// TestLandRowMethod (v2.27 SPEC M2): a merged pull request carries its land.merged method, and the report's
// table reads it ("merged (merge commit)"); one not merged has none.
func TestLandRowMethod(t *testing.T) {
	merged := core.NewEvent(core.EvLandMerged, core.LandMergedData{Number: 7, Method: "merge"})
	merged.Pkg = core.LandPkg(7)
	v := &report.View{ID: "land-1", PRURLs: map[int]string{},
		State: core.RunState{Kind: core.RunKindLand, Status: core.RunFinished, Batches: []core.BatchState{{N: 1, Packages: []core.PkgState{
			{ID: core.LandPkg(7), Status: core.PkgMerged, Reason: "merged with merge"},
			{ID: core.LandPkg(8), Status: core.PkgLeft, Reason: "the repository does not allow rebase merges; change land.merge_by_repo or the repository's settings"},
		}}}},
		Events: []core.Event{merged}}
	rows := v.LandRows()
	if len(rows) != 2 || rows[0].Method != "merge" || rows[1].Method != "" {
		t.Fatalf("rows %+v", rows)
	}
	md := v.Markdown(time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC))
	if !strings.Contains(md, "| merged (merge commit) | merged with merge |") ||
		!strings.Contains(md, "| left | the repository does not allow rebase merges; change land.merge_by_repo or the repository's settings |") {
		t.Fatalf("report:\n%s", md)
	}
}
