package ticketmerge

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
)

func TestGuardLineLimit(t *testing.T) {
	f := forgetest.NewIssues("owner")
	f.SetDiff(1, 400, "a.go")
	f.SetDiff(2, 401, "a.go")
	if ok, reason, err := Guard(f, 1, 400, config.DefaultSensitive); !ok || reason != "" || err != nil {
		t.Errorf("400 lines: %v %q %v", ok, reason, err)
	}
	ok, reason, err := Guard(f, 2, 400, config.DefaultSensitive)
	if ok || err != nil || !strings.Contains(reason, "401 lines") || !strings.Contains(reason, "400") {
		t.Errorf("401 lines: %v %q %v", ok, reason, err)
	}
	// 0 is the default limit.
	if ok, _, _ := Guard(f, 1, 0, nil); !ok {
		t.Error("400 lines fails at the default")
	}
	if ok, _, _ := Guard(f, 2, 0, nil); ok {
		t.Error("401 lines passes at the default")
	}
}

func TestDefaultSensitiveGlobs(t *testing.T) {
	cases := []struct{ glob, hit, miss string }{
		{"**/migrations/**", "db/migrations/0001_init.go", "db/migration.md/x"},
		{"**/*migration*", "internal/store/add_migration.go", "internal/store/migrate.go"},
		{"**/*.sql", "schema/tables.sql", "schema/tables.sql.md"},
		{".github/**", ".github/workflows/ci.yml", "docs/.github/x.yml"},
		{"**/auth/**", "internal/auth/token.go", "docs/authoring.md"},
		{"**/*auth*.go", "internal/web/oauth.go", "internal/web/oauth.ts"},
		{"**/*secret*", "config/secrets.yaml", "config/secure.yaml"},
		{"**/.env*", "app/.env.local", "app/env.local"},
		{"**/Dockerfile*", "deploy/Dockerfile.prod", "deploy/dockerfile"},
		{"**/docker-compose*", "docker-compose.yml", "compose.yml"},
		{"go.mod", "go.mod", "tools/go.mod"},
		{"go.sum", "go.sum", "go.sums"},
		{"package.json", "package.json", "web/package.json"},
		{"package-lock.json", "package-lock.json", "package-lock.jsonc"},
		{"pubspec.yaml", "pubspec.yaml", "app/pubspec.yaml"},
	}
	if len(cases) != len(config.DefaultSensitive) {
		t.Fatalf("%d cases for %d default globs", len(cases), len(config.DefaultSensitive))
	}
	for i, c := range cases {
		if c.glob != config.DefaultSensitive[i] {
			t.Errorf("case %d is %q, the default is %q", i, c.glob, config.DefaultSensitive[i])
		}
		if ok, err := Match(c.glob, c.hit); !ok || err != nil {
			t.Errorf("%q does not match %q (%v)", c.glob, c.hit, err)
		}
		if ok, _ := Match(c.glob, c.miss); ok {
			t.Errorf("%q matches the near miss %q", c.glob, c.miss)
		}
	}
	if Sensitive("docs/authoring.md", config.DefaultSensitive) {
		t.Error("docs/authoring.md is sensitive under the defaults")
	}
}

func TestMatch(t *testing.T) {
	cases := []struct {
		glob, name string
		want       bool
	}{
		{"**/auth/**", "auth/x.go", true},
		{"**/auth/**", "a/b/auth/c/d.go", true},
		{"**/auth/**", "authx/y.go", false},
		{"**/*.sql", "x.sql", true},
		{"a/**/b", "a/b", true},
		{"a/**/b", "a/x/y/b", true},
		{"a/**/**/b", "a/x/b", true},
		{"a/*/b", "a/x/y/b", false},
		{"./go.mod", "./go.mod", true},
		{"src/?.go", "src/a.go", true},
	}
	for _, c := range cases {
		if got, err := Match(c.glob, c.name); got != c.want || err != nil {
			t.Errorf("Match(%q, %q) = %v, %v", c.glob, c.name, got, err)
		}
	}
	for _, bad := range []string{"", "a**/b", "[x"} {
		if _, err := Match(bad, "a"); err == nil {
			t.Errorf("Match(%q) gave no error", bad)
		}
	}
}

func TestGuardNamesFiles(t *testing.T) {
	f := forgetest.NewIssues("owner")
	f.SetDiff(3, 10, "README.md", "go.mod", "./.github/workflows/ci.yml")
	ok, reason, err := Guard(f, 3, 400, config.DefaultSensitive)
	if ok || err != nil || reason != "The pull request touches sensitive files that need a person: go.mod, .github/workflows/ci.yml." {
		t.Errorf("%v %q %v", ok, reason, err)
	}

	files := []string{"README.md"}
	for i := 1; i <= 7; i++ {
		files = append(files, fmt.Sprintf("db/migrations/%d.sql", i))
	}
	f.SetDiff(4, 900, files...)
	ok, reason, _ = Guard(f, 4, 400, config.DefaultSensitive)
	want := "The pull request changes 900 lines, more than the 400 a merge without a person may have. " +
		"The pull request touches sensitive files that need a person: db/migrations/1.sql, db/migrations/2.sql, " +
		"db/migrations/3.sql, db/migrations/4.sql, db/migrations/5.sql and 2 more."
	if ok || reason != want {
		t.Errorf("%v\n got %q\nwant %q", ok, reason, want)
	}

	f.SetDiff(5, 1, "go.sum")
	if _, reason, _ := Guard(f, 5, 400, config.DefaultSensitive); reason != "The pull request touches a sensitive file that needs a person: go.sum." {
		t.Errorf("one file: %q", reason)
	}
	// An empty list of sensitive globs lets every file through.
	if ok, _, _ := Guard(f, 5, 400, []string{}); !ok {
		t.Error("go.sum fails with no sensitive globs")
	}
}

func TestGuardErrors(t *testing.T) {
	f := forgetest.NewIssues("owner")
	boom := errors.New("boom")
	f.Errs["DiffStat"] = boom
	if ok, _, err := Guard(f, 1, 400, nil); ok || !errors.Is(err, boom) {
		t.Errorf("forge error: %v %v", ok, err)
	}
	f = forgetest.NewIssues("owner")
	if ok, _, err := Guard(f, 1, 400, []string{"[bad"}); ok || err == nil || !strings.Contains(err.Error(), "tickets.sensitive") {
		t.Errorf("bad glob: %v %v", ok, err)
	}
}
