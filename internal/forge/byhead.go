package forge

import (
	"errors"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// ByHead returns the newest pull request of the head branch, in any state, with
// `gh pr list --head B --state all --limit 1`; gh lists the newest first. found is false when there is none.
func (g *gh) ByHead(branch string) (core.PullRequest, bool, error) {
	if branch == "" {
		return core.PullRequest{}, false, errors.New("forge: a pull request by head branch needs a branch name")
	}
	out, err := g.run("pr", "list", "--head", branch, "--state", "all", "--limit", "1", "--json", prFields)
	if err != nil {
		return core.PullRequest{}, false, err
	}
	var prs []ghPR
	if strings.TrimSpace(out) != "" {
		if err := decode(out, &prs, "pr list"); err != nil {
			return core.PullRequest{}, false, err
		}
	}
	if len(prs) == 0 {
		return core.PullRequest{}, false, nil
	}
	return prs[0].pr(), true, nil
}

// DefaultBranch returns the repository's default branch with `gh repo view --json defaultBranchRef`, read
// once. It is not part of core.Forge: a land asks for it when the forge has it (land.defaultBrancher).
func (g *gh) DefaultBranch() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.defBranch != "" {
		return g.defBranch, nil
	}
	out, err := g.run("repo", "view", "--json", "defaultBranchRef")
	if err != nil {
		return "", err
	}
	var v struct {
		Ref struct {
			Name string `json:"name"`
		} `json:"defaultBranchRef"`
	}
	if err := decode(out, &v, "repo view"); err != nil {
		return "", err
	}
	if v.Ref.Name == "" {
		return "", errors.New("gh repo view gave no default branch; check the repository's remote")
	}
	g.defBranch = v.Ref.Name
	return g.defBranch, nil
}
