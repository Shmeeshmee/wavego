package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestAnswerToolListed: wave_answer is a tool, listed before wave_tickets, and its description says to answer
// only with the owner's own words.
func TestAnswerToolListed(t *testing.T) {
	if !slices.Contains(Tools, ToolAnswer) || ToolAnswer != "wave_answer" {
		t.Fatalf("Tools %v", Tools)
	}
	if !strings.Contains(answerDef.Description, "only with the owner's own words") ||
		!strings.Contains(answerDef.Description, "never answer a question on the owner's behalf") {
		t.Errorf("description: %s", answerDef.Description)
	}
	e := setup(t, 0)
	if out := e.request("tools/list", nil).raw; !strings.Contains(out, `"name":"wave_answer"`) {
		t.Fatalf("tools/list: %s", out)
	}
}

// fakeInbox replaces the inbox for a test: List answers qs, Answer records what it was asked.
type fakeInbox struct {
	qs     []core.Question
	asked  []core.AnswerRequest
	env    questions.Env
	answer error
}

func (f *fakeInbox) install(t *testing.T) {
	t.Helper()
	l, a, c := listQuestions, answerQuestion, loadConfig
	t.Cleanup(func() { listQuestions, answerQuestion, loadConfig = l, a, c })
	loadConfig = func() (config.Config, error) { return config.Config{Home: t.TempDir()}, nil }
	listQuestions = func(_ context.Context, e questions.Env, _ bool) ([]core.Question, error) {
		f.env = e
		return f.qs, nil
	}
	answerQuestion = func(_ context.Context, e questions.Env, r core.AnswerRequest) (core.AnswerResult, error) {
		f.env = e
		if f.answer != nil {
			return core.AnswerResult{}, f.answer
		}
		f.asked = append(f.asked, r)
		return core.AnswerResult{ID: r.ID, Did: "recorded; the run resumes with it"}, nil
	}
}

// TestAnswerList: list gives the open questions of the allowed repositories, with their id, kind, blocking,
// project, run or issue, package, asked, text and default; one of a repository not allowed is left out.
func TestAnswerList(t *testing.T) {
	e := setup(t, 0)
	asked := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	f := &fakeInbox{qs: []core.Question{
		{ID: "p:" + e.ids[3] + ":3.1", Kind: core.QuestionPackage, Blocking: true, Project: storetest.ProjectB,
			Repo: storetest.RepoB, Run: e.ids[3], Pkg: "3.1", Text: "1. Keep the old flag?", Default: "keep it", Asked: asked},
		{ID: "t:beta:7", Kind: core.QuestionTicket, Blocking: true, Project: storetest.ProjectB, Repo: storetest.RepoB,
			Issue: 7, URL: "https://example.com/7", Text: "which page?", Asked: asked},
		{ID: "d:" + e.ids[0] + ":1.1:1", Kind: core.QuestionDefault, Project: storetest.ProjectA, Repo: storetest.RepoA,
			Run: e.ids[0], Pkg: "1.1", Text: "named it x", Asked: asked},
	}}
	f.install(t)
	out, isErr := e.call(ToolAnswer, map[string]any{"action": "list"})
	if isErr {
		t.Fatalf("list: %s", out)
	}
	var got struct {
		Questions    []map[string]any `json:"questions"`
		Count        int              `json:"count"`
		WaitingOnYou int              `json:"waiting_on_you"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got.Count != 2 || got.WaitingOnYou != 2 || len(got.Questions) != 2 {
		t.Fatalf("list: %s", out)
	}
	q := got.Questions[0]
	for k, want := range map[string]any{"id": "p:" + e.ids[3] + ":3.1", "kind": "package", "blocking": true,
		"project": storetest.ProjectB, "run": e.ids[3], "pkg": "3.1", "asked": "2026-12-03T09:00:00Z",
		"text": "1. Keep the old flag?", "default": "keep it"} {
		if q[k] != want {
			t.Errorf("%s = %v, want %v (%s)", k, q[k], want, out)
		}
	}
	if got.Questions[1]["issue"] != float64(7) {
		t.Errorf("ticket: %v", got.Questions[1])
	}
	if f.env.Store == nil || f.env.Bin != "/bin/wavego" || f.env.Now == nil || f.env.Exec == nil || f.env.Forge == nil {
		t.Errorf("env: %+v", f.env)
	}
	if _, err := f.env.Forge("/x"); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Errorf("forge without QuestionForge: %v", err)
	}
}

// TestAnswerByChat: answer passes the id, text and verdict with by chat and says what it did; verdict defaults
// to answer.
func TestAnswerByChat(t *testing.T) {
	e := setup(t, 0)
	f := &fakeInbox{qs: []core.Question{{ID: "t:beta:7", Kind: core.QuestionTicket, Repo: storetest.RepoB}}}
	f.install(t)
	id := "p:" + e.ids[3] + ":3.1"
	out, isErr := e.call(ToolAnswer, map[string]any{"action": "answer", "id": id, "text": "keep the flag"})
	if isErr || !strings.Contains(out, "recorded; the run resumes with it") {
		t.Fatalf("answer: %v %s", isErr, out)
	}
	out, isErr = e.call(ToolAnswer, map[string]any{"action": "answer", "id": "t:beta:7", "text": "the run page"})
	if isErr {
		t.Fatalf("ticket: %s", out)
	}
	out, isErr = e.call(ToolAnswer, map[string]any{"action": "answer", "id": "d:" + e.ids[3] + ":3.1:2",
		"verdict": "overrule", "text": "call it y"})
	if isErr {
		t.Fatalf("overrule: %s", out)
	}
	want := []core.AnswerRequest{
		{ID: id, Text: "keep the flag", Verdict: "answer", By: "chat"},
		{ID: "t:beta:7", Text: "the run page", Verdict: "answer", By: "chat"},
		{ID: "d:" + e.ids[3] + ":3.1:2", Text: "call it y", Verdict: "overrule", By: "chat"},
	}
	if !slices.Equal(f.asked, want) {
		t.Fatalf("asked %+v, want %+v", f.asked, want)
	}
	// The inbox's refusal is the tool's.
	f.answer = errors.New("refused: p:x:1.1 is not an open question")
	if out, isErr := e.call(ToolAnswer, map[string]any{"action": "answer", "id": id, "text": "x"}); !isErr ||
		!strings.Contains(out, "not an open question") {
		t.Fatalf("refusal: %v %s", isErr, out)
	}
}

// TestAnswerRefused: a run of a repository not allowed, a ticket of one, no id, an unknown verdict and an
// unknown action are refused before the inbox answers.
func TestAnswerRefused(t *testing.T) {
	e := setup(t, 0)
	f := &fakeInbox{qs: []core.Question{{ID: "t:alpha:3", Kind: core.QuestionTicket, Repo: storetest.RepoA}}}
	f.install(t)
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "answer", "id": "s:" + e.ids[0], "text": "go on"}, "no allowed repository"},
		{map[string]any{"action": "answer", "id": "t:alpha:3", "text": "yes"}, "refused"},
		{map[string]any{"action": "answer", "text": "yes"}, "needs id"},
		{map[string]any{"action": "answer", "id": "s:" + e.ids[3], "verdict": "maybe"}, "answer, confirm or overrule"},
		{map[string]any{"action": "answer", "id": "nonsense"}, "not a question id"},
		{map[string]any{"action": "guess"}, "list or answer"},
	} {
		if out, isErr := e.call(ToolAnswer, c.args); !isErr || !strings.Contains(out, c.want) {
			t.Errorf("%v: %v %s", c.args, isErr, out)
		}
	}
	if len(f.asked) != 0 {
		t.Fatalf("answered %+v", f.asked)
	}
}

// TestAnswerListEmpty: no open question says so.
func TestAnswerListEmpty(t *testing.T) {
	e := setup(t, 0)
	(&fakeInbox{}).install(t)
	if out, isErr := e.call(ToolAnswer, map[string]any{"action": "list"}); isErr || !strings.Contains(out, `"count":0`) ||
		!strings.Contains(out, "no open question") {
		t.Fatalf("list: %v %s", isErr, out)
	}
}

// TestAnswerResumesInTheRunsRepository (v2.31 SPEC S2): an answer by chat runs the resume in the run's
// repository, gives back its refusal with the question still open, and then takes the same answer again.
func TestAnswerResumesInTheRunsRepository(t *testing.T) {
	e := setup(t, 5*time.Second)
	id := stoppedInB(t, e)
	refuse := true
	e.runner.OnFunc("/bin/wavego resume", func(core.Call) core.Response {
		if refuse {
			return core.Response{Stderr: "wavego: the feature branch is gone", Exit: 2}
		}
		return core.Response{Stdout: "started"}
	})
	args := map[string]any{"action": "answer", "id": "s:" + id, "text": "go on"}
	if out, isErr := e.call(ToolAnswer, args); !isErr || !strings.Contains(out, "wavego: the feature branch is gone") {
		t.Fatalf("refused: %v %s", isErr, out)
	}
	if out, _ := e.call(ToolAnswer, map[string]any{"action": "list"}); !strings.Contains(out, "s:"+id) {
		t.Fatalf("the question is not open after the refusal: %s", out)
	}
	refuse = false
	if out, isErr := e.call(ToolAnswer, args); isErr || !strings.Contains(out, "the run resumes with this note") {
		t.Fatalf("again: %v %s", isErr, out)
	}
	n := 0
	for _, c := range e.runner.Calls() {
		if len(c.Args) > 0 && c.Args[0] == "resume" {
			if n++; c.Dir != storetest.RepoB {
				t.Errorf("resumed in %q, want %s", c.Dir, storetest.RepoB)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d resumes, want 2", n)
	}
}

// TestAnswerResumeHangs: a resume that does not answer in time is left to go on, and the tool says so.
func TestAnswerResumeHangs(t *testing.T) {
	old := answerWait
	answerWait = 50 * time.Millisecond
	t.Cleanup(func() { answerWait = old })
	e := setup(t, 5*time.Second)
	id := stoppedInB(t, e)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	e.runner.OnFunc("/bin/wavego resume", func(core.Call) core.Response { <-release; return core.Response{} })
	out, isErr := e.call(ToolAnswer, map[string]any{"action": "answer", "id": "s:" + id, "text": "go on"})
	if isErr || !strings.Contains(out, "has not answered yet; look at the run in a minute") {
		t.Fatalf("%v %s", isErr, out)
	}
}

// stoppedInB adds a stopped run of the allowed repository B and returns its id.
func stoppedInB(t *testing.T, e *env) string {
	t.Helper()
	r, err := e.st.CreateRun(core.RunMeta{Project: storetest.ProjectB, Repo: storetest.RepoB, PlanDir: "docs/q", Prefix: "q"})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Project: storetest.ProjectB, Repo: storetest.RepoB, Prefix: "q"}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunStopped, Reason: "package 1.1 failed"}),
	} {
		if err := r.Emit(ev); err != nil {
			t.Fatal(err)
		}
	}
	return r.ID()
}
