package web

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// addTestRun writes a test run of areas; end is its last status, "" for one that goes on.
func addTestRun(t *testing.T, st *store.Store, areas []string, end string, opts map[string]string) string {
	t.Helper()
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, Prefix: core.TestPrefix, Options: opts})
	if err != nil {
		t.Fatal(err)
	}
	var pkgs []core.PackageID
	for _, a := range areas {
		pkgs = append(pkgs, core.PackageID(a))
	}
	evs := []core.Event{ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Prefix: core.TestPrefix, Batches: [][]core.PackageID{pkgs}})}
	if end != "" {
		evs = append(evs, ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: end}))
	}
	for _, e := range evs {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	return r.ID()
}

func (a actServer) body(t *testing.T, path string) string {
	t.Helper()
	rec := a.do("GET", path, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestTestRunTitles(t *testing.T) {
	t.Parallel()
	a, in, hs, _ := setupBoard(t, boardQuestions)
	st := a.s.st.(*store.Store)
	in.flows = []flow.State{{Meta: flow.Meta{ID: "flow-9", Name: "Tidy board", Project: "alpha"}, Status: flow.FlowFinished}}
	local, staging := map[string]string{TestOptWhere: "local"}, map[string]string{TestOptWhere: "staging", TestOptFlow: "flow-9"}
	gone := addTestRun(t, st, []string{"search"}, core.RunFinished, local)
	runs := addTestRun(t, st, []string{"live"}, "", local)
	for title, id := range map[string]string{
		"Tested auth, local":                       addTestRun(t, st, []string{"auth"}, core.RunFinished, local),
		"Tested auth, billing and search, staging": addTestRun(t, st, []string{"auth", "billing", "search"}, core.RunStopped, staging),
		"Tested 5 areas, staging":                  addTestRun(t, st, []string{"a", "b", "c", "d", "e"}, core.RunFinished, staging),
	} {
		page := a.body(t, "/tests")
		row := rowOf(t, page, `href="/tests/`+id+`"`)
		if !strings.Contains(row, ">"+title+"</a>") || !strings.Contains(row, `data-remove="run"`) || !strings.Contains(row, `data-pick="run"`) {
			t.Errorf("%s: %s", title, row)
		}
		after := strings.Contains(row, `after flow <a class="link" href="/flows?flow=flow-9" title="flow-9">Tidy board</a>`)
		if after != strings.HasSuffix(title, "staging") || strings.Contains(row, "after ") != after && !strings.Contains(row, "stopped after") {
			t.Errorf("%s: what it followed: %s", title, row)
		}
	}
	if err := hs.Hide(time.Now(), "page", hidden.Entry{Item: hidden.Item{Kind: hidden.Run, ID: gone}},
		hidden.Entry{Item: hidden.Item{Kind: hidden.Run, ID: runs}}); err != nil {
		t.Fatal(err)
	}
	page := a.body(t, "/tests")
	if strings.Contains(page, `href="/tests/`+gone+`"`) || !strings.Contains(page, `<a href="/removed?kind=run">1 removed</a>`) {
		t.Error("the removed test run is on the page, or the page does not say so")
	}
	if row := rowOf(t, page, `href="/tests/`+runs+`"`); strings.Contains(row, "data-remove=") || strings.Contains(row, "data-pick=") {
		t.Errorf("a run that goes on can be removed: %s", row)
	}
	if one := a.body(t, "/tests/"+gone); !strings.Contains(one, "Tested search, local") {
		t.Error("the removed test run does not open by its address")
	}
}

func TestTestResult(t *testing.T) {
	done, failed := TestAreaRow{Status: core.PkgDone}, TestAreaRow{Status: core.PkgFailed}
	for _, c := range []struct {
		row   TestRunRow
		took  time.Duration
		want  string
		badge string
	}{
		{TestRunRow{Status: core.RunFinished, Areas: []TestAreaRow{done}}, time.Hour, "no findings", "badge-done"},
		{TestRunRow{Status: core.RunFinished, Findings: 6, Filed: 6}, 0, "6 findings, all filed", "badge-waiting"},
		{TestRunRow{Status: core.RunFinished, Findings: 1, Filed: 1}, 0, "1 finding, filed", "badge-waiting"},
		{TestRunRow{Status: core.RunFinished, Findings: 3, Filed: 1}, 0, "3 findings, 1 filed", "badge-waiting"},
		{TestRunRow{Status: core.RunFinished, Findings: 3}, 0, "3 findings, not filed", "badge-waiting"},
		{TestRunRow{Status: core.RunFinished, Areas: []TestAreaRow{done, failed}}, 0, "no findings; 1 of 2 areas not done", "badge-failed"},
		{TestRunRow{Status: core.RunStopped}, 10 * time.Second, "stopped after 10 s", "badge-failed"},
		{TestRunRow{Status: core.RunStopped, Findings: 2, Filed: 2}, 65 * time.Minute, "stopped after 1 h 5 min, 2 findings, all filed", "badge-failed"},
		{TestRunRow{Status: core.RunRunning, Areas: []TestAreaRow{failed}}, time.Minute, "running", "badge-running"},
	} {
		if got := testResult(c.row, c.took); got != c.want || c.row.Badge() != "badge "+c.badge {
			t.Errorf("%+v: %q %q, want %q %q", c.row, got, c.row.Badge(), c.want, c.badge)
		}
	}
}

// TestFindingsWorstFirst: the page of a test run lists the findings of all areas by severity.
func TestFindingsWorstFirst(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id, dir := seedTestRun(t, f)
	write(t, dir+"/packages/auth/findings.json", `[{"title": "F-low", "severity": "low"}, {"title": "F-medium", "severity": "medium"}]`)
	write(t, dir+"/packages/checkout/findings.json", `[{"title": "F-high", "severity": "high"}]`)
	body := f.page(t, "/tests/"+id, `<article class="card finding">`)
	at := []int{strings.Index(body, "F-high"), strings.Index(body, "F-medium"), strings.Index(body, "F-low"), strings.Index(body, `id="area-auth"`)}
	if at[0] < 0 || !slices.IsSorted(at) {
		t.Errorf("order of high, medium, low and the areas: %v", at)
	}
}

// TestTicketsTabs: Open and Closed with their counts, the line of the tickets that ask, Remove except while a
// ticket is worked on, and removed tickets left out.
func TestTicketsTabs(t *testing.T) {
	t.Parallel()
	a, _, hs, _ := setupBoard(t, boardQuestions) // with APP-12, which asks
	home := a.s.st.(*store.Store).Home()
	for n, state := range []core.TicketState{core.TicketRunning, core.TicketMerging, core.TicketBlocked, core.TicketMerged, core.TicketDropped, core.TicketIgnored} {
		if err := tickets.Save(home, "alpha", core.Ticket{Repo: storetest.RepoA, Number: n + 1, Title: "Is " + string(state), State: state}); err != nil {
			t.Fatal(err)
		}
	}
	page := a.body(t, "/tickets")
	for _, want := range []string{
		`<a href="/tickets?tab=open" class="here" aria-current="page">Open <span class="tally">4</span></a>`,
		`<a href="/tickets?tab=closed">Closed <span class="tally">3</span></a>`,
		`<a href="/questions?kind=ticket">1 ticket waits for your answer</a>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Index(page, "for your answer") > strings.Index(page, "<table") || strings.Contains(page, "Is merged<") {
		t.Error("the line is not above the table, or a closed ticket is on Open")
	}
	for title, want := range map[string]bool{"Is running": false, "Is merging": false, "Is blocked": true, "Sort the list by name": true} {
		if row := rowOf(t, page, ">"+title+"<"); strings.Contains(row, `data-remove="ticket"`) != want || strings.Contains(row, `data-pick="ticket"`) != want {
			t.Errorf("%s: remove, want %v: %s", title, want, row)
		}
	}
	if q := a.body(t, "/questions?kind=ticket"); !strings.Contains(q, "Which order?") || strings.Contains(q, "Which name?") {
		t.Error("/questions?kind=ticket does not list the ticket questions alone")
	}
	hide := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if err := hs.Hide(time.Now(), "page", hidden.Entry{Item: hidden.Item{Kind: hidden.Ticket, Project: "alpha", ID: id}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	hide("jira:APP-12", "github:1", "github:3", "github:4") // asks, running, blocked, merged
	page = a.body(t, "/tickets")
	for _, want := range []string{`Open <span class="tally">2</span>`, `Closed <span class="tally">2</span>`, "Is running", `<a href="/removed?kind=ticket">3 removed</a>`} {
		if !strings.Contains(page, want) {
			t.Errorf("with removed ones the page lacks %q", want)
		}
	}
	if strings.Contains(page, "Is blocked") || strings.Contains(page, "for your answer") {
		t.Error("a removed ticket still shows")
	}
	if rec := a.do("POST", "/api/hidden", testToken, `{"action":"hide","items":[{"kind":"ticket","project":"alpha","id":"github:2"}]}`); !strings.Contains(rec.Body.String(), "ticket is merging") {
		t.Errorf("a merging ticket: %s", rec.Body)
	}
	hide("github:2") // it is merging, so it shows; with no open ticket at all the page opens on Closed
	for _, n := range []int{1, 2} {
		if err := tickets.Save(home, "alpha", core.Ticket{Number: n, Title: "x", State: core.TicketMerged}); err != nil {
			t.Fatal(err)
		}
	}
	if page = a.body(t, "/tickets"); !strings.Contains(page, `href="/tickets?tab=closed" class="here"`) || !strings.Contains(page, "Is dropped") {
		t.Error("without open tickets the page does not open on Closed")
	}
	if page = a.body(t, "/tickets?tab=open"); !strings.Contains(page, "There are no open tickets.") {
		t.Error("the empty Open tab says nothing")
	}
}
