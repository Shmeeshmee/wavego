package web

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestQuestionsFlowNote (v2.16 SPEC N3): the flow question's box has the note field beside Retry and Skip;
// Retry with text sends it as the note, Retry with an empty field lands again with no note, and Skip ignores
// the field.
func TestQuestionsFlowNote(t *testing.T) {
	t.Parallel()
	st := openTestStore(t)
	startedRun(t, st, "x", "")
	f := &webFlows{}
	plans := []string{"v1", "v2", "v3", "v4"}
	for i, plan := range plans {
		f.open = append(f.open, core.Question{ID: questions.FlowID("flow-1", plan), Kind: core.QuestionFlow, Blocking: true,
			Project: "a", Repo: storetest.RepoA, Issue: 40 + i, URL: "https://github.com/o/a/pull/4" + string(rune('0'+i)),
			Text: "Plan " + plan + ": the land waits", Default: "retry", Asked: askedAt.Add(time.Duration(i) * time.Minute)})
	}
	cfg := config.Default()
	cfg.Home = t.TempDir()
	in := &realInbox{e: questions.Env{Store: st, Cfg: cfg, Flows: f, Now: func() time.Time { return askedAt.Add(time.Hour) }}}
	a := newActServer(t, st, in)

	body := a.do("GET", "/questions", "", "").Body.String()
	for _, want := range []string{`aria-label="Note for the fix session (optional)"`, `placeholder="Note for the fix session (optional)`,
		`maxlength="2000"`, `data-verdict="confirm" data-text-verdict="answer"`, `>Retry the land</button>`,
		`data-verdict="overrule" data-no-text="1"`, `>Skip the plan</button>`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	// the field sits in the flow box, before its buttons
	i := strings.Index(body, `data-kind="flow"`)
	box := body[i:]
	box = box[:strings.Index(box, "</li>")]
	if n, r := strings.Index(box, "Note for the fix session"), strings.Index(box, "Retry the land"); n < 0 || r < n {
		t.Errorf("the note field is not in the flow box before Retry:\n%s", box)
	}

	answer := func(plan, body, did string) {
		t.Helper()
		rec := a.do("POST", "/api/questions/"+questions.FlowID("flow-1", plan)+"/answer", testToken, body)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), did) {
			t.Fatalf("%s %s: %d %s", plan, body, rec.Code, rec.Body)
		}
	}
	answer("v1", `{"text":"  keep the old function name ","verdict":"answer"}`, "queued again") // Retry with text
	answer("v2", `{"text":"","verdict":"confirm"}`, "queued again")                             // Retry, empty field
	answer("v3", `{"text":"  ","verdict":"answer"}`, "queued again")                            // blank text is no note
	answer("v4", `{"text":"keep the old function name","verdict":"overrule"}`, "is skipped")    // Skip ignores the field
	want := [][]string{
		{"a", "flow-1", "v1", "keep the old function name", core.AnswerVerdict, core.AnsweredByPage},
		{"a", "flow-1", "v2", questions.FlowRetry, core.ConfirmVerdict, core.AnsweredByPage},
		{"a", "flow-1", "v3", questions.FlowRetry, core.ConfirmVerdict, core.AnsweredByPage},
		{"a", "flow-1", "v4", questions.FlowSkip, core.OverruleVerdict, core.AnsweredByPage},
	}
	if !slices.EqualFunc(f.answers, want, slices.Equal) {
		t.Fatalf("answers\n got %v\nwant %v", f.answers, want)
	}
}

// TestFlowAnswer: the page's mapping of a flow answer alone.
func TestFlowAnswer(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ text, verdict, wantText, wantVerdict string }{
		{" note ", core.AnswerVerdict, "note", core.AnswerVerdict},
		{"", core.AnswerVerdict, "", core.ConfirmVerdict},
		{"", core.ConfirmVerdict, "", core.ConfirmVerdict},
		{"note", core.OverruleVerdict, "", core.OverruleVerdict},
	} {
		if text, verdict := flowAnswer(c.text, c.verdict); text != c.wantText || verdict != c.wantVerdict {
			t.Errorf("flowAnswer(%q, %q) = %q, %q", c.text, c.verdict, text, verdict)
		}
	}
}

// TestFlowsNote (v2.16 SPEC N2): the flows page shows a plan's note next to the land it went to, as text.
func TestFlowsNote(t *testing.T) {
	t.Parallel()
	tm, err := flowsTemplates()
	if err != nil {
		t.Fatal(err)
	}
	p := FlowsPage{Available: true, Flows: []FlowRow{{ID: "flow-1", Name: "f", Plans: []FlowPlanRow{
		{Name: "v1", State: "landing", Run: "r1", RunURL: "/runs/r1", Land: "l1", LandURL: "/runs/l1", Note: "keep <b>the</b> name"},
		{Name: "v2", State: "landing", Land: "l2", LandURL: "/runs/l2"},
	}}}}
	var b strings.Builder
	if err := tm.ExecuteTemplate(&b, "content", p); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	want := `land <a href="/runs/l1">l1</a> <span class="meta flow-note" title="the owner's note for the fix sessions of the land">note: keep &lt;b&gt;the&lt;/b&gt; name</span>`
	if !strings.Contains(out, want) {
		t.Errorf("flows page lacks the note next to the land:\n%s", out)
	}
	if strings.Count(out, "flow-note") != 1 {
		t.Errorf("a plan with no note shows one:\n%s", out)
	}
}
