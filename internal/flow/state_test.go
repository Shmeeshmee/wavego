package flow

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

var t0 = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

func testMeta() Meta {
	return Meta{
		ID: "flow-20261220-100000", Name: "20261220-100000", Project: "proj", Repo: "/src/proj",
		Plans: []string{"a", "b"}, Target: "main", Default: "main", Created: t0,
	}
}

func ev(typ, plan string, d eventData) Event {
	e := Event{Type: typ, Time: t0, Plan: plan}
	if !reflect.DeepEqual(d, eventData{}) {
		e.Data, _ = json.Marshal(d)
	}
	return e
}

func planOf(t *testing.T, st State, name string) PlanState {
	t.Helper()
	for _, p := range st.Plans {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no plan %s in %+v", name, st.Plans)
	return PlanState{}
}

func TestFoldEmpty(t *testing.T) {
	st := Fold(testMeta(), nil)
	if st.Status != FlowRunning || st.ID != "flow-20261220-100000" || len(st.Plans) != 2 {
		t.Fatalf("state %+v", st)
	}
	for _, p := range st.Plans {
		if p.State != PlanWaiting {
			t.Fatalf("plan %+v not waiting", p)
		}
	}
	if st.Plans[0].Name != "a" || st.Plans[1].Name != "b" {
		t.Fatalf("order %+v", st.Plans)
	}
}

// TestFoldTransitions walks every plan transition of F3 and F4, one case per path.
func TestFoldTransitions(t *testing.T) {
	started := ev(EventStarted, "a", eventData{Run: "wgo-1"})
	cases := []struct {
		name   string
		events []Event
		want   PlanState
	}{
		{"waiting to running", []Event{started},
			PlanState{Name: "a", State: PlanRunning, Run: "wgo-1"}},
		{"run finished with a pull request: landing", []Event{started,
			ev(EventRunEnded, "a", eventData{Status: core.RunFinished, PR: 7, PRURL: "u7"})},
			PlanState{Name: "a", State: PlanLanding, Run: "wgo-1", PR: 7, PRURL: "u7"}},
		{"run finished with nothing to merge: merged", []Event{started,
			ev(EventRunEnded, "a", eventData{Status: core.RunFinished})},
			PlanState{Name: "a", State: PlanMerged, Run: "wgo-1"}},
		{"run stopped: stuck, no flow question", []Event{started,
			ev(EventRunEnded, "a", eventData{Status: core.RunStopped, Reason: "out of budget"})},
			PlanState{Name: "a", State: PlanStuck, Run: "wgo-1", Reason: "the run stopped: out of budget"}},
		{"run interrupted: stuck", []Event{started,
			ev(EventRunEnded, "a", eventData{Status: core.RunInterrupted})},
			PlanState{Name: "a", State: PlanStuck, Run: "wgo-1", Reason: "the run stopped"}},
		{"run failed: stuck", []Event{started,
			ev(EventRunEnded, "a", eventData{Status: "failed", Reason: "boom"})},
			PlanState{Name: "a", State: PlanStuck, Run: "wgo-1", Reason: "the run stopped: boom"}},
		{"run resumed after stuck and finished", []Event{started,
			ev(EventRunEnded, "a", eventData{Status: core.RunStopped}),
			ev(EventRunEnded, "a", eventData{Status: core.RunFinished, PR: 3})},
			PlanState{Name: "a", State: PlanLanding, Run: "wgo-1", PR: 3}},
		{"land started", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7, PRURL: "u7"})},
			PlanState{Name: "a", State: PlanLanding, Run: "wgo-1", Land: "land-1", PR: 7, PRURL: "u7"}},
		{"land merged", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
			ev(EventMerged, "a", eventData{})},
			PlanState{Name: "a", State: PlanMerged, Run: "wgo-1", Land: "land-1", PR: 7}},
		{"land did not merge: stuck with a flow question", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
			ev(EventStuck, "a", eventData{Cause: StuckLand, Reason: "held", Todo: "remove /hold"})},
			PlanState{Name: "a", State: PlanStuck, Run: "wgo-1", Land: "land-1", PR: 7, Reason: "held",
				Todo: "remove /hold", Question: "f:flow-20261220-100000:a"}},
		{"stuck while landing, cause left out: a land's", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
			ev(EventStuck, "a", eventData{Reason: "CI failed"})},
			PlanState{Name: "a", State: PlanStuck, Run: "wgo-1", Land: "land-1", PR: 7, Reason: "CI failed",
				Question: "f:flow-20261220-100000:a"}},
		{"stuck by the run, as an event", []Event{started,
			ev(EventStuck, "a", eventData{Cause: StuckRun, Reason: "the run stopped: x"})},
			PlanState{Name: "a", State: PlanStuck, Run: "wgo-1", Reason: "the run stopped: x"}},
		{"skipped", []Event{started, ev(EventSkipped, "a", eventData{})},
			PlanState{Name: "a", State: PlanSkipped, Run: "wgo-1"}},
		{"answered skip: skipped", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
			ev(EventStuck, "a", eventData{Cause: StuckLand, Reason: "held"}),
			ev(EventAnswered, "a", eventData{Text: " Skip ", Verdict: core.AnswerVerdict})},
			PlanState{Name: "a", State: PlanSkipped, Run: "wgo-1", Land: "land-1", PR: 7}},
		{"answered overrule: skipped", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
			ev(EventStuck, "a", eventData{Cause: StuckLand, Reason: "held"}),
			ev(EventAnswered, "a", eventData{Verdict: core.OverruleVerdict})},
			PlanState{Name: "a", State: PlanSkipped, Run: "wgo-1", Land: "land-1", PR: 7}},
		{"answered anything else: the land queued again", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
			ev(EventStuck, "a", eventData{Cause: StuckLand, Reason: "held"}),
			ev(EventAnswered, "a", eventData{Text: "I removed the hold", Verdict: core.ConfirmVerdict})},
			PlanState{Name: "a", State: PlanLanding, Run: "wgo-1", PR: 7}},
		{"queued again, then landed again", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
			ev(EventStuck, "a", eventData{Cause: StuckLand}),
			ev(EventAnswered, "a", eventData{Text: "retry"}),
			ev(EventLanding, "a", eventData{Land: "land-2"})},
			PlanState{Name: "a", State: PlanLanding, Run: "wgo-1", Land: "land-2", PR: 7}},
		{"an answer to no question changes nothing", []Event{started,
			ev(EventAnswered, "a", eventData{Text: "skip"})},
			PlanState{Name: "a", State: PlanRunning, Run: "wgo-1"}},
		{"an answer to a run's stuck changes nothing", []Event{started,
			ev(EventRunEnded, "a", eventData{Status: core.RunStopped}),
			ev(EventAnswered, "a", eventData{Text: "skip"})},
			PlanState{Name: "a", State: PlanStuck, Run: "wgo-1", Reason: "the run stopped"}},
		{"started again clears the earlier run's land", []Event{started,
			ev(EventLanding, "a", eventData{Land: "land-1", PR: 7}),
			ev(EventStarted, "a", eventData{Run: "wgo-2"})},
			PlanState{Name: "a", State: PlanRunning, Run: "wgo-2"}},
		{"an unknown plan and type are passed over", []Event{started,
			ev(EventMerged, "zzz", eventData{}), ev("plan.weird", "a", eventData{})},
			PlanState{Name: "a", State: PlanRunning, Run: "wgo-1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := planOf(t, Fold(testMeta(), c.events), "a")
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got  %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestFoldFlowEvents(t *testing.T) {
	m := testMeta()
	t1 := t0.Add(time.Minute)
	sup := Event{Type: EventSupervisor, Time: t1, Data: json.RawMessage(`{"pid":42}`)}
	cases := []struct {
		name   string
		events []Event
		status string
	}{
		{"created", []Event{ev(EventCreated, "", eventData{})}, FlowRunning},
		{"stopping", []Event{ev(EventStopping, "", eventData{})}, FlowStopping},
		{"stopped", []Event{ev(EventStopping, "", eventData{}), ev(EventStopped, "", eventData{})}, FlowStopped},
		{"resumed by a new supervisor", []Event{ev(EventStopped, "", eventData{}), sup}, FlowRunning},
		{"finished", []Event{ev(EventFinished, "", eventData{})}, FlowFinished},
		{"stop after finished keeps finished", []Event{ev(EventFinished, "", eventData{}),
			ev(EventStopping, "", eventData{}), ev(EventStopped, "", eventData{})}, FlowFinished},
	}
	for _, c := range cases {
		if st := Fold(m, c.events); st.Status != c.status {
			t.Errorf("%s: status %s, want %s", c.name, st.Status, c.status)
		}
	}
	st := Fold(m, []Event{sup, ev(EventPR, "", eventData{PRURL: "https://x/pull/9"})})
	if st.PID != 42 || !st.Started.Equal(t1) || st.PRURL != "https://x/pull/9" {
		t.Fatalf("supervisor and pr: %+v", st)
	}
}

func TestIsSkip(t *testing.T) {
	for _, c := range []struct {
		text, verdict string
		want          bool
	}{
		{"skip", "", true}, {" SKIP\n", core.AnswerVerdict, true}, {"", core.OverruleVerdict, true},
		{"retry", core.ConfirmVerdict, false}, {"skip it later", core.AnswerVerdict, false}, {"", "", false},
	} {
		if got := IsSkip(c.text, c.verdict); got != c.want {
			t.Errorf("IsSkip(%q, %q) = %v", c.text, c.verdict, got)
		}
	}
}

// TestFoldSupervisorKeys folds events with the data the supervisor writes (supervise.go's planData, prData,
// answerData).
func TestFoldSupervisorKeys(t *testing.T) {
	m := testMeta()
	raw := func(typ, plan string, v any) Event {
		e := Event{Type: typ, Time: t0, Plan: plan}
		e.Data, _ = json.Marshal(v)
		return e
	}
	events := []Event{
		raw(EventStuck, "a", planData{Kind: stuckStart, Reason: "wavego run failed", Question: QuestionID(m.ID, "a")}),
		raw(EventRunEnded, "b", planData{Run: "r-b", Status: string(core.RunFinished), PRURL: "https://example.com/pr/7"}),
	}
	st := Fold(m, events)
	if p := planOf(t, st, "a"); p.State != PlanStuck || p.Question != QuestionID(m.ID, "a") {
		t.Errorf("stuck at start: %+v", p)
	}
	if p := planOf(t, st, "b"); p.State != PlanLanding {
		t.Errorf("finished with a PR address: %+v", p)
	}
	events = append(events, raw(EventAnswered, "a", answerData{Answer: "skip"}), raw(EventPR, "", prData{URL: "https://example.com/pr/9"}))
	st = Fold(m, events)
	if p := planOf(t, st, "a"); p.State != PlanSkipped {
		t.Errorf("answered skip: %+v", p)
	}
	if st.PRURL != "https://example.com/pr/9" {
		t.Errorf("flow.pr url: %q", st.PRURL)
	}
}

// TestFoldEnded: a flow that finished or stopped has the time of that event; one that goes on, or was resumed,
// has none.
func TestFoldEnded(t *testing.T) {
	at := func(typ string, min int) Event {
		e := ev(typ, "", eventData{})
		e.Time = t0.Add(time.Duration(min) * time.Minute)
		return e
	}
	start, stop := at(EventSupervisor, 1), at(EventStopped, 5)
	for name, c := range map[string]struct {
		evs  []Event
		want time.Time
	}{
		"running":  {[]Event{start}, time.Time{}},
		"stopped":  {[]Event{start, stop}, stop.Time},
		"resumed":  {[]Event{start, stop, at(EventSupervisor, 7)}, time.Time{}},
		"finished": {[]Event{start, stop, at(EventSupervisor, 7), at(EventFinished, 9)}, t0.Add(9 * time.Minute)},
	} {
		if got := Fold(testMeta(), c.evs).Ended; !got.Equal(c.want) {
			t.Errorf("%s: ended %v, want %v", name, got, c.want)
		}
	}
}
