package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

var tidyNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// setupTidy is a server over beta (runs 2 finished, 3 running) with stored plans of the prefixes b1 (put before
// its run or after it, as put says), b2 and one that never ran, a finished, a stopped and a running flow, two
// tickets and a question of each kind.
func setupTidy(t *testing.T, put time.Time) (*env, hidden.Store) {
	t.Helper()
	hs := hidden.Store{Home: t.TempDir()}
	fp := newFakePlans()
	for name, prefix := range map[string]string{"ran": "b1", "runs": "b2", "new": "n1"} {
		fp.plans["beta/"+name] = memSource{name: name, files: map[string][]byte{
			"RUN.tsv":                []byte(strings.Replace(storedTSV, "prefix: sp", "prefix: "+prefix, 1)),
			"IMPLEMENTATION_PLAN.md": []byte(storedImpl)}}
	}
	ff := newFakeFlows(t)
	for id, status := range map[string]string{"flow-20261220-130000": flow.FlowFinished, "flow-20261220-120000": flow.FlowStopped,
		"flow-20261219-120000": flow.FlowRunning} {
		ff.states[id] = flow.State{Meta: flow.Meta{ID: id, Project: "beta", Repo: storetest.RepoB, Plans: []string{"ran"}}, Status: status}
	}
	ff.states["flow-alpha"] = flow.State{Meta: flow.Meta{ID: "flow-alpha", Project: "alpha", Repo: "/seed/alpha"}, Status: flow.FlowFinished}
	home := t.TempDir()
	for _, tk := range []core.Ticket{{Repo: storetest.RepoB, Number: 19, Title: "Fix the list", State: core.TicketMerged},
		{Repo: storetest.RepoB, Number: 10042, Key: "APP-12", Source: core.TicketSourceJira, Title: "Add a page", State: core.TicketBlocked}} {
		if err := tickets.Save(home, "beta", tk); err != nil {
			t.Fatal(err)
		}
	}
	l, c := listQuestions, loadConfig
	t.Cleanup(func() { listQuestions, loadConfig = l, c })
	loadConfig = func() (config.Config, error) { return config.Config{Home: home}, nil }
	listQuestions = func(context.Context, questions.Env, bool) ([]core.Question, error) {
		var qs []core.Question
		for _, k := range []core.QuestionKind{core.QuestionPackage, core.QuestionTicket, core.QuestionDefault, core.QuestionStopped, core.QuestionFlow} {
			qs = append(qs, core.Question{ID: "q-" + string(k), Kind: k, Repo: storetest.RepoB, Text: "what about " + string(k)})
		}
		return append(qs, core.Question{ID: "q-alpha", Kind: core.QuestionDefault, Repo: "/seed/alpha"}), nil
	}
	e := setupWith(t, 0, func(d *Deps) {
		d.Hidden = hs
		d.Plans = datedPlans{fp, put}
		d.Now = func() time.Time { return tidyNow }
	})
	return e, hs
}

// datedPlans are plans all put at one time.
type datedPlans struct {
	*fakePlans
	put time.Time
}

func (p datedPlans) List(project string) ([]planstore.Info, error) {
	list, err := p.fakePlans.List(project)
	for i := range list {
		list[i].PutAt = p.put
	}
	return list, err
}

func ids(set hidden.Set) []string {
	var out []string
	for _, e := range set.List() {
		out = append(out, string(e.Kind)+" "+e.ID)
	}
	slices.Sort(out)
	return out
}

func load(t *testing.T, hs hidden.Store) hidden.Set {
	t.Helper()
	set, err := hs.Load()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func item(kind, id string) map[string]any { return map[string]any{"kind": kind, "id": id} }

func TestTidyRemoveListRestore(t *testing.T) {
	e, hs := setupTidy(t, storetest.Start)
	do := func(action string, items ...any) tidyOut {
		t.Helper()
		args := map[string]any{"action": action, "repo": storetest.RepoB}
		if len(items) > 0 {
			args["items"] = items
		}
		out, isErr := e.call(ToolTidy, args)
		if isErr {
			t.Fatalf("%s: %s", action, out)
		}
		return decodeFlow[tidyOut](t, out)
	}
	out := do("remove",
		item("run", e.ids[2]), item("run", e.ids[2]), item("run", e.ids[3]), item("run", e.ids[0]),
		item("flow", "flow-20261220-120000"), item("flow", "flow-20261219-120000"), item("flow", "flow-alpha"),
		item("plan", "store:ran"), item("plan", "runs"), item("plan", "gone"),
		item("ticket", "github:19"), item("ticket", "jira:APP-12"), item("ticket", "github:20"),
		item("question", "q-ticket"), item("question", "q-default"), item("question", "q-stopped"),
		item("question", "q-package"), item("question", "q-flow"), item("question", "q-alpha"),
		item("branch", "main"), item("run", ""))
	want := []string{"flow flow-20261220-120000", "plan ran", "question q-default", "question q-stopped", "question q-ticket",
		"run " + e.ids[2], "ticket github:19", "ticket jira:APP-12"}
	if got := ids(load(t, hs)); !slices.Equal(got, want) {
		t.Errorf("removed %q\nwant %q", got, want)
	}
	if out.Count != len(want) || len(out.Removed) != len(want) || !strings.Contains(out.Note, "nothing was deleted") {
		t.Errorf("answer %+v", out)
	}
	refused := map[string]string{}
	for _, r := range out.Refused {
		refused[r.Kind+" "+r.ID] = r.Error
	}
	for what, why := range map[string]string{
		"run " + e.ids[3]: "the run is running", "run " + e.ids[0]: "no such run", "run ": "give its id",
		"flow flow-20261219-120000": "the flow is running", "flow flow-alpha": "no such flow",
		"plan runs": "its run " + e.ids[3] + " has not ended", "plan gone": "no stored plan gone",
		"ticket github:20": "no such ticket", "question q-package": "a package waits", "question q-flow": "a flow waits",
		"question q-alpha": "no such question", "branch main": "kind: give",
	} {
		if !strings.Contains(refused[what], why) {
			t.Errorf("%s: %q, want %q", what, refused[what], why)
		}
	}
	if len(refused) != 12 {
		t.Errorf("refused %v", refused)
	}
	for _, en := range load(t, hs).List() {
		if en.By != "chat" || en.Project != "beta" || en.Title == "" || !en.At.Equal(tidyNow) {
			t.Errorf("entry %+v", en)
		}
	}

	if l := do("list"); l.Count != len(want) || l.Removed[0].By != "chat" || !l.Removed[0].At.Equal(tidyNow) {
		t.Errorf("list %+v", l)
	}
	back := do("restore", item("plan", "ran"), item("run", e.ids[2]), item("run", e.ids[3]))
	if back.Count != 2 || len(back.Refused) != 1 || !strings.Contains(back.Refused[0].Error, "not removed") {
		t.Errorf("restore %+v", back)
	}
	if n := len(load(t, hs).List()); n != len(want)-2 {
		t.Errorf("%d stay removed", n)
	}
}

// TestTidyFinished takes the finished flow, the ended run and the plan that ran, and nothing else; restore with
// finished brings them back and leaves the marks of other repositories and other kinds.
func TestTidyFinished(t *testing.T) {
	e, hs := setupTidy(t, storetest.Start)
	other := []hidden.Entry{{Item: hidden.Item{Kind: hidden.Run, Project: "alpha", ID: e.ids[0]}},
		{Item: hidden.Item{Kind: hidden.Run, ID: e.ids[1]}}, // a mark without its project
		{Item: hidden.Item{Kind: hidden.Ticket, Project: "beta", ID: "github:19"}}}
	if err := hs.Hide(tidyNow, "page", other...); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"action": "remove", "repo": storetest.RepoB, "finished": true}
	out, isErr := e.call(ToolTidy, args)
	if isErr {
		t.Fatal(out)
	}
	var got []string
	for _, l := range decodeFlow[tidyOut](t, out).Removed {
		got = append(got, string(l.Kind)+" "+l.ID)
	}
	if want := []string{"flow flow-20261220-130000", "run " + e.ids[2], "plan ran"}; !slices.Equal(got, want) {
		t.Errorf("removed %q, want %q", got, want)
	}
	if out, _ := e.call(ToolTidy, args); decodeFlow[tidyOut](t, out).Count != 0 {
		t.Errorf("again: %s", out)
	}
	args["action"] = "restore"
	if out, _ := e.call(ToolTidy, args); decodeFlow[tidyOut](t, out).Count != 3 {
		t.Errorf("restore: %s", out)
	}
	if left := ids(load(t, hs)); len(left) != 3 {
		t.Errorf("left %q", left)
	}
}

// TestTidyFinishedLeavesAPlanPutAgain: its last run was of the version before.
func TestTidyFinishedLeavesAPlanPutAgain(t *testing.T) {
	e, hs := setupTidy(t, tidyNow.Add(-time.Hour))
	if out, isErr := e.call(ToolTidy, map[string]any{"action": "remove", "repo": storetest.RepoB, "finished": true}); isErr {
		t.Fatal(out)
	}
	if load(t, hs).Has(hidden.Item{Kind: hidden.Plan, Project: "beta", ID: "ran"}) {
		t.Error("the plan put again was removed")
	}
}

func TestTidyRefusesTheCall(t *testing.T) {
	e, hs := setupTidy(t, storetest.Start)
	many := make([]any, tidyMax+1)
	for i := range many {
		many[i] = item("run", fmt.Sprint(i))
	}
	for want, args := range map[string]map[string]any{
		"refused: /seed/alpha":    {"action": "remove", "repo": "/seed/alpha", "items": []any{item("run", e.ids[0])}},
		"give repo":               {"action": "list"},
		`action "delete"`:         {"action": "delete", "repo": storetest.RepoB},
		"give items, or finished": {"action": "remove", "repo": storetest.RepoB},
		"at most 500":             {"action": "remove", "repo": storetest.RepoB, "items": many},
	} {
		if out, isErr := e.call(ToolTidy, args); !isErr || !strings.Contains(out, want) {
			t.Errorf("%q: %v %q", want, isErr, out)
		}
	}
	if n := len(load(t, hs).List()); n != 0 {
		t.Errorf("%d removed", n)
	}
	e = setup(t, 0)
	if out, isErr := e.call(ToolTidy, map[string]any{"action": "list", "repo": storetest.RepoB}); !isErr || !strings.Contains(out, "not available") {
		t.Errorf("%v %q", isErr, out)
	}
}

// TestAnswersCarryTitles: wave_flow list and status, wave_status and wave_projects; a removed run is still
// in wave_status.
func TestAnswersCarryTitles(t *testing.T) {
	e, hs := setupTidy(t, storetest.Start)
	if err := hs.Hide(tidyNow, "page", hidden.Entry{Item: hidden.Item{Kind: hidden.Run, ID: e.ids[2]}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range e.ids[2:] {
		out, isErr := e.call(ToolStatus, map[string]any{"run": id})
		if isErr || decodeFlow[runOut](t, out).Title == "" {
			t.Errorf("status of %s: %s", id, out)
		}
	}
	out, _ := e.call(ToolFlow, map[string]any{"action": "list", "repo": storetest.RepoB})
	for _, f := range decodeFlow[FlowListOut](t, out).Flows {
		if f.Title != "A stored plan" {
			t.Errorf("list: %q", f.Title)
		}
	}
	out, _ = e.call(ToolFlow, map[string]any{"action": "status", "flow": "flow-20261220-130000"})
	if st := decodeFlow[FlowStatusOut](t, out); st.Title != "A stored plan" {
		t.Errorf("status: %q", st.Title)
	}
	out, _ = e.call(ToolProjects, map[string]any{"repo": storetest.RepoB})
	if !strings.Contains(out, `"title":"a stored plan"`) {
		t.Errorf("projects: %s", out)
	}
}
