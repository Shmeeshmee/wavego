package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestV230ResolveFrom(t *testing.T) {
	below := func(model, modelFrom, effort, effortFrom string) Sourced {
		return Sourced{Settings{model, effort}, modelFrom, effortFrom}
	}
	project := below("sonnet", FromProject, "low", FromMachine)
	p := &Plan{Defaults: Settings{Model: "opus"}, Packages: []Package{
		{ID: "1.1", Settings: Settings{Effort: "high"}},
		{ID: "1.2", Settings: Settings{Model: "haiku"}},
	}}
	cases := []struct {
		name  string
		plan  *Plan
		id    PackageID
		below Sourced
		want  Sourced
	}{
		{"plan model, row effort", p, "1.1", project, below("opus", FromPlan, "high", FromRow)},
		{"row model, machine effort", p, "1.2", project, below("haiku", FromRow, "low", FromMachine)},
		{"no such row", p, "", project, below("opus", FromPlan, "low", FromMachine)},
		{"project and machine", &Plan{}, "1.1", project, project},
		{"plan effort", &Plan{Defaults: Settings{Effort: "max"}}, "1.1", project, below("sonnet", FromProject, "max", FromPlan)},
		{"nothing", &Plan{}, "1.1", Sourced{}, below("", FromClaude, "", FromClaude)},
	}
	for _, c := range cases {
		got := c.plan.ResolveFrom(c.id, c.below)
		if got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
		if old := c.plan.Resolve(c.id, c.below.Settings); old != got.Settings {
			t.Errorf("%s: Resolve gives %+v, ResolveFrom %+v", c.name, old, got.Settings)
		}
	}
}

func TestV230ResolveIntegration(t *testing.T) {
	machine := Sourced{Settings{"sonnet", "low"}, FromMachine, FromMachine}
	cases := []struct {
		name  string
		plan  Plan
		below Sourced
		want  Sourced
	}{
		{"integrate-model, then effort", Plan{Integrate: Settings{Model: "opus"}, Defaults: Settings{"haiku", "high"}}, machine,
			Sourced{Settings{"opus", "high"}, FromPlan, FromPlan}},
		{"model, then the machine", Plan{Defaults: Settings{Model: "haiku"}}, machine,
			Sourced{Settings{"haiku", "low"}, FromPlan, FromMachine}},
		{"nothing", Plan{}, Sourced{}, Sourced{ModelFrom: FromClaude, EffortFrom: FromClaude}},
	}
	for _, c := range cases {
		if got := c.plan.ResolveIntegration(c.below); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestV230FoldModelSource(t *testing.T) {
	old := Event{Type: EvSessionStarted, Time: t0, Batch: 1, Pkg: "1.1",
		Data: json.RawMessage(`{"kind":"package","pid":7,"scope":"","model":"claude-opus-5-5","effort":"low","session_id":"s-1","resumed":false,"brief_bytes":5}`)}
	session := func(e Event) SessionState {
		s := Fold([]Event{started(), e})
		return s.Pkg("1.1").Session
	}
	if ss := session(old); ss.Model != "claude-opus-5-5" || ss.Effort != "low" ||
		ss.SessionID != "s-1" || ss.ModelFrom != "" || ss.EffortFrom != "" || ss.Asked != "" {
		t.Errorf("an older event folds to %+v", ss)
	}
	d := SessionStartedData{Kind: KindPackage, Model: "claude-opus-5-5", ModelFrom: FromProject, EffortFrom: FromRow, Asked: "opus"}
	if ss := session(ev(1, EvSessionStarted, 1, "1.1", d)); ss.ModelFrom != FromProject ||
		ss.EffortFrom != FromRow || ss.Asked != "opus" {
		t.Errorf("folds to %+v", ss)
	}
	b, _ := json.Marshal(d)
	for _, want := range []string{`"model_from":"project"`, `"effort_from":"row"`, `"asked":"opus"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %s", b, want)
		}
	}
	if b, _ = json.Marshal(SessionStartedData{}); strings.Contains(string(b), "_from") || strings.Contains(string(b), "asked") {
		t.Errorf("empty fields are written: %s", b)
	}
}
