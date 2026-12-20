// Package forge is core.Forge on GitHub, through the gh command (v1.4 INTERFACES §2).
//
// Every call goes through core.Runner, in the repository root, so gh finds the repository from its remote.
// The forge never forces a push and never uses administrator rights: no command it builds has --force or
// --admin.
package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// callTimeout bounds one gh call.
const callTimeout = 2 * time.Minute

// listLimit is the most open pull requests Open reads.
const listLimit = "200"

// prFields are the gh pr list and gh pr view fields a core.PullRequest is read from.
const prFields = "number,url,title,body,author,headRefName,baseRefName,headRefOid,isCrossRepository,isDraft,mergeable,state"

// Merge methods Merge accepts.
var mergeFlags = map[string]string{"squash": "--squash", "merge": "--merge", "rebase": "--rebase"}

// gh runs gh in the repository root through the runner.
type gh struct {
	root string
	r    core.Runner

	mu        sync.Mutex
	repo      string // owner/name, read once for Merge
	defBranch string // the default branch, read once for a land
}

// New returns the forge of the repository at repoRoot; gh runs through r.
func New(repoRoot string, r core.Runner) core.Forge { return &gh{root: repoRoot, r: r} }

// run runs gh with args and returns its stdout. A gh that is missing or not signed in gives an error that
// says what to do; any other failure carries gh's own message.
func (g *gh) run(args ...string) (string, error) {
	out, errOut, exit, err := g.raw(args...)
	if err != nil {
		return out, err
	}
	if exit != 0 {
		return out, exitError(args, exit, errOut)
	}
	return out, nil
}

// raw runs gh and returns everything; err is set only when gh could not run.
func (g *gh) raw(args ...string) (string, string, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	out, errOut, exit, err := g.r.Run(ctx, g.root, "gh", args...)
	if err != nil {
		return out, errOut, exit, fmt.Errorf("gh %s could not run: %w; install the GitHub CLI (https://cli.github.com), "+
			"put it on PATH and sign in with `gh auth login`", what(args), err)
	}
	return out, errOut, exit, nil
}

// exitError explains a gh call that exited non-zero.
func exitError(args []string, exit int, errOut string) error {
	msg := strings.TrimSpace(errOut)
	if signedOut(exit, msg) {
		return fmt.Errorf("gh %s: gh is not signed in to GitHub (%s); run `gh auth login`, then check `gh auth status`",
			what(args), firstLine(msg))
	}
	return fmt.Errorf("gh %s exited %d: %s; check `gh auth status` and the repository's remote", what(args), exit, msg)
}

// signedOut tells whether gh failed for want of a sign-in. gh exits 4 when authentication is needed.
func signedOut(exit int, msg string) bool {
	if exit == 4 {
		return true
	}
	m := strings.ToLower(msg)
	return strings.Contains(m, "gh auth login") || strings.Contains(m, "not logged in") ||
		strings.Contains(m, "authentication required") || strings.Contains(m, "bad credentials")
}

// what names a gh call in a message: its first two words.
func what(args []string) string {
	if len(args) > 2 {
		args = args[:2]
	}
	return strings.Join(args, " ")
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// decode reads one JSON value from out into v.
func decode(out string, v any, call string) error {
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), v); err != nil {
		return fmt.Errorf("reading the output of gh %s: %w; run it by hand to see what it printed", call, err)
	}
	return nil
}

// decodePages reads the concatenated JSON values gh api --paginate prints, calling each with a fresh value.
func decodePages[T any](out string, call string, each func(T)) error {
	d := json.NewDecoder(strings.NewReader(out))
	for {
		var v T
		err := d.Decode(&v)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading the output of gh %s: %w; run it by hand to see what it printed", call, err)
		}
		each(v)
	}
}

// ---- pull requests ----

type ghAuthor struct {
	Login string `json:"login"`
}

type ghPR struct {
	Number            int      `json:"number"`
	URL               string   `json:"url"`
	Title             string   `json:"title"`
	Body              string   `json:"body"`
	Author            ghAuthor `json:"author"`
	HeadRefName       string   `json:"headRefName"`
	BaseRefName       string   `json:"baseRefName"`
	HeadRefOid        string   `json:"headRefOid"`
	IsCrossRepository bool     `json:"isCrossRepository"`
	IsDraft           bool     `json:"isDraft"`
	Mergeable         string   `json:"mergeable"`
	State             string   `json:"state"` // OPEN, MERGED or CLOSED
}

func (p ghPR) pr() core.PullRequest {
	m := core.MergeableUnknown
	switch strings.ToUpper(p.Mergeable) {
	case "MERGEABLE":
		m = core.MergeableYes
	case "CONFLICTING":
		m = core.MergeableConflict
	}
	// GitHub keeps a merged pull request's base as it was at the merge: that is where it went.
	state, into := core.PRStateOpen, ""
	switch strings.ToUpper(p.State) {
	case "MERGED":
		state, into = core.PRStateMerged, p.BaseRefName
	case "CLOSED":
		state = core.PRStateClosed
	}
	return core.PullRequest{
		Number: p.Number, URL: p.URL, Title: p.Title, Body: p.Body, Author: p.Author.Login,
		Head: p.HeadRefName, Base: p.BaseRefName, HeadSHA: p.HeadRefOid,
		FromFork: p.IsCrossRepository, Draft: p.IsDraft, Mergeable: m,
		State: state, MergedInto: into,
	}
}

// Me returns the login gh is signed in as.
func (g *gh) Me() (string, error) {
	out, err := g.run("api", "user")
	if err != nil {
		return "", err
	}
	var u ghAuthor
	if err := decode(out, &u, "api user"); err != nil {
		return "", err
	}
	if u.Login == "" {
		return "", errors.New("gh api user gave no login; check `gh auth status`")
	}
	return u.Login, nil
}

// Open returns the open pull requests, only those of author when it is not empty.
func (g *gh) Open(author string) ([]core.PullRequest, error) {
	args := []string{"pr", "list", "--state", "open", "--limit", listLimit, "--json", prFields}
	if author != "" {
		args = append(args, "--author", author)
	}
	out, err := g.run(args...)
	if err != nil {
		return nil, err
	}
	var prs []ghPR
	if strings.TrimSpace(out) != "" {
		if err := decode(out, &prs, "pr list"); err != nil {
			return nil, err
		}
	}
	res := make([]core.PullRequest, 0, len(prs))
	for _, p := range prs {
		res = append(res, p.pr())
	}
	return res, nil
}

// Get returns one pull request, in any state: State and MergedInto say whether and where it was merged.
func (g *gh) Get(number int) (core.PullRequest, error) {
	out, err := g.run("pr", "view", strconv.Itoa(number), "--json", prFields)
	if err != nil {
		return core.PullRequest{}, err
	}
	var p ghPR
	if err := decode(out, &p, "pr view"); err != nil {
		return core.PullRequest{}, err
	}
	return p.pr(), nil
}

// ---- reviews ----

// ghUser is a REST user; Type is "User", "Bot" or "Organization".
type ghUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

// name returns the login, "ghost" for a deleted account.
func (u *ghUser) name() string {
	if u == nil || u.Login == "" {
		return "ghost"
	}
	return u.Login
}

func (u *ghUser) bot() bool { return u != nil && u.Type == "Bot" }

type ghReview struct {
	User        *ghUser   `json:"user"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// Reviews returns the submitted reviews, oldest first. A pending review (not submitted) is left out.
func (g *gh) Reviews(number int) ([]core.Review, error) {
	out, err := g.run("api", "--paginate", "repos/{owner}/{repo}/pulls/"+strconv.Itoa(number)+"/reviews?per_page=100")
	if err != nil {
		return nil, err
	}
	res := []core.Review{}
	err = decodePages(out, "api pulls/reviews", func(page []ghReview) {
		for _, r := range page {
			var state string
			switch strings.ToUpper(r.State) {
			case "APPROVED":
				state = core.ReviewApproved
			case "CHANGES_REQUESTED":
				state = core.ReviewChangesRequested
			case "COMMENTED":
				state = core.ReviewCommented
			case "DISMISSED":
				state = core.ReviewDismissed
			default:
				continue
			}
			res = append(res, core.Review{Author: r.User.name(), Bot: r.User.bot(), State: state, Body: r.Body, At: r.SubmittedAt})
		}
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(res, func(i, j int) bool { return res[i].At.Before(res[j].At) })
	return res, nil
}

// ---- comments ----

type ghIssueComment struct {
	ID        int64     `json:"id"`
	User      *ghUser   `json:"user"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// gqlActor is a GraphQL author; Typename is "User", "Bot", "Organization", "Mannequin" or "EnterpriseUserAccount".
type gqlActor struct {
	Login    string `json:"login"`
	Typename string `json:"__typename"`
}

type gqlThreads struct {
	Data struct {
		Repository struct {
			PullRequest struct {
				ReviewThreads struct {
					Nodes []struct {
						ID         string `json:"id"`
						IsResolved bool   `json:"isResolved"`
						Path       string `json:"path"`
						Line       *int   `json:"line"`
						OrigLine   *int   `json:"originalLine"`
						Comments   struct {
							Nodes []struct {
								DatabaseID int64     `json:"databaseId"`
								Author     *gqlActor `json:"author"`
								Body       string    `json:"body"`
								CreatedAt  time.Time `json:"createdAt"`
								Path       string    `json:"path"`
								Line       *int      `json:"line"`
								OrigLine   *int      `json:"originalLine"`
							} `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// threadsQuery reads every review thread of a pull request with its comments; gh --paginate walks $endCursor.
const threadsQuery = `query($owner: String!, $name: String!, $number: Int!, $endCursor: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviewThreads(first: 100, after: $endCursor) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id
          isResolved
          path
          line
          originalLine
          comments(first: 100) {
            nodes {
              databaseId
              author { login __typename }
              body
              createdAt
              path
              line
              originalLine
            }
          }
        }
      }
    }
  }
}`

// Comments returns the review comments, each with its thread id and resolved state, and the conversation
// comments, oldest first.
func (g *gh) Comments(number int) ([]core.Comment, error) {
	n := strconv.Itoa(number)
	res := []core.Comment{}

	out, err := g.run("api", "--paginate", "repos/{owner}/{repo}/issues/"+n+"/comments?per_page=100")
	if err != nil {
		return nil, err
	}
	err = decodePages(out, "api issues/comments", func(page []ghIssueComment) {
		for _, c := range page {
			res = append(res, core.Comment{
				ID: strconv.FormatInt(c.ID, 10), Author: c.User.name(), Bot: c.User.bot(), Body: c.Body, At: c.CreatedAt,
			})
		}
	})
	if err != nil {
		return nil, err
	}

	out, err = g.run("api", "graphql", "--paginate",
		"-F", "owner={owner}", "-F", "name={repo}", "-F", "number="+n, "-f", "query="+threadsQuery)
	if err != nil {
		return nil, err
	}
	var gqlErr error
	err = decodePages(out, "api graphql (review threads)", func(page gqlThreads) {
		if len(page.Errors) > 0 && gqlErr == nil {
			gqlErr = fmt.Errorf("gh api graphql (review threads of #%d): %s; check that the pull request exists and gh may read it",
				number, page.Errors[0].Message)
		}
		for _, t := range page.Data.Repository.PullRequest.ReviewThreads.Nodes {
			for _, c := range t.Comments.Nodes {
				path := c.Path
				if path == "" {
					path = t.Path
				}
				line := firstInt(c.Line, c.OrigLine, t.Line, t.OrigLine)
				author, bot := "ghost", false
				if c.Author != nil && c.Author.Login != "" {
					author, bot = c.Author.Login, c.Author.Typename == "Bot"
				}
				res = append(res, core.Comment{
					ID: strconv.FormatInt(c.DatabaseID, 10), ThreadID: t.ID, Author: author, Bot: bot,
					Path: path, Line: line, Body: c.Body, At: c.CreatedAt, Resolved: t.IsResolved,
				})
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if gqlErr != nil {
		return nil, gqlErr
	}
	sort.SliceStable(res, func(i, j int) bool { return res[i].At.Before(res[j].At) })
	return res, nil
}

// firstInt returns the first of ps that is set and not zero, or 0.
func firstInt(ps ...*int) int {
	for _, p := range ps {
		if p != nil && *p != 0 {
			return *p
		}
	}
	return 0
}

// ---- checks ----

type ghCheck struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Bucket string `json:"bucket"`
	Link   string `json:"link"`
}

// runLink finds the Actions run id in a check's link: .../actions/runs/<id>/job/<job>.
var runLink = regexp.MustCompile(`/actions/runs/(\d+)`)

// Checks returns the checks of the pull request's head. No checks at all is an empty list, not an error. A
// failed check that never started for an account reason is marked Blocked (see markBlocked).
func (g *gh) Checks(number int) ([]core.Check, error) {
	args := []string{"pr", "checks", strconv.Itoa(number), "--json", "name,state,bucket,link"}
	out, errOut, exit, err := g.raw(args...)
	if err != nil {
		return nil, err
	}
	// gh pr checks exits 8 while checks are pending and 1 when one failed; the JSON is still printed.
	if exit != 0 {
		if strings.Contains(strings.ToLower(errOut), "no checks reported") {
			return []core.Check{}, nil
		}
		if strings.TrimSpace(out) == "" || signedOut(exit, errOut) {
			return nil, exitError(args, exit, errOut)
		}
	}
	res := []core.Check{}
	if strings.TrimSpace(out) == "" {
		return res, nil
	}
	var cs []ghCheck
	if err := decode(out, &cs, "pr checks"); err != nil {
		return nil, err
	}
	for _, c := range cs {
		run := ""
		if m := runLink.FindStringSubmatch(c.Link); m != nil {
			run = m[1]
		}
		ch := core.Check{Name: c.Name, State: checkState(c.Bucket, c.State), RunID: run}
		g.markBlocked(&ch, c.Link)
		res = append(res, ch)
	}
	return res, nil
}

// checkState maps gh's bucket (pass, fail, pending, skipping, cancel) to a core.Check state. A cancelled
// check is not green, so it counts as failed.
func checkState(bucket, state string) string {
	switch strings.ToLower(bucket) {
	case "pass":
		return core.CheckPass
	case "fail", "cancel":
		return core.CheckFail
	case "skipping":
		return core.CheckSkipped
	case "pending":
		return core.CheckPending
	}
	switch strings.ToUpper(state) {
	case "SUCCESS", "NEUTRAL":
		return core.CheckPass
	case "SKIPPED":
		return core.CheckSkipped
	case "FAILURE", "ERROR", "CANCELLED", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE":
		return core.CheckFail
	}
	return core.CheckPending
}

// FailedLog returns the tail of the failed steps' log of the check's run, at most maxBytes (all when
// maxBytes <= 0), starting at a line.
func (g *gh) FailedLog(c core.Check, maxBytes int) (string, error) {
	if c.RunID == "" {
		return "", fmt.Errorf("check %q has no GitHub Actions run, so there is no log to read; open the check on GitHub", c.Name)
	}
	out, err := g.run("run", "view", c.RunID, "--log-failed")
	if err != nil {
		return "", err
	}
	return tail(out, maxBytes), nil
}

// tail returns the last maxBytes of s, from the start of a line when one starts inside them.
func tail(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	t := s[len(s)-maxBytes:]
	if i := strings.IndexByte(t, '\n'); i >= 0 && i < len(t)-1 {
		return t[i+1:]
	}
	return string(bytes.ToValidUTF8([]byte(t), nil))
}

// LastPush returns the commit time of the pull request's head commit. GitHub no longer reports when a commit
// was pushed; wavego pushes right after it commits, so the commit time stands for it.
func (g *gh) LastPush(number int) (time.Time, error) {
	out, err := g.run("pr", "view", strconv.Itoa(number), "--json", "commits")
	if err != nil {
		return time.Time{}, err
	}
	var v struct {
		Commits []struct {
			CommittedDate time.Time `json:"committedDate"`
		} `json:"commits"`
	}
	if err := decode(out, &v, "pr view"); err != nil {
		return time.Time{}, err
	}
	if len(v.Commits) == 0 {
		return time.Time{}, fmt.Errorf("pull request #%d has no commits; check it on GitHub", number)
	}
	return v.Commits[len(v.Commits)-1].CommittedDate, nil
}

// ---- writes ----

const replyMutation = `mutation($thread: ID!, $body: String!) {
  addPullRequestReviewThreadReply(input: {pullRequestReviewThreadId: $thread, body: $body}) { comment { id } }
}`

const resolveMutation = `mutation($thread: ID!) {
  resolveReviewThread(input: {threadId: $thread}) { thread { isResolved } }
}`

// Reply answers a comment: a review comment in its thread, a conversation comment with a new comment that
// quotes it.
func (g *gh) Reply(number int, c core.Comment, body string) error {
	if c.ThreadID != "" {
		return g.mutate("reply to thread "+c.ThreadID, "-f", "query="+replyMutation, "-f", "thread="+c.ThreadID, "-f", "body="+body)
	}
	_, err := g.run("api", "--method", "POST", "repos/{owner}/{repo}/issues/"+strconv.Itoa(number)+"/comments",
		"-f", "body="+quote(c)+body)
	return err
}

// quote returns the comment as a Markdown quote naming its author, followed by a blank line.
func quote(c core.Comment) string {
	var b strings.Builder
	if c.Author != "" {
		fmt.Fprintf(&b, "> @%s wrote:\n>\n", c.Author)
	}
	for _, l := range strings.Split(strings.TrimRight(c.Body, "\n"), "\n") {
		b.WriteString(strings.TrimRight("> "+l, " ") + "\n")
	}
	b.WriteString("\n")
	return b.String()
}

// Resolve marks a review thread resolved.
func (g *gh) Resolve(threadID string) error {
	if threadID == "" {
		return errors.New("resolve: a conversation comment has no thread to resolve")
	}
	return g.mutate("resolve thread "+threadID, "-f", "query="+resolveMutation, "-f", "thread="+threadID)
}

// mutate runs a GraphQL mutation and turns errors in its answer into an error.
func (g *gh) mutate(what string, fields ...string) error {
	out, err := g.run(append([]string{"api", "graphql"}, fields...)...)
	if err != nil {
		return err
	}
	var v struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if strings.TrimSpace(out) != "" {
		if err := decode(out, &v, "api graphql"); err != nil {
			return err
		}
	}
	if len(v.Errors) > 0 {
		return fmt.Errorf("gh api graphql (%s): %s; check that gh may write to the repository", what, v.Errors[0].Message)
	}
	return nil
}

// RequestReview asks login for a (new) review.
func (g *gh) RequestReview(number int, login string) error {
	_, err := g.run("api", "--method", "POST", "repos/{owner}/{repo}/pulls/"+strconv.Itoa(number)+"/requested_reviewers",
		"-f", "reviewers[]="+login)
	return err
}

// UpdateBranch merges the base into the pull request's head on GitHub; a conflict is an error.
func (g *gh) UpdateBranch(number int) error {
	_, err := g.run("pr", "update-branch", strconv.Itoa(number))
	return err
}

// Merge merges the pull request with method (squash, merge or rebase) and deletes its head branch on
// GitHub when deleteBranch is set. It names the repository with -R so gh leaves local branches and the
// checkout alone, and it never uses --admin.
func (g *gh) Merge(number int, method string, deleteBranch bool) error {
	flag, ok := mergeFlags[method]
	if !ok {
		return fmt.Errorf("merge method %q is not squash, merge or rebase; fix land.merge in the config", method)
	}
	repo, err := g.repoName()
	if err != nil {
		return err
	}
	args := []string{"pr", "merge", strconv.Itoa(number), "-R", repo, flag}
	if deleteBranch {
		args = append(args, "--delete-branch")
	}
	_, err = g.run(args...)
	return err
}

// repoName returns owner/name of the repository, read once.
func (g *gh) repoName() (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.repo != "" {
		return g.repo, nil
	}
	out, err := g.run("repo", "view", "--json", "nameWithOwner")
	if err != nil {
		return "", err
	}
	var v struct {
		NameWithOwner string `json:"nameWithOwner"`
	}
	if err := decode(out, &v, "repo view"); err != nil {
		return "", err
	}
	if v.NameWithOwner == "" {
		return "", errors.New("gh repo view gave no repository name; check the repository's remote")
	}
	g.repo = v.NameWithOwner
	return g.repo, nil
}
