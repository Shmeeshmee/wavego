package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const exampleRepo = "/src/example-app"

func modelsOf(t *testing.T, entries ...string) Models {
	t.Helper()
	m, errs := ParseModels(entries)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return m
}

// The order of v2.30 SPEC S2 below the plan, for every use: the project's entry for the use, its "all", for
// planning the ticket keys, the machine's run keys, nothing. One layer is taken away at a time.
func TestChoiceForOrder(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	for _, use := range []Use{UsePackage, UseIntegration, UseFix, UseTest, UsePlan} {
		c := Default()
		c.Run.Model, c.Run.Effort = "run-m", "low"
		c.Tickets.PlanModel, c.Tickets.PlanEffort = "ticket-m", "medium"
		check := func(step string, want Choice) {
			t.Helper()
			if got := c.ChoiceFor(exampleRepo, use); got != want {
				t.Errorf("%s, %s: %+v, want %+v", use, step, got, want)
			}
		}
		c.Models = modelsOf(t, exampleRepo+":"+string(use)+"=own-m/max", exampleRepo+":all=all-m/xhigh")
		check("own entry", Choice{"own-m", "project", "max", "project"})
		c.Models = modelsOf(t, exampleRepo+":all=all-m/xhigh")
		check("all", Choice{"all-m", "project", "xhigh", "project"})
		c.Models = modelsOf(t, "/src/other:all=other-m/max")
		if use == UsePlan {
			check("ticket keys", Choice{"ticket-m", "machine", "medium", "machine"})
			c.Tickets.PlanModel, c.Tickets.PlanEffort = "", ""
		}
		check("run keys", Choice{"run-m", "machine", "low", "machine"})
		c.Run.Model, c.Run.Effort = "", ""
		check("nothing", Choice{"", "claude", "", "claude"})
	}
}

// The model and the effort are looked up apart, so each can come from another place.
func TestChoiceForModelAndEffortApart(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	for _, use := range []Use{UsePackage, UseIntegration, UseFix, UseTest, UsePlan} {
		c := Default()
		c.Models = modelsOf(t, exampleRepo+":"+string(use)+"=sonnet", exampleRepo+":all=opus/high")
		if got := c.ChoiceFor(exampleRepo, use); got != (Choice{"sonnet", "project", "high", "project"}) {
			t.Errorf("%s: effort of all: %+v", use, got)
		}
		c.Models = modelsOf(t, exampleRepo+":"+string(use)+"=/low", exampleRepo+":all=opus")
		if got := c.ChoiceFor(exampleRepo, use); got != (Choice{"opus", "project", "low", "project"}) {
			t.Errorf("%s: model of all: %+v", use, got)
		}
		c.Models = modelsOf(t, exampleRepo+":"+string(use)+"=/low")
		c.Run.Model = "haiku"
		if got := c.ChoiceFor(exampleRepo, use); got != (Choice{"haiku", "machine", "low", "project"}) {
			t.Errorf("%s: model of the machine: %+v", use, got)
		}
		c.Models, c.Run.Model = modelsOf(t, exampleRepo+":all=opus"), ""
		if got := c.ChoiceFor(exampleRepo, use); got != (Choice{"opus", "project", "", "claude"}) {
			t.Errorf("%s: no effort: %+v", use, got)
		}
	}
	c := Default()
	c.Models = modelsOf(t, exampleRepo+":all=opus")
	c.Run.Model, c.Tickets.PlanEffort = "haiku", "max"
	if got := c.ChoiceFor(exampleRepo+"/", UsePlan); got != (Choice{"opus", "project", "max", "machine"}) {
		t.Errorf("ticket effort beside a project model: %+v", got)
	}
	if got := c.ChoiceFor("", UsePackage); got.Model != "haiku" || got.ModelFrom != "machine" {
		t.Errorf("no repository: %+v", got)
	}
	if got := (Config{}).ChoiceFor(exampleRepo, UseFix); got != (Choice{"", "claude", "", "claude"}) {
		t.Errorf("zero config: %+v", got)
	}
}

func TestParseModelsAndList(t *testing.T) {
	m := modelsOf(t, " /src/example-app/:fix = sonnet ", "", "/src/example-app:all=opus/high", "/src/a:plan=/max",
		"/src/a:test=vendor.model-v1:0", "/src/a:package=vendor/model/low")
	want := []string{"/src/a:package=vendor/model/low", "/src/a:plan=/max", "/src/a:test=vendor.model-v1:0",
		"/src/example-app:all=opus/high", "/src/example-app:fix=sonnet"}
	if got := m.List(); !slices.Equal(got, want) {
		t.Fatalf("list %q", got)
	}
	if again := modelsOf(t, m.List()...); !slices.Equal(again.List(), want) {
		t.Fatalf("read again %q", again.List())
	}
}

// Each wrong entry has its own error, which names it; the good entries stand.
func TestParseModelsRefused(t *testing.T) {
	bad := []struct{ entry, says string }{
		{"/src/app", "there is no equals sign"},
		{"/src/app=opus", "the use is missing"},
		{"src/app:all=opus", "not an absolute path"},
		{"/src/app:lunch=opus", `"lunch" is not a use; use one of package, integration, fix, test, plan, all`},
		{"/src/app:=opus", `"" is not a use`},
		{"/src/app:all=", "no model and no effort"},
		{"/src/app:all=/", "no model and no effort"},
		{"/src/app:all=opus/", "the effort is missing after the slash"},
		{"/src/app:all=opus/huge", `"huge" is not an effort; use one of low`},
		{"/src/app:all=opus or sonnet", "is not a model name"},
		{"/src/app:all=opus=high", "is not a model name"},
		{"/src/a:b:all=opus", "a repository path with a colon cannot be listed"},
		{"/src/a=b:all=opus", "a repository path with an equals sign cannot be listed"},
		{"/src/a:b=c:all=opus", "a repository path with an equals sign cannot be listed"},
		{"/src/good/:all=haiku", "lists all for /src/good a second time"},
	}
	entries := []string{"/src/good:all=opus"}
	for _, b := range bad {
		entries = append(entries, b.entry)
	}
	m, errs := ParseModels(append(entries, "/src/good:fix=sonnet"))
	if len(errs) != len(bad) {
		t.Fatalf("%d errors, want %d: %v", len(errs), len(bad), errs)
	}
	for i, b := range bad {
		if s := errs[i].Error(); !strings.HasPrefix(s, "models.by_repo: \""+b.entry+"\"") || !strings.Contains(s, b.says) {
			t.Errorf("%s: %q does not say %q", b.entry, s, b.says)
		}
		if err := Validate("models.by_repo", b.entry, 0); i < len(bad)-1 && (err == nil || !strings.Contains(err.Error(), b.says)) {
			t.Errorf("page: %s: %v", b.entry, err)
		}
	}
	if got := m.List(); !slices.Equal(got, []string{"/src/good:all=opus", "/src/good:fix=sonnet"}) {
		t.Fatalf("the good ones: %q", got)
	}
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	err := Parse(&c, "[models]\nby_repo = [\"/src/app:all=opus/huge\", \"/src/app\"]\n")
	if err == nil || !strings.Contains(err.Error(), "is not an effort") || !strings.Contains(err.Error(), "no equals sign") {
		t.Fatalf("file: %v", err)
	}
}

func TestModelSettingsListed(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	kinds := map[string]string{"run.model": "text", "run.effort": "choice", "models.by_repo": "lines"}
	for _, s := range Settings(Default()) {
		if s.Group != GroupModels {
			continue
		}
		if s.Kind != kinds[s.Key] || !s.Editable || s.Value != "" || s.Default != "" {
			t.Errorf("%+v", s)
		}
		if s.Key == "run.effort" && !slices.Equal(s.Choices, append([]string{""}, Efforts...)) {
			t.Errorf("choices %q", s.Choices)
		}
		delete(kinds, s.Key)
	}
	if len(kinds) != 0 {
		t.Errorf("not listed: %v", kinds)
	}
}

// Writing keeps the comments and the other keys; an empty run.model or run.effort takes the key out.
func TestModelSettingsWritten(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "config.toml")
	step := func(values map[string]string, want string) Config {
		t.Helper()
		if err := Set(path, values); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(path); string(b) != want {
			t.Fatalf("file %q\nwant %q", b, want)
		}
		c, err := LoadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	text := "# mine\n[run]\nmodel = \"opus\" # the big one\neffort = \"high\"\nmax = 3 # three\n\n[models] # by project\n# the app\nby_repo = [] # none yet\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	text = strings.Replace(text, "[] #", `["/src/lib:all=/low", "/src/example-app:fix=sonnet"] #`, 1)
	c := step(map[string]string{"models.by_repo": "/src/lib:all=/low\r\n\n /src/example-app:fix=sonnet \n"}, text)
	if got := c.ChoiceFor(exampleRepo, UseFix); got != (Choice{"sonnet", "project", "high", "machine"}) {
		t.Fatalf("loaded %+v", got)
	}
	text = strings.Replace(text, "model = \"opus\" # the", "# the", 1)
	text = strings.Replace(text, "effort = \"high\"\n", "", 1)
	c = step(map[string]string{"run.model": " ", "run.effort": ""}, text)
	if c.Run.Model != "" || c.Run.Effort != "" || c.Run.Max != 3 {
		t.Fatalf("unset %+v", c.Run)
	}
	step(map[string]string{"run.model": "", "run.effort": ""}, text)
	text = strings.Replace(text, "# three\n", "# three\nmodel = \"sonnet\"\n", 1)
	step(map[string]string{"run.model": "sonnet"}, text)
	if err := Set(path, map[string]string{"models.by_repo": "/src/app:all=opus/huge"}); err == nil {
		t.Fatal("a wrong entry was written")
	}
	step(nil, text)
	// Taking a key out of a file without its table adds nothing.
	path = filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("# empty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	step(map[string]string{"run.model": ""}, "# empty\n")
}
