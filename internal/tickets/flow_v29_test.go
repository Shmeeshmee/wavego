package tickets

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// noPlaceErr stands for ticketplan.ErrNoPlace, which this package cannot import: an error with NoPlace.
type noPlaceErr struct{}

func (noPlaceErr) Error() string { return "no free place in the memory queue" }
func (noPlaceErr) NoPlace() bool { return true }

// TestFlowNoPlaceInQueue (v2.9 SPEC Q2): when the queue has no place for the planning session the ticket
// stays picked with the reason, nothing is written on GitHub, the poll's lock is not held after the poll, and
// the next poll with a free place plans it and starts its run.
func TestFlowNoPlaceInQueue(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego")
	e.plans[7] = PlanResult{Ready: true, PlanName: "issue-7", Summary: "s", Files: []string{"a.go"}}
	e.poll() // picked, then planning
	e.want(7, core.TicketPlanning)

	e.full = true
	e.quietPoll()
	tk := e.want(7, core.TicketPicked)
	if ReasonNoPlace != "waiting for a free place in the memory queue" || tk.Reason != ReasonNoPlace {
		t.Errorf("reason %q", tk.Reason)
	}
	if e.planned != 1 || len(e.starts) != 0 {
		t.Errorf("planned %d, starts %v", e.planned, e.starts)
	}
	release, err := LockPoll(e.home)
	if err != nil {
		t.Fatalf("the poll's lock is held after the poll: %v", err)
	}
	release()

	// Still full: it stays picked, quietly, and is asked again each poll.
	e.quietPoll()
	e.want(7, core.TicketPicked)
	if e.planned != 2 {
		t.Errorf("planned %d, want 2", e.planned)
	}

	e.full = false
	e.poll()
	tk = e.want(7, core.TicketRunning)
	if tk.Reason != "" || tk.Run != "run-issue-7" || len(e.starts) != 1 || e.planned != 3 {
		t.Errorf("%+v starts %v planned %d", tk, e.starts, e.planned)
	}
}

// TestFlowPlanErrorStillBlocks: an error that is not "no place" still blocks the ticket, as before v2.9.
func TestFlowPlanErrorStillBlocks(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, State: core.TicketPlanning, Title: "issue 7"})
	e.poll() // no plan for #7: an error
	tk := e.want(7, core.TicketBlocked)
	has(t, tk.Reason, "could not start", "no plan for #7")
}
