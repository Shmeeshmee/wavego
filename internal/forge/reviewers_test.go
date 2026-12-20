package forge

import (
	"reflect"
	"testing"
)

// TestRequestedReviewers: the users still requested, Copilot's bot among them; teams are no login.
func TestRequestedReviewers(t *testing.T) {
	r, f := fake()
	r.On("gh api repos/{owner}/{repo}/pulls/12/requested_reviewers", ok(`{"users":[{"login":"octo-user","type":"User"},
{"login":"Copilot","type":"Bot"}],"teams":[{"slug":"core"}]}`))
	got, err := f.RequestedReviewers(12)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"octo-user", "Copilot"}) {
		t.Fatalf("RequestedReviewers = %v", got)
	}
}

// TestRequestedReviewersNone: none requested is an empty list, not an error.
func TestRequestedReviewersNone(t *testing.T) {
	r, f := fake()
	r.On("gh api repos/{owner}/{repo}/pulls/3/requested_reviewers", ok(`{"users":[],"teams":[]}`))
	got, err := f.RequestedReviewers(3)
	if err != nil || len(got) != 0 {
		t.Fatalf("RequestedReviewers = %v, %v", got, err)
	}
}

// TestRequestedReviewersBadAnswer: an answer that is not JSON is an error.
func TestRequestedReviewersBadAnswer(t *testing.T) {
	r, f := fake()
	r.On("gh api repos/{owner}/{repo}/pulls/3/requested_reviewers", ok(`not json`))
	if _, err := f.RequestedReviewers(3); err == nil {
		t.Fatal("no error")
	}
}
