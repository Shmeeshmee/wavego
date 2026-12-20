package tickets

import (
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// startFailing saves issue 7 at planning with a ready plan, lets its first start fail, and checks it is blocked
// at the start stage: the blocked label on, no comment yet, no tries used.
func startFailing(e *flowEnv, fails int) core.Ticket {
	e.t.Helper()
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, State: core.TicketPlanning, Title: "issue 7", LabeledBy: "owner"})
	e.plans[7] = PlanResult{Ready: true, Summary: "Requests.", Files: []string{"api/x.go"}, PlanName: "issue-7"}
	e.startFails = fails
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	if tk.Stage != StageStart || tk.StartTries != 0 || tk.Plan != "issue-7" || !strings.Contains(tk.Reason, "the machine queue is full") {
		e.t.Fatalf("after a failed start: %+v", tk)
	}
	if cs := e.comments(7); len(cs) != 0 {
		e.t.Fatalf("a first failed start commented: %q", cs)
	}
	e.labels(7, "wavego", LabelWorking, LabelBlocked)
	return tk
}

// TestFlowStartRetriedThenRuns: a start that fails twice, then succeeds, runs the ticket with no second
// planning; the blocked label goes, and only the running comment is written.
func TestFlowStartRetriedThenRuns(t *testing.T) {
	e := newFlow(t)
	startFailing(e, 2)
	e.quietPoll() // the second start fails: one try used, nothing written
	if tk := e.want(7, core.TicketBlocked); tk.StartTries != 1 {
		t.Errorf("tries %d, want 1", tk.StartTries)
	}
	e.poll()
	tk := e.want(7, core.TicketRunning)
	if e.planned != 1 || tk.Run != "run-issue-7" || tk.Stage != "" || tk.StartTries != 0 || tk.Reason != "" {
		t.Errorf("planned %d times, ticket %+v", e.planned, tk)
	}
	if len(e.starts) != 3 || e.starts[2] != "issue-7" {
		t.Errorf("starts %q", e.starts)
	}
	has(t, e.lastComment(7, 1), "the plan is ready and its run has started", "wavego run: run-issue-7")
	e.labels(7, "wavego", LabelWorking)
	e.runs["run-issue-7"] = RunInfo{Status: core.RunRunning}
	e.quietPoll()
	e.want(7, core.TicketRunning)
}

// TestFlowStartFailsUntilBlocked: when every try of tickets.start_retries fails the ticket stays blocked with
// one comment that gives the start's error and /retry; later polls try nothing more. A /retry then starts the
// stored plan again rather than planning it.
func TestFlowStartFailsUntilBlocked(t *testing.T) {
	e := newFlow(t)
	startFailing(e, 100)
	e.quietPoll()
	e.quietPoll()
	e.poll() // the third try of the later polls
	tk := e.want(7, core.TicketBlocked)
	if tk.StartTries != 3 || tk.Stage != StageStart {
		t.Errorf("ticket %+v", tk)
	}
	has(t, e.lastComment(7, 1), "its run did not start", "the machine queue is full", RetryWord, "start the stored plan again")
	starts := len(e.starts)
	if starts != 4 {
		t.Errorf("%d starts, want 4: %q", starts, e.starts)
	}
	e.quietPoll()
	e.quietPoll()
	if len(e.starts) != starts {
		t.Errorf("a blocked ticket with no tries left was started: %q", e.starts)
	}

	// /retry: the stored plan is started again, not planned; one failure counts as a new first try.
	e.comment(7, "owner", "/retry", tk.BlockedAt.Add(time.Minute))
	e.poll()
	tk = e.want(7, core.TicketBlocked)
	if e.planned != 1 || len(e.starts) != starts+1 || tk.StartTries != 1 {
		t.Errorf("after /retry: planned %d, starts %q, ticket %+v", e.planned, e.starts, tk)
	}
	e.lastComment(7, 1)
	e.startFails = 0
	e.poll()
	tk = e.want(7, core.TicketRunning)
	if e.planned != 1 || tk.Run != "run-issue-7" {
		t.Errorf("planned %d times, ticket %+v", e.planned, tk)
	}
	e.labels(7, "wavego", LabelWorking)
	e.lastComment(7, 2)
}

// TestFlowRetryStartsStoredPlan: /retry on a start-stage ticket that has used its tries starts it at once.
func TestFlowRetryStartsStoredPlan(t *testing.T) {
	e := newFlow(t)
	e.cfg.StartRetries = 0
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, State: core.TicketPlanning, Title: "issue 7", LabeledBy: "owner"})
	e.plans[7] = PlanResult{Ready: true, Summary: "Requests.", PlanName: "issue-7"}
	e.startFails = 1
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	has(t, e.lastComment(7, 1), "its run did not start", RetryWord) // no tries: the comment comes at once
	e.quietPoll()

	e.comment(7, "owner", "/retry", tk.BlockedAt.Add(time.Minute))
	e.poll()
	tk = e.want(7, core.TicketRunning)
	if e.planned != 1 || tk.Run != "run-issue-7" || len(e.starts) != 2 {
		t.Errorf("planned %d, starts %q, ticket %+v", e.planned, e.starts, tk)
	}
	e.labels(7, "wavego", LabelWorking)
	has(t, e.lastComment(7, 2), "its run has started")
}

// TestFlowOldStartBlockedRetried: a ticket blocked before v2.11 by a run that did not start (its reason says so,
// it has no stage) is started again by the next poll, with no tries used and no planning.
func TestFlowOldStartBlockedRetried(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego", LabelWorking, LabelBlocked)
	e.save(core.Ticket{Number: 7, State: core.TicketBlocked, Title: "issue 7", LabeledBy: "owner", Plan: "issue-7",
		Reason:    "The plan issue-7 is stored, but its run did not start: the main checkout is dirty",
		Commented: core.TicketBlocked, BlockedAt: e.clock.Add(-time.Hour)})
	e.startFails = 3
	e.quietPoll()
	e.quietPoll()
	if tk := e.want(7, core.TicketBlocked); tk.Stage != StageStart || tk.StartTries != 2 {
		t.Errorf("an old start-blocked ticket: %+v", tk)
	}
	e.poll() // the third try fails too: the comment
	has(t, e.lastComment(7, 1), "its run did not start", "the machine queue is full")
	e.comment(7, "owner", "/retry", e.clock)
	e.poll()
	tk := e.want(7, core.TicketRunning)
	if e.planned != 0 || tk.Run != "run-issue-7" || len(e.starts) != 4 {
		t.Errorf("planned %d, starts %q, ticket %+v", e.planned, e.starts, tk)
	}
	e.labels(7, "wavego", LabelWorking)
}

// TestFlowOtherBlockedUnchanged: a ticket blocked by a failed planning or a stopped run is not started by a
// poll, and its /retry plans it again (TestFlowRetryBlocked has the rest).
func TestFlowOtherBlockedUnchanged(t *testing.T) {
	e := newFlow(t)
	e.issue(8, "wavego", LabelWorking, LabelBlocked)
	e.save(core.Ticket{Number: 8, State: core.TicketBlocked, Title: "issue 8", LabeledBy: "owner", Plan: "issue-8",
		Run: "run-issue-8", Reason: "Cause: The tests need a database. Next step: resume.",
		Commented: core.TicketBlocked, BlockedAt: e.clock.Add(-time.Hour)})
	tk := blockedOnPlan(e)
	e.quietPoll()
	e.quietPoll()
	if len(e.starts) != 0 {
		t.Errorf("a blocked ticket was started: %q", e.starts)
	}
	if t8 := e.want(8, core.TicketBlocked); t8.Stage != "" || t8.StartTries != 0 {
		t.Errorf("#8: %+v", t8)
	}
	e.comment(7, "owner", "/retry", tk.BlockedAt.Add(time.Minute))
	e.poll()
	if tk := e.want(7, core.TicketPicked); tk.Reason != ReasonRetry || tk.Stage != "" {
		t.Errorf("#7 after /retry: %+v", tk)
	}
}
