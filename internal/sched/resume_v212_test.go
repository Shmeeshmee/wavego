package sched

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// askedRun is a run stopped in batch 1: 1.1 asked and its answer file waits in answers/, 1.2 asked and has no
// answer, 1.3 had its answer picked up (pkg.answered) but no session continued it, 1.4 is done.
func askedRun(t *testing.T, w *world) *fakeRun {
	t.Helper()
	b1 := []core.PackageID{"1.1", "1.2", "1.3", "1.4"}
	asked := func(id core.PackageID, sid string) []core.Event {
		w.repo.worktrees[w.repo.WorktreePath(prefix, id)] = true
		return []core.Event{
			ev(core.EvPkgQueued, 1, id, core.PkgQueuedData{Lease: "l"}),
			ev(core.EvPkgAdmitted, 1, id, core.PkgAdmittedData{}),
			ev(core.EvPkgWorktree, 1, id, core.PkgWorktreeData{Path: w.repo.WorktreePath(prefix, id)}),
			ev(core.EvSessionStarted, 1, id, core.SessionStartedData{SessionID: sid}),
			ev(core.EvPkgQuestion, 1, id, core.PkgQuestionData{Questions: []string{"1. Which option?"}, Default: "the first", Session: sid}),
		}
	}
	events := []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Prefix: prefix, Plan: planDir, Feature: feature, PID: 99,
			Batches: [][]core.PackageID{b1, {"2.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: b1, BaseHead: "base000"}),
	}
	events = append(events, asked("1.1", "s1")...)
	events = append(events, asked("1.2", "s2")...)
	events = append(events, asked("1.3", "s3")...)
	events = append(events, ev(core.EvPkgAnswered, 1, "1.3", core.PkgAnsweredData{Text: "answer three", By: core.AnsweredByChat}))
	events = append(events, ev(core.EvPkgFinalized, 1, "1.4", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "c1.4"}))
	events = append(events, ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "drained"}))
	r := w.store.add(t, events...)
	writeFile(t, filepath.Join(r.Dir(), "answers", "1.1.md"), "Take the second option.\n")
	writeFile(t, filepath.Join(r.Dir(), "answers.jsonl"),
		`{"id":"p:`+r.ID()+`:1.2","by":"cli","verdict":"answer","text":"x"}`+"\n"+
			`{"id":"p:`+r.ID()+`:1.1","by":"page","verdict":"answer","text":"Take the second option."}`+"\n")
	return r
}

type continued struct {
	n       int
	id      core.PackageID
	message string
}

// hookContinue records what a resume continues with continueAsked.
func hookContinue(t *testing.T) func() []continued {
	t.Helper()
	var mu sync.Mutex
	var got []continued
	old := continueAskedHook
	continueAskedHook = func(r *runner, n int, id core.PackageID, message string) {
		mu.Lock()
		got = append(got, continued{n, id, message})
		mu.Unlock()
		// The session ended as the real continueAsked would leave it: no longer continuing.
		r.askMu.Lock()
		delete(r.askState().pkgs, id)
		r.askState().changed()
		r.askMu.Unlock()
	}
	t.Cleanup(func() { continueAskedHook = old })
	return func() []continued {
		mu.Lock()
		defer mu.Unlock()
		return append([]continued(nil), got...)
	}
}

// TestResumeAnsweredAndUnanswered (v2.12 SPEC Q5): an answered question resumes the package's own session with
// the answer and the resume's note; an unanswered one starts no session, stays in question and the batch
// waits for it (Q2), so a drain ends the resumed run stopped; no package that asked gets a fresh session.
func TestResumeAnsweredAndUnanswered(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3 1.4", "2.1")
	r := askedRun(t, w)
	calls := hookContinue(t)
	if _, err := WriteResumeNote(r.Dir(), "Prefer the smaller change."); err != nil {
		t.Fatal(err)
	}
	ch := make(chan error, 1)
	go func() { ch <- Resume(context.Background(), w.deps(), r.ID(), Options{}) }()
	until(t, "the continuations", func() bool { return len(calls()) == 2 })
	until(t, "the waiting line", func() bool { return strings.Contains(w.out.String(), "waiting on you: 1 question(s)") })
	if w.has(core.EvIntegrationStarted) {
		t.Fatalf("the integration did not wait for 1.2: %v", w.types())
	}
	w.ints <- Interrupt{By: "stop"}
	err := w.wait(ch)
	t.Logf("resume: %v", err)
	if w.has(core.EvIntegrationStarted) {
		t.Errorf("a drained run integrated with a question open: %v", w.types())
	}

	for _, s := range w.launc.specs {
		if id := pkgOf(s); id == "1.1" || id == "1.2" || id == "1.3" {
			t.Errorf("%s got a session from the batch: %+v", id, s)
		}
	}
	got := calls()
	sort.Slice(got, func(i, j int) bool { return got[i].id < got[j].id })
	if len(got) != 2 || got[0].id != "1.1" || got[1].id != "1.3" || got[0].n != 1 || got[1].n != 1 {
		t.Fatalf("continued %+v", got)
	}
	for i, answer := range []string{"Take the second option.", "answer three"} {
		m := got[i].message
		for _, want := range []string{"The owner answered your question:\n\n" + answer + "\n\nContinue the package from where you stopped.",
			"## A note from the owner", "Prefer the smaller change."} {
			if !strings.Contains(m, want) {
				t.Errorf("%s message lacks %q:\n%s", got[i].id, want, m)
			}
		}
		if strings.Index(m, "A note from the owner") < strings.Index(m, answer) {
			t.Errorf("the note comes before the answer:\n%s", m)
		}
	}

	// 1.1's answer file was picked up: pkg.answered with who answered, the file in answers/done.
	if _, err := os.Stat(filepath.Join(r.Dir(), "answers", "1.1.md")); !os.IsNotExist(err) {
		t.Error("the answer file of 1.1 is still there")
	}
	if b, err := os.ReadFile(filepath.Join(r.Dir(), "answers", "done", "1.1-1.md")); err != nil || string(b) != "Take the second option.\n" {
		t.Errorf("answers/done/1.1-1.md %q %v", b, err)
	}
	evs, _ := r.Events()
	var answered []core.PkgAnsweredData
	for _, e := range evs {
		if e.Type == core.EvPkgAnswered && e.Pkg == "1.1" {
			var d core.PkgAnsweredData
			_ = e.Decode(&d)
			answered = append(answered, d)
		}
	}
	if len(answered) != 1 || answered[0].Text != "Take the second option." || answered[0].By != core.AnsweredByPage {
		t.Errorf("pkg.answered of 1.1: %+v", answered)
	}
	st := core.Fold(evs)
	if p := pkgIn(&st, 1, "1.2"); p == nil || p.Status != core.PkgQuestion || p.Question == nil {
		t.Errorf("1.2 is not waiting in question: %+v", p)
	}
	if st.Questions != 1 {
		t.Errorf("questions %d", st.Questions)
	}
	// The note was taken by this resume: a later resume gives it no more.
	if _, err := os.Stat(filepath.Join(r.Dir(), "notes", "pending")); !os.IsNotExist(err) {
		t.Error("the note is still marked after the resume")
	}
}

// TestResumeAskedDryRun: the dry run says which asked packages are continued and which wait, and takes neither
// the answer file nor the note.
func TestResumeAskedDryRun(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3 1.4", "2.1")
	r := askedRun(t, w)
	calls := hookContinue(t)
	if _, err := WriteResumeNote(r.Dir(), "a note"); err != nil {
		t.Fatal(err)
	}
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	out := w.out.String()
	for _, want := range []string{"1.1      asked the owner and was answered", "1.2      asked the owner, no answer yet",
		"1.3      asked the owner and was answered", "1.4      done"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if len(calls()) != 0 || len(w.launc.specs) != 0 {
		t.Error("a dry run continued or started a session")
	}
	for _, f := range []string{"answers/1.1.md", "notes/pending"} {
		if _, err := os.Stat(filepath.Join(r.Dir(), f)); err != nil {
			t.Errorf("a dry run took %s: %v", f, err)
		}
	}
}

// TestResumeNoteFiles: notes are numbered, the last one written is the one the resume takes, once; clearing
// unmarks it and keeps the file.
func TestResumeNoteFiles(t *testing.T) {
	dir := t.TempDir()
	if _, err := WriteResumeNote(dir, " \n"); err == nil {
		t.Error("an empty note was accepted")
	}
	p1, err := WriteResumeNote(dir, "first")
	if err != nil || filepath.Base(p1) != "resume-1.md" {
		t.Fatalf("%s %v", p1, err)
	}
	p2, err := WriteResumeNote(dir, "second\n")
	if err != nil || filepath.Base(p2) != "resume-2.md" {
		t.Fatalf("%s %v", p2, err)
	}
	if got := takeResumeNote(dir); got != "second" {
		t.Errorf("took %q", got)
	}
	if got := takeResumeNote(dir); got != "" {
		t.Errorf("took %q twice", got)
	}
	if _, err := WriteResumeNote(dir, "third"); err != nil {
		t.Fatal(err)
	}
	if err := ClearResumeNote(dir); err != nil {
		t.Fatal(err)
	}
	if got := takeResumeNote(dir); got != "" {
		t.Errorf("a cleared note was taken: %q", got)
	}
	if err := ClearResumeNote(dir); err != nil {
		t.Errorf("clear with nothing marked: %v", err)
	}
	for _, f := range []string{"resume-1.md", "resume-2.md", "resume-3.md"} {
		if _, err := os.Stat(filepath.Join(dir, "notes", f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// TestWithResumeNote: a runner without a note continues with the message as it is.
func TestWithResumeNote(t *testing.T) {
	r := &runner{}
	if got := r.withResumeNote("go on"); got != "go on" {
		t.Errorf("%q", got)
	}
	r.setResumeNote("  mind the tests ")
	if got := r.withResumeNote("go on"); got != "go on\n\n## A note from the owner\n\nThe owner resumed the run with this note; take it into account in this session.\n\nmind the tests" {
		t.Errorf("%q", got)
	}
	if r.resumeNote() != "mind the tests" {
		t.Errorf("%q", r.resumeNote())
	}
}

// TestAskStoppedAnsweredResumed: a package asks, the run is drained and ends stopped, the answer and a note are
// written while it is stopped, and the resume continues the same session in the same worktree through
// continueAsked, with Q3's message (the one a live answer gets) followed by the note; the run then finishes.
func TestAskStoppedAnsweredResumed(t *testing.T) {
	captureQuestions(t)
	w := newWorld(t, "1.1 1.2")
	a := &asker{reports: []string{askReport, "STATUS: done\n"}}
	w.launc.scripts["1.1"] = a.script
	ch := w.start(w.opts())
	w.created()
	until(t, "the waiting line", func() bool { return strings.Contains(w.out.String(), "waiting on you: 1 question(s)") })
	w.ints <- Interrupt{By: "stop"}
	if err := w.wait(ch); err == nil {
		t.Fatal("the run finished with a question open")
	}
	if f := w.finished(t); f.Status != core.RunStopped {
		t.Fatalf("finished %+v", f)
	}
	r := w.store.only(t)
	writeFile(t, filepath.Join(r.Dir(), "answers", "1.1.md"), "Keep it.\n")
	if _, err := WriteResumeNote(r.Dir(), "Prefer the smaller change."); err != nil {
		t.Fatal(err)
	}
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	specs := a.got()
	if len(specs) != 2 {
		t.Fatalf("%d sessions of 1.1", len(specs))
	}
	want := resumeAnswerMessage("Keep it.") + "\n\n"
	if specs[1].ResumeID != specs[0].SessionID || specs[1].Dir != specs[0].Dir ||
		!strings.HasPrefix(specs[1].Prompt, want) || !strings.Contains(specs[1].Prompt, "Prefer the smaller change.") {
		t.Fatalf("resumed spec %q in %s:\n%s", specs[1].ResumeID, specs[1].Dir, specs[1].Prompt)
	}
	if st := w.runState(); st.Pkg("1.1").Status != core.PkgDone || st.Questions != 0 || st.Status != core.RunFinished {
		t.Fatalf("end state %s %d %+v", st.Status, st.Questions, st.Pkg("1.1"))
	}
	if _, err := os.Stat(filepath.Join(r.Dir(), "answers", "done", "1.1-1.md")); err != nil {
		t.Fatalf("the answer was not moved: %v", err)
	}
}
