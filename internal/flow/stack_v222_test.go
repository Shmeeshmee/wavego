package flow

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// opened appends a pr.opened event to a run for each address, as the run's integration writes them.
func (f *fakeRuns) opened(id string, urls ...string) {
	r := f.get(id)
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range urls {
		data, _ := json.Marshal(core.PROpenedData{Mode: core.PRPlan, URL: u, Base: "main", Head: "pr/x"})
		r.events = append(r.events, core.Event{Seq: int64(len(r.events) + 1), Type: core.EvPROpened, Data: data})
	}
}

// landEnds ends a land run with one package per pull request, each with its status.
func (f *fakeRuns) landEnds(id string, status map[int]string) {
	r := f.get(id)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.st.Status = core.RunFinished
	var pkgs []core.PkgState
	for n, s := range status {
		pkgs = append(pkgs, core.PkgState{ID: core.LandPkg(n), Status: s})
	}
	r.st.Batches = []core.BatchState{{N: 1, Packages: pkgs}}
}

const (
	pr12 = "https://github.com/o/r/pull/12"
	pr13 = "https://github.com/o/r/pull/13"
	pr14 = "https://github.com/o/r/pull/14"
)

// SPEC S2: a run that opened three parts is landed by one land of the three pull requests in stack order, and
// the plan counts as merged only once all three merged.
func TestFlowLandsTheWholeStack(t *testing.T) {
	h := newHarness(t)
	h.plan("alpha", "al1", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"alpha"}})
	s := h.sup(id)
	h.tick(s)
	run := h.runOf("al1")
	// An update of part 1 opens it again: it is still one part, in its first place.
	h.runs.opened(run, pr12, pr13, pr12, pr14)
	h.runs.set(run, core.RunFinished, "", pr14) // the run state keeps the last one opened
	h.tick(s)
	lands := h.execsOf("land")
	if len(lands) != 1 {
		t.Fatalf("lands started: %v", lands)
	}
	want := []string{h.root, "land", "--pr", "12", "--pr", "13", "--pr", "14", "--reviewed", "--detach"}
	if !reflect.DeepEqual(lands[0], want) {
		t.Errorf("land argv %v, want %v", lands[0], want)
	}
	p := h.planState(id, "alpha")
	if p.state != PlanLanding || p.pr != 12 || p.prURL != pr12 || !reflect.DeepEqual(p.prs, []int{12, 13, 14}) ||
		!reflect.DeepEqual(p.prURLs, []string{pr12, pr13, pr14}) {
		t.Fatalf("plan after the land started: %+v", p)
	}
	st, err := Store{Home: h.home}.Open(h.project(), id)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Plans[0]; got.PR != 12 || !reflect.DeepEqual(got.PRs, []int{12, 13, 14}) ||
		!reflect.DeepEqual(got.PRURLs, []string{pr12, pr13, pr14}) {
		t.Errorf("the flow's state: %+v", got)
	}

	// Two parts merged, the third did not: the plan is stuck on part 3, not merged.
	h.runs.landEnds(p.land, map[int]string{12: core.PkgMerged, 13: core.PkgMerged, 14: core.PkgFailed})
	h.tick(s)
	p = h.planState(id, "alpha")
	if p.state != PlanStuck || !strings.Contains(p.reason, "part 3 of 3, pull request #14") ||
		!reflect.DeepEqual(p.prs, []int{12, 13, 14}) {
		t.Fatalf("plan after a land that merged two of three: %+v", p)
	}

	// Retried: the stack is landed again whole, in order, and merges.
	h.answer(id, "alpha", "retry", "")
	h.tick(s)
	h.tick(s)
	lands = h.execsOf("land")
	if len(lands) != 2 || !reflect.DeepEqual(lands[1], want) {
		t.Fatalf("lands after the retry: %v", lands)
	}
	p = h.planState(id, "alpha")
	h.runs.landEnds(p.land, map[int]string{12: core.PkgMerged, 13: core.PkgMerged, 14: core.PkgMerged})
	if !h.tick(s) {
		t.Fatal("the flow did not finish")
	}
	if p := h.planState(id, "alpha"); p.state != PlanMerged || !reflect.DeepEqual(p.prs, []int{12, 13, 14}) {
		t.Errorf("end: %+v", p)
	}
}

// A land that has no package for one part leaves the plan stuck naming that part.
func TestFlowStackPartMissingFromTheLand(t *testing.T) {
	h := newHarness(t)
	h.plan("alpha", "al1", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"alpha"}})
	s := h.sup(id)
	h.tick(s)
	run := h.runOf("al1")
	h.runs.opened(run, pr12, pr13)
	h.runs.set(run, core.RunFinished, "", pr13)
	h.tick(s)
	p := h.planState(id, "alpha")
	h.runs.landEnds(p.land, map[int]string{12: core.PkgMerged})
	h.tick(s)
	if p := h.planState(id, "alpha"); p.state != PlanStuck || !strings.Contains(p.reason, "without pull request #13") {
		t.Fatalf("plan: %+v", p)
	}
}

// A run with one pull request is landed as before, and its events carry no parts.
func TestFlowOnePullRequestUnchanged(t *testing.T) {
	for _, withEvents := range []bool{true, false} {
		h := newHarness(t)
		h.plan("alpha", "al1", "internal/a/")
		id := h.create(CreateIn{Plans: []string{"alpha"}})
		s := h.sup(id)
		h.tick(s)
		run := h.runOf("al1")
		if withEvents {
			h.runs.opened(run, pr12, pr12) // opened, then updated
		}
		h.runs.set(run, core.RunFinished, "", pr12)
		h.tick(s)
		lands := h.execsOf("land")
		want := []string{h.root, "land", "--pr", "12", "--reviewed", "--detach"}
		if len(lands) != 1 || !reflect.DeepEqual(lands[0], want) {
			t.Fatalf("events %v: lands %v", withEvents, lands)
		}
		events, err := readEvents(h.fs.Dir(h.project(), id))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			if strings.Contains(string(e.Data), `"prs"`) || strings.Contains(string(e.Data), `"pr_urls"`) {
				t.Errorf("events %v: a one-part event names parts: %s %s", withEvents, e.Type, e.Data)
			}
		}
		p := h.planState(id, "alpha")
		h.runs.landEnd(p.land, 12, core.PkgMerged, "", "")
		if !h.tick(s) {
			t.Fatal("the flow did not finish")
		}
		st, err := Store{Home: h.home}.Open(h.project(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Plans[0]; got.State != PlanMerged || got.PR != 12 || got.PRs != nil || got.PRURLs != nil {
			t.Errorf("events %v: state %+v", withEvents, got)
		}
	}
}

// An events file written before v2.22 (pr and pr_url only) is still read, by the fold and the supervisor.
func TestFlowOldEventsStillRead(t *testing.T) {
	events := []Event{
		{Type: EventStarted, Time: t0, Plan: "a", Data: json.RawMessage(`{"run":"wgo-1"}`)},
		{Type: EventRunEnded, Time: t0, Plan: "a", Data: json.RawMessage(`{"run":"wgo-1","status":"finished","pr_url":"https://github.com/o/r/pull/7"}`)},
		{Type: EventLanding, Time: t0, Plan: "a", Data: json.RawMessage(`{"pr":7,"pr_url":"https://github.com/o/r/pull/7","land":"land-1","started":true}`)},
	}
	got := planOf(t, Fold(testMeta(), events), "a")
	want := PlanState{Name: "a", State: PlanLanding, Run: "wgo-1", Land: "land-1", PR: 7, PRURL: "https://github.com/o/r/pull/7"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fold:\ngot  %+v\nwant %+v", got, want)
	}
	f := replay(testMeta(), events)
	if p := f.byName["a"]; p.pr != 7 || p.prs != nil || !reflect.DeepEqual(p.parts(), []int{7}) {
		t.Errorf("replay: %+v", p)
	}
}

// The fold of a stack: the parts come from the landing event; a new run of the plan forgets them, and a later
// landing of one pull request replaces them.
func TestFoldStackParts(t *testing.T) {
	stack := eventData{PR: 12, PRURL: pr12, PRs: []int{12, 13}, PRURLs: []string{pr12, pr13}, Land: "land-1"}
	got := planOf(t, Fold(testMeta(), []Event{ev(EventLanding, "a", stack), ev(EventMerged, "a", stack)}), "a")
	if got.State != PlanMerged || !reflect.DeepEqual(got.PRs, []int{12, 13}) || !reflect.DeepEqual(got.PRURLs, []string{pr12, pr13}) {
		t.Errorf("merged stack: %+v", got)
	}
	got = planOf(t, Fold(testMeta(), []Event{ev(EventLanding, "a", stack), ev(EventStarted, "a", eventData{Run: "wgo-2"})}), "a")
	if got.PRs != nil || got.PRURLs != nil || got.PR != 0 {
		t.Errorf("a new run keeps the parts: %+v", got)
	}
	got = planOf(t, Fold(testMeta(), []Event{ev(EventLanding, "a", stack), ev(EventLanding, "a", eventData{PR: 20, PRURL: "u20"})}), "a")
	if got.PRs != nil || got.PR != 20 {
		t.Errorf("a one-part landing keeps the old parts: %+v", got)
	}
}
