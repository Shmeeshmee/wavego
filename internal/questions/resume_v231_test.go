package questions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/detach"
)

// script writes an executable shell script that stands for the wavego binary. It is put in place by a rename,
// so that it is never run while still open for writing.
func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "wavego")
	if err := os.WriteFile(p+".tmp", []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// open reports whether the question is in the list of open ones.
func open(t *testing.T, e Env, id string) bool {
	t.Helper()
	return slices.Contains(ids(list(t, e, false)), id)
}

// stopped makes a stopped run and a run whose supervisor died while 1.1 asks, both in repo.
func stopped(w *world, repo string) (stop, ask core.Run) {
	stop = w.newRun(repo, "st", "1.1")
	w.finish(stop, core.RunStopped, "package 1.1 failed")
	ask = w.newRun(repo, "as", "1.1")
	w.ask(ask, "1.1", "1. Which name?")
	return stop, ask
}

// TestAnswerResumesInTheRunsRepository (v2.31 SPEC S1): with the working folder outside any repository, the
// Env every caller shares runs the resume of an answer in the run's repository; a ticket's poll is started
// detached as before.
func TestAnswerResumesInTheRunsRepository(t *testing.T) {
	w := newWorld(t)
	repo, outside := t.TempDir(), t.TempDir()
	stop, ask := stopped(w, repo)
	t.Chdir(outside)
	ran := filepath.Join(w.home, "ran")
	var detached [][]string
	old := startDetached
	startDetached = func(o detach.Options) (string, string, error) {
		detached = append(detached, o.Argv[1:])
		return detach.HowUnit, "", nil
	}
	t.Cleanup(func() { startDetached = old })
	bin := script(t, `echo "$PWD: $*" >> `+ran)
	e := NewEnv(w.env().Cfg, w.st, bin)
	e.Now, e.Tickets, e.Forge = w.clk.Now, w.env().Tickets, w.env().Forge

	if res, err := answer(e, StoppedID(stop.ID()), "", "go on"); err != nil || res.Did != "recorded; the run resumes with this note" {
		t.Fatalf("stopped: %+v %v", res, err)
	}
	if res, err := answer(e, PackageID(ask.ID(), "1.1"), "", "call it x"); err != nil || res.Did != "recorded; the run resumes with it" {
		t.Fatalf("package: %+v %v", res, err)
	}
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	want := real + ": resume " + stop.ID() + " --detach --note go on\n" + real + ": resume " + ask.ID() + " --detach\n"
	if b, _ := os.ReadFile(ran); strings.ReplaceAll(string(b), repo+":", real+":") != want {
		t.Fatalf("ran:\n%s\nwant:\n%s", b, want)
	}
	if open(t, e, StoppedID(stop.ID())) || open(t, e, PackageID(ask.ID(), "1.1")) {
		t.Error("an accepted resume left its question open")
	}
	if len(detached) != 0 {
		t.Errorf("a resume was only started: %v", detached)
	}

	w.tix["/r/tix"] = []core.Ticket{{Repo: "/r/tix", Number: 7, State: core.TicketQuestion, Questions: []string{"1. Which?"}, AskedAt: w.clk.Now()}}
	if _, err := answer(e, "t:tix:7", "", "this one"); err != nil {
		t.Fatal(err)
	}
	if len(detached) != 1 || !slices.Equal(detached[0], []string{"tickets", "poll", "--repo", "/r/tix"}) {
		t.Errorf("the ticket poll: %v", detached)
	}
}

// TestRefusedResumeKeepsTheQuestion (v2.31 SPEC S2): the refusal is given word for word, the text is kept as a
// refused try and the question stays open; the second try works, even at the same clock time.
func TestRefusedResumeKeepsTheQuestion(t *testing.T) {
	w := newWorld(t)
	stop, ask := stopped(w, t.TempDir())
	const why = "wavego: the feature branch feat/st no longer exists"
	sid, pid := StoppedID(stop.ID()), PackageID(ask.ID(), "1.1")
	no := NewEnv(w.env().Cfg, w.st, script(t, "echo '"+why+"' >&2; exit 2"))
	no.Now = w.clk.Now
	yes := w.env()
	for _, c := range []struct {
		id  string
		run core.Run
	}{{sid, stop}, {pid, ask}} {
		_, err := answer(no, c.id, "", "my long text")
		if err == nil || !strings.Contains(err.Error(), why) || !strings.Contains(err.Error(), "stays open") {
			t.Fatalf("%s: refusal %v", c.id, err)
		}
		if !open(t, no, c.id) {
			t.Fatalf("%s: a refused resume closed the question", c.id)
		}
		recs, _ := ReadAnswers(c.run.Dir())
		last := recs[len(recs)-1]
		if last.Text != "my long text" || !strings.Contains(last.Refused, why) {
			t.Fatalf("%s: records %+v", c.id, recs)
		}
		if _, err := answer(yes, c.id, "", "my long text"); err != nil {
			t.Fatalf("%s: second try: %v", c.id, err)
		}
		if open(t, yes, c.id) {
			t.Fatalf("%s: open after the second try", c.id)
		}
	}
	if b, err := os.ReadFile(AnswerPath(ask.Dir(), "1.1")); err != nil || string(b) != "my long text\n" {
		t.Errorf("the package's answer file: %q %v", b, err)
	}
	if b, _ := os.ReadFile(filepath.Join(w.home, LogFile)); strings.Count(string(b), why) != 2 {
		t.Errorf("questions.log:\n%s", b)
	}
	if left, _ := filepath.Glob(filepath.Join(w.home, "questions-*.err")); len(left) != 0 {
		t.Errorf("left files %v", left)
	}
}

// TestResumeWithoutAnswerInTime: a command that hangs is not killed; the answer says so and the question closes.
func TestResumeWithoutAnswerInTime(t *testing.T) {
	if ResumeWait != 30*time.Second {
		t.Fatalf("ResumeWait = %s, want 30s", ResumeWait)
	}
	w := newWorld(t)
	stop, ask := stopped(w, t.TempDir())
	let, done := filepath.Join(w.home, "let"), filepath.Join(w.home, "done")
	bin := script(t, "while [ ! -e "+let+" ]; do sleep 0.05; done; echo late >&2; echo x >> "+done)
	exec := ResumeExec(bin, filepath.Join(w.home, LogFile), 100*time.Millisecond)
	e := w.env()
	e.Exec = func(ctx context.Context, args ...string) error { return exec(ctx, RunRepo(ctx), args...) }
	for _, id := range []string{StoppedID(stop.ID()), PackageID(ask.ID(), "1.1")} {
		res, err := answer(e, id, "", "go on")
		if err != nil || !strings.Contains(res.Did, "the resume was started and has not answered yet; look at the run in a minute") {
			t.Fatalf("%s: %+v %v", id, res, err)
		}
		if open(t, e, id) {
			t.Errorf("%s is still open", id)
		}
	}
	if err := os.WriteFile(let, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Both commands go on to their end, and what they say late is in the log.
	waitUntil(t, "the commands to end", func() bool {
		b, _ := os.ReadFile(done)
		l, _ := os.ReadFile(filepath.Join(w.home, LogFile))
		left, _ := filepath.Glob(filepath.Join(w.home, "questions-*.err"))
		return strings.Count(string(b), "x") == 2 && strings.Count(string(l), "late") == 2 && len(left) == 0
	})
}

// TestSecondAnswerWaitsForTheFirst: two notes for one stopped run at once start one resume; the second is told
// the question was answered.
func TestSecondAnswerWaitsForTheFirst(t *testing.T) {
	w := newWorld(t)
	stop, _ := stopped(w, t.TempDir())
	e := w.env()
	started, release := make(chan struct{}, 2), make(chan struct{})
	e.Exec = func(context.Context, ...string) error { started <- struct{}{}; <-release; return nil }
	errs := make(chan error, 2)
	send := func() { _, err := answer(e, StoppedID(stop.ID()), "", "go on"); errs <- err }
	go send()
	<-started
	go send()
	time.Sleep(50 * time.Millisecond)
	close(release)
	a, b := <-errs, <-errs
	if err := errors.Join(a, b); err == nil || (a != nil && b != nil) || !strings.Contains(err.Error(), "it was answered") {
		t.Fatalf("%v, %v: want one accepted and one closed", a, b)
	}
	if len(started) != 0 {
		t.Error("a second resume was started")
	}
}
