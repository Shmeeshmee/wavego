package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/testrun"
)

// TestTestCommand: wavego test takes --local or --staging, --area again and again, --commit and --detach, no
// argument, and hands them to the test run; --check goes to the check.
func TestTestCommand(t *testing.T) {
	cmd, _, err := NewRoot("test").Find([]string{"test"})
	if err != nil || cmd.Name() != "test" {
		t.Fatalf("%v %v", cmd, err)
	}
	for _, f := range []string{"local", "staging", "area", "commit", "detach", "check"} {
		if cmd.Flags().Lookup(f) == nil {
			t.Errorf("no --%s", f)
		}
	}
	var got []testrun.Options
	checked := 0
	oldStart, oldCheck := startTest, checkTests
	startTest = func(_ *cobra.Command, o testrun.Options) error { got = append(got, o); return nil }
	checkTests = func(*cobra.Command) error { checked++; return nil }
	t.Cleanup(func() { startTest, checkTests = oldStart, oldCheck })
	for _, args := range [][]string{
		{"test", "--local", "--area", "auth", "--area", " ", "--area", " api ", "--commit", " abc ", "--detach"},
		{"test", "--staging"},
		{"test"},
		{"test", "--check"},
	} {
		if _, errOut, code := run(t, args...); code != 0 {
			t.Fatalf("%v: code %d: %q", args, code, errOut)
		}
	}
	want := []testrun.Options{
		{Where: testrun.WhereLocal, Areas: []string{"auth", "api"}, Commit: "abc", Detach: true},
		{Where: testrun.WhereStaging},
		{},
	}
	if !reflect.DeepEqual(got, want) || checked != 1 {
		t.Errorf("options %+v, want %+v; checked %d", got, want, checked)
	}
	for _, args := range [][]string{{"test", "--local", "--staging"}, {"test", "extra"}} {
		if _, errOut, code := run(t, args...); code == 0 || errOut == "" {
			t.Errorf("%v: code %d %q", args, code, errOut)
		}
	}
}

// TestTestCommandNoFile: in a repository with no TESTS.md, wavego test fails with a usage message and makes
// no run.
func TestTestCommandNoFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("WAVEGO_CONFIG", filepath.Join(dir, "none.toml"))
	repo := filepath.Join(dir, "app")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Skipf("git init: %v %s", err, out)
	}
	t.Chdir(repo)
	if _, errOut, code := run(t, "test", "--staging"); code == 0 || !strings.Contains(errOut, testrun.FileName) {
		t.Errorf("code %d %q", code, errOut)
	}
}

// TestTestArgs: the background process gets the checked request spelled out.
func TestTestArgs(t *testing.T) {
	got := testArgs(testrun.Options{Where: testrun.WhereStaging, Commit: "abc", Areas: []string{"Auth", "Sign in"},
		Since: "def", After: testrun.Link{Deploy: "deploy-1", Flow: "flow-2"}})
	want := []string{"test", "--staging", "--commit", "abc", "--area", "Auth", "--area", "Sign in", "--since", "def",
		"--after-deploy", "deploy-1", "--after-flow", "flow-2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
	// The hidden flags read them back.
	var o testrun.Options
	oldStart := startTest
	startTest = func(_ *cobra.Command, x testrun.Options) error { o = x; return nil }
	t.Cleanup(func() { startTest = oldStart })
	if _, errOut, code := run(t, got...); code != 0 {
		t.Fatalf("%d %s", code, errOut)
	}
	if o.Since != "def" || o.After.Deploy != "deploy-1" || o.After.Flow != "flow-2" || o.Where != testrun.WhereStaging ||
		!reflect.DeepEqual(o.Areas, []string{"Auth", "Sign in"}) {
		t.Errorf("%+v", o)
	}
}

// TestTestDetach: a detached test run prints and returns its run once the background process names it; a
// request left to the run that runs prints the background's line.
func TestTestDetach(t *testing.T) {
	for _, c := range []struct{ log, want, id string }{
		{"10:00:00 test test-20261220-100000: abc1234 of app on staging\n", "test test-20261220-100000 started in the background (unit ", "test-20261220-100000"},
		{"10:00:00 test: a test run of /src/app on staging runs; abc1234 waits for it\n", "abc1234 waits for it", ""},
	} {
		t.Setenv("WAVEGO_HOME", t.TempDir())
		t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
		var got []bg.Options
		old, oldActive := startDetached, landUnitActive
		startDetached = func(o bg.Options) (string, string, error) {
			got = append(got, o)
			_ = os.WriteFile(o.LogPath, []byte(c.log), 0o644)
			return bg.HowUnit, "", nil
		}
		landUnitActive = func(string) bool { return false }
		var out bytes.Buffer
		id, err := detachTest(&out, "/src/app", testrun.Options{Where: testrun.WhereStaging, Commit: "abc1234"})
		startDetached, landUnitActive = old, oldActive
		if err != nil || id != c.id || !strings.Contains(out.String(), c.want) {
			t.Errorf("%q %v %q lacks %q", id, err, out.String(), c.want)
		}
		o := got[0]
		if !strings.HasPrefix(o.Unit, "wavego-test-") || strings.Contains(o.Unit, ".") || !contains(o.Env, testChildEnv+"=1") ||
			o.Dir != "/src/app" || !reflect.DeepEqual(o.Argv[1:], []string{"test", "--staging", "--commit", "abc1234"}) {
			t.Errorf("options %+v", o)
		}
	}
}

// TestTestDeps: the sessions go through the machine's queue when there is one, the findings through the forge
// when it files issues.
func TestTestDeps(t *testing.T) {
	d := sched.Deps{Repo: fakeRootRepo{root: "/src/app"}}
	if td := testDeps(d, nil, nil); td.Leaser != nil || td.Issues != nil {
		t.Errorf("no queue: %+v", td)
	}
}

// TestTestDepsPlainForge: a forge that files no issues (the gh forge of newForge) gets the repository's issue
// forge, so `wavego test` files its findings.
func TestTestDepsPlainForge(t *testing.T) {
	iss := forgetest.NewIssues("bot")
	old := newIssues
	t.Cleanup(func() { newIssues = old })
	var root string
	newIssues = func(r string) core.IssueForge { root = r; return iss }
	d := sched.Deps{Repo: fakeRootRepo{root: "/src/app"}}
	if td := testDeps(d, forgetest.New("bot"), nil); td.Issues != iss || root != "/src/app" {
		t.Errorf("plain forge: Issues %v, root %q", td.Issues, root)
	}
}

// TestTestDepsJira: a repository of tickets.jira_projects files its findings through its Jira project, never on
// GitHub; when Jira cannot be reached it files them nowhere, with a warning.
func TestTestDepsJira(t *testing.T) {
	old := testJira
	t.Cleanup(func() { testJira = old })
	var jira core.IssueForge = forgetest.NewIssues("bot")
	testJira = func(tk config.Tickets, repo string) (core.IssueForge, error) { return jira, nil }
	d := sched.Deps{Repo: fakeRootRepo{root: "/src/app"}}
	d.Cfg.Tickets.JiraProjects = map[string]string{"/src/app": "APP"}
	gh := issueForge{forgetest.New("bot"), forgetest.NewIssues("bot")}
	var out bytes.Buffer
	if td := testDeps(d, gh, &out); td.Jira != jira || td.Issues != nil {
		t.Errorf("mapped repository: Jira %v, Issues %v", td.Jira, td.Issues)
	}
	testJira = func(tk config.Tickets, repo string) (core.IssueForge, error) { return nil, errors.New("no token") }
	if td := testDeps(d, gh, &out); td.Jira != nil || td.Issues != nil || !strings.Contains(out.String(), "no token") {
		t.Errorf("unreachable Jira: %+v, %q", td, out.String())
	}
	d.Cfg.Tickets.JiraProjects = nil
	if td := testDeps(d, gh, &out); td.Jira != nil || td.Issues == nil {
		t.Errorf("GitHub repository: %+v", td)
	}
}

// issueForge is a forge that also files issues, as the gh forge does.
type issueForge struct {
	*forgetest.Fake
	*forgetest.Issues
}

func (f issueForge) Me() (string, error) { return f.Fake.Me() }

type fakeRootRepo struct {
	core.Repo
	root string
}

func (r fakeRootRepo) Root() string { return r.root }
