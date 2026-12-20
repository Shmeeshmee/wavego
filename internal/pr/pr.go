// Package pr opens and updates pull requests with gh and requests a Copilot review (SPEC §5.6).
// It never merges a pull request and never pushes; pushing is core.Repo.Push.
package pr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// CopilotReviewer is the reviewer handle gh pr edit accepts for Copilot.
const CopilotReviewer = "@copilot"

// CopilotBot is the login the REST call requests when gh pr edit fails.
const CopilotBot = "copilot-pull-request-reviewer[bot]"

// Values of core.PRResult.Copilot.
const (
	CopilotRequested = "requested"
	CopilotAlready   = "already"
	CopilotFailed    = "failed"
)

// callTimeout bounds one gh call.
const callTimeout = 2 * time.Minute

// New returns the publisher of the repository at repoRoot; it runs gh with core.ExecRunner.
func New(repoRoot string) core.Publisher { return NewWith(repoRoot, core.ExecRunner{}) }

// NewWith returns the publisher of the repository at repoRoot that runs gh through r.
func NewWith(repoRoot string, r core.Runner) core.Publisher {
	return &publisher{root: repoRoot, run: r}
}

type publisher struct {
	root string
	run  core.Runner
}

// gh runs gh in the repository root. It returns stdout and an error when gh could not run or exited non-zero.
func (p *publisher) gh(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	out, errOut, exit, err := p.run.Run(ctx, p.root, "gh", args...)
	if err != nil {
		return out, fmt.Errorf("gh %s: %w; check that gh is installed and `gh auth status` passes", args[0]+" "+args[1], err)
	}
	if exit != 0 {
		return out, fmt.Errorf("gh %s exited %d: %s; check `gh auth status` and the repository's remote",
			args[0]+" "+args[1], exit, strings.TrimSpace(errOut))
	}
	return out, nil
}

// Open finds an open pull request for req.Head and updates it, or creates one and requests Copilot once.
// A failed Copilot request is not an error: the result says "failed".
func (p *publisher) Open(req core.PRRequest) (core.PRResult, error) {
	if req.Head == "" || req.Base == "" {
		return core.PRResult{}, fmt.Errorf("pull request needs a head and a base branch (head %q, base %q)", req.Head, req.Base)
	}
	url, err := p.find(req.Head)
	if err != nil {
		return core.PRResult{}, err
	}
	body, cleanup, err := writeBody(req.Body)
	if err != nil {
		return core.PRResult{}, err
	}
	defer cleanup()

	if url != "" {
		_, err := p.gh("pr", "edit", url, "--base", req.Base, "--title", req.Title, "--body-file", body)
		return core.PRResult{URL: url, Updated: true, Copilot: CopilotAlready}, err
	}

	out, err := p.gh("pr", "create", "--base", req.Base, "--head", req.Head, "--title", req.Title, "--body-file", body)
	if err != nil {
		return core.PRResult{}, err
	}
	url = lastLine(out)
	if url == "" {
		return core.PRResult{}, fmt.Errorf("gh pr create printed no URL for %s; look for the pull request with `gh pr list --head %s`", req.Head, req.Head)
	}
	return core.PRResult{URL: url, Copilot: p.requestCopilot(url)}, nil
}

// find returns the URL of the open pull request whose head is head, or "".
func (p *publisher) find(head string) (string, error) {
	out, err := p.gh("pr", "list", "--head", head, "--state", "open", "--json", "url", "--limit", "1")
	if err != nil {
		return "", err
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return "", nil
	}
	var prs []struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return "", fmt.Errorf("reading gh pr list output: %w; run `gh pr list --head %s` by hand to see it", err, head)
	}
	if len(prs) == 0 {
		return "", nil
	}
	return prs[0].URL, nil
}

// requestCopilot asks for a Copilot review with gh pr edit, then with the REST call; it returns the outcome.
func (p *publisher) requestCopilot(url string) string {
	if _, err := p.gh("pr", "edit", url, "--add-reviewer", CopilotReviewer); err == nil {
		return CopilotRequested
	}
	n := path.Base(strings.TrimRight(url, "/"))
	if n == "" || strings.Trim(n, "0123456789") != "" {
		return CopilotFailed
	}
	if _, err := p.gh("api", "--method", "POST", "repos/{owner}/{repo}/pulls/"+n+"/requested_reviewers",
		"-f", "reviewers[]="+CopilotBot); err == nil {
		return CopilotRequested
	}
	return CopilotFailed
}

// Merged reports whether the pull request at url has been merged.
func (p *publisher) Merged(url string) (bool, error) {
	out, err := p.gh("pr", "view", url, "--json", "state")
	if err != nil {
		return false, err
	}
	var v struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &v); err != nil {
		return false, fmt.Errorf("reading gh pr view output: %w; run `gh pr view %s` by hand to see it", err, url)
	}
	return v.State == "MERGED", nil
}

// writeBody writes the body to a temporary file for --body-file and returns its path and a cleanup.
func writeBody(body string) (string, func(), error) {
	f, err := os.CreateTemp("", "wavego-pr-*.md")
	if err != nil {
		return "", nil, fmt.Errorf("writing the pull request body: %w; check that the temporary folder is writable", err)
	}
	name := f.Name()
	_, werr := f.WriteString(body)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(name)
		return "", nil, fmt.Errorf("writing the pull request body to %s: %v %v; check free disk space", name, werr, cerr)
	}
	return name, func() { os.Remove(name) }, nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
