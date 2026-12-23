package testrun

import (
	"context"
	"path/filepath"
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

// TestAreaModels: the sessions of a test run use their repository's setting for test, else its all, else the
// machine's; another repository's settings do not reach them. The repository is its main checkout, also when
// the run starts in a linked worktree.
func TestAreaModels(t *testing.T) {
	for _, c := range []struct {
		name    string
		entries func(repo, other string) []string
		want    config.Choice
	}{
		{"the use", func(repo, other string) []string {
			return []string{repo + ":test=opus/high", repo + ":all=haiku/low", other + ":test=wrong/max"}
		},
			config.Choice{Model: "opus", ModelFrom: core.FromProject, Effort: "high", EffortFrom: core.FromProject}},
		{"all", func(repo, other string) []string {
			return []string{repo + ":all=haiku/low", repo + ":package=wrong/max", other + ":test=wrong/max"}
		},
			config.Choice{Model: "haiku", ModelFrom: core.FromProject, Effort: "low", EffortFrom: core.FromProject}},
		{"another repository's only", func(repo, other string) []string {
			return []string{other + ":test=wrong/max", other + ":all=wrong/max"}
		},
			config.Choice{Model: "sonnet", ModelFrom: core.FromMachine, Effort: "medium", EffortFrom: core.FromMachine}},
		{"none", func(string, string) []string { return nil },
			config.Choice{Model: "sonnet", ModelFrom: core.FromMachine, Effort: "medium", EffortFrom: core.FromMachine}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, linked := range []bool{false, true} {
				r := newRig(t)
				d, main := r.deps(), r.root
				if linked {
					main = filepath.Join(filepath.Dir(r.root), "main-app")
					d.Repo = rigRepo{root: r.root, main: main}
				}
				setModels(t, &d.Cfg, c.entries(main, main+"-two"))
				if _, err := Start(context.Background(), d, Options{Where: WhereStaging, Commit: r.commits[2]}); err != nil {
					t.Fatal(err)
				}
				if len(r.launch.specs) != 3 {
					t.Fatalf("%d sessions, want 3", len(r.launch.specs))
				}
				for _, s := range r.launch.specs {
					if got := (config.Choice{Model: s.Model, ModelFrom: s.ModelFrom, Effort: s.Effort, EffortFrom: s.EffortFrom}); got != c.want {
						t.Errorf("%s: %+v, want %+v", s.Name, got, c.want)
					}
				}
			}
		})
	}
}
