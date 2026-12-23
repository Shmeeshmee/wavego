package sched

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestDryRunTypesAndModels: the dry run prints the model, effort and type of each package, and a line for each
// package whose model is not the plan's default.
func TestDryRunTypesAndModels(t *testing.T) {
	w := newWorld(t, "1.1 1.2", "2.1")
	writeFile(t, filepath.Join(w.root, planDir, "RUN.tsv"), "# prefix: "+prefix+"\n# title: test plan\n"+
		"# model: claude-opus-5-5\n# type: feature\n# batch: 1.1 1.2\n# batch: 2.1\n"+
		"# package\ttickets\ttitle\thold\tmodel\teffort\ttype\n"+
		"1.1\t-\tPackage 1.1\t\t-\t-\tcontracts\n"+
		"1.2\t-\tPackage 1.2\t\tclaude-sonnet-5-5\tlow\tdocs\n"+
		"2.1\t-\tPackage 2.1\t\t-\thigh\t-\n")
	o := w.opts()
	o.DryRun = true
	if id, err := Run(context.Background(), w.deps(), o); err != nil || id != "" {
		t.Fatalf("dry run: %q %v", id, err)
	}
	out := w.out.String()
	for _, want := range []string{
		"1.1      model claude-opus-5-5 (plan), effort medium, type contracts\n",
		"1.2      model claude-sonnet-5-5 (row), effort low, type docs\n",
		"2.1      model claude-opus-5-5 (plan), effort high, type feature\n",
		"1 package(s) off the plan's default model (claude-opus-5-5):\n  1.2      model claude-sonnet-5-5 instead of claude-opus-5-5 (type docs)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "instead of") != 1 {
		t.Errorf("one line per package off the default:\n%s", out)
	}
}

// TestDryRunAllOnDefault: a plan without types or models of its own says every package is on the default and
// prints each package's type as none.
func TestDryRunAllOnDefault(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	o := w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	out := w.out.String()
	if !strings.Contains(out, "1.1      model claude-opus-5-5 (machine), effort medium, type none\n") ||
		!strings.Contains(out, "every package runs on the plan's default model (claude-opus-5-5)\n") || strings.Contains(out, "instead of") {
		t.Errorf("dry run output:\n%s", out)
	}
}
