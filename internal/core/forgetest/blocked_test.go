package forgetest

import (
	"errors"
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestFakeBlocksChecks: Block marks a check the fake has, and adds one it has not, as failed and blocked.
func TestFakeBlocksChecks(t *testing.T) {
	f := New("octo-user")
	f.Add(core.PullRequest{Number: 3, Head: "feat/demo", Base: "main"}, nil, nil,
		[]core.Check{{Name: "test", State: core.CheckPending}, {Name: "lint", State: core.CheckPass}})
	f.Block(3, "test", "the account's spending limit was reached")
	f.Block(3, "build", "billing")
	got, err := f.Checks(3)
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Check{
		{Name: "test", State: core.CheckFail, Blocked: true, BlockedReason: "the account's spending limit was reached"},
		{Name: "lint", State: core.CheckPass},
		{Name: "build", State: core.CheckFail, Blocked: true, BlockedReason: "billing"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("checks %+v", got)
	}
}

// TestFakeRecordsComments: Comment records each post in order, refuses an unknown pull request, and fails
// when told to.
func TestFakeRecordsComments(t *testing.T) {
	f := New("octo-user")
	f.Add(core.PullRequest{Number: 3, Head: "feat/demo", Base: "main"}, nil, nil, nil)
	if err := f.Comment(3, "checks passed on this machine"); err != nil {
		t.Fatal(err)
	}
	if err := f.Comment(9, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Comment(9): %v", err)
	}
	f.Errs["Comment 3"] = errors.New("refused")
	if err := f.Comment(3, "again"); err == nil {
		t.Fatal("Errs ignored")
	}
	if want := []Posted{{Number: 3, Body: "checks passed on this machine"}}; !reflect.DeepEqual(f.Posted, want) {
		t.Fatalf("posted %+v", f.Posted)
	}
	if log := f.CallLog(); len(log) != 3 || log[0] != "Comment(3, checks passed on this machine)" {
		t.Fatalf("calls %q", log)
	}
}
