package forge

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Recorded answers of gh for a pull request whose checks GitHub could not start.
const blockedChecksJSON = `[
{"bucket":"fail","link":"https://github.com/octo-org/example-app/actions/runs/900/job/901","name":"build","state":"FAILURE"},
{"bucket":"fail","link":"https://github.com/octo-org/example-app/actions/runs/900/job/902","name":"test","state":"FAILURE"},
{"bucket":"pass","link":"https://github.com/octo-org/example-app/actions/runs/910/job/911","name":"lint","state":"SUCCESS"},
{"bucket":"pending","link":"https://github.com/octo-org/example-app/actions/runs/920/job/921","name":"e2e","state":"IN_PROGRESS"},
{"bucket":"fail","link":"https://ci.example.com/build/9","name":"external","state":"FAILURE"}]`

const paymentsAnnotation = `[{"path":".github","start_line":1,"end_line":1,"annotation_level":"failure",` +
	`"title":"","message":"The job was not started because recent account payments have failed or your spending ` +
	`limit needs to be increased. Please check the 'Billing & plans' section in your settings","raw_details":null}]`

const noStepsJob = `{"id":901,"run_id":900,"status":"completed","conclusion":"failure","steps":[]}`

const ranStepsJob = `{"id":902,"run_id":900,"status":"completed","conclusion":"failure","steps":[
{"name":"Set up job","status":"completed","conclusion":"success","number":1},
{"name":"Run make test","status":"completed","conclusion":"failure","number":2}]}`

func annotation(msg string) string {
	return `[{"path":".github","annotation_level":"failure","title":"","message":"` + msg + `"}]`
}

func calls(r *core.FakeRunner, prefix string) int {
	n := 0
	for _, l := range r.Lines() {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func TestChecksBlockedNeverStarted(t *testing.T) {
	r, f := fake()
	r.On("gh pr checks 12", core.Response{Stdout: blockedChecksJSON, Exit: 1})
	r.On("gh api repos/{owner}/{repo}/check-runs/901/annotations", ok(paymentsAnnotation))
	r.On("gh api repos/{owner}/{repo}/actions/jobs/901", ok(noStepsJob))
	// The test job ran its steps and failed; its log talks about billing and so does an annotation.
	r.On("gh api repos/{owner}/{repo}/check-runs/902/annotations", ok(annotation("billing_test.go:12: want 3 invoices")))
	r.On("gh api repos/{owner}/{repo}/actions/jobs/902", ok(ranStepsJob))
	r.On("gh run view 900 --log-failed", ok("test\tRun make test\tFAIL TestBilling: spending limit not applied\n"))
	got, err := f.Checks(12)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("Checks = %+v", got)
	}
	b := got[0]
	if b.Name != "build" || b.State != core.CheckFail || !b.Blocked || !strings.HasPrefix(b.BlockedReason, "The job was not started") {
		t.Errorf("build = %+v, want blocked with the forge's words", b)
	}
	if n := utf8.RuneCountInString(b.BlockedReason); n > 200 {
		t.Errorf("reason is %d characters, want at most 200", n)
	}
	if got[1].Blocked || got[1].BlockedReason != "" || got[1].State != core.CheckFail {
		t.Errorf("a check that ran steps and failed = %+v, want a plain failure", got[1])
	}
	want := []core.Check{
		{Name: "lint", State: core.CheckPass, RunID: "910"},
		{Name: "e2e", State: core.CheckPending, RunID: "920"},
		{Name: "external", State: core.CheckFail},
	}
	for i, w := range want {
		if got[i+2] != w {
			t.Errorf("check %d = %+v, want %+v", i+2, got[i+2], w)
		}
	}
	// Annotations are read only for the failed Actions checks, once each; the log is never read.
	for _, job := range []string{"901", "902"} {
		if n := calls(r, "gh api repos/{owner}/{repo}/check-runs/"+job+"/annotations"); n != 1 {
			t.Errorf("annotations of job %s read %d times, want 1", job, n)
		}
	}
	for _, job := range []string{"911", "921"} {
		if n := calls(r, "gh api repos/{owner}/{repo}/check-runs/"+job); n != 0 {
			t.Errorf("annotations of the not-failed job %s read %d times", job, n)
		}
	}
	if n := calls(r, "gh run view"); n != 0 {
		t.Errorf("Checks read a log: %q", r.Lines())
	}
	if n := len(r.Lines()); n != 5 {
		t.Errorf("%d gh calls, want 5 (checks, two annotations, two jobs): %q", n, r.Lines())
	}
	noForce(t, r)
}

func TestChecksBlockedEachPhrase(t *testing.T) {
	for _, p := range BlockedPhrases {
		r, f := fake()
		r.On("gh pr checks 3", core.Response{Stdout: blockedChecksJSON[:strings.Index(blockedChecksJSON, "},")+1] + "]", Exit: 1})
		msg := "The job was not started: " + strings.ToUpper(p[:1]) + p[1:] + "."
		r.On("gh api repos/{owner}/{repo}/check-runs/901/annotations", ok(annotation(msg)))
		r.On("gh api repos/{owner}/{repo}/actions/jobs/901", ok(noStepsJob))
		got, err := f.Checks(3)
		if err != nil || len(got) != 1 {
			t.Fatalf("%q: Checks = %+v, %v", p, got, err)
		}
		if !got[0].Blocked || got[0].BlockedReason != msg || got[0].State != core.CheckFail {
			t.Errorf("%q: check = %+v, want blocked with reason %q", p, got[0], msg)
		}
	}
}

func TestChecksNotBlockedUnrecognisedReason(t *testing.T) {
	r, f := fake()
	r.On("gh pr checks 3", core.Response{Stdout: blockedChecksJSON[:strings.Index(blockedChecksJSON, "},")+1] + "]", Exit: 1})
	r.On("gh api repos/{owner}/{repo}/check-runs/901/annotations",
		ok(annotation("The job was not started because the workflow file is invalid.")))
	r.On("gh api repos/{owner}/{repo}/actions/jobs/901", ok(noStepsJob))
	got, err := f.Checks(3)
	if err != nil || len(got) != 1 {
		t.Fatalf("Checks = %+v, %v", got, err)
	}
	if got[0].Blocked || got[0].BlockedReason != "" || got[0].State != core.CheckFail {
		t.Errorf("check = %+v, want a plain failure", got[0])
	}
	if n := calls(r, "gh api repos/{owner}/{repo}/actions/jobs"); n != 0 {
		t.Errorf("the job was read with no recognised reason: %q", r.Lines())
	}
}

func TestChecksNotBlockedWhenAnnotationsUnreadable(t *testing.T) {
	r, f := fake()
	r.On("gh pr checks 3", core.Response{Stdout: blockedChecksJSON[:strings.Index(blockedChecksJSON, "},")+1] + "]", Exit: 1})
	r.On("gh api repos/{owner}/{repo}/check-runs/901/annotations", core.Response{Stderr: "HTTP 404: Not Found", Exit: 1})
	got, err := f.Checks(3)
	if err != nil || len(got) != 1 || got[0].Blocked || got[0].State != core.CheckFail {
		t.Errorf("Checks = %+v, %v; want a plain failure and no error", got, err)
	}
	// A recognised reason but the job cannot be read: not blocked either.
	r.On("gh api repos/{owner}/{repo}/check-runs/901/annotations", ok(paymentsAnnotation))
	r.On("gh api repos/{owner}/{repo}/actions/jobs/901", core.Response{Stderr: "HTTP 500", Exit: 1})
	got, err = f.Checks(3)
	if err != nil || len(got) != 1 || got[0].Blocked {
		t.Errorf("Checks = %+v, %v; want a plain failure", got, err)
	}
}

func TestCutReason(t *testing.T) {
	long := strings.Repeat("spending limit é ", 30)
	got := cutReason(long)
	if n := utf8.RuneCountInString(got); n != 200 || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Errorf("cut to %d characters: %q", n, got)
	}
	if got := cutReason("  billing\n  failed  "); got != "billing failed" {
		t.Errorf("short reason = %q", got)
	}
}

func TestComment(t *testing.T) {
	r, f := fake()
	body := "Merged on local checks. CI could not start: \"spending limit\".\nPassed locally on 0123abcd:\n- make check\n$(rm -rf /) `x` 'y'"
	if err := f.Comment(12, body); err != nil {
		t.Fatal(err)
	}
	args := argsOf(t, r, "gh pr comment 12")
	want := []string{"pr", "comment", "12", "--body=" + body}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("args %q\nwant %q", args, want)
	}
	if err := f.Comment(12, "-starts with a dash"); err != nil {
		t.Fatal(err)
	}
	if err := f.Comment(12, " \n"); err == nil {
		t.Error("an empty comment was posted")
	}
	r.On("gh pr comment 13", core.Response{Stderr: "GraphQL: Could not resolve to a PullRequest", Exit: 1})
	if err := f.Comment(13, "hello"); err == nil || !strings.Contains(err.Error(), "Could not resolve") {
		t.Errorf("a refused comment: %v", err)
	}
	noForce(t, r)
}
