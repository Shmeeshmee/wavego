package session

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestStartedSaysWhereTheModelCameFrom: session.started has the sources of the spec, and the name asked for
// when another model ran (the sample's init says claude-opus-5-5).
func TestStartedSaysWhereTheModelCameFrom(t *testing.T) {
	type from struct{ model, modelFrom, effort, effortFrom, asked string }
	const ran = "claude-opus-5-5"
	stream := "cat " + sample("stream-sample.jsonl")
	cases := []struct {
		name, script string
		run          core.Settings // the machine's settings
		noEffort     bool          // a claude command without --effort
		spec         core.SessionSpec
		want         from
	}{
		{"alias", stream, core.Settings{}, false,
			core.SessionSpec{Settings: core.Settings{Model: "opus", Effort: "high"}, ModelFrom: core.FromProject, EffortFrom: core.FromRow},
			from{ran, core.FromProject, "high", core.FromRow, "opus"}},
		{"the model that ran", stream, core.Settings{}, false,
			core.SessionSpec{Settings: core.Settings{Model: ran}, ModelFrom: core.FromPlan},
			from{ran, core.FromPlan, "", core.FromClaude, ""}},
		{"machine", stream, core.Settings{Model: "opus", Effort: "low"}, false, core.SessionSpec{},
			from{ran, core.FromMachine, "low", core.FromMachine, "opus"}},
		{"named nowhere", stream, core.Settings{}, false, core.SessionSpec{},
			from{ran, core.FromClaude, "", core.FromClaude, ""}},
		{"no effort flag", stream, core.Settings{Model: ran}, true,
			core.SessionSpec{Settings: core.Settings{Effort: "high"}, EffortFrom: core.FromRow},
			from{ran, core.FromMachine, "", core.FromClaude, ""}},
		{"died before init", "exit 3", core.Settings{}, false,
			core.SessionSpec{Settings: core.Settings{Model: "opus"}, ModelFrom: core.FromRow},
			from{"opus", core.FromRow, "", core.FromClaude, ""}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, c.script)
			f.l.cfg.Run.Model, f.l.cfg.Run.Effort = c.run.Model, c.run.Effort
			if c.noEffort {
				f.l.cli.Effort = false
			}
			f.wait(f.start(c.spec))
			d := startedData(t, f.rec)
			if got := (from{d.Model, d.ModelFrom, d.Effort, d.EffortFrom, d.Asked}); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}
