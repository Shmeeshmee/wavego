package mcp

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// v2.20 SPEC U1: the plan check warns about a Reads entry inlined and never used in the project's last three
// runs that inlined it; not with two such runs, nor without a history.
func TestCheckPlanUnusedReads(t *testing.T) {
	head := "# prefix: sp\n# title: t\n# batch: 1.1 1.2\n# package\ttickets\ttitle\n"
	rows := "1.1\t-\ta\n1.2\t-\tb\n"
	impl := "# Plan\n\n### 1.1 One\n\n- **Reads:** `internal/web/overview.go:10-30`; `internal/x.go`\n\nDo.\n\n" +
		"### 1.2 Two\n\n- **Reads:** `internal/x.go`\n\nDo.\n"
	src := memSource{name: "p", files: map[string][]byte{"RUN.tsv": []byte(head + rows), "IMPLEMENTATION_PLAN.md": []byte(impl)}}
	var runs []store.HistoryLine
	for i := 0; i < 3; i++ {
		runs = append(runs, store.HistoryLine{RunSummary: core.RunSummary{ID: fmt.Sprint("r", i), Project: "proj",
			Started: time.Date(2026, 12, 1, i, 0, 0, 0, time.UTC)},
			Packages: []store.HistoryPkg{{ID: "1.1", InlinedUnused: []string{"internal/web/overview.go"}, InlinedUsed: []string{"internal/x.go"}}}})
	}
	want := "package 1.1: internal/web/overview.go was inlined and never used in the last 3 runs; name a line range or drop it"
	problems, warnings := CheckPlan(src, PlanHistory{Project: "proj", Repo: "/nonexistent/repo", Runs: runs})
	if len(problems) > 0 || strings.Join(warnings, "\n") != want {
		t.Errorf("3 runs: %v %q", problems, warnings)
	}
	if _, w := CheckPlan(src, PlanHistory{Project: "proj", Runs: runs[:2]}); len(w) != 0 {
		t.Errorf("2 runs: %q", w)
	}
	if _, w := CheckPlan(src, PlanHistory{Project: "other", Runs: runs}); len(w) != 0 {
		t.Errorf("another project: %q", w)
	}
	if _, w := CheckPlan(src); len(w) != 0 {
		t.Errorf("no history: %q", w)
	}
}
