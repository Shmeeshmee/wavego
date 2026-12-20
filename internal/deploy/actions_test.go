package deploy

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

var target = config.Target{Workflow: "deploy-staging.yml", Environment: "staging"}

// scripted is a fake Actions whose runs depend on the fake time elapsed since t0 and on a dispatch.
type scripted struct {
	clock            *core.FakeClock
	push, dispatch   bool
	runs             func(elapsed time.Duration, dispatchedAt time.Duration) []forge.WorkflowRun
	runsErr, infoErr error

	mu         sync.Mutex
	reads      []time.Duration // when WorkflowRuns was called
	dispatches []time.Duration
	infos      int
	args       []string
}

func (s *scripted) WorkflowRuns(file, branch, sha string) ([]forge.WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	el := s.clock.Since(t0)
	s.reads = append(s.reads, el)
	s.args = append(s.args, file+" "+branch+" "+sha)
	if s.runsErr != nil {
		return nil, s.runsErr
	}
	if s.runs == nil {
		return nil, nil
	}
	d := time.Duration(-1)
	if len(s.dispatches) > 0 {
		d = s.dispatches[0]
	}
	return s.runs(el, d), nil
}

func (s *scripted) DispatchWorkflow(file, ref string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dispatches = append(s.dispatches, s.clock.Since(t0))
	s.args = append(s.args, "dispatch "+file+" "+ref)
	return nil
}

func (s *scripted) WorkflowInfo(file, ref string) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.infos++
	return s.push, s.dispatch, s.infoErr
}

func (s *scripted) FailedJobLogs(runID int64, maxBytes int) (map[string]string, error) {
	return nil, nil
}

// drive runs Follow with a fake clock, moving it 5s at a time whenever Follow waits, and returns what it returned.
func drive(t *testing.T, s *scripted, timeout time.Duration) (forge.WorkflowRun, Result) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type out struct {
		run forge.WorkflowRun
		res Result
	}
	done := make(chan out, 1)
	go func() {
		run, res := Follow(ctx, s, s.clock, target, "main", sha, timeout)
		done <- out{run, res}
	}()
	limit := time.Now().Add(10 * time.Second)
	for {
		select {
		case o := <-done:
			return o.run, o.res
		default:
		}
		if time.Now().After(limit) {
			t.Fatal("Follow did not return")
		}
		if s.clock.Waiters() > 0 {
			s.clock.Advance(5 * time.Second)
		} else {
			time.Sleep(time.Millisecond)
		}
	}
}

func newScripted() *scripted { return &scripted{clock: core.NewFakeClock(t0)} }

func run(id int64, status, conclusion string) forge.WorkflowRun {
	return forge.WorkflowRun{ID: id, HeadSHA: sha, Status: status, Conclusion: conclusion,
		URL: "https://github.com/octo-org/example-app/actions/runs/" + string(rune('0'+id%10))}
}

// at returns runs that appear at from and complete with conclusion at end.
func at(from, end time.Duration, conclusion string) func(time.Duration, time.Duration) []forge.WorkflowRun {
	return func(el, _ time.Duration) []forge.WorkflowRun {
		switch {
		case el < from:
			return nil
		case el < end:
			return []forge.WorkflowRun{run(7, "in_progress", "")}
		}
		return []forge.WorkflowRun{run(7, "completed", conclusion)}
	}
}

func TestFollowFoundBySHASuccess(t *testing.T) {
	s := newScripted()
	s.push, s.dispatch = true, true
	s.runs = at(30*time.Second, 2*time.Minute+30*time.Second, "success")
	r, res := drive(t, s, 30*time.Minute)
	if r.ID != 7 || res.Verdict != VerdictDone || res.Stage != "" || res.Commit != sha || res.RunURL != r.URL ||
		res.Reason != "Deployed 0123456 to staging" {
		t.Errorf("run %+v result %+v", r, res)
	}
	if s.args[0] != "deploy-staging.yml main "+sha {
		t.Errorf("first call %q", s.args[0])
	}
	// Read every 15s, from the start until it completed; found in time, so never dispatched.
	for i, el := range s.reads {
		if el != time.Duration(i)*Poll {
			t.Fatalf("reads at %v, want every %v", s.reads, Poll)
		}
	}
	if last := s.reads[len(s.reads)-1]; last != 2*time.Minute+30*time.Second {
		t.Errorf("last read at %v", last)
	}
	if len(s.dispatches) != 0 || s.infos != 0 {
		t.Errorf("dispatches %v, infos %d", s.dispatches, s.infos)
	}
}

func TestFollowDispatchAfterTwoMinutes(t *testing.T) {
	s := newScripted()
	s.push, s.dispatch = false, true
	s.runs = func(el, d time.Duration) []forge.WorkflowRun {
		if d < 0 || el < d+30*time.Second {
			return nil
		}
		if el < d+time.Minute {
			return []forge.WorkflowRun{run(8, "queued", "")}
		}
		return []forge.WorkflowRun{run(8, "completed", "success")}
	}
	r, res := drive(t, s, 30*time.Minute)
	if len(s.dispatches) != 1 || s.dispatches[0] != DispatchAfter {
		t.Fatalf("dispatches at %v, want once at %v", s.dispatches, DispatchAfter)
	}
	found := false
	for _, a := range s.args {
		found = found || a == "dispatch deploy-staging.yml main"
	}
	if !found {
		t.Errorf("calls %v lack the dispatch on main", s.args)
	}
	if r.ID != 8 || res.Verdict != VerdictDone {
		t.Errorf("run %+v result %+v", r, res)
	}
}

func TestFollowNoDispatchWaits(t *testing.T) {
	for _, push := range []bool{false, true} {
		s := newScripted()
		s.push, s.dispatch = push, false
		r, res := drive(t, s, 30*time.Minute)
		want := "the workflow did not start for 0123456; it needs a push trigger on main or workflow_dispatch"
		if res.Verdict != VerdictWaiting || res.Stage != StageNotStarted || res.Reason != want || r.ID != 0 {
			t.Errorf("push %v: run %+v result %+v", push, r, res)
		}
		if len(s.dispatches) != 0 {
			t.Errorf("dispatched without workflow_dispatch")
		}
		if last := s.reads[len(s.reads)-1]; last != DispatchAfter {
			t.Errorf("gave up at %v, want %v", last, DispatchAfter)
		}
	}
}

func TestFollowConclusions(t *testing.T) {
	cases := []struct {
		conclusion, verdict, stage, reason string
	}{
		{"failure", VerdictFailed, StageWorkflow, "failed (failure)"},
		{"timed_out", VerdictFailed, StageWorkflow, "failed (timed_out)"},
		{"cancelled", VerdictWaiting, StageWorkflow, "was cancelled"},
		{"skipped", VerdictWaiting, StageWorkflow, "was skipped"},
	}
	for _, c := range cases {
		s := newScripted()
		s.runs = at(0, time.Minute, c.conclusion)
		r, res := drive(t, s, 30*time.Minute)
		if r.Conclusion != c.conclusion || res.Verdict != c.verdict || res.Stage != c.stage ||
			!strings.Contains(res.Reason, c.reason) || !strings.Contains(res.Reason, r.URL) || res.RunURL != r.URL {
			t.Errorf("%s: run %+v result %+v", c.conclusion, r, res)
		}
	}
}

func TestFollowTimeout(t *testing.T) {
	s := newScripted()
	s.runs = at(0, time.Hour, "success")
	r, res := drive(t, s, 10*time.Minute)
	if res.Verdict != VerdictWaiting || res.Stage != StageTimeout || r.Status != "in_progress" ||
		!strings.Contains(res.Reason, "did not complete within 10m0s") {
		t.Errorf("run %+v result %+v", r, res)
	}
	if last := s.reads[len(s.reads)-1]; last != 10*time.Minute {
		t.Errorf("last read at %v, want at the timeout", last)
	}
	// A timeout that is not a multiple of the poll still ends on time.
	s = newScripted()
	s.runsErr = errors.New("gh api exited 1: HTTP 502")
	_, res = drive(t, s, 100*time.Second)
	if res.Stage != StageTimeout || !strings.Contains(res.Reason, "no run of deploy-staging.yml appeared") ||
		!strings.Contains(res.Reason, "HTTP 502") {
		t.Errorf("result %+v", res)
	}
	if last := s.reads[len(s.reads)-1]; last != 100*time.Second {
		t.Errorf("last read at %v", last)
	}
}

func TestFollowBlocked(t *testing.T) {
	s := newScripted()
	s.runs = func(time.Duration, time.Duration) []forge.WorkflowRun {
		b := run(9, "completed", "failure")
		b.Blocked, b.BlockedReason = true, "The job was not started because recent account payments have failed"
		return []forge.WorkflowRun{b}
	}
	r, res := drive(t, s, 30*time.Minute)
	if !r.Blocked || res.Verdict != VerdictWaiting || res.Stage != StageBilling ||
		!strings.Contains(res.Reason, "recent account payments have failed") {
		t.Errorf("run %+v result %+v", r, res)
	}
}

func TestFollowStopped(t *testing.T) {
	s := newScripted()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, res := Follow(ctx, s, s.clock, target, "main", sha, time.Hour)
	if res.Verdict != VerdictWaiting || res.Stage != StageStopped {
		t.Errorf("result %+v", res)
	}
}
