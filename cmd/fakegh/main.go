// Command fakegh stands in for the `gh` command in tests (v1.4 INTERFACES §2).
//
// It answers the calls internal/forge makes from the JSON files in $FAKEGH_DIR and records every call in
// $FAKEGH_DIR/calls.jsonl and every change it was asked for (a reply, a resolved thread, a review request,
// an updated branch, a new base, a merge, a comment) in $FAKEGH_DIR/changes.jsonl. The files:
//
//	user.json    {"login": "octo-user", "signed_out": false}
//	repo.json    {"name_with_owner": "octo-user/example-app", "default_branch": "main"}; "owner_type"
//	             ("Organization") is the owner's type in `gh api repos/{owner}/{repo}`
//	pr-<n>.json  one pull request: the fields of a gh pull request, its reviews, comments, checks and the
//	             failed logs of its runs, the reviewers still requested and a Copilot review still to come
//	             (see PR)
//	runs.json    optional: GitHub Actions workflow runs, their jobs and job logs (see actions.go)
//	new-pr.json  optional: what `pr create` gives a new pull request besides its number, title, body, author,
//	             head and base: {"default": PR, "by_head": {"<head>": PR}} (see create.go)
//
// A merge marks the pull request merged in its file, so it is no longer open but `pr view` and
// `pr list --state all` still give it, with its state; an update-branch of a pull
// request whose "update_conflict" is set fails as a conflict. With $FAKEGH_REMOTE set to a bare repository,
// the head commit of a pull request is read from its branch there, and with "merge_in_remote" in repo.json a
// merge also merges the head into the base branch there (create.go). A pull request is named by its number,
// "#<n>" or its URL.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Environment variables fakegh reads.
const (
	DirEnv    = "FAKEGH_DIR"
	RemoteEnv = "FAKEGH_REMOTE"
)

// User is user.json: who gh is signed in as.
type User struct {
	Login     string `json:"login"`
	SignedOut bool   `json:"signed_out,omitempty"`
}

// Repo is repo.json.
type Repo struct {
	NameWithOwner string `json:"name_with_owner"`
	DefaultBranch string `json:"default_branch,omitempty"` // "main" when not set
	// MergeInRemote makes `pr merge` merge the head into the base branch of the bare repository in
	// $FAKEGH_REMOTE, as GitHub would; a merge that conflicts is refused (create.go).
	MergeInRemote bool `json:"merge_in_remote,omitempty"`
	// OwnerType is the type of the repository's owner in `gh api repos/{owner}/{repo}`: "User" (the default)
	// or "Organization".
	OwnerType string `json:"owner_type,omitempty"`
}

// PR is pr-<n>.json: one pull request with what GitHub would say about it.
type PR struct {
	Number         int               `json:"number"`
	Title          string            `json:"title"`
	Body           string            `json:"body,omitempty"`
	Author         string            `json:"author"`
	Head           string            `json:"head"`
	Base           string            `json:"base"`
	HeadSHA        string            `json:"head_sha,omitempty"`
	Fork           bool              `json:"fork,omitempty"`
	Draft          bool              `json:"draft,omitempty"`
	Mergeable      string            `json:"mergeable,omitempty"` // MERGEABLE (default), CONFLICTING, UNKNOWN
	State          string            `json:"state,omitempty"`     // open (default), merged, closed
	PushedAt       time.Time         `json:"pushed_at"`           // the head commit's date
	Reviews        []Review          `json:"reviews,omitempty"`
	Comments       []Comment         `json:"comments,omitempty"`
	Checks         []Check           `json:"checks,omitempty"`
	Logs           map[string]string `json:"logs,omitempty"` // failed log by run id
	UpdateConflict bool              `json:"update_conflict,omitempty"`
	// MergeState is mergeStateStatus in `pr view --json` (ci.go): BEHIND, CLEAN (the default), BLOCKED...
	// An update of the branch clears it.
	MergeState string `json:"merge_state,omitempty"`
	// AfterUpdate, when set, are the checks of the pull request once its branch is updated (the new checks
	// that run on the updated head).
	AfterUpdate []Check `json:"after_update,omitempty"`
	// Requested are the logins still requested to review it (GET pulls/<n>/requested_reviewers).
	Requested []string `json:"requested,omitempty"`
	// RequestedGraphQL are logins only GraphQL's reviewRequests names as pending: the REST list leaves them out.
	RequestedGraphQL []string `json:"requested_graphql,omitempty"`
	// Copilot is a Copilot review still to come: it appears after a set number of reads (see requested.go).
	Copilot *CopilotLater `json:"copilot,omitempty"`
	// Files are the pull request's files (GET pulls/<n>/files); when empty they are the files changed from
	// the merge base of Base and Head in $FAKEGH_REMOTE, with their blobs in the head (viewed.go).
	Files []PRFile `json:"files,omitempty"`
	// Viewed are the files the signed-in user marked viewed, each with its blob when marked: a file whose
	// blob changed since reads UNVIEWED again.
	Viewed map[string]string `json:"viewed,omitempty"`
	// MarkFails are the paths markFileAsViewed refuses.
	MarkFails []string `json:"mark_fails,omitempty"`
}

// Review is one submitted review.
type Review struct {
	Author string    `json:"author"`
	Bot    bool      `json:"bot,omitempty"`
	State  string    `json:"state"` // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED
	Body   string    `json:"body,omitempty"`
	At     time.Time `json:"at"`
}

// Comment is a conversation comment (no thread) or a review comment in a thread.
type Comment struct {
	ID       int64     `json:"id"`
	Thread   string    `json:"thread,omitempty"`
	Author   string    `json:"author"`
	Bot      bool      `json:"bot,omitempty"`
	Path     string    `json:"path,omitempty"`
	Line     int       `json:"line,omitempty"`
	Body     string    `json:"body"`
	At       time.Time `json:"at"`
	Resolved bool      `json:"resolved,omitempty"`
}

// Check is one check of the head commit; State is pass, fail, pending or skipped.
type Check struct {
	Name  string `json:"name"`
	State string `json:"state"`
	RunID string `json:"run_id,omitempty"`
	Job   string `json:"job,omitempty"` // the job (check run) id; "" means the same as RunID
	// Blocked makes the check one that never started: it fails, its job has no steps and this is its
	// annotation, as GitHub words it (for example "The job was not started because recent account payments
	// have failed or your spending limit needs to be increased.").
	Blocked     string   `json:"blocked,omitempty"`
	Annotations []string `json:"annotations,omitempty"` // further annotation messages of the check
	// Rerun is the state the check takes when its run's jobs are re-run (`gh run rerun`, ci.go); "" fails
	// again. A re-run uses it up.
	Rerun string `json:"rerun,omitempty"`
}

// job returns the check's job id: Job, else RunID.
func (c Check) job() string {
	if c.Job != "" {
		return c.Job
	}
	return c.RunID
}

// Change is one line of changes.jsonl.
type Change struct {
	Op     string `json:"op"` // reply, resolve, request_review, update_branch, set_base, merge, comment, create, dispatch, mark_viewed, rerun
	Number int    `json:"number,omitempty"`
	Thread string `json:"thread,omitempty"`
	Body   string `json:"body,omitempty"`
	Login  string `json:"login,omitempty"`
	Method string `json:"method,omitempty"`
	Delete bool   `json:"delete_branch,omitempty"`
	Base   string `json:"base,omitempty"`  // set_base: the new base branch; create: the base; dispatch: the ref
	Head   string `json:"head,omitempty"`  // create: the head branch
	Title  string `json:"title,omitempty"` // create: the title; dispatch: the workflow file
	Path   string `json:"path,omitempty"`  // mark_viewed: the file marked viewed
	Run    string `json:"run,omitempty"`   // rerun: the workflow run re-run
}

func main() { os.Exit(run(os.Args[1:], os.Getenv(DirEnv), os.Stdout, os.Stderr)) }

// fake is one call of fakegh.
type fake struct {
	dir    string
	stdout io.Writer
	stderr io.Writer
}

// run answers one gh call and returns its exit status.
func run(args []string, dir string, stdout, stderr io.Writer) int {
	if dir == "" {
		fmt.Fprintf(stderr, "fakegh: set %s to the folder of its JSON files\n", DirEnv)
		return 2
	}
	f := &fake{dir: dir, stdout: stdout, stderr: stderr}
	unlock, err := f.lock()
	if err != nil {
		fmt.Fprintf(stderr, "fakegh: %v\n", err)
		return 2
	}
	defer unlock()
	f.appendJSON("calls.jsonl", map[string]any{"time": time.Now().UTC().Format(time.RFC3339Nano), "argv": args})
	code, err := f.do(args)
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// lock takes an exclusive lock on the folder, so concurrent calls read and write the files one at a time.
func (f *fake) lock() (func(), error) {
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return nil, err
	}
	l, err := os.OpenFile(filepath.Join(f.dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		l.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(l.Fd()), syscall.LOCK_UN); l.Close() }, nil
}

func (f *fake) appendJSON(name string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	file, err := os.OpenFile(filepath.Join(f.dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.Write(append(b, '\n'))
}

func (f *fake) change(c Change) { f.appendJSON("changes.jsonl", c) }

func (f *fake) print(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f.stdout, string(b))
	return err
}

// errSignedOut is gh's answer when nobody is signed in; gh exits 4.
var errSignedOut = errors.New("You are not logged into any GitHub hosts. To log in, run: gh auth login")

// do dispatches one call.
func (f *fake) do(args []string) (int, error) {
	if len(args) >= 1 && args[len(args)-1] == "--help" {
		return 0, f.help(args)
	}
	u, err := f.user()
	if err != nil {
		return 1, err
	}
	if u.SignedOut {
		return 4, errSignedOut
	}
	if len(args) < 2 {
		return 1, fmt.Errorf("fakegh: unknown command %q", strings.Join(args, " "))
	}
	switch args[0] + " " + args[1] {
	case "auth status":
		_, err := fmt.Fprintf(f.stdout, "github.com\n  ✓ Logged in to github.com account %s (fakegh)\n", u.Login)
		return 0, err
	case "repo view":
		r, err := f.repo()
		if err != nil {
			return 1, err
		}
		def := r.DefaultBranch
		if def == "" {
			def = "main"
		}
		return 0, f.print(map[string]any{"nameWithOwner": r.NameWithOwner, "defaultBranchRef": map[string]string{"name": def}})
	case "pr create":
		return f.create(args[2:], u)
	case "pr list":
		return f.prList(args[2:])
	case "pr view":
		return f.prView(args[2:])
	case "pr checks":
		return f.prChecks(args[2:])
	case "pr update-branch":
		return f.updateBranch(args[2:])
	case "pr edit":
		return f.edit(args[2:])
	case "pr merge":
		return f.merge(args[2:])
	case "pr comment":
		return f.comment(args[2:])
	case "run view":
		return f.runView(args[2:])
	case "run rerun":
		return f.rerun(args[2:])
	case "workflow run":
		return f.workflowRun(args[2:])
	}
	if args[0] == "api" {
		return f.api(args[1:], u)
	}
	return 1, fmt.Errorf("fakegh: unknown command %q", strings.Join(args, " "))
}

// help answers the --help that doctor reads.
func (f *fake) help(args []string) error {
	if len(args) >= 2 && args[0] == "pr" && args[1] == "edit" {
		_, err := fmt.Fprintln(f.stdout, "Edit a pull request.\n\nFLAGS\n      --add-reviewer login   Add reviewers by their login.")
		return err
	}
	_, err := fmt.Fprintln(f.stdout, "fakegh: a stand-in for gh in tests")
	return err
}

// ---- the files ----

func (f *fake) readJSON(name string, v any) error {
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("fakegh: %s: %v", name, err)
	}
	return nil
}

func (f *fake) user() (User, error) {
	var u User
	err := f.readJSON("user.json", &u)
	if errors.Is(err, os.ErrNotExist) {
		return User{SignedOut: true}, nil
	}
	return u, err
}

func (f *fake) repo() (Repo, error) {
	var r Repo
	err := f.readJSON("repo.json", &r)
	if errors.Is(err, os.ErrNotExist) {
		return Repo{NameWithOwner: "octo-user/example-app", DefaultBranch: "main"}, nil
	}
	return r, err
}

func prFile(n int) string { return fmt.Sprintf("pr-%d.json", n) }

// prs returns every pull request of the folder, by number.
func (f *fake) prs() ([]PR, error) {
	files, err := filepath.Glob(filepath.Join(f.dir, "pr-*.json"))
	if err != nil {
		return nil, err
	}
	var out []PR
	for _, file := range files {
		var p PR
		if err := f.readJSON(filepath.Base(file), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

func (f *fake) pr(arg string) (PR, error) {
	s := strings.TrimPrefix(arg, "#")
	if i := strings.LastIndex(s, "/pull/"); i >= 0 {
		s = strings.TrimRight(s[i+len("/pull/"):], "/")
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return PR{}, fmt.Errorf("fakegh: %q is not a pull request number", arg)
	}
	var p PR
	if err := f.readJSON(prFile(n), &p); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return PR{}, fmt.Errorf("GraphQL: Could not resolve to a PullRequest with the number of %d. (repository.pullRequest)", n)
		}
		return PR{}, err
	}
	return p, nil
}

func (f *fake) savePR(p PR) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(f.dir, prFile(p.Number)), b, 0o644)
}

func open(p PR) bool { return p.State == "" || p.State == "open" }

// ---- pull requests ----

type author struct {
	Login string `json:"login"`
}

type ghPR struct {
	ID                string `json:"id"`
	Number            int    `json:"number"`
	URL               string `json:"url"`
	Title             string `json:"title"`
	Body              string `json:"body"`
	Author            author `json:"author"`
	HeadRefName       string `json:"headRefName"`
	BaseRefName       string `json:"baseRefName"`
	HeadRefOid        string `json:"headRefOid"`
	IsCrossRepository bool   `json:"isCrossRepository"`
	IsDraft           bool   `json:"isDraft"`
	Mergeable         string `json:"mergeable"`
	State             string `json:"state"`
}

func (f *fake) gh(p PR) ghPR {
	r, _ := f.repo()
	m := strings.ToUpper(p.Mergeable)
	if m == "" {
		m = "MERGEABLE"
	}
	sha := p.HeadSHA
	if remote := os.Getenv(RemoteEnv); sha == "" && remote != "" {
		if out, err := exec.Command("git", "--git-dir", remote, "rev-parse", "refs/heads/"+p.Head).Output(); err == nil {
			sha = strings.TrimSpace(string(out))
		}
	}
	state := strings.ToUpper(p.State)
	if state == "" {
		state = "OPEN"
	}
	return ghPR{ID: nodeID(p.Number), Number: p.Number, URL: fmt.Sprintf("https://github.com/%s/pull/%d", r.NameWithOwner, p.Number),
		Title: p.Title, Body: p.Body, Author: author{p.Author}, HeadRefName: p.Head, BaseRefName: p.Base,
		HeadRefOid: sha, IsCrossRepository: p.Fork, IsDraft: p.Draft, Mergeable: m, State: state}
}

// flagValue returns the value of a flag in args ("--author x" or "--author=x").
func flagValue(args []string, name string) (string, bool) {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1], true
		}
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v, true
		}
	}
	return "", false
}

func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == name {
			return true
		}
	}
	return false
}

// prList answers `gh pr list` with --author, --head, --state (open by default; closed, merged or all) and
// --limit. As gh, it lists the newest first when a head branch is asked for.
func (f *fake) prList(args []string) (int, error) {
	prs, err := f.prs()
	if err != nil {
		return 1, err
	}
	who, _ := flagValue(args, "--author")
	head, byHead := flagValue(args, "--head")
	state, _ := flagValue(args, "--state")
	limit := -1
	if v, ok := flagValue(args, "--limit"); ok {
		if limit, err = strconv.Atoi(v); err != nil {
			return 1, fmt.Errorf("fakegh: --limit %q is not a number", v)
		}
	}
	if byHead {
		sort.SliceStable(prs, func(i, j int) bool { return prs[i].Number > prs[j].Number })
	}
	out := []ghPR{}
	for _, p := range prs {
		if !inState(p, state) || (who != "" && p.Author != who) || (byHead && p.Head != head) {
			continue
		}
		if limit >= 0 && len(out) >= limit {
			break
		}
		out = append(out, f.gh(p))
	}
	return 0, f.print(out)
}

// inState reports whether p is listed by `--state state`: open when state is empty.
func inState(p PR, state string) bool {
	switch state {
	case "all":
		return true
	case "", "open":
		return open(p)
	case "closed": // as on GitHub, a merged pull request is closed too
		return !open(p)
	default:
		return strings.EqualFold(p.State, state)
	}
}

func (f *fake) prView(args []string) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("fakegh: pr view needs a number")
	}
	p, err := f.pr(args[0])
	if err != nil {
		return 1, err
	}
	fields, _ := flagValue(args, "--json")
	if fields == "commits" {
		return 0, f.print(map[string]any{"commits": []map[string]any{{"committedDate": p.PushedAt}}})
	}
	if wantsState(fields) {
		return 0, f.prState(p)
	}
	return 0, f.print(f.gh(p))
}

func (f *fake) prChecks(args []string) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("fakegh: pr checks needs a number")
	}
	p, err := f.pr(args[0])
	if err != nil {
		return 1, err
	}
	if len(p.Checks) == 0 {
		return 1, fmt.Errorf("no checks reported on the '%s' branch", p.Head)
	}
	type ghCheck struct {
		Name   string `json:"name"`
		State  string `json:"state"`
		Bucket string `json:"bucket"`
		Link   string `json:"link"`
	}
	r, _ := f.repo()
	var out []ghCheck
	code := 0
	for _, c := range p.Checks {
		g := ghCheck{Name: c.Name}
		state := c.State
		if c.Blocked != "" {
			state = "fail"
		}
		switch state {
		case "pass":
			g.State, g.Bucket = "SUCCESS", "pass"
		case "fail":
			g.State, g.Bucket, code = "FAILURE", "fail", 1
		case "skipped":
			g.State, g.Bucket = "SKIPPED", "skipping"
		default:
			g.State, g.Bucket = "IN_PROGRESS", "pending"
			if code == 0 {
				code = 8
			}
		}
		if c.RunID != "" {
			g.Link = fmt.Sprintf("https://github.com/%s/actions/runs/%s/job/%s", r.NameWithOwner, c.RunID, c.job())
		}
		out = append(out, g)
	}
	return code, f.print(out)
}

// comment answers `pr comment <n> --body <text>` (or --body=<text>) and records it.
func (f *fake) comment(args []string) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("fakegh: pr comment needs a number")
	}
	body, ok := flagValue(args, "--body")
	if !ok {
		return 1, errors.New("fakegh: only pr comment <n> --body <text> is known")
	}
	p, err := f.pr(args[0])
	if err != nil {
		return 1, err
	}
	f.change(Change{Op: "comment", Number: p.Number, Body: body})
	r, _ := f.repo()
	_, err = fmt.Fprintf(f.stdout, "https://github.com/%s/pull/%d#issuecomment-%d\n", r.NameWithOwner, p.Number, time.Now().UnixNano())
	return 0, err
}

// check finds the check of any pull request whose job id is job.
func (f *fake) check(job string) (Check, bool, error) {
	prs, err := f.prs()
	if err != nil {
		return Check{}, false, err
	}
	for _, p := range prs {
		for _, c := range p.Checks {
			if c.RunID != "" && c.job() == job {
				return c, true, nil
			}
		}
	}
	return Check{}, false, nil
}

// annotations answers the annotations of a check run.
func (f *fake) annotations(job string) (int, error) {
	c, ok, err := f.check(job)
	if err != nil {
		return 1, err
	}
	if !ok {
		return 1, errors.New("Not Found (HTTP 404)")
	}
	type annotation struct {
		Path    string `json:"path"`
		Level   string `json:"annotation_level"`
		Title   string `json:"title"`
		Message string `json:"message"`
	}
	out := []annotation{}
	if c.Blocked != "" {
		out = append(out, annotation{".github", "failure", "", c.Blocked})
	}
	for _, m := range c.Annotations {
		out = append(out, annotation{".github", "failure", "", m})
	}
	return 0, f.print(out)
}

// job answers the job of a check run: no steps when the check never started, else one step in its state.
func (f *fake) job(job string) (int, error) {
	c, ok, err := f.check(job)
	if err != nil {
		return 1, err
	}
	if !ok {
		return 1, errors.New("Not Found (HTTP 404)")
	}
	type step struct {
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion,omitempty"`
		Number     int    `json:"number"`
	}
	steps := []step{}
	status, conclusion := "completed", "failure"
	switch {
	case c.Blocked != "":
	case c.State == "pass":
		conclusion = "success"
		steps = append(steps, step{"Run checks", "completed", "success", 1})
	case c.State == "skipped":
		conclusion = "skipped"
	case c.State == "fail":
		steps = append(steps, step{"Run checks", "completed", "failure", 1})
	default:
		status, conclusion = "in_progress", ""
		steps = append(steps, step{"Run checks", "in_progress", "", 1})
	}
	return 0, f.print(map[string]any{"id": job, "run_id": c.RunID, "name": c.Name, "status": status,
		"conclusion": conclusion, "steps": steps})
}

func (f *fake) runView(args []string) (int, error) {
	if len(args) == 0 || !hasFlag(args, "--log-failed") {
		return 1, errors.New("fakegh: only run view <id> --log-failed is known")
	}
	prs, err := f.prs()
	if err != nil {
		return 1, err
	}
	for _, p := range prs {
		if l, ok := p.Logs[args[0]]; ok {
			_, err := fmt.Fprint(f.stdout, l)
			return 0, err
		}
	}
	return 1, fmt.Errorf("could not find any workflow run with ID %s", args[0])
}

func (f *fake) updateBranch(args []string) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("fakegh: pr update-branch needs a number")
	}
	p, err := f.pr(args[0])
	if err != nil {
		return 1, err
	}
	f.change(Change{Op: "update_branch", Number: p.Number})
	if p.UpdateConflict {
		return 1, errors.New("Cannot update PR branch due to conflicts")
	}
	p.Mergeable = "MERGEABLE"
	p.MergeState = ""
	if p.AfterUpdate != nil {
		p.Checks, p.AfterUpdate = p.AfterUpdate, nil
	}
	return 0, f.savePR(p)
}

// edit answers `gh pr edit N` with --base B (it points the pull request at B), --title, --body-file and
// --add-reviewer (each login, or several split by commas, is recorded as a change request_review; as the REST
// request does, it leaves "requested" alone, which a test sets itself; Copilot reviews at once, see
// copilotAnswers), and prints the pull request's URL as gh does.
func (f *fake) edit(args []string) (int, error) {
	base, hasBase := flagValue(args, "--base")
	title, hasTitle := flagValue(args, "--title")
	bodyFile, hasBody := flagValue(args, "--body-file")
	reviewers := flagValues(args, "--add-reviewer")
	if len(args) == 0 || (hasBase && base == "") || (!hasBase && !hasTitle && !hasBody && len(reviewers) == 0) {
		return 1, fmt.Errorf("fakegh: unknown command %q", "pr edit "+strings.Join(args, " "))
	}
	p, err := f.pr(args[0])
	if err != nil {
		return 1, err
	}
	if !open(p) {
		return 1, fmt.Errorf("Pull request #%d is not open", p.Number)
	}
	if hasBody {
		b, err := os.ReadFile(bodyFile)
		if err != nil {
			return 1, fmt.Errorf("fakegh: --body-file: %v", err)
		}
		p.Body = string(b)
	}
	if hasTitle {
		p.Title = title
	}
	if hasBase {
		f.change(Change{Op: "set_base", Number: p.Number, Base: base})
		p.Base = base
	}
	for _, r := range reviewers {
		f.change(Change{Op: "request_review", Number: p.Number, Login: r})
		p.copilotAnswers(r)
	}
	if err := f.savePR(p); err != nil {
		return 1, err
	}
	_, err = fmt.Fprintln(f.stdout, f.gh(p).URL)
	return 0, err
}

// flagValues returns every value of a repeatable flag, each split at commas.
func flagValues(args []string, name string) []string {
	var out []string
	for i, a := range args {
		v, ok := strings.CutPrefix(a, name+"=")
		if !ok && a == name && i+1 < len(args) {
			v, ok = args[i+1], true
		}
		if !ok {
			continue
		}
		for _, x := range strings.Split(v, ",") {
			if x = strings.TrimSpace(x); x != "" {
				out = append(out, x)
			}
		}
	}
	return out
}

var mergeMethods = map[string]string{"--squash": "squash", "--merge": "merge", "--rebase": "rebase"}

func (f *fake) merge(args []string) (int, error) {
	if len(args) == 0 {
		return 1, errors.New("fakegh: pr merge needs a number")
	}
	if hasFlag(args, "--admin") {
		return 1, errors.New("fakegh: --admin is never allowed")
	}
	p, err := f.pr(args[0])
	if err != nil {
		return 1, err
	}
	if !open(p) {
		return 1, fmt.Errorf("Pull request #%d is not open", p.Number)
	}
	method := ""
	for flag, m := range mergeMethods {
		if hasFlag(args, flag) {
			method = m
		}
	}
	if method == "" {
		return 1, errors.New("fakegh: pr merge needs --squash, --merge or --rebase when not interactive")
	}
	if r, err := f.repo(); err == nil && r.MergeInRemote {
		if err := mergeInRemote(p, method); err != nil {
			return 1, err
		}
	}
	f.change(Change{Op: "merge", Number: p.Number, Method: method, Delete: hasFlag(args, "--delete-branch")})
	p.State = "merged"
	return 0, f.savePR(p)
}

// ---- gh api ----

var (
	reviewsPath  = regexp.MustCompile(`^repos/[^/]+/[^/]+/pulls/(\d+)/reviews(\?.*)?$`)
	commentsPath = regexp.MustCompile(`^repos/[^/]+/[^/]+/issues/(\d+)/comments(\?.*)?$`)
	requestPath  = regexp.MustCompile(`^repos/[^/]+/[^/]+/pulls/(\d+)/requested_reviewers$`)
	annotPath    = regexp.MustCompile(`^repos/[^/]+/[^/]+/check-runs/(\d+)/annotations(\?.*)?$`)
	jobPath      = regexp.MustCompile(`^repos/[^/]+/[^/]+/actions/jobs/(\d+)$`)
	repoPath     = regexp.MustCompile(`^repos/[^/]+/[^/]+$`)
)

// apiCall is a parsed `gh api` call.
type apiCall struct {
	endpoint string
	method   string
	fields   map[string]string // -f and -F
	jq       string            // --jq or -q
}

func parseAPI(args []string) (apiCall, error) {
	c := apiCall{method: "GET", fields: map[string]string{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "--paginate":
		case "--jq", "-q":
			if i+1 >= len(args) {
				return c, fmt.Errorf("fakegh: %s needs an expression", a)
			}
			i++
			c.jq = args[i]
		case "--method", "-X":
			if i+1 >= len(args) {
				return c, errors.New("fakegh: --method needs a value")
			}
			i++
			c.method = strings.ToUpper(args[i])
		case "-f", "-F", "--field", "--raw-field":
			if i+1 >= len(args) {
				return c, fmt.Errorf("fakegh: %s needs a key=value", a)
			}
			i++
			k, v, _ := strings.Cut(args[i], "=")
			c.fields[k] = v
		default:
			if strings.HasPrefix(a, "-") {
				return c, fmt.Errorf("fakegh: unknown api flag %s", a)
			}
			c.endpoint = a
		}
	}
	if len(c.fields) > 0 && c.method == "GET" && c.endpoint != "graphql" {
		c.method = "POST"
	}
	return c, nil
}

type restUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func ruser(login string, bot bool) restUser {
	if bot {
		return restUser{login, "Bot"}
	}
	return restUser{login, "User"}
}

func (f *fake) api(args []string, u User) (int, error) {
	c, err := parseAPI(args)
	if err != nil {
		return 1, err
	}
	if c.endpoint == "user" {
		return 0, f.print(map[string]string{"login": u.Login, "type": "User"})
	}
	if c.endpoint == "graphql" {
		return f.graphql(c)
	}
	if repoPath.MatchString(c.endpoint) && c.method == "GET" {
		r, err := f.repo()
		if err != nil {
			return 1, err
		}
		owner, _, _ := strings.Cut(r.NameWithOwner, "/")
		typ := r.OwnerType
		if typ == "" {
			typ = "User"
		}
		return 0, f.print(map[string]any{"full_name": r.NameWithOwner, "owner": restUser{owner, typ}})
	}
	if code, ok, err := f.ciAPI(c); ok {
		return code, err
	}
	if code, ok, err := f.actions(c); ok {
		return code, err
	}
	if m := annotPath.FindStringSubmatch(c.endpoint); m != nil && c.method == "GET" {
		if code, ok, err := f.jobAnnotations(m[1]); ok || err != nil {
			return code, err
		}
		return f.annotations(m[1])
	}
	if m := jobPath.FindStringSubmatch(c.endpoint); m != nil && c.method == "GET" {
		return f.job(m[1])
	}
	if m := filesPath.FindStringSubmatch(c.endpoint); m != nil && c.method == "GET" {
		return f.prFiles(m[1])
	}
	if m := reviewsPath.FindStringSubmatch(c.endpoint); m != nil && c.method == "GET" {
		p, err := f.pr(m[1])
		if err != nil {
			return 1, err
		}
		type rev struct {
			User        restUser  `json:"user"`
			State       string    `json:"state"`
			Body        string    `json:"body"`
			SubmittedAt time.Time `json:"submitted_at"`
		}
		out := []rev{}
		for _, r := range p.Reviews {
			out = append(out, rev{ruser(r.Author, r.Bot), strings.ToUpper(r.State), r.Body, r.At})
		}
		return 0, f.print(out)
	}
	if m := commentsPath.FindStringSubmatch(c.endpoint); m != nil {
		p, err := f.pr(m[1])
		if err != nil {
			return 1, err
		}
		if c.method == "POST" {
			f.change(Change{Op: "reply", Number: p.Number, Body: c.fields["body"]})
			return 0, f.print(map[string]any{"id": time.Now().UnixNano()})
		}
		type cm struct {
			ID        int64     `json:"id"`
			User      restUser  `json:"user"`
			Body      string    `json:"body"`
			CreatedAt time.Time `json:"created_at"`
		}
		out := []cm{}
		for _, x := range p.Comments {
			if x.Thread == "" {
				out = append(out, cm{x.ID, ruser(x.Author, x.Bot), x.Body, x.At})
			}
		}
		return 0, f.print(out)
	}
	if m := requestPath.FindStringSubmatch(c.endpoint); m != nil && c.method == "GET" {
		return f.requested(m[1])
	}
	if m := requestPath.FindStringSubmatch(c.endpoint); m != nil && c.method == "POST" {
		p, err := f.pr(m[1])
		if err != nil {
			return 1, err
		}
		f.change(Change{Op: "request_review", Number: p.Number, Login: c.fields["reviewers[]"]})
		return 0, f.print(map[string]any{"number": p.Number})
	}
	return 1, fmt.Errorf("fakegh: unknown api call %s %s", c.method, c.endpoint)
}

// graphql answers the GraphQL documents of internal/forge: the review threads, the review requests, a reply, a resolve, the viewed
// state of a pull request's files and markFileAsViewed (viewed.go).
func (f *fake) graphql(c apiCall) (int, error) {
	q := c.fields["query"]
	switch {
	case strings.Contains(q, "markFileAsViewed"):
		return f.markViewed(c)
	case strings.Contains(q, "viewerViewedState"):
		return f.viewedState(c)
	case strings.Contains(q, "addPullRequestReviewThreadReply"):
		n, err := f.threadPR(c.fields["thread"])
		if err != nil {
			return 1, err
		}
		f.change(Change{Op: "reply", Number: n, Thread: c.fields["thread"], Body: c.fields["body"]})
		return 0, f.print(map[string]any{"data": map[string]any{"addPullRequestReviewThreadReply": map[string]any{"comment": map[string]any{"id": "c"}}}})
	case strings.Contains(q, "resolveReviewThread"):
		n, err := f.threadPR(c.fields["thread"])
		if err != nil {
			return 1, err
		}
		f.change(Change{Op: "resolve", Number: n, Thread: c.fields["thread"]})
		p, _ := f.pr(strconv.Itoa(n))
		for i := range p.Comments {
			if p.Comments[i].Thread == c.fields["thread"] {
				p.Comments[i].Resolved = true
			}
		}
		if err := f.savePR(p); err != nil {
			return 1, err
		}
		return 0, f.print(map[string]any{"data": map[string]any{"resolveReviewThread": map[string]any{"thread": map[string]any{"isResolved": true}}}})
	case strings.Contains(q, "reviewRequests"):
		return f.reviewRequests(c)
	case strings.Contains(q, "reviewThreads"):
		p, err := f.pr(c.fields["number"])
		if err != nil {
			return 1, err
		}
		return 0, f.print(threads(p))
	}
	return 1, errors.New("fakegh: unknown GraphQL document")
}

// threadPR finds the pull request a review thread belongs to.
func (f *fake) threadPR(thread string) (int, error) {
	prs, err := f.prs()
	if err != nil {
		return 0, err
	}
	for _, p := range prs {
		for _, c := range p.Comments {
			if thread != "" && c.Thread == thread {
				return p.Number, nil
			}
		}
	}
	return 0, fmt.Errorf("GraphQL: Could not resolve to a node with the global id of '%s'", thread)
}

// threads is the GraphQL answer listing a pull request's review threads with their comments.
func threads(p PR) map[string]any {
	var order []string
	byThread := map[string][]Comment{}
	for _, c := range p.Comments {
		if c.Thread == "" {
			continue
		}
		if _, ok := byThread[c.Thread]; !ok {
			order = append(order, c.Thread)
		}
		byThread[c.Thread] = append(byThread[c.Thread], c)
	}
	nodes := []any{}
	for _, t := range order {
		cs := byThread[t]
		resolved := false
		var comments []any
		for _, c := range cs {
			resolved = resolved || c.Resolved
			typ := "User"
			if c.Bot {
				typ = "Bot"
			}
			comments = append(comments, map[string]any{"databaseId": c.ID, "author": map[string]any{"login": c.Author, "__typename": typ},
				"body": c.Body, "createdAt": c.At, "path": c.Path, "line": c.Line})
		}
		nodes = append(nodes, map[string]any{"id": t, "isResolved": resolved, "path": cs[0].Path, "line": cs[0].Line,
			"comments": map[string]any{"nodes": comments}})
	}
	return map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{
		"reviewThreads": map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil}, "nodes": nodes}}}}}
}
