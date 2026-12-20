package core

import (
	"slices"
	"testing"
)

func init() { v12Events[EvPkgQuestion], v12Events[EvPkgAnswered] = true, true }

// TestV212QuestionEvents: pkg.question and pkg.answered are listed once each and carry their data.
func TestV212QuestionEvents(t *testing.T) {
	for _, typ := range []string{EvPkgQuestion, EvPkgAnswered} {
		n := 0
		for _, e := range EventTypes {
			if e == typ {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s listed %d times", typ, n)
		}
	}
	if EvPkgQuestion != "pkg.question" || EvPkgAnswered != "pkg.answered" || VerdictQuestion != "question" || PkgQuestion != "question" {
		t.Fatal("names")
	}
	e := ev(1, EvPkgQuestion, 1, "1.1", PkgQuestionData{Questions: []string{"1. Which?"}, Default: "the first", Session: "s1"})
	if string(e.Data) != `{"questions":["1. Which?"],"default":"the first","session":"s1"}` {
		t.Fatalf("question data %s", e.Data)
	}
	e = ev(2, EvPkgAnswered, 1, "1.1", PkgAnsweredData{Text: "the second", By: AnsweredByChat})
	if string(e.Data) != `{"text":"the second","by":"chat"}` {
		t.Fatalf("answered data %s", e.Data)
	}
}

// TestFoldPkgQuestion: pkg.question puts the package in question with its data and RunState.Questions counts
// it; pkg.answered clears it and queues the package again; a stop keeps the question.
func TestFoldPkgQuestion(t *testing.T) {
	q := PkgQuestionData{Questions: []string{"1. Keep the old flag?", "2. Which name?"}, Default: "keep it", Session: "sess-1"}
	events := []Event{
		started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1", "1.2", "1.3"}}),
		ev(2, EvPkgQueued, 1, "1.1", nil),
		ev(3, EvPkgAdmitted, 1, "1.1", nil),
		ev(3, EvPkgAdmitted, 1, "1.2", nil),
		ev(4, EvPkgQuestion, 1, "1.1", q),
		ev(5, EvPkgQuestion, 1, "1.2", PkgQuestionData{Questions: []string{"1. Why?"}, Session: "sess-2"}),
	}
	s := Fold(events)
	p := s.Pkg("1.1")
	if p.Status != PkgQuestion || p.Question == nil || !slices.Equal(p.Question.Questions, q.Questions) ||
		p.Question.Default != "keep it" || p.Question.Session != "sess-1" || !p.EndedAt.Equal(t0.Add(4e9)) {
		t.Fatalf("after pkg.question: %+v", p)
	}
	if s.Questions != 2 {
		t.Fatalf("Questions %d, want 2", s.Questions)
	}
	// The drained run ends stopped and keeps its questions.
	stopped := append(slices.Clone(events), ev(6, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped}))
	if s = Fold(stopped); s.Questions != 2 || s.Pkg("1.1").Status != PkgQuestion || s.Pkg("1.1").Question == nil {
		t.Fatalf("after a stop: %d %+v", s.Questions, s.Pkg("1.1"))
	}
	events = append(events, ev(7, EvPkgAnswered, 1, "1.1", PkgAnsweredData{Text: "keep it", By: AnsweredByPage}))
	s = Fold(events)
	if p = s.Pkg("1.1"); p.Status != PkgQueued || p.Question != nil || !p.QueuedAt.Equal(t0.Add(7e9)) || !p.EndedAt.IsZero() {
		t.Fatalf("after pkg.answered: %+v", p)
	}
	if s.Questions != 1 || s.Pkg("1.2").Question == nil {
		t.Fatalf("Questions %d, want 1", s.Questions)
	}
	// The resumed session may ask again.
	events = append(events, ev(8, EvPkgAdmitted, 1, "1.1", nil),
		ev(9, EvPkgQuestion, 1, "1.1", PkgQuestionData{Questions: []string{"1. And now?"}, Session: "sess-1"}))
	if s = Fold(events); s.Questions != 2 || s.Pkg("1.1").Question.Questions[0] != "1. And now?" {
		t.Fatalf("asked again: %d %+v", s.Questions, s.Pkg("1.1"))
	}
}

func init() {
	v12Events[EvLandCopilot], v12Events[EvBillingBlocked], v12Events[EvBillingCleared] = true, true, true
}

// TestV214LandEvents: land.copilot, billing.blocked and billing.cleared are listed once each and carry their
// data; Fold ignores them.
func TestV214LandEvents(t *testing.T) {
	for _, typ := range []string{EvLandCopilot, EvBillingBlocked, EvBillingCleared} {
		if n := len(slices.DeleteFunc(slices.Clone(EventTypes), func(e string) bool { return e != typ })); n != 1 {
			t.Errorf("%s listed %d times", typ, n)
		}
	}
	e := ev(1, EvLandCopilot, 0, "", LandCopilotData{Number: 3, Waited: "1m0s", Outcome: "reviewed"})
	if string(e.Data) != `{"number":3,"waited":"1m0s","outcome":"reviewed"}` {
		t.Fatalf("copilot data %s", e.Data)
	}
	e = ev(2, EvBillingCleared, 0, "", BillingClearedData{PR: 4, MergedLocal: []int{5}})
	if string(e.Data) != `{"pr":4,"merged_local":[5]}` {
		t.Fatalf("cleared data %s", e.Data)
	}
}
