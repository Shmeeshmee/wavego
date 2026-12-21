package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// What a land reads before a fix session for failing checks (v2.25): re-runs of failed jobs, the check runs
// of a commit, whether a pull request is behind its base, and the compare of two commits.
//
//	commit-checks.json  [CommitChecks, ...]: the check runs of commits (of the base's head, mostly)
//
// `gh run rerun <id> [--failed]` records a change "rerun" (Run is the id) and gives every check of that run
// its Rerun state, at once; a check with no Rerun state fails again. `gh pr view N --json
// mergeStateStatus,baseRefOid,headRefOid` answers the pull request's MergeState (CLEAN when not set) with
// the heads of its base and head branches in $FAKEGH_REMOTE. `gh api repos/{owner}/{repo}/commits/<sha>/
// check-runs` lists the check runs of commit-checks.json for that commit, and `.../compare/<base>...<head>`
// counts the commits between the two in $FAKEGH_REMOTE; --jq .<field> prints one field of the answer.

// CommitChecks is one entry of commit-checks.json: the check runs of a commit.
type CommitChecks struct {
	// Ref is the commit, or a branch whose head in $FAKEGH_REMOTE is the commit (read at each call).
	Ref    string  `json:"ref"`
	Checks []Check `json:"checks"`
	// Then are the check runs from read After on, when After is above 0; Reads counts the reads.
	After int     `json:"after,omitempty"`
	Then  []Check `json:"then,omitempty"`
	Reads int     `json:"reads,omitempty"`
}

var (
	commitChecksPath = regexp.MustCompile(`^repos/[^/]+/[^/]+/commits/([0-9a-zA-Z_./-]+)/check-runs(\?.*)?$`)
	comparePath      = regexp.MustCompile(`^repos/[^/]+/[^/]+/compare/([^.]+)\.\.\.([^?]+)$`)
)

// ciAPI answers the `gh api` calls of this file; ok is false for a call that is not one.
func (f *fake) ciAPI(c apiCall) (code int, ok bool, err error) {
	if c.method != "GET" {
		return 0, false, nil
	}
	if m := commitChecksPath.FindStringSubmatch(c.endpoint); m != nil {
		code, err := f.commitChecks(m[1])
		return code, true, err
	}
	if m := comparePath.FindStringSubmatch(c.endpoint); m != nil {
		code, err := f.compare(m[1], m[2], c.jq)
		return code, true, err
	}
	return 0, false, nil
}

// remoteRev returns the commit of rev in $FAKEGH_REMOTE, "" when there is no remote or no such commit.
func remoteRev(rev string) string {
	remote := os.Getenv(RemoteEnv)
	if remote == "" || rev == "" {
		return ""
	}
	out, err := exec.Command("git", "--git-dir", remote, "rev-parse", "--verify", "-q", rev+"^{commit}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// refMatches tells whether entry ref names commit sha: the same commit, or a branch whose remote head it is.
func refMatches(ref, sha string) bool {
	if ref == sha {
		return true
	}
	return remoteRev("refs/heads/"+ref) == sha
}

// commitChecks answers the check runs of commit sha: those of its entry in commit-checks.json, the Then
// ones from read After on; none when it has no entry.
func (f *fake) commitChecks(sha string) (int, error) {
	var all []CommitChecks
	if err := f.readJSON("commit-checks.json", &all); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 1, err
	}
	var checks []Check
	for i := range all {
		e := &all[i]
		if !refMatches(e.Ref, sha) {
			continue
		}
		e.Reads++
		checks = e.Checks
		if e.After > 0 && e.Reads >= e.After {
			checks = e.Then
		}
		if err := f.writeJSON("commit-checks.json", all); err != nil {
			return 1, err
		}
		break
	}
	r, _ := f.repo()
	type checkRun struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		HeadSHA    string `json:"head_sha"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		StartedAt  string `json:"started_at"`
		HTMLURL    string `json:"html_url"`
	}
	runs := []checkRun{}
	for i, c := range checks {
		run := checkRun{ID: int64(i + 1), Name: c.Name, HeadSHA: sha, Status: "completed",
			StartedAt: "2026-12-01T09:00:00Z"}
		if id, err := strconv.ParseInt(c.job(), 10, 64); err == nil {
			run.ID = id
		}
		switch {
		case c.Blocked != "", c.State == "fail":
			run.Conclusion = "failure"
		case c.State == "pass":
			run.Conclusion = "success"
		case c.State == "skipped":
			run.Conclusion = "skipped"
		default:
			run.Status = "in_progress"
		}
		if c.RunID != "" {
			run.HTMLURL = fmt.Sprintf("https://github.com/%s/actions/runs/%s/job/%d", r.NameWithOwner, c.RunID, run.ID)
		}
		runs = append(runs, run)
	}
	return 0, f.print(map[string]any{"total_count": len(runs), "check_runs": runs})
}

// compare answers the compare of base and head in $FAKEGH_REMOTE: behind_by is the commits of base not in
// head, ahead_by those of head not in base.
func (f *fake) compare(base, head, jq string) (int, error) {
	remote := os.Getenv(RemoteEnv)
	b, h := remoteRev(base), remoteRev(head)
	if remote == "" || b == "" || h == "" {
		return 1, errors.New("Not Found (HTTP 404)")
	}
	count := func(rng string) (int, error) {
		out, err := exec.Command("git", "--git-dir", remote, "rev-list", "--count", rng).Output()
		if err != nil {
			return 0, fmt.Errorf("fakegh: git rev-list %s: %v", rng, err)
		}
		return strconv.Atoi(strings.TrimSpace(string(out)))
	}
	behind, err := count(h + ".." + b)
	if err != nil {
		return 1, err
	}
	ahead, err := count(b + ".." + h)
	if err != nil {
		return 1, err
	}
	status := "identical"
	switch {
	case ahead > 0 && behind > 0:
		status = "diverged"
	case ahead > 0:
		status = "ahead"
	case behind > 0:
		status = "behind"
	}
	v := map[string]any{"status": status, "ahead_by": ahead, "behind_by": behind, "total_commits": ahead}
	return f.printJQ(v, jq)
}

// printJQ prints v, or one top-level field of it for a --jq of the form .<field>.
func (f *fake) printJQ(v map[string]any, jq string) (int, error) {
	if jq == "" {
		return 0, f.print(v)
	}
	key, ok := strings.CutPrefix(jq, ".")
	if !ok || strings.ContainsAny(key, ".[]| ") {
		return 1, fmt.Errorf("fakegh: only --jq .<field> is known, not %q", jq)
	}
	x, ok := v[key]
	if !ok {
		_, err := fmt.Fprintln(f.stdout, "null")
		return 0, err
	}
	return 0, f.print(x)
}

// rerun answers `gh run rerun <id> [--failed]`: the checks of run id take their Rerun state ("" fails
// again), and a change "rerun" is recorded.
func (f *fake) rerun(args []string) (int, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return 1, errors.New("fakegh: run rerun needs a run id")
	}
	id := args[0]
	prs, err := f.prs()
	if err != nil {
		return 1, err
	}
	found := false
	for _, p := range prs {
		changed := false
		for i, c := range p.Checks {
			if c.RunID != id {
				continue
			}
			found = true
			if c.State != "fail" && c.Blocked == "" && hasFlag(args, "--failed") {
				continue
			}
			if c.Rerun != "" {
				p.Checks[i].State = c.Rerun
				p.Checks[i].Rerun = ""
			} else {
				p.Checks[i].State = "fail"
			}
			changed = true
		}
		if changed {
			if err := f.savePR(p); err != nil {
				return 1, err
			}
		}
	}
	if !found {
		return 1, fmt.Errorf("could not find any workflow run with ID %s", id)
	}
	f.change(Change{Op: "rerun", Run: id})
	return 0, nil
}

// prState answers `gh pr view N --json` with mergeStateStatus, baseRefOid or headRefOid among the fields.
func (f *fake) prState(p PR) error {
	g := f.gh(p)
	state := strings.ToUpper(p.MergeState)
	if state == "" {
		state = "CLEAN"
	}
	return f.print(map[string]any{"number": p.Number, "mergeStateStatus": state, "headRefOid": g.HeadRefOid,
		"baseRefOid": remoteRev("refs/heads/" + p.Base), "baseRefName": p.Base, "headRefName": p.Head})
}

// wantsState tells whether a --json field list asks for what prState answers.
func wantsState(fields string) bool {
	for _, x := range strings.Split(fields, ",") {
		switch strings.TrimSpace(x) {
		case "mergeStateStatus", "baseRefOid":
			return true
		}
	}
	return false
}

// writeJSON writes v as the folder's file name.
func (f *fake) writeJSON(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(f.dir, name), b, 0o644)
}
