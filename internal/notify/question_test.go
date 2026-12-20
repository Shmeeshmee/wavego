package notify

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

var (
	pkgQuestion = core.Question{ID: "p:demo-20260101-000000:2.1", Kind: core.QuestionPackage, Blocking: true,
		Project: "example-app", Run: "demo-20260101-000000", Pkg: "2.1",
		Text: "\n1. Should the export keep deleted rows?\n2. Which format?", Asked: time.Unix(0, 0)}
	ticketQuestion = core.Question{ID: "t:example-app:12", Kind: core.QuestionTicket, Blocking: true,
		Project: "example-app", Issue: 12, Text: "1. Which page should get the button?", Asked: time.Unix(0, 0)}
)

// questionWorld fakes notify-send and the session bus, and makes Question run through a fake runner.
func questionWorld(t *testing.T) *core.FakeRunner {
	t.Helper()
	fakeWorld(t, true, "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus")
	r := &core.FakeRunner{}
	old := questionRunner
	t.Cleanup(func() { questionRunner = old })
	questionRunner = r
	return r
}

func questionCfg(desktop bool, command string) config.Config {
	return config.Config{Notify: config.Notify{Desktop: desktop, Command: command, Questions: true}}
}

// envOf returns the value of key among the KEY=value arguments before "sh", or "missing".
func envOf(args []string, key string) string {
	for _, a := range args {
		if a == "sh" || a == "notify-send" {
			break
		}
		if k, v, ok := strings.Cut(a, "="); ok && k == key {
			return v
		}
	}
	return "missing"
}

func TestQuestionDesktopText(t *testing.T) {
	for _, c := range []struct {
		q    core.Question
		want string
	}{
		{pkgQuestion, "example-app demo-20260101-000000: 1. Should the export keep deleted rows?"},
		{ticketQuestion, "example-app #12: 1. Which page should get the button?"},
	} {
		r := questionWorld(t)
		if err := Question(questionCfg(true, ""), c.q, "http://127.0.0.1:7878"); err != nil {
			t.Fatal(err)
		}
		calls := r.Calls()
		if len(calls) != 1 {
			t.Fatalf("calls %v", r.Lines())
		}
		a := calls[0].Args
		i := indexOf(a, "notify-send")
		if i < 0 || len(a) != i+4 || a[i+2] != "wavego: a question" || a[i+3] != c.want {
			t.Errorf("%s: args %q, want text %q", c.q.Kind, a, c.want)
		}
	}
}

func TestQuestionCommandEnv(t *testing.T) {
	for _, c := range []struct {
		q    core.Question
		want map[string]string
	}{
		{pkgQuestion, map[string]string{"WAVEGO_STATUS": "question", "WAVEGO_QUESTION_ID": pkgQuestion.ID,
			"WAVEGO_QUESTION": pkgQuestion.Text, "WAVEGO_URL": "http://127.0.0.1:7878/questions#" + pkgQuestion.ID,
			"WAVEGO_RUN_ID": "demo-20260101-000000", "WAVEGO_PROJECT": "example-app"}},
		{ticketQuestion, map[string]string{"WAVEGO_STATUS": "question", "WAVEGO_QUESTION_ID": "t:example-app:12",
			"WAVEGO_QUESTION": ticketQuestion.Text, "WAVEGO_URL": "http://127.0.0.1:7878/questions#t:example-app:12",
			"WAVEGO_RUN_ID": "", "WAVEGO_PROJECT": "example-app"}},
	} {
		r := questionWorld(t)
		if err := Question(questionCfg(false, "notify-me"), c.q, "http://127.0.0.1:7878/"); err != nil {
			t.Fatal(err)
		}
		calls := r.Calls()
		if len(calls) != 1 || calls[0].Name != "env" {
			t.Fatalf("calls %v", r.Lines())
		}
		a := calls[0].Args
		if n := len(a); n < 3 || a[n-3] != "sh" || a[n-2] != "-c" || a[n-1] != "notify-me" {
			t.Errorf("%s: command %q", c.q.Kind, a)
		}
		for k, v := range c.want {
			if got := envOf(a, k); got != v {
				t.Errorf("%s: %s = %q, want %q", c.q.Kind, k, got, v)
			}
		}
	}
}

func TestQuestionTextCut(t *testing.T) {
	r := questionWorld(t)
	q := pkgQuestion
	q.Text = strings.Repeat("é", 1500)
	if err := Question(questionCfg(false, "notify-me"), q, ""); err != nil {
		t.Fatal(err)
	}
	a := r.Calls()[0].Args
	if got := envOf(a, "WAVEGO_QUESTION"); got != strings.Repeat("é", 1000) {
		t.Errorf("WAVEGO_QUESTION has %d characters, want 1000", len([]rune(got)))
	}
	if got := envOf(a, "WAVEGO_URL"); got != "" {
		t.Errorf("WAVEGO_URL without a page = %q", got)
	}
}

func TestQuestionTurnedOff(t *testing.T) {
	r := questionWorld(t)
	cfg := questionCfg(true, "notify-me")
	cfg.Notify.Questions = false
	if err := Question(cfg, pkgQuestion, "http://127.0.0.1:7878"); err != nil {
		t.Fatal(err)
	}
	if calls := r.Calls(); len(calls) != 0 {
		t.Fatalf("notify.questions = false sent %v", r.Lines())
	}
}

// TestQuestionCommandFails: a failing command is an error for the caller to log, and the desktop
// notification is still shown; a skipped desktop notification is no error.
func TestQuestionCommandFails(t *testing.T) {
	r := questionWorld(t)
	r.On("env WAVEGO_STATUS=question", core.Response{Exit: 3, Stderr: "no such host\n"})
	err := Question(questionCfg(true, "notify-me"), ticketQuestion, "http://127.0.0.1:7878")
	if err == nil || !strings.Contains(err.Error(), "command: exit 3: no such host") || !strings.Contains(err.Error(), ticketQuestion.ID) {
		t.Fatalf("error %v", err)
	}
	if calls := r.Calls(); len(calls) != 2 {
		t.Fatalf("calls %v", r.Lines())
	}

	fakeWorld(t, false)
	if err := Question(questionCfg(true, ""), ticketQuestion, ""); err != nil {
		t.Fatalf("skipped desktop: %v", err)
	}
}
