package cli

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

// SPEC N2: the flow's status shows the note next to the land it went to; an answer in words says it is a note.
func TestFlowStatusShowsTheNote(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.seed()
	st := f.states[flowID]
	st.Plans[1] = flow.PlanState{Name: "b", State: flow.PlanLanding, Land: "land-20261220-140000", PR: 22,
		Note: "ignore the comment on naming"}
	f.states[flowID] = st
	out, err := flowCmd(t, "flow", "status", flowID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "land land-20261220-140000 #22\n      note for the land: ignore the comment on naming\n") {
		t.Errorf("status shows no note under its land:\n%s", out)
	}
	if strings.Count(out, "note for the land") != 1 {
		t.Errorf("a plan without a note shows one:\n%s", out)
	}
}

func TestFlowAnswerWithANote(t *testing.T) {
	f := newFakeFlowCLI(t)
	f.seed()
	out, err := flowCmd(t, "flow", "answer", flowID, "b", "keep", "the", "old", "name")
	if err != nil || !strings.Contains(out, "queued again with the note: keep the old name") {
		t.Fatalf("answer with words: %v %s", err, out)
	}
	out, err = flowCmd(t, "flow", "answer", flowID, "b", "retry")
	if err != nil || !strings.Contains(out, "queued again") || strings.Contains(out, "note") {
		t.Fatalf("answer retry: %v %s", err, out)
	}
	want := [][]string{
		{"beta", flowID, "b", "keep the old name", core.AnswerVerdict, core.AnsweredByCLI},
		{"beta", flowID, "b", "retry", core.AnswerVerdict, core.AnsweredByCLI},
	}
	if !reflect.DeepEqual(f.answers, want) {
		t.Fatalf("answers %v, want %v", f.answers, want)
	}
}
