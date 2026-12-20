package flow

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// SPEC N2: an answer to a flow question lands again with the owner's words as the note, unless it skips, is
// retry, is empty or is the verdict confirm.

func TestNoteOf(t *testing.T) {
	for _, c := range []struct{ text, verdict, want string }{
		{"skip", core.AnswerVerdict, ""},
		{" Skip ", "", ""},
		{"keep the old name", core.OverruleVerdict, ""},
		{"retry", core.AnswerVerdict, ""},
		{" RETRY ", "", ""},
		{"", core.AnswerVerdict, ""},
		{"   ", "", ""},
		{"I removed the hold", core.ConfirmVerdict, ""},
		{"  ignore the comment on naming ", core.AnswerVerdict, "ignore the comment on naming"},
		{"keep the old function name", "", "keep the old function name"},
	} {
		if got := NoteOf(c.text, c.verdict); got != c.want {
			t.Errorf("NoteOf(%q, %q) = %q, want %q", c.text, c.verdict, got, c.want)
		}
	}
}

// stuckLandOf drives a one-plan flow until its land is stuck and returns the harness, the flow and its supervisor.
func stuckLandOf(t *testing.T) (*harness, string, *supervisor) {
	t.Helper()
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"a"}})
	s := h.sup(id)
	h.tick(s)
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "https://github.com/o/r/pull/7")
	h.tick(s)
	h.runs.landEnd(h.runOf(core.LandPrefix), 7, core.PkgWaiting, core.StageReview, "a change was requested")
	h.tick(s)
	if p := h.planState(id, "a"); p.state != PlanStuck || p.question == "" {
		t.Fatalf("a is not stuck after its land: %+v", p)
	}
	if n := len(h.execsOf("land")); n != 1 {
		t.Fatalf("%d lands before the answer, want 1", n)
	}
	return h, id, s
}

func TestFlowAnswerNote(t *testing.T) {
	base := "land --pr 7 --reviewed --detach"
	for _, c := range []struct {
		name, text, verdict string
		skipped             bool
		wantLand, wantNote  string
	}{
		{"skip", "skip", core.AnswerVerdict, true, "", ""},
		{"overrule", "land it anyway", core.OverruleVerdict, true, "", ""},
		{"retry", "retry", core.AnswerVerdict, false, base, ""},
		{"empty", "", core.AnswerVerdict, false, base, ""},
		{"confirm", "", core.ConfirmVerdict, false, base, ""},
		{"confirm with words", "looks fine", core.ConfirmVerdict, false, base, ""},
		{"free text", " keep the old function name ", core.AnswerVerdict, false,
			base + " --note keep the old function name", "keep the old function name"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, id, s := stuckLandOf(t)
			h.answer(id, "a", c.text, c.verdict)
			h.tick(s)
			lands := h.execsOf("land")
			if c.skipped {
				if len(lands) != 1 {
					t.Fatalf("a skip landed again: %v", lands)
				}
				h.wantStates(id, map[string]string{"a": PlanSkipped})
				return
			}
			if len(lands) != 2 {
				t.Fatalf("the land was not started again: %v", lands)
			}
			got := strings.Join(lands[1][1:], " ") // without the folder
			if got != c.wantLand {
				t.Errorf("land argv %q, want %q", got, c.wantLand)
			}
			if c.wantNote != "" {
				// The note is one argument, as the owner wrote it (trimmed).
				if a := lands[1]; a[len(a)-2] != "--note" || a[len(a)-1] != c.wantNote {
					t.Errorf("land argv %q: the note is not one argument", a)
				}
			}
			p := h.planState(id, "a")
			if p.state != PlanLanding || !p.landStarted || p.note != c.wantNote {
				t.Errorf("plan after the land started again: %+v", p)
			}
			// The flow's status shows the note next to the land it went to.
			st, err := Store{Home: h.fs.home}.Open(h.project(), id)
			if err != nil {
				t.Fatal(err)
			}
			if ps := st.Plans[0]; ps.Note != c.wantNote || ps.Land == "" {
				t.Errorf("status of a: %+v, want note %q", ps, c.wantNote)
			}
		})
	}
}

// A noted land that gets stuck again and is retried lands with no note; the next free text gives its own.
func TestFlowNoteIsTheLastLands(t *testing.T) {
	h, id, s := stuckLandOf(t)
	h.answer(id, "a", "keep the old name", core.AnswerVerdict)
	h.tick(s)
	h.runs.landEnd(h.runOf(core.LandPrefix), 7, core.PkgWaiting, core.StageReview, "still held")
	h.tick(s)
	st, _ := Store{Home: h.fs.home}.Open(h.project(), id)
	if p := st.Plans[0]; p.State != PlanStuck || p.Note != "keep the old name" {
		t.Fatalf("stuck again: %+v (the note of the land it went to should stay)", p)
	}
	h.answer(id, "a", "retry", core.AnswerVerdict)
	h.tick(s)
	lands := h.execsOf("land")
	if len(lands) != 3 || strings.Contains(strings.Join(lands[2], " "), "--note") {
		t.Fatalf("retry after a note: %v", lands)
	}
	st, _ = Store{Home: h.fs.home}.Open(h.project(), id)
	if p := st.Plans[0]; p.Note != "" || h.planState(id, "a").note != "" {
		t.Fatalf("the old note stayed after retry: %+v", p)
	}
}

func TestFoldNote(t *testing.T) {
	started := ev(EventStarted, "a", eventData{Run: "wgo-1"})
	stuck := []Event{started,
		ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
		ev(EventStuck, "a", eventData{Cause: StuckLand, Reason: "held"})}
	evs := append(append([]Event{}, stuck...),
		ev(EventAnswered, "a", eventData{Text: "ignore the naming comment", Verdict: core.AnswerVerdict}))
	st := Fold(testMeta(), evs)
	if p := planOf(t, st, "a"); p.State != PlanLanding || p.Note != "ignore the naming comment" {
		t.Fatalf("answered with a note: %+v", p)
	}
	evs = append(evs, ev(EventLanding, "a", eventData{Land: "land-2", Note: "ignore the naming comment"}),
		ev(EventMerged, "a", eventData{}))
	if p := planOf(t, Fold(testMeta(), evs), "a"); p.State != PlanMerged || p.Land != "land-2" || p.Note != "ignore the naming comment" {
		t.Fatalf("merged with the note: %+v", p)
	}
	evs = append(evs, ev(EventStarted, "a", eventData{Run: "wgo-2"}))
	if p := planOf(t, Fold(testMeta(), evs), "a"); p.Note != "" {
		t.Fatalf("a new run kept the note: %+v", p)
	}
}

func TestAnswerNoteTooLong(t *testing.T) {
	s := testStore(t)
	m := stuckFlow(t, s)
	long := strings.Repeat("é", NoteLimit+1)
	err := s.Answer("proj", m.ID, "a", long, core.AnswerVerdict, core.AnsweredByCLI)
	if err == nil || !strings.Contains(err.Error(), "2001 characters") {
		t.Fatalf("a note over the limit: %v", err)
	}
	if st, _ := s.Open("proj", m.ID); planOf(t, st, "a").State != PlanStuck {
		t.Fatal("a refused answer changed the plan")
	}
	if err := s.Answer("proj", m.ID, "a", strings.Repeat("é", NoteLimit), core.AnswerVerdict, core.AnsweredByCLI); err != nil {
		t.Fatalf("a note at the limit: %v", err)
	}
	if st, _ := s.Open("proj", m.ID); planOf(t, st, "a").Note == "" {
		t.Fatal("the note at the limit was not kept")
	}
}

func TestQuestionTextNamesTheNote(t *testing.T) {
	s := testStore(t)
	stuckFlow(t, s)
	qs, err := s.Questions("")
	if err != nil || len(qs) != 1 {
		t.Fatalf("questions %v %v", qs, err)
	}
	if !strings.Contains(qs[0].Text, "retry") || !strings.Contains(qs[0].Text, "note for the fix session") {
		t.Errorf("question text: %s", qs[0].Text)
	}
}
