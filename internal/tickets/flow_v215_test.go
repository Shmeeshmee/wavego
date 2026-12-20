package tickets

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
)

// jiraForge is a Jira-shaped IssueForge: the issue fake, with the two optional interfaces the Jira forge has.
type jiraForge struct {
	*forgetest.Issues
	links    []string // "number url title"
	closes   []int
	linkErr  error
	closeErr error
	status   string // what CloseDone moves the issue to
}

func (j *jiraForge) LinkPR(number int, url, title string) error {
	j.links = append(j.links, strings.Join([]string{itoa(number), url, title}, " "))
	return j.linkErr
}

func (j *jiraForge) CloseDone(number int) (string, error) {
	j.closes = append(j.closes, number)
	if j.closeErr != nil {
		return "", j.closeErr
	}
	return j.status, nil
}

func itoa(n int) string { return strconv.Itoa(n) }

var (
	_ core.PRLinker     = (*jiraForge)(nil)
	_ core.TicketCloser = (*jiraForge)(nil)
)

// newJira is a flow whose repository takes its tickets from the Jira project APP, signed in as the account
// acc-owner. jira says whether the repository is listed in tickets.jira_projects; the forge is Jira-shaped
// either way.
func newJira(t *testing.T, jira bool) (*flowEnv, *jiraForge) {
	t.Helper()
	e := newFlow(t)
	e.f.Login = "acc-owner"
	if jira {
		e.cfg.JiraProjects = map[string]string{repoA: "APP"}
	}
	return e, &jiraForge{Issues: e.f, status: "Done"}
}

// jiraPoll runs one poll with the Jira-shaped forge and moves the clock on.
func jiraPoll(e *flowEnv, j *jiraForge) PollResult {
	e.t.Helper()
	d := e.deps()
	d.Forge = func(repo string) (core.IssueForge, error) { return j, nil }
	res, err := Poll(context.Background(), PollDeps{Deps: d}, PollOptions{})
	if err != nil {
		e.t.Fatalf("poll: %v", err)
	}
	e.tick()
	return res
}

// jiraIssue adds issue n with key APP-<n>, labelled by acc-owner.
func jiraIssue(e *flowEnv, n int, labels ...string) {
	key := "APP-" + itoa(n)
	e.f.Add(core.Issue{Number: n, Key: key, Title: "issue " + itoa(n), Author: "acc-owner",
		URL: "https://example.atlassian.net/browse/" + key})
	for _, l := range labels {
		e.f.Label(n, l, "acc-owner", e.clock)
	}
}

// toReview takes Jira issue 7 from picked to review with pull request 12, and returns the results of the polls.
func toReview(e *flowEnv, j *jiraForge) []PollResult {
	e.t.Helper()
	jiraIssue(e, 7, "wavego", "wavego:merge")
	e.plans[7] = PlanResult{Ready: true, Summary: "Add the --fast flag.", Files: []string{"internal/cli/run.go"},
		PlanName: "issue-7", Packages: []string{"1.1 The flag"}}
	var res []PollResult
	res = append(res, jiraPoll(e, j)) // picked, then planning
	res = append(res, jiraPoll(e, j)) // running
	e.want(7, core.TicketRunning)
	e.runs["run-issue-7"] = RunInfo{Status: core.RunFinished, PR: 12, CostUSD: 3.4,
		PRURL: "https://forge.test/owner/repo/pull/12"}
	res = append(res, jiraPoll(e, j))
	e.want(7, core.TicketReview)
	return res
}

// mergeIt takes the review ticket 7 through the land to merged.
func mergeIt(e *flowEnv, j *jiraForge) {
	e.t.Helper()
	e.f.SetDiff(12, 40, "internal/cli/run.go")
	jiraPoll(e, j)
	e.want(7, core.TicketMerging)
	e.runs["land-12"] = RunInfo{Status: core.RunFinished, Merged: true}
	jiraPoll(e, j)
	e.want(7, core.TicketMerged)
}

// TestJiraTicketPickedToMerged: a Jira ticket goes from picked to merged; every comment names its key, the
// pull request is linked when it enters review, and the transition is made when it enters merged.
func TestJiraTicketPickedToMerged(t *testing.T) {
	e, j := newJira(t, true)
	res := toReview(e, j)
	tk := e.ticket(7)
	if tk.Key != "APP-7" || tk.Source != core.TicketSourceJira || tk.URL != "https://example.atlassian.net/browse/APP-7" {
		t.Errorf("ticket %+v", tk)
	}
	if got := res[0].Actions[0].String(); !strings.HasPrefix(got, "alpha APP-7: picked, labelled by acc-owner") {
		t.Errorf("action %q", got)
	}
	if want := []string{"7 https://forge.test/owner/repo/pull/12 Pull request #12: issue 7"}; !slices.Equal(j.links, want) {
		t.Errorf("links %q, want %q", j.links, want)
	}
	if tk.Reason != "" {
		t.Errorf("reason %q", tk.Reason)
	}
	mergeIt(e, j)
	if !slices.Equal(j.closes, []int{7}) || len(j.links) != 1 {
		t.Errorf("closes %v links %v", j.closes, j.links)
	}
	cs := e.comments(7)
	if len(cs) != 4 {
		t.Fatalf("comments %q", cs)
	}
	for _, c := range cs {
		if !strings.HasPrefix(c, "wavego:") || !strings.Contains(c, ", ticket APP-7") || strings.Contains(c, "#7") {
			t.Errorf("comment without the key, or with #7: %q", c)
		}
	}
	has(t, cs[2], "The ticket moves to a Done status when the pull request merges.", "wavego run: land-12, ticket APP-7")
	if !strings.HasPrefix(cs[3], "wavego: pull request #12 is merged and the ticket moved to Done. Nothing more is needed here.") {
		t.Errorf("merged %q", cs[3])
	}
	if tk := e.ticket(7); tk.Reason != reasonMoved+"Done" {
		t.Errorf("merged reason %q", tk.Reason)
	}
	e.labels(7, "wavego", "wavego:merge", LabelMerged)
	before := len(writes(e.f))
	jiraPoll(e, j)
	if len(writes(e.f)) != before || len(j.closes) != 1 {
		t.Errorf("a poll after merged wrote %v, closes %v", writes(e.f)[before:], j.closes)
	}
}

// TestJiraTransitionFailsOrOff: a failed transition, or tickets.jira_done = off, is a warning, never a block.
func TestJiraTransitionFailsOrOff(t *testing.T) {
	t.Run("fails", func(t *testing.T) {
		var log bytes.Buffer
		was := logOut
		logOut = &log
		t.Cleanup(func() { logOut = was })
		e, j := newJira(t, true)
		j.closeErr = errors.New("jira: transitions of APP-7: 400 no transition to Done")
		toReview(e, j)
		mergeIt(e, j)
		tk := e.ticket(7)
		if tk.Reason != reasonNotMoved+"jira: transitions of APP-7: 400 no transition to Done" {
			t.Errorf("reason %q", tk.Reason)
		}
		want := "wavego: pull request #12 is merged. Move the ticket when you are ready.\n\n" +
			"The ticket could not be moved: jira: transitions of APP-7: 400 no transition to Done" +
			"\n\nwavego run: land-12, ticket APP-7"
		if got := e.lastComment(7, 4); got != want {
			t.Errorf("merged comment\n%q\nwant\n%q", got, want)
		}
		has(t, log.String(), "moving APP-7 on failed")
	})
	t.Run("off", func(t *testing.T) {
		e, j := newJira(t, true)
		e.cfg.JiraDone = config.JiraDoneOff
		toReview(e, j)
		mergeIt(e, j)
		cs := e.comments(7)
		has(t, cs[2], "The ticket stays as it is; move it when you are ready.")
		if want := "wavego: pull request #12 is merged. Move the ticket when you are ready.\n\nwavego run: land-12, ticket APP-7"; cs[3] != want {
			t.Errorf("merged comment %q", cs[3])
		}
		if len(j.closes) != 0 || e.ticket(7).Reason != "" {
			t.Errorf("closes %v reason %q", j.closes, e.ticket(7).Reason)
		}
	})
	t.Run("named", func(t *testing.T) {
		e, j := newJira(t, true)
		e.cfg.JiraDone = "Ship it"
		j.status = "Shipped"
		toReview(e, j)
		mergeIt(e, j)
		cs := e.comments(7)
		has(t, cs[2], "The ticket moves to Ship it when the pull request merges.")
		has(t, cs[3], "is merged and the ticket moved to Shipped.")
	})
}

// TestJiraLinkFails: a pull request that cannot be linked is a warning on the ticket and in the review comment;
// the ticket goes on to merged.
func TestJiraLinkFails(t *testing.T) {
	was := logOut
	logOut = &bytes.Buffer{}
	t.Cleanup(func() { logOut = was })
	e, j := newJira(t, true)
	j.linkErr = errors.New("jira: remote link of APP-7: 403 forbidden")
	toReview(e, j)
	tk := e.ticket(7)
	if tk.Reason != reasonNotLinked+"jira: remote link of APP-7: 403 forbidden" {
		t.Errorf("reason %q", tk.Reason)
	}
	has(t, e.lastComment(7, 2), "The pull request could not be linked on the ticket: jira: remote link of APP-7: 403 forbidden\n\nReview the pull request")
	mergeIt(e, j)
	if len(j.links) != 1 {
		t.Errorf("links %v", j.links)
	}
}

// TestJiraReviewWarningKept: a link warning stays on a review ticket whose merge label is off.
func TestJiraReviewWarningKept(t *testing.T) {
	e, j := newJira(t, true)
	jiraIssue(e, 7, "wavego", LabelWorking, LabelReview)
	e.save(core.Ticket{Number: 7, Key: "APP-7", Source: core.TicketSourceJira, Title: "issue 7", State: core.TicketReview,
		Run: "r1", PR: 12, Commented: core.TicketReview, Reason: reasonNotLinked + "403"})
	jiraPoll(e, j)
	if tk := e.want(7, core.TicketReview); tk.Reason != reasonNotLinked+"403" {
		t.Errorf("reason %q", tk.Reason)
	}
}

// TestJiraDoneStatusDrops: an issue whose status is in the Done category, which the Jira forge reports closed,
// drops its ticket, unless the ticket is merging.
func TestJiraDoneStatusDrops(t *testing.T) {
	e, j := newJira(t, true)
	jiraIssue(e, 7, "wavego", LabelWorking)
	jiraIssue(e, 8, "wavego", LabelWorking, "wavego:merge")
	e.save(core.Ticket{Number: 7, Key: "APP-7", Source: core.TicketSourceJira, Title: "issue 7", State: core.TicketRunning,
		Run: "r1", Commented: core.TicketRunning})
	e.save(core.Ticket{Number: 8, Key: "APP-8", Source: core.TicketSourceJira, Title: "issue 8", State: core.TicketMerging,
		Run: "land-8", PR: 9, Commented: core.TicketMerging, Merge: true})
	e.runs["r1"] = RunInfo{Status: core.RunRunning}
	e.runs["land-8"] = RunInfo{Status: core.RunRunning}
	e.f.Lock()
	for _, n := range []int{7, 8} {
		iss := e.f.Issues[n]
		iss.State = core.IssueClosed
		e.f.Issues[n] = iss
	}
	e.f.Unlock()
	res := jiraPoll(e, j)
	if tk := e.want(7, core.TicketDropped); tk.Reason != "the issue's status is in the Done category" {
		t.Errorf("reason %q", tk.Reason)
	}
	e.want(8, core.TicketMerging)
	if len(res.Actions) != 1 || !strings.HasPrefix(res.Actions[0].String(), "alpha APP-7: dropped (was running)") {
		t.Errorf("actions %v", res.Actions)
	}
}

// TestJiraTrusted: on a Jira repository the label counts when an account of tickets.jira_trusted put it there,
// tickets.trusted aside; with jira_trusted empty, the token's account.
func TestJiraTrusted(t *testing.T) {
	e, j := newJira(t, true)
	e.cfg.Trusted = []string{"acc-owner"}
	e.cfg.JiraTrusted = []string{"acc-lead"}
	e.f.Add(core.Issue{Number: 7, Key: "APP-7", Title: "issue 7"})
	e.f.Label(7, "wavego", "acc-owner", e.clock)
	e.f.Add(core.Issue{Number: 8, Key: "APP-8", Title: "issue 8"})
	e.f.Label(8, "wavego", "acc-lead", e.clock)
	jiraPoll(e, j)
	if tk := e.want(7, core.TicketIgnored); tk.Reason != "labelled wavego by acc-owner, who is not in tickets.jira_trusted" || tk.Key != "APP-7" {
		t.Errorf("#7 %+v", tk)
	}
	e.want(8, core.TicketPlanning)

	e2, j2 := newJira(t, true)
	e2.cfg.Trusted = []string{"owner"}
	e2.f.Add(core.Issue{Number: 7, Key: "APP-7", Title: "issue 7"})
	e2.f.Label(7, "wavego", "acc-other", e2.clock)
	e2.f.Add(core.Issue{Number: 8, Key: "APP-8", Title: "issue 8"})
	e2.f.Label(8, "wavego", "acc-owner", e2.clock)
	jiraPoll(e2, j2)
	if tk := e2.want(7, core.TicketIgnored); tk.Reason != "labelled wavego by acc-other, not the account the Jira token belongs to" {
		t.Errorf("#7 %+v", tk)
	}
	e2.want(8, core.TicketPlanning)

	// An answer to a question counts from a jira_trusted account.
	e3, j3 := newJira(t, true)
	e3.cfg.JiraTrusted = []string{"acc-lead"}
	jiraIssue(e3, 7, "wavego", LabelWorking, LabelQuestion)
	asked := e3.clock
	e3.save(core.Ticket{Number: 7, Key: "APP-7", Source: core.TicketSourceJira, Title: "issue 7", LabeledBy: "acc-lead",
		State: core.TicketQuestion, AskedAt: asked, Commented: core.TicketQuestion})
	e3.f.Lock()
	iss := e3.f.Issues[7]
	iss.Comments = append(iss.Comments, core.IssueComment{Author: "acc-lead", Body: "Call it --fast.", At: asked.Add(time.Minute)})
	e3.f.Issues[7] = iss
	e3.f.Unlock()
	jiraPoll(e3, j3)
	e3.want(7, core.TicketPlanning)
}

// TestJiraKeyFollowsMovedIssue: an issue moved to another project keeps its number and gets the new key.
func TestJiraKeyFollowsMovedIssue(t *testing.T) {
	e, j := newJira(t, true)
	jiraIssue(e, 7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, Key: "APP-3", Source: core.TicketSourceJira, Title: "issue 7", State: core.TicketRunning,
		Run: "r1", Commented: core.TicketRunning})
	e.runs["r1"] = RunInfo{Status: core.RunRunning}
	jiraPoll(e, j)
	if tk := e.ticket(7); tk.Key != "APP-7" || tk.URL != "https://example.atlassian.net/browse/APP-7" {
		t.Errorf("ticket %+v", tk)
	}
}

// TestGitHubTicketUnchangedWithOptionalInterfaces: on a repository not in tickets.jira_projects nothing is
// linked or moved, even by a forge that could, and the comments are those of the GitHub golden file.
func TestGitHubTicketUnchangedWithOptionalInterfaces(t *testing.T) {
	e, j := newJira(t, false)
	e.f.Login = "owner"
	e.issue(7, "wavego", "wavego:merge")
	e.plans[7] = PlanResult{Ready: true, Summary: "Add the --fast flag.", PlanName: "issue-7"}
	res := jiraPoll(e, j)
	if got := res.Actions[0].String(); !strings.HasPrefix(got, "alpha #7: picked") {
		t.Errorf("action %q", got)
	}
	jiraPoll(e, j)
	e.runs["run-issue-7"] = RunInfo{Status: core.RunFinished, PR: 12, PRURL: "https://forge.test/owner/repo/pull/12"}
	jiraPoll(e, j)
	mergeIt(e, j)
	if tk := e.ticket(7); tk.Key != "" || tk.Source != "" || tk.Reason != "" {
		t.Errorf("ticket %+v", tk)
	}
	if len(j.links) != 0 || len(j.closes) != 0 {
		t.Errorf("links %v closes %v", j.links, j.closes)
	}
	cs := e.comments(7)
	if want := "wavego: pull request #12 passed the merge guard, and a land with your say-so has started.\n\n" +
		"The issue closes when the pull request merges.\n\nwavego run: land-12"; cs[2] != want {
		t.Errorf("merging %q", cs[2])
	}
	if want := "wavego: pull request #12 is merged, and this issue closes with it. Nothing more is needed here.\n\nwavego run: land-12"; cs[3] != want {
		t.Errorf("merged %q", cs[3])
	}
}

// TestJiraCommentTexts: the J5 texts of a Jira ticket, and every other comment with the key in its footer.
func TestJiraCommentTexts(t *testing.T) {
	d := Deps{Config: config.Default().Tickets}
	base := core.Ticket{Repo: repoA, Number: 10042, Key: "APP-12", Source: core.TicketSourceJira, PR: 12, Run: "land-1"}
	for _, s := range []core.TicketState{core.TicketQuestion, core.TicketRunning, core.TicketReview, core.TicketBlocked,
		core.TicketMerging, core.TicketMerged} {
		tk := base
		tk.State = s
		if c := d.comment(tk, nil); !strings.HasSuffix(c, "\n\nwavego run: land-1, ticket APP-12") || strings.Contains(c, "10042") {
			t.Errorf("%s: %q", s, c)
		}
	}
	tk := base
	tk.Run = ""
	tk.State = core.TicketQuestion
	if c := d.comment(tk, nil); !strings.HasSuffix(c, "\n\nwavego run: none yet, ticket APP-12") {
		t.Errorf("no run: %q", c)
	}
	tk = base
	tk.State, tk.Reason = core.TicketMerged, reasonMoved+"Done"
	if c := d.comment(tk, nil); c != "wavego: pull request #12 is merged and the ticket moved to Done. Nothing more is needed here.\n\nwavego run: land-1, ticket APP-12" {
		t.Errorf("merged %q", c)
	}
}
