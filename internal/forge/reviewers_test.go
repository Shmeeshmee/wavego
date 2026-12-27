package forge

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// pendingJSON is GraphQL's answer naming the logins as pending reviewers, after a requested team (no login).
func pendingJSON(logins ...string) string {
	nodes := `{"requestedReviewer":{}}`
	for _, l := range logins {
		nodes += `,{"requestedReviewer":{"login":"` + l + `"}}`
	}
	return `{"data":{"repository":{"pullRequest":{"reviewRequests":{"nodes":[` + nodes + `]}}}}}`
}

const requestedCall = "gh api repos/{owner}/{repo}/pulls/12/requested_reviewers"

// TestRequestedReviewers: the REST users and GraphQL's pending reviewers together, each once; teams are no login.
func TestRequestedReviewers(t *testing.T) {
	for _, c := range []struct {
		name, rest, gql string
		want            []string
	}{
		{"both", `{"users":[{"login":"octo-user","type":"User"},{"login":"Copilot","type":"Bot"}],"teams":[{"slug":"core"}]}`,
			pendingJSON("Octo-User", "copilot-pull-request-reviewer"), []string{"octo-user", "Copilot", "copilot-pull-request-reviewer"}},
		{"REST empty", `{"users":[],"teams":[]}`, pendingJSON("copilot-pull-request-reviewer"), []string{"copilot-pull-request-reviewer"}},
		{"REST only", `{"users":[{"login":"Copilot","type":"Bot"}],"teams":[]}`, pendingJSON(), []string{"Copilot"}},
		{"none", `{"users":[],"teams":[]}`, pendingJSON(), []string{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, f := fake()
			r.On(requestedCall, ok(c.rest))
			r.On("gh api graphql", ok(c.gql))
			got, err := f.RequestedReviewers(12)
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("RequestedReviewers = %v, %v; want %v", got, err, c.want)
			}
			args := argsOf(t, r, "gh api graphql")
			if !strings.Contains(strings.Join(args, " "), "-F owner={owner} -F name={repo} -F number=12") {
				t.Errorf("graphql args %q", args)
			}
		})
	}
}

// TestRequestedReviewersPartial: when GraphQL cannot be read, the REST logins come with a PartialReviewersError.
func TestRequestedReviewersPartial(t *testing.T) {
	for name, resp := range map[string]core.Response{
		"exit":            {Exit: 1, Stderr: "HTTP 502"},
		"errors":          ok(`{"data":{"repository":{"pullRequest":null}},"errors":[{"message":"HTTP 502"}]}`),
		"not JSON":        ok("not json"),
		"no pull request": ok(`{"data":{"repository":{"pullRequest":null}}}`),
	} {
		t.Run(name, func(t *testing.T) {
			r, f := fake()
			r.On(requestedCall, ok(`{"users":[{"login":"Copilot","type":"Bot"}],"teams":[]}`))
			r.On("gh api graphql", resp)
			got, err := f.RequestedReviewers(12)
			var partial *core.PartialReviewersError
			if !errors.As(err, &partial) || !reflect.DeepEqual(got, []string{"Copilot"}) {
				t.Fatalf("RequestedReviewers = %v, %v", got, err)
			}
		})
	}
}

// TestRequestedReviewersBadAnswer: a REST answer that is not JSON is an error, and not a partial one.
func TestRequestedReviewersBadAnswer(t *testing.T) {
	r, f := fake()
	r.On(requestedCall, ok(`not json`))
	r.On("gh api graphql", ok(pendingJSON("Copilot")))
	_, err := f.RequestedReviewers(12)
	var partial *core.PartialReviewersError
	if err == nil || errors.As(err, &partial) {
		t.Fatalf("err = %v", err)
	}
}
