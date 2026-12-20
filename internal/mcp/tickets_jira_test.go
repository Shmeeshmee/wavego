package mcp

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/jira"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

const jiraTestToken = "ATATT-mcp-test-token"

// keyedForge is the issue fake as a Jira forge: a created issue gets a numeric id and a key.
type keyedForge struct {
	*forgetest.Issues
	cfg jira.Config
	gh  core.IssueForge
}

func (k *keyedForge) CreateIssue(title, body string, labels []string) (core.Issue, error) {
	iss, err := k.Issues.CreateIssue(title, body, labels)
	iss.Number += 10000
	iss.Key = "APP-12"
	iss.URL = "https://example.atlassian.net/browse/APP-12"
	return iss, err
}

// jiraTicketsEnv is setupTickets with the repository in tickets.jira_projects and jira.New faked.
func jiraTicketsEnv(t *testing.T) (*ticketsEnv, **keyedForge) {
	t.Helper()
	e := setupTickets(t, 0)
	e.cfg.JiraProjects = map[string]string{e.repo: "APP"}
	e.cfg.JiraSite, e.cfg.JiraEmail = "https://example.atlassian.net", "name@example.com"
	t.Setenv(jira.TokenEnv, jiraTestToken)
	var made *keyedForge
	old := NewJira
	t.Cleanup(func() { NewJira = old })
	NewJira = func(c jira.Config, gh core.IssueForge) (core.IssueForge, error) {
		made = &keyedForge{Issues: forgetest.NewIssues("acc-1"), cfg: c, gh: gh}
		return made, nil
	}
	return e, &made
}

// TestTicketsCreateJira: create on a Jira repository creates the issue in the Jira project, with the
// repository's GitHub forge for DiffStat, and answers its key; a GitHub issue is not created.
func TestTicketsCreateJira(t *testing.T) {
	e, made := jiraTicketsEnv(t)
	out, isErr := e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "Fix the footer",
		"body": "The footer overlaps the table.", "merge": true})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var a struct {
		Number  int      `json:"number"`
		Key     string   `json:"key"`
		URL     string   `json:"url"`
		Labels  []string `json:"labels"`
		Warning string   `json:"warning"`
	}
	decode(t, out, &a)
	if a.Key != "APP-12" || a.Number != 10001 || a.URL != "https://example.atlassian.net/browse/APP-12" ||
		strings.Join(a.Labels, ",") != "wavego,wavego:merge" || a.Warning != "" {
		t.Fatalf("answer %s", out)
	}
	f := *made
	if f == nil || f.cfg.Project != "APP" || f.cfg.Token != jiraTestToken || f.cfg.Site != "https://example.atlassian.net" ||
		f.gh != core.IssueForge(e.forge) {
		t.Fatalf("jira.New got %+v", f)
	}
	if len(e.forge.CallLog()) != 0 {
		t.Errorf("the GitHub forge was used: %v", e.forge.CallLog())
	}
	if strings.Contains(out, jiraTestToken) {
		t.Errorf("the answer holds the token")
	}
}

// TestTicketsCreateJiraTrusted: the warning names tickets.jira_trusted when the token's account is not in it.
func TestTicketsCreateJiraTrusted(t *testing.T) {
	e, _ := jiraTicketsEnv(t)
	e.cfg.Trusted = []string{"acc-1"} // the GitHub list does not count for Jira
	e.cfg.JiraTrusted = []string{"acc-9"}
	out, isErr := e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "T", "body": "B"})
	if isErr || !strings.Contains(out, "the signed-in Jira account acc-1 is not in tickets.jira_trusted") {
		t.Fatalf("%v %s", isErr, out)
	}
}

// TestTicketsCreateJiraNoToken: without a token the create fails and says what to do.
func TestTicketsCreateJiraNoToken(t *testing.T) {
	e, _ := jiraTicketsEnv(t)
	t.Setenv(jira.TokenEnv, "")
	e.cfg.JiraTokenFile = t.TempDir() + "/jira-token"
	out, isErr := e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "T", "body": "B"})
	if !isErr || !strings.Contains(out, "run wavego tickets jira login") {
		t.Fatalf("%v %s", isErr, out)
	}
}

// TestTicketsListShowJira: list gives each Jira ticket's key and link; show finds a ticket by its key too.
func TestTicketsListShowJira(t *testing.T) {
	e, _ := jiraTicketsEnv(t)
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := tickets.Save(e.home, e.project, core.Ticket{Repo: e.repo, Number: 10042, Key: "APP-42", Source: core.TicketSourceJira,
		Title: "Jira ticket", URL: "https://example.atlassian.net/browse/APP-42", State: core.TicketReview, Updated: now}); err != nil {
		t.Fatal(err)
	}
	out, isErr := e.call(ToolTickets, map[string]any{"action": "list"})
	if isErr {
		t.Fatal(out)
	}
	var l struct {
		Tickets []struct {
			Number int    `json:"number"`
			Key    string `json:"key"`
			URL    string `json:"url"`
		} `json:"tickets"`
	}
	decode(t, out, &l)
	if len(l.Tickets) != 1 || l.Tickets[0].Key != "APP-42" || l.Tickets[0].Number != 10042 ||
		l.Tickets[0].URL != "https://example.atlassian.net/browse/APP-42" {
		t.Fatalf("list %s", out)
	}
	for _, in := range []map[string]any{{"key": "app-42"}, {"number": 10042}} {
		in["action"], in["repo"] = "show", e.repo
		out, isErr = e.call(ToolTickets, in)
		if isErr || !strings.Contains(out, `"key":"APP-42"`) {
			t.Errorf("show %v: %s", in, out)
		}
	}
	out, isErr = e.call(ToolTickets, map[string]any{"action": "show", "repo": e.repo, "key": "APP-1"})
	if !isErr || !strings.Contains(out, "no ticket APP-1 in") {
		t.Errorf("unknown key: %s", out)
	}
}

// TestTicketForgeGitHubUnchanged: a repository not in tickets.jira_projects gets its GitHub forge, and
// jira.New is not called.
func TestTicketForgeGitHubUnchanged(t *testing.T) {
	e, made := jiraTicketsEnv(t)
	cfg := *e.cfg
	cfg.JiraProjects = map[string]string{"/home/user/src/other": "APP"}
	f, err := TicketForge(cfg, e.repo, IssueForge)
	if err != nil || f != core.IssueForge(e.forge) || *made != nil {
		t.Fatalf("%T %v, jira made %v", f, err, *made)
	}
	if _, err := TicketForge(cfg, e.repo, nil); err == nil || !strings.Contains(err.Error(), "GitHub is not available") {
		t.Errorf("no GitHub: %v", err)
	}
}

// TestTicketsCreateJiraHTTP: create on a Jira repository against an httptest Jira. Skipped while the jira
// client is not built in this tree.
func TestTicketsCreateJiraHTTP(t *testing.T) {
	e := setupTickets(t, 0)
	var created map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("name@example.com:"+jiraTestToken))
		if r.Header.Get("Authorization") != want {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/myself":
			_, _ = w.Write([]byte(`{"accountId":"acc-1","displayName":"Test User"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &created)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"10012","key":"APP-12","self":"` + "http://" + r.Host + `/rest/api/3/issue/10012"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/10012"):
			_, _ = w.Write([]byte(`{"id":"10012","key":"APP-12","fields":{"summary":"Fix the footer","labels":["wavego"],` +
				`"status":{"name":"To Do","statusCategory":{"key":"new"}},"updated":"2026-12-01T09:00:00.000+0000",` +
				`"reporter":{"accountId":"acc-1","displayName":"Test User"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	e.cfg.JiraProjects = map[string]string{e.repo: "APP"}
	e.cfg.JiraSite, e.cfg.JiraEmail = srv.URL, "name@example.com"
	t.Setenv(jira.TokenEnv, jiraTestToken)
	if _, err := jira.New(jira.Config{Site: srv.URL, Email: "name@example.com", Token: jiraTestToken, Project: "APP"}, e.forge); err != nil &&
		strings.Contains(err.Error(), "not built yet") {
		t.Skip("the jira client is not built in this tree")
	}
	out, isErr := e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "Fix the footer", "body": "It overlaps."})
	if isErr || !strings.Contains(out, `"key":"APP-12"`) || !strings.Contains(out, "/browse/APP-12") {
		t.Fatalf("%v %s", isErr, out)
	}
	if created == nil || strings.Contains(out, jiraTestToken) {
		t.Errorf("created %v, out %s", created, out)
	}
}
