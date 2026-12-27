// Package questions is the owner's inbox (v2.12 SPEC Q4): the open questions of every allowed repository, from
// the runs' folded states, their reports and the tickets store, and the one place that answers them.
package questions

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// Env is what List and Answer read and run.
type Env struct {
	Store core.Store
	Cfg   config.Config
	Bin   string                                          // the wavego binary, for detached resume and poll
	Exec  func(ctx context.Context, args ...string) error // runs Bin with args, detached; tests fake it
	Forge func(repo string) (core.Forge, error)           // comments on issues
	// JiraForge comments on the issues of a repository of tickets.jira_projects (v2.15); nil: Jira is not
	// available, and an answer to such a ticket is refused.
	JiraForge func(repo string) (core.IssueForge, error)
	Tickets   func(repo string) ([]core.Ticket, error)
	Flows     Flows // the flow questions (v2.14 SPEC F4); nil lists none
	Now       func() time.Time
}

func (e Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e Env) retention() time.Duration {
	if e.Cfg.Retention.Questions > 0 {
		return e.Cfg.Retention.Questions
	}
	return 336 * time.Hour
}

// Listed is one question of the inbox and whether it is closed: answered, dismissed or resumed. Only Inbox
// with all gives closed ones.
type Listed struct {
	core.Question
	Closed bool `json:"closed,omitempty"`
}

// List returns the open questions of every allowed repository, blocking first, oldest first; with all, also
// the closed ones and the ones older than retention.questions.
func List(ctx context.Context, e Env, all bool) ([]core.Question, error) {
	items, err := Inbox(ctx, e, all)
	if err != nil {
		return nil, err
	}
	out := make([]core.Question, 0, len(items))
	for _, it := range items {
		out = append(out, it.Question)
	}
	return out, nil
}

// defaults is report.Defaults; tests replace it.
var defaults = report.Defaults

// Inbox is List with each question's Closed mark.
//
// Repositories: every run of the store (but land runs) and every repository of tickets.repos; the flow
// questions of every repository of a run or of tickets.repos. Which of them
// a caller may show is the caller's rule (the chat tool's allow list); Question.Repo carries the repository.
func Inbox(ctx context.Context, e Env, all bool) ([]Listed, error) {
	if e.Store == nil {
		return nil, errors.New("questions: no run store")
	}
	runs, err := e.Store.Runs(core.RunFilter{})
	if err != nil {
		return nil, err
	}
	since := e.now().Add(-e.retention())
	byID := map[string]Listed{}
	add := func(l Listed) {
		if old, ok := byID[l.ID]; ok && !old.Closed {
			return
		}
		byID[l.ID] = l
	}
	for _, sum := range runs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if sum.Kind == core.RunKindLand || core.RunKind(sum.Prefix) == core.RunKindLand {
			continue
		}
		recent := sum.Ended.IsZero() || !sum.Ended.Before(since)
		ended := sum.Status == core.RunFinished || sum.Status == core.RunCancelled
		if !all && !recent && ended {
			continue
		}
		run, err := e.Store.OpenRun(sum.ID)
		if err != nil {
			continue // a run removed since the history was read
		}
		st, err := run.State()
		if err != nil {
			return nil, err
		}
		recs, err := ReadAnswers(run.Dir())
		if err != nil {
			return nil, err
		}
		last := lastByID(recs)
		project := st.Project
		if project == "" {
			project = sum.Project
		}
		repo := st.Repo
		if repo == "" {
			repo = sum.Repo
		}
		base := core.Question{Project: project, Repo: repo, Run: sum.ID}

		// package: a package in question, from the folded state; whatever the run's age.
		for _, b := range st.Batches {
			for _, p := range b.Packages {
				if p.Status != core.PkgQuestion || p.Question == nil {
					continue
				}
				q := base
				q.ID, q.Kind, q.Blocking, q.Pkg = PackageID(sum.ID, p.ID), core.QuestionPackage, true, p.ID
				q.Text, q.Default, q.Asked = strings.Join(p.Question.Questions, "\n"), p.Question.Default, p.EndedAt
				closed := answeredSince(last, q.ID, q.Asked)
				if closed && !all {
					continue
				}
				add(Listed{Question: q, Closed: closed})
			}
		}
		if !all && !recent {
			continue
		}
		// stopped: a plan run that ended stopped or interrupted, not by a budget stop.
		if stoppedOpen(st) {
			q := base
			q.ID, q.Kind, q.Blocking = StoppedID(sum.ID), core.QuestionStopped, true
			q.Text, q.Asked = stoppedText(st, run.Dir()), runEnded(run)
			if q.Asked.IsZero() {
				q.Asked = sum.Ended
			}
			if q.Asked.IsZero() {
				q.Asked = sum.Started
			}
			if st.Triage != nil && st.Triage.Finished {
				q.Cause, q.NextStep = diagnosis(run.Dir(), st.Triage)
			}
			closed := answeredSince(last, q.ID, q.Asked)
			if !closed || all {
				add(Listed{Question: q, Closed: closed})
			}
		}
		// default: the items under QUESTIONS FOR A PERSON of the package, integration and join reports.
		for _, b := range st.Batches {
			ids := make([]core.PackageID, 0, len(b.Packages)+1)
			for _, p := range b.Packages {
				ids = append(ids, p.ID)
			}
			ids = append(ids, core.IntegrationPkg(b.N))
			for _, j := range b.Joins {
				ids = append(ids, core.JoinPkg(j.K))
			}
			for _, id := range ids {
				path := reportPath(run.Dir(), st, id)
				body, err := os.ReadFile(path)
				if err != nil {
					continue
				}
				asked := sum.Started
				if fi, err := os.Stat(path); err == nil {
					asked = fi.ModTime()
				}
				// Every item is numbered, those that ask nothing too: the number is in the ids already answered.
				for i, item := range defaults(string(body)) {
					if !report.Asks(item) {
						continue
					}
					item = report.AskText(item)
					q := base
					q.ID, q.Kind, q.Pkg, q.Text, q.Asked = DefaultID(sum.ID, id, i+1), core.QuestionDefault, id, item, asked
					_, closed := last[q.ID]
					if closed && !all {
						continue
					}
					add(Listed{Question: q, Closed: closed})
				}
			}
		}
		// closed questions that are no longer in the state (a package answered and continued, a run resumed).
		if all {
			for _, r := range last {
				if _, ok := byID[r.ID]; ok || r.Kind == string(core.QuestionDefault) {
					continue
				}
				q := base
				q.ID, q.Kind, q.Blocking, q.Pkg = r.ID, core.QuestionKind(r.Kind), true, core.PackageID(r.Pkg)
				q.Text, q.Asked = r.Question, r.Asked
				add(Listed{Question: q, Closed: true})
			}
		}
	}

	ts, err := e.ticketQuestions(ctx, all)
	if err != nil {
		return nil, err
	}
	for _, l := range ts {
		add(l)
	}
	repos, err := e.repos()
	if err != nil {
		return nil, err
	}
	fs, err := e.flowQuestions(ctx, repos)
	if err != nil {
		return nil, err
	}
	for _, q := range fs {
		add(Listed{Question: q})
	}

	out := make([]Listed, 0, len(byID))
	for _, l := range byID {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Closed != b.Closed {
			return !a.Closed
		}
		if a.Blocking != b.Blocking {
			return a.Blocking
		}
		if !a.Asked.Equal(b.Asked) {
			return a.Asked.Before(b.Asked)
		}
		return a.ID < b.ID
	})
	return out, nil
}

// ticketQuestions lists the tickets in question of tickets.repos; with all, also the answered ones.
func (e Env) ticketQuestions(ctx context.Context, all bool) ([]Listed, error) {
	if e.Tickets == nil {
		return nil, nil
	}
	var out []Listed
	for _, repo := range e.ticketRepos() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		project, err := projectName(e.Store, repo)
		if err != nil {
			return nil, err
		}
		ts, err := e.Tickets(repo)
		if err != nil {
			return nil, fmt.Errorf("the tickets of %s: %w", repo, err)
		}
		for _, t := range ts {
			q := core.Question{ID: TicketID(project, t.Number), Kind: core.QuestionTicket, Blocking: true, Project: project,
				Repo: repo, Issue: t.Number, URL: t.URL, Text: strings.Join(t.Questions, "\n"), Asked: t.AskedAt}
			if q.Asked.IsZero() {
				q.Asked = t.Updated
			}
			if t.State == core.TicketQuestion {
				out = append(out, Listed{Question: q})
				continue
			}
			if !all {
				continue
			}
			recs, err := readRecords(ticketAnswersPath(e.Cfg.Home, project, t.Number))
			if err != nil {
				return nil, err
			}
			if r, ok := lastByID(recs)[q.ID]; ok {
				q.Text, q.Asked = r.Question, r.Asked
				out = append(out, Listed{Question: q, Closed: true})
			}
		}
	}
	return out, nil
}

// ticketRepos is tickets.repos, cleaned, without repeats.
func (e Env) ticketRepos() []string {
	var out []string
	seen := map[string]bool{}
	for _, r := range e.Cfg.Tickets.Repos {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if a, err := filepath.Abs(r); err == nil {
			r = a
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// projectName names the project of a repository as runs name it: through the run store when it can, else the
// folder's name.
func projectName(st any, repo string) (string, error) {
	if p, ok := st.(interface {
		ProjectName(string) (string, error)
	}); ok {
		return p.ProjectName(repo)
	}
	return filepath.Base(repo), nil
}

// stoppedOpen reports whether a run asks to be resumed: a plan run that ended stopped or interrupted, and
// not by a budget stop.
func stoppedOpen(st core.RunState) bool {
	if st.Kind == core.RunKindLand || st.StopBy == "budget" {
		return false
	}
	return st.Status == core.RunStopped || st.Status == core.RunInterrupted
}

// maxTriageFile is how much of triage.md the inbox reads.
const maxTriageFile = 64 << 10

// diagnosis is the cause and the whole next step of a run's triage, from triage.md in its folder; when the
// file is gone or names neither, what the event kept: the kind and the start of the next step.
func diagnosis(dir string, t *core.TriageState) (cause, next string) {
	if f, err := os.Open(filepath.Join(dir, core.TriageFile)); err == nil {
		defer f.Close()
		if md, err := io.ReadAll(io.LimitReader(f, maxTriageFile)); err == nil {
			r, _ := triage.Parse(md) // what it found is returned beside the error of what is missing
			cause, next = r.Cause, r.Next
		}
	}
	return cmp.Or(cause, t.Kind), cmp.Or(next, t.Next)
}

// stoppedText is the question of a stopped run: why it stopped, for a merge that stopped also what it stopped
// for and where its batch report is, and what to do.
func stoppedText(st core.RunState, runDir string) string {
	s := "The run " + st.Status
	if st.Reason != "" {
		s += ": " + st.Reason
	}
	s = report.EndSentence(s)
	if m, ok := report.StoppedMerge(st, runDir); ok {
		s += " " + report.EndSentence(m.Text(st.Reason))
	}
	return s + " Resume it with a note for its sessions."
}

// reportPath is the report of a package, of an integration ("batch-<n>") or of a join session of the run
// ("join-<k>"), in the run folder. It does not create the package folder as Run.PkgDir would.
func reportPath(runDir string, st core.RunState, id core.PackageID) string {
	if n := core.IntegrationBatch(id); n > 0 {
		return filepath.Join(runDir, "batches", strconv.Itoa(n), "report.md")
	}
	if j := st.Join(id); j != nil {
		return filepath.Join(core.JoinDir(runDir, j.K), "report.md")
	}
	return filepath.Join(runDir, "packages", string(id), "report.md")
}

// The ids of the kinds of question (SPEC Q1).

// PackageID is the id of a package question: p:<run>:<pkg>.
func PackageID(run string, pkg core.PackageID) string { return "p:" + run + ":" + string(pkg) }

// TicketID is the id of a ticket question: t:<project>:<issue>.
func TicketID(project string, issue int) string { return "t:" + project + ":" + strconv.Itoa(issue) }

// DefaultID is the id of the n-th default (from 1) of a package or integration report: d:<run>:<pkg>:<n>.
func DefaultID(run string, pkg core.PackageID, n int) string {
	return "d:" + run + ":" + string(pkg) + ":" + strconv.Itoa(n)
}

// StoppedID is the id of a stopped run's question: s:<run>.
func StoppedID(run string) string { return "s:" + run }

// ref is a parsed question id.
type ref struct {
	kind    core.QuestionKind
	run     string
	pkg     core.PackageID
	project string
	n       int    // the issue of a ticket, the item of a default
	flow    string // a flow question's flow
	plan    string // a flow question's plan
}

func parseID(id string) (ref, bool) {
	parts := strings.Split(strings.TrimSpace(id), ":")
	for _, p := range parts {
		if p == "" {
			return ref{}, false
		}
	}
	num := func(s string) int {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || strconv.Itoa(n) != s {
			return 0
		}
		return n
	}
	switch {
	case parts[0] == "p" && len(parts) == 3:
		return ref{kind: core.QuestionPackage, run: parts[1], pkg: core.PackageID(parts[2])}, true
	case parts[0] == "s" && len(parts) == 2:
		return ref{kind: core.QuestionStopped, run: parts[1]}, true
	case parts[0] == "d" && len(parts) == 4 && num(parts[3]) > 0:
		return ref{kind: core.QuestionDefault, run: parts[1], pkg: core.PackageID(parts[2]), n: num(parts[3])}, true
	case parts[0] == "t" && len(parts) == 3 && num(parts[2]) > 0:
		return ref{kind: core.QuestionTicket, project: parts[1], n: num(parts[2])}, true
	case parts[0] == "f" && len(parts) == 3:
		return ref{kind: core.QuestionFlow, flow: parts[1], plan: parts[2]}, true
	}
	return ref{}, false
}
