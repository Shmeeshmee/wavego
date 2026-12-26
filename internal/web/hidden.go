package web

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/title"
)

// Hidden is what the owner removed from the board (v2.28 SPEC S1); hidden.Store is one.
type Hidden interface {
	Load() (hidden.Set, error)
	Hide(now time.Time, by string, items ...hidden.Entry) error
	Restore(items ...hidden.Item) error
}

// hiddenSet is what is removed now; empty when nothing can be removed here, or when the file does not read,
// which is logged. The page that lists a kind still shows an active thing, whatever the set says.
func (s *Server) hiddenSet() hidden.Set {
	if s.hidden == nil {
		return hidden.Set{}
	}
	set, err := s.hidden.Load()
	if err != nil {
		slog.Warn("web: what was removed from the board cannot be read; everything is shown", "error", err)
		return hidden.Set{}
	}
	return set
}

// The limits of POST /api/hidden.
const (
	maxHiddenItems = 500
	maxHiddenBody  = 256 << 10
)

// HiddenRefusal is an item that was not removed or restored, and why.
type HiddenRefusal struct {
	hidden.Item
	Error string `json:"error"`
}

// HiddenAnswer is the answer of POST /api/hidden.
type HiddenAnswer struct {
	Done    []hidden.Item   `json:"done"`
	Refused []HiddenRefusal `json:"refused"`
	Status  string          `json:"status"` // "Removed 3 runs from the board."
}

// hiddenPost answers POST /api/hidden, after guardWrite let it through: {"action": "hide" or "restore",
// "items": [{"kind", "project", "id"}]}. Each item is checked by the rules of SPEC S1, and what may be done is
// done, whatever else is refused. The titles kept come from wavego's own data, never from the request.
func (s *Server) hiddenPost(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Action string        `json:"action"`
		Items  []hidden.Item `json:"items"`
	}
	if !readJSON(w, r, maxHiddenBody, &b) {
		return
	}
	switch {
	case b.Action != "hide" && b.Action != "restore":
		failJSON(w, badRequest{`Nothing was done: the action is "hide" or "restore".`})
		return
	case len(b.Items) == 0:
		failJSON(w, badRequest{"Nothing was done: the request names no item."})
		return
	case len(b.Items) > maxHiddenItems:
		failJSON(w, badRequest{fmt.Sprintf("Nothing was done: %d items; at most %d at once.", len(b.Items), maxHiddenItems)})
		return
	case s.hidden == nil:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Nothing was done: this page was started without the list of removed things."})
		return
	}
	a := HiddenAnswer{Done: []hidden.Item{}, Refused: []HiddenRefusal{}}
	bd := &removedBoard{s: s, r: r}
	var entries []hidden.Entry
	for _, it := range b.Items {
		e := hidden.Entry{Item: it}
		if b.Action == "hide" {
			var err error
			if e, err = bd.removable(it); err != nil {
				a.Refused = append(a.Refused, HiddenRefusal{Item: it, Error: sentence(upFirst(err.Error()))})
				continue
			}
		}
		if !slices.Contains(a.Done, e.Item) {
			entries, a.Done = append(entries, e), append(a.Done, e.Item)
		}
	}
	if len(a.Done) > 0 {
		var err error
		if b.Action == "hide" {
			err = hidden.Remove(s.hidden, s.clk.Now(), "page", entries...)
		} else {
			err = s.hidden.Restore(a.Done...)
		}
		if err != nil {
			failJSON(w, err)
			return
		}
	}
	a.Status = hiddenStatus(b.Action, a.Done)
	writeJSON(w, http.StatusOK, a)
}

// removedKinds are the kinds in the order of the Removed page's tabs, with their words.
var removedKinds = []struct {
	Kind      hidden.Kind
	One, Many string
	Label     string
}{
	{hidden.Run, "run", "runs", "Runs"}, {hidden.Flow, "flow", "flows", "Flows"}, {hidden.Plan, "stored plan", "stored plans", "Stored plans"},
	{hidden.Ticket, "ticket", "tickets", "Tickets"}, {hidden.Question, "question", "questions", "Questions"},
}

// ticketIDText is a ticket's hidden.TicketID as the Tickets page writes it: "#19 · GitHub", "APP-12 · Jira".
func ticketIDText(id string) string {
	if n, ok := strings.CutPrefix(id, "github:"); ok {
		return "#" + n + " \u00b7 GitHub"
	}
	if k, ok := strings.CutPrefix(id, "jira:"); ok {
		return k + " \u00b7 Jira"
	}
	return id
}

// hiddenStatus says what was done: "Removed 2 runs and 1 flow from the board."
func hiddenStatus(action string, done []hidden.Item) string {
	n := map[hidden.Kind]int{}
	for _, it := range done {
		n[it.Kind]++
	}
	var parts []string
	for _, k := range removedKinds {
		if n[k.Kind] > 0 {
			parts = append(parts, countWords(n[k.Kind], k.One, k.Many))
		}
	}
	what := strings.Join(parts, ", ")
	if i := len(parts) - 1; i > 0 {
		what = strings.Join(parts[:i], ", ") + " and " + parts[i]
	}
	switch {
	case what == "" && action == "hide":
		return "Nothing was removed."
	case what == "":
		return "Nothing was restored."
	case action == "hide":
		return "Removed " + what + " from the board."
	}
	return "Restored " + what + " to the board."
}

// removedBoard is what one request knows of the things on the board; each list is read once, when it is needed.
type removedBoard struct {
	s *Server
	r *http.Request

	runs      func() ([]core.RunSummary, error)
	flows     func() ([]flow.State, error)
	tickets   func() ([]TicketRow, string)
	questions func() ([]core.Question, error)
	plans     map[string]removedPlans
}

// removedPlans are the stored plans of one project and, by name, an active run of each.
type removedPlans struct {
	infos  map[string]planstore.Info
	active map[string]core.RunSummary
	err    error
}

func (b *removedBoard) allRuns() ([]core.RunSummary, error) {
	if b.runs == nil {
		b.runs = sync.OnceValues(func() ([]core.RunSummary, error) { return b.s.st.Runs(core.RunFilter{}) })
	}
	return b.runs()
}

func (b *removedBoard) allFlows() ([]flow.State, error) {
	if b.flows == nil {
		b.flows = sync.OnceValues(func() ([]flow.State, error) {
			fl := b.s.flowsOf()
			if fl == nil {
				return nil, errors.New(FlowsUnavailable)
			}
			return fl.ListFlows("")
		})
	}
	return b.flows()
}

func (b *removedBoard) allTickets() ([]TicketRow, string) {
	if b.tickets == nil {
		b.tickets = sync.OnceValues(b.s.allTickets)
	}
	return b.tickets()
}

func (b *removedBoard) allQuestions() ([]core.Question, error) {
	if b.questions == nil {
		b.questions = sync.OnceValues(func() ([]core.Question, error) {
			in := b.s.inbox()
			if in == nil {
				return nil, errors.New(QuestionsUnavailable)
			}
			return in.ListQuestions(b.r.Context(), true)
		})
	}
	return b.questions()
}

func (b *removedBoard) plansOf(project string) removedPlans {
	if p, ok := b.plans[project]; ok {
		return p
	}
	p := removedPlans{infos: map[string]planstore.Info{}}
	if b.s.plans == nil {
		p.err = errors.New("the plan store is not open in this page")
	} else if infos, err := b.s.plans.List(project); err != nil && !errors.Is(err, planstore.ErrNotFound) {
		p.err = err
	} else if runs, err := b.allRuns(); err != nil {
		p.err = err
	} else {
		for _, in := range infos {
			p.infos[in.Name] = in
		}
		p.active, _ = b.s.lastStoredRuns(project, slices.DeleteFunc(slices.Clone(runs), func(r core.RunSummary) bool { return !hidden.RunActive(r.Status) }))
	}
	if b.plans == nil {
		b.plans = map[string]removedPlans{}
	}
	b.plans[project] = p
	return p
}

// planTitle is the title of a stored plan; one that is gone is called by its name.
func (b *removedBoard) planTitle(project, name string) string {
	return title.Plan(project, name, b.plansOf(project).infos[name].Title)
}

// removable is the item with its project and title from wavego's own data, or why it cannot be removed.
func (b *removedBoard) removable(it hidden.Item) (hidden.Entry, error) {
	none := hidden.Entry{}
	entry := func(project, title string, rule error) (hidden.Entry, error) {
		return hidden.Entry{Item: hidden.Item{Kind: it.Kind, Project: project, ID: it.ID}, Title: title}, rule
	}
	switch it.Kind {
	case hidden.Run:
		runs, err := b.allRuns()
		if err != nil {
			return none, err
		}
		for _, r := range runs {
			if r.ID == it.ID {
				return entry(r.Project, runTitle(r), hidden.RunRule(r.Status))
			}
		}
		return none, errors.New("there is no such run")
	case hidden.Flow:
		flows, err := b.allFlows()
		if err != nil {
			return none, err
		}
		for _, f := range flows {
			if f.ID == it.ID {
				var plans []string
				for _, p := range f.Meta.Plans {
					plans = append(plans, b.planTitle(f.Project, p))
				}
				main, _ := title.Flow(f.ID, f.Name, plans)
				return entry(f.Project, main, hidden.FlowRule(f.Status))
			}
		}
		return none, errors.New("there is no such flow")
	case hidden.Plan:
		// the project comes from the request: only a name the page knows may reach the plan store's folders
		if !slices.Contains(b.s.projectNames(), it.Project) {
			return none, errors.New("there is no such project")
		}
		p := b.plansOf(it.Project)
		if p.err != nil {
			return none, p.err
		}
		if _, ok := p.infos[it.ID]; !ok {
			return none, errors.New("there is no such stored plan")
		}
		return entry(it.Project, b.planTitle(it.Project, it.ID), hidden.PlanRule(p.active[it.ID].ID))
	case hidden.Ticket:
		rows, problem := b.allTickets()
		for _, t := range rows {
			if t.Project == it.Project && t.id == it.ID {
				return entry(t.Project, oneLineOf(t.Title), hidden.TicketRule(t.State))
			}
		}
		if problem != "" {
			return none, errors.New(problem)
		}
		return none, errors.New("there is no such ticket")
	case hidden.Question:
		qs, err := b.allQuestions()
		for _, q := range qs {
			if q.ID == it.ID {
				return entry(q.Project, oneLineOf(q.Text), hidden.QuestionRule(string(q.Kind)))
			}
		}
		if err != nil {
			return none, err
		}
		return none, errors.New("there is no such open question")
	}
	return none, errors.New("this is not a kind of thing that can be removed")
}

// off says whether a removed entry is really off the board: a run or flow that is active again, and a plan put
// again since, show by themselves (SPEC S1). What cannot be read is taken as off.
func (b *removedBoard) off(set hidden.Set, e hidden.Entry) bool {
	switch e.Kind {
	case hidden.Run:
		runs, _ := b.allRuns()
		for _, r := range runs {
			if r.ID == e.ID {
				return set.HidesRun(r.ID, r.Status)
			}
		}
	case hidden.Flow:
		flows, _ := b.allFlows()
		for _, f := range flows {
			if f.ID == e.ID {
				return set.HidesFlow(f.ID, f.Status)
			}
		}
	case hidden.Ticket:
		rows, _ := b.allTickets()
		for _, t := range rows {
			if t.Project == e.Project && t.id == e.ID {
				return set.HidesTicket(t.Project, t.id, t.State)
			}
		}
	case hidden.Plan:
		p := b.plansOf(e.Project)
		return set.HidesPlan(e.Project, e.ID, p.active[e.ID].ID, p.infos[e.ID].PutAt)
	}
	return true
}

// oneLineOf is a text as a title: its spaces and lines joined, cut at 120 characters.
func oneLineOf(text string) string {
	r := []rune(strings.Join(strings.Fields(text), " "))
	if len(r) > 120 {
		return strings.TrimSpace(string(r[:119])) + "…"
	}
	return string(r)
}

// RemovedRow is one removed thing on the Removed page.
type RemovedRow struct {
	hidden.Item
	Heading Heading `json:"heading"`
	Ago     Ago     `json:"removed"`
	By      string  `json:"by,omitempty"` // page | chat
}

// RemovedPage is the data of GET /removed and GET /api/removed: the removed things of one kind (?kind=, else the
// first that has any), newest first, and the tabs of the kinds.
type RemovedPage struct {
	Kind  hidden.Kind  `json:"kind"`
	Label string       `json:"-"`
	Tabs  []Tab        `json:"tabs"`
	Rows  []RemovedRow `json:"rows"`
	Total int          `json:"total"` // of every kind
}

func (p RemovedPage) head() (string, string, bool) { return "Removed", "", false }

func (s *Server) removedData(r *http.Request) (any, error) {
	set := s.hiddenSet()
	b := &removedBoard{s: s, r: r}
	by := map[hidden.Kind][]hidden.Entry{}
	p := RemovedPage{Kind: hidden.Kind(r.URL.Query().Get("kind")), Tabs: []Tab{}, Rows: []RemovedRow{}}
	for _, e := range set.List() {
		if b.off(set, e) {
			by[e.Kind] = append(by[e.Kind], e)
			p.Total++
		}
	}
	known := false
	for _, k := range removedKinds {
		known = known || k.Kind == p.Kind
	}
	if !known {
		p.Kind = hidden.Run
		for _, k := range removedKinds {
			if len(by[k.Kind]) > 0 {
				p.Kind = k.Kind
				break
			}
		}
	}
	for _, k := range removedKinds {
		p.Tabs = append(p.Tabs, Tab{Label: k.Label, Count: len(by[k.Kind]), URL: removedOf(k.Kind, 0).URL, Here: k.Kind == p.Kind})
		if k.Kind == p.Kind {
			p.Label = k.Many
		}
	}
	for _, e := range by[p.Kind] {
		h := Heading{Project: e.Project, Title: e.Title, Sub: e.ID}
		if h.Title == "" || h.Title == h.Sub {
			h.Title, h.Sub = e.ID, ""
		}
		switch e.Kind {
		case hidden.Run:
			h.URL = "/runs/" + url.PathEscape(e.ID)
		case hidden.Flow:
			h.URL = "/flows?flow=" + url.QueryEscape(e.ID)
		case hidden.Question:
			h.Sub = ""
		case hidden.Ticket:
			h.Sub = ticketIDText(e.ID)
		}
		p.Rows = append(p.Rows, RemovedRow{Item: e.Item, Heading: h, Ago: s.ago(e.At), By: e.By})
	}
	return p, nil
}
