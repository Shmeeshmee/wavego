package forge

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func fakeIssues() (*core.FakeRunner, core.IssueForge) {
	r := &core.FakeRunner{}
	return r, NewIssues(root, r)
}

// countPrefix returns how many calls so far start with prefix.
func countPrefix(r *core.FakeRunner, prefix string) int {
	n := 0
	for _, l := range r.Lines() {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

// flagValue returns the value after flag in args, or "".
func flagValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

const issueJSON = `{"author":{"id":"MDQ6VXNlcjE=","is_bot":false,"login":"octo-user","name":"Octo User"},
"body":"Add a dark mode.\n","labels":[{"id":"LA_1","name":"wavego","description":"","color":"ededed"},{"id":"LA_2","name":"bug"}],
"number":7,"state":"OPEN","title":"Dark mode","updatedAt":"2026-12-10T09:30:00Z",
"url":"https://github.com/octo-org/example-app/issues/7"}`

func TestLabeledIssues(t *testing.T) {
	r, f := fakeIssues()
	other := strings.NewReplacer(`"number":7`, `"number":3`, `issues/7`, `issues/3`, `"title":"Dark mode"`, `"title":"Typo"`).Replace(issueJSON)
	r.On("gh issue list", ok("["+issueJSON+","+other+"]\n"))
	got, err := f.LabeledIssues("wavego")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != 3 || got[1].Number != 7 {
		t.Fatalf("LabeledIssues = %+v, want #3 then #7", got)
	}
	want := core.Issue{Number: 7, Title: "Dark mode", Body: "Add a dark mode.\n", URL: "https://github.com/octo-org/example-app/issues/7",
		Author: "octo-user", State: core.IssueOpen, Labels: []string{"wavego", "bug"},
		UpdatedAt: time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)}
	if !reflect.DeepEqual(got[1], want) {
		t.Errorf("issue = %+v\nwant   %+v", got[1], want)
	}
	args := argsOf(t, r, "gh issue list")
	if flagValue(args, "--label") != "wavego" || flagValue(args, "--state") != "open" || flagValue(args, "--json") != issueFields {
		t.Errorf("issue list args %q", args)
	}
}

func TestLabeledIssuesNone(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh issue list", ok("[]\n"))
	got, err := f.LabeledIssues("wavego")
	if err != nil || len(got) != 0 {
		t.Fatalf("LabeledIssues = %v, %v", got, err)
	}
}

const issueCommentsJSON = `[{"id":11,"user":{"login":"octo-user","type":"User"},"body":"Second","created_at":"2026-12-11T10:00:00Z"},
{"id":10,"user":{"login":"github-actions[bot]","type":"Bot"},"body":"First","created_at":"2026-12-11T09:00:00Z"}]
[{"id":12,"user":null,"body":"Third","created_at":"2026-12-11T11:00:00Z"}]`

func TestIssueWithComments(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh issue view 7", ok(strings.Replace(issueJSON, `"OPEN"`, `"CLOSED"`, 1)))
	r.On("gh api --paginate repos/{owner}/{repo}/issues/7/comments", ok(issueCommentsJSON))
	got, err := f.Issue(7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != 7 || got.State != core.IssueClosed || got.Title != "Dark mode" {
		t.Errorf("issue = %+v", got)
	}
	want := []core.IssueComment{
		{Author: "github-actions[bot]", Bot: true, Body: "First", At: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)},
		{Author: "octo-user", Body: "Second", At: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)},
		{Author: "ghost", Body: "Third", At: time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC)},
	}
	if !reflect.DeepEqual(got.Comments, want) {
		t.Errorf("comments = %+v\nwant       %+v", got.Comments, want)
	}
	if args := argsOf(t, r, "gh issue view"); flagValue(args, "--json") != issueFields {
		t.Errorf("issue view args %q", args)
	}
}

func TestIssueNoComments(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh issue view 7", ok(issueJSON))
	r.On("gh api", ok("[]"))
	got, err := f.Issue(7)
	if err != nil || got.Comments == nil || len(got.Comments) != 0 {
		t.Fatalf("Issue = %+v, %v", got, err)
	}
}

// The scenario of the plan: labelled by a trusted login, removed, labelled again by someone else.
const eventsJSON = `[{"id":1,"event":"labeled","actor":{"login":"octo-user","type":"User"},"label":{"name":"wavego","color":"ededed"},"created_at":"2026-12-01T10:00:00Z"},
{"id":2,"event":"labeled","actor":{"login":"octo-user","type":"User"},"label":{"name":"bug"},"created_at":"2026-12-01T10:01:00Z"},
{"id":3,"event":"unlabeled","actor":{"login":"octo-user","type":"User"},"label":{"name":"wavego"},"created_at":"2026-12-02T10:00:00Z"}]
[{"id":4,"event":"labeled","actor":{"login":"drive-by","type":"User"},"label":{"name":"wavego"},"created_at":"2026-12-03T10:00:00Z"},
{"id":5,"event":"commented","actor":{"login":"octo-user","type":"User"},"created_at":"2026-12-04T10:00:00Z"},
{"id":6,"event":"unlabeled","actor":{"login":"octo-user","type":"User"},"label":{"name":"bug"},"created_at":"2026-12-05T10:00:00Z"}]`

func TestLabeledBy(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh api --paginate repos/{owner}/{repo}/issues/7/events", ok(eventsJSON))
	login, at, found, err := f.LabeledBy(7, "wavego")
	if err != nil || !found || login != "drive-by" || !at.Equal(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("LabeledBy = %q, %v, %v, %v; want the second actor", login, at, found, err)
	}
	login, _, found, err = f.LabeledBy(7, "bug")
	if err != nil || !found || login != "octo-user" {
		t.Errorf("LabeledBy bug = %q, %v, %v (a later unlabeled does not count)", login, found, err)
	}
	if _, _, found, err := f.LabeledBy(7, "wavego:merge"); err != nil || found {
		t.Errorf("never labelled: found %v, %v", found, err)
	}
}

func TestLabeledByOrderAndGhost(t *testing.T) {
	r, f := fakeIssues()
	// Out of order on purpose; the latest wins whatever the order. A deleted account is "ghost".
	r.On("gh api", ok(`[{"event":"labeled","actor":null,"label":{"name":"wavego"},"created_at":"2026-12-09T10:00:00Z"},
{"event":"labeled","actor":{"login":"octo-user"},"label":{"name":"wavego"},"created_at":"2026-12-01T10:00:00Z"}]`))
	login, _, found, err := f.LabeledBy(7, "wavego")
	if err != nil || !found || login != "ghost" {
		t.Fatalf("LabeledBy = %q, %v, %v", login, found, err)
	}
}

func TestAddLabelsCreatesMissingOnce(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh label list", ok(`[{"name":"wavego"},{"name":"Bug"}]`))
	if err := f.AddLabels(7, "wavego:working", "bug", "wavego"); err != nil {
		t.Fatal(err)
	}
	if err := f.AddLabels(8, "wavego:working"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateIssue("x", "y", []string{"wavego:working", "wavego:review"}); err == nil {
		t.Log("CreateIssue needs a URL; error expected and ignored here")
	}
	if n := countPrefix(r, "gh label list"); n != 1 {
		t.Errorf("label list ran %d times, want once", n)
	}
	if n := countPrefix(r, "gh label create wavego:working"); n != 1 {
		t.Errorf("wavego:working created %d times, want once; calls %q", n, r.Lines())
	}
	if n := countPrefix(r, "gh label create wavego:review"); n != 1 {
		t.Errorf("wavego:review created %d times, want once", n)
	}
	if n := countPrefix(r, "gh label create"); n != 2 {
		t.Errorf("labels created: %d, want 2 (bug exists as Bug); calls %q", n, r.Lines())
	}
	create := argsOf(t, r, "gh label create wavego:working")
	if flagValue(create, "--color") == "" || flagValue(create, "--description") == "" {
		t.Errorf("label create args %q", create)
	}
	edit := argsOf(t, r, "gh issue edit 7")
	want := []string{"issue", "edit", "7", "--add-label", "wavego:working", "--add-label", "bug", "--add-label", "wavego"}
	if !reflect.DeepEqual(edit, want) {
		t.Errorf("edit args %q, want %q", edit, want)
	}
	// The label list comes before the edit that needs it.
	lines := r.Lines()
	if !strings.HasPrefix(lines[0], "gh label list") || !strings.HasPrefix(lines[2], "gh issue edit 7") {
		t.Errorf("order %q", lines)
	}
	noForce(t, r)
}

func TestAddLabelsAlreadyCreatedElsewhere(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh label list", ok(`[]`))
	r.On("gh label create", core.Response{Exit: 1, Stderr: "label with name \"wavego:working\" already exists; use `--force` to update its color and description\n"})
	if err := f.AddLabels(7, "wavego:working"); err != nil {
		t.Fatalf("AddLabels: %v", err)
	}
	if countPrefix(r, "gh issue edit 7") != 1 {
		t.Errorf("calls %q", r.Lines())
	}
}

func TestAddLabelsCreateFails(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh label list", ok(`[]`))
	r.On("gh label create", core.Response{Exit: 1, Stderr: "HTTP 403: Resource not accessible by integration"})
	err := f.AddLabels(7, "wavego:working")
	if err == nil || !strings.Contains(err.Error(), "gh label create") || !strings.Contains(err.Error(), `"wavego:working"`) ||
		!strings.Contains(err.Error(), "check `gh auth status`") {
		t.Fatalf("err = %v", err)
	}
	if countPrefix(r, "gh issue edit") != 0 {
		t.Error("edited after a failed create")
	}
	// Not remembered as made: the next call tries again.
	r.On("gh label create", ok(""))
	if err := f.AddLabels(7, "wavego:working"); err != nil {
		t.Fatal(err)
	}
	if n := countPrefix(r, "gh label create"); n != 2 {
		t.Errorf("creates %d, want 2", n)
	}
}

func TestAddLabelsNone(t *testing.T) {
	r, f := fakeIssues()
	if err := f.AddLabels(7); err != nil || len(r.Calls()) != 0 {
		t.Fatalf("AddLabels() = %v, calls %q", err, r.Lines())
	}
}

func TestRemoveLabel(t *testing.T) {
	r, f := fakeIssues()
	if err := f.RemoveLabel(7, "wavego:working"); err != nil {
		t.Fatal(err)
	}
	want := []string{"issue", "edit", "7", "--remove-label", "wavego:working"}
	if args := argsOf(t, r, "gh issue edit 7"); !reflect.DeepEqual(args, want) {
		t.Errorf("args %q, want %q", args, want)
	}

	r.On("gh issue edit", core.Response{Exit: 1, Stderr: "could not remove label: 'wavego:working' not found\n"})
	if err := f.RemoveLabel(8, "wavego:working"); err != nil {
		t.Errorf("label the repository lacks: %v", err)
	}

	r.On("gh issue edit", core.Response{Exit: 1, Stderr: "GraphQL: Could not resolve to an issue or pull request with the number of 9. (repository.issue)"})
	err := f.RemoveLabel(9, "wavego:working")
	if err == nil || !strings.Contains(err.Error(), "gh issue edit exited 1") || !strings.Contains(err.Error(), "Could not resolve") ||
		!strings.Contains(err.Error(), "check `gh auth status`") {
		t.Errorf("err = %v", err)
	}
}

func TestCommentIssue(t *testing.T) {
	r, f := fakeIssues()
	body := "Working on it.\n\n- one\n- two"
	if err := f.CommentIssue(7, body); err != nil {
		t.Fatal(err)
	}
	want := []string{"issue", "comment", "7", "--body", body}
	if args := argsOf(t, r, "gh issue comment"); !reflect.DeepEqual(args, want) {
		t.Errorf("args %q, want %q", args, want)
	}
}

func TestCreateIssue(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh label list", ok(`[{"name":"wavego"}]`))
	r.On("gh issue create", ok("\nCreating issue in octo-org/example-app\n\nhttps://github.com/octo-org/example-app/issues/7\n"))
	r.On("gh issue view 7", ok(issueJSON))
	got, err := f.CreateIssue("Dark mode", "Add a dark mode.\n", []string{"wavego", "bug"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != 7 || got.URL != "https://github.com/octo-org/example-app/issues/7" || got.Author != "octo-user" || got.State != core.IssueOpen {
		t.Errorf("issue = %+v", got)
	}
	want := []string{"issue", "create", "--title", "Dark mode", "--body", "Add a dark mode.\n", "--label", "wavego", "--label", "bug"}
	if args := argsOf(t, r, "gh issue create"); !reflect.DeepEqual(args, want) {
		t.Errorf("args %q, want %q", args, want)
	}
	if countPrefix(r, "gh label create bug") != 1 || countPrefix(r, "gh label create wavego") != 0 {
		t.Errorf("calls %q", r.Lines())
	}
}

func TestCreateIssueNoLabelsAndBadOutput(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh issue create", ok("something else\n"))
	_, err := f.CreateIssue("t", "b", nil)
	if err == nil || !strings.Contains(err.Error(), "gh issue create printed") || !strings.Contains(err.Error(), "look for the issue on GitHub") {
		t.Fatalf("err = %v", err)
	}
	if countPrefix(r, "gh label") != 0 {
		t.Errorf("no labels, yet %q", r.Lines())
	}
}

func TestDiffStat(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh pr view 12", ok(`{"additions":120,"deletions":35,"files":[
{"path":"internal/b.go","additions":100,"deletions":30},{"path":"README.md","additions":20,"deletions":5}]}`))
	lines, files, err := f.DiffStat(12)
	if err != nil || lines != 155 || !reflect.DeepEqual(files, []string{"README.md", "internal/b.go"}) {
		t.Fatalf("DiffStat = %d, %q, %v", lines, files, err)
	}
	if args := argsOf(t, r, "gh pr view 12"); flagValue(args, "--json") != "additions,deletions,files" {
		t.Errorf("args %q", args)
	}

	r.On("gh pr view 13", ok(`{"files":[]}`))
	if _, _, err := f.DiffStat(13); err == nil || !strings.Contains(err.Error(), "gh pr view") {
		t.Errorf("no counts: %v", err)
	}
	r.On("gh pr view 14", ok(`not json`))
	if _, _, err := f.DiffStat(14); err == nil || !strings.Contains(err.Error(), "reading the output of gh pr view") {
		t.Errorf("bad json: %v", err)
	}
}

func TestIssuesErrorsNameTheCommand(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh", core.Response{Exit: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login\n"})
	for name, c := range map[string]struct {
		call func() error
		cmd  string
	}{
		"Me":            {func() error { _, err := f.Me(); return err }, "gh api user"},
		"LabeledIssues": {func() error { _, err := f.LabeledIssues("wavego"); return err }, "gh issue list"},
		"Issue":         {func() error { _, err := f.Issue(7); return err }, "gh issue view"},
		"LabeledBy":     {func() error { _, _, _, err := f.LabeledBy(7, "wavego"); return err }, "gh api --paginate"},
		"AddLabels":     {func() error { return f.AddLabels(7, "wavego") }, "gh label list"},
		"RemoveLabel":   {func() error { return f.RemoveLabel(7, "wavego") }, "gh issue edit"},
		"CommentIssue":  {func() error { return f.CommentIssue(7, "x") }, "gh issue comment"},
		"CreateIssue":   {func() error { _, err := f.CreateIssue("t", "b", nil); return err }, "gh issue create"},
		"DiffStat":      {func() error { _, _, err := f.DiffStat(12); return err }, "gh pr view"},
	} {
		err := c.call()
		if err == nil || !strings.Contains(err.Error(), c.cmd) || !strings.Contains(err.Error(), "run `gh auth login`") {
			t.Errorf("%s: %v", name, err)
		}
	}

	r.On("gh", core.Response{Exit: -1, Err: errors.New(`exec: "gh": executable file not found in $PATH`)})
	if _, err := f.LabeledIssues("wavego"); err == nil || !strings.Contains(err.Error(), "install the GitHub CLI") {
		t.Errorf("gh missing: %v", err)
	}
	if err := f.RemoveLabel(7, "wavego"); err == nil || !strings.Contains(err.Error(), "install the GitHub CLI") {
		t.Errorf("gh missing, RemoveLabel: %v", err)
	}
	r.On("gh issue list", ok("{"))
	if _, err := f.LabeledIssues("wavego"); err == nil || !strings.Contains(err.Error(), "reading the output of gh issue list") {
		t.Errorf("bad json: %v", err)
	}
}

func TestIssueCommandsNeverForce(t *testing.T) {
	r, f := fakeIssues()
	r.On("gh issue create", ok("https://github.com/octo-org/example-app/issues/9\n"))
	_, _ = f.Me()
	_, _ = f.LabeledIssues("wavego")
	_, _ = f.Issue(1)
	_, _, _, _ = f.LabeledBy(1, "wavego")
	_ = f.AddLabels(1, "wavego:working")
	_ = f.RemoveLabel(1, "wavego:working")
	_ = f.CommentIssue(1, "x")
	_, _ = f.CreateIssue("t", "b", []string{"wavego:blocked"})
	_, _, _ = f.DiffStat(1)
	if len(r.Calls()) < 10 {
		t.Fatalf("calls %q", r.Lines())
	}
	noForce(t, r)
}
