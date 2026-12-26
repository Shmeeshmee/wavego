package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// webFlows fakes the flow store: its open questions; an answer closes one.
type webFlows struct {
	open    []core.Question
	answers [][]string
}

func (f *webFlows) Questions(repo string) ([]core.Question, error) {
	var out []core.Question
	for _, q := range f.open {
		if q.Repo == repo {
			out = append(out, q)
		}
	}
	return out, nil
}

func (f *webFlows) Answer(project, id, plan, text, verdict, by string) error {
	f.answers = append(f.answers, []string{project, id, plan, text, verdict, by})
	f.open = slices.DeleteFunc(f.open, func(q core.Question) bool { return q.ID == questions.FlowID(id, plan) })
	return nil
}

// realInbox is a Control whose questions are the inbox's own List and Answer over e.
type realInbox struct {
	fakeControl
	e questions.Env
}

func (r *realInbox) ListQuestions(ctx context.Context, all bool) ([]core.Question, error) {
	return questions.List(ctx, r.e, all)
}

func (r *realInbox) AnswerQuestion(ctx context.Context, a core.AnswerRequest) (core.AnswerResult, error) {
	return questions.Answer(ctx, r.e, a)
}

// TestQuestionsFlowPage: the page lists the flow questions of a repository with runs, blocking and oldest
// first, as kind flow with the flow, the plan and the pull request link, and the two buttons; Skip
// (overrule) and Retry (confirm) answer through the flow store, and each question is closed after.
func TestQuestionsFlowPage(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	startedRun(t, st, "x", "")
	f := &webFlows{}
	for i, plan := range []string{"v1", "v2"} {
		f.open = append(f.open, core.Question{ID: questions.FlowID("flow-1", plan), Kind: core.QuestionFlow, Blocking: true,
			Project: "a", Repo: storetest.RepoA, Issue: 40 + i, URL: "https://github.com/o/a/pull/4" + string(rune('0'+i)),
			Text: "Plan " + plan + ": the land waits", Default: "retry", Asked: askedAt.Add(time.Duration(i) * time.Minute)})
	}
	cfg := config.Default()
	cfg.Home = t.TempDir()
	in := &realInbox{e: questions.Env{Store: st, Cfg: cfg, Flows: f, Now: func() time.Time { return askedAt.Add(time.Hour) }}}
	a := newActServer(t, st, in)
	v1, v2 := questions.FlowID("flow-1", "v1"), questions.FlowID("flow-1", "v2")

	rec := a.do("GET", "/api/questions", "", "")
	var p QuestionsPage
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("api: %d %s", rec.Code, rec.Body)
	}
	if len(p.Waiting) != 2 || p.Blocking != 2 || p.Waiting[0].ID != v1 || p.Waiting[1].ID != v2 {
		t.Fatalf("waiting %+v", p.Waiting)
	}
	r := p.Waiting[0]
	if r.Kind != "flow" || r.Flow != "flow-1" || r.Plan != "v1" || r.PR != 40 || r.PRURL != "https://github.com/o/a/pull/40" ||
		r.Issue != 0 || r.IssueURL != "" || r.FlowURL != "/flows?flow=flow-1" {
		t.Fatalf("flow row %+v", r)
	}

	rec = a.do("GET", "/questions", "", "")
	body := rec.Body.String()
	for _, want := range []string{`data-kind="flow"`, `>flow</span>`, `</span> <a href="/flows?flow=flow-1">flow-1</a> &middot; plan v1`,
		`pull request <a href="https://github.com/o/a/pull/40">#40</a>`, `data-verdict="confirm"`, `>Retry the land</button>`,
		`data-verdict="overrule"`, `>Skip the plan</button>`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "issue #40") {
		t.Error("a flow question's pull request shown as an issue")
	}

	rec = a.do("POST", "/api/questions/"+v1+"/answer", testToken, `{"verdict":"overrule"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "is skipped") {
		t.Fatalf("skip: %d %s", rec.Code, rec.Body)
	}
	rec = a.do("POST", "/api/questions/"+v2+"/answer", testToken, `{"verdict":"confirm"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "queued again") {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body)
	}
	want := [][]string{{"a", "flow-1", "v1", "skip", core.OverruleVerdict, core.AnsweredByPage},
		{"a", "flow-1", "v2", "retry", core.ConfirmVerdict, core.AnsweredByPage}}
	if !slices.EqualFunc(f.answers, want, slices.Equal) {
		t.Fatalf("answers %v", f.answers)
	}
	rec = a.do("GET", "/api/questions", "", "")
	p = QuestionsPage{}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || len(p.Waiting) != 0 || p.Blocking != 0 {
		t.Fatalf("after the answers: %s", rec.Body)
	}
	rec = a.do("POST", "/api/questions/"+v1+"/answer", testToken, `{"verdict":"overrule"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no open question") {
		t.Fatalf("answer a closed question: %d %s", rec.Code, rec.Body)
	}
}
