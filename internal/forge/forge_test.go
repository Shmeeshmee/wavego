package forge

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const root = "/home/user/example-app"

func fake() (*core.FakeRunner, core.Forge) {
	r := &core.FakeRunner{}
	return r, New(root, r)
}

func ok(out string) core.Response { return core.Response{Stdout: out} }

// argsOf returns the args of the only call whose line starts with prefix.
func argsOf(t *testing.T, r *core.FakeRunner, prefix string) []string {
	t.Helper()
	var found []core.Call
	for _, c := range r.Calls() {
		if strings.HasPrefix(c.Line(), prefix) {
			found = append(found, c)
		}
	}
	if len(found) != 1 {
		t.Fatalf("calls starting %q: %d, want 1; all: %q", prefix, len(found), r.Lines())
	}
	if found[0].Dir != root || found[0].Name != "gh" {
		t.Fatalf("call ran %s in %s", found[0].Name, found[0].Dir)
	}
	return found[0].Args
}

func has(args []string, s string) bool {
	for _, a := range args {
		if a == s {
			return true
		}
	}
	return false
}

// noForce fails when any gh call so far forced or used administrator rights.
func noForce(t *testing.T, r *core.FakeRunner) {
	t.Helper()
	for _, l := range r.Lines() {
		for _, bad := range []string{"--force", "--admin", "-f force", "force=true"} {
			if strings.Contains(l, bad) {
				t.Errorf("call %q contains %q", l, bad)
			}
		}
	}
}

const prJSON = `{"author":{"id":"MDQ6VXNlcjE=","is_bot":false,"login":"octo-user","name":"Octo User"},
"baseRefName":"main","body":"Adds the thing.\n","headRefName":"feat/demo","headRefOid":"0123abcd",
"isCrossRepository":false,"isDraft":false,"mergeable":"MERGEABLE","number":12,"state":"OPEN","title":"Add the thing",
"url":"https://github.com/octo-org/example-app/pull/12"}`

func TestMe(t *testing.T) {
	r, f := fake()
	r.On("gh api user", ok(`{"login":"octo-user","id":1,"type":"User","site_admin":false}`))
	got, err := f.Me()
	if err != nil || got != "octo-user" {
		t.Fatalf("Me = %q, %v", got, err)
	}
}

func TestOpenAndGet(t *testing.T) {
	r, f := fake()
	other := strings.NewReplacer(`"number":12`, `"number":13`, `"MERGEABLE"`, `"CONFLICTING"`,
		`"isCrossRepository":false`, `"isCrossRepository":true`, `"isDraft":false`, `"isDraft":true`,
		`"headRefName":"feat/demo"`, `"headRefName":"feat/demo-2"`, `"baseRefName":"main"`, `"baseRefName":"feat/demo"`).Replace(prJSON)
	r.On("gh pr list", ok("["+prJSON+","+other+"]\n"))
	prs, err := f.Open("octo-user")
	if err != nil {
		t.Fatal(err)
	}
	want := core.PullRequest{Number: 12, URL: "https://github.com/octo-org/example-app/pull/12", Title: "Add the thing",
		Body: "Adds the thing.\n", Author: "octo-user", Head: "feat/demo", Base: "main", HeadSHA: "0123abcd",
		Mergeable: core.MergeableYes, State: core.PRStateOpen}
	if len(prs) != 2 || prs[0] != want {
		t.Fatalf("Open = %+v", prs)
	}
	if p := prs[1]; p.Number != 13 || !p.FromFork || !p.Draft || p.Mergeable != core.MergeableConflict || p.Base != "feat/demo" {
		t.Errorf("second = %+v", p)
	}
	args := argsOf(t, r, "gh pr list")
	if !has(args, "--author") || !has(args, "octo-user") || !has(args, "open") {
		t.Errorf("pr list args %q", args)
	}

	r.On("gh pr view 12", ok(strings.Replace(prJSON, `"MERGEABLE"`, `"UNKNOWN"`, 1)))
	p, err := f.Get(12)
	if err != nil || p.Number != 12 || p.Mergeable != core.MergeableUnknown || p.Head != "feat/demo" {
		t.Fatalf("Get = %+v, %v", p, err)
	}
}

func TestOpenNoneAndAnyAuthor(t *testing.T) {
	r, f := fake()
	r.On("gh pr list", ok("[]\n"))
	prs, err := f.Open("")
	if err != nil || len(prs) != 0 {
		t.Fatalf("Open = %v, %v", prs, err)
	}
	if has(argsOf(t, r, "gh pr list"), "--author") {
		t.Error("no author was asked for")
	}
}

const reviewsPage1 = `[{"id":1,"node_id":"PRR_1","user":{"login":"octo-user","id":1,"type":"User"},"body":"",
"state":"COMMENTED","submitted_at":"2026-12-01T10:00:00Z","commit_id":"0123abcd"},
{"id":2,"user":{"login":"copilot-pull-request-reviewer[bot]","id":2,"type":"Bot"},"body":"Copilot reviewed 3 files.",
"state":"COMMENTED","submitted_at":"2026-12-01T09:00:00Z"},
{"id":3,"user":{"login":"octo-user","id":1,"type":"User"},"body":"draft","state":"PENDING"}]`

const reviewsPage2 = `[{"id":4,"user":{"login":"reviewer-two","id":4,"type":"User"},"body":"Looks good",
"state":"APPROVED","submitted_at":"2026-12-02T08:00:00Z"},
{"id":5,"user":null,"body":"","state":"CHANGES_REQUESTED","submitted_at":"2026-12-02T09:00:00Z"},
{"id":6,"user":{"login":"reviewer-two","type":"User"},"body":"","state":"DISMISSED","submitted_at":"2026-12-02T10:00:00Z"}]`

func TestReviews(t *testing.T) {
	r, f := fake()
	r.On("gh api --paginate repos/{owner}/{repo}/pulls/12/reviews", ok(reviewsPage1+reviewsPage2))
	got, err := f.Reviews(12)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("Reviews = %+v (the pending one left out)", got)
	}
	if !got[0].Bot || got[0].Author != "copilot-pull-request-reviewer[bot]" {
		t.Errorf("oldest = %+v, want the bot", got[0])
	}
	if got[1].Bot || got[1].State != core.ReviewCommented || got[1].At != time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC) {
		t.Errorf("second = %+v", got[1])
	}
	if got[2].State != core.ReviewApproved || got[2].Body != "Looks good" {
		t.Errorf("third = %+v", got[2])
	}
	if got[3].State != core.ReviewChangesRequested || got[3].Author != "ghost" {
		t.Errorf("fourth = %+v", got[3])
	}
	if got[4].State != core.ReviewDismissed {
		t.Errorf("fifth = %+v", got[4])
	}
}

const issueComments = `[{"id":9001,"node_id":"IC_1","user":{"login":"octo-user","type":"User"},"body":"/land",
"created_at":"2026-12-02T11:00:00Z"},
{"id":9002,"user":{"login":"ci-helper[bot]","type":"Bot"},"body":"Coverage 81%","created_at":"2026-12-01T12:00:00Z"}]`

const threadsPage = `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":"Y3Vy"},
"nodes":[
 {"id":"PRRT_open","isResolved":false,"path":"internal/a.go","line":14,"originalLine":14,
  "comments":{"nodes":[
   {"databaseId":501,"author":{"login":"octo-user","__typename":"User"},"body":"Rename this.","createdAt":"2026-12-02T10:01:00Z","path":"internal/a.go","line":14,"originalLine":14},
   {"databaseId":502,"author":{"login":"copilot-pull-request-reviewer","__typename":"Bot"},"body":"Agreed.","createdAt":"2026-12-02T10:05:00Z","path":"internal/a.go","line":14,"originalLine":14}]}},
 {"id":"PRRT_done","isResolved":true,"path":"README.md","line":null,"originalLine":3,
  "comments":{"nodes":[
   {"databaseId":503,"author":null,"body":"Typo.","createdAt":"2026-12-01T08:00:00Z","path":"README.md","line":null,"originalLine":3}]}}
]}}}}}`

func TestComments(t *testing.T) {
	r, f := fake()
	r.On("gh api --paginate repos/{owner}/{repo}/issues/12/comments", ok(issueComments))
	r.On("gh api graphql --paginate", ok(threadsPage))
	got, err := f.Comments(12)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("Comments = %+v", got)
	}
	byID := map[string]core.Comment{}
	for i, c := range got {
		byID[c.ID] = c
		if i > 0 && c.At.Before(got[i-1].At) {
			t.Errorf("comments not oldest first: %+v", got)
		}
	}
	if c := byID["501"]; c.ThreadID != "PRRT_open" || c.Resolved || c.Path != "internal/a.go" || c.Line != 14 ||
		c.Author != "octo-user" || c.Bot || c.Body != "Rename this." {
		t.Errorf("501 = %+v", c)
	}
	if c := byID["502"]; c.ThreadID != "PRRT_open" || !c.Bot {
		t.Errorf("502 = %+v", c)
	}
	if c := byID["503"]; c.ThreadID != "PRRT_done" || !c.Resolved || c.Line != 3 || c.Author != "ghost" {
		t.Errorf("503 (outdated, resolved) = %+v", c)
	}
	if c := byID["9001"]; c.ThreadID != "" || c.Path != "" || c.Line != 0 || c.Body != "/land" || c.Bot {
		t.Errorf("9001 = %+v", c)
	}
	if c := byID["9002"]; !c.Bot {
		t.Errorf("9002 = %+v", c)
	}
	args := argsOf(t, r, "gh api graphql --paginate")
	for _, want := range []string{"owner={owner}", "name={repo}", "number=12"} {
		if !has(args, want) {
			t.Errorf("graphql args %q lack %q", args, want)
		}
	}
	if q := args[len(args)-1]; !strings.Contains(q, "$endCursor") || !strings.Contains(q, "isResolved") {
		t.Errorf("query %q", q)
	}
}

func TestCommentsGraphQLError(t *testing.T) {
	r, f := fake()
	r.On("gh api graphql", ok(`{"data":{"repository":{"pullRequest":null}},"errors":[{"message":"Could not resolve to a PullRequest"}]}`))
	if _, err := f.Comments(99); err == nil || !strings.Contains(err.Error(), "Could not resolve") {
		t.Fatalf("err = %v", err)
	}
}

// A pull request nobody has looked at: no reviews, no comments, no checks.
func TestUntouchedPullRequest(t *testing.T) {
	r, f := fake()
	r.On("gh api --paginate repos/{owner}/{repo}/pulls/7/reviews", ok("[]"))
	r.On("gh api --paginate repos/{owner}/{repo}/issues/7/comments", ok("[]"))
	r.On("gh api graphql --paginate", ok(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}}`))
	r.On("gh pr checks 7", core.Response{Stderr: "no checks reported on the 'feat/demo' branch\n", Exit: 1})
	rv, err := f.Reviews(7)
	if err != nil || rv == nil || len(rv) != 0 {
		t.Errorf("Reviews = %#v, %v", rv, err)
	}
	cm, err := f.Comments(7)
	if err != nil || cm == nil || len(cm) != 0 {
		t.Errorf("Comments = %#v, %v", cm, err)
	}
	ch, err := f.Checks(7)
	if err != nil || ch == nil || len(ch) != 0 {
		t.Errorf("Checks = %#v, %v", ch, err)
	}
	// An empty answer from gh is also none.
	r.On("gh pr checks 7", ok(""))
	if ch, err := f.Checks(7); err != nil || len(ch) != 0 {
		t.Errorf("Checks on empty = %#v, %v", ch, err)
	}
	r.On("gh pr checks 7", ok("[]\n"))
	if ch, err := f.Checks(7); err != nil || len(ch) != 0 {
		t.Errorf("Checks on [] = %#v, %v", ch, err)
	}
}

const checksJSON = `[
{"bucket":"pass","link":"https://github.com/octo-org/example-app/actions/runs/111/job/1","name":"test","state":"SUCCESS"},
{"bucket":"fail","link":"https://github.com/octo-org/example-app/actions/runs/222/job/2","name":"lint","state":"FAILURE"},
{"bucket":"pending","link":"https://github.com/octo-org/example-app/actions/runs/333/job/3","name":"e2e","state":"IN_PROGRESS"},
{"bucket":"skipping","link":"https://github.com/octo-org/example-app/actions/runs/444/job/4","name":"deploy","state":"SKIPPED"},
{"bucket":"cancel","link":"https://github.com/octo-org/example-app/actions/runs/555/job/5","name":"bench","state":"CANCELLED"},
{"bucket":"pass","link":"https://ci.example.com/build/9","name":"external","state":"SUCCESS"}]`

func TestChecks(t *testing.T) {
	r, f := fake()
	// gh pr checks exits 1 when a check failed (8 when one is pending) and still prints the JSON.
	r.On("gh pr checks 12", core.Response{Stdout: checksJSON, Exit: 1})
	got, err := f.Checks(12)
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Check{
		{Name: "test", State: core.CheckPass, RunID: "111"},
		{Name: "lint", State: core.CheckFail, RunID: "222"},
		{Name: "e2e", State: core.CheckPending, RunID: "333"},
		{Name: "deploy", State: core.CheckSkipped, RunID: "444"},
		{Name: "bench", State: core.CheckFail, RunID: "555"},
		{Name: "external", State: core.CheckPass, RunID: ""},
	}
	if len(got) != len(want) {
		t.Fatalf("Checks = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("check %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	r.On("gh pr checks 12", core.Response{Stderr: "GraphQL: Could not resolve to a PullRequest", Exit: 1})
	if _, err := f.Checks(12); err == nil {
		t.Error("a failure with no JSON is an error")
	}
}

func TestFailedLog(t *testing.T) {
	r, f := fake()
	log := "lint\tRun make lint\tline one\nlint\tRun make lint\tline two\nlint\tRun make lint\terror: unused x\n"
	r.On("gh run view 222 --log-failed", ok(log))
	got, err := f.FailedLog(core.Check{Name: "lint", State: core.CheckFail, RunID: "222"}, 0)
	if err != nil || got != log {
		t.Fatalf("FailedLog all = %q, %v", got, err)
	}
	got, err = f.FailedLog(core.Check{Name: "lint", RunID: "222"}, 40)
	if err != nil || got != "lint\tRun make lint\terror: unused x\n" {
		t.Fatalf("FailedLog tail = %q, %v", got, err)
	}
	if len(got) > 40 {
		t.Errorf("tail is %d bytes", len(got))
	}
	if _, err := f.FailedLog(core.Check{Name: "external"}, 100); err == nil || !strings.Contains(err.Error(), "no GitHub Actions run") {
		t.Errorf("no run id: %v", err)
	}
}

func TestTail(t *testing.T) {
	if got := tail("abcdef", 3); got != "def" {
		t.Errorf("tail = %q", got)
	}
	if got := tail("ab\ncd\nef\n", 5); got != "ef\n" {
		t.Errorf("tail = %q", got)
	}
	if got := tail("x", 5); got != "x" {
		t.Errorf("tail = %q", got)
	}
}

func TestLastPush(t *testing.T) {
	r, f := fake()
	r.On("gh pr view 12 --json commits", ok(`{"commits":[
{"authoredDate":"2026-12-01T09:00:00Z","committedDate":"2026-12-01T09:00:00Z","oid":"aaa","messageHeadline":"one"},
{"authoredDate":"2026-12-01T09:30:00Z","committedDate":"2026-12-02T07:15:00Z","oid":"bbb","messageHeadline":"two"}]}`))
	got, err := f.LastPush(12)
	if err != nil || !got.Equal(time.Date(2026, 12, 2, 7, 15, 0, 0, time.UTC)) {
		t.Fatalf("LastPush = %v, %v", got, err)
	}
	r.On("gh pr view 12 --json commits", ok(`{"commits":[]}`))
	if _, err := f.LastPush(12); err == nil {
		t.Error("no commits is an error")
	}
}

func TestReplyToReviewCommentGoesToItsThread(t *testing.T) {
	r, f := fake()
	r.On("gh api graphql", ok(`{"data":{"addPullRequestReviewThreadReply":{"comment":{"id":"PRRC_9"}}}}`))
	c := core.Comment{ID: "501", ThreadID: "PRRT_open", Author: "octo-user", Path: "internal/a.go", Line: 14, Body: "Rename this."}
	if err := f.Reply(12, c, "Renamed to count."); err != nil {
		t.Fatal(err)
	}
	args := argsOf(t, r, "gh api graphql")
	if !has(args, "thread=PRRT_open") || !has(args, "body=Renamed to count.") {
		t.Errorf("args %q", args)
	}
	if !strings.Contains(strings.Join(args, " "), "addPullRequestReviewThreadReply") {
		t.Errorf("not a thread reply: %q", args)
	}
	noForce(t, r)
}

func TestReplyToConversationCommentQuotesIt(t *testing.T) {
	r, f := fake()
	c := core.Comment{ID: "9003", Author: "octo-user", Body: "Why a map here?\nA slice would do."}
	if err := f.Reply(12, c, "Lookups by name are frequent."); err != nil {
		t.Fatal(err)
	}
	args := argsOf(t, r, "gh api --method POST repos/{owner}/{repo}/issues/12/comments")
	body := args[len(args)-1]
	want := "body=> @octo-user wrote:\n>\n> Why a map here?\n> A slice would do.\n\nLookups by name are frequent."
	if body != want {
		t.Errorf("body\n%q\nwant\n%q", body, want)
	}
}

func TestReplyGraphQLError(t *testing.T) {
	r, f := fake()
	r.On("gh api graphql", ok(`{"data":null,"errors":[{"message":"Resource not accessible by integration"}]}`))
	err := f.Reply(12, core.Comment{ThreadID: "PRRT_x"}, "ok")
	if err == nil || !strings.Contains(err.Error(), "not accessible") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolve(t *testing.T) {
	r, f := fake()
	r.On("gh api graphql", ok(`{"data":{"resolveReviewThread":{"thread":{"isResolved":true}}}}`))
	if err := f.Resolve("PRRT_open"); err != nil {
		t.Fatal(err)
	}
	args := argsOf(t, r, "gh api graphql")
	if !has(args, "thread=PRRT_open") || !strings.Contains(strings.Join(args, " "), "resolveReviewThread") {
		t.Errorf("args %q", args)
	}
	if err := f.Resolve(""); err == nil {
		t.Error("an empty thread id is an error")
	}
}

func TestRequestReview(t *testing.T) {
	r, f := fake()
	if err := f.RequestReview(12, "reviewer-two"); err != nil {
		t.Fatal(err)
	}
	args := argsOf(t, r, "gh api --method POST repos/{owner}/{repo}/pulls/12/requested_reviewers")
	if !has(args, "reviewers[]=reviewer-two") {
		t.Errorf("args %q", args)
	}
}

func TestUpdateBranch(t *testing.T) {
	r, f := fake()
	if err := f.UpdateBranch(12); err != nil {
		t.Fatal(err)
	}
	if args := argsOf(t, r, "gh pr update-branch"); strings.Join(args, " ") != "pr update-branch 12" {
		t.Errorf("args %q", args)
	}
	r.On("gh pr update-branch 12", core.Response{Stderr: "X Cannot update PR branch due to conflicts\n", Exit: 1})
	err := f.UpdateBranch(12)
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("conflict: %v", err)
	}
	noForce(t, r)
}

func TestMerge(t *testing.T) {
	for _, tc := range []struct {
		method string
		del    bool
		want   string
	}{
		{"squash", true, "pr merge 12 -R octo-org/example-app --squash --delete-branch"},
		{"merge", false, "pr merge 12 -R octo-org/example-app --merge"},
		{"rebase", true, "pr merge 12 -R octo-org/example-app --rebase --delete-branch"},
	} {
		r, f := fake()
		r.On("gh repo view", ok(`{"nameWithOwner":"octo-org/example-app"}`))
		if err := f.Merge(12, tc.method, tc.del); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(argsOf(t, r, "gh pr merge"), " "); got != tc.want {
			t.Errorf("merge %s %v = %q, want %q", tc.method, tc.del, got, tc.want)
		}
		noForce(t, r)
	}

	r, f := fake()
	r.On("gh repo view", ok(`{"nameWithOwner":"octo-org/example-app"}`))
	if err := f.Merge(12, "fast-forward", true); err == nil {
		t.Error("an unknown method is an error")
	}
	_ = f.Merge(1, "squash", false)
	_ = f.Merge(2, "squash", false)
	if n := len(r.Calls()); n != 3 {
		t.Errorf("calls = %q; the repository name is read once", r.Lines())
	}
	r.On("gh pr merge", core.Response{Stderr: "X Pull request is not mergeable: the base branch policy prohibits the merge.", Exit: 1})
	if err := f.Merge(3, "squash", false); err == nil || !strings.Contains(err.Error(), "policy prohibits") {
		t.Errorf("refused merge: %v", err)
	}
	noForce(t, r)
}

func TestGhMissing(t *testing.T) {
	r, f := fake()
	r.On("gh", core.Response{Exit: -1, Err: errors.New(`exec: "gh": executable file not found in $PATH`)})
	_, err := f.Me()
	if err == nil || !strings.Contains(err.Error(), "install the GitHub CLI") || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("err = %v", err)
	}
	if _, err := f.Checks(1); err == nil || !strings.Contains(err.Error(), "install the GitHub CLI") {
		t.Errorf("Checks: %v", err)
	}
}

func TestGhNotSignedIn(t *testing.T) {
	r, f := fake()
	r.On("gh", core.Response{Exit: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login\nAlternatively, populate the GH_TOKEN environment variable.\n"})
	for name, call := range map[string]func() error{
		"Me":     func() error { _, err := f.Me(); return err },
		"Open":   func() error { _, err := f.Open(""); return err },
		"Checks": func() error { _, err := f.Checks(1); return err },
		"Merge":  func() error { return f.Merge(1, "squash", true) },
	} {
		err := call()
		if err == nil || !strings.Contains(err.Error(), "not signed in") || !strings.Contains(err.Error(), "run `gh auth login`") {
			t.Errorf("%s: %v", name, err)
		}
	}
	r.On("gh", core.Response{Exit: 1, Stderr: "HTTP 401: Bad credentials (https://api.github.com/user)"})
	if _, err := f.Me(); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Errorf("bad credentials: %v", err)
	}
}

func TestNoCommandForces(t *testing.T) {
	r, f := fake()
	r.On("gh repo view", ok(`{"nameWithOwner":"octo-org/example-app"}`))
	c := core.Comment{ID: "1", ThreadID: "PRRT_1", Body: "x"}
	_, _ = f.Me()
	_, _ = f.Open("octo-user")
	_, _ = f.Get(1)
	_, _ = f.Reviews(1)
	_, _ = f.Comments(1)
	_, _ = f.Checks(1)
	_, _ = f.FailedLog(core.Check{RunID: "5"}, 10)
	_, _ = f.LastPush(1)
	_ = f.Reply(1, c, "y")
	_ = f.Reply(1, core.Comment{ID: "2", Body: "x"}, "y")
	_ = f.Resolve("PRRT_1")
	_ = f.RequestReview(1, "octo-user")
	_ = f.UpdateBranch(1)
	_ = f.SetBase(1, "main")
	_ = f.Merge(1, "squash", true)
	if len(r.Calls()) < 15 {
		t.Fatalf("calls %q", r.Lines())
	}
	noForce(t, r)
}
