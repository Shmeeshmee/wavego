package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// wave_answer (v2.12 SPEC Q10): list the owner's open questions and answer one with the owner's own words.

// ToolAnswer is the tool that lists and answers the owner's questions.
const ToolAnswer = "wave_answer"

// AnswerIn is the input of wave_answer.
type AnswerIn struct {
	Action  string `json:"action"`
	ID      string `json:"id,omitempty"`
	Text    string `json:"text,omitempty"`
	Verdict string `json:"verdict,omitempty"`
}

// answerDef is wave_answer as tools/list gives it.
var answerDef = toolDef{ToolAnswer, "The owner's questions: what package sessions, tickets, stopped runs and " +
	"flows (a plan stuck after its land: answer skip to skip it, retry to land it again) wait on, and the defaults of " +
	"reports to review. Use list to see the open questions (id, kind, blocking, project, " +
	"run or issue, package, asked, text, default); answer to answer one by its id. Answer only with the owner's " +
	"own words or decision from this conversation; never answer a question on the owner's behalf.",
	[]byte(`{"type":"object","properties":{` +
		`"action":{"type":"string","enum":["list","answer"],"description":"list or answer"},` +
		`"id":{"type":"string","description":"answer: the question's id, as list gives it"},` +
		`"text":{"type":"string","description":"answer: the owner's answer, or the text of an overrule"},` +
		`"verdict":{"type":"string","enum":["answer","confirm","overrule"],"description":"answer: answer (package, ticket, stopped, flow), or confirm / overrule (default; for a flow, retry / skip); default answer"}` +
		`},"required":["action"],"additionalProperties":false}`)}

// QuestionForge returns the forge that comments on a repository's issues, signed in as the owner; the command
// that starts the server sets it. Nil: answering a ticket's question says GitHub is not available here.
var QuestionForge func(repo string) (core.Forge, error)

// The inbox the tool reads and answers through; tests replace them.
var (
	listQuestions  = questions.List
	answerQuestion = questions.Answer
	// loadConfig reads the whole config again at every call of the tool.
	loadConfig = config.Load
	// answerWait is how long an answer waits for the resume it runs.
	answerWait = questions.ResumeWait
)

// questionOut is one open question as list gives it.
type questionOut struct {
	ID       string            `json:"id"`
	Kind     core.QuestionKind `json:"kind"`
	Blocking bool              `json:"blocking"`
	Project  string            `json:"project"`
	Run      string            `json:"run,omitempty"`
	Issue    int               `json:"issue,omitempty"`
	URL      string            `json:"url,omitempty"`
	Pkg      core.PackageID    `json:"pkg,omitempty"`
	Flow     string            `json:"flow,omitempty"` // a flow question's flow, plan and pull request
	Plan     string            `json:"plan,omitempty"`
	PR       int               `json:"pr,omitempty"`
	Asked    time.Time         `json:"asked"`
	Text     string            `json:"text"`
	Default  string            `json:"default,omitempty"`
	Cause    string            `json:"cause,omitempty"`
	NextStep string            `json:"next_step,omitempty"`
}

// questionsEnv is what the inbox reads and runs, as this server has it.
func (s *server) questionsEnv() (questions.Env, error) {
	cfg, err := loadConfig()
	if err != nil {
		return questions.Env{}, fmt.Errorf("read the config: %w", err)
	}
	bin := s.d.Self
	if bin == "" {
		bin = "wavego"
	}
	return questions.Env{
		Store: s.d.Store,
		Cfg:   cfg,
		Bin:   bin,
		// A resume runs in the run's repository and is waited for, so that its refusal is the tool's answer; a
		// poll is waited for as the other tools wait. One still going is left to finish.
		Exec: func(ctx context.Context, args ...string) error {
			var res execResult
			if repo := questions.RunRepo(ctx); repo != "" {
				res = s.execWait(context.WithoutCancel(ctx), repo, args, answerWait)
				if !res.done {
					return questions.ErrNoAnswerYet
				}
			} else {
				res = s.exec(ctx, "", args)
			}
			if res.done && (res.err != nil || res.exit != 0) {
				return fmt.Errorf("wavego %s failed (exit %d): %s", args[0], res.exit, res.message())
			}
			return nil
		},
		JiraForge: func(repo string) (core.IssueForge, error) { return TicketForge(cfg.Tickets, repo, nil) },
		Forge: func(repo string) (core.Forge, error) {
			if QuestionForge == nil {
				return nil, errors.New("GitHub is not available in this server; restart it with a wavego that has questions")
			}
			return QuestionForge(repo)
		},
		Tickets: func(repo string) ([]core.Ticket, error) {
			project, err := s.project(normRepo(repo))
			if err != nil {
				return nil, err
			}
			return tickets.List(cfg.Home, project)
		},
		Flows: questions.FlowStore(cfg.Home),
		Now:   s.d.Now,
	}, nil
}

// answer lists or answers the owner's questions. A question of a repository that is not allowed is left out
// of the list, and refused as every tool refuses it.
func (s *server) answer(ctx context.Context, in AnswerIn) (string, error) {
	switch in.Action {
	case "list":
		return s.answerList(ctx)
	case "answer":
		return s.answerOne(ctx, in)
	}
	return "", fmt.Errorf("action %q: use list or answer", in.Action)
}

func (s *server) answerList(ctx context.Context) (string, error) {
	e, err := s.questionsEnv()
	if err != nil {
		return "", err
	}
	qs, err := listQuestions(ctx, e, false)
	if err != nil {
		return "", err
	}
	out := []questionOut{}
	blocking := 0
	for _, q := range qs {
		if !s.ok(normRepo(q.Repo)) {
			continue
		}
		if q.Blocking {
			blocking++
		}
		o := questionOut{ID: q.ID, Kind: q.Kind, Blocking: q.Blocking, Project: q.Project, Run: q.Run,
			Issue: q.Issue, URL: q.URL, Pkg: q.Pkg, Asked: q.Asked, Text: q.Text, Default: q.Default,
			Cause: q.Cause, NextStep: q.NextStep}
		if q.Kind == core.QuestionFlow {
			o.Flow, o.Plan, _ = questions.FlowOf(q.ID)
			o.PR, o.URL = questions.FlowPR(q)
			o.Issue = 0
		}
		out = append(out, o)
	}
	res := map[string]any{"questions": out, "count": len(out), "waiting_on_you": blocking}
	if len(out) == 0 {
		res["note"] = "no open question"
	} else {
		res["next"] = "answer one with wave_answer answer, id and the owner's own words; never on the owner's behalf"
	}
	return jsonResult(res)
}

func (s *server) answerOne(ctx context.Context, in AnswerIn) (string, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		return "", errors.New("answer needs id, the question's id as wave_answer list gives it")
	}
	verdict := strings.TrimSpace(in.Verdict)
	if verdict == "" {
		verdict = core.AnswerVerdict
	}
	switch verdict {
	case core.AnswerVerdict, core.ConfirmVerdict, core.OverruleVerdict:
	default:
		return "", fmt.Errorf("verdict %q: give answer, confirm or overrule", in.Verdict)
	}
	kind, rest, ok := strings.Cut(id, ":")
	if !ok {
		return "", fmt.Errorf("id %q: not a question id; wave_answer list gives them", id)
	}
	// p:<run>:<pkg>, d:<run>:<pkg>:<n> and s:<run> name a run, refused as its repository is; t:<project>:<issue>
	// a ticket and f:<flow>:<plan> a flow's plan, refused when its repository is not allowed.
	if kind != "t" && kind != "f" {
		run, _, _ := strings.Cut(rest, ":")
		if _, _, err := s.openRun(run); err != nil {
			return "", err
		}
	}
	e, err := s.questionsEnv()
	if err != nil {
		return "", err
	}
	if kind == "t" || kind == "f" {
		qs, err := listQuestions(ctx, e, true)
		if err != nil {
			return "", err
		}
		for _, q := range qs {
			if q.ID == id {
				if _, err := s.allowed(q.Repo); err != nil {
					what := "ticket"
					if kind == "f" {
						what = "flow question"
					}
					return "", fmt.Errorf("%s %s: %w", what, id, err)
				}
				break
			}
		}
	}
	res, err := answerQuestion(ctx, e, core.AnswerRequest{ID: id, Text: in.Text, Verdict: verdict, By: core.AnsweredByChat})
	if err != nil {
		return "", err
	}
	if res.ID == "" {
		res.ID = id
	}
	return jsonResult(map[string]string{"id": res.ID, "did": res.Did,
		"next": "wave_answer list shows what is still open; wave_status follows the run"})
}
