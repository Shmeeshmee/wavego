package testrun

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fullFile = `# Tests of the app

staging: https://staging.example.test
local: http://localhost:8003
local-start: make dev
browser: npx playwright
browser-runs: on demand
accounts: APP_USER, APP_PASSWORD
seed: make seed loads two users and three documents

## Sign-in
kind: browser
Sign in with APP_USER and APP_PASSWORD; the dashboard shows.

` + "```" + `
## not an area: inside a fence
` + "```" + `

## Documents API
kind: api

GET /api/documents lists the three seeded documents.
`

// TestParseFull: every header key and every area of a full file is read, with no problem.
func TestParseFull(t *testing.T) {
	f, problems := Parse([]byte(fullFile))
	if len(problems) != 0 {
		t.Fatalf("problems: %q", problems)
	}
	want := File{
		Staging: "https://staging.example.test", Local: "http://localhost:8003", LocalStart: "make dev",
		Browser: "npx playwright", BrowserRuns: BrowserOnDemand, Seed: "make seed loads two users and three documents",
		Accounts: []string{"APP_USER", "APP_PASSWORD"},
		Areas: []Area{
			{Name: "Sign-in", Kind: KindBrowser, Text: "Sign in with APP_USER and APP_PASSWORD; the dashboard shows.\n\n```\n## not an area: inside a fence\n```"},
			{Name: "Documents API", Kind: KindAPI, Text: "GET /api/documents lists the three seeded documents."},
		},
	}
	if !reflect.DeepEqual(f, want) {
		t.Fatalf("%+v\nwant %+v", f, want)
	}
}

// TestParseDefaults: browser-runs is every-deploy when not given; a minimal file has no problem.
func TestParseDefaults(t *testing.T) {
	f, problems := Parse([]byte("staging: https://s.example.test\n\n## api\nkind: API\nchecks\n"))
	if len(problems) != 0 || f.BrowserRuns != BrowserEveryDeploy || f.Areas[0].Kind != KindAPI || f.Accounts != nil {
		t.Fatalf("%+v %q", f, problems)
	}
	f, _ = Parse([]byte("local: http://localhost:1\nbrowser-runs: every-deploy\n## a\nkind: api\n"))
	if f.BrowserRuns != BrowserEveryDeploy {
		t.Fatalf("%+v", f)
	}
}

// TestParseProblems: each problem of T1 is reported, naming its line.
func TestParseProblems(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"unknown key":    {"staging: https://s.test\ncolour: blue\n## a\nkind: api\n", `line 2: unknown key "colour"`},
		"missing kind":   {"staging: https://s.test\n## a\nchecks the list\n", `line 3: the area "a" has no kind`},
		"empty area":     {"staging: https://s.test\n## a\n\n", `line 2: the area "a" has no kind`},
		"bad kind":       {"staging: https://s.test\n## a\nkind: cli\n", `the area "a" has kind "cli"`},
		"no browser":     {"staging: https://s.test\n## ui\nkind: browser\n## more\nkind: browser\n", `browser area(s) "ui", "more" but no browser: command`},
		"duplicate key":  {"staging: https://s.test\nstaging: https://t.test\n## a\nkind: api\n", "line 2: staging: is already at line 1"},
		"duplicate area": {"staging: https://s.test\n## a\nkind: api\n## A\nkind: api\n", `line 4: the area "A" is already at line 2`},
		"no url":         {"seed: x\n## a\nkind: api\n", "no staging: and no local: URL"},
		"bad url":        {"staging: staging.example.test\n## a\nkind: api\n", "line 1: staging: is not an http or https URL"},
		"no areas":       {"staging: https://s.test\n", "no areas"},
		"no value":       {"staging: https://s.test\nseed:\n## a\nkind: api\n", "line 2: seed: has no value"},
		"bad runs":       {"staging: https://s.test\nbrowser-runs: nightly\n## a\nkind: api\n", `browser-runs: "nightly" is not`},
		"not key value":  {"staging: https://s.test\nsome prose here\n## a\nkind: api\n", "line 2: not a `key: value` line"},
		"start no local": {"staging: https://s.test\nlocal-start: make dev\n## a\nkind: api\n", "line 2: local-start: without a local: URL"},
		"bad account":    {"staging: https://s.test\naccounts: app_user\n## a\nkind: api\n", "accounts: item 1 is not the name of an environment variable"},
	} {
		_, problems := Parse([]byte(c.text))
		if !strings.Contains(strings.Join(problems, "\n"), c.want) {
			t.Errorf("%s: %q lacks %q", name, problems, c.want)
		}
	}
}

// TestParseCredential: a credential value in the file is refused, and no problem repeats it.
func TestParseCredential(t *testing.T) {
	for _, text := range []string{
		"staging: https://s.test\naccounts: APP_USER, password: hunter2\n## a\nkind: api\n",
		"staging: https://s.test\naccounts: APP_USER, APP_PASSWORD=hunter2\n## a\nkind: api\n",
		"staging: https://s.test\naccounts: hunter2\n## a\nkind: api\n",
		"staging: https://admin:hunter2@s.test\n## a\nkind: api\n",
	} {
		f, problems := Parse([]byte(text))
		all := strings.Join(problems, "\n")
		if len(problems) == 0 || strings.Contains(all, "hunter2") {
			t.Errorf("%q: %q", text, problems)
		}
		for _, a := range f.Accounts {
			if a != "APP_USER" {
				t.Errorf("%q: account %q kept", text, a)
			}
		}
	}
	_, problems := Parse([]byte("staging: https://s.test\naccounts: APP_USER, password: hunter2\n## a\nkind: api\n"))
	if !strings.Contains(strings.Join(problems, "\n"), "line 2: accounts: item 2 looks like a credential value") {
		t.Errorf("%q", problems)
	}
}

// TestLoad: no file is false with no problem; a file is read with its problems.
func TestLoad(t *testing.T) {
	root := t.TempDir()
	if f, ok, problems := Load(root); ok || problems != nil || !reflect.DeepEqual(f, File{}) {
		t.Fatalf("no file: %+v %v %q", f, ok, problems)
	}
	if err := os.MkdirAll(filepath.Join(root, ".wavego"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, FileName), []byte(fullFile), 0o644); err != nil {
		t.Fatal(err)
	}
	f, ok, problems := Load(root)
	if !ok || len(problems) != 0 || len(f.Areas) != 2 || f.Staging != "https://staging.example.test" {
		t.Fatalf("%+v %v %q", f, ok, problems)
	}
	if err := os.WriteFile(filepath.Join(root, FileName), []byte("colour: blue\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok, problems = Load(root); !ok || len(problems) == 0 {
		t.Fatalf("%v %q", ok, problems)
	}
}
