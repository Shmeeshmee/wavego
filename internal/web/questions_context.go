package web

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/tickets"
	"github.com/Shmeeshmee/wavego/internal/title"
)

// questionContext is what one request of the Questions view knows of the things the questions are about: the
// runs, tickets and flows, each read once, when a question needs it.
type questionContext struct {
	s       *Server
	set     hidden.Set
	runs    map[string]core.RunSummary
	tickets map[string]map[int]core.Ticket // project -> number
	flows   []flow.State
	flowsOK bool
	titles  map[string]map[string]string // project -> stored plan -> its title
}

func (s *Server) questionContext() *questionContext {
	return &questionContext{s: s, set: s.hiddenSet(), tickets: map[string]map[int]core.Ticket{}, titles: map[string]map[string]string{}}
}

func (c *questionContext) run(id string) (core.RunSummary, bool) {
	if c.runs == nil {
		c.runs = map[string]core.RunSummary{}
		if list, err := c.s.st.Runs(core.RunFilter{}); err == nil {
			for _, r := range list {
				c.runs[r.ID] = r
			}
		}
	}
	r, ok := c.runs[id]
	return r, ok
}

func (c *questionContext) ticket(project string, n int) (core.Ticket, bool) {
	m, ok := c.tickets[project]
	if !ok {
		m = map[int]core.Ticket{}
		if h, ok := c.s.st.(homed); ok {
			if list, err := tickets.List(h.Home(), project); err == nil {
				for _, t := range list {
					m[t.Number] = t
				}
			}
		}
		c.tickets[project] = m
	}
	t, ok := m[n]
	return t, ok
}

func (c *questionContext) allFlows() []flow.State {
	if !c.flowsOK {
		c.flowsOK = true
		if fl := c.s.flowsOf(); fl != nil {
			c.flows, _ = fl.ListFlows("") // without them the sentence about a flow is left out
		}
	}
	return c.flows
}

// hidden reports whether the question is left out: removed itself (own), or its run or ticket is. A question a
// package or a flow waits on never is.
func (c *questionContext) hidden(q core.Question) (own, out bool) {
	if hidden.QuestionRule(string(q.Kind)) != nil {
		return false, false
	}
	if c.set.Has(hidden.Item{Kind: hidden.Question, ID: q.ID}) {
		return true, true
	}
	if q.Run != "" && c.set.Has(hidden.Item{Kind: hidden.Run, ID: q.Run}) {
		r, _ := c.run(q.Run)
		return false, c.set.HidesRun(q.Run, r.Status)
	}
	if q.Kind == core.QuestionTicket {
		if t, ok := c.ticket(q.Project, q.Issue); ok {
			return false, c.set.Has(hidden.Item{Kind: hidden.Ticket, Project: q.Project, ID: hidden.TicketID(t.Source, t.Number, t.Key)})
		}
	}
	return false, false
}

// heading is what the question is about, with its page or its issue.
func (c *questionContext) heading(q core.Question, r QuestionRow) Heading {
	h := Heading{Project: q.Project}
	switch {
	case q.Kind == core.QuestionFlow:
		h.Title, h.URL = r.Flow, r.FlowURL
		for _, f := range c.allFlows() {
			if f.ID == r.Flow {
				h.Title = c.flowTitle(f)
			}
		}
	case q.Kind == core.QuestionTicket:
		h.Title, h.URL = "Issue #"+strconv.Itoa(q.Issue), r.IssueURL
		if t, ok := c.ticket(q.Project, q.Issue); ok {
			h.Title = cmp.Or(t.Title, "Issue "+t.Ref())
		}
	default:
		h.Title, h.URL = q.Run, r.RunURL
		if sum, ok := c.run(q.Run); ok {
			h.Title = runTitle(sum)
		}
	}
	return h
}

// flowTitle is the title of a flow, with its plans' titles from the plan store.
func (c *questionContext) flowTitle(f flow.State) string {
	m, ok := c.titles[f.Project]
	if !ok {
		m = map[string]string{}
		if c.s.plans != nil {
			if list, err := c.s.plans.List(f.Project); err == nil {
				for _, in := range list {
					m[in.Name] = in.Title
				}
			}
		}
		c.titles[f.Project] = m
	}
	var plans []string
	for _, p := range f.Meta.Plans {
		plans = append(plans, title.Plan(f.Project, p, m[p]))
	}
	main, _ := title.Flow(f.ID, f.Name, plans)
	return main
}

// waitingFlow is the title of the flow that cannot go on without the run; "" when none waits.
func (c *questionContext) waitingFlow(run string) string {
	for _, f := range c.allFlows() {
		if f.Status == flow.FlowFinished {
			continue
		}
		for _, p := range f.Plans {
			if p.Run == run && p.State != flow.PlanMerged && p.State != flow.PlanSkipped {
				return c.flowTitle(f)
			}
		}
	}
	return ""
}

// groups are the rows by run, the newest run first.
func (c *questionContext) groups(rows []QuestionRow, open bool) []QuestionGroup {
	out := []QuestionGroup{}
	at := map[string]int{}
	started := map[string]time.Time{}
	for _, r := range rows {
		i, ok := at[r.Run]
		if !ok {
			i = len(out)
			at[r.Run] = i
			g := QuestionGroup{Run: r.Run, Heading: r.Heading, Open: open}
			g.Heading.Sub, g.Heading.URL = r.Run, "" // a summary opens the group: its title is no link
			out = append(out, g)
			sum, _ := c.run(r.Run)
			started[r.Run] = sum.Started
		}
		out[i].Rows = append(out[i].Rows, r)
	}
	for i := range out {
		g := &out[i]
		g.Count = len(g.Rows)
		ids := make([]string, g.Count)
		for j, r := range g.Rows {
			ids[j] = r.ID
		}
		g.Confirm = &Bulk{Action: "confirm", Label: "Confirm all", IDs: ids, Sure: "Yes, confirm " + countWords(g.Count, "default", "defaults")}
		g.Remove = c.s.bulkRemove("Remove all", ids)
	}
	slices.SortStableFunc(out, func(a, b QuestionGroup) int { return started[b.Run].Compare(started[a.Run]) })
	return out
}

