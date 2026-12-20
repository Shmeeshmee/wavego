package questions

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// fakeFlows is the flow store as package 1.2 builds it, faked: the open questions by repository; an answer
// closes its question.
type fakeFlows struct {
	open    map[string][]core.Question
	asked   []string // the repositories Questions was asked for
	answers [][]string
	err     error
}

func (f *fakeFlows) Questions(repo string) ([]core.Question, error) {
	f.asked = append(f.asked, repo)
	return f.open[repo], f.err
}

func (f *fakeFlows) Answer(project, id, plan, text, verdict, by string) error {
	f.answers = append(f.answers, []string{project, id, plan, text, verdict, by})
	for repo, qs := range f.open {
		f.open[repo] = slices.DeleteFunc(qs, func(q core.Question) bool { return q.ID == FlowID(id, plan) })
	}
	return nil
}

func flowQ(repo, flowID, plan string, asked time.Time) core.Question {
	return core.Question{ID: FlowID(flowID, plan), Kind: core.QuestionFlow, Blocking: true, Project: "a", Repo: repo,
		Issue: 12, URL: "https://example.invalid/o/a/pull/12", Asked: asked, Default: FlowRetry,
		Text: "Plan " + plan + ": the land waits\nPull request https://example.invalid/o/a/pull/12\nTo do: fix CI"}
}

// TestFlowQuestionsListed: the flow questions of every repository the inbox lists are blocking, with the
// others, oldest first; a repository of no run and not in tickets.repos is not asked.
func TestFlowQuestionsListed(t *testing.T) {
	w := newWorld(t)
	seed(w)
	e := w.env()
	older := t0.Add(time.Hour) // before every question of seed but the old run's
	f := &fakeFlows{open: map[string][]core.Question{
		"/r/a":     {flowQ("/r/a", "flow-20261201-100000", "v2", w.clk.Now())},
		"/r/b":     {flowQ("", "flow-20261201-090000", "v1", older)},
		"/r/other": {flowQ("/r/other", "flow-x", "v9", older)},
	}}
	e.Flows = f
	qs := list(t, e, false)
	got := ids(qs)
	want := []string{FlowID("flow-20261201-090000", "v1"), StoppedID(w.runs["b"].ID()), TicketID("tix", 7),
		PackageID(w.runs["a"].ID(), "1.1"), FlowID("flow-20261201-100000", "v2")}
	var blocking []string
	for _, q := range qs {
		if q.Blocking {
			blocking = append(blocking, q.ID)
		}
	}
	if !slices.Equal(blocking, want) {
		t.Fatalf("blocking %v, want %v (all %v)", blocking, want, got)
	}
	if slices.Contains(got, FlowID("flow-x", "v9")) || slices.Contains(f.asked, "/r/other") {
		t.Fatalf("a repository the inbox does not list was asked: %v %v", got, f.asked)
	}
	if !slices.Contains(f.asked, "/r/tix") || !slices.Contains(f.asked, "/r/old") {
		t.Fatalf("asked %v: want every run's repository and tickets.repos", f.asked)
	}
	q := qs[0]
	if q.Kind != core.QuestionFlow || q.Repo != "/r/b" || q.Default != FlowRetry {
		t.Fatalf("flow question %+v", q)
	}
	if n, u := FlowPR(q); n != 12 || !strings.HasSuffix(u, "/pull/12") {
		t.Fatalf("FlowPR %d %q", n, u)
	}
	if n, _ := FlowPR(core.Question{URL: "https://example.invalid/o/a/pull/34"}); n != 34 {
		t.Fatalf("FlowPR from the address: %d", n)
	}
	if fl, plan, ok := FlowOf(q.ID); !ok || fl != "flow-20261201-090000" || plan != "v1" {
		t.Fatalf("FlowOf %q %q %v", fl, plan, ok)
	}

	f.err = errors.New("bad flow.json")
	if _, err := List(t.Context(), e, false); err == nil || !strings.Contains(err.Error(), "bad flow.json") {
		t.Fatalf("a flow store error: %v", err)
	}
}

// TestAnswerFlow: skip (text or overrule) and retry (text, confirm) go to the flow store with the project,
// the flow and the plan; the question then closes, and a second answer is refused.
func TestAnswerFlow(t *testing.T) {
	cases := []struct {
		verdict, text   string
		wantText, wantV string
		skip            bool
	}{
		{core.AnswerVerdict, "skip", "skip", core.AnswerVerdict, true},
		{core.OverruleVerdict, "", "skip", core.OverruleVerdict, true},
		{core.AnswerVerdict, "retry", "retry", core.AnswerVerdict, false},
		{core.ConfirmVerdict, "", "retry", core.ConfirmVerdict, false},
		{core.AnswerVerdict, "CI is fixed now, try again", "CI is fixed now, try again", core.AnswerVerdict, false},
	}
	for _, c := range cases {
		t.Run(c.verdict+"-"+c.text, func(t *testing.T) {
			w := newWorld(t)
			w.newRun("/r/a", "a", "1.1")
			e := w.env()
			f := &fakeFlows{open: map[string][]core.Question{"/r/a": {flowQ("/r/a", "flow-1", "v2", t0)}}}
			e.Flows = f
			id := FlowID("flow-1", "v2")
			res, err := answer(e, id, c.verdict, c.text)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.answers) != 1 || !slices.Equal(f.answers[0], []string{"a", "flow-1", "v2", c.wantText, c.wantV, core.AnsweredByCLI}) {
				t.Fatalf("answers %v", f.answers)
			}
			if c.skip != strings.Contains(res.Did, "is skipped") || (!c.skip && !strings.Contains(res.Did, "queued again")) {
				t.Fatalf("did %q", res.Did)
			}
			if len(w.execs) != 0 {
				t.Fatalf("an answer to a flow question started %v", w.execs)
			}
			if slices.Contains(ids(list(t, e, false)), id) {
				t.Fatal("answered flow question still listed")
			}
			if _, err := answer(e, id, core.AnswerVerdict, "retry"); err == nil || !strings.Contains(err.Error(), "no open question") {
				t.Fatalf("second answer: %v", err)
			}
		})
	}
}

// TestAnswerFlowRefusals: an answer needs a text, and a flow store; an id of the wrong shape is no id.
func TestAnswerFlowRefusals(t *testing.T) {
	w := newWorld(t)
	w.newRun("/r/a", "a", "1.1")
	e := w.env()
	id := FlowID("flow-1", "v2")
	if _, err := answer(e, id, core.AnswerVerdict, "retry"); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("no flow store: %v", err)
	}
	e.Flows = &fakeFlows{open: map[string][]core.Question{"/r/a": {flowQ("/r/a", "flow-1", "v2", t0)}}}
	if _, err := answer(e, id, core.AnswerVerdict, " "); err == nil || !strings.Contains(err.Error(), "needs a text") {
		t.Fatalf("no text: %v", err)
	}
	if _, err := answer(e, "f:flow-1", core.AnswerVerdict, "skip"); err == nil || !strings.Contains(err.Error(), "f:<flow>:<plan>") {
		t.Fatalf("short id: %v", err)
	}
}

// TestNotifyFlow: a flow question is notified when notify.questions is on, and not when it is off or the
// question is no longer open.
func TestNotifyFlow(t *testing.T) {
	var sent []core.Question
	old := notifyQuestion
	notifyQuestion = func(_ config.Config, q core.Question, url string) error {
		if url != "http://page" {
			t.Errorf("page %q", url)
		}
		sent = append(sent, q)
		return nil
	}
	t.Cleanup(func() { notifyQuestion = old })
	f := &fakeFlows{open: map[string][]core.Question{"/r/a": {flowQ("", "flow-1", "v2", t0)}}}
	cfg := config.Default()
	id := FlowID("flow-1", "v2")

	cfg.Notify.Questions = false
	if err := NotifyFlow(cfg, f, "/r/a", id, "http://page"); err != nil || len(sent) != 0 {
		t.Fatalf("notify.questions off: %v %v", err, sent)
	}
	cfg.Notify.Questions = true
	if err := NotifyFlow(cfg, f, "/r/a/", id, "http://page"); err != nil || len(sent) != 1 ||
		sent[0].Kind != core.QuestionFlow || sent[0].Repo != "/r/a" || !sent[0].Blocking {
		t.Fatalf("notify.questions on: %v %+v", err, sent)
	}
	if err := NotifyFlow(cfg, f, "/r/a", FlowID("flow-1", "v3"), "http://page"); err != nil || len(sent) != 1 {
		t.Fatalf("not open: %v %v", err, sent)
	}
}

// TestFlowSkips: overrule or the text skip, in any case and with a full stop.
func TestFlowSkips(t *testing.T) {
	for _, c := range []struct {
		verdict, text string
		want          bool
	}{{core.OverruleVerdict, "", true}, {core.AnswerVerdict, " Skip. ", true}, {core.AnswerVerdict, "skip it later", false},
		{core.ConfirmVerdict, "", false}, {core.AnswerVerdict, "retry", false}} {
		if got := FlowSkips(c.verdict, c.text); got != c.want {
			t.Errorf("FlowSkips(%q, %q) = %v", c.verdict, c.text, got)
		}
	}
}
