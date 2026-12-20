package mcp

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/jira"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// wave_tickets (v2.8 SPEC §8 M1): create a ticket as a labelled GitHub issue (or, for a repository of
// tickets.jira_projects, a labelled Jira issue, v2.15 J6), list and show the tickets the poll keeps, and start
// a poll now.

// ToolTickets is the tool that creates, lists and shows tickets and starts a poll.
const ToolTickets = "wave_tickets"

// IssueForge returns the issue forge of a repository, signed in as the owner (internal/forge with gh); the
// command that starts the server sets it. Nil: create and show say GitHub is not available in this server.
var IssueForge func(repo string) (core.IssueForge, error)

// NewJira makes the forge of one Jira project (jira.New); tests replace it.
var NewJira = jira.New

// JiraConfig is the Jira client's config for repo, a repository of tickets.jira_projects, with the token read
// (WAVEGO_JIRA_TOKEN, else tickets.jira_token_file). An error never holds the token.
func JiraConfig(cfg config.Tickets, repo string) (jira.Config, error) {
	key := cfg.JiraProject(repo)
	if key == "" {
		return jira.Config{}, fmt.Errorf("%s is not in tickets.jira_projects", repo)
	}
	tok, err := jira.Token(nil, cfg.JiraTokenFile)
	if err != nil {
		return jira.Config{}, err
	}
	return jira.Config{Site: cfg.JiraSite, Email: cfg.JiraEmail, Token: tok, Project: key, Done: cfg.JiraDone,
		Trusted: cfg.JiraTrusted}, nil
}

// TicketForge is the forge a repository's tickets come from (v2.15 J1): for a repository of
// tickets.jira_projects its Jira project, with the repository's GitHub forge serving DiffStat; for every other
// repository its GitHub forge. github gives the GitHub forge; nil: a Jira forge gets none, and a GitHub
// repository is an error.
func TicketForge(cfg config.Tickets, repo string, github func(repo string) (core.IssueForge, error)) (core.IssueForge, error) {
	if cfg.JiraProject(repo) == "" {
		if github == nil {
			return nil, errors.New("GitHub is not available in this server; restart it with a wavego that has tickets")
		}
		return github(repo)
	}
	var gh core.IssueForge
	if github != nil {
		f, err := github(repo)
		if err != nil {
			return nil, err
		}
		gh = f
	}
	c, err := JiraConfig(cfg, repo)
	if err != nil {
		return nil, err
	}
	return NewJira(c, gh)
}

// loadTickets reads the [tickets] table and the wavego home again, at every call of the tool; tests replace it.
var loadTickets = func() (config.Tickets, string, error) {
	c, err := config.Load()
	if err != nil {
		return config.Tickets{}, "", fmt.Errorf("read the config: %w", err)
	}
	return c.Tickets, c.Home, nil
}

// TicketsIn is the input of wave_tickets.
type TicketsIn struct {
	Action string `json:"action"`
	Repo   string `json:"repo,omitempty"`
	Title  string `json:"title,omitempty"`
	Body   string `json:"body,omitempty"`
	Merge  bool   `json:"merge,omitempty"`
	State  string `json:"state,omitempty"`
	Number int    `json:"number,omitempty"`
	Key    string `json:"key,omitempty"`
}

// ticketStates are the states a ticket can be in, in the order of the flow.
var ticketStates = []core.TicketState{core.TicketPicked, core.TicketPlanning, core.TicketQuestion,
	core.TicketRunning, core.TicketReview, core.TicketMerging, core.TicketMerged, core.TicketBlocked,
	core.TicketDropped, core.TicketIgnored}

// ticketsDef is wave_tickets as tools/list gives it.
var ticketsDef = toolDef{ToolTickets, "Tickets: GitHub issues wavego plans, runs and turns into pull requests on its own " +
	"(the [tickets] repositories of the config; a repository listed in tickets.jira_projects takes its tickets " +
	"from that Jira project instead, and its tickets carry their Jira key, such as APP-12). Use create when the owner asks for a change to be done as a " +
	"ticket: it opens the issue with the ticket label, signed in as the owner, and the next poll (within the " +
	"hour, or now with poll) picks it up; set merge only when the owner said wavego may also merge the pull " +
	"request (it then passes a size and sensitive-path guard first). Use list to see the tickets with their " +
	"state, run, pull request and cost; show for one ticket's plan summary, questions, run, pull request and " +
	"last comment (answer a question by commenting on the issue); a blocked ticket is retried when the owner " +
	"comments /retry on a line of its own on the issue, and the next poll plans it again with the whole thread; poll to run one poll in the background now " +
	"instead of waiting for the hourly one. Follow a ticket's run with wave_status and land its pull request " +
	"with wave_land as usual.",
	[]byte(`{"type":"object","properties":{` +
		`"action":{"type":"string","enum":["create","list","show","poll"],"description":"create, list, show or poll"},` +
		`"repo":{"type":"string","description":"the repository, an absolute path listed in tickets.repos; required for create and show; list and poll: only this one, default every tickets repository"},` +
		`"title":{"type":"string","description":"create: the issue's title"},` +
		`"body":{"type":"string","description":"create: the issue's text, which is the ticket: what to change and how to tell it is done"},` +
		`"merge":{"type":"boolean","description":"create: also put the merge label on, so wavego merges the pull request once it passes the guard; only when the owner said so"},` +
		`"state":{"type":"string","enum":["picked","planning","question","running","review","merging","merged","blocked","dropped","ignored"],"description":"list: only tickets in this state"},` +
		`"number":{"type":"integer","minimum":1,"description":"show: the issue number of the ticket (for Jira, its numeric id)"},` +
		`"key":{"type":"string","description":"show: the Jira key of the ticket (APP-12), instead of number"}` +
		`},"required":["action"],"additionalProperties":false}`)}

// ticketOut is one ticket in the answers of list and show.
type ticketOut struct {
	Repo      string           `json:"repo"`
	Number    int              `json:"number"`
	Key       string           `json:"key,omitempty"`
	Title     string           `json:"title"`
	URL       string           `json:"url,omitempty"`
	State     core.TicketState `json:"state"`
	Merge     bool             `json:"merge"`
	Run       string           `json:"run,omitempty"`
	PR        int              `json:"pr,omitempty"`
	CostUSD   float64          `json:"cost_usd,omitempty"`
	Reason    string           `json:"reason,omitempty"`
	Updated   time.Time        `json:"updated"`
	Summary   string           `json:"summary,omitempty"`
	Questions []string         `json:"questions,omitempty"`
	Files     []string         `json:"files,omitempty"`
	Plan      string           `json:"plan,omitempty"`
	After     string           `json:"after,omitempty"`
}

func toTicketOut(t core.Ticket, full bool) ticketOut {
	o := ticketOut{Repo: t.Repo, Number: t.Number, Key: t.Key, Title: t.Title, URL: t.URL, State: t.State, Merge: t.Merge,
		Run: t.Run, PR: t.PR, CostUSD: t.CostUSD, Reason: t.Reason, Updated: t.Updated}
	if full {
		o.Summary, o.Questions, o.Files, o.Plan, o.After = t.Summary, t.Questions, t.Files, t.Plan, t.After
	}
	return o
}

// commentOut is the last comment of an issue.
type commentOut struct {
	Author string    `json:"author"`
	Bot    bool      `json:"bot,omitempty"`
	At     time.Time `json:"at"`
	Body   string    `json:"body"`
}

// ticketsOff is the answer of every action while tickets.repos is empty.
const ticketsOff = "tickets are off: no repository in tickets.repos of the config; add the repository there " +
	"(it must also be in mcp.allow_repos) to enable them"

func (s *server) tickets(ctx context.Context, in TicketsIn) (string, error) {
	switch in.Action {
	case "create", "list", "show", "poll":
	default:
		return "", fmt.Errorf("action %q: give create, list, show or poll", in.Action)
	}
	// The allow list first: a repository outside it is refused before the config is read.
	repo := ""
	if strings.TrimSpace(in.Repo) != "" || in.Action == "create" || in.Action == "show" {
		if strings.TrimSpace(in.Repo) == "" {
			return "", errors.New("give repo, the absolute path of a repository listed in tickets.repos")
		}
		var err error
		if repo, err = s.allowed(in.Repo); err != nil {
			return "", err
		}
	}
	cfg, home, err := loadTickets()
	if err != nil {
		return "", err
	}
	if len(cfg.Repos) == 0 {
		return "", errors.New(ticketsOff)
	}
	if repo != "" && !inTickets(cfg, repo) {
		return "", fmt.Errorf("refused: %s is not in tickets.repos of the config, so no poll would pick a "+
			"ticket up there; add it to tickets.repos to enable tickets for it", in.Repo)
	}
	switch in.Action {
	case "create":
		return s.ticketCreate(cfg, repo, in)
	case "list":
		return s.ticketList(cfg, home, repo, in.State)
	case "show":
		return s.ticketShow(cfg, home, repo, in.Number, in.Key)
	default:
		return s.ticketPoll(ctx, cfg, repo)
	}
}

// inTickets reports whether the normalized repository is in tickets.repos.
func inTickets(cfg config.Tickets, repo string) bool {
	for _, r := range cfg.Repos {
		if normRepo(r) == repo {
			return true
		}
	}
	return false
}

// issueForge is the forge of repo's tickets: its Jira project or its GitHub issues (TicketForge).
func (s *server) issueForge(cfg config.Tickets, repo string) (core.IssueForge, error) {
	return TicketForge(cfg, repo, IssueForge)
}

func (s *server) ticketCreate(cfg config.Tickets, repo string, in TicketsIn) (string, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return "", errors.New("create needs a title, and a body that says what to change")
	}
	labels := []string{cfg.Label}
	if in.Merge {
		labels = append(labels, cfg.MergeLabel)
	}
	f, err := s.issueForge(cfg, repo)
	if err != nil {
		return "", err
	}
	iss, err := f.CreateIssue(title, in.Body, labels)
	if err != nil {
		return "", fmt.Errorf("create the issue in %s: %w", repo, err)
	}
	out := map[string]any{"repo": repo, "number": iss.Number, "url": iss.URL, "labels": labels,
		"next": "the next poll (within the hour, or now with wave_tickets poll) picks it up; follow it with " +
			"wave_tickets show"}
	if iss.Key != "" {
		out["key"] = iss.Key
	}
	// L3: the poll counts the label only when a trusted login put it on; for Jira, a trusted account id
	// (tickets.jira_trusted, empty: the token's own account, which is the one that created it).
	trusted, list, who := cfg.Trusted, "tickets.trusted", "login"
	if cfg.JiraProject(repo) != "" {
		trusted, list, who = cfg.JiraTrusted, "tickets.jira_trusted", "Jira account"
	}
	if len(trusted) > 0 {
		if me, err := f.Me(); err == nil && !containsFold(trusted, me) {
			out["warning"] = fmt.Sprintf("the signed-in %s %s is not in %s, so the poll will "+
				"ignore this issue until a trusted %s puts the label on again", who, me, list, who)
		}
	}
	return jsonResult(out)
}

func containsFold(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(strings.TrimSpace(x), v) {
			return true
		}
	}
	return false
}

func (s *server) ticketList(cfg config.Tickets, home, repo, state string) (string, error) {
	if state != "" {
		known := false
		for _, st := range ticketStates {
			known = known || string(st) == state
		}
		if !known {
			return "", fmt.Errorf("state %q: give one of %s", state, joinStates())
		}
	}
	repos := []string{repo}
	if repo == "" {
		repos = nil
		seen := map[string]bool{}
		for _, r := range cfg.Repos {
			n := normRepo(r)
			if n != "" && !seen[n] && s.ok(n) {
				seen[n] = true
				repos = append(repos, n)
			}
		}
	}
	list := []ticketOut{}
	var cost float64
	for _, r := range repos {
		project, err := s.project(r)
		if err != nil {
			return "", err
		}
		ts, err := tickets.List(home, project)
		if err != nil {
			return "", err
		}
		for _, t := range ts {
			if state != "" && string(t.State) != state {
				continue
			}
			if t.Repo == "" {
				t.Repo = r
			}
			list = append(list, toTicketOut(t, false))
			cost += t.CostUSD
		}
	}
	out := map[string]any{"tickets": list, "count": len(list), "cost_usd": cost}
	if len(list) == 0 {
		out["note"] = "no tickets yet; create one with wave_tickets create, or put the ticket label on an issue"
	}
	return jsonResult(out)
}

func joinStates() string {
	var l []string
	for _, st := range ticketStates {
		l = append(l, string(st))
	}
	return strings.Join(l, ", ")
}

func (s *server) ticketShow(cfg config.Tickets, home, repo string, number int, key string) (string, error) {
	key = strings.TrimSpace(key)
	if number <= 0 && key == "" {
		return "", errors.New("show needs number, the issue number of the ticket, or key, its Jira key (wave_tickets list gives them)")
	}
	project, err := s.project(repo)
	if err != nil {
		return "", err
	}
	var t core.Ticket
	found := false
	if number > 0 {
		t, found, err = tickets.Load(home, project, number)
	} else {
		var ts []core.Ticket
		ts, err = tickets.List(home, project)
		for _, x := range ts {
			if strings.EqualFold(x.Key, key) && (x.Repo == "" || normRepo(x.Repo) == repo) {
				t, found = x, true
				break
			}
		}
	}
	if err != nil {
		return "", err
	}
	if !found {
		ref := "#" + strconv.Itoa(number)
		if number <= 0 {
			ref = key
		}
		return "", fmt.Errorf("no ticket %s in %s: the poll has not picked that issue up; wave_tickets list "+
			"gives the tickets, wave_tickets poll runs a poll now", ref, repo)
	}
	number = t.Number
	if t.Repo == "" {
		t.Repo = repo
	}
	out := map[string]any{"ticket": toTicketOut(t, true)}
	f, err := s.issueForge(cfg, repo)
	if err == nil {
		var iss core.Issue
		if iss, err = f.Issue(number); err == nil && len(iss.Comments) > 0 {
			c := iss.Comments[len(iss.Comments)-1]
			out["last_comment"] = commentOut{Author: c.Author, Bot: c.Bot, At: c.At, Body: cut(c.Body, 4000)}
		}
	}
	if err != nil {
		out["last_comment_error"] = oneLine(err.Error(), 400)
	}
	return jsonResult(out)
}

// ticketPoll starts `wavego tickets poll` and returns at once: a poll that ends within the server's wait is
// answered with its outcome, one still going is left to finish on its own.
func (s *server) ticketPoll(ctx context.Context, cfg config.Tickets, repo string) (string, error) {
	args := []string{"tickets", "poll"}
	dir := repo
	if repo != "" {
		args = append(args, "--repo", repo)
	} else {
		dir = normRepo(cfg.Repos[0])
	}
	res := s.exec(ctx, dir, args)
	if !res.done {
		return jsonResult(map[string]string{"poll": "started in the background",
			"next": "wave_tickets list in a minute shows what it picked up"})
	}
	if res.err != nil || res.exit != 0 {
		return "", fmt.Errorf("wavego tickets poll failed (exit %d): %s", res.exit, res.message())
	}
	text := strings.TrimSpace(res.stdout)
	if text == "" {
		text = "nothing new"
	}
	return jsonResult(map[string]string{"poll": "done", "output": cut(text, StatusLimit),
		"next": "wave_tickets list shows the tickets"})
}
