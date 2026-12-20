package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/budget"
)

// v2.20 SPEC B1: a plan check lists each package's turn budget and warns about one over run.turn_too_big
// (85 turns), not about one at it (60).
func TestCheckPlanTurns(t *testing.T) {
	head := "# prefix: sp\n# title: t\n# batch: 1.1 1.2 1.3\n# package\ttickets\ttitle\ttype\tturns\n"
	rows := "1.1\t-\ta\tfeature\t85\n1.2\t-\tb\tfeature\t60\n1.3\t-\tc\tfeature\t-\n"
	impl := "# Plan\n\n### 1.1 One\n\nDo.\n\n### 1.2 Two\n\nDo.\n\n### 1.3 Three\n\nDo.\n"
	src := memSource{name: "p", files: map[string][]byte{"RUN.tsv": []byte(head + rows), "IMPLEMENTATION_PLAN.md": []byte(impl)}}

	// Without a history the check is as before: no turn warnings.
	if problems, warnings := CheckPlan(src); len(problems) > 0 || len(warnings) != 0 {
		t.Fatalf("no history: %v %v", problems, warnings)
	}

	var hist []budget.Sample
	for i := 0; i < 12; i++ {
		hist = append(hist, budget.Sample{Project: "proj", Type: "feature", Turns: 40, BriefBytes: 1000,
			At: time.Date(2026, 12, 1, i, 0, 0, 0, time.UTC)})
	}
	problems, warnings, turns := checkPlan(src, &PlanHistory{Project: "proj", Repo: "/nonexistent/repo", Samples: hist})
	if len(problems) > 0 {
		t.Fatalf("problems %v", problems)
	}
	wantTurns := []string{
		"package 1.1: about 85 turns (budget source: the turns column)",
		"package 1.2: about 60 turns (budget source: the turns column)",
		// 40 × the brief over 1000 bytes, clamped to 2.0.
		"package 1.3: about 80 turns (budget source: 12 earlier feature packages)",
	}
	if strings.Join(turns, "\n") != strings.Join(wantTurns, "\n") {
		t.Errorf("turns %q", turns)
	}
	wantWarn := []string{
		"package 1.1: about 85 turns (budget source: the turns column); split it so each part finishes in about 40",
		"package 1.3: about 80 turns (budget source: 12 earlier feature packages); split it so each part finishes in about 40",
	}
	if strings.Join(warnings, "\n") != strings.Join(wantWarn, "\n") {
		t.Errorf("warnings %q", warnings)
	}
	// The same through CheckPlan with its history argument; run.turn_too_big raised past 85 silences them.
	if _, w := CheckPlan(src, PlanHistory{Project: "proj", Samples: hist}); len(w) != 2 {
		t.Errorf("CheckPlan with history: %q", w)
	}
	if _, w := CheckPlan(src, PlanHistory{Project: "proj", Samples: hist, TooBig: 90}); len(w) != 0 {
		t.Errorf("too_big 90: %q", w)
	}
	// Another project's history does not count: the default, scaled against 30 KB.
	_, _, turns = checkPlan(src, &PlanHistory{Project: "other", Samples: hist})
	if !strings.HasPrefix(turns[2], "package 1.3: about ") || !strings.Contains(turns[2], "(budget source: the default, no earlier feature packages)") {
		t.Errorf("other project: %q", turns[2])
	}
}

// v2.20 SPEC B1: wave_plan put answers each package's turn budget.
func TestPlanPutTurns(t *testing.T) {
	e, _ := setupPlans(t)
	out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	if isErr {
		t.Fatal(out)
	}
	var res struct {
		Turns    []string
		Warnings []string
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(res.Turns) != 2 || !strings.HasPrefix(res.Turns[0], "package 1.1: about ") || !strings.HasPrefix(res.Turns[1], "package 1.2: about ") {
		t.Fatalf("turns %q", res.Turns)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings %q", res.Warnings)
	}
}

// v2.20 SPEC B1: a plan check takes run.turn_too_big from Deps.TurnTooBig, read at every check; nil: the default.
func TestPlanHistoryTooBig(t *testing.T) {
	n := 120
	s := &server{d: Deps{TurnTooBig: func() int { return n }}}
	if h := s.planHistory("/r", "p"); h.TooBig != 120 {
		t.Fatalf("TooBig %d, want 120", h.TooBig)
	}
	n = 80
	if h := s.planHistory("/r", "p"); h.TooBig != 80 {
		t.Fatalf("TooBig %d after a config change, want 80", h.TooBig)
	}
	if h := (&server{}).planHistory("/r", "p"); h.TooBig != 0 {
		t.Fatalf("TooBig %d with no reader, want 0 (the default)", h.TooBig)
	}
}
