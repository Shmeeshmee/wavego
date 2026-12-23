package cli

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestTicketPlanOptionsModels: planning a ticket uses the repository's setting for plan, else its all, else
// tickets.plan_model and tickets.plan_effort, else the machine's, the model and the effort each on its own. Two
// repositories in one config do not mix.
func TestTicketPlanOptionsModels(t *testing.T) {
	m, errs := config.ParseModels([]string{"/src/alpha:plan=opus/high", "/src/alpha:all=wrong/low",
		"/src/beta:all=haiku/low", "/src/gamma:plan=/max", "/src/delta:fix=wrong/max"})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	cfg := config.Config{Home: "/h", Models: m}
	cfg.Run.Model, cfg.Run.Effort = "sonnet", "medium"
	check := func(repo, model, effort string) {
		t.Helper()
		o := ticketPlanOptions(cfg, repo, core.Issue{Number: 7})
		if o.Model != model || o.Effort != effort || o.Repo != repo || o.Home != "/h" || o.Issue.Number != 7 {
			t.Errorf("%s: %+v, want %s/%s", repo, o, model, effort)
		}
	}
	check("/src/alpha", "opus", "high")
	check("/src/beta", "haiku", "low")
	check("/src/gamma", "sonnet", "max")
	check("/src/delta", "sonnet", "medium")

	cfg.Tickets.PlanModel, cfg.Tickets.PlanEffort = "ticket-m", "xhigh"
	check("/src/alpha", "opus", "high")
	check("/src/beta", "haiku", "low")
	check("/src/gamma", "ticket-m", "max")
	check("/src/delta", "ticket-m", "xhigh")
}
