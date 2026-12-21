// Package pr opens and updates pull requests with gh and requests a Copilot review (SPEC §5.6).
// It never merges a pull request and never pushes; pushing is core.Repo.Push.
package pr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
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

// New returns the publisher of the repository at repoRoot; it runs gh with core.ExecRunner. It marks the
// files that match pr.auto_viewed viewed after each open (v2.22 SPEC V1), the globs read from the config file
// at the open.
func New(repoRoot string) core.Publisher {
	run := core.ExecRunner{}
	return NewViewing(repoRoot, run, forge.New(repoRoot, run), autoViewed)
}

// NewWith returns the publisher of the repository at repoRoot that runs gh through r. It marks no file viewed.
func NewWith(repoRoot string, r core.Runner) core.Publisher {
	return &publisher{root: repoRoot, run: r}
}

// NewViewing returns the publisher of the repository at repoRoot that runs gh through r and, after each open,
// marks the files that match globs() viewed through f and ends the body with ViewedLine (v2.22 SPEC V1).
// globs is called at each open; nil globs or an empty list marks nothing.
func NewViewing(repoRoot string, r core.Runner, f core.Forge, globs func() ([]string, error)) core.Publisher {
	return &publisher{root: repoRoot, run: r, forge: f, globs: globs}
}

// Warner is a publisher that keeps warnings of its last opens: marks that failed, which never fail an open.
// The caller puts them in its report.
type Warner interface {
	// Warnings returns the warnings kept since the last call and forgets them.
	Warnings() []string
}

// autoViewed reads pr.auto_viewed from the config file.
func autoViewed() ([]string, error) {
	c, err := config.Load()
	if err != nil {
		return nil, err
	}
	return c.PR.AutoViewed, nil
}

type publisher struct {
	root  string
	run   core.Runner
	forge core.Forge               // nil: no file is marked viewed
	globs func() ([]string, error) // pr.auto_viewed, read at each open

	mu       sync.Mutex
	warnings []string
}

// Warnings returns the warnings kept since the last call and forgets them.
func (p *publisher) Warnings() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.warnings
	p.warnings = nil
	return w
}

func (p *publisher) warn(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.warnings = append(p.warnings, fmt.Sprintf(format, args...))
}

// markViewed marks the pull request's matching files viewed and returns the body's last line ("" for none).
// A failure is a warning.
func (p *publisher) markViewed(url string) string {
	if p.forge == nil || p.globs == nil {
		return ""
	}
	globs, err := p.globs()
	if err != nil {
		p.warn("marking the files of %s viewed: reading pr.auto_viewed failed: %v", url, err)
		return ""
	}
	if len(globs) == 0 {
		return ""
	}
	n := prNumber(url)
	if n == 0 {
		p.warn("marking the files of %s viewed: the URL names no pull request number", url)
		return ""
	}
	marked, total, matched, err := MarkViewed(p.forge, n, globs)
	if err != nil {
		p.warn("marking the files of %s viewed failed (%d of %d marked): %v", url, marked, total, err)
	}
	return ViewedLine(marked, total, matched)
}

// prNumber is the pull request number at the end of its URL, 0 when there is none.
func prNumber(url string) int {
	n, err := strconv.Atoi(path.Base(strings.TrimRight(url, "/")))
	if err != nil || n <= 0 {
		return 0
	}
	return n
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
	if url != "" {
		body, cleanup, err := writeBody(withLine(req.Body, p.markViewed(url)))
		if err != nil {
			return core.PRResult{}, err
		}
		defer cleanup()
		_, err = p.gh("pr", "edit", url, "--base", req.Base, "--title", req.Title, "--body-file", body)
		return core.PRResult{URL: url, Updated: true, Copilot: CopilotAlready}, err
	}

	body, cleanup, err := writeBody(req.Body)
	if err != nil {
		return core.PRResult{}, err
	}
	defer cleanup()

	out, err := p.gh("pr", "create", "--base", req.Base, "--head", req.Head, "--title", req.Title, "--body-file", body)
	if err != nil {
		return core.PRResult{}, err
	}
	url = lastLine(out)
	if url == "" {
		return core.PRResult{}, fmt.Errorf("gh pr create printed no URL for %s; look for the pull request with `gh pr list --head %s`", req.Head, req.Head)
	}
	if line := p.markViewed(url); line != "" {
		if err := p.rewriteBody(url, withLine(req.Body, line)); err != nil {
			p.warn("adding the viewed files line to the body of %s failed: %v", url, err)
		}
	}
	return core.PRResult{URL: url, Copilot: p.requestCopilot(url)}, nil
}

// rewriteBody sets the body of the pull request at url.
func (p *publisher) rewriteBody(url, text string) error {
	body, cleanup, err := writeBody(text)
	if err != nil {
		return err
	}
	defer cleanup()
	_, err = p.gh("pr", "edit", url, "--body-file", body)
	return err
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
	n := prNumber(url)
	if n == 0 {
		return CopilotFailed
	}
	if _, err := p.gh("api", "--method", "POST", "repos/{owner}/{repo}/pulls/"+strconv.Itoa(n)+"/requested_reviewers",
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
