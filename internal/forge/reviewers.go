package forge

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// ghRequested is the answer of GET pulls/<n>/requested_reviewers.
type ghRequested struct {
	Users []ghUser `json:"users"`
	Teams []struct {
		Slug string `json:"slug"`
	} `json:"teams"`
}

// reviewRequestsQuery reads the pending review requests of a pull request; a requested team has no login.
const reviewRequestsQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviewRequests(first: 100) {
        nodes {
          requestedReviewer {
            ... on User { login }
            ... on Bot { login }
            ... on Mannequin { login }
          }
        }
      }
    }
  }
}`

// RequestedReviewers returns the logins still requested to review the pull request (v2.14 SPEC C1), users
// and bots only: a requested team is no login. A reviewer who has reviewed is no longer requested. The REST
// list can be empty while GraphQL's reviewRequests names Copilot as pending, so both are read and joined; when
// only GraphQL fails, the REST logins come with a *core.PartialReviewersError (v2.32 SPEC S1).
func (g *gh) RequestedReviewers(number int) ([]string, error) {
	out, err := g.run("api", "repos/{owner}/{repo}/pulls/"+strconv.Itoa(number)+"/requested_reviewers")
	if err != nil {
		return nil, err
	}
	var v ghRequested
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return nil, fmt.Errorf("gh api pulls/requested_reviewers: %w", err)
	}
	res := []string{}
	seen := map[string]bool{}
	add := func(login string) {
		if k := strings.ToLower(login); k != "" && !seen[k] {
			seen[k] = true
			res = append(res, login)
		}
	}
	for _, u := range v.Users {
		add(u.Login)
	}
	pending, err := g.reviewRequests(number)
	if err != nil {
		return res, &core.PartialReviewersError{Err: err}
	}
	for _, l := range pending {
		add(l)
	}
	return res, nil
}

// reviewRequests returns the logins GraphQL's reviewRequests names as pending.
func (g *gh) reviewRequests(number int) ([]string, error) {
	out, err := g.run("api", "graphql", "-F", "owner={owner}", "-F", "name={repo}", "-F", "number="+strconv.Itoa(number),
		"-f", "query="+reviewRequestsQuery)
	if err != nil {
		return nil, err
	}
	var v struct {
		Data struct {
			Repository struct {
				PullRequest *struct {
					ReviewRequests struct {
						Nodes []struct {
							RequestedReviewer *struct {
								Login string `json:"login"`
							} `json:"requestedReviewer"`
						} `json:"nodes"`
					} `json:"reviewRequests"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := decode(out, &v, "api graphql (review requests)"); err != nil {
		return nil, err
	}
	if len(v.Errors) > 0 {
		return nil, fmt.Errorf("gh api graphql (review requests of #%d): %s; check that gh may read the pull request", number, v.Errors[0].Message)
	}
	if v.Data.Repository.PullRequest == nil {
		return nil, errors.New("gh api graphql (review requests) gave no pull request; check that gh may read it")
	}
	var logins []string
	for _, n := range v.Data.Repository.PullRequest.ReviewRequests.Nodes {
		if n.RequestedReviewer != nil {
			logins = append(logins, n.RequestedReviewer.Login)
		}
	}
	return logins, nil
}
