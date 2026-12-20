package forge

// Issues: core.IssueForge on GitHub, through gh (v2.8 INTERFACES §2). Same runner, same error messages and
// the same repository choice as the pull request calls: gh runs in the repository root and finds the
// repository from its remote.

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

var _ core.IssueForge = (*issues)(nil)

// issueFields are the gh issue list and gh issue view fields a core.Issue is read from.
const issueFields = "number,title,body,url,author,state,labels,updatedAt"

// labelListLimit is the most labels a repository is read with to find the missing ones.
const labelListLimit = "1000"

// labelColor is the colour of a label wavego creates (GitHub's light grey).
const labelColor = "ededed"

// NewIssues returns the issue forge of the repository at repoRoot; gh runs through r.
func NewIssues(repoRoot string, r core.Runner) core.IssueForge {
	return &issues{gh: &gh{root: repoRoot, r: r}}
}

// issues is the gh forge with the labels of the repository, read once.
type issues struct {
	*gh

	lmu    sync.Mutex
	labels map[string]bool // lower-case names; nil until read
}

type ghLabel struct {
	Name string `json:"name"`
}

type ghIssue struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	URL       string    `json:"url"`
	Author    ghAuthor  `json:"author"`
	State     string    `json:"state"` // OPEN or CLOSED
	Labels    []ghLabel `json:"labels"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (i ghIssue) issue() core.Issue {
	state := core.IssueOpen
	if strings.EqualFold(i.State, "closed") {
		state = core.IssueClosed
	}
	labels := make([]string, 0, len(i.Labels))
	for _, l := range i.Labels {
		labels = append(labels, l.Name)
	}
	return core.Issue{
		Number: i.Number, Title: i.Title, Body: i.Body, URL: i.URL, Author: i.Author.Login, State: state,
		Labels: labels, UpdatedAt: i.UpdatedAt,
	}
}

// LabeledIssues returns the open issues carrying label, by number.
func (g *issues) LabeledIssues(label string) ([]core.Issue, error) {
	out, err := g.run("issue", "list", "--label", label, "--state", "open", "--limit", listLimit, "--json", issueFields)
	if err != nil {
		return nil, err
	}
	var list []ghIssue
	if strings.TrimSpace(out) != "" {
		if err := decode(out, &list, "issue list"); err != nil {
			return nil, err
		}
	}
	res := make([]core.Issue, 0, len(list))
	for _, i := range list {
		res = append(res, i.issue())
	}
	sort.Slice(res, func(a, b int) bool { return res[a].Number < res[b].Number })
	return res, nil
}

// viewIssue returns one issue without its comments.
func (g *issues) viewIssue(number int) (core.Issue, error) {
	out, err := g.run("issue", "view", strconv.Itoa(number), "--json", issueFields)
	if err != nil {
		return core.Issue{}, err
	}
	var i ghIssue
	if err := decode(out, &i, "issue view"); err != nil {
		return core.Issue{}, err
	}
	return i.issue(), nil
}

// Issue returns one issue with its comments, oldest first. The comments are read from the REST API, as the
// pull request comments are, so a bot is marked the same way: its account type is "Bot".
func (g *issues) Issue(number int) (core.Issue, error) {
	iss, err := g.viewIssue(number)
	if err != nil {
		return core.Issue{}, err
	}
	out, err := g.run("api", "--paginate", "repos/{owner}/{repo}/issues/"+strconv.Itoa(number)+"/comments?per_page=100")
	if err != nil {
		return core.Issue{}, err
	}
	iss.Comments = []core.IssueComment{}
	err = decodePages(out, "api issues/comments", func(page []ghIssueComment) {
		for _, c := range page {
			iss.Comments = append(iss.Comments, core.IssueComment{Author: c.User.name(), Bot: c.User.bot(), Body: c.Body, At: c.CreatedAt})
		}
	})
	if err != nil {
		return core.Issue{}, err
	}
	sort.SliceStable(iss.Comments, func(a, b int) bool { return iss.Comments[a].At.Before(iss.Comments[b].At) })
	return iss, nil
}

type ghIssueEvent struct {
	Event     string    `json:"event"`
	Actor     *ghUser   `json:"actor"`
	Label     *ghLabel  `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

// LabeledBy returns who made the latest "labeled" event that put label on the issue, and when. An
// "unlabeled" event does not count: after labelled, removed and labelled again, it is the second actor.
func (g *issues) LabeledBy(number int, label string) (string, time.Time, bool, error) {
	out, err := g.run("api", "--paginate", "repos/{owner}/{repo}/issues/"+strconv.Itoa(number)+"/events?per_page=100")
	if err != nil {
		return "", time.Time{}, false, err
	}
	var login string
	var at time.Time
	found := false
	err = decodePages(out, "api issues/events", func(page []ghIssueEvent) {
		for _, e := range page {
			if e.Event != "labeled" || e.Label == nil || e.Label.Name != label {
				continue
			}
			// Events come oldest first; an equal time keeps the later one.
			if !found || !e.CreatedAt.Before(at) {
				login, at, found = e.Actor.name(), e.CreatedAt, true
			}
		}
	})
	if err != nil {
		return "", time.Time{}, false, err
	}
	return login, at, found, nil
}

// ensureLabels creates the labels the repository lacks. The repository's labels are read once per forge;
// a label is created at most once.
func (g *issues) ensureLabels(labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	g.lmu.Lock()
	defer g.lmu.Unlock()
	if g.labels == nil {
		out, err := g.run("label", "list", "--limit", labelListLimit, "--json", "name")
		if err != nil {
			return err
		}
		var list []ghLabel
		if strings.TrimSpace(out) != "" {
			if err := decode(out, &list, "label list"); err != nil {
				return err
			}
		}
		g.labels = map[string]bool{}
		for _, l := range list {
			g.labels[strings.ToLower(l.Name)] = true
		}
	}
	for _, l := range labels {
		key := strings.ToLower(l) // GitHub label names are case-insensitive
		if g.labels[key] {
			continue
		}
		_, errOut, exit, err := g.raw("label", "create", l, "--color", labelColor, "--description", "Set by wavego")
		if err != nil {
			return err
		}
		// Someone else made it in the meantime: it is there, which is all that is needed.
		if exit != 0 && !strings.Contains(strings.ToLower(errOut), "already exists") {
			return fmt.Errorf("creating the label %q: %w", l, exitError([]string{"label", "create"}, exit, errOut))
		}
		g.labels[key] = true
	}
	return nil
}

// AddLabels puts labels on the issue, first creating those the repository lacks.
func (g *issues) AddLabels(number int, labels ...string) error {
	if len(labels) == 0 {
		return nil
	}
	if err := g.ensureLabels(labels); err != nil {
		return err
	}
	args := []string{"issue", "edit", strconv.Itoa(number)}
	for _, l := range labels {
		args = append(args, "--add-label", l)
	}
	_, err := g.run(args...)
	return err
}

// RemoveLabel takes label off the issue. A label the issue, or the repository, does not have is no error.
func (g *issues) RemoveLabel(number int, label string) error {
	_, errOut, exit, err := g.raw("issue", "edit", strconv.Itoa(number), "--remove-label", label)
	if err != nil {
		return err
	}
	if exit == 0 {
		return nil
	}
	// gh names a label the repository does not have: "'<label>' not found".
	if strings.Contains(strings.ToLower(errOut), strings.ToLower("'"+label+"' not found")) {
		return nil
	}
	return exitError([]string{"issue", "edit"}, exit, errOut)
}

// CommentIssue writes a comment on the issue.
func (g *issues) CommentIssue(number int, body string) error {
	_, err := g.run("issue", "comment", strconv.Itoa(number), "--body", body)
	return err
}

// CreateIssue opens an issue with labels, creating the labels the repository lacks, and returns it.
func (g *issues) CreateIssue(title, body string, labels []string) (core.Issue, error) {
	if err := g.ensureLabels(labels); err != nil {
		return core.Issue{}, err
	}
	args := []string{"issue", "create", "--title", title, "--body", body}
	for _, l := range labels {
		args = append(args, "--label", l)
	}
	out, err := g.run(args...)
	if err != nil {
		return core.Issue{}, err
	}
	// gh prints the new issue's URL as its last line.
	lines := strings.Split(strings.TrimSpace(out), "\n")
	url := strings.TrimSpace(lines[len(lines)-1])
	n, err := strconv.Atoi(path.Base(url))
	if err != nil || n <= 0 || !strings.Contains(url, "/issues/") {
		return core.Issue{}, fmt.Errorf("gh issue create printed %q, not the new issue's URL; look for the issue on GitHub before trying again", firstLine(strings.TrimSpace(out)))
	}
	return g.viewIssue(n)
}

// DiffStat returns the lines a pull request adds and removes, together, and the paths it changes, sorted.
// gh reads at most the first 100 files of a pull request.
func (g *issues) DiffStat(pr int) (int, []string, error) {
	out, err := g.run("pr", "view", strconv.Itoa(pr), "--json", "additions,deletions,files")
	if err != nil {
		return 0, nil, err
	}
	var v struct {
		Additions *int `json:"additions"`
		Deletions *int `json:"deletions"`
		Files     []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := decode(out, &v, "pr view"); err != nil {
		return 0, nil, err
	}
	if v.Additions == nil || v.Deletions == nil {
		return 0, nil, errors.New("gh pr view gave no additions or deletions; check that gh is recent (`gh --version`) and may read the pull request")
	}
	files := make([]string, 0, len(v.Files))
	for _, f := range v.Files {
		files = append(files, f.Path)
	}
	sort.Strings(files)
	return *v.Additions + *v.Deletions, files, nil
}
