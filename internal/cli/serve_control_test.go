package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/web"
)

// fakeCmd records the wavego commands the control runs.
type fakeCmd struct {
	calls []string
	exit  int
}

func (f *fakeCmd) Run(_ context.Context, dir, name string, args ...string) (string, string, int, error) {
	f.calls = append(f.calls, dir+": "+name+" "+strings.Join(args, " "))
	if f.exit != 0 {
		return "", "run is gone", f.exit, nil
	}
	return "", "", 0, nil
}

// TestRunControl: the page's control runs the commands wave_stop and wave_resume run, in the run's repository.
func TestRunControl(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	st, err := store.OpenWith(t.TempDir(), store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	mk := func(events ...core.Event) string {
		r, err := st.CreateRun(core.RunMeta{Project: "example-app", Repo: "/home/user/example-app", PlanDir: "docs/v2", Prefix: "ex"})
		if err != nil {
			t.Fatal(err)
		}
		all := append([]core.Event{core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Project: "example-app",
			Repo: "/home/user/example-app", Prefix: "ex"})}, events...)
		for _, e := range all {
			if err := r.Emit(e); err != nil {
				t.Fatal(err)
			}
		}
		return r.ID()
	}
	running := mk()
	ended := mk(core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunStopped, Reason: "batch 1 not integrated"}))
	waiting := mk(core.NewEvent(core.EvRunWaiting, core.RunWaitingData{After: "ex-1", Branch: "feat/demo"}))

	cmd := &fakeCmd{}
	c := runControl{store: st, runner: cmd, self: "/bin/wavego"}
	if msg, err := c.Stop(running, false); err != nil || !strings.Contains(msg, "draining") {
		t.Fatalf("%q %v", msg, err)
	}
	if msg, err := c.Stop(running, true); err != nil || !strings.Contains(msg, "stopping now") {
		t.Fatalf("%q %v", msg, err)
	}
	if msg, err := c.Stop(ended, false); err != nil || !strings.Contains(msg, "nothing to stop") {
		t.Fatalf("%q %v", msg, err)
	}
	if _, err := c.Resume(running); err == nil {
		t.Fatal("resumed a running run")
	}
	if _, err := c.Resume(ended); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Cancel(running); err == nil {
		t.Fatal("cancelled a running run")
	}
	if msg, err := c.Cancel(waiting); err != nil || !strings.Contains(msg, "cancelled") {
		t.Fatalf("%q %v", msg, err)
	}
	want := []string{
		"/home/user/example-app: /bin/wavego stop " + running,
		"/home/user/example-app: /bin/wavego stop " + running + " --now",
		"/home/user/example-app: /bin/wavego resume " + ended + " --detach",
		"/home/user/example-app: /bin/wavego stop " + waiting,
	}
	if strings.Join(cmd.calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("commands:\n%s", strings.Join(cmd.calls, "\n"))
	}
	cmd.exit = 1
	if _, err := c.Stop(running, false); err == nil || !strings.Contains(err.Error(), "run is gone") {
		t.Fatalf("a failed command: %v", err)
	}
	if _, err := c.Stop("no-such-run", false); err == nil {
		t.Fatal("stopped a run that does not exist")
	}
}

// TestRunControlQuestions: the page's control lists and answers the owner's questions through internal/questions,
// so the served page has its inbox.
func TestRunControlQuestions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Project: "example-app", Repo: "/home/user/example-app", PlanDir: "docs/v2", Prefix: "ex"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Project: "example-app", Repo: "/home/user/example-app", Prefix: "ex"}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunStopped, Reason: "budget"}),
	} {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	cfg.Home = home
	env := questions.NewEnv(cfg, st, "/bin/wavego")
	var execs [][]string
	env.Exec = func(_ context.Context, args ...string) error { execs = append(execs, args); return nil }
	env.Tickets = func(string) ([]core.Ticket, error) { return nil, nil }
	var in web.Questions = runControl{store: st, runner: &fakeCmd{}, self: "/bin/wavego", inbox: env}

	qs, err := in.ListQuestions(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	id := ""
	for _, q := range qs {
		if q.Run == r.ID() {
			id = q.ID
		}
	}
	if id == "" {
		t.Fatalf("the stopped run is not listed: %+v", qs)
	}
	res, err := in.AnswerQuestion(context.Background(), core.AnswerRequest{ID: id, Text: "go on", By: core.AnsweredByPage})
	if err != nil || res.ID != id || res.Did == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if len(execs) != 1 || execs[0][0] != "resume" {
		t.Fatalf("execs %v", execs)
	}
	if _, err := in.AnswerQuestion(context.Background(), core.AnswerRequest{ID: "nonsense", Text: "x"}); err == nil {
		t.Fatal("answered a bad id")
	}
}
