package deploy

import (
	"context"
	"errors"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/forge"
)

type fakeActions struct{}

func (fakeActions) WorkflowRuns(file, branch, sha string) ([]forge.WorkflowRun, error) {
	return nil, nil
}
func (fakeActions) DispatchWorkflow(file, ref string) error           { return nil }
func (fakeActions) WorkflowInfo(file, ref string) (bool, bool, error) { return true, false, nil }
func (fakeActions) FailedJobLogs(runID int64, maxBytes int) (map[string]string, error) {
	return nil, nil
}

var _ Actions = fakeActions{}

// TestStubs: Run and Fix, built (run.go, fix.go), keep the contract's signatures and refuse or fail
// without a repository or store.
func TestStubs(t *testing.T) {
	ctx := context.Background()
	d := Deps{Actions: fakeActions{}}
	// Run is built (run.go): without a repository or store it refuses.
	if id, err := Run(ctx, d, Options{Commit: "abc", Detach: true}); id != "" || err == nil || errors.Is(err, ErrNotBuilt) {
		t.Errorf("Run: %q %v", id, err)
	}
	pr, res := Fix(ctx, d, forge.WorkflowRun{ID: 1, URL: "u"}, map[string]string{"build": "log"}, "abc")
	if pr != "" || res.Verdict != VerdictFailed || res.RunURL != "u" {
		t.Errorf("Fix: %q %+v", pr, res)
	}
	if VerdictDone != "done" || VerdictWaiting != "waiting" || VerdictFailed != "failed" {
		t.Error("verdicts")
	}
}
