package web

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// seedTickets writes three tickets in two projects of the fixture's home.
func seedTickets(t *testing.T, f *fixture) {
	t.Helper()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		project string
		tk      core.Ticket
	}{
		{"example-app", core.Ticket{Repo: "/src/example-app", Number: 12, Title: "Fix the login page", URL: "https://github.com/acme/example-app/issues/12",
			Merge: true, State: core.TicketReview, Run: "issue-12-run", PR: 40, CostUSD: 1.25, Updated: at.Add(2 * time.Hour)}},
		{"example-app", core.Ticket{Repo: "/src/example-app", Number: 3, Title: "Add a footer", URL: "https://github.com/acme/example-app/issues/3",
			State: core.TicketQuestion, Reason: "waits for an answer", Updated: at}},
		{"other-lib", core.Ticket{Repo: "/src/other-lib", Number: 7, Title: "Speed up parsing", URL: "https://github.com/acme/other-lib/issues/7",
			State: core.TicketMerged, Run: "issue-7-run", PR: 9, CostUSD: 2.5, Updated: at.Add(time.Hour)}},
	} {
		if err := tickets.Save(f.st.Home(), c.project, c.tk); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTicketsPageRows(t *testing.T) {
	t.Parallel()
	f := setup(t)
	seedTickets(t, f)
	body := f.page(t, "/tickets",
		`<a href="https://github.com/acme/example-app/issues/12">#12</a>`, "Fix the login page",
		`<td title="/src/example-app">example-app</td>`, "review",
		`<a href="/runs/issue-12-run">issue-12-run</a>`, `<a href="https://github.com/acme/example-app/pull/40">#40</a>`,
		"$1.25", "question", "waits for an answer", `<a href="https://github.com/acme/other-lib/pull/9">#9</a>`,
		"Total of 3 tickets", "$3.75", `<h1>Tickets</h1>`)
	// newest update first: #12, #7, #3
	i12, i7, i3 := strings.Index(body, "#12</a>"), strings.Index(body, "#7</a>"), strings.Index(body, "#3</a>")
	if i12 < 0 || i7 < 0 || i3 < 0 || i12 > i7 || i7 > i3 {
		t.Errorf("rows not newest first: %d %d %d", i12, i7, i3)
	}
	// merge label yes for #12, no for the others; no pull request is a dash
	row3 := body[i3:]
	row3 = row3[:strings.Index(row3, "</tr>")]
	if !strings.Contains(row3, "<td>no</td>") || !strings.Contains(row3, "<td>-</td>") {
		t.Errorf("row of #3: %s", row3)
	}
	row12 := body[i12:]
	row12 = row12[:strings.Index(row12, "</tr>")]
	if !strings.Contains(row12, "<td>yes</td>") {
		t.Errorf("row of #12: %s", row12)
	}
}

func TestTicketsPageFilters(t *testing.T) {
	t.Parallel()
	f := setup(t)
	seedTickets(t, f)
	body := f.page(t, "/tickets?repo=/src/other-lib", "Speed up parsing", "Total of 1 ticket", "$2.50", "1 of 3 match",
		`<option value="/src/other-lib" title="/src/other-lib" selected>other-lib</option>`)
	if strings.Contains(body, "Fix the login page") {
		t.Error("the repository filter kept another repository's ticket")
	}
	body = f.page(t, "/tickets?state=question", "Add a footer", `<option value="question" selected>question</option>`, "Total of 1 ticket")
	if strings.Contains(body, "Speed up parsing") || strings.Contains(body, "Fix the login page") {
		t.Error("the state filter kept a ticket in another state")
	}
	body = f.page(t, "/tickets?repo=/src/other-lib&state=question", "No ticket matches these filters.")
	if strings.Contains(body, "<table class=\"table data-table tickets\">") {
		t.Error("an empty filter result shows a table")
	}
	var p TicketsPage
	f.api(t, "/api/tickets?state=merged", &p)
	if p.Matched != 1 || p.All != 3 || len(p.Rows) != 1 || p.Rows[0].Number != 7 {
		t.Fatalf("api with state filter: %+v", p)
	}
}

func TestTicketsPageEmpty(t *testing.T) {
	t.Parallel()
	f := setup(t)
	body := f.page(t, "/tickets", TicketsEmpty)
	if strings.Contains(body, "Total of") || strings.Contains(body, `<form class="filter"`) {
		t.Error("the empty page shows a totals row or the filters")
	}
	var p TicketsPage
	m := f.api(t, "/api/tickets", &p)
	if p.Empty != TicketsEmpty || p.All != 0 {
		t.Fatalf("empty api: %+v", p)
	}
	if rows, ok := m["rows"].([]any); !ok || len(rows) != 0 {
		t.Fatalf("rows of the empty api are %v, want []", m["rows"])
	}
}

func TestTicketsNavigation(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.page(t, "/", `<a href="/tickets">Tickets</a>`)
	f.page(t, "/tickets", `<a href="/tickets" class="here" aria-current="page">Tickets</a>`, "<title>Tickets - wavego</title>")
}

// The page works with the script off: the rows, the totals and the pager are in the HTML, and the filters are
// a plain GET form.
func TestTicketsPageNoScript(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for n := 1; n <= 60; n++ {
		tk := core.Ticket{Repo: "/src/example-app", Number: n, Title: fmt.Sprintf("ticket %d", n), State: core.TicketPicked,
			URL: fmt.Sprintf("https://github.com/acme/example-app/issues/%d", n), CostUSD: 1,
			Updated: time.Date(2026, 12, 1, 0, n, 0, 0, time.UTC)}
		if err := tickets.Save(f.st.Home(), "example-app", tk); err != nil {
			t.Fatal(err)
		}
	}
	body := f.page(t, "/tickets", `<form class="filter" method="get" action="/tickets">`, `<button class="btn" type="submit">Filter</button>`,
		"Total of 60 tickets", "(this page: 50)", "$60.00", "1–50 of 60", `href="?page=2"`, "ticket 60", "ticket 11")
	if strings.Contains(body, ">ticket 10<") {
		t.Error("the first page shows a row of the second")
	}
	f.page(t, "/tickets?page=2", "ticket 10", "ticket 1<", "51–60 of 60", "(this page: 10)")
	var p TicketsPage
	f.api(t, "/api/tickets?page=2", &p)
	if len(p.Rows) != 10 || p.Pager.Page != 2 || p.Total == nil || p.Total.Label != "Total of 60 tickets" {
		t.Fatalf("api page 2: rows %d pager %+v total %+v", len(p.Rows), p.Pager, p.Total)
	}
}

func TestTicketsAPI(t *testing.T) {
	t.Parallel()
	f := setup(t)
	seedTickets(t, f)
	var p TicketsPage
	f.api(t, "/api/tickets", &p)
	if len(p.Rows) != 3 || p.Rows[0].Number != 12 || p.Rows[0].PRURL != "https://github.com/acme/example-app/pull/40" ||
		p.Rows[0].RunURL != "/runs/issue-12-run" || !p.Rows[0].Merge || p.Rows[0].Project != "example-app" {
		t.Fatalf("api rows %+v", p.Rows)
	}
	if len(p.Repos) != 2 || len(p.States) != len(TicketStates) || p.Total == nil {
		t.Fatalf("api filters %+v %+v total %+v", p.Repos, p.States, p.Total)
	}
}

func TestPRURL(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		issue string
		pr    int
		want  string
	}{
		{"https://github.com/o/r/issues/5", 8, "https://github.com/o/r/pull/8"},
		{"https://github.com/o/r/issues/5", 0, ""},
		{"", 8, ""},
		{"https://example.com/x", 8, ""},
	} {
		if got := prURL(c.issue, c.pr); got != c.want {
			t.Errorf("prURL(%q, %d) = %q, want %q", c.issue, c.pr, got, c.want)
		}
	}
}
