package wavego

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/startorder"
)

// examplePlan loads the RUN.tsv in the code block of the skill that has the line mark.
func examplePlan(t *testing.T, mark string) *core.Plan {
	t.Helper()
	for i, block := range strings.Split(string(Skill), "```") {
		if i%2 == 0 || !strings.Contains(block, mark) {
			continue
		}
		dir := t.TempDir()
		text := strings.TrimPrefix(block, "\n")
		if err := os.WriteFile(filepath.Join(dir, plan.RunFile), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := plan.Load(plan.Dir(dir))
		if err != nil {
			t.Fatalf("the skill's example does not load: %v\n%s", err, text)
		}
		return p
	}
	t.Fatalf("no code block of the skill has %q", mark)
	return nil
}

// TestSkillExamplePlan: the example RUN.tsv of the skill is a graph plan that loads, follows the skill's own
// rules and gives no warning (v2.33 SPEC G1).
func TestSkillExamplePlan(t *testing.T) {
	p := examplePlan(t, "# merge-check:")
	if !p.Graph || p.MergeCheck != "make check" || p.Prefix != "demo" {
		t.Errorf("graph %v, merge check %q, prefix %q", p.Graph, p.MergeCheck, p.Prefix)
	}
	last, ok := p.Package("2.1")
	if !ok || len(last.After) != 2 || !last.Hold {
		t.Errorf("2.1: %+v", last)
	}
	o, err := startorder.Of(p, nil, "example-app", nil, time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if o.AtOnce < 2 {
		t.Errorf("at most %d package at once; the example should show packages that run together", o.AtOnce)
	}
	if w := append(plan.Warnings(p), o.Warnings()...); len(w) > 0 {
		t.Errorf("warnings: %q", w)
	}
}

// TestSkillPlansGraphs: the skill says how to plan a graph and what wavego needs for it.
func TestSkillPlansGraphs(t *testing.T) {
	text := strings.Join(strings.Fields(string(Skill)), " ") // a phrase may wrap
	for _, want := range []string{"**Write new plans as graphs**", "Never \"the batch before\"", "**Contracts first, and small**",
		"**Split what holds up many.**", "**No two packages that can run together own the same file**",
		"**Always a `# merge-check:`.**", "- `after`: ", "- `merge-check`: ", "\"- Integration: `wavego check -- make check-full`\"",
		"`waits_on`", "`join-1`"} {
		if !strings.Contains(text, want) {
			t.Errorf("the skill does not say %q", want)
		}
	}
}
