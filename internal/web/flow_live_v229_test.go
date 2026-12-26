package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

// fakeFlowsV229 is fakeFlows that also gives each flow's expected finish.
type fakeFlowsV229 struct {
	*fakeFlows
	finish map[string]flow.LiveFinish
	asked  []string
	err    error
}

func (f *fakeFlowsV229) FlowFinish(id string) (flow.LiveFinish, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, id)
	return f.finish[id], f.err
}

var _ FlowLive = (*fakeFlowsV229)(nil)

// flowCard is the card of the flow id in the page body.
func flowCard(t *testing.T, body, id string) string {
	t.Helper()
	_, card, ok := strings.Cut(body, `id="flow-`+id+`"`)
	if !ok {
		t.Fatalf("the page lacks the flow %s", id)
	}
	card, _, _ = strings.Cut(card, `class="flow-card `)
	return card
}

// TestFlowsExpectedFinish: a running flow's card has its finish under the title and the column "Expected", a
// stuck one links "waits for you" to the questions, one without history says why, a finished one has none; the
// data carries the same. Without FlowLive the page has neither.
func TestFlowsExpectedFinish(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("T", 3600)
	now := time.Date(2026, 12, 20, 20, 0, 0, 0, loc)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 20, h, m, 0, 0, loc) }
	span := func(low, mid, high time.Time) flow.Span { return flow.Span{Low: low, Mid: mid, High: high} }
	st := func(id, status string, plans ...flow.PlanState) flow.State {
		return flow.State{Meta: flow.Meta{ID: id, Name: id, Project: "example-app"}, Status: status, Plans: plans}
	}
	const few = "not enough past packages to estimate (2 found)"
	base := newFakeFlows()
	base.list = []flow.State{
		st("f-run", flow.FlowRunning, flow.PlanState{Name: "a", State: flow.PlanMerged}, flow.PlanState{Name: "b", State: flow.PlanRunning},
			flow.PlanState{Name: "c", State: flow.PlanWaiting}),
		st("f-stuck", flow.FlowRunning, flow.PlanState{Name: "a", State: flow.PlanStuck}, flow.PlanState{Name: "b", State: flow.PlanWaiting}),
		st("f-new", flow.FlowRunning, flow.PlanState{Name: "a", State: flow.PlanWaiting}),
		st("f-done", flow.FlowFinished, flow.PlanState{Name: "a", State: flow.PlanMerged}),
		st("f-halt", flow.FlowStopped, flow.PlanState{Name: "a", State: flow.PlanWaiting}),
	}
	bSpan := span(at(21, 0), at(21, 30), at(22, 0))
	cStart, cEnd := span(at(21, 0), at(22, 10), at(23, 0)), span(at(23, 0), at(27, 30), at(29, 10))
	f := &fakeFlowsV229{fakeFlows: base, finish: map[string]flow.LiveFinish{
		"f-run": {Finish: cEnd, Cost: [3]float64{80, 92, 110}, Basis: "from 33 past packages, if nothing else takes the queue",
			Plans: []flow.PlanFinish{
				{Plan: "a", Finish: bSpan}, // merged since the answer was made
				{Plan: "b", Start: span(at(19, 0), at(19, 0), at(19, 0)), Finish: bSpan},
				{Plan: "c", Start: cStart, Finish: cEnd}}},
		"f-stuck": {None: "waits for you", You: true, Plans: []flow.PlanFinish{{Plan: "a", Why: "waits for you"}, {Plan: "b", Why: "waits for a, which waits for you"}}},
		"f-new":   {None: "a: " + few, Plans: []flow.PlanFinish{{Plan: "a", Why: few}}},
	}}
	a := flowsServer(t, base)
	a.s.ctl, a.s.loc, a.s.clk = f, loc, core.NewFakeClock(now)
	body := a.do("GET", "/flows", "", "").Body.String()
	if want := []string{"f-run", "f-stuck", "f-new"}; !reflect.DeepEqual(f.asked, want) {
		t.Errorf("the finish of %q was asked for, want %q", f.asked, want)
	}

	const column = `<th>State</th><th>Expected</th><th>Run</th>`
	for id, wants := range map[string][]string{
		"f-run": {
			"flow-status\">running</span></h2>\n" + `<p class="flow-finish" title="from 33 past packages, if nothing else takes the queue">done about 21 Dec 03:30 (20 Dec 23:00 to 21 Dec 05:10), about $92</p>`,
			column,
			`<td class="flow-expected"></td>`,
			`<td class="flow-expected"><span title="21:00 to 22:00">about 21:30</span></td>`,
			`<td class="flow-expected"><span title="done about 21 Dec 03:30 (23:00 to 21 Dec 05:10)">starts about 22:10</span></td>`,
		},
		"f-stuck": {
			`<p class="flow-finish">no finish yet: <a href="/questions">waits for you</a></p>`, column,
			`<td class="flow-expected"><span class="why">waits for you</span></td>`,
			`<td class="flow-expected"><span class="why">waits for a, which waits for you</span></td>`,
		},
		"f-new": {`<p class="flow-finish">no finish yet: a: ` + few + `</p>`, column, `<td class="flow-expected"><span class="why">` + few + `</span></td>`},
	} {
		card := flowCard(t, body, id)
		for _, want := range wants {
			if !strings.Contains(card, want) {
				t.Errorf("%s lacks %q:\n%s", id, want, card)
			}
		}
	}
	for _, id := range []string{"f-done", "f-halt"} {
		if card := flowCard(t, a.do("GET", "/flows?flow="+id, "", "").Body.String(), id); strings.Contains(card, "flow-finish") || strings.Contains(card, "xpected") {
			t.Errorf("%s has an expected finish:\n%s", id, card)
		}
	}

	var got struct {
		Flows []struct {
			Finish json.RawMessage
			Plans  []struct{ Finish json.RawMessage }
		}
	}
	if err := json.Unmarshal(a.do("GET", "/api/flows", "", "").Body.Bytes(), &got); err != nil || len(got.Flows) != 5 {
		t.Fatalf("GET /api/flows: %v %+v", err, got)
	}
	for i, want := range [][]string{
		{`{"at":"2026-12-21T02:30:00Z","low":"2026-12-20T22:00:00Z","high":"2026-12-21T04:10:00Z","cost":92,"cost_low":80,"cost_high":110,"basis":"from 33 past packages, if nothing else takes the queue"}`,
			``,
			`{"start":"2026-12-20T18:00:00Z","at":"2026-12-20T20:30:00Z","low":"2026-12-20T20:00:00Z","high":"2026-12-20T21:00:00Z"}`,
			`{"start":"2026-12-20T21:10:00Z","at":"2026-12-21T02:30:00Z","low":"2026-12-20T22:00:00Z","high":"2026-12-21T04:10:00Z"}`},
		{`{"none":"waits for you","waits_for_you":true}`, `{"why":"waits for you"}`, `{"why":"waits for a, which waits for you"}`},
		{`{"none":"a: ` + few + `"}`, `{"why":"` + few + `"}`},
		{``, ``},
		{``, ``},
	} {
		all := []string{string(got.Flows[i].Finish)}
		for _, p := range got.Flows[i].Plans {
			all = append(all, string(p.Finish))
		}
		for j := range all { // the answer is indented
			all[j] = compactJSON(t, all[j])
		}
		if !reflect.DeepEqual(all, want) {
			t.Errorf("flow %d: the data has\n%q, want\n%q", i, all, want)
		}
	}

	// the rest of a flow with a stuck plan
	f.finish["f-stuck"] = flow.LiveFinish{Finish: bSpan, You: true}
	if card := flowCard(t, a.do("GET", "/flows", "", "").Body.String(), "f-stuck"); !strings.Contains(card,
		`<p class="flow-finish"><a href="/questions">waits for you</a>; the rest done about 21:30 (21:00 to 22:00)</p>`) {
		t.Errorf("the rest has no finish:\n%s", card)
	}
	// a finish that cannot be read is named, and the flow still shown
	f.err = errors.New("no events")
	if got := a.do("GET", "/flows", "", "").Body.String(); !strings.Contains(got, "the expected finish of f-run cannot be read: no events") ||
		!strings.Contains(got, `id="flow-f-run"`) || strings.Contains(got, `class="flow-finish"`) {
		t.Error("a finish error is not shown, or hides the flow")
	}
	// without FlowLive
	a.s.ctl = base
	if got := a.do("GET", "/flows", "", "").Body.String(); strings.Contains(got, `class="flow-finish"`) || strings.Contains(got, "<th>Expected") ||
		!strings.Contains(got, `<th>State</th><th>Run</th>`) || !strings.Contains(got, `id="flow-f-run"`) {
		t.Error("a page without FlowLive shows an expected finish or lacks the flows")
	}
	if got := a.do("GET", "/api/flows", "", "").Body.String(); strings.Contains(got, `"finish"`) {
		t.Error("the data without FlowLive has a finish")
	}
}

func compactJSON(t *testing.T, s string) string {
	t.Helper()
	if s == "" {
		return ""
	}
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(s)); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
