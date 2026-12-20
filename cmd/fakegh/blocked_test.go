package main

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

const payments = "The job was not started because recent account payments have failed or your spending limit needs to be increased. Please check the 'Billing & plans' section in your settings"

// TestBlockedChecksRoundTrip: a check fakegh is told never started reads back blocked through internal/forge;
// one that ran and failed, one with an unknown reason, a pending and a passed one do not.
func TestBlockedChecksRoundTrip(t *testing.T) {
	dir := t.TempDir()
	writeJSON(t, dir, "user.json", User{Login: "octo-user"})
	writeJSON(t, dir, "repo.json", Repo{NameWithOwner: "octo-user/example-app"})
	writeJSON(t, dir, prFile(5), PR{Number: 5, Title: "Add c", Author: "octo-user", Head: "feat/demo", Base: "main", PushedAt: t0,
		Checks: []Check{
			{Name: "build", RunID: "90", Job: "91", Blocked: payments},
			{Name: "test", State: "fail", RunID: "90", Job: "92", Annotations: []string{"billing_test.go:3: spending limit not applied"}},
			{Name: "docs", RunID: "93", Blocked: "The job was not started because the workflow file is invalid."},
			{Name: "e2e", State: "pending", RunID: "94"},
			{Name: "lint", State: "pass", RunID: "95"},
		},
		Logs: map[string]string{"90": "test\tRun make test\tbilling is broken\n"},
	})
	f := forge.New(t.TempDir(), inProcess{dir})
	got, err := f.Checks(5)
	if err != nil || len(got) != 5 {
		t.Fatalf("Checks = %+v, %v", got, err)
	}
	if b := got[0]; b.State != core.CheckFail || !b.Blocked || !strings.HasPrefix(b.BlockedReason, "The job was not started because recent") ||
		len([]rune(b.BlockedReason)) > 200 {
		t.Errorf("build = %+v, want blocked", b)
	}
	for _, c := range got[1:] {
		if c.Blocked || c.BlockedReason != "" {
			t.Errorf("%s = %+v, want not blocked", c.Name, c)
		}
	}
	if got[1].State != core.CheckFail || got[2].State != core.CheckFail || got[3].State != core.CheckPending || got[4].State != core.CheckPass {
		t.Errorf("states = %+v", got)
	}
	if changes(t, dir) != nil {
		t.Error("reading the checks changed something")
	}
}

// TestCommentRoundTrip: Comment reaches fakegh with its body intact and is recorded as a comment.
func TestCommentRoundTrip(t *testing.T) {
	dir := fixture(t)
	f := forge.New(t.TempDir(), inProcess{dir})
	body := "Merged on local checks. CI could not start: \"spending limit\".\nPassed locally on abc:\n- make check 'all'"
	if err := f.Comment(1, body); err != nil {
		t.Fatal(err)
	}
	if err := f.Comment(9, "hello"); err == nil {
		t.Error("a comment on a pull request that does not exist succeeded")
	}
	got := changes(t, dir)
	if len(got) != 1 || got[0] != (Change{Op: "comment", Number: 1, Body: body}) {
		t.Errorf("changes = %+v", got)
	}
}
