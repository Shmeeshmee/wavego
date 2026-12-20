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
	if strings.Replace(none, "\n\n"+ServicesRule([]string{"none"}), "", 1) != before {
		t.Errorf("the services rule is not the only change to the brief")
	}

	list := withSvc("1.1", nil, []string{"db", "redis"})
	for _, want := range []string{"`db`, `redis`", "docker compose up -d db redis", "Start nothing else"} {
		if !strings.Contains(list, want) {
			t.Errorf("list brief misses %q:\n%s", want, list)
		}
	}

	byDefault := withSvc("1.1", []string{"db"}, nil)
	if !strings.Contains(byDefault, "docker compose up -d db") {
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
	if !strings.Contains(got, "docker compose up -d db") {
		t.Fatalf("integrate-services not in the prompt:\n%s", got)
	}
}
