package deploy

import (
	"context"
	"fmt"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

// The stages of a deploy's Result.
const (
	StageBilling    = "billing"     // the workflow run never started for an account reason (D4)
	StageNotStarted = "not_started" // no workflow run appeared and none could be dispatched
	StageWorkflow   = "workflow"    // the workflow run ended without success: failed, cancelled or skipped
	StageTimeout    = core.StageTimeout
	StageStopped    = core.StageStopped
)

// Poll is how often a deploy reads the workflow's runs; DispatchAfter is how long it waits for a run to appear
// before it dispatches the workflow (v2.18 D2).
const (
	Poll          = 15 * time.Second
	DispatchAfter = 2 * time.Minute
)

func init() { Follow = follow }

// follow is Follow: it finds the newest run of t.Workflow for sha on branch, read every Poll; when none has
// appeared after DispatchAfter it dispatches the workflow once if the workflow has workflow_dispatch, and
// otherwise ends waiting. It then follows the run every Poll until it completes or timeout passes since the
// start. A gh call that fails is tried again at the next poll; its error is in the reason of a timeout.
func follow(ctx context.Context, a Actions, clock core.Clock, t config.Target, branch, sha string, timeout time.Duration) (forge.WorkflowRun, Result) {
	if clock == nil {
		clock = core.RealClock{}
	}
	start := clock.Now()
	var (
		run        forge.WorkflowRun
		found      bool
		dispatched bool
		lastErr    error
	)
	res := func(verdict, stage, reason string) (forge.WorkflowRun, Result) {
		return run, Result{Verdict: verdict, Stage: stage, Reason: reason, RunURL: run.URL, Commit: sha}
	}
	for {
		runs, err := a.WorkflowRuns(t.Workflow, branch, sha)
		if err != nil {
			lastErr = err
		} else {
			lastErr = nil
			if r, ok := pick(runs, run.ID, found); ok {
				run, found = r, true
			}
		}
		if found && run.Status == "completed" {
			return res(conclude(run, t, sha))
		}
		elapsed := clock.Since(start)
		if !found && !dispatched && elapsed >= DispatchAfter && err == nil {
			_, dispatch, err := a.WorkflowInfo(t.Workflow, branch)
			switch {
			case err != nil:
				lastErr = err
			case !dispatch:
				return res(VerdictWaiting, StageNotStarted, fmt.Sprintf(
					"the workflow did not start for %s; it needs a push trigger on %s or workflow_dispatch", shortCommit(sha), branch))
			default:
				if err := a.DispatchWorkflow(t.Workflow, branch); err != nil {
					lastErr = err
				} else {
					dispatched = true
				}
			}
		}
		if elapsed >= timeout {
			return res(VerdictWaiting, StageTimeout, timeoutReason(t, sha, run, found, timeout, lastErr))
		}
		wait := Poll
		if left := timeout - elapsed; left < wait {
			wait = left
		}
		select {
		case <-ctx.Done():
			return res(VerdictWaiting, StageStopped, fmt.Sprintf("the deploy of %s was stopped while following %s: %v", shortCommit(sha), t.Workflow, ctx.Err()))
		case <-clock.After(wait):
		}
	}
}

// pick returns the run to follow: the one already followed when it is still listed, otherwise the newest.
func pick(runs []forge.WorkflowRun, id int64, found bool) (forge.WorkflowRun, bool) {
	if found {
		for _, r := range runs {
			if r.ID == id {
				return r, true
			}
		}
		return forge.WorkflowRun{}, false
	}
	if len(runs) == 0 {
		return forge.WorkflowRun{}, false
	}
	return runs[0], true
}

// conclude turns a completed run into a verdict, a stage and a reason.
func conclude(run forge.WorkflowRun, t config.Target, sha string) (string, string, string) {
	env := t.Environment
	if env == "" {
		env = "staging"
	}
	switch {
	case run.Blocked:
		return VerdictWaiting, StageBilling, fmt.Sprintf("GitHub did not start the workflow run %s for an account reason: %s", run.URL, run.BlockedReason)
	case run.Conclusion == "success":
		return VerdictDone, "", fmt.Sprintf("Deployed %s to %s", shortCommit(sha), env)
	case run.Conclusion == "cancelled", run.Conclusion == "skipped":
		return VerdictWaiting, StageWorkflow, fmt.Sprintf("the workflow run %s of %s was %s", run.URL, shortCommit(sha), run.Conclusion)
	}
	c := run.Conclusion
	if c == "" {
		c = "failure"
	}
	return VerdictFailed, StageWorkflow, fmt.Sprintf("the workflow run %s of %s failed (%s)", run.URL, shortCommit(sha), c)
}

func timeoutReason(t config.Target, sha string, run forge.WorkflowRun, found bool, timeout time.Duration, lastErr error) string {
	var s string
	if found {
		s = fmt.Sprintf("the workflow run %s of %s did not complete within %s (last status %s)", run.URL, shortCommit(sha), timeout, run.Status)
	} else {
		s = fmt.Sprintf("no run of %s appeared for %s within %s", t.Workflow, shortCommit(sha), timeout)
	}
	if lastErr != nil {
		s += "; the last gh call failed: " + lastErr.Error()
	}
	return s
}

// shortCommit is the first 7 characters of a commit.
func shortCommit(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
