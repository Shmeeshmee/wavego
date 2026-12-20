package forgetest

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// ErrNoIssue is returned for an issue the issue fake does not have.
var ErrNoIssue = errors.New("forgetest: no such issue")

// LabelEvent is one "labeled" or "unlabeled" event of an issue: who put a label on it, or took it off, and when.
type LabelEvent struct {
	Number  int
	Label   string
	Actor   string
	At      time.Time
	Removed bool // an "unlabeled" event
}

// IssueComment is a comment the issue fake was asked to post.
type IssueComment struct {
	Number int
	Body   string
}

// Diff is the diff stat of a pull request: added and removed lines together, and the changed paths.
type Diff struct {
	Lines int
	Files []string
}

// Issues is an in-memory core.IssueForge. Tests set its state directly or through Add, Label, Unlabel and
// SetDiff; every call is recorded in Calls, in order. It is safe for concurrent use; read its fields after the
// code under test is done, or under Lock.
type Issues struct {
	sync.Mutex

	Login  string             // what Me returns, and the actor of what the fake is asked to do
	Issues map[int]core.Issue // by number, with their labels and comments
	Events []LabelEvent       // the label events of every issue, in order
	// RepoLabels are the labels the repository has; AddLabels and CreateIssue create a missing one and
	// record it in CreatedLabels.
	RepoLabels    map[string]bool
	CreatedLabels []string
	Diffs         map[int]Diff // DiffStat by pull request number; a missing one is 0 lines and no files
	// Errs makes a method fail: the key is the method's name ("AddLabels"), or the name and the issue (or
	// pull request) number ("AddLabels 3"), which wins.
	Errs map[string]error
	// Now is the time of what the fake does itself (labels, comments, created issues); nil: time.Now.
	Now func() time.Time

	Calls     []Call
	Commented []IssueComment // CommentIssue calls that succeeded, in order
	Created   []core.Issue   // CreateIssue calls that succeeded, in order
}

// NewIssues returns an empty issue fake signed in as login.
func NewIssues(login string) *Issues {
	return &Issues{Login: login, Issues: map[int]core.Issue{}, RepoLabels: map[string]bool{}, Diffs: map[int]Diff{}, Errs: map[string]error{}}
}

func (f *Issues) init() {
	if f.Issues == nil {
		f.Issues = map[int]core.Issue{}
	}
	if f.RepoLabels == nil {
		f.RepoLabels = map[string]bool{}
	}
	if f.Diffs == nil {
		f.Diffs = map[int]Diff{}
	}
}

func (f *Issues) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// call records a call and returns the error set for it, if any. The caller holds the lock.
func (f *Issues) call(method string, number int, args ...any) error {
	f.init()
	f.Calls = append(f.Calls, Call{Method: method, Args: args})
	if number > 0 {
		if err := f.Errs[fmt.Sprintf("%s %d", method, number)]; err != nil {
			return err
		}
	}
	return f.Errs[method]
}

// CallLog returns the recorded calls, each as "Method(arg, arg)".
func (f *Issues) CallLog() []string {
	f.Lock()
	defer f.Unlock()
	out := make([]string, len(f.Calls))
	for i, c := range f.Calls {
		out[i] = c.String()
	}
	return out
}

// Add puts an issue in the fake as it is, open when its State is "". Its labels exist in the repository; no
// label event is recorded for them (use Label for that).
func (f *Issues) Add(iss core.Issue) {
	f.Lock()
	defer f.Unlock()
	f.init()
	if iss.State == "" {
		iss.State = core.IssueOpen
	}
	if iss.URL == "" {
		iss.URL = issueURL(iss.Number)
	}
	iss.Labels = slices.Clone(iss.Labels)
	iss.Comments = slices.Clone(iss.Comments)
	for _, l := range iss.Labels {
		f.RepoLabels[l] = true
	}
	f.Issues[iss.Number] = iss
}

// Label puts label on issue number as by did at at, and records the "labeled" event. The issue must be there.
func (f *Issues) Label(number int, label, by string, at time.Time) {
	f.Lock()
	defer f.Unlock()
	f.init()
	f.RepoLabels[label] = true
	f.label(number, label, by, at)
}

// Unlabel takes label off issue number as by did at at, and records the "unlabeled" event.
func (f *Issues) Unlabel(number int, label, by string, at time.Time) {
	f.Lock()
	defer f.Unlock()
	f.init()
	f.unlabel(number, label, by, at)
}

// SetDiff sets what DiffStat returns for pull request pr.
func (f *Issues) SetDiff(pr, lines int, files ...string) {
	f.Lock()
	defer f.Unlock()
	f.init()
	f.Diffs[pr] = Diff{Lines: lines, Files: slices.Clone(files)}
}

// Labels returns the labels issue number carries now.
func (f *Issues) Labels(number int) []string {
	f.Lock()
	defer f.Unlock()
	return slices.Clone(f.Issues[number].Labels)
}

// label adds label to the issue and records the event. The caller holds the lock.
func (f *Issues) label(number int, label, by string, at time.Time) {
	iss := f.Issues[number]
	if !slices.Contains(iss.Labels, label) {
		iss.Labels = append(iss.Labels, label)
	}
	iss.UpdatedAt = at
	f.Issues[number] = iss
	f.Events = append(f.Events, LabelEvent{Number: number, Label: label, Actor: by, At: at})
}

// unlabel removes label from the issue and records the event, if the issue carried it. The caller holds the
// lock.
func (f *Issues) unlabel(number int, label, by string, at time.Time) {
	iss, ok := f.Issues[number]
	if !ok || !slices.Contains(iss.Labels, label) {
		return
	}
	iss.Labels = slices.DeleteFunc(slices.Clone(iss.Labels), func(l string) bool { return l == label })
	iss.UpdatedAt = at
	f.Issues[number] = iss
	f.Events = append(f.Events, LabelEvent{Number: number, Label: label, Actor: by, At: at, Removed: true})
}

// ensure creates the labels the repository does not have. The caller holds the lock.
func (f *Issues) ensure(labels []string) {
	for _, l := range labels {
		if !f.RepoLabels[l] {
			f.RepoLabels[l] = true
			f.CreatedLabels = append(f.CreatedLabels, l)
		}
	}
}

func issueURL(n int) string { return fmt.Sprintf("https://forge.test/owner/repo/issues/%d", n) }

// Me returns Login.
func (f *Issues) Me() (string, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Me", 0); err != nil {
		return "", err
	}
	return f.Login, nil
}

// LabeledIssues returns the open issues carrying label, by number, without their comments.
func (f *Issues) LabeledIssues(label string) ([]core.Issue, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("LabeledIssues", 0, label); err != nil {
		return nil, err
	}
	var out []core.Issue
	for _, iss := range f.Issues {
		if iss.State == core.IssueOpen && slices.Contains(iss.Labels, label) {
			iss.Labels = slices.Clone(iss.Labels)
			iss.Comments = nil
			out = append(out, iss)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

// Issue returns one issue, open or closed, with its comments.
func (f *Issues) Issue(number int) (core.Issue, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Issue", number, number); err != nil {
		return core.Issue{}, err
	}
	iss, ok := f.Issues[number]
	if !ok {
		return core.Issue{}, ErrNoIssue
	}
	iss.Labels = slices.Clone(iss.Labels)
	iss.Comments = slices.Clone(iss.Comments)
	return iss, nil
}

// LabeledBy returns the actor and time of the latest "labeled" event of label on the issue.
func (f *Issues) LabeledBy(number int, label string) (string, time.Time, bool, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("LabeledBy", number, number, label); err != nil {
		return "", time.Time{}, false, err
	}
	if _, ok := f.Issues[number]; !ok {
		return "", time.Time{}, false, ErrNoIssue
	}
	for i := len(f.Events) - 1; i >= 0; i-- {
		if e := f.Events[i]; e.Number == number && e.Label == label && !e.Removed {
			return e.Actor, e.At, true, nil
		}
	}
	return "", time.Time{}, false, nil
}

// AddLabels puts the labels on the issue as Login, creating the ones the repository lacks.
func (f *Issues) AddLabels(number int, labels ...string) error {
	f.Lock()
	defer f.Unlock()
	args := []any{number}
	for _, l := range labels {
		args = append(args, l)
	}
	if err := f.call("AddLabels", number, args...); err != nil {
		return err
	}
	if _, ok := f.Issues[number]; !ok {
		return ErrNoIssue
	}
	f.ensure(labels)
	at := f.now()
	for _, l := range labels {
		if !slices.Contains(f.Issues[number].Labels, l) {
			f.label(number, l, f.Login, at)
		}
	}
	return nil
}

// RemoveLabel takes the label off the issue as Login; a label the issue does not carry is no error.
func (f *Issues) RemoveLabel(number int, label string) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("RemoveLabel", number, number, label); err != nil {
		return err
	}
	if _, ok := f.Issues[number]; !ok {
		return ErrNoIssue
	}
	f.unlabel(number, label, f.Login, f.now())
	return nil
}

// CommentIssue adds a comment by Login to the issue and records it in Commented.
func (f *Issues) CommentIssue(number int, body string) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("CommentIssue", number, number, body); err != nil {
		return err
	}
	iss, ok := f.Issues[number]
	if !ok {
		return ErrNoIssue
	}
	at := f.now()
	iss.Comments = append(slices.Clone(iss.Comments), core.IssueComment{Author: f.Login, Body: body, At: at})
	iss.UpdatedAt = at
	f.Issues[number] = iss
	f.Commented = append(f.Commented, IssueComment{Number: number, Body: body})
	return nil
}

// CreateIssue opens an issue by Login numbered after the highest one, with the labels (created when missing)
// put on it by Login, and records it in Created.
func (f *Issues) CreateIssue(title, body string, labels []string) (core.Issue, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("CreateIssue", 0, title, body, labels); err != nil {
		return core.Issue{}, err
	}
	n := 1
	for k := range f.Issues {
		if k >= n {
			n = k + 1
		}
	}
	at := f.now()
	f.Issues[n] = core.Issue{Number: n, Title: title, Body: body, URL: issueURL(n), Author: f.Login, State: core.IssueOpen, UpdatedAt: at}
	f.ensure(labels)
	for _, l := range labels {
		f.label(n, l, f.Login, at)
	}
	iss := f.Issues[n]
	iss.Labels = slices.Clone(iss.Labels)
	f.Created = append(f.Created, iss)
	return iss, nil
}

// DiffStat returns what SetDiff set for pull request pr; 0 lines and no files when nothing was set.
func (f *Issues) DiffStat(pr int) (int, []string, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("DiffStat", pr, pr); err != nil {
		return 0, nil, err
	}
	d := f.Diffs[pr]
	return d.Lines, slices.Clone(d.Files), nil
}

var _ core.IssueForge = (*Issues)(nil)
