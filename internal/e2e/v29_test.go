package e2e

// The end-to-end check of v2.9 (ticket planning in the queue), with the real binary, fakeclaude and the issue
// fake: a ticket's planning session asks the machine's memory queue for a place; when there is none, the poll
// does not wait, the ticket stays picked with the reason and nothing is written on GitHub, and the next poll
// after a place frees plans it.

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestE2EV29TicketPlanWaitsForPlace: an issue labelled wavego is picked by the first poll. On the second poll
// memory is short (reserve 1G + estimate 1G does not fit), so the queue has no place for the planning
// session: the poll exits 0 at once, no planning session runs, the ticket is picked with the reason "waiting
// for a free place in the memory queue", `tickets list` shows that reason, no lease is left in the queue and
// the issue gets no comment and no label beyond wavego:working. Once memory is free the next poll plans it in
// that one poll and its run starts, with the running comment as the first comment.
func TestE2EV29TicketPlanWaitsForPlace(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := ticketHarness(t)
	const summary = "Add the fake file of package 1.1."
	n := openIssue(t, f, "Add the fake file", "Write fake/1.1.txt.", Login, "wavego")
	readyPlan(h, n, summary)
	h.Script("1.1", []Step{
		{"write": "fake/1.1.txt", "text": "the fake file\n"},
		{"commit": "i1(1.1): the fake file"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n"},
	})

	if out := poll(t, h); !strings.Contains(out, "#1: picked, labelled by "+Login) {
		t.Fatalf("the first poll said:\n%s", out)
	}
	if tk := ticketOf(t, h, n); tk.State != core.TicketPlanning {
		t.Fatalf("after the first poll the ticket is %+v, want planning", tk)
	}

	h.SetMemAvailable(1536 << 20) // reserve 1G + estimate 1G does not fit
	poll(t, h)
	tk := ticketOf(t, h, n)
	if tk.State != core.TicketPicked || tk.Reason != "waiting for a free place in the memory queue" || tk.Run != "" {
		t.Fatalf("after the poll with no place the ticket is %+v, want picked, waiting for a free place in the memory queue\n%s", tk, h.Stderr)
	}
	if calls := callsOf(h, "plan-1"); len(calls) != 0 {
		t.Errorf("%d planning session(s) ran with no place in the queue, want none", len(calls))
	}
	if out := mustRun(t, h, 0, "tickets", "list"); !strings.Contains(out, "picked") ||
		!strings.Contains(out, "waiting for a free place in the memory queue") {
		t.Errorf("tickets list does not show the waiting reason:\n%s", out)
	}
	if out := mustRun(t, h, 0, "queue"); strings.Contains(out, "ticket plan") || strings.Contains(out, "issue-1") {
		t.Errorf("the refused planning session left a place in the queue:\n%s", out)
	}
	s := issueState(t, f)
	if iss := s.Issue(n); len(iss.Comments) != 0 || strings.Join(changesOn(s, n), "; ") != "add_label wavego:working" {
		t.Errorf("wavego wrote on the issue while it waited for a place: labels %v, comments %+v, changes %v",
			iss.Labels, iss.Comments, changesOn(s, n))
	}
	if got := ticketEvents(t, h); strings.Join(got, " ") != core.EventTicketPicked {
		t.Errorf("ticket events %v after the poll with no place, want only %s", got, core.EventTicketPicked)
	}

	h.SetMemAvailable(48 << 30)
	poll(t, h)
	tk = ticketOf(t, h, n)
	if tk.State != core.TicketRunning || tk.Run == "" || tk.Plan != "issue-1" || tk.Reason != "" {
		t.Fatalf("after the poll with a free place the ticket is %+v, want running the plan issue-1\n%s", tk, h.Stderr)
	}
	if calls := callsOf(h, "plan-1"); len(calls) != 1 || calls[0].Name != "wavego-plan-issue-1" {
		t.Errorf("planning sessions %+v, want one named wavego-plan-issue-1", calls)
	}
	waitRun(t, h, tk.Run, "the end of the ticket's run", finishedRuns(1))

	s = issueState(t, f)
	iss := s.Issue(n)
	if len(iss.Comments) != 1 || !strings.HasPrefix(iss.Comments[0].Body, "wavego: the plan is ready and its run has started.") {
		var bodies []string
		for _, c := range iss.Comments {
			bodies = append(bodies, c.Body)
		}
		t.Errorf("comments on the issue:\n%s\nwant only the running comment", strings.Join(bodies, "\n----\n"))
	}
	want := []string{core.EventTicketPicked, core.EventTicketPlanned, core.EventTicketStarted}
	if got := ticketEvents(t, h); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("ticket events %v, want %v", got, want)
	}
}
