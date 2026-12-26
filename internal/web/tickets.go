package web

// The Tickets page (v2.8 SPEC §8 W1): one row per ticket of every project, read from the ticket store
// ($WAVEGO_HOME/projects/<project>/tickets/<n>.json), with filters by repository and state, a totals row and
// the usual pager. Two tabs, Open and Closed (v2.28); the ones removed from the board are left out. /api/tickets
// gives the same rows as JSON, those of both tabs unless ?tab= names one.

import (
	"cmp"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// TicketsEmpty is the sentence of the page when there is no ticket at all: how to enable tickets.
const TicketsEmpty = "There are no tickets. To enable them, list the repositories in tickets.repos of the config file " +
	"([tickets] repos = [...], each also in mcp.allow_repos); an open issue labelled with tickets.label then becomes a ticket at the next poll."

// TicketStates are the states a ticket may be in, in the order of its life, for the state filter.
var TicketStates = []core.TicketState{core.TicketPicked, core.TicketPlanning, core.TicketQuestion, core.TicketRunning,
	core.TicketReview, core.TicketMerging, core.TicketMerged, core.TicketBlocked, core.TicketDropped, core.TicketIgnored}

// ticketClosed says whether a ticket in this state is done with: the Closed tab.
func ticketClosed(state string) bool {
	switch core.TicketState(state) {
	case core.TicketMerged, core.TicketDropped, core.TicketIgnored:
		return true
	}
	return false
}

// The tabs of the page (?tab=).
const (
	ticketsOpen   = "open"
	ticketsClosed = "closed"
)

// TicketRow is one ticket on the page. Repo is the repository's path, RepoName its last element; IssueURL,
// RunURL and PRURL are the links ("" when there is none). Ref is how a person reads the ticket (core.Ticket.Ref:
// "#12" for a GitHub issue, "APP-12" for a Jira one), Key the Jira key ("" for GitHub) and Source the
// repository's ticket source as the page names it, "GitHub" or "Jira" (v2.15).
type TicketRow struct {
	Project  string  `json:"project"`
	Repo     string  `json:"repo"`
	RepoName string  `json:"repo_name"`
	Number   int     `json:"number"`
	Key      string  `json:"key,omitempty"`
	Ref      string  `json:"ref"`
	Source   string  `json:"source"`
	IssueURL string  `json:"issue_url,omitempty"`
	Title    string  `json:"title"`
	State    string  `json:"state"`
	Reason   string  `json:"reason,omitempty"`
	Merge    bool    `json:"merge"`
	Run      string  `json:"run,omitempty"`
	RunURL   string  `json:"run_url,omitempty"`
	RunTitle string  `json:"run_title,omitempty"`
	PR       int     `json:"pr,omitempty"`
	PRURL    string  `json:"pr_url,omitempty"`
	CostUSD  float64 `json:"cost_usd"`
	Updated  string  `json:"updated"`
	// Heading is its title with the project, and its number and source as small print; When is Updated as a person
	// says it. Remove is nil while it is worked on (hidden.TicketRule).
	Heading Heading    `json:"heading"`
	When    Ago        `json:"-"`
	Remove  *Removable `json:"-"`
	id      string     // hidden.TicketID
}

// Badge is the class of the row's state.
func (r TicketRow) Badge() string {
	switch core.TicketState(r.State) {
	case core.TicketQuestion, core.TicketReview:
		return "badge badge-waiting"
	case core.TicketPlanning, core.TicketMerging:
		return "badge badge-running"
	case core.TicketBlocked:
		return "badge badge-failed"
	}
	return badgeClass(r.State)
}

// TicketOption is one choice of a filter.
type TicketOption struct {
	Value    string `json:"value"`
	Text     string `json:"text"`
	Selected bool   `json:"selected"`
}

// TicketsPage is the data of /tickets and /api/tickets. Rows are the page's rows of the tickets the filters
// keep (Matched of All), newest update first; Total sums every kept ticket.
type TicketsPage struct {
	Repo    string         `json:"repo"`  // ?repo=, a repository path; "" for all
	State   string         `json:"state"` // ?state=, a ticket state; "" for all
	Repos   []TicketOption `json:"repos"`
	States  []TicketOption `json:"states"`
	Rows    []TicketRow    `json:"rows"`
	Tab     string         `json:"tab"` // open | closed; "" for both (the JSON without ?tab=)
	Tabs    []Tab          `json:"tabs"`
	Asking  int            `json:"asking"` // tickets that wait for the owner's answer
	Removed Removed        `json:"removed"`
	KeepTab string         `json:"-"` // the ?tab= the filter form sends on
	All     int            `json:"all"`
	Matched int            `json:"matched"`
	Pager   Pager          `json:"pager"`
	Total   *TotalRow      `json:"total,omitempty"`
	Empty   string         `json:"empty,omitempty"` // the sentence shown instead of the table
	Error   string         `json:"error,omitempty"` // why some tickets could not be read
}

func (TicketsPage) head() (string, string, bool) { return "Tickets", "tickets", false }

// issueNumber is the end of an issue's address: …/issues/<n>.
var issueNumber = regexp.MustCompile(`/issues/\d+/?$`)

// prURL is the address of pull request pr of the repository of the issue at issueURL; "" when the issue's
// address is not one of GitHub's.
func prURL(issueURL string, pr int) string {
	if pr <= 0 || !issueNumber.MatchString(issueURL) {
		return ""
	}
	return issueNumber.ReplaceAllString(issueURL, "/pull/"+strconv.Itoa(pr))
}

// allTickets reads the tickets of every project of the store's home; the error says which could not be read.
func (s *Server) allTickets() ([]TicketRow, string) {
	h, ok := s.st.(homed)
	if !ok {
		return nil, ""
	}
	dirs, _ := filepath.Glob(filepath.Join(h.Home(), "projects", "*", "tickets"))
	sort.Strings(dirs)
	var rows []TicketRow
	var problem string
	for _, d := range dirs {
		project := filepath.Base(filepath.Dir(d))
		list, err := tickets.List(h.Home(), project)
		if err != nil {
			if problem == "" {
				problem = "the tickets of " + project + " cannot be read: " + err.Error()
			}
			continue
		}
		for _, t := range list {
			rows = append(rows, s.ticketRow(project, t))
		}
	}
	return rows, problem
}

func (s *Server) ticketRow(project string, t core.Ticket) TicketRow {
	r := TicketRow{Project: project, Repo: t.Repo, RepoName: filepath.Base(t.Repo), Number: t.Number, Key: t.Key,
		Ref: t.Ref(), Source: sourceName(t), IssueURL: t.URL,
		Title: t.Title, State: string(t.State), Reason: t.Reason, Merge: t.Merge, Run: t.Run, PR: t.PR, CostUSD: t.CostUSD,
		Updated: fmtTimeIn(t.Updated, s.loc), When: s.ago(t.Updated), id: hidden.TicketID(t.Source, t.Number, t.Key)}
	r.Heading = Heading{Project: project, Title: cmp.Or(oneLineOf(t.Title), "Issue "+r.Ref), Sub: r.Ref + " \u00b7 " + r.Source}
	if webURL(t.URL) {
		r.Heading.URL = t.URL
	}
	if hidden.TicketRule(r.State) == nil {
		r.Remove = s.removable(hidden.Ticket, project, r.id, r.Heading.Title)
	}
	if t.Repo == "" {
		r.RepoName = ""
	}
	if t.Run != "" {
		r.RunURL = "/runs/" + t.Run
	}
	r.PRURL = prURL(t.URL, t.PR)
	return r
}

// sourceName is the page's name of the ticket's source: "Jira" for a Jira ticket (Source "jira", or a key
// without a source, as a ticket written before Source was), else "GitHub".
func sourceName(t core.Ticket) string {
	if t.Source == core.TicketSourceJira || (t.Source == "" && t.Key != "") {
		return "Jira"
	}
	return "GitHub"
}

// runTitles fills in the titles of the runs the rows name; a run that is gone keeps its id.
func (s *Server) runTitles(rows []TicketRow) {
	c := s.questionContext()
	for i := range rows {
		if sum, ok := c.run(rows[i].Run); ok && rows[i].Run != "" {
			rows[i].RunTitle = runTitle(sum)
		}
	}
}

func (s *Server) ticketsData(r *http.Request) (any, error) {
	q := r.URL.Query()
	p := TicketsPage{Repo: strings.TrimSpace(q.Get("repo")), State: strings.TrimSpace(q.Get("state")), Rows: []TicketRow{},
		Repos: []TicketOption{}, States: []TicketOption{}}
	all, problem := s.allTickets()
	p.Error = problem
	set, before := s.hiddenSet(), len(all)
	all = slices.DeleteFunc(all, func(t TicketRow) bool { return set.HidesTicket(t.Project, t.id, t.State) })
	p.Removed = removedOf(hidden.Ticket, before-len(all))
	p.Asking = s.askingTickets(r)
	p.All = len(all)
	repos := map[string]string{}
	for _, t := range all {
		if t.Repo != "" {
			repos[t.Repo] = t.RepoName
		}
	}
	paths := make([]string, 0, len(repos))
	for k := range repos {
		paths = append(paths, k)
	}
	sort.Strings(paths)
	for _, k := range paths {
		p.Repos = append(p.Repos, TicketOption{Value: k, Text: repos[k], Selected: k == p.Repo})
	}
	for _, st := range TicketStates {
		p.States = append(p.States, TicketOption{Value: string(st), Text: string(st), Selected: string(st) == p.State})
	}
	open, closed := 0, 0
	for _, t := range all {
		switch {
		case p.Repo != "" && t.Repo != p.Repo:
		case ticketClosed(t.State):
			closed++
		default:
			open++
		}
	}
	p.Tab = strings.TrimSpace(q.Get("tab"))
	if p.Tab != ticketsOpen && p.Tab != ticketsClosed {
		p.Tab = ""
	}
	p.KeepTab = p.Tab
	switch {
	case p.State != "" && ticketClosed(p.State): // a state is in one tab only, whatever ?tab= says
		p.Tab = ticketsClosed
	case p.State != "":
		p.Tab = ticketsOpen
	case p.Tab != "" || strings.HasPrefix(r.URL.Path, "/api/"):
	case open == 0 && closed > 0:
		p.Tab = ticketsClosed
	default:
		p.Tab = ticketsOpen
	}
	p.Tabs = []Tab{ticketsTab("Open", ticketsOpen, open, p), ticketsTab("Closed", ticketsClosed, closed, p)}
	var kept []TicketRow
	for _, t := range all {
		if (p.Repo == "" || t.Repo == p.Repo) && (p.State == "" || t.State == p.State) &&
			(p.Tab == "" || ticketClosed(t.State) == (p.Tab == ticketsClosed)) {
			kept = append(kept, t)
		}
	}
	// newest update first; the times are written in one zone and format, so they sort as text
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].Updated != kept[j].Updated {
			return kept[i].Updated > kept[j].Updated
		}
		if kept[i].Repo != kept[j].Repo {
			return kept[i].Repo < kept[j].Repo
		}
		return kept[i].Number > kept[j].Number
	})
	p.Matched = len(kept)
	p.Pager = NewPager(r, "", TablePage, len(kept))
	p.Rows = append(p.Rows, kept[p.Pager.From:p.Pager.To]...)
	s.runTitles(p.Rows)
	switch {
	case p.All == 0 && p.Removed.Count > 0:
		p.Empty = "Every ticket is removed from the board."
	case p.All == 0:
		p.Empty = TicketsEmpty
	case len(kept) == 0 && p.Repo == "" && p.State == "":
		p.Empty = "There are no " + p.Tab + " tickets."
	case len(kept) == 0:
		p.Empty = "No ticket matches these filters."
	default:
		var usd float64
		for _, t := range kept {
			usd += t.CostUSD
		}
		p.Total = newTotal(len(kept), len(p.Rows), "ticket", "tickets", 5).add(costCell(usd, 0), blankCell(2))
	}
	return p, nil
}

// ticketsTab is one tab of the page; it keeps the repository filter.
func ticketsTab(label, tab string, n int, p TicketsPage) Tab {
	v := url.Values{"tab": {tab}}
	if p.Repo != "" {
		v.Set("repo", p.Repo)
	}
	return Tab{Label: label, Count: n, URL: "/tickets?" + v.Encode(), Here: p.Tab == tab}
}

// askingTickets is how many tickets wait for the owner's answer: what /questions?kind=ticket lists, where the
// line above the table goes.
func (s *Server) askingTickets(r *http.Request) int {
	q := r.Clone(r.Context())
	q.URL.RawQuery = "kind=" + string(core.QuestionTicket)
	return len(s.questionsView(q).Waiting)
}
