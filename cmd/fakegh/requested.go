package main

import (
	"slices"
	"strings"
	"time"
)

// CopilotLogin is the login Copilot reviews under.
const CopilotLogin = "copilot-pull-request-reviewer[bot]"

// CopilotLater is a Copilot review that is not there yet. Each read of the pull request's requested reviewers
// counts; on read After (1: the first) the review and its comments are added to the pull request, Copilot is
// no longer requested, and the read answers so. Reads is kept by fakegh.
type CopilotLater struct {
	After    int       `json:"after"`
	Reads    int       `json:"reads,omitempty"`
	Review   Review    `json:"review"`             // Author defaults to CopilotLogin, State to COMMENTED, At to now
	Comments []Comment `json:"comments,omitempty"` // Author defaults to CopilotLogin, At to now
}

// isCopilot reports whether login is one of Copilot's.
func isCopilot(login string) bool {
	switch strings.ToLower(login) {
	case "copilot", "copilot-pull-request-reviewer", strings.ToLower(CopilotLogin):
		return true
	}
	return false
}

// copilotAnswers adds Copilot's review, without a comment, when login asks for Copilot: a land waits for a review
// that a run requested, so it has to come. A test that sets Copilot or names Copilot in Requested keeps its own.
func (p *PR) copilotAnswers(login string) {
	if !isCopilot(strings.TrimPrefix(login, "@")) || p.Copilot != nil {
		return
	}
	for _, l := range p.Requested {
		if isCopilot(l) {
			return
		}
	}
	p.Reviews = append(p.Reviews, Review{Author: CopilotLogin, Bot: true, State: "COMMENTED", At: time.Now().UTC()})
}

// requested answers GET pulls/<n>/requested_reviewers, bringing a Copilot review that is due.
func (f *fake) requested(arg string) (int, error) {
	p, err := f.pr(arg)
	if err != nil {
		return 1, err
	}
	if c := p.Copilot; c != nil {
		c.Reads++
		if c.Reads >= c.After {
			now := time.Now().UTC()
			rv := c.Review
			if rv.Author == "" {
				rv.Author, rv.Bot = CopilotLogin, true
			}
			if rv.State == "" {
				rv.State = "COMMENTED"
			}
			if rv.At.IsZero() {
				rv.At = now
			}
			p.Reviews = append(p.Reviews, rv)
			for _, cm := range c.Comments {
				if cm.Author == "" {
					cm.Author, cm.Bot = CopilotLogin, true
				}
				if cm.At.IsZero() {
					cm.At = now
				}
				p.Comments = append(p.Comments, cm)
			}
			p.Requested = slices.DeleteFunc(p.Requested, isCopilot)
			p.RequestedGraphQL = slices.DeleteFunc(p.RequestedGraphQL, isCopilot)
			p.Copilot = nil
		}
		if err := f.savePR(p); err != nil {
			return 1, err
		}
	}
	users := []restUser{}
	for _, l := range p.Requested {
		users = append(users, ruser(l, isCopilot(l)))
	}
	return 0, f.print(map[string]any{"users": users, "teams": []any{}})
}

// reviewRequests answers the GraphQL query of a pull request's pending review requests with Requested, as the
// REST list does, and RequestedGraphQL, which that list leaves out. It does not count as a read of the REST
// list: internal/forge asks for both each time.
func (f *fake) reviewRequests(c apiCall) (int, error) {
	p, err := f.pr(c.fields["number"])
	if err != nil {
		return 1, err
	}
	nodes := []any{}
	for _, l := range slices.Concat(p.Requested, p.RequestedGraphQL) {
		nodes = append(nodes, map[string]any{"requestedReviewer": map[string]any{"login": l}})
	}
	return 0, f.print(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"reviewRequests": map[string]any{"nodes": nodes}}}}})
}
