package brief

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestServicesRuleInBrief(t *testing.T) {
	f := setup(t)

	// An old plan: the brief is the same as before, with no services rule.
	old := f.input("1.1")
	before := mustPackage(t, old).Brief
	if strings.Contains(before, "## Services") || strings.Contains(before, "docker") {
		t.Fatalf("old plan's brief names services:\n%s", before)
	}

	withSvc := func(id string, planDefault, own []string) string {
		in := f.input(id)
		in.Plan = &core.Plan{Dir: "docs/p", Prefix: "px", Services: planDefault,
			Packages: []core.Package{{ID: core.PackageID(id), Services: own}}}
		in.Pkg.Services = own
		return mustPackage(t, in).Brief
	}

	none := withSvc("1.1", []string{"db"}, []string{"none"})
	if !strings.Contains(none, "## Services") || !strings.Contains(none, "Start no container") {
		t.Errorf("none brief:\n%s", none)
	}
	if strings.Replace(none, "\n\n"+ServicesRule([]string{"none"}, false, nil), "", 1) != before {
		t.Errorf("the services rule is not the only change to the brief")
	}

	list := withSvc("1.1", nil, []string{"db", "redis"})
	for _, want := range []string{"`db`, `redis`", "wavego check --services db,redis -- <command>", "Any other service is refused"} {
		if !strings.Contains(list, want) {
			t.Errorf("list brief misses %q:\n%s", want, list)
		}
	}

	byDefault := withSvc("1.1", []string{"db"}, nil)
	if !strings.Contains(byDefault, "wavego check --services db -- <command>") {
		t.Errorf("the plan's default is not in the brief:\n%s", byDefault)
	}

	all := withSvc("1.1", nil, []string{"all"})
	if !strings.Contains(all, "the whole stack") {
		t.Errorf("all brief:\n%s", all)
	}
	if strings.Count(all, "## Services") != 1 {
		t.Errorf("the rule is given more than once")
	}
}

func TestServicesRuleInIntegration(t *testing.T) {
	f := setup(t)
	write(t, f.root+"/docs/p/INTEGRATE.md", "Integrate {packages}.\n")
	in := IntegrationInput{Plan: &core.Plan{Dir: "docs/p", Prefix: "px"}, Batch: 1, Packages: []core.PackageID{"1.1"},
		RepoRoot: f.root, RunDir: "/r", ReportsDir: "/r/p", ReportPath: "/r/b.md"}
	old, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(old, "## Services") {
		t.Fatalf("old plan's integration prompt names services:\n%s", old)
	}
	in.Plan = &core.Plan{Dir: "docs/p", Prefix: "px", Services: []string{"none"}, IntegrateServices: []string{"db"}}
	got, err := Integration(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "wavego check --services db -- <command>") {
		t.Fatalf("integrate-services not in the prompt:\n%s", got)
	}
}

func TestServicesRuleText(t *testing.T) {
	const byHand = "docker compose up -d"
	// What every rule of the default mode with a service says (v2.34 SPEC C1 to C3).
	check := []string{"Never start or stop a container by hand", "no `docker compose up`", "no `docker run`",
		"longest time limit", "75 is not a failed check", "Run the same command again", "\"Connection refused\"",
		"--hold 10m -- <command>`", "at most 30m", "unit tests first"}
	for _, c := range []struct {
		name       string
		services   []string
		session    bool
		has, hasNo []string
	}{
		{"none", []string{"none"}, false, []string{"Start no container"}, []string{byHand, "--services"}},
		{"nothing", nil, false, []string{"Start no container"}, []string{byHand, "--services"}},
		{"list", []string{"db", "cache"}, false, append([]string{"exactly these services", "`db`, `cache`",
			"`wavego check --services db,cache -- <command>`"}, check...), []string{byHand, "--services all"}},
		{"all", []string{"all"}, false, append([]string{"the whole stack",
			"`wavego check --services all -- <command>`"}, check...), []string{byHand}},
	} {
		got := ServicesRule(c.services, c.session, nil)
		if !strings.HasPrefix(got, "## Services\n\n") {
			t.Errorf("%s: no heading:\n%s", c.name, got)
		}
		for _, w := range c.has {
			if !strings.Contains(got, w) {
				t.Errorf("%s misses %q:\n%s", c.name, w, got)
			}
		}
		for _, w := range c.hasNo {
			if strings.Contains(got, w) {
				t.Errorf("%s has %q:\n%s", c.name, w, got)
			}
		}
	}

	// containers.mode = "session": the text of before v2.34, word for word.
	for _, c := range []struct {
		services []string
		want     string
	}{
		{[]string{"none"}, "Start no container: no `docker compose up`, no `docker run`. This package needs none; tests " +
			"that need a service are out of its scope, so say so in the report instead."},
		{[]string{"all"}, "You may start the whole stack of the repository's compose file, in this worktree's own compose " +
			"project: run `docker compose up -d` from the worktree, never from another checkout."},
		{[]string{"db", "cache"}, "You may start exactly these services of the repository's compose file: `db`, `cache`, " +
			"in this worktree's own compose project: run `docker compose up -d db cache` from the worktree. Start nothing " +
			"else, no other service and no `docker run`."},
	} {
		if got := ServicesRule(c.services, true, nil); got != "## Services\n\n"+c.want {
			t.Errorf("session mode, %v:\n%s", c.services, got)
		}
	}
}

// TestServicesRuleInEveryPrompt: the package, integration, finishing and join prompts of a plan with the services
// setting carry the rule of the mode once, and those of a plan without the setting carry none.
func TestServicesRuleInEveryPrompt(t *testing.T) {
	f := setup(t)
	db := []string{"db"}
	prompts := func(p *core.Plan, set, session bool) map[string]string {
		in := f.input("1.1")
		in.Plan, in.SessionContainers = p, session
		out := map[string]string{"package": mustPackage(t, in).Brief}
		ii := IntegrationInput{Plan: p, Batch: 1, Packages: []core.PackageID{"1.1"}, RepoRoot: f.root,
			RunDir: "/r", ReportsDir: "/r/p", ReportPath: "/r/b.md", SessionContainers: session}
		ji := JoinInput{Plan: p, K: 1, Checkout: "/c", RunDir: "/r", ReportPath: "/r/j.md", RepoRoot: f.root,
			ServicesSet: set, SessionContainers: session}
		if set {
			ji.Services = db
		}
		var err error
		if out["integration"], err = Integration(ii); err != nil {
			t.Fatal(err)
		}
		ii.Finish = &Finishing{}
		if out["finishing"], err = Integration(ii); err != nil {
			t.Fatal(err)
		}
		if out["join"], err = Join(ji); err != nil {
			t.Fatal(err)
		}
		return out
	}
	with := &core.Plan{Dir: "docs/p", Prefix: "px", Services: db, Packages: []core.Package{{ID: "1.1"}}}
	without := &core.Plan{Dir: "docs/p", Prefix: "px", Packages: []core.Package{{ID: "1.1"}}}
	for _, session := range []bool{false, true} {
		for name, got := range prompts(with, true, session) {
			if strings.Count(got, ServicesRule(db, session, nil)) != 1 || strings.Count(got, "## Services") != 1 {
				t.Errorf("%s, session mode %v: not the rule once:\n%s", name, session, got)
			}
		}
		for name, got := range prompts(without, false, session) {
			if strings.Contains(got, "## Services") || strings.Contains(got, "--services") {
				t.Errorf("%s of a plan without the setting has a rule:\n%s", name, got)
			}
		}
	}
}
