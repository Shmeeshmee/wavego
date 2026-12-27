package tickets

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// blockedOnRun takes issue 7 from running to blocked, because its run r1 stopped; it has one comment then.
func blockedOnRun(e *flowEnv, labels ...string) core.Ticket {
	e.t.Helper()
	e.issue(7, append([]string{"wavego", LabelWorking}, labels...)...)
	e.save(core.Ticket{Number: 7, State: core.TicketRunning, Run: "r1", Plan: "issue-7", Commented: core.TicketRunning,
		LabeledBy: "owner", Title: "issue 7", Merge: len(labels) > 0})
	e.runs["r1"] = RunInfo{Status: core.RunStopped, CostUSD: 2, Cause: "The tests need a database."}
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	has(e.t, e.lastComment(7, 1), "The tests need a database.")
	return tk
}

// TestFlowBlockedRunFinishes: the run of a blocked ticket was resumed and finished with a pull request: the
// next poll puts the ticket in review with one comment and without the blocked label.
func TestFlowBlockedRunFinishes(t *testing.T) {
	e := newFlow(t)
	blockedOnRun(e)
	e.quietPoll()
	e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 12, CostUSD: 3.4, Notes: []string{"run wavego run --fast"}}
	e.poll()
	tk := e.want(7, core.TicketReview)
	if tk.PR != 12 || tk.CostUSD != 3.4 || tk.Reason != "" || tk.Run != "r1" {
		t.Errorf("review %+v", tk)
	}
	has(t, e.lastComment(7, 2), "#12", "$3.40", "run wavego run --fast", "wavego run: r1")
	e.labels(7, "wavego", LabelWorking, LabelReview)
	e.quietPoll()
	if want := []string{core.EventTicketBlocked, core.EventTicketReview}; !slices.Equal(e.eventTypes(), want) {
		t.Errorf("events %v, want %v", e.eventTypes(), want)
	}
	if len(e.starts) != 0 || len(e.resumes) != 0 || len(e.lands) != 0 {
		t.Errorf("starts %v resumes %v lands %v", e.starts, e.resumes, e.lands)
	}
}

// TestFlowBlockedRunFinishesMerge: with the merge label the poll after review lands it through the guard; a
// pull request the guard refuses stays in review.
func TestFlowBlockedRunFinishesMerge(t *testing.T) {
	for _, small := range []bool{true, false} {
		e := newFlow(t)
		blockedOnRun(e, "wavego:merge")
		e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 12}
		if small {
			e.f.SetDiff(12, 40, "internal/cli/run.go")
		} else {
			e.f.SetDiff(12, 900, "go.mod")
		}
		e.poll()
		e.want(7, core.TicketReview)
		if len(e.lands) != 0 {
			t.Fatalf("landed before review: %v", e.lands)
		}
		e.poll()
		if small {
			e.want(7, core.TicketMerging)
			has(t, e.lastComment(7, 3), "#12 passed the merge guard")
		} else {
			e.want(7, core.TicketReview)
			has(t, e.lastComment(7, 3), "#12 needs a person")
		}
		if (len(e.lands) == 1) != small {
			t.Errorf("small %v: lands %v", small, e.lands)
		}
	}
}

// TestFlowBlockedRunWorksAgain: a resumed run that still works puts the ticket back in running, without the
// blocked label and without a comment, and the ticket reaches review later.
func TestFlowBlockedRunWorksAgain(t *testing.T) {
	for _, status := range []string{core.RunWaiting, core.RunRunning, core.RunDraining} {
		e := newFlow(t)
		blockedOnRun(e)
		e.runs["r1"] = RunInfo{Status: status, CostUSD: 2.5}
		e.poll()
		tk := e.want(7, core.TicketRunning)
		if tk.Reason != "" || tk.Run != "r1" {
			t.Errorf("%s: ticket %+v", status, tk)
		}
		e.lastComment(7, 1)
		e.labels(7, "wavego", LabelWorking)
		e.quietPoll()
		e.quietPoll()
		e.want(7, core.TicketRunning)

		e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 12}
		e.poll()
		e.want(7, core.TicketReview)
		has(t, e.lastComment(7, 2), "#12")
		e.labels(7, "wavego", LabelWorking, LabelReview)
	}
}

// TestFlowBlockedRunStopsAgain: a run that stops again after the ticket went back to running blocks it with
// the new reason and one comment, and a /retry must come after the new block.
func TestFlowBlockedRunStopsAgain(t *testing.T) {
	e := newFlow(t)
	first := blockedOnRun(e)
	e.runs["r1"] = RunInfo{Status: core.RunRunning}
	e.poll()
	e.want(7, core.TicketRunning)
	e.runs["r1"] = RunInfo{Status: core.RunStopped, Cause: "The disk is full."}
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	has(t, tk.Reason, "The disk is full.")
	has(t, e.lastComment(7, 2), "The disk is full.")
	if !tk.BlockedAt.After(first.BlockedAt) {
		t.Errorf("blocked_at %v, first %v", tk.BlockedAt, first.BlockedAt)
	}
	e.labels(7, "wavego", LabelWorking, LabelBlocked)
	e.quietPoll()
}

// TestFlowBlockedTriesStartOver: a ticket blocked with its resumes used up has all of them again once a person
// resumed the run.
func TestFlowBlockedTriesStartOver(t *testing.T) {
	e := newFlow(t)
	signalled(e)
	for i := 0; i < 4; i++ {
		e.poll()
	}
	e.want(7, core.TicketBlocked)
	e.runs["r1"] = RunInfo{Status: core.RunRunning}
	e.poll()
	if tk := e.want(7, core.TicketRunning); tk.StartTries != 0 {
		t.Errorf("ticket %+v", tk)
	}
}

// TestFlowBlockedNothingNew: a run that is still stopped, finished without a pull request or cannot be read
// changes nothing and writes nothing, and another ticket of the poll moves on.
func TestFlowBlockedNothingNew(t *testing.T) {
	for name, info := range map[string]*RunInfo{
		"stopped":     {Status: core.RunStopped, CostUSD: 9, Cause: "Another cause."},
		"interrupted": {Status: core.RunInterrupted, StopBy: StopBySignal, CostUSD: 9},
		"cancelled":   {Status: core.RunCancelled, PR: 12},
		"no pr":       {Status: core.RunFinished, CostUSD: 9},
		"unreadable":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			e := newFlow(t)
			before := blockedOnRun(e)
			if info == nil {
				delete(e.runs, "r1")
			} else {
				e.runs["r1"] = *info
			}
			for i := 0; i < 3; i++ {
				e.quietPoll()
				if tk := e.ticket(7); !reflect.DeepEqual(tk, before) {
					t.Fatalf("poll %d changed the ticket:\n%+v\n%+v", i+1, tk, before)
				}
			}
			if len(e.resumes) != 0 || len(e.starts) != 0 {
				t.Errorf("resumes %v starts %v", e.resumes, e.starts)
			}

			e.issue(8, "wavego", LabelWorking)
			e.save(core.Ticket{Number: 8, State: core.TicketRunning, Run: "r2", Commented: core.TicketRunning, LabeledBy: "owner", Title: "issue 8"})
			e.runs["r2"] = RunInfo{Status: core.RunFinished, PR: 13}
			e.poll()
			e.want(8, core.TicketReview)
		})
	}
}

// TestFlowBlockedRetryWins: a /retry after the block wins over a run that finished or works again.
func TestFlowBlockedRetryWins(t *testing.T) {
	for _, info := range []RunInfo{{Status: core.RunFinished, PR: 12}, {Status: core.RunRunning}} {
		e := newFlow(t)
		tk := blockedOnRun(e)
		e.runs["r1"] = info
		e.comment(7, "owner", "/retry", tk.BlockedAt.Add(time.Second))
		e.poll()
		if tk = e.want(7, core.TicketPicked); tk.Reason != ReasonRetry || tk.Run != "" || tk.PR != 0 {
			t.Errorf("ticket %+v", tk)
		}
		e.labels(7, "wavego", LabelWorking)
		e.lastComment(7, 1)
	}
}

// TestFlowBlockedBeforeBlockedAt: a ticket blocked before blocked_at was kept follows its run too, and polls
// that find nothing new leave its updated time alone, from which its /retry counts.
func TestFlowBlockedBeforeBlockedAt(t *testing.T) {
	old := func() *flowEnv {
		e := newFlow(t)
		e.issue(7, "wavego", LabelWorking, LabelBlocked)
		e.save(core.Ticket{Number: 7, State: core.TicketBlocked, Commented: core.TicketBlocked, Title: "issue 7",
			LabeledBy: "owner", Run: "r1", Reason: "Cause: x", Updated: e.clock})
		e.runs["r1"] = RunInfo{Status: core.RunStopped, CostUSD: 2}
		return e
	}
	e := old()
	at := e.clock.Add(time.Second)
	e.quietPoll()
	e.quietPoll()
	e.comment(7, "owner", "/retry", at)
	e.poll()
	e.want(7, core.TicketPicked)

	e = old()
	e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 12}
	e.poll()
	e.want(7, core.TicketReview)
	e.lastComment(7, 1)
	e.labels(7, "wavego", LabelWorking, LabelReview)
}

// TestFlowBlockedWriteFails: a label or comment that could not be written is tried again by the next poll, and
// the comment is written once.
func TestFlowBlockedWriteFails(t *testing.T) {
	for _, method := range []string{"RemoveLabel", "AddLabels", "CommentIssue"} {
		e := newFlow(t)
		blockedOnRun(e)
		e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 12}
		e.f.Errs[method] = errors.New("the forge is down")
		for i := 0; i < 2; i++ {
			_, _ = Poll(context.Background(), PollDeps{Deps: e.deps()}, PollOptions{})
			e.tick()
		}
		e.lastComment(7, 1)
		delete(e.f.Errs, method)
		e.poll()
		tk := e.want(7, core.TicketReview)
		if tk.Commented != core.TicketReview {
			t.Errorf("%s: ticket %+v", method, tk)
		}
		e.lastComment(7, 2)
		e.labels(7, "wavego", LabelWorking, LabelReview)
		e.quietPoll()
	}

	// Back to running: the label that stayed goes with the next poll, still without a comment.
	e := newFlow(t)
	blockedOnRun(e)
	e.runs["r1"] = RunInfo{Status: core.RunRunning}
	e.f.Errs["RemoveLabel"] = errors.New("the forge is down")
	_, _ = Poll(context.Background(), PollDeps{Deps: e.deps()}, PollOptions{})
	e.tick()
	e.want(7, core.TicketBlocked)
	delete(e.f.Errs, "RemoveLabel")
	e.poll()
	e.want(7, core.TicketRunning)
	e.lastComment(7, 1)
	e.labels(7, "wavego", LabelWorking)
}

// TestFlowBlockedJiraLinks: a blocked Jira ticket whose run finished gets its pull request linked, once, also
// when the blocked label could not be taken off at first.
func TestFlowBlockedJiraLinks(t *testing.T) {
	e, j := newJira(t, true)
	jiraIssue(e, 7, "wavego", LabelWorking, LabelBlocked)
	e.save(core.Ticket{Number: 7, Key: "APP-7", Source: core.TicketSourceJira, State: core.TicketBlocked, Run: "r1",
		Commented: core.TicketBlocked, LabeledBy: "acc-owner", Title: "issue 7", Reason: "Cause: x", BlockedAt: e.clock})
	e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 12, PRURL: "https://forge.test/owner/repo/pull/12"}
	e.f.Errs["RemoveLabel"] = errors.New("down")
	d := e.deps()
	d.Forge = func(string) (core.IssueForge, error) { return j, nil }
	_, _ = Poll(context.Background(), PollDeps{Deps: d}, PollOptions{})
	delete(e.f.Errs, "RemoveLabel")
	jiraPoll(e, j)
	if tk := e.want(7, core.TicketReview); tk.Reason != "" || len(j.links) != 1 {
		t.Errorf("links %v, ticket %+v", j.links, tk)
	}
}
