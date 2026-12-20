package jira

// The forge: core.IssueForge, core.PRLinker and core.TicketCloser over one Jira project (SPEC J3). An issue's
// Number is its numeric Jira id; Key holds "APP-12"; URL is <site>/browse/<key>. Account ids stand where the
// GitHub forge has logins.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

var (
	_ core.IssueForge   = (*forge)(nil)
	_ core.PRLinker     = (*forge)(nil)
	_ core.TicketCloser = (*forge)(nil)
)

// DoneOff is the tickets.jira_done value that moves no ticket when its pull request merges.
const DoneOff = "off"

// adfText and textADF turn Atlassian Document Format into text and back. They are to become ADFText and
// TextADF of adf.go (package 1.1), which was not built yet when this file was written; until then they are
// plainText and plainADF below.
var (
	adfText = plainText
	textADF = plainADF
)

// plainText is the text nodes of an ADF document, block nodes on their own lines. Placeholder of ADFText.
func plainText(doc json.RawMessage) string {
	var n adfNode
	if len(doc) == 0 || json.Unmarshal(doc, &n) != nil {
		return ""
	}
	var b strings.Builder
	var walk func(n adfNode)
	walk = func(n adfNode) {
		b.WriteString(n.Text)
		for _, c := range n.Content {
			walk(c)
		}
		switch n.Type {
		case "paragraph", "heading", "codeBlock", "listItem", "hardBreak":
			b.WriteString("\n")
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}

type adfNode struct {
	Type    string    `json:"type"`
	Text    string    `json:"text"`
	Content []adfNode `json:"content"`
}

// plainADF is text as an ADF document, one paragraph per block between blank lines. Placeholder of TextADF.
func plainADF(text string) json.RawMessage {
	content := []map[string]any{}
	for _, block := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		if block = strings.TrimSpace(block); block != "" {
			content = append(content, map[string]any{
				"type": "paragraph", "content": []map[string]any{{"type": "text", "text": block}},
			})
		}
	}
	b, _ := json.Marshal(map[string]any{"version": 1, "type": "doc", "content": content})
	return b
}

// forge is the issue forge of one Jira project.
type forge struct {
	c       *client
	project string
	done    string
	gh      core.IssueForge

	mu sync.Mutex
	me string // the token's account id; "" until read
}

// New returns the forge of one Jira project (SPEC J3); gh, the repository's GitHub forge, serves DiffStat.
// It checks the configuration and calls nothing.
func New(c Config, gh core.IssueForge) (core.IssueForge, error) {
	cl, err := newClient(c)
	if err != nil {
		return nil, err
	}
	project := strings.TrimSpace(c.Project)
	if project == "" {
		return nil, errors.New("jira: no project key: list the repository in tickets.jira_projects")
	}
	return &forge{c: cl, project: project, done: strings.TrimSpace(c.Done), gh: gh}, nil
}

// Check asks Jira for the token's account and, when c.Project is set, that project (SPEC J6).
func Check(ctx context.Context, c Config) (CheckResult, error) {
	cl, err := newClient(c)
	if err != nil {
		return CheckResult{}, err
	}
	u, err := cl.myself(ctx)
	if err != nil {
		return CheckResult{}, err
	}
	res := CheckResult{AccountID: u.AccountID, Name: u.DisplayName}
	if p := strings.TrimSpace(c.Project); p != "" {
		_, name, err := cl.project(ctx, p)
		if err != nil {
			return res, err
		}
		res.ProjectName = name
	}
	return res, nil
}

func bg() context.Context { return context.Background() }

// issue turns a Jira issue into a core.Issue, without comments.
func (f *forge) issue(j jIssue) (core.Issue, error) {
	n, err := strconv.Atoi(j.ID)
	if err != nil || n <= 0 {
		return core.Issue{}, fmt.Errorf("jira: the issue %q has no numeric id (%q)", j.Key, j.ID)
	}
	state := core.IssueOpen
	if j.Fields.Status.done() {
		state = core.IssueClosed
	}
	author := ""
	if j.Fields.Reporter != nil {
		author = j.Fields.Reporter.AccountID
	}
	labels := append([]string{}, j.Fields.Labels...)
	return core.Issue{
		Number: n, Key: j.Key, Title: j.Fields.Summary, Body: adfText(j.Fields.Description),
		URL: f.c.site + "/browse/" + j.Key, Author: author, State: state, Labels: labels,
		UpdatedAt: j.Fields.Updated.Time,
	}, nil
}

// Me returns the token's account id, read once.
func (f *forge) Me() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.me != "" {
		return f.me, nil
	}
	u, err := f.c.myself(bg())
	if err != nil {
		return "", err
	}
	f.me = u.AccountID
	return f.me, nil
}

// jqlString quotes s for JQL.
func jqlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// LabeledIssues returns the project's issues carrying label whose status is not in the Done category, by
// number, without comments.
func (f *forge) LabeledIssues(label string) ([]core.Issue, error) {
	jql := "project = " + jqlString(f.project) + " AND labels = " + jqlString(label) + " AND statusCategory != Done"
	list, err := f.c.search(bg(), jql)
	if err != nil {
		return nil, err
	}
	res := make([]core.Issue, 0, len(list))
	for _, j := range list {
		if j.Fields.Status.done() {
			continue
		}
		iss, err := f.issue(j)
		if err != nil {
			return nil, err
		}
		res = append(res, iss)
	}
	sort.Slice(res, func(a, b int) bool { return res[a].Number < res[b].Number })
	return res, nil
}

// viewIssue returns one issue without its comments.
func (f *forge) viewIssue(number int) (core.Issue, error) {
	j, err := f.c.issue(bg(), number)
	if err != nil {
		return core.Issue{}, err
	}
	return f.issue(j)
}

// Issue returns one issue with its comments, oldest first, as plain text. A comment by an app account is a
// bot's.
func (f *forge) Issue(number int) (core.Issue, error) {
	iss, err := f.viewIssue(number)
	if err != nil {
		return core.Issue{}, err
	}
	list, err := f.c.comments(bg(), number)
	if err != nil {
		return core.Issue{}, err
	}
	iss.Comments = make([]core.IssueComment, 0, len(list))
	for _, c := range list {
		ic := core.IssueComment{Body: adfText(c.Body), At: c.Created.Time}
		if c.Author != nil {
			ic.Author, ic.Bot = c.Author.AccountID, c.Author.AccountType == "app"
		}
		iss.Comments = append(iss.Comments, ic)
	}
	sort.SliceStable(iss.Comments, func(a, b int) bool { return iss.Comments[a].At.Before(iss.Comments[b].At) })
	return iss, nil
}

// LabeledBy returns the account id of the newest changelog entry that added label to the issue, and when.
// An entry that removed it does not count: after added, removed and added again, it is the second author.
func (f *forge) LabeledBy(number int, label string) (string, time.Time, bool, error) {
	hist, err := f.c.changelog(bg(), number)
	if err != nil {
		return "", time.Time{}, false, err
	}
	var who string
	var at time.Time
	found := false
	for _, h := range hist {
		for _, it := range h.Items {
			if it.Field != "labels" || hasWord(it.FromString, label) || !hasWord(it.ToString, label) {
				continue
			}
			// The changelog comes oldest first; an equal time keeps the later entry.
			if !found || !h.Created.Before(at) {
				who, at, found = "", h.Created.Time, true
				if h.Author != nil {
					who = h.Author.AccountID
				}
			}
		}
	}
	return who, at, found, nil
}

// hasWord reports whether the space-separated list s holds w (Jira writes a labels change as such lists).
func hasWord(s, w string) bool {
	for _, x := range strings.Fields(s) {
		if x == w {
			return true
		}
	}
	return false
}

// AddLabels puts labels on the issue; Jira creates a label on its first use.
func (f *forge) AddLabels(number int, labels ...string) error {
	if len(labels) == 0 {
		return nil
	}
	return f.c.editLabels(bg(), number, labels, nil)
}

// RemoveLabel takes label off the issue; Jira answers the same when the issue does not have it.
func (f *forge) RemoveLabel(number int, label string) error {
	return f.c.editLabels(bg(), number, nil, []string{label})
}

// CommentIssue writes a comment on the issue, its text turned into ADF.
func (f *forge) CommentIssue(number int, body string) error {
	return f.c.comment(bg(), number, textADF(body))
}

// CreateIssue creates a Task in the project with labels and returns it.
func (f *forge) CreateIssue(title, body string, labels []string) (core.Issue, error) {
	id, err := f.c.createTask(bg(), f.project, title, textADF(body), labels)
	if err != nil {
		return core.Issue{}, err
	}
	return f.viewIssue(id)
}

// DiffStat is about the GitHub pull request: the repository's GitHub forge answers it.
func (f *forge) DiffStat(pr int) (int, []string, error) {
	if f.gh == nil {
		return 0, nil, errors.New("jira: no GitHub forge to read the pull request's changes from")
	}
	return f.gh.DiffStat(pr)
}

// LinkPR adds the pull request as a remote link on the issue; linking the same URL again updates it.
func (f *forge) LinkPR(number int, url, title string) error {
	return f.c.remoteLink(bg(), number, url, title)
}

// CloseDone moves the issue on now that its pull request merged, and returns the status it is in: by the
// transition named in tickets.jira_done, else by the first one whose target status is in the Done category.
// With jira_done = off it moves nothing and returns "" and no error. An issue already in a Done-category
// status stays where it is and that status is returned.
func (f *forge) CloseDone(number int) (string, error) {
	if strings.EqualFold(f.done, DoneOff) {
		return "", nil
	}
	ctx := bg()
	cur, err := f.c.issue(ctx, number, "status")
	if err != nil {
		return "", err
	}
	if cur.Fields.Status.done() {
		return cur.Fields.Status.Name, nil
	}
	list, err := f.c.transitions(ctx, number)
	if err != nil {
		return "", err
	}
	var pick *jTransition
	for i := range list {
		t := &list[i]
		if f.done != "" && strings.EqualFold(strings.TrimSpace(t.Name), f.done) || f.done == "" && t.To.done() {
			pick = t
			break
		}
	}
	if pick == nil {
		names := make([]string, 0, len(list))
		for _, t := range list {
			names = append(names, fmt.Sprintf("%q", t.Name))
		}
		have := "none"
		if len(names) > 0 {
			have = strings.Join(names, ", ")
		}
		ref := cur.Key
		if ref == "" {
			ref = strconv.Itoa(number)
		}
		if f.done != "" {
			return "", fmt.Errorf("jira: %s has no transition named %q (it has: %s); set tickets.jira_done to one of them, or to off", ref, f.done, have)
		}
		return "", fmt.Errorf("jira: %s has no transition to a Done status (it has: %s); set tickets.jira_done to the one to use, or to off", ref, have)
	}
	if err := f.c.transition(ctx, number, pick.ID); err != nil {
		return "", err
	}
	status := pick.To.Name
	if status == "" {
		status = pick.Name
	}
	return status, nil
}
