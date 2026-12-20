package mcp

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// mcpFlows fakes the flow store: its open questions; an answer closes one.
type mcpFlows struct {
	open    []core.Question
	answers [][]string
}

func (f *mcpFlows) Questions(repo string) ([]core.Question, error) {
	var out []core.Question
	for _, q := range f.open {
		if q.Repo == repo {
			out = append(out, q)
		}
	}
	return out, nil
}

func (f *mcpFlows) Answer(project, id, plan, text, verdict, by string) error {
	f.answers = append(f.answers, []string{project, id, plan, text, verdict, by})
	f.open = slices.DeleteFunc(f.open, func(q core.Question) bool { return q.ID == questions.FlowID(id, plan) })
	return nil
}

// TestAnswerFlowByChat: the real inbox over the server's runs and a fake flow store: list gives the flow
// questions of the allowed repository (blocking, oldest first) with flow, plan and pull request, and not the
// one of a repository not allowed; skip and retry answer by chat; each is closed after.
func TestAnswerFlowByChat(t *testing.T) {
	e := setup(t, 0)
	asked := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	q := func(repo, project, plan string, n int) core.Question {
		return core.Question{ID: questions.FlowID("flow-1", plan), Kind: core.QuestionFlow, Blocking: true, Project: project,
			Repo: repo, URL: "https://example.com/o/r/pull/" + plan[1:], Text: "Plan " + plan + " is stuck", Default: "retry",
			Asked: asked.Add(time.Duration(n) * time.Minute)}
	}
	f := &mcpFlows{open: []core.Question{q(storetest.RepoB, storetest.ProjectB, "v12", 1),
		q(storetest.RepoB, storetest.ProjectB, "v11", 0), q(storetest.RepoA, storetest.ProjectA, "v13", 0)}}
	l, a, c := listQuestions, answerQuestion, loadConfig
	t.Cleanup(func() { listQuestions, answerQuestion, loadConfig = l, a, c })
	loadConfig = func() (config.Config, error) { return config.Config{Home: t.TempDir()}, nil }
	listQuestions = func(ctx context.Context, env questions.Env, all bool) ([]core.Question, error) {
		env.Flows = f
		return questions.List(ctx, env, all)
	}
	answerQuestion = func(ctx context.Context, env questions.Env, r core.AnswerRequest) (core.AnswerResult, error) {
		env.Flows = f
		return questions.Answer(ctx, env, r)
	}
	listFlows := func() []map[string]any {
		t.Helper()
		out, isErr := e.call(ToolAnswer, map[string]any{"action": "list"})
		var got struct {
			Questions []map[string]any `json:"questions"`
		}
		if isErr || json.Unmarshal([]byte(out), &got) != nil {
			t.Fatalf("list: %s", out)
		}
		var fl []map[string]any
		for _, q := range got.Questions {
			if q["kind"] == "flow" {
				fl = append(fl, q)
			}
		}
		return fl
	}
	fl := listFlows()
	if len(fl) != 2 || fl[0]["id"] != "f:flow-1:v11" || fl[1]["id"] != "f:flow-1:v12" {
		t.Fatalf("flow questions %v", fl)
	}
	for k, want := range map[string]any{"blocking": true, "flow": "flow-1", "plan": "v11", "pr": float64(11),
		"url": "https://example.com/o/r/pull/11", "default": "retry"} {
		if fl[0][k] != want {
			t.Errorf("%s = %v, want %v", k, fl[0][k], want)
		}
	}

	if out, isErr := e.call(ToolAnswer, map[string]any{"action": "answer", "id": "f:flow-1:v13", "verdict": "overrule"}); !isErr ||
		!strings.Contains(out, "flow question f:flow-1:v13") {
		t.Fatalf("a flow of a repository not allowed: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolAnswer, map[string]any{"action": "answer", "id": "f:flow-1:v11", "text": "skip"}); isErr ||
		!strings.Contains(out, "is skipped") {
		t.Fatalf("skip: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolAnswer, map[string]any{"action": "answer", "id": "f:flow-1:v12", "verdict": "confirm"}); isErr ||
		!strings.Contains(out, "queued again") {
		t.Fatalf("retry: %v %s", isErr, out)
	}
	want := [][]string{{storetest.ProjectB, "flow-1", "v11", "skip", "answer", "chat"},
		{storetest.ProjectB, "flow-1", "v12", "retry", "confirm", "chat"}}
	if !slices.EqualFunc(f.answers, want, slices.Equal) {
		t.Fatalf("answers %v", f.answers)
	}
	if fl := listFlows(); len(fl) != 0 {
		t.Fatalf("answered flow questions still listed: %v", fl)
	}
	if out, isErr := e.call(ToolAnswer, map[string]any{"action": "answer", "id": "f:flow-1:v11", "text": "retry"}); !isErr ||
		!strings.Contains(out, "no open question") {
		t.Fatalf("a closed flow question: %v %s", isErr, out)
	}
}
