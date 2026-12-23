package land

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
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

// TestFixSessionModels: a land's fix session runs with its repository's setting for fix, else its all, else the
// machine's; another repository's settings do not reach it.
func TestFixSessionModels(t *testing.T) {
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
			w := newWorld(t)
			repo, other := w.repo.root, w.repo.root+"-two"
			setModels(t, &w.cfg, c.entries(repo, other))
			w.pr(3, "feat/a", "main")
			w.decide(3, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
				Fix: []core.Comment{comment("c1", "t1", "octo-reviewer")}})
			if _, err := w.land(Options{PRs: []int{3}, NoMerge: true}); err != nil {
				t.Fatal(err)
			}
			if len(w.launch.specs) == 0 {
				t.Fatalf("no session ran:\n%s", w.out)
			}
			for _, s := range w.launch.specs {
				if got := (config.Choice{Model: s.Model, ModelFrom: s.ModelFrom, Effort: s.Effort, EffortFrom: s.EffortFrom}); got != c.want {
					t.Errorf("%s: %+v, want %+v", s.Name, got, c.want)
				}
			}
		})
	}
}
