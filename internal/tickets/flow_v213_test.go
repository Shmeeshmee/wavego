package tickets

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// signalled saves issue 7 running run r1, which a signal interrupted.
func signalled(e *flowEnv) {
	e.t.Helper()
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, State: core.TicketRunning, Run: "r1", Commented: core.TicketRunning, LabeledBy: "owner", Title: "issue 7"})
	e.runs["r1"] = RunInfo{Status: core.RunInterrupted, StopBy: StopBySignal, Reason: "stopped during batch 1", CostUSD: 1}
}

// TestFlowSignalResumed: a run a signal interrupted is resumed by the next poll; the ticket stays running, a
// try is counted, nothing is written on GitHub. Once it runs again and finishes, the ticket goes to review.
func TestFlowSignalResumed(t *testing.T) {
	e := newFlow(t)
	signalled(e)
	e.quietPoll()
	tk := e.want(7, core.TicketRunning)
	if !slices.Equal(e.resumes, []string{"r1"}) || tk.StartTries != 1 || tk.Run != "r1" {
		t.Errorf("resumes %q, ticket %+v", e.resumes, tk)
	}
	has(t, tk.Reason, "interrupted by a signal", "try 1 of 3")
	e.labels(7, "wavego", LabelWorking)

	e.runs["r1"] = RunInfo{Status: core.RunRunning}
	e.quietPoll()
	e.want(7, core.TicketRunning)
	if len(e.resumes) != 1 {
		t.Errorf("a running run was resumed: %q", e.resumes)
	}
	e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 12}
	e.poll()
	e.want(7, core.TicketReview)
	if len(e.comments(7)) != 1 {
		t.Errorf("comments %q", e.comments(7))
	}
}

// TestFlowSignalOutOfTries: each signal uses a try; a signal after the last one blocks the ticket with one
// comment and resumes nothing more.
func TestFlowSignalOutOfTries(t *testing.T) {
	e := newFlow(t)
	signalled(e)
	for i := 0; i < 3; i++ {
		e.quietPoll()
		e.want(7, core.TicketRunning)
	}
	if len(e.resumes) != 3 {
		t.Fatalf("resumes %q, want 3", e.resumes)
	}
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	has(t, tk.Reason, "interrupted by a signal", "tickets.start_retries (3) is used up", "stopped during batch 1")
	has(t, e.lastComment(7, 1), "interrupted by a signal", RetryWord, "wavego run: r1")
	e.labels(7, "wavego", LabelWorking, LabelBlocked)
	e.quietPoll()
	e.quietPoll()
	e.want(7, core.TicketBlocked)
	if len(e.resumes) != 3 {
		t.Errorf("a blocked ticket was resumed: %q", e.resumes)
	}
}

// TestFlowSignalResumeRefused: a refused resume blocks the ticket at once with its reason and one comment.
func TestFlowSignalResumeRefused(t *testing.T) {
	e := newFlow(t)
	signalled(e)
	e.resumeErr = errors.New("wavego resume r1 failed (exit 1): the run's supervisor is still alive")
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	has(t, tk.Reason, "resume was refused", "supervisor is still alive")
	has(t, e.lastComment(7, 1), "resume was refused", "supervisor is still alive")
	e.labels(7, "wavego", LabelWorking, LabelBlocked)
	e.quietPoll()
	if len(e.resumes) != 1 {
		t.Errorf("resumes %q", e.resumes)
	}
}

// TestFlowOwnerStopStaysBlocked: a run the owner stopped (wavego stop, the page, the chat), the budget stopped
// or a drain ended is not resumed: the ticket is blocked as before.
func TestFlowOwnerStopStaysBlocked(t *testing.T) {
	for _, info := range []RunInfo{
		{Status: core.RunInterrupted, StopBy: "stop"},
		{Status: core.RunStopped, StopBy: "budget"},
		{Status: core.RunInterrupted, Reason: "drained after batch 1"},
		{Status: core.RunStopped, StopBy: StopBySignal}, // a signal, but the run failed: stopped, not interrupted
	} {
		e := newFlow(t)
		signalled(e)
		e.runs["r1"] = info
		e.poll()
		e.want(7, core.TicketBlocked)
		e.lastComment(7, 1)
		e.quietPoll()
		if len(e.resumes) != 0 {
			t.Errorf("%+v: resumed %q", info, e.resumes)
		}
	}
}

// TestFlowSignalTriesShared: the tries are those of the start retries (v2.11): a ticket whose start used its
// tries at the start stage, then ran, counts its resumes from the running comment on; one with tries already
// used while running has fewer left. /retry starts the count over.
func TestFlowSignalTriesShared(t *testing.T) {
	e := newFlow(t)
	e.cfg.StartRetries = 2
	signalled(e)
	tk := e.ticket(7)
	tk.StartTries = 1 // one try already used
	e.save(tk)
	e.quietPoll()
	if tk = e.want(7, core.TicketRunning); tk.StartTries != 2 || len(e.resumes) != 1 {
		t.Fatalf("resumes %q, ticket %+v", e.resumes, tk)
	}
	e.poll()
	tk = e.want(7, core.TicketBlocked)
	has(t, tk.Reason, "tickets.start_retries (2) is used up")
	if len(e.resumes) != 1 {
		t.Errorf("resumes %q", e.resumes)
	}

	// A start that failed then ran: the running comment clears the start tries, so the resumes have all of them.
	e2 := newFlow(t)
	e2.cfg.StartRetries = 1
	startFailing(e2, 1)
	e2.poll()
	tk = e2.want(7, core.TicketRunning)
	if tk.StartTries != 0 {
		t.Fatalf("after the start: %+v", tk)
	}
	e2.runs[tk.Run] = RunInfo{Status: core.RunInterrupted, StopBy: StopBySignal}
	e2.quietPoll()
	if tk = e2.want(7, core.TicketRunning); tk.StartTries != 1 {
		t.Errorf("ticket %+v", tk)
	}
	e2.poll()
	tk = e2.want(7, core.TicketBlocked)
	has(t, tk.Reason, "tickets.start_retries (1) is used up")

	// /retry plans it again with the tries back at 0.
	e2.comment(7, "owner", "/retry", tk.BlockedAt.Add(time.Minute))
	e2.poll()
	if tk = e2.want(7, core.TicketPicked); tk.StartTries != 0 {
		t.Errorf("after /retry: %+v", tk)
	}
}
