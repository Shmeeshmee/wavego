package sched

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// dryRunGraphPlan is the dry run of a graph plan with the header lines head and rows "id\ttitle\thold\tafter".
func dryRunGraphPlan(t *testing.T, head, rows string) string {
	t.Helper()
	w := newWorld(t, "0.1 1.1 1.2 2.1")
	writeFile(t, filepath.Join(w.root, planDir, "RUN.tsv"),
		"# prefix: "+prefix+"\n# title: test plan\n"+head+"# package\ttitle\thold\tafter\n"+rows)
	o := w.opts()
	o.DryRun, o.Max = true, 2
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	return w.out.String()
}

// TestDryRunGraph (v2.33 SPEC G5): a diamond's start order, scores, longest chain and time, and no batches.
func TestDryRunGraph(t *testing.T) {
	out := dryRunGraphPlan(t, "# merge-check: make check\n", "0.1\tA\t\t-\n1.1\tB\t\t0.1\n1.2\tC\thold\t0.1\n2.1\tD\t\t1.1 1.2\n")
	for _, want := range []string{
		"\npackages: 0.1 1.1 1.2 2.1\n",
		"; on hold: neither it nor what waits on it starts\n",
		"  finishing session in ",
		"\nstart order with at most 2 session(s) at once, the highest score first:\n" +
			"  0.1      at 0m, score 30m, estimate 10m\n" +
			"  1.1      at 10m, score 20m, estimate 10m, after 0.1\n" +
			"  1.2      at 10m, score 20m, estimate 10m, after 0.1\n" +
			"  2.1      at 20m, score 10m, estimate 10m, after 1.1 1.2\n" +
			"longest chain: 0.1 > 1.1 > 2.1, 30m\n" +
			"at most 2 package(s) can run at once\n" +
			"time with 2 session(s) at once: 30m, without the merges\n" +
			"too few past packages to estimate from: every package counts as 10m\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"batch 1", "merge-check", "already waits on"} {
		if strings.Contains(out, not) {
			t.Errorf("dry run has %q:\n%s", not, out)
		}
	}
}

func TestDryRunGraphWarnings(t *testing.T) {
	out := dryRunGraphPlan(t, "", "0.1\tA\t\t-\n1.1\tB\t\t0.1\n1.2\tC\t\t0.1\n2.1\tD\t\t0.1 1.1\n")
	for _, want := range []string{"\nwarning: no \"# merge-check:\" line",
		"\nwarning: package 2.1 is after 0.1, which 1.1 already waits on; remove 0.1 from its after column\n"} {
		if strings.Count(out, want) != 1 {
			t.Errorf("dry run lacks one %q:\n%s", want, out)
		}
	}
}

// A plan with batches has none of it.
func TestDryRunBatchesNoGraph(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	o := w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	out := w.out.String()
	if !strings.Contains(out, "\nbatch 1: 1.1 1.2\n") || !strings.Contains(out, "  integration in ") ||
		strings.Contains(out, "start order") || strings.Contains(out, "longest chain") {
		t.Errorf("dry run:\n%s", out)
	}
}
