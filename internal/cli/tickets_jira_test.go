package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/jira"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

const jiraSecret = "ATATT-cli-test-token"

// jiraForge is what the fake jira.New returns: the issue fake, with the config and the GitHub forge it got.
type jiraForge struct {
	*forgetest.Issues
	cfg jira.Config
	gh  core.IssueForge
}

func fakeJiraNew(t *testing.T) {
	t.Helper()
	old := mcp.NewJira
	t.Cleanup(func() { mcp.NewJira = old })
	mcp.NewJira = func(c jira.Config, gh core.IssueForge) (core.IssueForge, error) {
		return &jiraForge{Issues: forgetest.NewIssues("acc-1"), cfg: c, gh: gh}, nil
	}
}

func jiraTickets(file string) config.Tickets {
	tk := config.Default().Tickets
	tk.Repos = []string{"/home/user/src/app", "/home/user/src/lib"}
	tk.JiraProjects = map[string]string{"/home/user/src/app": "APP"}
	tk.JiraSite, tk.JiraEmail, tk.JiraTokenFile = "https://example.atlassian.net", "name@example.com", file
	return tk
}

// TestTicketSourceChoice: the factory gives the Jira forge, with the repository's GitHub forge, for a
// repository of tickets.jira_projects, and the GitHub forge for every other one.
func TestTicketSourceChoice(t *testing.T) {
	fakeJiraNew(t)
	t.Setenv(jira.TokenEnv, jiraSecret)
	gh := map[string]*forgetest.Issues{}
	old := ticketForge
	t.Cleanup(func() { ticketForge = old })
	ticketForge = func(r string) (core.IssueForge, error) {
		gh[r] = forgetest.NewIssues("owner")
		return gh[r], nil
	}
	tk := jiraTickets("")
	tk.JiraDone, tk.JiraTrusted = "Ship", []string{"acc-2"}
	cfg := config.Default()
	cfg.Tickets = tk
	src := ticketDeps(cfg).Forge

	f, err := src("/home/user/src/app")
	if err != nil {
		t.Fatal(err)
	}
	jf, ok := f.(*jiraForge)
	if !ok {
		t.Fatalf("app: %T, want the Jira forge", f)
	}
	want := jira.Config{Site: "https://example.atlassian.net", Email: "name@example.com", Token: jiraSecret, Project: "APP",
		Done: "Ship", Trusted: []string{"acc-2"}}
	if jf.cfg.Site != want.Site || jf.cfg.Email != want.Email || jf.cfg.Token != want.Token || jf.cfg.Project != want.Project ||
		jf.cfg.Done != want.Done || len(jf.cfg.Trusted) != 1 || jf.cfg.Trusted[0] != "acc-2" {
		t.Errorf("config %+v", jf.cfg)
	}
	if jf.gh == nil || jf.gh != core.IssueForge(gh["/home/user/src/app"]) {
		t.Errorf("the Jira forge did not get the repository's GitHub forge: %v", jf.gh)
	}

	f, err = src("/home/user/src/lib")
	if err != nil || f != core.IssueForge(gh["/home/user/src/lib"]) {
		t.Errorf("lib: %T %v, want the GitHub forge", f, err)
	}
}

// TestTicketSourceNoToken: a Jira repository without a token is an error that says what to do and holds no
// token; a GitHub repository is not touched by it.
func TestTicketSourceNoToken(t *testing.T) {
	fakeJiraNew(t)
	t.Setenv(jira.TokenEnv, "")
	file := filepath.Join(t.TempDir(), "jira-token")
	if err := os.WriteFile(file, []byte(jiraSecret), 0o644); err != nil {
		t.Fatal(err)
	}
	old := ticketForge
	t.Cleanup(func() { ticketForge = old })
	ticketForge = func(string) (core.IssueForge, error) { return forgetest.NewIssues("owner"), nil }
	src := ticketSource(jiraTickets(file))
	_, err := src("/home/user/src/app")
	if err == nil || !strings.Contains(err.Error(), "chmod 600 "+file) || strings.Contains(err.Error(), jiraSecret) {
		t.Errorf("app: %v", err)
	}
	if _, err := src("/home/user/src/lib"); err != nil {
		t.Errorf("lib: %v", err)
	}
}

// fakeCheck accepts the token good and answers each project but MISSING.
func fakeCheck(t *testing.T) *[]jira.Config {
	t.Helper()
	var calls []jira.Config
	old := jiraCheck
	t.Cleanup(func() { jiraCheck = old })
	jiraCheck = func(_ context.Context, c jira.Config) (jira.CheckResult, error) {
		calls = append(calls, c)
		if c.Token != "good" {
			return jira.CheckResult{}, errors.New("jira: GET /rest/api/3/myself: 401 Unauthorized: Client must be authenticated")
		}
		if c.Project == "MISSING" {
			return jira.CheckResult{}, errors.New("jira: GET /rest/api/3/project/MISSING: 404 Not Found: No project could be found")
		}
		res := jira.CheckResult{AccountID: "acc-1", Name: "Test User"}
		if c.Project != "" {
			res.ProjectName = "Project " + c.Project
		}
		return res, nil
	}
	return &calls
}

// TestJiraLogin: login checks the token with /myself, then writes it with mode 0600, replacing a loose file,
// and prints the account.
func TestJiraLogin(t *testing.T) {
	calls := fakeCheck(t)
	t.Setenv(jira.TokenEnv, "")
	file := filepath.Join(t.TempDir(), "conf", "jira-token")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errw bytes.Buffer
	if err := jiraLogin(context.Background(), jiraTickets(file), strings.NewReader("  good \n"), &out, &errw); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(file)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", fi.Mode(), err)
	}
	if b, _ := os.ReadFile(file); string(b) != "good\n" {
		t.Errorf("file %q", b)
	}
	if len(*calls) != 1 || (*calls)[0].Token != "good" || (*calls)[0].Project != "" || (*calls)[0].Email != "name@example.com" {
		t.Errorf("calls %+v", *calls)
	}
	want := "signed in to https://example.atlassian.net as Test User (account id acc-1); the token is in " + file + " (mode 0600)\n"
	if out.String() != want || strings.Contains(out.String()+errw.String(), "good") {
		t.Errorf("out %q err %q", out.String(), errw.String())
	}
	if got, err := jira.Token(func(string) string { return "" }, file); err != nil || got != "good" {
		t.Errorf("the token does not read back: %q %v", got, err)
	}
}

// TestJiraLoginRefused: a token /myself rejects is not written, and the error does not hold it; no site, no
// token on stdin are usage errors.
func TestJiraLoginRefused(t *testing.T) {
	fakeCheck(t)
	file := filepath.Join(t.TempDir(), "jira-token")
	var out, errw bytes.Buffer
	err := jiraLogin(context.Background(), jiraTickets(file), strings.NewReader(jiraSecret+"\n"), &out, &errw)
	if err == nil || !strings.Contains(err.Error(), "nothing is written") || !strings.Contains(err.Error(), "401") ||
		strings.Contains(err.Error(), jiraSecret) || strings.Contains(out.String()+errw.String(), jiraSecret) {
		t.Fatalf("err %v out %q", err, out.String())
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the refused token was written: %v", err)
	}
	tk := jiraTickets(file)
	tk.JiraSite = ""
	if err := jiraLogin(context.Background(), tk, strings.NewReader("good\n"), &out, &errw); !isUsage(err) ||
		!strings.Contains(err.Error(), "tickets.jira_site") {
		t.Errorf("no site: %v", err)
	}
	if err := jiraLogin(context.Background(), jiraTickets(file), strings.NewReader("\n"), &out, &errw); !isUsage(err) ||
		!strings.Contains(err.Error(), "no token on stdin") {
		t.Errorf("empty stdin: %v", err)
	}
}

// TestJiraLoginHTTP: login against an httptest Jira whose /myself takes only one token. Skipped while the
// jira client is not built in this tree.
func TestJiraLoginHTTP(t *testing.T) {
	good := "httptest-good-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("name@example.com:"+good))
		if r.URL.Path != "/rest/api/3/myself" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"errorMessages":["Client must be authenticated to access this resource."]}`))
			return
		}
		_, _ = w.Write([]byte(`{"accountId":"acc-1","displayName":"Test User","emailAddress":"name@example.com"}`))
	}))
	defer srv.Close()
	tk := jiraTickets(filepath.Join(t.TempDir(), "jira-token"))
	tk.JiraSite = srv.URL
	if _, err := jira.Check(context.Background(), jira.Config{Site: srv.URL, Email: tk.JiraEmail, Token: good}); err != nil &&
		strings.Contains(err.Error(), "not built yet") {
		t.Skip("the jira client is not built in this tree")
	}
	var out, errw bytes.Buffer
	if err := jiraLogin(context.Background(), tk, strings.NewReader("wrong-token\n"), &out, &errw); err == nil ||
		strings.Contains(err.Error(), "wrong-token") {
		t.Errorf("wrong token: %v", err)
	}
	if _, err := os.Stat(tk.JiraTokenFile); !os.IsNotExist(err) {
		t.Errorf("the refused token was written: %v", err)
	}
	if err := jiraLogin(context.Background(), tk, strings.NewReader(good+"\n"), &out, &errw); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(tk.JiraTokenFile); err != nil || fi.Mode().Perm() != 0o600 || !strings.Contains(out.String(), "acc-1") {
		t.Errorf("%v %v %q", fi, err, out.String())
	}
}

// TestJiraCheckOutput: check shows the site, the account, each project, the labels, the trusted accounts and
// the transition, and fails when a project does not exist.
func TestJiraCheckOutput(t *testing.T) {
	fakeCheck(t)
	tk := jiraTickets("/home/user/.config/wavego/jira-token")
	tk.JiraProjects["/home/user/src/lib"] = "MISSING"
	token := func(func(string) string, string) (string, error) { return "good", nil }
	var out bytes.Buffer
	err := jiraCheckCmd(context.Background(), tk, "", token, &out)
	want := `site: https://example.atlassian.net
account: Test User (account id acc-1), name@example.com
project APP (/home/user/src/app): exists, "Project APP"
project MISSING (/home/user/src/lib): not found: jira: GET /rest/api/3/project/MISSING: 404 Not Found: No project could be found
  fix the key in tickets.jira_projects, or give the account access to the project
labels: wavego (tickets.label), wavego:merge (tickets.merge_label), wavego:working, wavego:question, wavego:review, wavego:blocked, wavego:merged; Jira makes each on first use
trusted: the label counts from the token's account (acc-1) only (no tickets.jira_trusted)
on merge: the ticket takes its first transition to a Done status
`
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
	if err == nil || err.Error() != "jira check failed: 1 of 2 projects" {
		t.Errorf("err %v", err)
	}

	out.Reset()
	tk.JiraDone, tk.JiraTrusted = config.JiraDoneOff, []string{"acc-1", "acc-2"}
	if err := jiraCheckCmd(context.Background(), tk, "/home/user/src/app", token, &out); err != nil {
		t.Fatalf("one repo: %v", err)
	}
	for _, w := range []string{"project APP", "trusted: the label counts from acc-1, acc-2", "stays as it is (tickets.jira_done = off)"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("no %q in %s", w, out.String())
		}
	}
	if strings.Contains(out.String(), "MISSING") {
		t.Errorf("the other repository is checked: %s", out.String())
	}
	if err := jiraCheckCmd(context.Background(), tk, "/home/user/src/other", token, &out); !isUsage(err) {
		t.Errorf("a repository not in jira_projects: %v", err)
	}
}

// TestJiraCheckFailures: no token, a refused token, and no Jira repository at all.
func TestJiraCheckFailures(t *testing.T) {
	fakeCheck(t)
	tk := jiraTickets("/home/user/.config/wavego/jira-token")
	var out bytes.Buffer
	noTok := func(func(string) string, string) (string, error) {
		return "", errors.New("jira: no token: /home/user/.config/wavego/jira-token does not exist; run wavego tickets jira login")
	}
	if err := jiraCheckCmd(context.Background(), tk, "", noTok, &out); err == nil || !strings.Contains(out.String(), "run wavego tickets jira login") {
		t.Errorf("no token: %v %s", err, out.String())
	}
	out.Reset()
	bad := func(func(string) string, string) (string, error) { return jiraSecret, nil }
	if err := jiraCheckCmd(context.Background(), tk, "", bad, &out); err == nil || !strings.Contains(out.String(), "refused") ||
		strings.Contains(out.String(), jiraSecret) || strings.Contains(out.String(), "project APP") {
		t.Errorf("refused: %v %s", err, out.String())
	}
	out.Reset()
	tk.JiraProjects = map[string]string{}
	if err := jiraCheckCmd(context.Background(), tk, "", bad, &out); err != nil || out.String() != "no repository uses Jira: tickets.jira_projects is empty\n" {
		t.Errorf("none: %v %q", err, out.String())
	}
}

// TestPrintTicketsKey: the list shows the Jira key of a Jira ticket and #n of a GitHub one.
func TestPrintTicketsKey(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	err := printTickets(&out, []core.Ticket{
		{Repo: "/home/user/src/app", Number: 10042, Key: "APP-12", Source: core.TicketSourceJira, Title: "Jira one", State: core.TicketPicked, Updated: now},
		{Repo: "/home/user/src/lib", Number: 7, Title: "GitHub one", State: core.TicketPicked, Updated: now},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if !strings.Contains(lines[1], " APP-12 ") || strings.Contains(lines[1], "10042") || !strings.Contains(lines[2], " #7 ") {
		t.Errorf("%s", out.String())
	}
}

// TestTicketsJiraCommand: `wavego tickets jira check` is wired in and says so when no repository uses Jira.
func TestTicketsJiraCommand(t *testing.T) {
	ticketsEnv(t)
	out, errOut, code := runTickets("jira", "check")
	if code != 0 || out != "no repository uses Jira: tickets.jira_projects is empty\n" {
		t.Errorf("code %d %q %q", code, out, errOut)
	}
}

func isUsage(err error) bool {
	var u *core.UsageError
	return errors.As(err, &u)
}
