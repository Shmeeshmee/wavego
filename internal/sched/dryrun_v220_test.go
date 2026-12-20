package sched

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestDryRunTurns (v2.20 SPEC B1): the dry run prints each package's turn budget and warns about one over
// run.turn_too_big (85 turns from its column), not about one at it (60, estimated from the history).
func TestDryRunTurns(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	writeFile(t, filepath.Join(w.root, planDir, "RUN.tsv"), "# prefix: "+prefix+"\n# title: test plan\n"+
		"# model: claude-opus-5-5\n# type: feature\n# batch: 1.1 1.2\n"+
		"# package\ttickets\ttitle\tturns\n"+
		"1.1\t-\tPackage 1.1\t85\n"+
		"1.2\t-\tPackage 1.2\t-\n")
	// Six finished feature packages of 30 turns with tiny briefs: the estimate is 30 × 2.0 = 60.
	var pkgs []store.HistoryPkg
	for i := 0; i < 6; i++ {
		pkgs = append(pkgs, store.HistoryPkg{ID: core.PackageID(fmt.Sprintf("1.%d", i+1)), Verdict: core.PkgDone,
			Type: "feature", Turns: 30, BriefInlinedBytes: 10, Ended: time.Date(2026, 12, 1, i, 0, 0, 0, time.UTC)})
	}
	line, err := json.Marshal(store.HistoryLine{RunSummary: core.RunSummary{ID: "old-1", Project: filepath.Base(w.root),
		Prefix: "old"}, Packages: pkgs})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(w.store.home, "history.jsonl"), string(line)+"\n")
	o := w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	out := w.out.String()
	for _, want := range []string{
		"    package 1.1: about 85 turns (budget source: the turns column)\n",
		"    package 1.2: about 60 turns (budget source: 6 earlier feature packages)\n",
		"warning: package 1.1: about 85 turns (budget source: the turns column); split it so each part finishes in about 30\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "warning: package 1.2") {
		t.Errorf("warned about 60 turns:\n%s", out)
	}
}
