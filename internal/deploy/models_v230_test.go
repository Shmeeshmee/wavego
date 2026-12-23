package deploy

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// setModels gives cfg the machine's sonnet/medium and the entries of models.by_repo.
func setModels(t *testing.T, cfg *config.Config, entries []string) {
	t.Helper()
	m, errs := config.ParseModels(entries)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	cfg.Run.Model, cfg.Run.Effort, cfg.Models = "sonnet", "medium", m
}

// TestFixModels: a deploy's fix session runs with its repository's setting for fix, else its all, else the
// machine's; another repository's settings do not reach it.
func TestFixModels(t *testing.T) {
	for _, c := range []struct {
		name    string
		entries func(repo, other string) []string
		want    config.Choice
	}{
		{"the use", func(repo, other string) []string {
			return []string{repo + ":fix=opus/high", repo + ":all=haiku/low", other + ":fix=wrong/max"}
		},
			config.Choice{Model: "opus", ModelFrom: core.FromProject, Effort: "high", EffortFrom: core.FromProject}},
		{"all", func(repo, other string) []string {
			return []string{repo + ":all=haiku/low", repo + ":package=wrong/max", other + ":fix=wrong/max"}
		},
			config.Choice{Model: "haiku", ModelFrom: core.FromProject, Effort: "low", EffortFrom: core.FromProject}},
		{"another repository's only", func(repo, other string) []string {
			return []string{other + ":fix=wrong/max", other + ":all=wrong/max"}
		},
			config.Choice{Model: "sonnet", ModelFrom: core.FromMachine, Effort: "medium", EffortFrom: core.FromMachine}},
		{"none", func(string, string) []string { return nil },
			config.Choice{Model: "sonnet", ModelFrom: core.FromMachine, Effort: "medium", EffortFrom: core.FromMachine}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newFixWorld(t)
			setModels(t, &w.cfg, c.entries(w.main, w.main+"-two"))
			w.fix(map[string]string{"deploy": "error"})
			if len(w.starts) == 0 {
				t.Fatal("no session ran")
			}
			for _, s := range w.starts {
				if got := (config.Choice{Model: s.Model, ModelFrom: s.ModelFrom, Effort: s.Effort, EffortFrom: s.EffortFrom}); got != c.want {
					t.Errorf("%s: %+v, want %+v", s.Name, got, c.want)
				}
			}
		})
	}
}
