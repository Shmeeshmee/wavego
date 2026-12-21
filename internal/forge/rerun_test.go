package forge

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestRerunFailed shows one `gh run rerun <id> --failed` per distinct run: two failing checks of one run
// re-run it once, an empty id is skipped, and no ids makes no call.
func TestRerunFailed(t *testing.T) {
	r, f := fake()
	if err := f.RerunFailed(nil); err != nil || len(r.Calls()) != 0 {
		t.Fatalf("no ids: %v, calls %q", err, r.Lines())
	}
	if err := f.RerunFailed([]string{"111", "222", "111", ""}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Lines(), "|"); got != "gh run rerun 111 --failed|gh run rerun 222 --failed" {
		t.Errorf("calls %q", got)
	}
	if got := strings.Join(argsOf(t, r, "gh run rerun 111"), " "); got != "run rerun 111 --failed" {
		t.Errorf("args %q", got)
	}
	noForce(t, r)
}

// TestRerunFailedError shows a refusal names the run and carries gh's message, and the other runs still go.
func TestRerunFailedError(t *testing.T) {
	r, f := fake()
	r.On("gh run rerun 111", core.Response{Stderr: "run 111 cannot be rerun; it is still in progress\n", Exit: 1})
	err := f.RerunFailed([]string{"111", "222"})
	if err == nil || !strings.Contains(err.Error(), "re-running the failed jobs of run 111") ||
		!strings.Contains(err.Error(), "still in progress") || !strings.Contains(err.Error(), "gh run rerun") {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), "run 222") {
		t.Errorf("run 222 should have gone: %v", err)
	}
	argsOf(t, r, "gh run rerun 222")
}

const checkRunsPage1 = `{"total_count":3,"check_runs":[
{"id":10,"name":"test","status":"completed","conclusion":"failure","started_at":"2026-12-20T10:00:00Z",
 "html_url":"https://github.com/octo-org/example-app/actions/runs/500/job/10","details_url":"https://github.com/octo-org/example-app/actions/runs/500/job/10"},
{"id":11,"name":"lint","status":"completed","conclusion":"success","started_at":"2026-12-20T10:00:00Z",
 "html_url":"https://github.com/octo-org/example-app/actions/runs/500/job/11"}]}
`

const checkRunsPage2 = `{"total_count":3,"check_runs":[
{"id":20,"name":"test","status":"completed","conclusion":"success","started_at":"2026-12-20T11:00:00Z",
 "html_url":"https://github.com/octo-org/example-app/actions/runs/600/job/20"},
{"id":21,"name":"build","status":"in_progress","conclusion":null,"started_at":"2026-12-20T11:00:00Z",
 "html_url":"https://github.com/octo-org/example-app/runs/21","details_url":"https://ci.example.com/build/21"},
{"id":5,"name":"lint","status":"completed","conclusion":"failure","started_at":"2026-12-20T09:00:00Z",
 "html_url":"https://github.com/octo-org/example-app/actions/runs/400/job/5"},
{"id":30,"name":"e2e","status":"completed","conclusion":"cancelled","started_at":"2026-12-20T11:00:00Z",
 "html_url":"https://github.com/octo-org/example-app/actions/runs/700/job/30"},
{"id":31,"name":"e2e","status":"completed","conclusion":"timed_out","started_at":"2026-12-20T11:00:00Z",
 "html_url":"https://github.com/octo-org/example-app/actions/runs/701/job/31"}]}
`

// TestBaseChecks shows the paginated call, the latest run per name kept (by start, then by id), the state
// mapped through checkState, a run not completed pending, and the run id read from the link.
func TestBaseChecks(t *testing.T) {
	r, f := fake()
	r.On("gh api --paginate repos/{owner}/{repo}/commits/abc123/check-runs", ok(checkRunsPage1+checkRunsPage2))
	got, err := f.BaseChecks("abc123")
	if err != nil {
		t.Fatal(err)
	}
	args := argsOf(t, r, "gh api --paginate")
	if strings.Join(args, " ") != "api --paginate repos/{owner}/{repo}/commits/abc123/check-runs?per_page=100" {
		t.Errorf("args %q", args)
	}
	want := []core.Check{
		{Name: "test", State: core.CheckPass, RunID: "600"},
		{Name: "lint", State: core.CheckPass, RunID: "500"},
		{Name: "build", State: core.CheckPending, RunID: ""},
		{Name: "e2e", State: core.CheckFail, RunID: "701"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("check %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	noForce(t, r)
}

// TestBaseChecksEmptyAndErrors shows no check runs is an empty list and a failure names the commit and the call.
func TestBaseChecksEmptyAndErrors(t *testing.T) {
	r, f := fake()
	r.On("gh api --paginate repos/{owner}/{repo}/commits/aaa/check-runs", ok(`{"total_count":0,"check_runs":[]}`))
	got, err := f.BaseChecks("aaa")
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty: %+v, %v", got, err)
	}
	r.On("gh api --paginate repos/{owner}/{repo}/commits/bbb/check-runs", core.Response{Stderr: "HTTP 422: No commit found for SHA: bbb\n", Exit: 1})
	_, err = f.BaseChecks("bbb")
	if err == nil || !strings.Contains(err.Error(), "checks of commit bbb") || !strings.Contains(err.Error(), "gh api --paginate") ||
		!strings.Contains(err.Error(), "No commit found") {
		t.Fatalf("err %v", err)
	}
	r.On("gh api --paginate repos/{owner}/{repo}/commits/ccc/check-runs", ok("not json"))
	if _, err := f.BaseChecks("ccc"); err == nil || !strings.Contains(err.Error(), "check-runs") {
		t.Fatalf("bad json: %v", err)
	}
	if _, err := f.BaseChecks(""); err == nil {
		t.Fatal("no sha: want an error")
	}
}

// TestBehindMergeState shows BEHIND read from gh pr view, with the base head, and no compare made.
func TestBehindMergeState(t *testing.T) {
	r, f := fake()
	r.On("gh pr view 8", ok(`{"mergeStateStatus":"BEHIND","baseRefOid":"base111","headRefOid":"head222"}`))
	behind, base, err := f.Behind(8)
	if err != nil || !behind || base != "base111" {
		t.Fatalf("Behind = %v, %q, %v", behind, base, err)
	}
	if got := strings.Join(argsOf(t, r, "gh pr view"), " "); got != "pr view 8 --json mergeStateStatus,baseRefOid,headRefOid" {
		t.Errorf("args %q", got)
	}
	for _, l := range r.Lines() {
		if strings.Contains(l, "compare") {
			t.Errorf("compare made: %q", l)
		}
	}
}

// TestBehindCompare shows the ancestry check: behind_by above zero is behind, zero is not.
func TestBehindCompare(t *testing.T) {
	r, f := fake()
	r.On("gh pr view 8", ok(`{"mergeStateStatus":"BLOCKED","baseRefOid":"base111","headRefOid":"head222"}`))
	r.On("gh api repos/{owner}/{repo}/compare/base111...head222", ok("3\n"))
	behind, base, err := f.Behind(8)
	if err != nil || !behind || base != "base111" {
		t.Fatalf("Behind = %v, %q, %v", behind, base, err)
	}
	if got := strings.Join(argsOf(t, r, "gh api"), " "); got != "api repos/{owner}/{repo}/compare/base111...head222 --jq .behind_by" {
		t.Errorf("args %q", got)
	}
	r.On("gh api repos/{owner}/{repo}/compare/base111...head222", ok("0\n"))
	behind, base, err = f.Behind(8)
	if err != nil || behind || base != "base111" {
		t.Fatalf("up to date: Behind = %v, %q, %v", behind, base, err)
	}
	noForce(t, r)
}

// TestBehindErrors shows each failing call wrapped with the pull request and gh's message.
func TestBehindErrors(t *testing.T) {
	r, f := fake()
	r.On("gh pr view 9", core.Response{Stderr: "no pull requests found\n", Exit: 1})
	_, _, err := f.Behind(9)
	if err == nil || !strings.Contains(err.Error(), "pull request #9 is behind") || !strings.Contains(err.Error(), "gh pr view") ||
		!strings.Contains(err.Error(), "no pull requests found") {
		t.Fatalf("view: %v", err)
	}
	r.On("gh pr view 10", ok(`{"mergeStateStatus":"CLEAN","baseRefOid":"b1","headRefOid":"h1"}`))
	r.On("gh api repos/{owner}/{repo}/compare/b1...h1", core.Response{Stderr: "HTTP 404: Not Found\n", Exit: 1})
	_, _, err = f.Behind(10)
	if err == nil || !strings.Contains(err.Error(), "comparing pull request #10 with its base b1") ||
		!strings.Contains(err.Error(), "gh api") || !strings.Contains(err.Error(), "Not Found") {
		t.Fatalf("compare: %v", err)
	}
	r.On("gh pr view 11", ok(`{"mergeStateStatus":"CLEAN","baseRefOid":"","headRefOid":"h1"}`))
	if _, _, err := f.Behind(11); err == nil || !strings.Contains(err.Error(), "no base commit") {
		t.Fatalf("no base: %v", err)
	}
	r.On("gh pr view 12", ok(`not json`))
	if _, _, err := f.Behind(12); err == nil || !strings.Contains(err.Error(), "pull request #12") {
		t.Fatalf("bad json: %v", err)
	}
}
