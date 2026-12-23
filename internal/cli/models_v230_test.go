package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// v2.30 SPEC S1: `wavego plan put` prints one line for a version the whole plan pins, and stores the plan.
func TestPlanPutPinnedModel(t *testing.T) {
	fakePlanEnv(t, newFakeStore())
	dir := writeModelPlan(t, "# prefix: sp\n# title: a stored plan\n# model: claude-opus-5-5\n# batch: 1.1\n# batch: 1.2\n"+
		"# package\ttickets\ttitle\tmodel\n1.1\t-\tone\tclaude-opus-5-5\n1.2\t-\ttwo\t\n")
	out, errOut, code := run(t, "plan", "put", dir, "--name", "pinned")
	if code != 0 || strings.Count(out, "warning:") != 1 || !strings.Contains(out,
		"warning: the plan (model, package 1.1) pins claude-opus-5-5; `opus` follows the newest version") {
		t.Fatalf("exit %d: %s%s", code, out, errOut)
	}
}

// v2.30 SPEC S1: doctor warns about a Claude Code below what the newest models need, not about that version
// nor about one it cannot read.
func TestDoctorClaudeTooOld(t *testing.T) {
	for version, want := range map[string]doctorLine{
		"2.1.353 (Claude Code)": {levelWarning, "claude",
			"claude 2.1.353 (Claude Code) is too old for the newest models: Opus 5.6 and Sonnet 5.6 need 2.1.354; update Claude Code"},
		"2.1.354 (Claude Code)": {levelOK, "claude", "claude 2.1.354 (Claude Code)"},
		"a build of my own":     {levelOK, "claude", "claude a build of my own"},
	} {
		env, r := okEnv(t)
		r.On("claude --version", core.Response{Stdout: version + "\n"})
		if l := lineOf(t, doctor(env), "claude"); l != want {
			t.Errorf("%s: %+v, want %+v", version, l, want)
		}
	}
}

// modelLines are doctor's warnings about models and its lines per project.
func modelLines(e doctorEnv) []string {
	var out []string
	doctorModel(e, func(level, item, format string, args ...any) {
		if level == levelWarning || item == "models" {
			out = append(out, level+" "+item+" "+fmt.Sprintf(format, args...))
		}
	})
	return out
}

// v2.30 SPEC S1, S2: doctor lists the models by project and warns about every setting that pins a version.
func TestDoctorModelsByProject(t *testing.T) {
	env, _ := okEnv(t)
	set := func(run, ticket string, entries ...string) {
		t.Helper()
		m, errs := config.ParseModels(entries)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		env.Cfg.Run.Model, env.Cfg.Tickets.PlanModel, env.Cfg.Models = run, ticket, m
	}
	check := func(name string, want ...string) {
		t.Helper()
		if got := modelLines(env); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s:\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
	const after = " (models.by_repo); before the machine's settings, after what a plan names"

	set("opus", "sonnet")
	check("aliases")
	set("opus", "", "/src/lib:all=/low", "/src/example-app:all=opus/high", "/src/example-app:test=sonnet")
	check("aliases by project",
		"ok models /src/example-app: test sonnet, all opus at effort high"+after,
		"ok models /src/lib: all at effort low"+after)
	set("claude-opus-5-5", "claude-sonnet-5-5", "/src/example-app:fix=claude-haiku-5-5")
	check("pinned",
		"warning model run.model pins claude-opus-5-5; `opus` follows the newest version",
		"warning model tickets.plan_model pins claude-sonnet-5-5; `sonnet` follows the newest version",
		"ok models /src/example-app: fix claude-haiku-5-5"+after,
		"warning model models.by_repo /src/example-app:fix pins claude-haiku-5-5; `haiku` follows the newest version")
}

// A model the project's setting names is not "set nowhere" for its plans.
func TestDoctorPlanModelByProject(t *testing.T) {
	env, _ := okEnv(t)
	env.Cfg.Run.Model = ""
	repo, err := env.OpenRepo(env.Dir)
	if err != nil {
		t.Fatal(err)
	}
	m, errs := config.ParseModels([]string{repo.MainCheckout() + ":package=opus"})
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	env.Cfg.Models = m
	if l := lineOf(t, doctor(env), "plan x"); strings.Contains(l.Text, "no model") {
		t.Errorf("plan line %+v names a missing model although the project sets one", l)
	}
}
