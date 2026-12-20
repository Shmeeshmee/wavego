package ticketplan

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
)

func jiraIssue() core.Issue {
	is := issue(10042)
	is.Key, is.URL = "APP-12", "https://example.atlassian.net/browse/APP-12"
	return is
}

// TestHeadersJira: a Jira issue's plan gets "# jira: <key> <url>" and never "# issue:", whatever the session
// wrote; a GitHub issue's headers are what they were.
func TestHeadersJira(t *testing.T) {
	run := []byte("# issue: 3\n# jira: OTHER-1\n# package\ttickets\ttitle\thold\n1.1\t-\tA\t-\n")
	got := string(IssueHeaders(run, jiraIssue(), "main"))
	want := "# prefix: i10042\n# title: Add due dates\n# base: main\n# jira: APP-12 https://example.atlassian.net/browse/APP-12\n# pr: plan\n# package\ttickets\ttitle\thold\n1.1\t-\tA\t-\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	gh := string(IssueHeaders(run, core.Issue{Number: 12, Title: "The  issue"}, "main"))
	if gh != string(Headers(run, 12, "main", "The  issue")) || !strings.Contains(gh, "# issue: 12\n") || strings.Contains(gh, "jira") {
		t.Fatalf("GitHub headers:\n%s", gh)
	}
}

// TestCollectJiraPlan: the stored plan of a Jira ticket loads, names the key and has no "# issue:" line.
func TestCollectJiraPlan(t *testing.T) {
	home := isolate(t)
	out := filepath.Join(t.TempDir(), OutDir)
	for name, text := range map[string]string{TicketFile: readyJSON, "RUN.tsv": "# issue: 5\n" + goodRun,
		"IMPLEMENTATION_PLAN.md": goodImpl} {
		writeT(t, filepath.Join(out, name), text)
	}
	r := CollectIssue(home, "demo", out, jiraIssue(), "main")
	if len(r.Problems) > 0 || !r.Ready || r.PlanName != "issue-10042" {
		t.Fatalf("result: %+v", r)
	}
	src, _, err := planstore.Open(home).Get("demo", "issue-10042")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plan.Load(src); err != nil {
		t.Fatalf("the stored plan does not load: %v", err)
	}
	run, _ := src.ReadFile("RUN.tsv")
	if strings.Contains(string(run), "# issue:") {
		t.Errorf("RUN.tsv has an issue line:\n%s", run)
	}
	key, url, sum, err := plan.Jira(src)
	if err != nil || key != "APP-12" || url != "https://example.atlassian.net/browse/APP-12" || sum != "Items get a due date." {
		t.Errorf("plan.Jira: %q %q %q %v", key, url, sum, err)
	}
	if n, err := plan.IssueOf(run); err != nil || n != 0 {
		t.Errorf("IssueOf: %d %v", n, err)
	}
}

// TestBriefJira: the planning brief names the Jira key, gives it with the issue's text and comments, and tells
// the session that wavego sets "# jira:"; nothing in it speaks of a GitHub issue number.
func TestBriefJira(t *testing.T) {
	got := Brief(BriefInput{Issue: jiraIssue(), Base: "main", Worktree: "/w/worktree", Out: "/w/out", Turns: 60})
	for _, want := range []string{"You turn Jira issue APP-12 of the repository", "Key: APP-12\nTitle: Add due dates\n",
		"Items should have a due date.", "And sort by it.", "`# jira:`"} {
		if !strings.Contains(got, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	for _, gone := range []string{"GitHub issue", "#10042", "`# issue:`", "{ticket", "{number}"} {
		if strings.Contains(got, gone) {
			t.Errorf("the brief has %q", gone)
		}
	}
	gh := Brief(BriefInput{Issue: issue(42), Base: "main", Worktree: "/w/worktree", Out: "/w/out", Turns: 60})
	if !strings.Contains(gh, "You turn GitHub issue #42 of") || !strings.Contains(gh, "`# issue:`") || strings.Contains(gh, "Key:") {
		t.Errorf("the GitHub brief changed")
	}
}
