package ticketplan

import (
	"context"
	"slices"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// TestPlanModels: the model and the effort config gives for planning a ticket of the repository are on the
// session's command line: the repository's setting for plan, its all, tickets.plan_model and
// tickets.plan_effort, then the machine's. Another repository's settings do not reach it.
func TestPlanModels(t *testing.T) {
	home := isolate(t)
	repo := newRepo(t)
	other := repo + "-two"
	for _, c := range []struct {
		name          string
		entries       []string
		ticket        config.ModelEntry
		model, effort string
	}{
		{"the use", []string{repo + ":plan=opus/high", repo + ":all=haiku/low", other + ":plan=wrong/max"},
			config.ModelEntry{Model: "ticket-m", Effort: "max"}, "opus", "high"},
		{"all", []string{repo + ":all=haiku/low", other + ":plan=wrong/max"},
			config.ModelEntry{Model: "ticket-m", Effort: "max"}, "haiku", "low"},
		{"the tickets' setting", []string{other + ":all=wrong/low"},
			config.ModelEntry{Model: "ticket-m", Effort: "max"}, "ticket-m", "max"},
		{"the machine's", []string{other + ":all=wrong/low"}, config.ModelEntry{}, "sonnet", "medium"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m, errs := config.ParseModels(c.entries)
			if len(errs) > 0 {
				t.Fatal(errs)
			}
			cfg := config.Default()
			cfg.Run.Model, cfg.Run.Effort, cfg.Models = "sonnet", "medium", m
			cfg.Tickets.PlanModel, cfg.Tickets.PlanEffort = c.ticket.Model, c.ticket.Effort
			ch := cfg.ChoiceFor(repo, config.UsePlan)
			f := &fake{}
			if _, err := Plan(context.Background(), Options{Repo: repo, Issue: issue(7), Model: ch.Model, Effort: ch.Effort,
				Home: home, Claude: "claude-fake", Exec: f.exec(t)}); err != nil {
				t.Fatal(err)
			}
			for flag, want := range map[string]string{"--model": c.model, "--effort": c.effort} {
				if i := slices.Index(f.argv, flag); i < 0 || i+1 >= len(f.argv) || f.argv[i+1] != want {
					t.Errorf("%s is not %s in %q", flag, want, f.argv)
				}
			}
		})
	}
}
