package forge

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const runSHA = "0123456789abcdef0123456789abcdef01234567"

const runsJSON = `{"total_count":3,"workflow_runs":[
{"id":31,"head_sha":"` + runSHA + `","status":"in_progress","conclusion":null,"html_url":"https://github.com/octo-org/example-app/actions/runs/31"},
{"id":30,"head_sha":"` + runSHA + `","status":"completed","conclusion":"success","html_url":"https://github.com/octo-org/example-app/actions/runs/30"},
{"id":29,"head_sha":"ffffffffffffffffffffffffffffffffffffffff","status":"completed","conclusion":"success","html_url":"u"}]}`

func asGH(f core.Forge) *gh { return f.(*gh) }

func TestWorkflowRunsBySHA(t *testing.T) {
	r, f := fake()
	r.On("gh api repos/{owner}/{repo}/actions/workflows/deploy-staging.yml/runs?", ok(runsJSON))
	runs, err := asGH(f).WorkflowRuns("deploy-staging.yml", "main", runSHA)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].ID != 31 || runs[0].Status != "in_progress" || runs[1].Conclusion != "success" ||
		runs[0].URL != "https://github.com/octo-org/example-app/actions/runs/31" || runs[0].HeadSHA != runSHA {
		t.Errorf("runs = %+v", runs)
	}
	line := r.Lines()[0]
	for _, want := range []string{"branch=main", "head_sha=" + runSHA} {
		if !strings.Contains(line, want) {
			t.Errorf("call %q lacks %q", line, want)
		}
	}
	// A successful run's jobs are not read.
	if n := calls(r, "gh api repos/{owner}/{repo}/actions/runs/"); n != 0 {
		t.Errorf("jobs read %d times", n)
	}
	if _, err := asGH(f).WorkflowRuns("../x.yml", "main", runSHA); err == nil {
		t.Error("a path as workflow file should fail")
	}
}

func TestWorkflowRunsEmptyAndError(t *testing.T) {
	r, f := fake()
	r.On("gh api", ok(`{"total_count":0,"workflow_runs":[]}`))
	runs, err := asGH(f).WorkflowRuns("deploy.yml", "main", runSHA)
	if err != nil || runs == nil || len(runs) != 0 {
		t.Errorf("runs = %v %v", runs, err)
	}
	r.On("gh api", core.Response{Exit: 1, Stderr: "HTTP 404: Not Found"})
	if _, err := asGH(f).WorkflowRuns("deploy.yml", "main", runSHA); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("err = %v", err)
	}
}

const failedRun = `{"workflow_runs":[{"id":40,"head_sha":"` + runSHA + `","status":"completed","conclusion":"failure","html_url":"https://github.com/octo-org/example-app/actions/runs/40"}]}`

func TestWorkflowRunsBlocked(t *testing.T) {
	r, f := fake()
	r.On("gh api repos/{owner}/{repo}/actions/workflows/", ok(failedRun))
	r.On("gh api repos/{owner}/{repo}/actions/runs/40/jobs", ok(`{"jobs":[{"id":401,"name":"deploy","status":"completed","conclusion":"failure","steps":[]}]}`))
	r.On("gh api repos/{owner}/{repo}/check-runs/401/annotations", ok(paymentsAnnotation))
	runs, err := asGH(f).WorkflowRuns("deploy.yml", "main", runSHA)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v %v", runs, err)
	}
	if !runs[0].Blocked || !strings.HasPrefix(runs[0].BlockedReason, "The job was not started") {
		t.Errorf("run = %+v, want blocked", runs[0])
	}
}

func TestWorkflowRunsFailureNotBlocked(t *testing.T) {
	for name, jobs := range map[string]string{
		"a step ran":        `{"jobs":[{"id":401,"name":"deploy","conclusion":"failure","steps":[{"status":"completed","conclusion":"failure"}]}]}`,
		"no reason":         `{"jobs":[{"id":402,"name":"deploy","conclusion":"failure","steps":[]}]}`,
		"jobs not readable": ``,
	} {
		t.Run(name, func(t *testing.T) {
			r, f := fake()
			r.On("gh api repos/{owner}/{repo}/actions/workflows/", ok(failedRun))
			if jobs == "" {
				r.On("gh api repos/{owner}/{repo}/actions/runs/40/jobs", core.Response{Exit: 1, Stderr: "boom"})
			} else {
				r.On("gh api repos/{owner}/{repo}/actions/runs/40/jobs", ok(jobs))
			}
			r.On("gh api repos/{owner}/{repo}/check-runs/401/annotations", ok(paymentsAnnotation))
			r.On("gh api repos/{owner}/{repo}/check-runs/402/annotations", ok(annotation("Process completed with exit code 1.")))
			runs, err := asGH(f).WorkflowRuns("deploy.yml", "main", runSHA)
			if err != nil || len(runs) != 1 || runs[0].Blocked || runs[0].Conclusion != "failure" {
				t.Errorf("runs = %+v %v", runs, err)
			}
		})
	}
}

func TestDispatchWorkflow(t *testing.T) {
	r, f := fake()
	if err := asGH(f).DispatchWorkflow("deploy-staging.yml", "main"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(argsOf(t, r, "gh workflow run"), " "); got != "workflow run deploy-staging.yml --ref main" {
		t.Errorf("args = %q", got)
	}
	r.On("gh workflow run", core.Response{Exit: 1, Stderr: "could not create workflow dispatch event: HTTP 422"})
	if err := asGH(f).DispatchWorkflow("deploy-staging.yml", "main"); err == nil || !strings.Contains(err.Error(), "422") {
		t.Errorf("err = %v", err)
	}
}

func contents(yaml string) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(yaml))
	// GitHub wraps the content every 60 characters.
	var parts []string
	for len(b64) > 60 {
		parts = append(parts, b64[:60])
		b64 = b64[60:]
	}
	parts = append(parts, b64)
	return `{"name":"deploy.yml","encoding":"base64","content":"` + strings.Join(parts, `\n`) + `"}`
}

func TestWorkflowInfo(t *testing.T) {
	r, f := fake()
	r.On("gh api repos/{owner}/{repo}/contents/.github/workflows/deploy.yml?ref=main",
		ok(contents("name: deploy\non:\n  push:\n    branches: [main]\n  workflow_dispatch:\njobs:\n  d:\n    runs-on: ubuntu-latest\n")))
	push, dispatch, err := asGH(f).WorkflowInfo("deploy.yml", "main")
	if err != nil || !push || !dispatch {
		t.Errorf("WorkflowInfo = %v %v %v", push, dispatch, err)
	}
	r.On("gh api", core.Response{Exit: 1, Stderr: "HTTP 404: Not Found"})
	if _, _, err := asGH(f).WorkflowInfo("deploy.yml", "main"); err == nil {
		t.Error("a missing file should fail")
	}
}

func TestWorkflowTriggers(t *testing.T) {
	cases := []struct {
		name, yaml     string
		push, dispatch bool
	}{
		{"scalar push", "on: push\n", true, false},
		{"flow list", "on: [push, workflow_dispatch]\n", true, true},
		{"flow map", "on: {workflow_dispatch: {}}\n", false, true},
		{"quoted on", "\"on\":\n  workflow_dispatch:\n", false, true},
		{"block list", "on:\n  - push\n  - workflow_dispatch\n", true, true},
		{"push other branch", "on:\n  push:\n    branches:\n      - develop\n", false, false},
		{"push this branch, block list", "on:\n  push:\n    branches:\n      - 'main'   # deploy\n      - release/*\n", true, false},
		{"push glob", "on:\n  push:\n    branches: ['ma*']\n", true, false},
		{"push negated", "on:\n  push:\n    branches: ['**', '!main']\n", false, false},
		{"push ignored", "on:\n  push:\n    branches-ignore: [main]\n", false, false},
		{"push ignore other", "on:\n  push:\n    branches-ignore: [dev]\n", true, false},
		{"push tags only", "on:\n  push:\n    tags: ['v*']\n", false, false},
		{"push with paths", "on:\n  push:\n    paths: ['src/**']\n  workflow_dispatch:\n    inputs:\n      x:\n        type: string\n", true, true},
		{"commented out", "on:\n  # workflow_dispatch:\n  pull_request:\n", false, false},
		{"no on", "name: x\njobs: {}\n", false, false},
		{"on after jobs", "jobs:\n  a:\n    on: push\non:\n  workflow_dispatch:\n", false, true},
	}
	for _, c := range cases {
		push, dispatch := workflowTriggers(c.yaml, "main")
		if push != c.push || dispatch != c.dispatch {
			t.Errorf("%s: push %v dispatch %v, want %v %v", c.name, push, dispatch, c.push, c.dispatch)
		}
	}
}

func TestFailedJobLogs(t *testing.T) {
	r, f := fake()
	r.On("gh api repos/{owner}/{repo}/actions/runs/40/jobs", ok(`{"jobs":[
{"id":1,"name":"build","conclusion":"success"},
{"id":2,"name":"deploy","conclusion":"failure"},
{"id":3,"name":"smoke","conclusion":"timed_out"}]}`))
	r.On("gh api repos/{owner}/{repo}/actions/jobs/2/logs", ok("line one\nline two\nline three\n"))
	r.On("gh api repos/{owner}/{repo}/actions/jobs/3/logs", ok("waited\n"))
	logs, err := asGH(f).FailedJobLogs(40, 16)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 || logs["deploy"] != "line three\n" || logs["smoke"] != "waited\n" {
		t.Errorf("logs = %q", logs)
	}
	if calls(r, "gh api repos/{owner}/{repo}/actions/jobs/1/logs") != 0 {
		t.Error("a successful job's log was read")
	}
}
