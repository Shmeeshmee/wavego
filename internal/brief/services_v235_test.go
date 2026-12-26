package brief

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	sharedsvc "github.com/Shmeeshmee/wavego/internal/shared"
)

const servicesConf = `# shared: db cache
# env: DATABASE_URL=postgres://app:app@127.0.0.1:{port:db:5432}/{name}
# env: CACHE_PREFIX={name}:
`

func parseShared(t *testing.T, text string) *sharedsvc.File {
	t.Helper()
	f, err := sharedsvc.Parse([]byte(text), []string{"cache", "db", "web"})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// v2.35 SPEC H3: what a session is told about shared services.
func TestServicesRuleShared(t *testing.T) {
	f := parseShared(t, servicesConf+"# create: make-db {name}\n")
	vars := []string{"`DATABASE_URL`, `CACHE_PREFIX`", "must take the address", "never change its settings"}
	for _, c := range []struct {
		name       string
		services   []string
		f          *sharedsvc.File
		has, hasNo []string
	}{
		{"shared", []string{"db"}, f, append([]string{"`db`, shared by the packages of this run.", "Shared services (`db`)",
			"`wavego check --services db --fresh -- <command>`"}, vars...), []string{"own compose project"}},
		{"both", []string{"db", "web"}, f, append([]string{"`db`, `web`. `db`: shared by the packages of this run. The rest: in this worktree's own compose project",
			"`wavego check --services db,web -- <command>`"}, vars...), nil},
		{"all", []string{"all"}, f, append([]string{"the whole stack", "`cache`, `db`: shared by", "--services cache,db --fresh"}, vars...), nil},
		{"own", []string{"own:db"}, f, []string{"`db`, in this worktree's own compose project", "`wavego check --services db -- <command>`"},
			[]string{"own:", "--fresh", "Shared services", "DATABASE_URL"}},
		{"one own", []string{"cache", "own:db"}, f, []string{"Shared services (`cache`)", "--services cache --fresh"}, nil},
		{"not shared", []string{"web"}, f, []string{"own compose project"}, []string{"--fresh", "Shared services"}},
		{"no create", []string{"db"}, parseShared(t, servicesConf), vars, []string{"--fresh"}},
		{"no variables", []string{"db"}, parseShared(t, "# shared: db\n"), []string{"sets no variable"}, []string{"--fresh", "these variables"}},
		{"nothing shared by the run", []string{"own:db"}, nil, []string{"`db`, in this worktree's own compose project"}, []string{"own:", "--fresh"}},
	} {
		got := ServicesRule(c.services, false, c.f)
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
	// A session that holds its containers itself shares none.
	if got := ServicesRule([]string{"own:db"}, true, f); got != ServicesRule([]string{"db"}, true, nil) {
		t.Errorf("session mode:\n%s", got)
	}
}

// Every prompt passes the file on.
func TestSharedInEveryPrompt(t *testing.T) {
	fx := setup(t)
	f := parseShared(t, servicesConf)
	p := &core.Plan{Dir: "docs/p", Prefix: "px", Services: []string{"db"}, Packages: []core.Package{{ID: "1.1"}}}
	in := fx.input("1.1")
	in.Plan, in.Shared = p, f
	got := map[string]string{"package": mustPackage(t, in).Brief}
	var err error
	if got["integration"], err = Integration(IntegrationInput{Plan: p, Batch: 1, Packages: []core.PackageID{"1.1"}, RepoRoot: fx.root,
		RunDir: "/r", ReportsDir: "/r/p", ReportPath: "/r/b.md", Shared: f}); err != nil {
		t.Fatal(err)
	}
	if got["join"], err = Join(JoinInput{Plan: p, K: 1, Checkout: "/c", RunDir: "/r", ReportPath: "/r/j.md", RepoRoot: fx.root,
		Services: p.Services, ServicesSet: true, Shared: f}); err != nil {
		t.Fatal(err)
	}
	for name, s := range got {
		if strings.Count(s, "Shared services (`db`)") != 1 {
			t.Errorf("%s:\n%s", name, s)
		}
	}
}

func TestOwnWarnings(t *testing.T) {
	p := &core.Plan{Services: []string{"own:db"}, Packages: []core.Package{{ID: "1.1", Services: []string{"own:web", "own:db"}},
		{ID: "1.2", Services: []string{"own:web"}}, {ID: "1.3", Services: []string{"db"}}}}
	f := parseShared(t, servicesConf)
	want := []string{"own:web (package 1.1, package 1.2) changes nothing: .wavego/services.conf does not share web, so every package has its own"}
	if got := OwnWarnings(p, f, nil); !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
	if got := OwnWarnings(p, f, []core.PackageID{"1.3"}); got != nil {
		t.Errorf("a package that is not looked at: %q", got)
	}
	if got := OwnWarnings(p, nil, nil); len(got) != 2 || !strings.HasPrefix(got[0], "own:db (# services:, package 1.1)") {
		t.Errorf("no file: %q", got)
	}
}
