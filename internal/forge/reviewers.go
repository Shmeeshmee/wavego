package forge

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// ghRequested is the answer of GET pulls/<n>/requested_reviewers.
type ghRequested struct {
	Users []ghUser `json:"users"`
	Teams []struct {
		Slug string `json:"slug"`
	} `json:"teams"`
}

// RequestedReviewers returns the logins still requested to review the pull request (v2.14 SPEC C1), users
// only: a requested team is no login. A reviewer who has reviewed is no longer requested.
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
	for _, u := range v.Users {
		if u.Login != "" {
			res = append(res, u.Login)
		}
	}
	return res, nil
}
