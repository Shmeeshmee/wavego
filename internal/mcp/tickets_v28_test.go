package mcp

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// ticketsEnv is the MCP server with tickets enabled for its temporary repository, backed by the issue fake.
type ticketsEnv struct {
	*env
	home    string
	project string
	forge   *forgetest.Issues
	cfg     *config.Tickets
}

func setupTickets(t *testing.T, wait time.Duration) *ticketsEnv {
	t.Helper()
	e := setup(t, wait)
	te := &ticketsEnv{env: e, home: os.Getenv("WAVEGO_HOME"), forge: forgetest.NewIssues("owner")}
	p, err := e.st.ProjectName(e.repo)
	if err != nil {
		t.Fatal(err)
	}
	te.project = p
	cfg := config.Default().Tickets
	cfg.Repos = []string{e.repo}
	te.cfg = &cfg
	oldLoad, oldForge := loadTickets, IssueForge
	t.Cleanup(func() { loadTickets, IssueForge = oldLoad, oldForge })
	loadTickets = func() (config.Tickets, string, error) { return *te.cfg, te.home, nil }
	IssueForge = func(repo string) (core.IssueForge, error) {
		if repo != e.repo {
			t.Errorf("forge asked for %s, want %s", repo, e.repo)
		}
		return te.forge, nil
	}
	return te
}

func decode(t *testing.T, out string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(out), v); err != nil {
		t.Fatalf("answer is not JSON: %v: %s", err, out)
	}
}

func TestTicketsCreate(t *testing.T) {
	e := setupTickets(t, 0)
	out, isErr := e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "Fix the footer",
		"body": "The footer overlaps the table."})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var a struct {
		Number  int      `json:"number"`
		URL     string   `json:"url"`
		Labels  []string `json:"labels"`
		Next    string   `json:"next"`
		Warning string   `json:"warning"`
	}
	decode(t, out, &a)
	if a.Number != 1 || a.URL == "" || !slices.Equal(a.Labels, []string{"wavego"}) {
		t.Fatalf("answer %s", out)
	}
	if !strings.Contains(a.Next, "next poll (within the hour, or now with wave_tickets poll) picks it up") {
		t.Fatalf("the answer does not say the poll picks it up: %s", out)
	}
	if a.Warning != "" {
		t.Fatalf("a warning with no trusted list: %s", out)
	}
	if got := e.forge.Labels(1); !slices.Equal(got, []string{"wavego"}) {
		t.Fatalf("labels %v", got)
	}
	if c := e.forge.Created[0]; c.Title != "Fix the footer" || c.Body != "The footer overlaps the table." {
		t.Fatalf("created %+v", c)
	}
	// L3: the label was put on by the signed-in owner.
	if who, _, ok, _ := e.forge.LabeledBy(1, "wavego"); !ok || who != "owner" {
		t.Fatalf("labelled by %q %v", who, ok)
	}

	// merge: both labels.
	out, isErr = e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "Bump the copy",
		"body": "x", "merge": true})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	decode(t, out, &a)
	if a.Number != 2 || !slices.Equal(a.Labels, []string{"wavego", "wavego:merge"}) {
		t.Fatalf("answer %s", out)
	}
	got := e.forge.Labels(2)
	slices.Sort(got)
	if !slices.Equal(got, []string{"wavego", "wavego:merge"}) {
		t.Fatalf("labels %v", got)
	}
	if who, _, ok, _ := e.forge.LabeledBy(2, "wavego:merge"); !ok || who != "owner" {
		t.Fatalf("merge label by %q %v", who, ok)
	}

	// A login outside tickets.trusted is warned about.
	e.cfg.Trusted = []string{"someone-else"}
	out, isErr = e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "t", "body": "b"})
	if isErr || !strings.Contains(out, "not in tickets.trusted") {
		t.Fatalf("no trusted warning: %v %s", isErr, out)
	}

	// No title.
	if out, isErr := e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": " "}); !isErr ||
		!strings.Contains(out, "title") {
		t.Fatalf("no title accepted: %v %s", isErr, out)
	}
	// A forge failure is a tool error with its message.
	e.forge.Errs["CreateIssue"] = errors.New("gh: not signed in")
	if out, isErr := e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "t"}); !isErr ||
		!strings.Contains(out, "not signed in") {
		t.Fatalf("failure not reported: %v %s", isErr, out)
	}
	if len(e.runner.Calls()) != 0 {
		t.Fatalf("create executed wavego: %v", e.runner.Lines())
	}
}

func TestTicketsRefused(t *testing.T) {
	e := setupTickets(t, 0)
	// An allowed repository that is not in tickets.repos: refused with the reason, nothing created.
	e.cfg.Repos = []string{t.TempDir()}
	out, isErr := e.call(ToolTickets, map[string]any{"action": "create", "repo": e.repo, "title": "t"})
	if !isErr || !strings.Contains(out, "not in tickets.repos") || !strings.Contains(out, "add it to tickets.repos") {
		t.Fatalf("not refused with the reason: %v %s", isErr, out)
	}
	if len(e.forge.Created) != 0 {
		t.Fatalf("an issue was created: %+v", e.forge.Created)
	}
	// Tickets off.
	e.cfg.Repos = nil
	for _, action := range []string{"create", "list", "show", "poll"} {
		out, isErr := e.call(ToolTickets, map[string]any{"action": action, "repo": e.repo, "title": "t", "number": 1})
		if !isErr || !strings.Contains(out, "tickets are off") {
			t.Fatalf("%s with tickets off: %v %s", action, isErr, out)
		}
	}
	// A bad action, and show without repo.
	if out, isErr := e.call(ToolTickets, map[string]any{"action": "close"}); !isErr || !strings.Contains(out, "create, list, show or poll") {
		t.Fatalf("bad action: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolTickets, map[string]any{"action": "show", "number": 1}); !isErr || !strings.Contains(out, "give repo") {
		t.Fatalf("show without repo: %v %s", isErr, out)
	}
}

func TestTicketsListAndShow(t *testing.T) {
	e := setupTickets(t, 0)
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	for _, tk := range []core.Ticket{
		{Repo: e.repo, Number: 3, Title: "Fix the footer", URL: "https://forge.test/owner/repo/issues/3",
			State: core.TicketRunning, Run: "p1-20261214-090000", CostUSD: 1.25, Updated: at, Summary: "one package",
			Files: []string{"web/footer.go"}, Plan: "issue-3"},
		{Repo: e.repo, Number: 5, Title: "Rename the flag", State: core.TicketQuestion, Merge: true,
			Questions: []string{"Keep the old name as an alias?"}, Updated: at},
		{Repo: e.repo, Number: 7, Title: "Old one", State: core.TicketReview, PR: 41, CostUSD: 2, Updated: at},
	} {
		if err := tickets.Save(e.home, e.project, tk); err != nil {
			t.Fatal(err)
		}
	}
	out, isErr := e.call(ToolTickets, map[string]any{"action": "list"})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var l struct {
		Tickets []ticketOut `json:"tickets"`
		Count   int         `json:"count"`
		Cost    float64     `json:"cost_usd"`
	}
	decode(t, out, &l)
	if l.Count != 3 || len(l.Tickets) != 3 || l.Cost != 3.25 {
		t.Fatalf("list %s", out)
	}
	if tk := l.Tickets[0]; tk.Number != 3 || tk.State != core.TicketRunning || tk.Run != "p1-20261214-090000" ||
		tk.CostUSD != 1.25 || tk.Summary != "" {
		t.Fatalf("first %+v", tk)
	}
	if tk := l.Tickets[2]; tk.PR != 41 || tk.State != core.TicketReview {
		t.Fatalf("third %+v", tk)
	}
	if !l.Tickets[1].Merge {
		t.Fatalf("merge not shown: %+v", l.Tickets[1])
	}

	// By repository and state.
	out, isErr = e.call(ToolTickets, map[string]any{"action": "list", "repo": e.repo, "state": "question"})
	decode(t, out, &l)
	if isErr || l.Count != 1 || l.Tickets[0].Number != 5 {
		t.Fatalf("filtered list %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolTickets, map[string]any{"action": "list", "state": "lost"}); !isErr || !strings.Contains(out, "picked, planning") {
		t.Fatalf("bad state: %v %s", isErr, out)
	}
	out, _ = e.call(ToolTickets, map[string]any{"action": "list", "state": "merged"})
	decode(t, out, &l)
	if l.Count != 0 || l.Tickets == nil || !strings.Contains(out, "no tickets yet") {
		t.Fatalf("empty list %s", out)
	}

	// show: the plan summary, questions, run and the issue's last comment.
	e.forge.Add(core.Issue{Number: 5, Title: "Rename the flag", Comments: []core.IssueComment{
		{Author: "wavego-bot", Bot: true, Body: "Questions before planning: ...", At: at},
		{Author: "owner", Body: "Yes, keep the alias.", At: at.Add(time.Hour)},
	}})
	out, isErr = e.call(ToolTickets, map[string]any{"action": "show", "repo": e.repo, "number": 5})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var sh struct {
		Ticket      ticketOut  `json:"ticket"`
		LastComment commentOut `json:"last_comment"`
	}
	decode(t, out, &sh)
	if sh.Ticket.Number != 5 || !slices.Equal(sh.Ticket.Questions, []string{"Keep the old name as an alias?"}) ||
		sh.LastComment.Author != "owner" || sh.LastComment.Body != "Yes, keep the alias." {
		t.Fatalf("show %s", out)
	}
	out, _ = e.call(ToolTickets, map[string]any{"action": "show", "repo": e.repo, "number": 3})
	decode(t, out, &sh)
	if sh.Ticket.Summary != "one package" || sh.Ticket.Run != "p1-20261214-090000" || sh.Ticket.Plan != "issue-3" ||
		!strings.Contains(out, "last_comment_error") {
		t.Fatalf("show without the issue on the forge %s", out)
	}
	if out, isErr := e.call(ToolTickets, map[string]any{"action": "show", "repo": e.repo, "number": 9}); !isErr ||
		!strings.Contains(out, "no ticket #9") {
		t.Fatalf("missing ticket: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolTickets, map[string]any{"action": "show", "repo": e.repo}); !isErr ||
		!strings.Contains(out, "needs number") {
		t.Fatalf("show without number: %v %s", isErr, out)
	}
}

func TestTicketsPoll(t *testing.T) {
	e := setupTickets(t, 100*time.Millisecond)
	e.runner.On("/bin/wavego tickets poll", core.Response{Stdout: "picked #3\n"})
	out, isErr := e.call(ToolTickets, map[string]any{"action": "poll", "repo": e.repo})
	if isErr || !strings.Contains(out, "picked #3") || !strings.Contains(out, `"poll":"done"`) {
		t.Fatalf("poll: %v %s", isErr, out)
	}
	calls := e.runner.Calls()
	if got, want := calls[0].Line(), "/bin/wavego tickets poll --repo "+e.repo; got != want || calls[0].Dir != e.repo {
		t.Fatalf("ran %q in %s, want %q", got, calls[0].Dir, want)
	}

	// A poll still going: answered at once, left to run.
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	e.runner.OnFunc("/bin/wavego tickets poll", func(core.Call) core.Response { <-block; return core.Response{} })
	t0 := time.Now()
	out, isErr = e.call(ToolTickets, map[string]any{"action": "poll"})
	if isErr || !strings.Contains(out, "started in the background") {
		t.Fatalf("poll in the background: %v %s", isErr, out)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("poll waited %s", d)
	}
	if got, want := e.runner.Calls()[1].Line(), "/bin/wavego tickets poll"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}
}

func TestTicketsPollFails(t *testing.T) {
	e := setupTickets(t, time.Second)
	e.runner.On("/bin/wavego tickets poll", core.Response{Stderr: "wavego: tickets: gh is not signed in\n", Exit: 1})
	out, isErr := e.call(ToolTickets, map[string]any{"action": "poll"})
	if !isErr || !strings.Contains(out, "not signed in") {
		t.Fatalf("failure not reported: %v %s", isErr, out)
	}
}

// TestTicketsDescription: the description says when to use each action.
func TestTicketsDescription(t *testing.T) {
	d := ticketsDef.Description
	for _, want := range []string{"Use create when", "Use list to", "show for", "poll to run one poll",
		"set merge only when"} {
		if !strings.Contains(d, want) {
			t.Errorf("the description does not say %q: %s", want, d)
		}
	}
	i := slices.Index(Tools, ToolTickets)
	if i < 0 || toolDefs[i].Name != ToolTickets {
		t.Fatalf("wave_tickets is not a tool listed in the order of Tools: %v", Tools)
	}
}
