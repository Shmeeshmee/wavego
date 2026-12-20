package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/forge"
)

// actionsAPI are the GitHub Actions calls of internal/forge's gh (v2.18), as a deploy uses them.
type actionsAPI interface {
	WorkflowRuns(file, branch, sha string) ([]forge.WorkflowRun, error)
	DispatchWorkflow(file, ref string) error
	WorkflowInfo(file, ref string) (push, dispatch bool, err error)
	FailedJobLogs(runID int64, maxBytes int) (map[string]string, error)
}

func actionsOf(t *testing.T, dir string) actionsAPI {
	t.Helper()
	a, ok := forge.New(t.TempDir(), inProcess{dir}).(actionsAPI)
	if !ok {
		t.Fatal("internal/forge's gh has no GitHub Actions calls")
	}
	return a
}

const sha1 = "1111111111111111111111111111111111111111"

// TestWorkflowRunsRoundTrip: the runs of a file for a commit come back newest first with their link; a run of
// any commit takes the commit asked for; another file's, another commit's and a dispatch-only run are not listed.
func TestWorkflowRunsRoundTrip(t *testing.T) {
	dir := fixture(t)
	writeJSON(t, dir, "runs.json", []WorkflowRun{
		{ID: 10, Workflow: "deploy.yml", HeadSHA: sha1, Conclusion: "failure"},
		{ID: 12, Workflow: "deploy.yml", HeadSHA: sha1[:7]},
		{ID: 11, Workflow: "deploy.yml", HeadSHA: "2222222222222222222222222222222222222222"},
		{ID: 13, Workflow: "other.yml", HeadSHA: sha1},
		{ID: 14, Workflow: "deploy.yml", Dispatch: true},
		{ID: 15, Workflow: "deploy.yml", Branch: "main", Status: "in_progress"},
	})
	rs, err := actionsOf(t, dir).WorkflowRuns("deploy.yml", "main", sha1)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, r := range rs {
		ids = append(ids, r.ID)
	}
	if len(ids) != 3 || ids[0] != 15 || ids[1] != 12 || ids[2] != 10 {
		t.Fatalf("runs %v, want 15 12 10", ids)
	}
	if r := rs[0]; r.HeadSHA != sha1 || r.Status != "in_progress" || r.Conclusion != "" {
		t.Errorf("the run of any commit: %+v", r)
	}
	if r := rs[1]; r.Status != "completed" || r.Conclusion != "success" || r.URL != "https://github.com/octo-user/example-app/actions/runs/12" {
		t.Errorf("run 12: %+v", r)
	}
	if rs[2].Conclusion != "failure" || rs[2].Blocked {
		t.Errorf("run 10: %+v, want a plain failure", rs[2])
	}
}

// TestWorkflowRunAfter: a run with After is in progress until that read of its file, then completed.
func TestWorkflowRunAfter(t *testing.T) {
	dir := fixture(t)
	writeJSON(t, dir, "runs.json", []WorkflowRun{{ID: 20, Workflow: "deploy.yml", After: 2}})
	a := actionsOf(t, dir)
	for read, want := range []string{"in_progress", "completed"} {
		rs, err := a.WorkflowRuns("deploy.yml", "main", sha1)
		if err != nil || len(rs) != 1 || rs[0].Status != want {
			t.Fatalf("read %d: %+v %v, want %s", read+1, rs, err, want)
		}
	}
}

// TestFailedJobLogsAndBlocked: a failed run's failed jobs give their logs; a run whose job never started for
// the account's payments reads back blocked, with the annotation as its reason.
func TestFailedJobLogsAndBlocked(t *testing.T) {
	dir := fixture(t)
	writeJSON(t, dir, "runs.json", []WorkflowRun{
		{ID: 30, Workflow: "deploy.yml", Conclusion: "failure", Jobs: []Job{
			{ID: 301, Name: "build", Log: "built\n"},
			{ID: 302, Name: "deploy", Conclusion: "failure", Log: "step one\nError: config/staging.env is missing\n"},
		}},
		{ID: 31, Workflow: "blocked.yml", Conclusion: "failure", Jobs: []Job{{ID: 311, Name: "deploy", Blocked: payments}}},
	})
	a := actionsOf(t, dir)
	logs, err := a.FailedJobLogs(30, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || !strings.HasSuffix(logs["deploy"], "is missing\n") {
		t.Errorf("logs %q, want the tail of the failed job only", logs)
	}
	if len(logs["deploy"]) > 20 {
		t.Errorf("the log %q is longer than the 20 bytes asked", logs["deploy"])
	}
	rs, err := a.WorkflowRuns("blocked.yml", "main", sha1)
	if err != nil || len(rs) != 1 {
		t.Fatalf("%+v %v", rs, err)
	}
	if !rs[0].Blocked || !strings.HasPrefix(rs[0].BlockedReason, "The job was not started because recent account payments") {
		t.Errorf("run 31 %+v, want blocked", rs[0])
	}
	rs, _ = a.WorkflowRuns("deploy.yml", "main", sha1)
	if len(rs) != 1 || rs[0].Blocked {
		t.Errorf("run 30 %+v, want a failure that is not blocked: its jobs ran", rs)
	}
}

// TestDispatchAndWorkflowInfo: the workflow file is read from the remote's branch with its triggers; a dispatch
// is recorded and starts the run marked Dispatch for the branch's head; an unknown file is refused.
func TestDispatchAndWorkflowInfo(t *testing.T) {
	dir := fixture(t)
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	work := filepath.Join(root, "work")
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
			"GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(root, "init", "-q", "--bare", "-b", "main", remote)
	git(root, "init", "-q", "-b", "main", work)
	if err := os.MkdirAll(filepath.Join(work, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".github", "workflows", "deploy.yml"), []byte("on:\n  workflow_dispatch:\n  push:\n    branches: [release]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(work, "add", "-A")
	git(work, "commit", "-q", "-m", "workflow")
	git(work, "push", "-q", remote, "main")
	head := git(work, "rev-parse", "HEAD")
	t.Setenv(RemoteEnv, remote)
	writeJSON(t, dir, "runs.json", []WorkflowRun{{ID: 40, Workflow: "deploy.yml", Dispatch: true}})

	a := actionsOf(t, dir)
	push, dispatch, err := a.WorkflowInfo("deploy.yml", "main")
	if err != nil || push || !dispatch {
		t.Fatalf("WorkflowInfo = %v %v %v, want no push on main and workflow_dispatch", push, dispatch, err)
	}
	if _, _, err := a.WorkflowInfo("missing.yml", "main"); err == nil {
		t.Error("a workflow file the branch lacks was read")
	}
	if rs, _ := a.WorkflowRuns("deploy.yml", "main", head); len(rs) != 0 {
		t.Fatalf("runs %+v before the dispatch, want none", rs)
	}
	if err := a.DispatchWorkflow("deploy.yml", "main"); err != nil {
		t.Fatal(err)
	}
	rs, err := a.WorkflowRuns("deploy.yml", "main", head)
	if err != nil || len(rs) != 1 || rs[0].ID != 40 || rs[0].HeadSHA != head {
		t.Fatalf("runs %+v %v after the dispatch, want run 40 of %s", rs, err, head)
	}
	if rs, _ := a.WorkflowRuns("deploy.yml", "main", sha1); len(rs) != 0 {
		t.Errorf("the dispatched run is listed for another commit: %+v", rs)
	}
	cs := changes(t, dir)
	if len(cs) != 1 || cs[0].Op != "dispatch" || cs[0].Title != "deploy.yml" || cs[0].Base != "main" {
		t.Errorf("changes %+v, want one dispatch of deploy.yml on main", cs)
	}
	if err := a.DispatchWorkflow("other.yml", "main"); err == nil {
		t.Error("a dispatch of a workflow fakegh does not know succeeded")
	}
}
