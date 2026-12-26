package web

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// seedMixedTickets writes a Jira ticket and a GitHub ticket of two repositories of one project (v2.15 J6).
func seedMixedTickets(t *testing.T, f *fixture) {
	t.Helper()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, tk := range []core.Ticket{
		{Repo: "/home/user/src/app", Number: 10042, Key: "APP-12", Source: core.TicketSourceJira, Title: "Fix the export",
			URL: "https://example.atlassian.net/browse/APP-12", State: core.TicketReview, PR: 40, Run: "issue-10042-run",
			Updated: at.Add(time.Hour)},
		{Repo: "/home/user/src/lib", Number: 7, Title: "Speed up parsing", URL: "https://github.com/acme/lib/issues/7",
			State: core.TicketMerged, PR: 9, Updated: at},
	} {
		if err := tickets.Save(f.st.Home(), "example-app", tk); err != nil {
			t.Fatal(err)
		}
	}
}

// rowOf is the table row of the page that holds marker.
func rowOf(t *testing.T, body, marker string) string {
	t.Helper()
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("no %q on the page", marker)
	}
	start := strings.LastIndex(body[:i], "<tr")
	end := strings.Index(body[i:], "</tr>")
	return body[start : i+end]
}

func TestTicketsPageJiraKeyNextToGitHub(t *testing.T) {
	t.Parallel()
	f := setup(t)
	seedMixedTickets(t, f)
	body := f.page(t, "/tickets", `<a class="heading-title" href="https://example.atlassian.net/browse/APP-12">Fix the export</a>`)
	jira := rowOf(t, body, "browse/APP-12")
	if !strings.Contains(jira, `<span class="heading-sub">APP-12 · Jira</span>`) || strings.Contains(jira, "#10042") {
		t.Errorf("the Jira row: %s", jira)
	}
	// a Jira issue's address is not GitHub's: the pull request is shown without a guessed link
	if !strings.Contains(jira, "<td>#40</td>") {
		t.Errorf("the Jira row's pull request: %s", jira)
	}
	gh := rowOf(t, f.page(t, "/tickets?tab=closed", `<a class="heading-title" href="https://github.com/acme/lib/issues/7">Speed up parsing</a>`), "issues/7")
	if !strings.Contains(gh, `<span class="heading-sub">#7 · GitHub</span>`) || !strings.Contains(gh, `<a href="https://github.com/acme/lib/pull/9">#9</a>`) {
		t.Errorf("the GitHub row: %s", gh)
	}
	if !strings.Contains(body, `colspan="5"`) {
		t.Error("the totals row does not span the columns before the cost")
	}

	var p TicketsPage
	f.api(t, "/api/tickets", &p)
	if len(p.Rows) != 2 {
		t.Fatalf("api rows %+v", p.Rows)
	}
	j, g := p.Rows[0], p.Rows[1]
	if j.Ref != "APP-12" || j.Key != "APP-12" || j.Source != "Jira" || j.Number != 10042 ||
		j.IssueURL != "https://example.atlassian.net/browse/APP-12" || j.PRURL != "" {
		t.Errorf("api Jira row %+v", j)
	}
	if g.Ref != "#7" || g.Key != "" || g.Source != "GitHub" || g.PRURL != "https://github.com/acme/lib/pull/9" {
		t.Errorf("api GitHub row %+v", g)
	}
}

func TestSourceName(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		tk   core.Ticket
		want string
	}{
		{core.Ticket{Number: 1}, "GitHub"},
		{core.Ticket{Number: 1, Source: core.TicketSourceGitHub}, "GitHub"},
		{core.Ticket{Number: 1, Source: core.TicketSourceJira, Key: "APP-1"}, "Jira"},
		{core.Ticket{Number: 1, Key: "APP-1"}, "Jira"},
	} {
		if got := sourceName(c.tk); got != c.want {
			t.Errorf("sourceName(%+v) = %q, want %q", c.tk, got, c.want)
		}
	}
}
