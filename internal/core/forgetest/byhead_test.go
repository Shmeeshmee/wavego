package forgetest

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestFakeByHead: ByHead finds an open pull request, a merged one (also after Merge) and reports none.
func TestFakeByHead(t *testing.T) {
	f := New("octo-user")
	f.Add(core.PullRequest{Number: 2, Head: "feat/demo", Base: "main", State: core.PRStateMerged, MergedInto: "main"}, nil, nil, nil)
	f.Add(core.PullRequest{Number: 5, Head: "wt/demo/1.1", Base: "feat/demo"}, nil, nil, nil)

	if pr, found, err := f.ByHead("wt/demo/1.1"); err != nil || !found || pr.Number != 5 || pr.State != core.PRStateOpen {
		t.Fatalf("open: %+v %v %v", pr, found, err)
	}
	if pr, found, err := f.ByHead("feat/demo"); err != nil || !found || pr.Number != 2 || pr.State != core.PRStateMerged || pr.MergedInto != "main" {
		t.Fatalf("merged: %+v %v %v", pr, found, err)
	}
	if prs, _ := f.Open(""); len(prs) != 1 || prs[0].Number != 5 {
		t.Fatalf("Open must not list the merged one: %+v", prs)
	}
	if pr, found, err := f.ByHead("feat/other"); err != nil || found || pr.Number != 0 {
		t.Fatalf("none: %+v %v %v", pr, found, err)
	}

	if err := f.Merge(5, "squash", true); err != nil {
		t.Fatal(err)
	}
	if pr, found, _ := f.ByHead("wt/demo/1.1"); !found || pr.State != core.PRStateMerged || pr.MergedInto != "feat/demo" {
		t.Fatalf("after Merge: %+v %v", pr, found)
	}
	f.Add(core.PullRequest{Number: 7, Head: "wt/demo/1.1", Base: "feat/demo", State: core.PRStateOpen}, nil, nil, nil)
	if pr, _, _ := f.ByHead("wt/demo/1.1"); pr.Number != 7 {
		t.Fatalf("the newest must win: %+v", pr)
	}
	if pr, err := f.Get(7); err != nil || pr.State != core.PRStateOpen {
		t.Fatalf("Get gives the state that was put in: %+v %v", pr, err)
	}
	if _, err := f.Get(5); err == nil {
		t.Fatal("Get must not find a merged pull request")
	}
	if got := f.CallLog(); got[0] != "ByHead(wt/demo/1.1)" {
		t.Fatalf("calls %v", got)
	}
}
