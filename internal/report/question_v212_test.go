package report_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// The v2.12 questions in status and reports (SPEC Q11, Q6): a package in question, "waiting on you", the
// forecast of a run waiting only on questions, and the owner's answers.

// qStart is when the question fixture's run started.
var qStart = time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

const qRun = "q1-20261205-090000"

// questionRun is an active run of two batches whose package 1.2 asked twice: answered once, and asking again
// now, while 1.1 is done. With answers on disk: answers.jsonl and a resume note.
func questionRun(t *testing.T, more ...core.Event) *report.View {
	t.Helper()
	dir := t.TempDir()
	at := qStart
	var evs []core.Event
	add := func(typ string, batch int, pkg core.PackageID, step time.Duration, data any) {
		e := ev(typ, batch, pkg, data)
		e.Time = at
		evs = append(evs, e)
		at = at.Add(step)
	}
	m := time.Minute
	add(core.EvRunStarted, 0, "", 0, core.RunStartedData{ID: qRun, Project: "gamma", Repo: "/repos/gamma", Plan: "docs/q1",
		Prefix: "q1", Feature: "feat/q1", Max: 2, Batches: [][]core.PackageID{{"1.1", "1.2"}, {"2.1"}}})
	add(core.EvBatchStarted, 1, "", 0, core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}, BaseHead: "0000"})
	add(core.EvPkgQueued, 1, "1.1", 0, core.PkgQueuedData{Lease: "l1"})
	add(core.EvPkgQueued, 1, "1.2", 0, core.PkgQueuedData{Lease: "l2"})
	add(core.EvPkgAdmitted, 1, "1.1", 0, core.PkgAdmittedData{})
	add(core.EvSessionStarted, 1, "1.1", 0, core.SessionStartedData{Kind: "package", Model: "claude-opus-5-5", Effort: "high", SessionID: "s11", Capped: true})
	add(core.EvPkgAdmitted, 1, "1.2", 0, core.PkgAdmittedData{})
	add(core.EvSessionStarted, 1, "1.2", 10*m, core.SessionStartedData{Kind: "package", Model: "claude-opus-5-5", Effort: "high", SessionID: "s12", Capped: true})
	add(core.EvSessionExited, 1, "1.2", 0, core.SessionExitedData{DurationMS: 600000, Usage: core.Usage{Input: 1000, Output: 100, CostUSD: 0.5}})
	add(core.EvPkgQuestion, 1, "1.2", 5*m, core.PkgQuestionData{Questions: []string{"1. Which table holds the answers?"},
		Default: "a new table", Session: "s12"})
	add(core.EvPkgAnswered, 1, "1.2", 0, core.PkgAnsweredData{Text: "the runs table", By: "chat"})
	add(core.EvPkgAdmitted, 1, "1.2", 0, core.PkgAdmittedData{})
	add(core.EvSessionStarted, 1, "1.2", 0, core.SessionStartedData{Kind: "package", Model: "claude-opus-5-5", Effort: "high",
		SessionID: "s12", Resumed: true, Capped: true})
	add(core.EvSessionExited, 1, "1.1", 0, core.SessionExitedData{DurationMS: 900000, Usage: core.Usage{Input: 2000, Output: 300, CostUSD: 1}})
	add(core.EvPkgFinalized, 1, "1.1", 10*m, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111111111aa"})
	add(core.EvSessionExited, 1, "1.2", 0, core.SessionExitedData{DurationMS: 600000, Usage: core.Usage{Input: 1000, Output: 100, CostUSD: 0.5}})
	add(core.EvPkgQuestion, 1, "1.2", 20*m, core.PkgQuestionData{Questions: []string{"1. Keep the old flag?", "2. Rename it to --after?"},
		Default: "keep the old flag beside the new one", Session: "s12"})
	for _, e := range more {
		e.Time = at
		evs = append(evs, e)
	}
	writeFile(t, filepath.Join(dir, "packages", "1.1", "report.md"), "PACKAGE: 1.1 First\nSTATUS: done\nQUESTIONS FOR A PERSON: none\n")
	writeFile(t, filepath.Join(dir, "packages", "1.2", "report.md"), "PACKAGE: 1.2 Second\nSTATUS: question\n"+
		"QUESTION:\n1. Keep the old flag?\n2. Rename it to --after?\nDEFAULT: keep the old flag beside the new one\n")
	var lines []string
	for _, a := range []map[string]any{
		{"time": qStart.Add(12 * m), "id": "p:" + qRun + ":1.2", "by": "chat", "verdict": "answer", "text": "the runs table"},
		{"time": qStart.Add(13 * m), "id": "d:older-20261201-090000:1.1:1", "by": "page", "verdict": "confirm"},
		{"time": qStart.Add(14 * m), "id": "d:" + qRun + ":1.1:2", "by": "cli", "verdict": "overrule",
			"text": "name it\nquestions, not inbox", "question": "named the view inbox"},
	} {
		b, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	writeFile(t, filepath.Join(dir, "answers.jsonl"), strings.Join(lines, "\n")+"\nnot json\n")
	writeFile(t, filepath.Join(dir, "notes", "resume-2.md"), "second note\n")
	writeFile(t, filepath.Join(dir, "notes", "resume-1.md"), "go on with the runs table\n")
	writeFile(t, filepath.Join(dir, "notes", "resume-x.md"), "not a note\n")
	return report.FromEvents(qRun, dir, evs)
}

// qNow is the "now" of the question fixture: after 1.2 asked again.
var qNow = qStart.Add(time.Hour)

// TestQuestionGolden: a package in question shows as question with its id and first question; the run says
// "waiting on you" and that it has no forecast in status, summary and run report; the summary and the run
// report list the open question with its id, and the owner's answers.
func TestQuestionGolden(t *testing.T) {
	v := questionRun(t)
	if v.State.Questions != 1 || !report.WaitingOnQuestions(v.State) {
		t.Fatalf("questions %d, waiting only on them %v", v.State.Questions, report.WaitingOnQuestions(v.State))
	}
	var b bytes.Buffer
	if err := v.WriteStatus(&b, qNow); err != nil {
		t.Fatal(err)
	}
	st := b.String()
	golden(t, "status-question", st)
	for _, want := range []string{"waiting on you: 1 question;", "forecast: none; the run waits only on your answer to 1 question",
		"1.2      question", "p:" + qRun + ":1.2: 1. Keep the old flag?"} {
		if !strings.Contains(st, want) {
			t.Errorf("status lacks %q:\n%s", want, st)
		}
	}

	sum := report.Summary(v, qNow)
	golden(t, "summary-question", sum)
	for _, want := range []string{"## Waiting on you", "- Waiting on you: 1 question\n",
		"- Forecast: none; the run waits only on your answer to 1 question",
		"- p:" + qRun + ":1.2 (1.2 asks): 1. Keep the old flag? 2. Rename it to --after?; default: keep the old flag beside the new one",
		"## Owner's answers", "| 1 | 1.2 | question |"} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary lacks %q:\n%s", want, sum)
		}
	}

	md := v.Markdown(qNow)
	golden(t, "report-question", md)
	want := "\n## Owner's answers\n\n" +
		"- p:" + qRun + ":1.2 (1. Which table holds the answers?), answered by chat at 2026-12-05 09:12:00Z: the runs table\n" +
		"- d:" + qRun + ":1.1:2 (named the view inbox), overruled by cli at 2026-12-05 09:14:00Z: name it questions, not inbox\n" +
		"- note to resume 1: go on with the runs table\n" +
		"- note to resume 2: second note\n\n## Warnings"
	if !strings.Contains(md, want) {
		t.Errorf("run report lacks\n%s\n---\n%s", want, md)
	}
	if !strings.Contains(md, "1.2 asks you: answer it with `wavego answer p:"+qRun+":1.2 <text>`") ||
		!strings.Contains(md, "the run waits only on your answer to 1 question; it goes on once you answer") {
		t.Errorf("left to do:\n%s", md)
	}
}

// TestQuestionsInJSON: the --json status carries the count and the package's open question with its id.
func TestQuestionsInJSON(t *testing.T) {
	d := questionRun(t).Doc(qNow)
	if d.Questions != 1 {
		t.Fatalf("questions %d", d.Questions)
	}
	q := d.Batches[0].Packages[1].Question
	if q == nil || q.ID != "p:"+qRun+":1.2" || len(q.Questions) != 2 || q.Default != "keep the old flag beside the new one" {
		t.Fatalf("question %+v", q)
	}
	if d.Batches[0].Packages[0].Question != nil {
		t.Fatalf("a done package has a question")
	}
}

// TestWaitingOnQuestions: a run with a package running, queued or an integration running besides its question
// is not waiting only on questions, nor is one that ended or has none.
func TestWaitingOnQuestions(t *testing.T) {
	running := questionRun(t, ev(core.EvPkgQueued, 2, "2.1", core.PkgQueuedData{Lease: "l3"}))
	if running.State.Questions != 1 || report.WaitingOnQuestions(running.State) {
		t.Fatalf("with 2.1 queued: %v", report.WaitingOnQuestions(running.State))
	}
	if _, ok := report.QuestionsForecast(running.State); ok {
		t.Fatal("a forecast reason with a package queued")
	}
	var b bytes.Buffer
	running.WriteStatus(&b, qNow)
	if !strings.Contains(b.String(), "waiting on you: 1 question") || strings.Contains(b.String(), "forecast:") {
		t.Fatalf("status:\n%s", b.String())
	}
	answered := questionRun(t, ev(core.EvPkgAnswered, 1, "1.2", core.PkgAnsweredData{Text: "keep it", By: "page"}))
	if answered.State.Questions != 0 || report.WaitingOnQuestions(answered.State) || len(answered.OpenQuestions()) != 0 {
		t.Fatalf("answered: %d", answered.State.Questions)
	}
	stopped := questionRun(t, ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "drained"}))
	if report.WaitingOnQuestions(stopped.State) {
		t.Fatal("a stopped run waits only on questions")
	}
	if len(stopped.OpenQuestions()) != 1 {
		t.Fatalf("a stopped run keeps its question: %q", stopped.OpenQuestions())
	}
}

// TestActiveTotalsLineQuestions: the totals line adds "questions <n>" when any, and reads as before without.
func TestActiveTotalsLineQuestions(t *testing.T) {
	tot := core.Totals{Rows: 2, Done: 3, NotDone: 2}
	base := report.ActiveTotalsLine(tot, 1)
	if got := report.ActiveTotalsLine(tot, 1, 0, 0); got != base {
		t.Fatalf("no questions: %q", got)
	}
	if got := report.ActiveTotalsLine(tot, 1, 2, 1); got != base+", questions 3" {
		t.Fatalf("questions: %q", got)
	}
}

// TestDefaultQuestionsIDs: the summary's questions for a person carry their ids when the report's items can be
// told apart, and a closed one (in answers.jsonl) is left out; else the field is said whole, as before.
func TestDefaultQuestionsIDs(t *testing.T) {
	v := questionRun(t)
	text := "PACKAGE: 1.1\nSTATUS: done\nQUESTIONS FOR A PERSON:\n- named the flag x\n- named the view inbox\nDEFERRED: none\n"
	writeFile(t, filepath.Join(v.Dir, "packages", "1.1", "report.md"), text)
	got := v.DefaultQuestions()
	if items := report.Defaults(text); len(items) == 0 {
		// Before the report parser gives items one by one.
		if len(got) != 1 || !strings.HasPrefix(got[0], "1.1: ") {
			t.Fatalf("whole field: %q", got)
		}
		return
	}
	// The second item is overruled in answers.jsonl, so it is closed.
	if len(got) != 1 || !strings.HasPrefix(got[0], "d:"+qRun+":1.1:1 (1.1): ") {
		t.Fatalf("defaults %q", got)
	}
}
