package tickets

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// comment adds a comment by author to issue n at the flow's clock.
func (e *flowEnv) comment(n int, author, body string, at time.Time) {
	e.f.Lock()
	iss := e.f.Issues[n]
	iss.Comments = append(iss.Comments, core.IssueComment{Author: author, Body: body, At: at})
	e.f.Issues[n] = iss
	e.f.Unlock()
}

// blockedOnPlan saves issue 7 blocked by a failed planning.
func blockedOnPlan(e *flowEnv) core.Ticket {
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, State: core.TicketPlanning, Title: "issue 7", LabeledBy: "owner"})
	e.plans[7] = PlanResult{Problems: []string{"tail.tmp: tail.tmp is not a file a plan may hold"}}
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	if tk.BlockedAt.IsZero() {
		t := e.t
		t.Fatalf("blocked_at is not set: %+v", tk)
	}
	has(e.t, e.lastComment(7, 1), "planning this issue failed", RetryWord)
	e.labels(7, "wavego", LabelWorking, LabelBlocked)
	return tk
}

// TestFlowRetryBlocked: the owner's /retry on a line of a comment moves a blocked ticket back to picked, and the
// next poll plans it again with the whole thread; the blocked label goes.
func TestFlowRetryBlocked(t *testing.T) {
	e := newFlow(t)
	tk := blockedOnPlan(e)
	e.quietPoll()
	e.want(7, core.TicketBlocked)

	e.comment(7, "owner", "The temp file is fixed in wavego.\n /retry \nThanks.", tk.BlockedAt.Add(time.Minute))
	e.plans[7] = PlanResult{Ready: true, Summary: "Requests.", Files: []string{"api/x.go"}, PlanName: "issue-7"}
	e.poll()
	tk = e.want(7, core.TicketPicked)
	if tk.Reason != ReasonRetry {
		t.Errorf("reason %q", tk.Reason)
	}
	e.labels(7, "wavego", LabelWorking)
	planned := e.planned

	e.poll()
	tk = e.want(7, core.TicketRunning)
	if e.planned != planned+1 || tk.Run != "run-issue-7" {
		t.Errorf("planned %d times, ticket %+v", e.planned-planned, tk)
	}
	has(t, e.lastComment(7, 2), "Requests.", "wavego run: run-issue-7")

	// Blocked again later: the old /retry is before it and does not count.
	e.runs["run-issue-7"] = RunInfo{Status: core.RunStopped, Cause: "The tests need a database."}
	e.poll()
	e.want(7, core.TicketBlocked)
	has(t, e.lastComment(7, 3), "The tests need a database.", RetryWord)
	e.quietPoll()
	e.want(7, core.TicketBlocked)
}

// TestFlowRetryByStrangerIgnored: a /retry by a login that is not trusted, by a bot, inside a sentence, or
// written before the ticket was blocked does not move it.
func TestFlowRetryByStrangerIgnored(t *testing.T) {
	e := newFlow(t)
	e.comment(7, "owner", "/retry", e.clock.Add(-time.Hour)) // before the block
	tk := blockedOnPlan(e)
	at := tk.BlockedAt.Add(time.Minute)
	e.comment(7, "stranger", "/retry", at)
	e.comment(7, "owner", "please /retry this", at)
	e.f.Lock()
	iss := e.f.Issues[7]
	iss.Comments = append(iss.Comments, core.IssueComment{Author: "owner", Bot: true, Body: "/retry", At: at})
	e.f.Issues[7] = iss
	e.f.Unlock()
	planned := e.planned
	e.quietPoll()
	e.quietPoll()
	tk = e.want(7, core.TicketBlocked)
	if e.planned != planned || !strings.HasPrefix(tk.Reason, "The planning failed") {
		t.Errorf("planned %d times, ticket %+v", e.planned-planned, tk)
	}
	e.labels(7, "wavego", LabelWorking, LabelBlocked)
}

// TestFlowRetryBeforeBlockedAt: a ticket blocked before blocked_at was kept counts from its updated time.
func TestFlowRetryBeforeBlockedAt(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego", LabelWorking, LabelBlocked)
	e.save(core.Ticket{Number: 7, State: core.TicketBlocked, Commented: core.TicketBlocked, Title: "issue 7",
		Reason: "The planning failed: x", Updated: e.clock})
	e.comment(7, "owner", "/retry", e.clock.Add(time.Second))
	e.plans[7] = PlanResult{Questions: []string{"Which one?"}}
	e.poll()
	e.want(7, core.TicketPicked)
	e.poll()
	e.want(7, core.TicketQuestion)
}

func TestHasRetry(t *testing.T) {
	for body, want := range map[string]bool{"/retry": true, "ok\r\n/RETRY\r\n": true, "  /retry  ": true,
		"please /retry": false, "/retry now": false, "": false, "/retrying": false} {
		if got := HasRetry(body); got != want {
			t.Errorf("HasRetry(%q) = %v, want %v", body, got, want)
		}
	}
}
