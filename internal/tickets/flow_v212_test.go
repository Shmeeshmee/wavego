package tickets

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// pollNotify runs one poll whose Deps.Notify is notify.
func (e *flowEnv) pollNotify(notify func(core.Question) error) {
	e.t.Helper()
	d := e.deps()
	d.Notify = notify
	if _, err := Poll(context.Background(), PollDeps{Deps: d}, PollOptions{}); err != nil {
		e.t.Fatalf("poll: %v", err)
	}
	e.tick()
}

// TestFlowQuestionNotifies: a ticket entering question notifies the owner once, with its question; later
// polls of the waiting ticket do not notify again (v2.12 SPEC Q8).
func TestFlowQuestionNotifies(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego")
	e.plans[7] = PlanResult{Summary: "Add a flag.", Questions: []string{"Which name should the flag have?", " And its short form? "}}
	var sent []core.Question
	notify := func(q core.Question) error { sent = append(sent, q); return nil }

	e.pollNotify(notify) // picked, and moved on to planning
	if len(sent) != 0 {
		t.Fatalf("planning notified %+v", sent)
	}
	e.pollNotify(notify)
	tk := e.want(7, core.TicketQuestion)
	e.pollNotify(notify)
	e.want(7, core.TicketQuestion)
	if len(sent) != 1 {
		t.Fatalf("notified %d times: %+v", len(sent), sent)
	}
	q := sent[0]
	if q.ID != "t:alpha:7" || q.Kind != core.QuestionTicket || !q.Blocking || q.Project != "alpha" || q.Repo != repoA ||
		q.Issue != 7 || q.Text != "1. Which name should the flag have?\n2. And its short form?" || !q.Asked.Equal(tk.AskedAt) {
		t.Errorf("question %+v", q)
	}
}

// TestFlowQuestionNotifyFails: a failing notification is only logged; the ticket still waits in question.
func TestFlowQuestionNotifyFails(t *testing.T) {
	var log bytes.Buffer
	old := logOut
	t.Cleanup(func() { logOut = old })
	logOut = &log
	e := newFlow(t)
	e.issue(7, "wavego")
	e.plans[7] = PlanResult{Questions: []string{"Which name?"}}
	fail := func(core.Question) error { return errors.New("notify t:alpha:7: command: exit 3") }
	e.pollNotify(fail)
	e.pollNotify(fail)
	e.want(7, core.TicketQuestion)
	e.labels(7, "wavego", LabelWorking, LabelQuestion)
	if !strings.Contains(log.String(), "question t:alpha:7 failed") || !strings.Contains(log.String(), "exit 3") {
		t.Errorf("log %q", log.String())
	}
}
