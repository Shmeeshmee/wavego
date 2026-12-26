package web

import (
	"context"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/title"
)

// The flows page (v2.14 SPEC F1-F3): GET /flows, its data at GET /api/flows, and POST /api/flows, a page write
// like stop and resume (the same token, origin and host check).
//
// The page has two parts. "Start a flow": a repository, its stored plans with no unfinished run as checkboxes
// (put in order with up and down buttons), the flow branch checkbox, and the Preview lanes and Start buttons.
// "Flows": each flow of the allowed repositories, newest first, with each plan's state, run, pull request and
// reason, and a Stop or Resume button.
//
// The page reaches the flows through its Control: when the Control also implements Flows, the page lists what
// it gives and its buttons act through it; otherwise the page says flows are not available, as the run page's
// buttons do without a Control.
//
// POST /api/flows takes {"action", "repo", "plans", "name", "branch", "flow", "confirm"}:
//   - preview: Create with DryRun; answers {"target", "lanes", "waits", "problems"} and writes nothing;
//   - start: Create; with the second click's confirmation; answers {"id", "status"}, or {"error", "problems"};
//   - stop, resume: the flow named by "flow"; with the confirmation; answers {"status"} or {"error"};
//   - add (v2.17 SPEC G2): the plans to the end of the running flow named by "flow", through FlowAdder; with the
//     confirmation; answers {"status"}, or {"error", "problems"}.
//
// Every flow, and the preview, is drawn as a graph (v2.17 SPEC G1, flowgraph.go) above its table, when the
// Control also implements FlowLanes; the preview's answer carries it as "graph" and "at_once".
//
// A running or stopping flow says when it will be done and what it will cost (v2.29 SPEC S1) under its title and
// per plan in its table, when the Control also implements FlowLive; the data carries it as "finish".

// Flows lists, starts, stops and resumes flows (internal/flow's Store.List, Create, Stop and Resume) for the
// page, over the repositories it may act on.
type Flows interface {
	// FlowRepos are the repositories a flow may be started in (the allowed ones), each with its project.
	FlowRepos() ([]FlowRepo, error)
	// ListFlows lists the flows of repo, newest first; "" every repository.
	ListFlows(repo string) ([]flow.State, error)
	// CreateFlow is flow.Create: a dry run when in.DryRun.
	CreateFlow(ctx context.Context, in flow.CreateIn) (flow.CreateOut, error)
	// StopFlow and ResumeFlow are flow.Stop and flow.Resume of the flow id; status is a sentence for the page.
	StopFlow(id string) (status string, err error)
	ResumeFlow(ctx context.Context, id string) (status string, err error)
}

// FlowLanes gives a flow's lanes for its graph: what each plan waits for and why (flow.Lanes's Deps and Why,
// from the flow's flow.created and plan.added events). A page whose Control lacks it shows the tables alone.
type FlowLanes interface {
	FlowLanes(id string) (flow.Lanes, error)
}

// FlowLive gives when a running flow will be done and what it will have cost (flow.Live). A page whose Control
// lacks it shows no expected times.
type FlowLive interface {
	FlowFinish(id string) (flow.LiveFinish, error)
}

// FlowAdder adds plans to the end of a running flow (flow.Add of v2.17 SPEC G2, in the project of the flow id);
// a dry run when dryRun. A page whose Control lacks it offers no "Add plans".
type FlowAdder interface {
	AddFlow(ctx context.Context, project, id string, plans []string, dryRun bool) (flow.CreateOut, error)
}

// FlowRepo is a repository a flow may be started in: its folder and its project (the plan store's key).
type FlowRepo struct {
	Repo    string `json:"repo"`
	Project string `json:"project"`
}

// FlowsUnavailable is the sentence of the page, and the refusal of a write, when the page has no flows.
const FlowsUnavailable = "Flows are not available: this page was started without them."

// Sentences of the page when a part is empty.
const (
	FlowsNone        = "No flow yet."
	FlowsNoRepo      = "No repository a flow can start in: allow one with wavego allow."
	FlowsNoFreePlans = "No stored plan without an unfinished run: store one with wave_plan put."
)

// maxFlowBody bounds the body of a flows write: a list of plan names, never a file.
const maxFlowBody = 16 << 10

// FlowsPage is the data of /flows and /api/flows.
type FlowsPage struct {
	Available bool         `json:"available"`
	Error     string       `json:"error,omitempty"` // why a part could not be read, or that flows are not available
	Repo      string       `json:"repo,omitempty"`  // ?repo=: the repository chosen first in the form
	Repos     []FlowChoice `json:"repos"`
	Flows     []FlowRow    `json:"flows"`
	Live      bool         `json:"live"` // a flow is running or stopping
	// The page shows one tab of Flows, without the removed ones (v2.28 SPEC S2): Tab is "active" or "finished"
	// (?tab=), Pager the finished ones' pages and Removed how many of the tab were removed. One is the flow of
	// ?flow=, which is then shown alone, opened, whatever its tab and even when it was removed.
	Tab     string  `json:"tab"`
	Tabs    []Tab   `json:"tabs"`
	Pager   Pager   `json:"pager"`
	Removed Removed `json:"removed"`
	One     string  `json:"flow,omitempty"`
	shown   []FlowRow
}

// The tabs of the flows page, and how many finished flows are on one page.
const (
	flowTabActive   = "active"
	flowTabFinished = "finished"
	flowsPerPage    = 25
)

// Shown are the flows of the tab and page asked for.
func (p FlowsPage) Shown() []FlowRow { return p.shown }

// Finished reports whether the finished tab is open.
func (p FlowsPage) Finished() bool { return p.Tab == flowTabFinished }

// FinishedCount is how many flows the finished tab has.
func (p FlowsPage) FinishedCount() int { return p.Pager.Total }

func (p FlowsPage) head() (string, string, bool) { return "Flows", "flows", p.Live }

// Empty sentences for the template.
func (FlowsPage) None() string        { return FlowsNone }
func (FlowsPage) NoRepo() string      { return FlowsNoRepo }
func (FlowsPage) NoFreePlans() string { return FlowsNoFreePlans }
func (FlowRow) NoFreePlans() string   { return FlowsNoFreePlans }

// FlowChoice is one repository of the form with its stored plans that have no unfinished run and were not
// removed, by name.
type FlowChoice struct {
	Repo     string   `json:"repo"`
	Project  string   `json:"project"`
	Plans    []string `json:"plans"`
	Selected bool     `json:"selected,omitempty"`
	Error    string   `json:"error,omitempty"` // why its plans could not be listed
	// Choices are Plans with their titles; Removed counts the plans the owner removed.
	Choices []PlanChoice `json:"choices"`
	Removed Removed      `json:"removed"`
}

// PlanChoice is a plan the form offers. Ran: a run of it finished already.
type PlanChoice struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	Ran   bool   `json:"ran,omitempty"`
}

// Heading is the plan's name with its title as small print.
func (c PlanChoice) Heading() Heading { return planHeading(c.Name, c.Title) }

func planHeading(name, title string) Heading {
	if title == name {
		title = ""
	}
	return Heading{Title: name, Sub: title}
}

// Fresh are the plans that never finished a run, Ran those that did.
func (c FlowChoice) Fresh() []PlanChoice { return c.choices(false) }
func (c FlowChoice) Ran() []PlanChoice   { return c.choices(true) }

func (c FlowChoice) choices(ran bool) []PlanChoice {
	var out []PlanChoice
	for _, p := range c.Choices {
		if p.Ran == ran {
			out = append(out, p)
		}
	}
	return out
}

// FlowRow is one flow of the list.
type FlowRow struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Project   string        `json:"project"`
	Repo      string        `json:"repo"`
	Status    string        `json:"status"`
	Badge     string        `json:"-"`
	Target    string        `json:"target"`
	Branch    bool          `json:"branch,omitempty"`
	Created   string        `json:"created,omitempty"`
	PRURL     string        `json:"pr_url,omitempty"` // the flow branch's closing pull request
	Plans     []FlowPlanRow `json:"plans"`
	CanStop   bool          `json:"can_stop,omitempty"`
	CanResume bool          `json:"can_resume,omitempty"`
	// Graph is the flow drawn as a tree (flowgraph.go), "" when the lanes are not known; AtOnce the line
	// above it.
	Graph  template.HTML `json:"-"`
	AtOnce string        `json:"at_once,omitempty"`
	// CanAdd: the flow runs and the page can add plans to it; AddPlans are the stored plans of its repository
	// with no unfinished run that are not in it yet.
	CanAdd   bool     `json:"can_add,omitempty"`
	AddPlans []string `json:"add_plans,omitempty"`
	// Finish is when the flow will be done; nil for one that has ended or a page without FlowLive.
	Finish *FlowFinishRow `json:"finish,omitempty"`
	// Title and Sub are title.Flow's: the name the owner gave, with the plans' titles under it, or those titles.
	// Finished: under the finished tab; Hidden: removed from the board, and not active; Ended when it finished or
	// stopped, RFC 3339 (v2.28).
	Title    string     `json:"title"`
	Sub      string     `json:"sub,omitempty"`
	Finished bool       `json:"finished"`
	Hidden   bool       `json:"hidden"`
	Ended    string     `json:"ended,omitempty"`
	When     Ago        `json:"-"` // Ended for the page
	Remove   *Removable `json:"-"` // nil while it is active
}

// Heading is the flow's title. The plans' titles are its small print when it has a name.
func (r FlowRow) Heading() Heading { return Heading{Project: r.Project, Title: r.Title, Sub: r.Sub} }

// Line is the heading of a finished flow's one line: the title alone.
func (r FlowRow) Line() Heading { return Heading{Project: r.Project, Title: r.Title} }

// Folded reports whether the flow is one line that opens to its card: a finished one in the list.
func (p FlowsPage) Folded(r FlowRow) bool { return r.Finished && p.One == "" }

// Going reports whether the flow runs or stops, which its card stands out with.
func (r FlowRow) Going() bool { return r.Status == flow.FlowRunning || r.Status == flow.FlowStopping }

// Merged is "7 plans merged", or "6 of 7 plans merged".
func (r FlowRow) Merged() string {
	n := 0
	for _, p := range r.Plans {
		if p.State == flow.PlanMerged {
			n++
		}
	}
	if n == len(r.Plans) {
		return countWords(n, "plan", "plans") + " merged"
	}
	return fmtInt(int64(n)) + " of " + countWords(len(r.Plans), "plan", "plans") + " merged"
}

// flowLinePRs is how many pull requests a finished flow's line links.
const flowLinePRs = 6

// PRs are the plans' pull requests, for a finished flow's line; MorePRs is how many it leaves out.
func (r FlowRow) PRs() []FlowPart {
	all := r.allPRs()
	return all[:min(len(all), flowLinePRs)]
}

func (r FlowRow) MorePRs() int { return max(0, len(r.allPRs())-flowLinePRs) }

func (r FlowRow) allPRs() []FlowPart {
	var out []FlowPart
	for _, p := range r.Plans {
		if len(p.Parts) > 0 {
			out = append(out, p.Parts...)
		} else if p.PR > 0 {
			out = append(out, FlowPart{Part: 1, Of: 1, PR: p.PR, URL: p.PRURL})
		}
	}
	return out
}

// Stuck are the plans that wait for something, which the card says without its details being opened.
func (r FlowRow) Stuck() []FlowPlanRow {
	var out []FlowPlanRow
	for _, p := range r.Plans {
		if p.State == flow.PlanStuck {
			out = append(out, p)
		}
	}
	return out
}

// FlowPlanRow is one plan of a flow: its state, its run, its land's pull request and why it is stuck.
type FlowPlanRow struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	State       string `json:"state"`
	Badge       string `json:"-"`
	Run         string `json:"run,omitempty"`
	RunURL      string `json:"run_url,omitempty"`
	RunTitle    string `json:"run_title,omitempty"` // empty when the run is gone (v2.28)
	Land        string `json:"land,omitempty"`
	LandURL     string `json:"land_url,omitempty"`
	PR          int    `json:"pr,omitempty"`
	PRURL       string `json:"pr_url,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Todo        string `json:"todo,omitempty"`
	Question    string `json:"question,omitempty"`
	QuestionURL string `json:"question_url,omitempty"`
	// Note is the owner's note of the land queued last (v2.16 SPEC N2), shown next to the land.
	Note string `json:"note,omitempty"`
	// Parts are the pull requests of a run that opened several, in stack order (v2.22 SPEC S2); PR is then
	// the first. Empty for a run with one pull request.
	Parts []FlowPart `json:"parts,omitempty"`
	// Finish is when the plan is expected to start and be merged; nil for a merged or skipped one.
	Finish *FlowPlanFinish `json:"finish,omitempty"`
}

// Heading is the plan's name with its title as small print.
func (p FlowPlanRow) Heading() Heading { return planHeading(p.Name, p.Title) }

// FlowFinishRow is when a flow is expected to be done and what it will have cost (flow.LiveFinish), each with
// its low and high value. Times are RFC 3339; None is why there is no finish.
type FlowFinishRow struct {
	At          string  `json:"at,omitempty"`
	Low         string  `json:"low,omitempty"`
	High        string  `json:"high,omitempty"`
	Cost        float64 `json:"cost,omitempty"`
	CostLow     float64 `json:"cost_low,omitempty"`
	CostHigh    float64 `json:"cost_high,omitempty"`
	Basis       string  `json:"basis,omitempty"`
	None        string  `json:"none,omitempty"`
	WaitsForYou bool    `json:"waits_for_you,omitempty"`
	// The line of the card is Before, then You as a link to the questions, then After; without a link it is
	// all in Before.
	Before string `json:"-"`
	You    string `json:"-"`
	After  string `json:"-"`
}

// FlowPlanFinish is when a plan of a flow is expected to start and to be merged. Times are RFC 3339; Why is why
// there is none.
type FlowPlanFinish struct {
	Start string `json:"start,omitempty"`
	At    string `json:"at,omitempty"`
	Low   string `json:"low,omitempty"`
	High  string `json:"high,omitempty"`
	Why   string `json:"why,omitempty"`
	// Text is the table's cell, "about 23:40" or "starts about 22:10", and Title its tooltip; "" with a Why.
	Text  string `json:"-"`
	Title string `json:"-"`
}

// FlowPart is one pull request of a plan's stack: its place in it, its number and its link.
type FlowPart struct {
	Part int    `json:"part"`
	Of   int    `json:"of"`
	PR   int    `json:"pr"`
	URL  string `json:"url,omitempty"`
}

// flowsOf is the page's Flows, or nil.
func (s *Server) flowsOf() Flows {
	f, _ := s.ctl.(Flows)
	return f
}

// webLink keeps only an http or https address: a pull request link the page may show.
func webLink(u string) string {
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		return u
	}
	return ""
}

// flowBadge is the badge class of a plan or flow state.
func flowBadge(state string) string {
	switch state {
	case flow.PlanMerged, flow.FlowFinished:
		return "badge badge-done"
	case flow.PlanRunning, flow.PlanLanding: // also FlowRunning
		return "badge badge-running"
	case flow.PlanWaiting, flow.FlowStopping:
		return "badge badge-waiting"
	case flow.PlanStuck, flow.FlowStopped:
		return "badge badge-failed"
	}
	return "badge badge-muted"
}

func (s *Server) flowRow(st flow.State) FlowRow {
	r := FlowRow{ID: st.ID, Name: st.Name, Project: st.Project, Repo: st.Repo, Status: st.Status, Badge: flowBadge(st.Status),
		Target: st.Target, Branch: st.Branch, PRURL: webLink(st.PRURL), Plans: []FlowPlanRow{}}
	if !st.Created.IsZero() {
		r.Created = fmtTimeIn(st.Created, s.loc)
	}
	switch st.Status {
	case flow.FlowRunning:
		r.CanStop = true
	case flow.FlowStopped:
		r.CanResume = true
	}
	r.Finished, r.Ended = st.Status == flow.FlowFinished, apiTime(st.Ended)
	for _, p := range st.Plans {
		pr := FlowPlanRow{Name: p.Name, State: p.State, Badge: flowBadge(p.State), Run: p.Run, Land: p.Land, PR: p.PR,
			PRURL: webLink(p.PRURL), Reason: p.Reason, Todo: p.Todo, Question: p.Question, Note: p.Note}
		for i, n := range p.PRs {
			part := FlowPart{Part: i + 1, Of: len(p.PRs), PR: n}
			if i < len(p.PRURLs) {
				part.URL = webLink(p.PRURLs[i])
			}
			pr.Parts = append(pr.Parts, part)
		}
		if p.Run != "" {
			pr.RunURL = "/runs/" + url.PathEscape(p.Run)
		}
		if p.Land != "" {
			pr.LandURL = "/runs/" + url.PathEscape(p.Land)
		}
		if p.Question != "" {
			pr.QuestionURL = "/questions?kind=flow#" + url.PathEscape(p.Question)
		}
		r.Plans = append(r.Plans, pr)
	}
	return r
}

// flowWaitsForYou is what a flow.LiveFinish line says when the owner has something to answer.
const flowWaitsForYou = "waits for you"

// apiTime writes t for the page's data; "" for the zero time.
func apiTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// finishTime is the clock time of t in the page's zone, with the day when it is not the day of now.
func (s *Server) finishTime(t, now time.Time) string {
	t = t.In(s.loc)
	if t.Format(time.DateOnly) != now.In(s.loc).Format(time.DateOnly) {
		return t.Format("2 Jan 15:04")
	}
	return t.Format("15:04")
}

// setFinish puts the expected finish l on the flow's row and on each of its plans that is not over.
func (s *Server) setFinish(r *FlowRow, l flow.LiveFinish, now time.Time) {
	f := &FlowFinishRow{At: apiTime(l.Finish.Mid), Low: apiTime(l.Finish.Low), High: apiTime(l.Finish.High),
		CostLow: l.Cost[0], Cost: l.Cost[1], CostHigh: l.Cost[2], Basis: l.Basis, None: l.None, WaitsForYou: l.You}
	f.Before = l.Line(now, s.loc)
	if l.You {
		if before, after, ok := strings.Cut(f.Before, flowWaitsForYou); ok {
			f.Before, f.You, f.After = before, flowWaitsForYou, after
		}
	}
	r.Finish = f
	by := map[string]flow.PlanFinish{}
	for _, p := range l.Plans {
		by[p.Plan] = p
	}
	for i := range r.Plans {
		p := &r.Plans[i]
		pf, ok := by[p.Name]
		// The answer can be a little older than the row: a plan merged since then has nothing to expect.
		if !ok || p.State == flow.PlanMerged || p.State == flow.PlanSkipped {
			continue
		}
		p.Finish = &FlowPlanFinish{Start: apiTime(pf.Start.Mid), At: apiTime(pf.Finish.Mid), Low: apiTime(pf.Finish.Low),
			High: apiTime(pf.Finish.High), Why: pf.Why}
		if pf.Why != "" || pf.Finish.Mid.IsZero() {
			continue
		}
		done := s.finishTime(pf.Finish.Mid, now)
		between := s.finishTime(pf.Finish.Low, now) + " to " + s.finishTime(pf.Finish.High, now)
		if p.State == flow.PlanWaiting && !pf.Start.Mid.IsZero() {
			p.Finish.Text = "starts about " + s.finishTime(pf.Start.Mid, now)
			p.Finish.Title = "done about " + done + " (" + between + ")"
		} else {
			p.Finish.Text, p.Finish.Title = "about "+done, between
		}
	}
}

// unfinishedRun reports whether a plan run in this status still counts as unfinished: it runs, waits, or
// stopped and can be resumed. A finished or cancelled run is over.
func unfinishedRun(status string) bool {
	return status != core.RunFinished && status != core.RunCancelled
}

// freePlans fills the choice with the stored plans of its project whose newest run is not unfinished, by name.
func (s *Server) freePlans(c *FlowChoice, names *flowTitles, set hidden.Set) error {
	c.Plans, c.Choices = []string{}, []PlanChoice{}
	if s.plans == nil {
		return errors.New("the plan store is not open in this page")
	}
	infos, err := names.infos(c.Project)
	if err != nil {
		return err
	}
	last, activeRun := s.lastStoredRuns(c.Project, names.runs)
	removed := 0
	for _, in := range infos {
		if r, ok := last[in.Name]; ok && unfinishedRun(r.Status) {
			continue
		}
		if set.HidesPlan(c.Project, in.Name, activeRun[in.Name], in.PutAt) {
			removed++
			continue
		}
		c.Choices = append(c.Choices, PlanChoice{Name: in.Name, Title: title.Plan(c.Project, in.Name, in.Title),
			Ran: last[in.Name].Status == core.RunFinished})
	}
	c.Removed = removedOf(hidden.Plan, removed)
	sort.Slice(c.Choices, func(i, j int) bool { return title.Natural(c.Choices[i].Name, c.Choices[j].Name) })
	for _, p := range c.Choices {
		c.Plans = append(c.Plans, p.Name)
	}
	return nil
}

// flowTitles finds the titles of the plans of flows: the stored plan's, else its run's, else its name. It reads
// the plans of each project once.
type flowTitles struct {
	s     *Server
	runs  []core.RunSummary
	byID  map[string]core.RunSummary
	lists map[string]flowPlanList
}

type flowPlanList struct {
	infos []planstore.Info
	title map[string]string
	err   error
}

func (s *Server) flowTitles(runs []core.RunSummary) *flowTitles {
	t := &flowTitles{s: s, runs: runs, byID: map[string]core.RunSummary{}, lists: map[string]flowPlanList{}}
	for _, r := range runs {
		t.byID[r.ID] = r
	}
	return t
}

func (t *flowTitles) list(project string) flowPlanList {
	if l, ok := t.lists[project]; ok {
		return l
	}
	l := flowPlanList{title: map[string]string{}}
	if t.s.plans != nil && project != "" {
		l.infos, l.err = t.s.plans.List(project)
		if errors.Is(l.err, planstore.ErrNotFound) {
			l.err = nil
		}
		for _, in := range l.infos {
			l.title[in.Name] = title.Plan(project, in.Name, in.Title)
		}
	}
	t.lists[project] = l
	return l
}

func (t *flowTitles) infos(project string) ([]planstore.Info, error) {
	l := t.list(project)
	return l.infos, l.err
}

// plan is the title of a plan of a flow, whose run is run ("" when it has none).
func (t *flowTitles) plan(project, name, run string) string {
	if s := t.list(project).title[name]; s != "" {
		return s
	}
	if r, ok := t.byID[run]; ok && r.Title != "" {
		return r.Title
	}
	return title.Plan(project, name, "")
}

// entitle puts the titles on the flow's row and its plans, and gives what the graph says of each plan.
func (t *flowTitles) entitle(r *FlowRow) map[string]PlanInfo {
	info := map[string]PlanInfo{}
	var plans []string
	for i := range r.Plans {
		p := &r.Plans[i]
		p.Title = t.plan(r.Project, p.Name, p.Run)
		plans = append(plans, p.Title)
		in := PlanInfo{Title: p.Title}
		if run, ok := t.byID[p.Run]; ok && p.State == flow.PlanRunning {
			in.Done, in.Total = run.Done, run.Packages
		}
		info[p.Name] = in
	}
	r.Title, r.Sub = title.Flow(r.ID, r.Name, plans)
	return info
}

// flowsView reads the repositories with their free plans and the flows.
func (s *Server) flowsView(r *http.Request) FlowsPage {
	q := r.URL.Query()
	p := FlowsPage{Repo: strings.TrimSpace(q.Get("repo")), Repos: []FlowChoice{}, Flows: []FlowRow{}, Tabs: []Tab{},
		Tab: flowTabActive, One: strings.TrimSpace(q.Get("flow"))}
	if q.Get("tab") == flowTabFinished {
		p.Tab = flowTabFinished
	}
	fl := s.flowsOf()
	if fl == nil {
		p.Error = FlowsUnavailable
		return p
	}
	p.Available = true
	var problems []string
	repos, err := fl.FlowRepos()
	if err != nil {
		problems = append(problems, "the repositories cannot be read: "+err.Error())
	}
	list, lerr := fl.ListFlows("")
	var runs []core.RunSummary
	if len(repos) > 0 || len(list) > 0 {
		if runs, err = s.st.Runs(core.RunFilter{}); err != nil {
			problems = append(problems, "the runs cannot be read: "+err.Error())
		}
	}
	names, set := s.flowTitles(runs), s.hiddenSet()
	for i, rp := range repos {
		c := FlowChoice{Repo: rp.Repo, Project: rp.Project}
		if perr := s.freePlans(&c, names, set); perr != nil {
			c.Error = "the stored plans cannot be read: " + perr.Error()
		}
		c.Selected = rp.Repo == p.Repo || (p.Repo == "" && i == 0)
		p.Repos = append(p.Repos, c)
	}
	if lerr != nil {
		problems = append(problems, "the flows cannot be read: "+lerr.Error())
	}
	lanes, _ := fl.(FlowLanes)
	live, _ := fl.(FlowLive)
	_, canAdd := fl.(FlowAdder)
	for _, st := range list {
		row := s.flowRow(st)
		for i := range row.Plans {
			if r, ok := names.byID[row.Plans[i].Run]; ok {
				row.Plans[i].RunTitle = runTitle(r)
			}
		}
		row.When = s.ago(st.Ended)
		info := names.entitle(&row)
		if row.Hidden = set.HidesFlow(st.ID, st.Status); !row.Hidden && !hidden.FlowActive(st.Status) {
			row.Remove = s.removable(hidden.Flow, st.Project, st.ID, row.Title)
		}
		if lanes != nil {
			if ln, lerr := lanes.FlowLanes(st.ID); lerr != nil {
				problems = append(problems, "the lanes of "+st.ID+" cannot be read: "+lerr.Error())
			} else {
				row.Graph, row.AtOnce = flowGraphOf(st, ln, info)
			}
		}
		if canAdd && st.Status == flow.FlowRunning {
			row.CanAdd, row.AddPlans = true, addable(st, p.Repos)
		}
		if st.Status == flow.FlowRunning || st.Status == flow.FlowStopping {
			p.Live = true
			if live != nil {
				if l, lerr := live.FlowFinish(st.ID); lerr != nil {
					problems = append(problems, "the expected finish of "+st.ID+" cannot be read: "+lerr.Error())
				} else {
					s.setFinish(&row, l, s.clk.Now())
				}
			}
		}
		p.Flows = append(p.Flows, row)
	}
	p.Error = strings.Join(problems, "; ")
	p.choose(r)
	return p
}

// choose picks the flows the page shows from all of them: the one asked for, or those of the tab.
func (p *FlowsPage) choose(r *http.Request) {
	var active, finished []FlowRow
	removed := map[bool]int{} // by whether they are finished
	for _, f := range p.Flows {
		if f.ID == p.One {
			p.shown = []FlowRow{f}
		}
		switch {
		case f.Hidden:
			removed[f.Finished]++
		case f.Finished:
			finished = append(finished, f)
		default:
			active = append(active, f)
		}
	}
	p.Pager = NewPager(r, "", flowsPerPage, len(finished))
	p.Tabs = []Tab{{Label: "Active", Count: len(active), URL: "/flows", Here: p.One == "" && !p.Finished()},
		{Label: "Finished", Count: len(finished), URL: "/flows?tab=finished", Here: p.One == "" && p.Finished()}}
	if p.One != "" {
		return
	}
	p.Removed = removedOf(hidden.Flow, removed[p.Finished()])
	if p.Finished() {
		p.shown = finished[p.Pager.From:p.Pager.To]
	} else {
		p.shown = active
	}
}

// flowGraphOf draws a flow with its lanes and states.
func flowGraphOf(st flow.State, ln flow.Lanes, info map[string]PlanInfo) (template.HTML, string) {
	plans := st.Meta.Plans
	state := map[string]flow.PlanState{}
	for _, p := range st.Plans {
		state[p.Name] = p
	}
	if len(plans) == 0 {
		for _, p := range st.Plans {
			plans = append(plans, p.Name)
		}
	}
	return FlowGraph(plans, ln.Deps, ln.Why, state, info), flowAtOnce(plans, ln.Deps)
}

// addable are the free plans of the flow's repository that are not in the flow.
func addable(st flow.State, repos []FlowChoice) []string {
	in := map[string]bool{}
	for _, p := range st.Meta.Plans {
		in[p] = true
	}
	for _, p := range st.Plans {
		in[p.Name] = true
	}
	out := []string{}
	for _, c := range repos {
		if !sameDir(c.Repo, st.Repo) {
			continue
		}
		for _, p := range c.Plans {
			if !in[p] {
				out = append(out, p)
			}
		}
	}
	return out
}

func sameDir(a, b string) bool { return a != "" && filepath.Clean(a) == filepath.Clean(b) }

var (
	flowsOnce sync.Once
	flowsTmpl *template.Template
	flowsErr  error
)

// flowsTemplates parses the page once, for the fragments of a preview; the page itself uses pageTemplate.
func flowsTemplates() (*template.Template, error) {
	flowsOnce.Do(func() {
		flowsTmpl, flowsErr = template.New("layout.html").Funcs(funcs).Funcs(paletteFuncs).ParseFS(templateFS,
			append(slices.Clone(layoutFiles), "templates/flows.html")...)
	})
	return flowsTmpl, flowsErr
}

// flowsPage is GET /flows.
func (s *Server) flowsPage(w http.ResponseWriter, r *http.Request) {
	t, err := s.pageTemplate(nil, "templates/flows.html")
	if err != nil {
		http.Error(w, "web: template flows: "+err.Error(), http.StatusInternalServerError)
		return
	}
	p := s.flowsView(r)
	pd := pageData{API: "/api/flows", D: p}
	if r.URL.RawQuery != "" {
		pd.API += "?" + r.URL.RawQuery
	}
	s.frame(&pd)
	pd.Title, pd.Nav, pd.Live = p.head()
	var b strings.Builder
	if err := t.Execute(&b, pd); err != nil {
		http.Error(w, "web: render flows: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, b.String())
}

// flowsAPI is GET /api/flows.
func (s *Server) flowsAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.flowsView(r))
}

// flowBody is what the page's flow buttons post.
type flowBody struct {
	Action  string   `json:"action"` // preview | start | add | stop | resume
	Repo    string   `json:"repo"`
	Plans   []string `json:"plans"`
	Name    string   `json:"name"`
	Branch  bool     `json:"branch"`
	Flow    string   `json:"flow"`
	Confirm bool     `json:"confirm"`
}

// FlowWait is one plan of a preview that waits: the earlier plans it waits for and why, in the same order.
type FlowWait struct {
	Plan string   `json:"plan"`
	On   []string `json:"on"`
	Why  []string `json:"why"`
}

// FlowPreview is the answer of a preview: the lanes of the plans, what each waits for, and the refusals.
type FlowPreview struct {
	Target   string     `json:"target"`
	Lanes    [][]string `json:"lanes"`
	Waits    []FlowWait `json:"waits"`
	Problems []string   `json:"problems"`
	// Graph is the flow drawn as a tree (flowgraph.go) and AtOnce the line above it; "" with refusals.
	Graph  template.HTML `json:"graph,omitempty"`
	AtOnce string        `json:"at_once,omitempty"`
	// Shared are the shared files each plan changes that did not order it (v2.26 SPEC S1), in the plans' order;
	// empty with none or with refusals.
	Shared []FlowShared `json:"shared"`
	// Estimate is the estimates of the dry run drawn for under the lanes (v2.21 SPEC E2): each plan's line, the
	// flow's in bold, the basis in small print; "" with refusals or when Create gave none. The notes of Shared
	// are drawn above them, "<plan> also changes <path> with <plan> (merged at its land)".
	Estimate template.HTML `json:"estimate,omitempty"`
}

// FlowShared is a plan's notes of the shared files that did not order it: "also changes docs/COMMANDS.md with
// v2.18 (merged at its land)".
type FlowShared struct {
	Plan  string   `json:"plan"`
	Notes []string `json:"notes"`
}

// flowEstimateLine is one line of a preview's estimates: whose, the numbers (or why there are none) and the basis.
type flowEstimateLine struct {
	Plan, Text, Basis string
}

func flowEstimateLineOf(plan string, e core.Estimate) flowEstimateLine {
	text := strings.TrimPrefix(e.Line(), "estimate: ")
	l := flowEstimateLine{Plan: plan, Text: text}
	if e.None == "" {
		if i := strings.LastIndex(text, ", from "); i >= 0 {
			l.Text, l.Basis = text[:i], text[i+2:]
		}
	}
	return l
}

// flowSharedHTML draws the shared notes of a preview with the page's flow-shared template; "" with none.
func flowSharedHTML(shared []FlowShared) template.HTML {
	if len(shared) == 0 {
		return ""
	}
	t, err := flowsTemplates()
	if err != nil {
		return ""
	}
	var b strings.Builder
	if err := t.ExecuteTemplate(&b, "flow-shared", shared); err != nil {
		return ""
	}
	return template.HTML(b.String()) // the template escaped every name and note
}

// flowEstimatesHTML draws the estimates of a preview with the page's flow-estimates template; "" with none.
func flowEstimatesHTML(es *flow.Estimates) template.HTML {
	if es == nil {
		return ""
	}
	t, err := flowsTemplates()
	if err != nil {
		return ""
	}
	data := struct {
		Plans []flowEstimateLine
		Total *flowEstimateLine
	}{}
	for _, p := range es.Plans {
		data.Plans = append(data.Plans, flowEstimateLineOf(p.Plan, p.Estimate))
	}
	total := flowEstimateLineOf("", es.Total)
	data.Total = &total
	var b strings.Builder
	if err := t.ExecuteTemplate(&b, "flow-estimates", data); err != nil {
		return ""
	}
	return template.HTML(b.String()) // the template escaped every name and line
}

func flowPreview(plans []string, out flow.CreateOut, info map[string]PlanInfo) FlowPreview {
	pv := FlowPreview{Target: out.Target, Lanes: out.Lanes.Lanes, Waits: []FlowWait{}, Shared: []FlowShared{}, Problems: out.Problems}
	if pv.Lanes == nil {
		pv.Lanes = [][]string{}
	}
	if pv.Problems == nil {
		pv.Problems = []string{}
	}
	for _, p := range plans {
		if on := out.Lanes.Deps[p]; len(on) > 0 {
			pv.Waits = append(pv.Waits, FlowWait{Plan: p, On: on, Why: out.Lanes.Why[p]})
		}
	}
	if len(pv.Problems) == 0 {
		pv.Graph, pv.AtOnce = FlowGraph(plans, out.Lanes.Deps, out.Lanes.Why, nil, info), flowAtOnce(plans, out.Lanes.Deps)
		for _, p := range plans {
			if notes := out.Lanes.Shared[p]; len(notes) > 0 {
				pv.Shared = append(pv.Shared, FlowShared{Plan: p, Notes: notes})
			}
		}
		// flows.js shows the estimate's HTML under the lanes; the shared notes go there, above the estimates.
		pv.Estimate = flowSharedHTML(pv.Shared) + flowEstimatesHTML(out.Estimates)
	}
	return pv
}

// flowsPost is POST /api/flows, after guardWrite let it through.
func (s *Server) flowsPost(w http.ResponseWriter, r *http.Request) {
	fl := s.flowsOf()
	if fl == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": FlowsUnavailable})
		return
	}
	var b flowBody
	if err := bodyDecoder(w, r, maxFlowBody).Decode(&b); err != nil {
		if refuseTooLarge(w, err) {
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `Nothing was done: the request must be a JSON object such as {"action": "preview", "repo": ..., "plans": [...]}.`})
		return
	}
	switch b.Action = strings.TrimSpace(b.Action); b.Action {
	case "preview", "start":
		s.flowCreate(w, r, fl, b)
	case "add":
		s.flowAdd(w, r, fl, b)
	case "stop", "resume":
		s.flowControl(w, r, fl, b)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: the action " + strconv.Quote(b.Action) + " is not preview, start, add, stop or resume."})
	}
}

// flowCreate answers a preview (a dry run of Create) or a start.
func (s *Server) flowCreate(w http.ResponseWriter, r *http.Request, fl Flows, b flowBody) {
	b.Repo = strings.TrimSpace(b.Repo)
	repos, err := fl.FlowRepos()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": sentence(upFirst("the repositories cannot be read: " + err.Error()))})
		return
	}
	allowed, project := false, ""
	for _, rp := range repos {
		if rp.Repo == b.Repo {
			allowed, project = true, rp.Project
		}
	}
	if b.Repo == "" || !allowed {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: choose a repository a flow can start in."})
		return
	}
	plans := cleanPlans(b.Plans)
	if len(plans) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: tick at least one plan."})
		return
	}
	dry := b.Action == "preview"
	if !dry && !b.Confirm {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: the page asks first, and a start needs the confirmation of the second click."})
		return
	}
	out, err := fl.CreateFlow(r.Context(), flow.CreateIn{Repo: b.Repo, Plans: plans, Name: strings.TrimSpace(b.Name), Branch: b.Branch, DryRun: dry})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		writeJSON(w, http.StatusConflict, map[string]any{"error": sentence(upFirst(err.Error())), "problems": nonNil(out.Problems)})
		return
	}
	if dry {
		names, info := s.flowTitles(nil), map[string]PlanInfo{}
		for _, p := range plans {
			info[p] = PlanInfo{Title: names.plan(project, p, "")}
		}
		writeJSON(w, http.StatusOK, flowPreview(plans, out, info))
		return
	}
	if len(out.Problems) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "The flow was not started: " + strings.Join(out.Problems, "; ") + ".", "problems": out.Problems})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": out.ID, "status": "Flow " + out.ID + " started: " + countWords(len(plans), "plan", "plans") + " towards " + out.Target + "."})
}

// cleanPlans are the plan names sent, trimmed, each once, in order.
func cleanPlans(in []string) []string {
	var plans []string
	seen := map[string]bool{}
	for _, p := range in {
		if p = strings.TrimSpace(p); p != "" && !seen[p] {
			seen[p] = true
			plans = append(plans, p)
		}
	}
	return plans
}

// flowAdd adds the plans sent to the end of a running flow (v2.17 SPEC G2), after the second click.
func (s *Server) flowAdd(w http.ResponseWriter, r *http.Request, fl Flows, b flowBody) {
	ad, ok := fl.(FlowAdder)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Nothing was done: this page cannot add plans to a flow."})
		return
	}
	id := strings.TrimSpace(b.Flow)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: the request names no flow."})
		return
	}
	plans := cleanPlans(b.Plans)
	if len(plans) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: tick at least one plan."})
		return
	}
	if !b.Confirm {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: the page asks first, and adding plans needs the confirmation of the second click."})
		return
	}
	list, err := fl.ListFlows("")
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": sentence(upFirst("the flows cannot be read: " + err.Error()))})
		return
	}
	var st *flow.State
	for i := range list {
		if list[i].ID == id {
			st = &list[i]
			break
		}
	}
	if st == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Nothing was done: there is no flow " + id + "."})
		return
	}
	if st.Status == flow.FlowFinished || st.Status == flow.FlowStopped {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Nothing was done: flow " + id + " has ended (" + st.Status + "); start a new flow."})
		return
	}
	out, err := ad.AddFlow(r.Context(), st.Project, id, plans, false)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		writeJSON(w, http.StatusConflict, map[string]any{"error": sentence(upFirst(err.Error())), "problems": nonNil(out.Problems)})
		return
	}
	if len(out.Problems) > 0 {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "The plans were not added: " + strings.Join(out.Problems, "; ") + ".", "problems": out.Problems})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "Flow " + id + ": " + countWords(len(plans), "plan", "plans") + " added at the end (" + strings.Join(plans, ", ") + ")."})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// flowControl answers a stop or a resume of one flow.
func (s *Server) flowControl(w http.ResponseWriter, r *http.Request, fl Flows, b flowBody) {
	id := strings.TrimSpace(b.Flow)
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: the request names no flow."})
		return
	}
	if !b.Confirm {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: the page asks first, and the action needs the confirmation of the second click."})
		return
	}
	var status string
	var err error
	if b.Action == "stop" {
		status, err = fl.StopFlow(id)
	} else {
		status, err = fl.ResumeFlow(r.Context(), id)
	}
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Nothing was done: there is no flow " + id + "."})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": flowControlRefusal(b.Action, id, err)})
		return
	}
	if strings.TrimSpace(status) == "" {
		status = "flow " + id + ": " + map[string]string{"stop": "stopping", "resume": "resumed"}[b.Action]
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": sentence(upFirst(status))})
}

// flowControlRefusal words a refused stop or resume for a person: the flow's own sentence as it is, a file the
// flow cannot read without its path.
func flowControlRefusal(action, id string, err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		did := map[string]string{"stop": "stopped", "resume": "resumed"}[action]
		return "Nothing was done: flow " + id + " cannot be " + did + " now, because its files cannot be read (" + pe.Err.Error() + ")."
	}
	return sentence(upFirst(err.Error()))
}
