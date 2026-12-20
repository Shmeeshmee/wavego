package main

import (
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/forge"
)

// TestRequestedReviewersAndCopilotLater: the requested reviewers are served; Copilot's review and its comment
// appear on the third read, and Copilot is no longer requested from then on.
func TestRequestedReviewersAndCopilotLater(t *testing.T) {
	dir := fixture(t)
	writeJSON(t, dir, prFile(5), PR{Number: 5, Title: "Add c", Author: "octo-user", Head: "feat/demo-c", Base: "main",
		HeadSHA: "c5", PushedAt: t0, Requested: []string{"octo-reviewer", "Copilot"},
		Copilot: &CopilotLater{After: 3, Review: Review{Body: "Copilot reviewed 1 file"},
			Comments: []Comment{{ID: 51, Thread: "T5", Path: "c.go", Line: 4, Body: "this can be nil"}}}})
	f := forge.New(t.TempDir(), inProcess{dir})
	for read := 1; read <= 2; read++ {
		got, err := f.RequestedReviewers(5)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, []string{"octo-reviewer", "Copilot"}) {
			t.Fatalf("read %d: requested %v", read, got)
		}
		if rv, _ := f.Reviews(5); len(rv) != 0 {
			t.Fatalf("read %d: reviews %+v before the third read", read, rv)
		}
	}
	got, err := f.RequestedReviewers(5)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"octo-reviewer"}) {
		t.Fatalf("third read: requested %v", got)
	}
	rv, err := f.Reviews(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(rv) != 1 || rv[0].Author != CopilotLogin || !rv[0].Bot || rv[0].Body != "Copilot reviewed 1 file" {
		t.Fatalf("reviews %+v", rv)
	}
	cs, err := f.Comments(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Author != CopilotLogin || !cs[0].Bot || cs[0].Body != "this can be nil" || cs[0].ThreadID == "" {
		t.Fatalf("comments %+v", cs)
	}
	if got, _ := f.RequestedReviewers(5); !reflect.DeepEqual(got, []string{"octo-reviewer"}) {
		t.Fatalf("fourth read: requested %v", got)
	}
	if rv, _ := f.Reviews(5); len(rv) != 1 {
		t.Fatalf("the review was added twice: %+v", rv)
	}
}

// TestRequestedReviewersNone: a pull request without requested reviewers answers an empty list.
func TestRequestedReviewersNone(t *testing.T) {
	dir := fixture(t)
	f := forge.New(t.TempDir(), inProcess{dir})
	got, err := f.RequestedReviewers(1)
	if err != nil || len(got) != 0 {
		t.Fatalf("requested %v, %v", got, err)
	}
}
