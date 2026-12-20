package sched

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestDryRunUnusedReads (v2.20 SPEC U1): the dry run warns about a Reads entry inlined and never used in each
// of the project's last three runs, and not when only two runs inlined it.
func TestDryRunUnusedReads(t *testing.T) {
	for _, n := range []int{3, 2} {
		t.Run(fmt.Sprint(n, " runs"), func(t *testing.T) {
			w := newWorld(t, "1.1")
			impl := filepath.Join(w.root, planDir, "IMPLEMENTATION_PLAN.md")
			writeFile(t, impl, "# Plan\n\n### 1.1 Package 1.1\n\n- **Reads:** `internal/web/overview.go:1-20`\n\nDo it.\n")
			var hist strings.Builder
			for i := 0; i < n; i++ {
				line, err := json.Marshal(store.HistoryLine{RunSummary: core.RunSummary{ID: fmt.Sprint("old-", i),
					Project: filepath.Base(w.root), Prefix: "old", Started: time.Date(2026, 12, 1, i, 0, 0, 0, time.UTC)},
					Packages: []store.HistoryPkg{{ID: "1.1", InlinedUnused: []string{"internal/web/overview.go"}}}})
				if err != nil {
					t.Fatal(err)
				}
				hist.Write(line)
				hist.WriteString("\n")
			}
			if err := os.MkdirAll(w.store.home, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(w.store.home, "history.jsonl"), hist.String())
			o := w.opts()
			o.DryRun = true
			if _, err := Run(context.Background(), w.deps(), o); err != nil {
				t.Fatal(err)
			}
			msg := "warning: package 1.1: internal/web/overview.go was inlined and never used in the last 3 runs; name a line range or drop it\n"
			if got := strings.Contains(w.out.String(), msg); got != (n == 3) {
				t.Errorf("warned %v:\n%s", got, w.out.String())
			}
		})
	}
}
