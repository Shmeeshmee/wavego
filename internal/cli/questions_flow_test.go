package cli

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// cliFlows fakes the flow store: its open questions; an answer closes one.
type cliFlows struct {
	open    []core.Question
	answers [][]string
}

func (f *cliFlows) Questions(repo string) ([]core.Question, error) {
	var out []core.Question
	for _, q := range f.open {
		if q.Repo == repo {
			out = append(out, q)
		}
	}
	return out, nil
}

func (f *cliFlows) Answer(project, id, plan, text, verdict, by string) error {
	f.answers = append(f.answers, []string{project, id, plan, text, verdict, by})
	f.open = slices.DeleteFunc(f.open, func(q core.Question) bool { return q.ID == questions.FlowID(id, plan) })
	return nil
}

// flowInbox is the inbox world with two flow questions of its repository, the older first.
func flowInbox(t *testing.T) (*inboxWorld, *cliFlows) {
	w := newInboxWorld(t)
	f := &cliFlows{}
	for i, plan := range []string{"v1", "v2"} {
		f.open = append(f.open, core.Question{ID: questions.FlowID("flow-20261201-090000", plan), Kind: core.QuestionFlow,
			Blocking: true, Project: "app", Repo: "/r/app", URL: "https://example.invalid/o/app/pull/1" + plan[1:],
			Text: "Plan " + plan + ": the land left the pull request\nTo do: fix CI", Default: "retry",
			Asked: time.Date(2020, 1, 1+i, 0, 0, 0, 0, time.UTC)})
	}
	questionsEnv = func(cmd *cobra.Command) (questions.Env, func(), error) {
		st, err := store.OpenWith(w.home, store.Options{NoSync: true})
		if err != nil {
			return questions.Env{}, nil, err
		}
		e := questions.NewEnv(config.Default(), st, "/bin/wavego")
		e.Exec = func(_ context.Context, args ...string) error { w.execs = append(w.execs, args); return nil }
		e.Flows = f
		return e, func() { st.Close() }, nil
	}
	return w, f
}

// TestQuestionsFlow: the command lists flow questions first (blocking, oldest first) as kind flow with the
// pull request; answer skips with "skip" and retries with --confirm, then each is closed.
func TestQuestionsFlow(t *testing.T) {
	w, f := flowInbox(t)
	v1, v2 := questions.FlowID("flow-20261201-090000", "v1"), questions.FlowID("flow-20261201-090000", "v2")
	out, errOut, code := inboxRun(t, "", "questions")
	i1, i2, ip := strings.Index(out, v1), strings.Index(out, v2), strings.Index(out, questions.PackageID(w.run, "1.1"))
	if code != 0 || !strings.Contains(out, "Waiting on you (4)") || i1 < 0 || i2 < i1 || ip < i2 ||
		!strings.Contains(out, v1+"  flow app flow-20261201-090000 plan v1") ||
		!strings.Contains(out, "pull request https://example.invalid/o/app/pull/11") ||
		!strings.Contains(out, "default: retry") || !strings.Contains(out, "skip` skips the plan") {
		t.Fatalf("questions: %d %q %q", code, out, errOut)
	}

	out, errOut, code = inboxRun(t, "", "answer", v1, "skip")
	if code != 0 || !strings.Contains(out, "plan v1 of flow flow-20261201-090000 is skipped") {
		t.Fatalf("answer skip: %d %q %q", code, out, errOut)
	}
	out, errOut, code = inboxRun(t, "", "answer", v2, "--confirm")
	if code != 0 || !strings.Contains(out, "queued again") {
		t.Fatalf("answer --confirm: %d %q %q", code, out, errOut)
	}
	want := [][]string{{"app", "flow-20261201-090000", "v1", "skip", core.AnswerVerdict, core.AnsweredByCLI},
		{"app", "flow-20261201-090000", "v2", "retry", core.ConfirmVerdict, core.AnsweredByCLI}}
	if !slices.EqualFunc(f.answers, want, slices.Equal) || len(w.execs) != 0 {
		t.Fatalf("answers %v execs %v", f.answers, w.execs)
	}
	out, _, _ = inboxRun(t, "", "questions")
	if strings.Contains(out, v1) || strings.Contains(out, v2) || strings.Contains(out, "skips the plan") {
		t.Fatalf("answered flow questions still listed: %q", out)
	}
	if _, errOut, code := inboxRun(t, "", "answer", v1, "retry"); code == 0 || !strings.Contains(errOut, "no open question") {
		t.Fatalf("answer a closed flow question: %d %q", code, errOut)
	}
}
