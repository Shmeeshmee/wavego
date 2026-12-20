package questions

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/notify"
)

// Flow questions (v2.14 SPEC F4): a flow's plan stuck after its land asks the owner whether to retry the land
// or skip the plan. The flow store keeps them, as events of the flow; the inbox lists and answers them like
// the others.

// Flows is where the flow questions are: flow.Store; tests fake it.
type Flows interface {
	// Questions are the open flow questions of a repository.
	Questions(repo string) ([]core.Question, error)
	// Answer appends the owner's answer to the flow as plan.answered; the flow's supervisor acts on it.
	Answer(project, id, plan, text, verdict, by string) error
}

// FlowStore is the flow store of home as Flows.
func FlowStore(home string) Flows {
	return flow.Store{Home: home}
}

// FlowID is the id of a flow question: f:<flow>:<plan>.
func FlowID(flowID, plan string) string { return "f:" + flowID + ":" + plan }

// The answers to a flow question (SPEC F4): skip leaves the plan out, retry queues its land again.
const (
	FlowSkip  = "skip"
	FlowRetry = "retry"
)

// FlowSkips reports whether an answer skips the plan: the verdict overrule, or the text "skip".
func FlowSkips(verdict, text string) bool {
	if verdict == core.OverruleVerdict {
		return true
	}
	t := strings.ToLower(strings.TrimSpace(text))
	t = strings.TrimRight(t, ".!")
	return t == FlowSkip
}

// repos are the repositories the inbox lists: those of every run of the store and of tickets.repos, cleaned,
// in order.
func (e Env) repos() ([]string, error) {
	seen := map[string]bool{}
	var out []string
	addRepo := func(r string) {
		r = strings.TrimSpace(r)
		if r == "" {
			return
		}
		r = filepath.Clean(r)
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	if e.Store != nil {
		runs, err := e.Store.Runs(core.RunFilter{})
		if err != nil {
			return nil, err
		}
		for _, sum := range runs {
			addRepo(sum.Repo)
		}
	}
	for _, r := range e.ticketRepos() {
		addRepo(r)
	}
	sort.Strings(out)
	return out, nil
}

// flowQuestions are the open flow questions of the repositories, each blocking, of kind flow.
func (e Env) flowQuestions(ctx context.Context, repos []string) ([]core.Question, error) {
	if e.Flows == nil {
		return nil, nil
	}
	var out []core.Question
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		qs, err := e.Flows.Questions(repo)
		if err != nil {
			return nil, fmt.Errorf("the flow questions of %s: %w", repo, err)
		}
		for _, q := range qs {
			q.Kind, q.Blocking = core.QuestionFlow, true
			if q.Repo == "" {
				q.Repo = repo
			}
			if q.Project == "" {
				q.Project = filepath.Base(repo)
			}
			if q.Default == "" {
				q.Default = FlowRetry
			}
			out = append(out, q)
		}
	}
	return out, nil
}

// answerFlow answers a flow question: skip (or verdict overrule) skips the plan, anything else queues its
// land again. The answer is an event of the flow; the question closes with it.
func (e Env) answerFlow(ctx context.Context, ref ref, rec Record) (core.AnswerResult, error) {
	if e.Flows == nil {
		return core.AnswerResult{}, errors.New("questions: flows are not available here")
	}
	repos, err := e.repos()
	if err != nil {
		return core.AnswerResult{}, err
	}
	qs, err := e.flowQuestions(ctx, repos)
	if err != nil {
		return core.AnswerResult{}, err
	}
	var q *core.Question
	for i := range qs {
		if qs[i].ID == rec.ID {
			q = &qs[i]
			break
		}
	}
	if q == nil {
		return core.AnswerResult{}, fmt.Errorf("refused: %s: flow %s has no open question for plan %s (answered, or the "+
			"plan is no longer stuck); `wavego questions` lists the open ones", rec.ID, ref.flow, ref.plan)
	}
	skip := FlowSkips(rec.Verdict, rec.Text)
	text := rec.Text
	if text == "" {
		text = FlowRetry
		if skip {
			text = FlowSkip
		}
	}
	if err := e.Flows.Answer(q.Project, ref.flow, ref.plan, text, rec.Verdict, rec.By); err != nil {
		return core.AnswerResult{}, fmt.Errorf("questions: answer %s: %w", rec.ID, err)
	}
	did := "recorded; the land of plan " + ref.plan + " of flow " + ref.flow + " is queued again"
	if skip {
		did = "recorded; plan " + ref.plan + " of flow " + ref.flow + " is skipped, its pull request left open, " +
			"and the plans that wait on it may start"
	}
	return core.AnswerResult{ID: rec.ID, Did: did}, nil
}

// notifyQuestion is notify.Question; tests replace it.
var notifyQuestion = notify.Question

// NotifyFlow notifies the owner of the open flow question id of repo, as package questions are notified:
// only when notify.questions is on. The flow's supervisor calls it once each time a plan goes stuck after its
// land. A question that is not open (answered meanwhile) is not notified.
func NotifyFlow(cfg config.Config, flows Flows, repo, id, pageURL string) error {
	if !cfg.Notify.Questions || flows == nil {
		return nil
	}
	e := Env{Cfg: cfg, Flows: flows}
	qs, err := e.flowQuestions(context.Background(), []string{filepath.Clean(repo)})
	if err != nil {
		return err
	}
	for _, q := range qs {
		if q.ID == id {
			return notifyQuestion(cfg, q, pageURL)
		}
	}
	return nil
}

// prNumber matches the number at the end of a pull request's address.
var prNumber = regexp.MustCompile(`/pull/(\d+)/?$`)

// FlowPR is the pull request of a flow question: its number and its address (Question.URL); the number is
// Question.Issue, else read from the address.
func FlowPR(q core.Question) (int, string) {
	n, u := q.Issue, strings.TrimSpace(q.URL)
	if n == 0 {
		if m := prNumber.FindStringSubmatch(u); m != nil {
			n, _ = strconv.Atoi(m[1])
		}
	}
	return n, u
}

// FlowOf is the flow and the plan a flow question's id names; ok false for another id.
func FlowOf(id string) (flowID, plan string, ok bool) {
	r, ok := parseID(id)
	if !ok || r.kind != core.QuestionFlow {
		return "", "", false
	}
	return r.flow, r.plan, true
}
