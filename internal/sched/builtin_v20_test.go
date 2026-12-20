package sched

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestRepoPlanWithoutIntegrateRuns replaces the refusal of a repository plan without INTEGRATE.md (it was a
// step of TestPreconditions): the dry run says the prompt is built in, and the run integrates with it
// (v2.0 SPEC §2).
func TestRepoPlanWithoutIntegrateRuns(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	if err := os.Remove(filepath.Join(w.root, planDir, "INTEGRATE.md")); err != nil {
		t.Fatal(err)
	}
	o := w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if out := w.out.String(); !strings.Contains(out, "prompt built-in") || strings.Contains(out, "INTEGRATE.md") {
		t.Errorf("dry run output:\n%s", out)
	}
	if len(w.store.runs) != 0 {
		t.Fatal("the dry run created a run")
	}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if f := w.finished(t); f.Status != core.RunFinished {
		t.Errorf("finished %+v", f)
	}
	n := 0
	for _, s := range w.launc.specs {
		if s.Kind == core.KindIntegration {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d integration sessions, want one per batch", n)
	}
}
