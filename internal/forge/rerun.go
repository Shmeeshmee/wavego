package forge

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// RerunFailed re-runs the failed jobs of each workflow run, one `gh run rerun <id> --failed` per distinct run
// id, in the order given (v2.25 SPEC L2). Empty ids are skipped; no ids is no call. Every run is tried; the
// errors of those that could not be re-run come back together, each naming its run.
func (g *gh) RerunFailed(runIDs []string) error {
	seen := map[string]bool{}
	var errs []error
	for _, id := range runIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := g.run("run", "rerun", id, "--failed"); err != nil {
			errs = append(errs, fmt.Errorf("re-running the failed jobs of run %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

type ghCheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	StartedAt  string `json:"started_at"`
	HTMLURL    string `json:"html_url"`
	DetailsURL string `json:"details_url"`
}

// later tells whether check run a is newer than b: the later start, then the larger id. GitHub's timestamps
// are RFC 3339 in UTC, so they compare as strings.
func later(a, b ghCheckRun) bool {
	if a.StartedAt != b.StartedAt {
		return a.StartedAt > b.StartedAt
	}
	return a.ID > b.ID
}

// BaseChecks returns the check runs of a commit, the latest run per check name, in the order the names first
// appear (v2.25 SPEC L3). A run not completed is pending; a completed one maps its conclusion through
// checkState. No check runs is an empty list.
func (g *gh) BaseChecks(sha string) ([]core.Check, error) {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return nil, errors.New("reading the checks of the base: no commit given")
	}
	call := "api commits/" + sha + "/check-runs"
	out, err := g.run("api", "--paginate", "repos/{owner}/{repo}/commits/"+sha+"/check-runs?per_page=100")
	if err != nil {
		return nil, fmt.Errorf("reading the checks of commit %s: %w", sha, err)
	}
	latest := map[string]ghCheckRun{}
	var order []string
	err = decodePages(out, call, func(p struct {
		CheckRuns []ghCheckRun `json:"check_runs"`
	}) {
		for _, c := range p.CheckRuns {
			prev, ok := latest[c.Name]
			if !ok {
				order = append(order, c.Name)
			}
			if !ok || later(c, prev) {
				latest[c.Name] = c
			}
		}
	})
	if err != nil {
		return nil, err
	}
	res := []core.Check{}
	for _, name := range order {
		c := latest[name]
		bucket := ""
		if !strings.EqualFold(c.Status, "completed") {
			bucket = "pending"
		}
		run := ""
		for _, link := range []string{c.HTMLURL, c.DetailsURL} {
			if m := runLink.FindStringSubmatch(link); m != nil {
				run = m[1]
				break
			}
		}
		res = append(res, core.Check{Name: name, State: checkState(bucket, c.Conclusion), RunID: run})
	}
	return res, nil
}

// Behind reports whether a pull request is behind its base, with the base's head commit (v2.25 SPEC L1). It
// is behind when GitHub's mergeStateStatus is BEHIND or, failing that, when the compare of the base's head
// with the pull request's head says the head is behind_by one commit or more (the base's head is not an
// ancestor of the head).
func (g *gh) Behind(number int) (bool, string, error) {
	n := strconv.Itoa(number)
	out, err := g.run("pr", "view", n, "--json", "mergeStateStatus,baseRefOid,headRefOid")
	if err != nil {
		return false, "", fmt.Errorf("reading whether pull request #%d is behind its base: %w", number, err)
	}
	var v struct {
		MergeStateStatus string `json:"mergeStateStatus"`
		BaseRefOid       string `json:"baseRefOid"`
		HeadRefOid       string `json:"headRefOid"`
	}
	if err := decode(out, &v, "pr view"); err != nil {
		return false, "", fmt.Errorf("reading whether pull request #%d is behind its base: %w", number, err)
	}
	if v.BaseRefOid == "" {
		return false, "", fmt.Errorf("gh pr view %d gave no base commit; check the pull request on GitHub", number)
	}
	if strings.EqualFold(v.MergeStateStatus, "BEHIND") {
		return true, v.BaseRefOid, nil
	}
	if v.HeadRefOid == "" {
		return false, "", fmt.Errorf("gh pr view %d gave no head commit; check the pull request on GitHub", number)
	}
	out, err = g.run("api", "repos/{owner}/{repo}/compare/"+v.BaseRefOid+"..."+v.HeadRefOid, "--jq", ".behind_by")
	if err != nil {
		return false, "", fmt.Errorf("comparing pull request #%d with its base %s: %w", number, v.BaseRefOid, err)
	}
	var by int
	if err := decode(out, &by, "api compare"); err != nil {
		return false, "", fmt.Errorf("comparing pull request #%d with its base %s: %w", number, v.BaseRefOid, err)
	}
	return by > 0, v.BaseRefOid, nil
}
