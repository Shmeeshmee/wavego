package core

import "time"

// PullRequest is one pull request as the forge reports it.
type PullRequest struct {
	Number           int
	URL, Title, Body string
	Author           string
	Head, Base       string // branch names
	HeadSHA          string
	FromFork, Draft  bool
	Mergeable        string // "mergeable" | "conflicting" | "unknown"
	State            string // "open" | "merged" | "closed" (v1.7)
	MergedInto       string // the base it was merged into; "" unless merged
}

// The values of PullRequest.State.
const (
	PRStateOpen   = "open"
	PRStateMerged = "merged"
	PRStateClosed = "closed"
)

// The values of PullRequest.Mergeable.
const (
	MergeableYes      = "mergeable"
	MergeableConflict = "conflicting"
	MergeableUnknown  = "unknown"
)

// Review is one review of a pull request.
type Review struct {
	Author string
	Bot    bool
	State  string // "approved" | "changes_requested" | "commented" | "dismissed"
	Body   string
	At     time.Time
}

// The values of Review.State.
const (
	ReviewApproved         = "approved"
	ReviewChangesRequested = "changes_requested"
	ReviewCommented        = "commented"
	ReviewDismissed        = "dismissed"
)

// Comment is a review comment (on a line, in a thread) or a conversation comment.
type Comment struct {
	ID, ThreadID string // ThreadID "" for a conversation comment
	Author       string
	Bot          bool
	Path         string // "" for a conversation comment
	Line         int    // 0 for a conversation comment
	Body         string
	At           time.Time
	Resolved     bool
}

// Check is one CI check of a pull request's head.
type Check struct {
	Name  string
	State string // "pass" | "fail" | "pending" | "skipped"
	RunID string // for the log; "" when there is none
	// Blocked is set when the check never started for an account reason (billing, spending limit, minutes
	// used up); such a check keeps State "fail" (v1.8). There is no "blocked" Check.State.
	Blocked       bool
	BlockedReason string // the forge's words, at most 200 characters; "" unless Blocked
}

// The values of Check.State.
const (
	CheckPass    = "pass"
	CheckFail    = "fail"
	CheckPending = "pending"
	CheckSkipped = "skipped"
)

// Forge is everything wavego asks of the repository's forge (GitHub, through gh).
type Forge interface {
	Me() (login string, err error)
	Open(author string) ([]PullRequest, error) // open pull requests, optionally of one author
	Get(number int) (PullRequest, error)
	Reviews(number int) ([]Review, error)
	Comments(number int) ([]Comment, error) // review comments and conversation comments
	Checks(number int) ([]Check, error)
	FailedLog(c Check, maxBytes int) (string, error) // the tail
	LastPush(number int) (time.Time, error)          // time of the head commit's push
	Reply(number int, c Comment, body string) error
	Resolve(threadID string) error
	RequestReview(number int, login string) error
	UpdateBranch(number int) error // bring the base in; an error on conflict
	Merge(number int, method string, deleteBranch bool) error
	SetBase(number int, base string) error // re-point a pull request to another base branch
	Comment(number int, body string) error // a conversation comment on the pull request (v1.8)
	// ByHead returns the newest pull request of that head branch, in any state; found is false when there
	// is none.
	ByHead(branch string) (pr PullRequest, found bool, err error)
	// RequestedReviewers returns the logins still requested to review the pull request (v2.14 SPEC C1): those of
	// GitHub's REST list and of GraphQL's reviewRequests together. When only GraphQL could not be read, it returns
	// the REST logins with a *PartialReviewersError (v2.32 SPEC S1).
	RequestedReviewers(number int) ([]string, error)
	// PRFiles lists the files a pull request changes, every page, with whether the signed-in user marked each
	// viewed and it has not changed since (v2.22 SPEC V1).
	PRFiles(number int) ([]PRFile, error)
	// MarkViewed marks the paths of a pull request viewed for the signed-in user; marked is how many were
	// (v2.22 SPEC V1).
	MarkViewed(number int, paths []string) (marked int, err error)
	// RerunFailed re-runs the failed jobs of each workflow run (gh run rerun <id> --failed) (v2.25 SPEC L2).
	RerunFailed(runIDs []string) error
	// BaseChecks returns the checks of a commit, the latest run per check name (v2.25 SPEC L3).
	BaseChecks(sha string) ([]Check, error)
	// Behind reports whether a pull request is behind its base (mergeStateStatus BEHIND, or the base's head
	// is not an ancestor of the head), with the base's head commit (v2.25 SPEC L1).
	Behind(number int) (behind bool, baseHead string, err error)
}

// PartialReviewersError comes with the logins RequestedReviewers could read when GraphQL's pending review
// requests could not be read: the logins count, and the caller may say what is missing (v2.32 SPEC S1).
type PartialReviewersError struct{ Err error }

func (e *PartialReviewersError) Error() string {
	return "the pending review requests could not be read, only the requested reviewers: " + e.Err.Error()
}

func (e *PartialReviewersError) Unwrap() error { return e.Err }

// PRFile is one file a pull request changes.
type PRFile struct {
	Path   string
	Viewed bool // marked viewed and unchanged since: GitHub's viewerViewedState VIEWED
}
