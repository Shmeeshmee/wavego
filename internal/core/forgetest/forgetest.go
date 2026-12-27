// Package forgetest is an in-memory core.Forge for the tests of every package.
package forgetest

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Call is one recorded call of the fake: the method's name and its arguments, in order.
type Call struct {
	Method string
	Args   []any
}

// String writes the call as "Method(arg, arg)".
func (c Call) String() string {
	parts := make([]string, len(c.Args))
	for i, a := range c.Args {
		parts[i] = fmt.Sprint(a)
	}
	return c.Method + "(" + strings.Join(parts, ", ") + ")"
}

// Reply is a reply the fake was asked to post.
type Reply struct {
	Number  int
	Comment core.Comment
	Body    string
}

// Merge is a merge the fake was asked to do.
type Merge struct {
	Number       int
	Method       string
	DeleteBranch bool
}

// Retarget is a change of a pull request's base the fake was asked to make.
type Retarget struct {
	Number   int
	From, To string
}

// Posted is a conversation comment the fake was asked to post (v1.8).
type Posted struct {
	Number int
	Body   string
}

// ErrNotFound is returned for a pull request the fake does not have.
var ErrNotFound = errors.New("forgetest: no such pull request")

// ErrConflict is returned by UpdateBranch for a pull request whose Mergeable is "conflicting".
var ErrConflict = errors.New("forgetest: the base does not merge cleanly")

// Fake is an in-memory core.Forge. Tests set its state directly; every call is recorded in Calls, in order.
// It is safe for concurrent use; read its fields after the code under test is done, or under Lock.
type Fake struct {
	sync.Mutex

	Login string                   // what Me returns
	PRs   map[int]core.PullRequest // open pull requests by number; Merge removes one
	// Closed are the merged and closed pull requests by number: Merge moves one here with State "merged"
	// and MergedInto its base. ByHead finds them; Open and Get do not.
	Closed     map[int]core.PullRequest
	ReviewsOf  map[int][]core.Review  // by pull request number
	CommentsOf map[int][]core.Comment // by pull request number
	ChecksOf   map[int][]core.Check   // by pull request number
	Logs       map[string]string      // failed logs by Check.RunID, else by Check.Name
	Pushes     map[int]time.Time      // LastPush by pull request number
	// Errs makes a method fail: the key is the method's name ("Merge"), or the name and the pull request
	// number ("Merge 3"), which wins.
	Errs map[string]error
	// RequestedOf are the logins RequestedReviewers returns, by pull request number; empty by default
	// (v2.14). RequestReview does not add to it: it records into Requested.
	RequestedOf map[int][]string
	// FilesOf are the files PRFiles returns, by pull request number (v2.22); MarkViewed sets Viewed on the
	// ones it marks.
	FilesOf map[int][]core.PRFile
	// BaseChecksOf are the checks BaseChecks returns, by commit (v2.25).
	BaseChecksOf map[string][]core.Check
	// BehindOf is the base head Behind reports a pull request behind, by number; a pull request not in it is
	// up to date (v2.25).
	BehindOf map[int]string
	// BaseHead is the base head Behind reports for a pull request not in BehindOf; "" by default (v2.25).
	BaseHead string
	// OnRerun, when set, is called after RerunFailed records its run ids, outside the fake's lock, so a test
	// can change the checks the re-run brings (v2.25).
	OnRerun func(runIDs []string)

	Calls     []Call
	Replies   []Reply
	Resolved  []string // thread ids
	Requested map[int][]string
	Updated   []int
	Merged    []Merge
	Retargets []Retarget
	Posted    []Posted         // Comment calls, in order
	Viewed    map[int][]string // paths MarkViewed marked, by pull request number, in order
	Reruns    [][]string       // the run ids of each RerunFailed call, in order (v2.25)
}

// New returns an empty fake signed in as login.
func New(login string) *Fake {
	return &Fake{
		Login: login, PRs: map[int]core.PullRequest{}, Closed: map[int]core.PullRequest{}, ReviewsOf: map[int][]core.Review{},
		CommentsOf: map[int][]core.Comment{}, ChecksOf: map[int][]core.Check{}, Logs: map[string]string{},
		Pushes: map[int]time.Time{}, Errs: map[string]error{}, Requested: map[int][]string{},
	}
}

// Add puts a pull request in the fake, with its reviews, comments and checks. A pull request whose State is
// "merged" or "closed" goes to Closed; any other is open.
func (f *Fake) Add(pr core.PullRequest, reviews []core.Review, comments []core.Comment, checks []core.Check) {
	f.Lock()
	defer f.Unlock()
	f.init()
	if pr.State == core.PRStateMerged || pr.State == core.PRStateClosed {
		f.Closed[pr.Number] = pr
	} else {
		f.PRs[pr.Number] = pr
	}
	f.ReviewsOf[pr.Number] = reviews
	f.CommentsOf[pr.Number] = comments
	f.ChecksOf[pr.Number] = checks
}

// CallLog returns the recorded calls, each as "Method(arg, arg)".
func (f *Fake) CallLog() []string {
	f.Lock()
	defer f.Unlock()
	out := make([]string, len(f.Calls))
	for i, c := range f.Calls {
		out[i] = c.String()
	}
	return out
}

func (f *Fake) init() {
	if f.PRs == nil {
		f.PRs = map[int]core.PullRequest{}
	}
	if f.Closed == nil {
		f.Closed = map[int]core.PullRequest{}
	}
	if f.ReviewsOf == nil {
		f.ReviewsOf = map[int][]core.Review{}
	}
	if f.CommentsOf == nil {
		f.CommentsOf = map[int][]core.Comment{}
	}
	if f.ChecksOf == nil {
		f.ChecksOf = map[int][]core.Check{}
	}
	if f.Requested == nil {
		f.Requested = map[int][]string{}
	}
}

// call records a call and returns the error set for it, if any. The caller holds the lock.
func (f *Fake) call(method string, number int, args ...any) error {
	f.init()
	f.Calls = append(f.Calls, Call{Method: method, Args: args})
	if number > 0 {
		if err := f.Errs[fmt.Sprintf("%s %d", method, number)]; err != nil {
			return err
		}
	}
	return f.Errs[method]
}

// Me returns Login.
func (f *Fake) Me() (string, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Me", 0); err != nil {
		return "", err
	}
	return f.Login, nil
}

// Open returns the open pull requests, of author when it is not "", by number.
func (f *Fake) Open(author string) ([]core.PullRequest, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Open", 0, author); err != nil {
		return nil, err
	}
	var out []core.PullRequest
	for _, pr := range f.PRs {
		if author == "" || pr.Author == author {
			out = append(out, pr)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number < out[j].Number })
	return out, nil
}

// Get returns one open pull request as it was put in, State and MergedInto included; one in Closed gives
// ErrNotFound, as before v1.7 (ByHead finds those).
func (f *Fake) Get(number int) (core.PullRequest, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Get", number, number); err != nil {
		return core.PullRequest{}, err
	}
	pr, ok := f.PRs[number]
	if !ok {
		return core.PullRequest{}, ErrNotFound
	}
	return pr, nil
}

// ByHead returns the newest (highest-numbered) pull request of the head branch, open or from Closed. An
// open one without a State comes back as "open".
func (f *Fake) ByHead(branch string) (core.PullRequest, bool, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("ByHead", 0, branch); err != nil {
		return core.PullRequest{}, false, err
	}
	var best core.PullRequest
	found := false
	for _, set := range []map[int]core.PullRequest{f.PRs, f.Closed} {
		for _, pr := range set {
			if pr.Head == branch && (!found || pr.Number > best.Number) {
				best, found = pr, true
			}
		}
	}
	if !found {
		return core.PullRequest{}, false, nil
	}
	if _, open := f.PRs[best.Number]; open && best.State == "" {
		best.State = core.PRStateOpen
	}
	return best, true, nil
}

// Reviews returns what was put in for number.
func (f *Fake) Reviews(number int) ([]core.Review, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Reviews", number, number); err != nil {
		return nil, err
	}
	return append([]core.Review(nil), f.ReviewsOf[number]...), nil
}

// RequestedReviewers returns RequestedOf[number], nil when it has none; a *core.PartialReviewersError set in
// Errs comes with the logins, as from the real forge (v2.32).
func (f *Fake) RequestedReviewers(number int) ([]string, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("RequestedReviewers", number, number); err != nil {
		var partial *core.PartialReviewersError
		if errors.As(err, &partial) {
			return append([]string(nil), f.RequestedOf[number]...), err
		}
		return nil, err
	}
	return append([]string(nil), f.RequestedOf[number]...), nil
}

// PRFiles returns FilesOf[number], nil when it has none.
func (f *Fake) PRFiles(number int) ([]core.PRFile, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("PRFiles", number, number); err != nil {
		return nil, err
	}
	return append([]core.PRFile(nil), f.FilesOf[number]...), nil
}

// MarkViewed records the paths in Viewed and sets Viewed on the files of FilesOf it names; marked counts
// every path given.
func (f *Fake) MarkViewed(number int, paths []string) (int, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("MarkViewed", number, number, strings.Join(paths, " ")); err != nil {
		return 0, err
	}
	if f.Viewed == nil {
		f.Viewed = map[int][]string{}
	}
	f.Viewed[number] = append(f.Viewed[number], paths...)
	files := f.FilesOf[number]
	for i := range files {
		for _, p := range paths {
			if files[i].Path == p {
				files[i].Viewed = true
			}
		}
	}
	return len(paths), nil
}

// Comments returns what was put in for number, with the threads resolved so far marked.
func (f *Fake) Comments(number int) ([]core.Comment, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Comments", number, number); err != nil {
		return nil, err
	}
	return append([]core.Comment(nil), f.CommentsOf[number]...), nil
}

// Checks returns what was put in for number.
func (f *Fake) Checks(number int) ([]core.Check, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Checks", number, number); err != nil {
		return nil, err
	}
	return append([]core.Check(nil), f.ChecksOf[number]...), nil
}

// FailedLog returns the last maxBytes of the log put in for the check (by RunID, else by name).
func (f *Fake) FailedLog(c core.Check, maxBytes int) (string, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("FailedLog", 0, c.Name, maxBytes); err != nil {
		return "", err
	}
	log, ok := f.Logs[c.RunID]
	if !ok || c.RunID == "" {
		log = f.Logs[c.Name]
	}
	if maxBytes > 0 && len(log) > maxBytes {
		log = log[len(log)-maxBytes:]
	}
	return log, nil
}

// LastPush returns what was put in for number.
func (f *Fake) LastPush(number int) (time.Time, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("LastPush", number, number); err != nil {
		return time.Time{}, err
	}
	return f.Pushes[number], nil
}

// Reply records a reply.
func (f *Fake) Reply(number int, c core.Comment, body string) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Reply", number, number, c.ID, body); err != nil {
		return err
	}
	f.Replies = append(f.Replies, Reply{Number: number, Comment: c, Body: body})
	return nil
}

// Resolve records the thread and marks its comments resolved.
func (f *Fake) Resolve(threadID string) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Resolve", 0, threadID); err != nil {
		return err
	}
	f.Resolved = append(f.Resolved, threadID)
	for n, cs := range f.CommentsOf {
		for i := range cs {
			if cs[i].ThreadID == threadID && threadID != "" {
				cs[i].Resolved = true
			}
		}
		f.CommentsOf[n] = cs
	}
	return nil
}

// RequestReview records the request.
func (f *Fake) RequestReview(number int, login string) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("RequestReview", number, number, login); err != nil {
		return err
	}
	f.Requested[number] = append(f.Requested[number], login)
	return nil
}

// UpdateBranch records the update; a pull request whose Mergeable is "conflicting" gives ErrConflict.
func (f *Fake) UpdateBranch(number int) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("UpdateBranch", number, number); err != nil {
		return err
	}
	pr, ok := f.PRs[number]
	if !ok {
		return ErrNotFound
	}
	if pr.Mergeable == core.MergeableConflict {
		return ErrConflict
	}
	f.Updated = append(f.Updated, number)
	return nil
}

// Merge records the merge and removes the pull request from the open ones.
func (f *Fake) Merge(number int, method string, deleteBranch bool) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Merge", number, number, method, deleteBranch); err != nil {
		return err
	}
	pr, ok := f.PRs[number]
	if !ok {
		return ErrNotFound
	}
	delete(f.PRs, number)
	pr.State, pr.MergedInto = core.PRStateMerged, pr.Base
	f.Closed[number] = pr
	f.Merged = append(f.Merged, Merge{Number: number, Method: method, DeleteBranch: deleteBranch})
	return nil
}

// SetBase records the change and points the fake pull request at base.
func (f *Fake) SetBase(number int, base string) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("SetBase", number, number, base); err != nil {
		return err
	}
	pr, ok := f.PRs[number]
	if !ok {
		return ErrNotFound
	}
	f.Retargets = append(f.Retargets, Retarget{Number: number, From: pr.Base, To: base})
	pr.Base = base
	f.PRs[number] = pr
	return nil
}

// Block marks the check name of pull request number as blocked for an account reason: State "fail",
// Blocked set, BlockedReason the reason. A check the fake does not have is added.
func (f *Fake) Block(number int, name, reason string) {
	f.Lock()
	defer f.Unlock()
	f.init()
	cs := f.ChecksOf[number]
	for i := range cs {
		if cs[i].Name == name {
			cs[i].State, cs[i].Blocked, cs[i].BlockedReason = core.CheckFail, true, reason
			return
		}
	}
	f.ChecksOf[number] = append(cs, core.Check{Name: name, State: core.CheckFail, Blocked: true, BlockedReason: reason})
}

// Comment records a conversation comment on an open pull request.
func (f *Fake) Comment(number int, body string) error {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Comment", number, number, body); err != nil {
		return err
	}
	if _, ok := f.PRs[number]; !ok {
		return ErrNotFound
	}
	f.Posted = append(f.Posted, Posted{Number: number, Body: body})
	return nil
}

// RerunFailed records the run ids in Reruns, then calls OnRerun when it is set.
func (f *Fake) RerunFailed(runIDs []string) error {
	f.Lock()
	if err := f.call("RerunFailed", 0, strings.Join(runIDs, " ")); err != nil {
		f.Unlock()
		return err
	}
	f.Reruns = append(f.Reruns, append([]string(nil), runIDs...))
	hook := f.OnRerun
	f.Unlock()
	if hook != nil {
		hook(runIDs)
	}
	return nil
}

// BaseChecks returns BaseChecksOf[sha], nil when it has none.
func (f *Fake) BaseChecks(sha string) ([]core.Check, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("BaseChecks", 0, sha); err != nil {
		return nil, err
	}
	return append([]core.Check(nil), f.BaseChecksOf[sha]...), nil
}

// Behind reports a pull request behind when BehindOf has its base head; an unknown pull request is an error.
func (f *Fake) Behind(number int) (bool, string, error) {
	f.Lock()
	defer f.Unlock()
	if err := f.call("Behind", number, number); err != nil {
		return false, "", err
	}
	if _, ok := f.PRs[number]; !ok {
		return false, "", ErrNotFound
	}
	if head, ok := f.BehindOf[number]; ok {
		return true, head, nil
	}
	return false, f.BaseHead, nil
}

var _ core.Forge = (*Fake)(nil)
