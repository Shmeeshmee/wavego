package web

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// flowsBoard is a page with a running, a stopping, a stopped and two finished flows, and a hidden store.
func flowsBoard(t *testing.T) (actServer, *fakeFlows, hidden.Store) {
	t.Helper()
	f := newFakeFlows()
	ended := time.Date(2026, 12, 19, 9, 30, 0, 0, time.UTC)
	mk := func(id, name, status string, plans ...string) flow.State {
		st := flow.State{Meta: flow.Meta{ID: id, Name: name, Project: storetest.ProjectA, Repo: storetest.RepoA, Target: "main", Plans: plans}, Status: status}
		if status == flow.FlowFinished || status == flow.FlowStopped {
			st.Ended = ended
		}
		for i, p := range plans {
			ps := flow.PlanState{Name: p, State: flow.PlanMerged, PR: 40 + i, PRURL: fmt.Sprintf("https://github.com/acme/app/pull/%d", 40+i)}
			if status != flow.FlowFinished {
				ps = flow.PlanState{Name: p, State: flow.PlanWaiting}
			}
			st.Plans = append(st.Plans, ps)
		}
		return st
	}
	f.list = []flow.State{
		mk("flow-20261220-130000", "20261220-130000", flow.FlowRunning, "gamma", "beta"),
		mk("flow-20261220-120000", "Night batch", flow.FlowStopping, "gamma"),
		mk("flow-20261220-110000", "Held", flow.FlowStopped, "gamma"),
		mk("flow-20261218-100000", "20261218-100000", flow.FlowFinished, "gamma", "long-gone"),
		mk("flow-20261217-100000", "Old <b>batch</b>", flow.FlowFinished, "beta"),
	}
	a := flowsServer(t, f)
	a.s.plans = fakePlans{storetest.ProjectA: {{Name: "gamma", Title: "Tidy board"}, {Name: "beta", Title: "Faster <i>tests</i>"},
		{Name: "v2.10"}, {Name: "v2.2"}, {Name: "alpha"}}}
	h := hidden.Store{Home: t.TempDir()}
	a.s.hidden = h
	return a, f, h
}

func page(a actServer, path string) string { return a.do("GET", path, "", "").Body.String() }

func hasFlow(body, id string) bool { return strings.Contains(body, `id="flow-`+id+`"`) }

// TestFlowsTabs: a flow that runs, stops or stopped is under Active, a finished one under Finished and never
// under the other; the counts leave removed flows out; a removed flow that runs still shows.
func TestFlowsTabs(t *testing.T) {
	t.Parallel()
	a, f, h := flowsBoard(t)
	check := func(path string, active, finished int, in ...string) string {
		t.Helper()
		body := page(a, path)
		for _, st := range f.list {
			want := false
			for _, id := range in {
				want = want || id == st.ID
			}
			if hasFlow(body, st.ID) != want {
				t.Errorf("%s: flow %s shown: %t, want %t", path, st.ID, !want, want)
			}
		}
		for _, want := range []string{fmt.Sprintf(`Active <span class="tally">%d</span>`, active), fmt.Sprintf(`Finished <span class="tally">%d</span>`, finished)} {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
		return body
	}
	run, stopping, stopped, done, old := f.list[0].ID, f.list[1].ID, f.list[2].ID, f.list[3].ID, f.list[4].ID
	body := check("/flows", 3, 2, run, stopping, stopped)
	if n := strings.Count(body, `data-remove="flow"`); n != 1 || !strings.Contains(flowCard(t, body, stopped), `data-remove="flow"`) {
		t.Errorf("%d Remove buttons under Active, want the stopped flow's alone", n)
	}
	body = check("/flows?tab=finished", 3, 2, done, old)
	for _, want := range []string{`<details class="flow-card flow-line`, "2 plans merged", `<a href="https://github.com/acme/app/pull/41">#41</a>`, `<span>finished <time class="ago" datetime="2026-12-19T`, `data-remove="flow"`} {
		if !strings.Contains(flowsListOf(body), want) {
			t.Errorf("the finished line lacks %q", want)
		}
	}

	at := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	hide(t, h, at, hidden.Item{Kind: hidden.Flow, ID: run}, hidden.Item{Kind: hidden.Flow, ID: stopped}, hidden.Item{Kind: hidden.Flow, ID: old})
	if body = check("/flows", 2, 1, run, stopping); !strings.Contains(body, `<a href="/removed?kind=flow">1 removed</a>`) {
		t.Error("Active does not count its removed flow")
	}
	check("/flows?tab=finished", 2, 1, done)

	// one flow alone, opened, whatever its tab and even when it was removed
	for _, id := range []string{run, done, old} {
		body = check("/flows?flow="+id, 2, 1, id)
		if !strings.Contains(body, `<div class="flow-card card`) || strings.Contains(body, `class="flow-card flow-line`) {
			t.Errorf("flow %s alone is not opened", id)
		}
	}
	if !strings.Contains(body, "removed from the board") || strings.Contains(body, `data-remove="flow"`) {
		t.Error("the removed flow alone does not say so, or offers Remove")
	}
	if body = check("/flows?flow=flow-nope", 2, 1); !strings.Contains(body, "There is no flow flow-nope.") {
		t.Error("an unknown flow is not named")
	}

	// the data keeps the full list
	var p FlowsPage
	if err := json.Unmarshal([]byte(page(a, "/api/flows")), &p); err != nil || len(p.Flows) != 5 {
		t.Fatalf("GET /api/flows: %v %d flows", err, len(p.Flows))
	}
	for i, want := range []struct{ finished, hidden bool }{{}, {}, {false, true}, {true, false}, {true, true}} {
		if r := p.Flows[i]; r.Finished != want.finished || r.Hidden != want.hidden {
			t.Errorf("%s: finished %t, hidden %t; want %+v", r.ID, r.Finished, r.Hidden, want)
		}
	}

	f.list = f.list[3:4]
	if body = check("/flows", 0, 1); !strings.Contains(body, `<a class="link" href="/flows?tab=finished">See the 1 finished flow</a>`) {
		t.Error("an empty Active does not link to Finished")
	}
}

// flowsListOf is the page from the list on.
func flowsListOf(body string) string {
	_, list, _ := strings.Cut(body, `<section id="flows-list">`)
	return list
}

// TestFlowsTitles: an unnamed flow is called by its plans' titles and never by the date, a named one keeps its
// name with the titles under it; a plan no longer stored has its run's title, else its name.
func TestFlowsTitles(t *testing.T) {
	t.Parallel()
	a, f, _ := flowsBoard(t)
	rows := a.s.flowsView(httptest.NewRequest("GET", "/flows", nil)).Flows
	for i, want := range [][2]string{{"Tidy board, Faster <i>tests</i>", ""}, {"Night batch", "Tidy board"}, {"Held", "Tidy board"},
		{"Tidy board, long-gone", ""}, {"Old <b>batch</b>", "Faster <i>tests</i>"}} {
		if r := rows[i]; r.Title != want[0] || r.Sub != want[1] {
			t.Errorf("%s: title %q, sub %q; want %q", r.ID, r.Title, r.Sub, want)
		}
	}
	names := a.s.flowTitles([]core.RunSummary{{ID: "r-1", Project: storetest.ProjectA, Plan: "long-gone", Title: "The gone plan"}})
	if got := names.plan(storetest.ProjectA, "long-gone", "r-1"); got != "The gone plan" {
		t.Errorf("a plan no longer stored is called %q", got)
	}
	names = a.s.flowTitles([]core.RunSummary{{ID: "r-2", Done: 3, Packages: 7}})
	row := FlowRow{ID: "f", Project: storetest.ProjectA, Plans: []FlowPlanRow{{Name: "gamma", State: flow.PlanRunning, Run: "r-2"}, {Name: "beta", State: flow.PlanMerged, Run: "r-2"}}}
	if in := names.entitle(&row); in["gamma"] != (PlanInfo{Title: "Tidy board", Done: 3, Total: 7}) || in["beta"].Total != 0 {
		t.Errorf("the plans' titles and progress: %+v", in)
	}
	body := page(a, "/flows?tab=finished")
	if strings.Contains(body, "<b>batch") || strings.Contains(body, "<i>tests") || !strings.Contains(body, `<span class="heading-title">Tidy board, long-gone</span>`) {
		t.Error("the titles are not shown as text")
	}
	if len(f.list) != 5 {
		t.Error("the page changed the list")
	}
}

// TestFlowsPages: 25 finished flows a page.
func TestFlowsPages(t *testing.T) {
	t.Parallel()
	a, f, _ := flowsBoard(t)
	done := f.list[3]
	f.list = nil
	for i := range 31 {
		st := done
		st.ID = fmt.Sprintf("flow-20261101-1000%02d", i)
		f.list = append(f.list, st)
	}
	p := a.s.flowsView(httptest.NewRequest("GET", "/flows?tab=finished", nil))
	if len(p.Shown()) != 25 || p.Pager.Next == "" || p.Tabs[1].Count != 31 {
		t.Fatalf("page 1 has %d flows, next %q", len(p.Shown()), p.Pager.Next)
	}
	if !strings.Contains(p.Pager.Next, "tab=finished") {
		t.Errorf("the next page %q leaves the tab", p.Pager.Next)
	}
	if n := len(a.s.flowsView(httptest.NewRequest("GET", "/flows"+p.Pager.Next, nil)).Shown()); n != 6 {
		t.Errorf("page 2 has %d flows, want 6", n)
	}
}

// TestFlowsFormPlans: the plans are in natural order with their titles, removed ones left out and counted.
func TestFlowsFormPlans(t *testing.T) {
	t.Parallel()
	a, _, h := flowsBoard(t)
	hide(t, h, time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC), hidden.Item{Kind: hidden.Plan, Project: storetest.ProjectA, ID: "gamma"})
	c := a.s.flowsView(httptest.NewRequest("GET", "/flows", nil)).Repos[0]
	if got := strings.Join(c.Plans, " "); got != "beta v2.2 v2.10" {
		t.Errorf("the form offers %q", got)
	}
	if len(c.Fresh()) != 2 || len(c.Ran()) != 1 || c.Ran()[0].Title != "Faster <i>tests</i>" || c.Removed.Count != 1 {
		t.Errorf("the choices: %+v, %d removed", c.Choices, c.Removed.Count)
	}
}

// TestFlowGraphTitles: a box has its plan's title, cut, with the whole of it in the tooltip, and a running plan
// its progress; both are escaped.
func TestFlowGraphTitles(t *testing.T) {
	t.Parallel()
	long := "The <b>board</b> that stays tidy whatever is put on it"
	svg := string(FlowGraph([]string{"a", "b"}, nil, nil, map[string]flow.PlanState{"a": {Name: "a", State: flow.PlanRunning, Run: "r1"}},
		map[string]PlanInfo{"a": {Title: long, Done: 3, Total: 7}, "b": {Title: "b"}}))
	for _, want := range []string{"<title>a: The &lt;b&gt;board&lt;/b&gt; that stays tidy whatever is put on it</title>", `class="fg-title"`, "…</text>",
		">running, 3 of 7</text>", `class="fg-fill"`, `<title>b</title>`} {
		if !strings.Contains(svg, want) {
			t.Errorf("the graph lacks %q: %s", want, svg)
		}
	}
	if strings.Contains(svg, "<b>") || strings.Count(svg, `class="fg-title"`) != 1 {
		t.Errorf("a title is not escaped, or shown twice: %s", svg)
	}
	if err := wellFormed(svg); err != nil {
		t.Error(err)
	}
}
