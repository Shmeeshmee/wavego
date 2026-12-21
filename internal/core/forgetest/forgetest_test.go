package forgetest

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestFakeReturnsWhatWasPutInAndRecordsCalls(t *testing.T) {
	f := New("octo-user")
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	pr3 := core.PullRequest{Number: 3, Author: "octo-user", Head: "feat/demo", Base: "main", Mergeable: core.MergeableYes}
	pr4 := core.PullRequest{Number: 4, Author: "someone-else", Head: "feat/other", Base: "main", Mergeable: core.MergeableConflict}
	rev := []core.Review{{Author: "octo-user", State: core.ReviewApproved, At: at}}
	com := []core.Comment{{ID: "c1", ThreadID: "t1", Author: "octo-user", Path: "a.go", Line: 3, Body: "rename"}}
	chk := []core.Check{{Name: "test", State: core.CheckFail, RunID: "r1"}}
	f.Add(pr3, rev, com, chk)
	f.Add(pr4, nil, nil, nil)
	f.Logs["r1"] = "0123456789"
	f.Pushes[3] = at

	if me, err := f.Me(); me != "octo-user" || err != nil {
		t.Fatalf("Me: %q %v", me, err)
	}
	if prs, _ := f.Open("octo-user"); !reflect.DeepEqual(prs, []core.PullRequest{pr3}) {
		t.Fatalf("Open(author): %+v", prs)
	}
	if prs, _ := f.Open(""); len(prs) != 2 || prs[0].Number != 3 || prs[1].Number != 4 {
		t.Fatalf("Open: %+v", prs)
	}
	if got, err := f.Get(3); !reflect.DeepEqual(got, pr3) || err != nil {
		t.Fatalf("Get: %+v %v", got, err)
	}
	if _, err := f.Get(9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(9): %v", err)
	}
	if got, _ := f.Reviews(3); !reflect.DeepEqual(got, rev) {
		t.Fatalf("Reviews: %+v", got)
	}
	if got, _ := f.Comments(3); !reflect.DeepEqual(got, com) {
		t.Fatalf("Comments: %+v", got)
	}
	if got, _ := f.Checks(3); !reflect.DeepEqual(got, chk) {
		t.Fatalf("Checks: %+v", got)
	}
	if got, _ := f.FailedLog(chk[0], 4); got != "6789" {
		t.Fatalf("FailedLog: %q", got)
	}
	if got, _ := f.LastPush(3); !got.Equal(at) {
		t.Fatalf("LastPush: %v", got)
	}
	if err := f.Reply(3, com[0], "done"); err != nil {
		t.Fatal(err)
	}
	if err := f.Resolve("t1"); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.Comments(3); !got[0].Resolved {
		t.Fatal("Resolve did not mark the thread")
	}
	if err := f.RequestReview(3, "octo-user"); err != nil {
		t.Fatal(err)
	}
	if err := f.UpdateBranch(4); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateBranch(4): %v", err)
	}
	if err := f.UpdateBranch(3); err != nil {
		t.Fatal(err)
	}
	if err := f.Merge(3, "squash", true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get(3); !errors.Is(err, ErrNotFound) {
		t.Fatal("a merged pull request is still open")
	}

	wantCalls := []string{
		"Me()", "Open(octo-user)", "Open()", "Get(3)", "Get(9)", "Reviews(3)", "Comments(3)", "Checks(3)",
		"FailedLog(test, 4)", "LastPush(3)", "Reply(3, c1, done)", "Resolve(t1)", "Comments(3)",
		"RequestReview(3, octo-user)", "UpdateBranch(4)", "UpdateBranch(3)", "Merge(3, squash, true)", "Get(3)",
	}
	if got := f.CallLog(); !reflect.DeepEqual(got, wantCalls) {
		t.Fatalf("calls:\n%q\nwant\n%q", got, wantCalls)
	}
	if len(f.Replies) != 1 || f.Replies[0].Body != "done" || f.Replies[0].Comment.ID != "c1" {
		t.Errorf("replies: %+v", f.Replies)
	}
	if !reflect.DeepEqual(f.Resolved, []string{"t1"}) || !reflect.DeepEqual(f.Requested[3], []string{"octo-user"}) ||
		!reflect.DeepEqual(f.Updated, []int{3}) || !reflect.DeepEqual(f.Merged, []Merge{{3, "squash", true}}) {
		t.Errorf("state: %+v %+v %+v %+v", f.Resolved, f.Requested, f.Updated, f.Merged)
	}
}

func TestFakeErrors(t *testing.T) {
	f := &Fake{} // the zero value works too
	f.Add(core.PullRequest{Number: 5}, nil, nil, nil)
	f.Add(core.PullRequest{Number: 6}, nil, nil, nil)
	boom, pick := errors.New("boom"), errors.New("only 6")
	f.Errs = map[string]error{"Merge": boom, "Merge 6": pick}
	if err := f.Merge(5, "squash", false); !errors.Is(err, boom) {
		t.Fatalf("Merge(5): %v", err)
	}
	if err := f.Merge(6, "squash", false); !errors.Is(err, pick) {
		t.Fatalf("Merge(6): %v", err)
	}
	if len(f.Merged) != 0 || len(f.PRs) != 2 || len(f.Calls) != 2 {
		t.Fatalf("a failed merge changed the state: %+v", f)
	}
}

func TestFakeSetBase(t *testing.T) {
	f := New("octo-user")
	f.Add(core.PullRequest{Number: 4, Head: "wt/demo/2.1", Base: "wt/demo/1.1"}, nil, nil, nil)
	if err := f.SetBase(4, "main"); err != nil {
		t.Fatal(err)
	}
	if pr, _ := f.Get(4); pr.Base != "main" {
		t.Fatalf("base %q, want main", pr.Base)
	}
	if !reflect.DeepEqual(f.Retargets, []Retarget{{Number: 4, From: "wt/demo/1.1", To: "main"}}) {
		t.Fatalf("retargets %+v", f.Retargets)
	}
	if log := f.CallLog(); len(log) == 0 || log[0] != "SetBase(4, main)" {
		t.Fatalf("calls %v", log)
	}
	if err := f.SetBase(9, "main"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetBase(9): %v", err)
	}
	f.Errs["SetBase 4"] = errors.New("refused")
	if err := f.SetBase(4, "feat/demo"); err == nil || f.PRs[4].Base != "main" {
		t.Fatalf("an error must leave the base: %v %q", err, f.PRs[4].Base)
	}
}

// PRFiles and MarkViewed (v2.22): the fake lists what was put in and marks the paths it is given.
func TestFakeFilesAndMarks(t *testing.T) {
	f := New("octo-user")
	f.FilesOf = map[int][]core.PRFile{5: {{Path: "a.go"}, {Path: "a_test.go"}, {Path: "README.md", Viewed: true}}}
	files, err := f.PRFiles(5)
	if err != nil || len(files) != 3 || files[2].Viewed != true || files[1].Viewed {
		t.Fatalf("PRFiles: %+v %v", files, err)
	}
	n, err := f.MarkViewed(5, []string{"a_test.go"})
	if n != 1 || err != nil {
		t.Fatalf("MarkViewed: %d %v", n, err)
	}
	if files, _ = f.PRFiles(5); !files[1].Viewed || files[0].Viewed {
		t.Fatalf("after: %+v", files)
	}
	if !reflect.DeepEqual(f.Viewed, map[int][]string{5: {"a_test.go"}}) {
		t.Fatalf("Viewed %v", f.Viewed)
	}
	f.Errs["MarkViewed 5"] = errors.New("boom")
	if _, err := f.MarkViewed(5, []string{"a.go"}); err == nil {
		t.Fatal("no error")
	}
	if got := f.CallLog(); !reflect.DeepEqual(got, []string{"PRFiles(5)", "MarkViewed(5, a_test.go)", "PRFiles(5)", "MarkViewed(5, a.go)"}) {
		t.Fatalf("calls %v", got)
	}
}

// TestFakeV225: RerunFailed records and calls OnRerun outside the lock; BaseChecks by commit; Behind from
// BehindOf.
func TestFakeV225(t *testing.T) {
	f := New("octo-user")
	f.Add(core.PullRequest{Number: 7, Head: "wt/a", Base: "main"}, nil, nil, []core.Check{{Name: "test", State: core.CheckFail, RunID: "11"}})
	f.OnRerun = func(ids []string) {
		f.Lock()
		f.ChecksOf[7] = []core.Check{{Name: "test", State: core.CheckPass, RunID: "11"}}
		f.Unlock()
	}
	if err := f.RerunFailed([]string{"11", "12"}); err != nil {
		t.Fatal(err)
	}
	if cs, _ := f.Checks(7); cs[0].State != core.CheckPass {
		t.Fatalf("OnRerun did not run: %+v", cs)
	}
	if !reflect.DeepEqual(f.Reruns, [][]string{{"11", "12"}}) {
		t.Fatalf("Reruns %v", f.Reruns)
	}
	f.BaseChecksOf = map[string][]core.Check{"abc": {{Name: "test", State: core.CheckFail}}}
	if cs, err := f.BaseChecks("abc"); err != nil || len(cs) != 1 || cs[0].State != core.CheckFail {
		t.Fatalf("BaseChecks: %+v %v", cs, err)
	}
	if cs, err := f.BaseChecks("def"); err != nil || len(cs) != 0 {
		t.Fatalf("BaseChecks of an unknown commit: %+v %v", cs, err)
	}
	if behind, head, err := f.Behind(7); behind || head != "" || err != nil {
		t.Fatalf("Behind: %v %q %v", behind, head, err)
	}
	f.BehindOf = map[int]string{7: "abc"}
	if behind, head, err := f.Behind(7); !behind || head != "abc" || err != nil {
		t.Fatalf("Behind: %v %q %v", behind, head, err)
	}
	if _, _, err := f.Behind(99); err == nil {
		t.Fatal("Behind of an unknown pull request")
	}
	f.Errs["RerunFailed"] = errors.New("boom")
	if err := f.RerunFailed([]string{"11"}); err == nil || len(f.Reruns) != 1 {
		t.Fatalf("RerunFailed error: %v %v", err, f.Reruns)
	}
}
