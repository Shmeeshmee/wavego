package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// ToolTidy removes things from the board, restores them and lists what is removed (v2.28 SPEC S1, S7).
const ToolTidy = "wave_tidy"

// tidyBy is who a mark made here is by.
const tidyBy = "chat"

// The most things one call names, and the most an answer lists.
const (
	tidyMax   = 500
	tidyShown = 50
)

// Hidden keeps what the owner removed from the board; hidden.Store is one.
type Hidden interface {
	Load() (hidden.Set, error)
	Hide(now time.Time, by string, items ...hidden.Entry) error
	Restore(items ...hidden.Item) error
}

// TidyIn is the input of wave_tidy.
type TidyIn struct {
	Action   string     `json:"action"`
	Repo     string     `json:"repo"`
	Items    []TidyItem `json:"items,omitempty"`
	Finished bool       `json:"finished,omitempty"`
}

// TidyItem names one thing of the repository.
type TidyItem struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

var tidyDef = toolDef{ToolTidy, "Tidy wavego's board: remove runs, flows, stored plans, tickets and questions of a " +
	"repository from its pages, restore them, or list what is removed. Removing deletes nothing (no file, branch, " +
	"pull request or issue) and every number still counts what was removed. What is active, and a question a package or a flow " +
	"waits on, is refused. Use remove and restore only on the owner's word in this conversation; never tidy up on your own.",
	json.RawMessage(`{"type":"object","properties":{` +
		`"action":{"type":"string","enum":["remove","restore","list"],"description":"remove, restore or list"},` +
		`"repo":{"type":"string","description":"the repository, an absolute path listed in mcp.allow_repos"},` +
		`"items":{"type":"array","items":{"type":"object","properties":{` +
		`"kind":{"type":"string","enum":["run","flow","plan","ticket","question"],"description":"run (of a plan, a land or a test), flow, plan, ticket or question"},` +
		`"id":{"type":"string","description":"the run id, the flow id, the stored plan's name, the ticket as github:19 or jira:APP-12, or the question's id"}` +
		`},"required":["kind","id"],"additionalProperties":false},"description":"remove and restore: the things, at most 500"},` +
		`"finished":{"type":"boolean","description":"remove: every finished flow, every run that has ended and every stored plan that already ran; restore: every removed flow, run and plan"}` +
		`},"required":["action","repo"],"additionalProperties":false}`)}

// tidyOut is the answer of wave_tidy.
type tidyOut struct {
	Removed  []tidyLine    `json:"removed,omitempty"`
	Restored []tidyLine    `json:"restored,omitempty"`
	Count    int           `json:"count"`          // of what was removed, restored or listed
	More     int           `json:"more,omitempty"` // left out of the list for size
	Refused  []tidyRefused `json:"refused,omitempty"`
	Note     string        `json:"note"`
}

type tidyLine struct {
	Kind  hidden.Kind `json:"kind"`
	ID    string      `json:"id"`
	Title string      `json:"title,omitempty"`
	At    time.Time   `json:"at,omitzero"` // list: when it was removed, and by page or chat
	By    string      `json:"by,omitempty"`
}

type tidyRefused struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Error string `json:"error"`
}

// lines are the first entries as an answer lists them, and how many are left out.
func lines(list []hidden.Entry, when bool) (out []tidyLine, more int) {
	for _, e := range list[:min(len(list), tidyShown)] {
		l := tidyLine{Kind: e.Kind, ID: e.ID, Title: e.Title}
		if when {
			l.At, l.By = e.At.UTC().Truncate(time.Second), e.By
		}
		out = append(out, l)
	}
	return out, len(list) - len(out)
}

func (s *server) tidy(ctx context.Context, in TidyIn) (string, error) {
	switch in.Action {
	case "remove", "restore", "list":
	default:
		return "", fmt.Errorf("wave_tidy: action %q: give remove, restore or list", in.Action)
	}
	repo, err := s.allowed(in.Repo)
	if err != nil {
		return "", err
	}
	if s.d.Hidden == nil {
		return "", errors.New("wave_tidy: removing is not available in this server")
	}
	project, err := s.project(repo)
	if err != nil {
		return "", err
	}
	set, err := s.d.Hidden.Load()
	if err != nil {
		return "", fmt.Errorf("wave_tidy: %w", err)
	}
	b := &board{s: s, ctx: ctx, repo: repo, project: project, set: set}
	if in.Action == "list" {
		list, err := b.removed()
		if err != nil {
			return "", err
		}
		out := tidyOut{Count: len(list), Note: "removed from the board only; nothing was deleted and every number still counts it"}
		out.Removed, out.More = lines(list, true)
		if len(list) == 0 {
			out.Note = "nothing of this repository is removed"
		}
		return jsonResult(out)
	}
	if len(in.Items) == 0 && !in.Finished {
		return "", fmt.Errorf("wave_tidy %s: give items, or finished", in.Action)
	}
	if len(in.Items) > tidyMax {
		return "", fmt.Errorf("wave_tidy %s: %d items; give at most %d at once", in.Action, len(in.Items), tidyMax)
	}
	find := b.removable
	if in.Action == "restore" {
		find = b.restorable
	}
	out := tidyOut{}
	var done []hidden.Entry
	seen := map[hidden.Item]bool{}
	add := func(e hidden.Entry) {
		if !seen[e.Item] {
			seen[e.Item] = true
			done = append(done, e)
		}
	}
	for _, it := range in.Items {
		e, err := find(hidden.Kind(strings.TrimSpace(it.Kind)), strings.TrimSpace(it.ID))
		if err != nil {
			out.Refused = append(out.Refused, tidyRefused{Kind: it.Kind, ID: it.ID, Error: err.Error()})
			continue
		}
		add(e)
	}
	if in.Finished {
		more, err := b.finished(in.Action)
		if err != nil {
			return "", err
		}
		for _, e := range more {
			add(e)
		}
	}
	out.Count = len(done)
	if in.Action == "remove" {
		if len(done) > 0 {
			if err := hidden.Remove(s.d.Hidden, s.d.Now(), tidyBy, done...); err != nil {
				return "", fmt.Errorf("wave_tidy: %w", err)
			}
		}
		out.Removed, out.More = lines(done, false)
		out.Note = "removed from the board only: nothing was deleted, every number still counts it, and wave_tidy restore brings it back"
		if len(done) == 0 {
			out.Note = "nothing was removed"
		}
		return jsonResult(out)
	}
	if len(done) > 0 {
		items := make([]hidden.Item, len(done))
		for i, e := range done {
			items[i] = e.Item
		}
		if err := s.d.Hidden.Restore(items...); err != nil {
			return "", fmt.Errorf("wave_tidy: %w", err)
		}
	}
	out.Restored, out.More = lines(done, false)
	out.Note = "shown on the board again"
	if len(done) == 0 {
		out.Note = "nothing was restored"
	}
	return jsonResult(out)
}

// board is what one call of wave_tidy knows of a repository; each list is read once, when it is asked for.
type board struct {
	s             *server
	ctx           context.Context
	repo, project string
	set           hidden.Set

	runs      []core.RunSummary
	runsRead  bool
	questions []core.Question
	asked     bool
}

// allRuns are the runs of the repository, newest first.
func (b *board) allRuns() ([]core.RunSummary, error) {
	if b.runsRead {
		return b.runs, nil
	}
	all, err := b.s.d.Store.Runs(core.RunFilter{})
	if err != nil {
		return nil, err
	}
	for _, r := range all {
		if normRepo(r.Repo) == b.repo {
			b.runs = append(b.runs, r)
		}
	}
	b.runsRead = true
	return b.runs, nil
}

// planRuns are the newest run of a stored plan, "" when it never ran, and one that is active, "" without. A run
// is the plan's when it names it or has its prefix.
func (b *board) planRuns(name string) (last core.RunSummary, active string, err error) {
	runs, err := b.allRuns()
	if err != nil {
		return last, "", err
	}
	prefix := b.s.prefixOf(b.project, name)
	for _, r := range runs {
		if r.Plan != name && r.Plan != StorePrefix+name && (prefix == "" || r.Prefix != prefix) {
			continue
		}
		if hidden.RunActive(r.Status) {
			active = r.ID
		}
		if last.ID == "" || r.Started.After(last.Started) {
			last = r
		}
	}
	return last, active, nil
}

func (b *board) item(kind hidden.Kind, id string) hidden.Item {
	return hidden.Item{Kind: kind, Project: b.project, ID: id}
}

// removable is the thing with its title from wavego's own data, or why it cannot be removed.
func (b *board) removable(kind hidden.Kind, id string) (hidden.Entry, error) {
	none := hidden.Entry{}
	if id == "" {
		return none, errors.New("give its id")
	}
	if kind == hidden.Plan {
		id = strings.TrimPrefix(id, StorePrefix)
	}
	e := hidden.Entry{Item: b.item(kind, id)}
	switch kind {
	case hidden.Run:
		runs, err := b.allRuns()
		if err != nil {
			return none, err
		}
		for _, r := range runs {
			if r.ID == id {
				e.Title = runTitle(r)
				return e, hidden.RunRule(r.Status)
			}
		}
		return none, errors.New("no such run in this repository")
	case hidden.Flow:
		_, st, repo, err := b.s.flowOf("status", FlowIn{Flow: id})
		if err != nil || repo != b.repo {
			return none, errors.New("no such flow in this repository")
		}
		e.Title = b.s.flowTitle(st)
		return e, hidden.FlowRule(st.Status)
	case hidden.Plan:
		if b.s.d.Plans == nil {
			return none, errors.New("the plan store is not available in this server")
		}
		if _, _, err := b.s.d.Plans.Get(b.project, id); err != nil {
			return none, storeErr(err, b.project, id)
		}
		e.Title = b.s.planTitle(b.project, id)
		_, active, err := b.planRuns(id)
		if err != nil {
			return none, err
		}
		return e, hidden.PlanRule(active)
	case hidden.Ticket:
		cfg, err := loadConfig()
		if err != nil {
			return none, fmt.Errorf("read the config: %w", err)
		}
		list, err := tickets.List(cfg.Home, b.project)
		if err != nil {
			return none, err
		}
		for _, t := range list {
			if hidden.TicketID(t.Source, t.Number, t.Key) == id {
				e.Title = oneLine(t.Title, 120)
				return e, hidden.TicketRule(string(t.State))
			}
		}
		return none, errors.New("no such ticket in this repository; its id is github:<number> or jira:<key>")
	case hidden.Question:
		qs, err := b.allQuestions()
		if err != nil {
			return none, err
		}
		for _, q := range qs {
			if q.ID == id && normRepo(q.Repo) == b.repo {
				e.Title = oneLine(q.Text, 120)
				return e, hidden.QuestionRule(string(q.Kind))
			}
		}
		return none, errors.New("no such question in this repository; wave_answer list gives them")
	}
	return none, errors.New("kind: give run, flow, plan, ticket or question")
}

func (b *board) allQuestions() ([]core.Question, error) {
	if b.asked {
		return b.questions, nil
	}
	e, err := b.s.questionsEnv()
	if err != nil {
		return nil, err
	}
	if b.questions, err = listQuestions(b.ctx, e, true); err != nil {
		return nil, err
	}
	b.asked = true
	return b.questions, nil
}

// removed are the marks on things of the repository, newest first.
func (b *board) removed() ([]hidden.Entry, error) {
	out := []hidden.Entry{}
	for _, e := range b.set.List() {
		if e.Project == "" { // a mark that does not say its project: only what is found here is
			if _, err := b.removable(e.Kind, e.ID); err != nil {
				continue
			}
			e.Project = b.project
		}
		if e.Project == b.project {
			out = append(out, e)
		}
	}
	return out, nil
}

// restorable is the removed thing as its mark has it, or why there is none.
func (b *board) restorable(kind hidden.Kind, id string) (hidden.Entry, error) {
	if kind == hidden.Plan {
		id = strings.TrimPrefix(id, StorePrefix)
	}
	list, err := b.removed()
	if err != nil {
		return hidden.Entry{}, err
	}
	for _, e := range list {
		if e.Kind == kind && e.ID == id {
			return e, nil
		}
	}
	return hidden.Entry{}, errors.New("not removed from this repository's board; wave_tidy list gives what is")
}

// finished is what the input's finished means: to remove, the finished flows, ended runs and plans that already
// ran and are still shown; to restore, every removed flow, run and plan.
func (b *board) finished(action string) ([]hidden.Entry, error) {
	var out []hidden.Entry
	if action == "restore" {
		list, err := b.removed()
		for _, e := range list {
			if e.Kind == hidden.Flow || e.Kind == hidden.Run || e.Kind == hidden.Plan {
				out = append(out, e)
			}
		}
		return out, err
	}
	if FlowDeps != nil {
		st, err := b.s.flowStore(b.repo)
		if err != nil {
			return nil, err
		}
		all, err := flows.List(st, b.repo)
		if err != nil {
			return nil, err
		}
		for _, f := range all {
			if f.Status == flow.FlowFinished && !b.set.HidesFlow(f.ID, f.Status) {
				out = append(out, hidden.Entry{Item: b.item(hidden.Flow, f.ID), Title: b.s.flowTitle(f)})
			}
		}
	}
	runs, err := b.allRuns()
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		if hidden.RunRule(r.Status) == nil && !b.set.HidesRun(r.ID, r.Status) {
			out = append(out, hidden.Entry{Item: b.item(hidden.Run, r.ID), Title: runTitle(r)})
		}
	}
	if b.s.d.Plans == nil {
		return out, nil
	}
	plans, err := b.s.d.Plans.List(b.project)
	if err != nil {
		return nil, err
	}
	for _, p := range plans {
		last, active, err := b.planRuns(p.Name)
		if err != nil {
			return nil, err
		}
		// A plan put again after its last run has not run as it is now.
		if last.ID == "" || p.PutAt.After(last.Started) || hidden.PlanRule(active) != nil || b.set.HidesPlan(b.project, p.Name, active, p.PutAt) {
			continue
		}
		out = append(out, hidden.Entry{Item: b.item(hidden.Plan, p.Name), Title: b.s.planTitle(b.project, p.Name)})
	}
	return out, nil
}
