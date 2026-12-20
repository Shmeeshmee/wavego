package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTurnBudgetKeys: the defaults of run.turn_budget_margin and run.turn_too_big, both read from the file,
// bad values refused, and both editable numbers on the Settings page (v2.20 SPEC B1).
func TestTurnBudgetKeys(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Run.TurnBudgetMargin != 1.5 || c.Run.TurnTooBig != 60 {
		t.Fatalf("defaults: margin %v too_big %d", c.Run.TurnBudgetMargin, c.Run.TurnTooBig)
	}
	if err := Parse(&c, "[run]\nturn_budget_margin = 2.5\nturn_too_big = 80\n"); err != nil || c.Run.TurnBudgetMargin != 2.5 || c.Run.TurnTooBig != 80 {
		t.Fatalf("parsed: %v margin %v too_big %d", err, c.Run.TurnBudgetMargin, c.Run.TurnTooBig)
	}
	for text, want := range map[string]float64{"[run]\nturn_budget_margin = 0\n": 0, "[run]\nturn_budget_margin = 2\n": 2,
		"[run]\nturn_budget_margin = 1.1\n": 1.1, "[run]\nturn_budget_margin = 5\n": 5} {
		c := Default()
		if err := Parse(&c, text); err != nil || c.Run.TurnBudgetMargin != want {
			t.Errorf("%q: %v margin %v, want %v", text, err, c.Run.TurnBudgetMargin, want)
		}
	}
	for text, want := range map[string]string{
		"[run]\nturn_budget_margin = 1\n":     "run.turn_budget_margin = 1: must be 0 (no wrap-up) or from 1.1 to 5",
		"[run]\nturn_budget_margin = 5.5\n":   "run.turn_budget_margin = 5.5",
		"[run]\nturn_budget_margin = -1\n":    "run.turn_budget_margin = -1",
		"[run]\nturn_budget_margin = \"x\"\n": "run.turn_budget_margin takes a number",
		"[run]\nturn_too_big = 9\n":           "run.turn_too_big = 9: must be from 10 to 500",
		"[run]\nturn_too_big = 501\n":         "run.turn_too_big = 501",
		"[run]\nturn_too_big = 2.5\n":         "run.turn_too_big",
	} {
		c := Default()
		if err := Parse(&c, text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", text, err, want)
		}
		if c.Run.TurnBudgetMargin != 1.5 || c.Run.TurnTooBig != 60 {
			t.Errorf("%q: a refused value was kept: %+v", text, c.Run)
		}
	}

	byKey := map[string]Setting{}
	for _, s := range Settings(Default()) {
		byKey[s.Key] = s
	}
	if s := byKey["run.turn_budget_margin"]; !s.Editable || s.Group != GroupBudget || s.Kind != "number" || s.Default != "1.5" || s.Min != "1.1" || s.Max != "5" {
		t.Errorf("margin %+v", s)
	}
	if s := byKey["run.turn_too_big"]; !s.Editable || s.Group != GroupBudget || s.Kind != "int" || s.Default != "60" || s.Min != "10" || s.Max != "500" {
		t.Errorf("too_big %+v", s)
	}
	for _, v := range []struct {
		key, value string
		ok         bool
	}{
		{"run.turn_budget_margin", "0", true}, {"run.turn_budget_margin", "1.1", true}, {"run.turn_budget_margin", "5", true},
		{"run.turn_budget_margin", "1.5", true}, {"run.turn_budget_margin", "1", false}, {"run.turn_budget_margin", "5.01", false},
		{"run.turn_budget_margin", "-1", false}, {"run.turn_budget_margin", "NaN", false}, {"run.turn_budget_margin", "lots", false},
		{"run.turn_too_big", "10", true}, {"run.turn_too_big", "500", true}, {"run.turn_too_big", "9", false},
		{"run.turn_too_big", "501", false}, {"run.turn_too_big", "60.5", false},
	} {
		err := Validate(v.key, v.value, 0)
		if (err == nil) != v.ok {
			t.Errorf("Validate(%s, %q) = %v, want ok %v", v.key, v.value, err, v.ok)
		}
		if err != nil && v.key == "run.turn_budget_margin" && !strings.Contains(err.Error(), "0 or a number from 1.1 to 5") {
			t.Errorf("Validate(%s, %q): %v", v.key, v.value, err)
		}
	}

	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Set(path, map[string]string{"run.turn_budget_margin": "2", "run.turn_too_big": "45"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if c, err := LoadFile(path); err != nil || c.Run.TurnBudgetMargin != 2 || c.Run.TurnTooBig != 45 {
		t.Fatalf("set and loaded: %v %+v\n%s", err, c.Run, b)
	}
}
