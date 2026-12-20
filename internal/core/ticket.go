package core

import "time"

// TicketState is where a ticket, a GitHub issue wavego works on, stands (v2.8).
type TicketState string

// The values of TicketState.
const (
	TicketPicked   TicketState = "picked"
	TicketPlanning TicketState = "planning"
	TicketQuestion TicketState = "question"
	TicketRunning  TicketState = "running"
	TicketReview   TicketState = "review"
	TicketMerging  TicketState = "merging"
	TicketMerged   TicketState = "merged"
	TicketBlocked  TicketState = "blocked"
	TicketDropped  TicketState = "dropped"
	TicketIgnored  TicketState = "ignored"
)

// TicketStates lists every TicketState in the order a ticket goes through them.
var TicketStates = []TicketState{
	TicketPicked, TicketPlanning, TicketQuestion, TicketRunning, TicketReview, TicketMerging, TicketMerged,
	TicketBlocked, TicketDropped, TicketIgnored,
}

// Valid reports whether s is one of TicketStates.
func (s TicketState) Valid() bool {
	for _, x := range TicketStates {
		if s == x {
			return true
		}
	}
	return false
}

// IssueComment is one conversation comment of an issue.
type IssueComment struct {
	Author string
	Bot    bool
	Body   string
	At     time.Time
}

// The values of Issue.State.
const (
	IssueOpen   = "open"
	IssueClosed = "closed"
)

// Issue is one issue as the forge reports it.
type Issue struct {
	Number           int
	Title, Body, URL string
	Author, State    string // State "open" | "closed"
	Labels           []string
	Comments         []IssueComment // filled by Issue(), not by LabeledIssues()
	UpdatedAt        time.Time
}

// Ticket is what wavego keeps of one issue it works on, in $WAVEGO_HOME/projects/<project>/tickets/<n>.json.
type Ticket struct {
	Repo      string      `json:"repo"`
	Number    int         `json:"number"`
	Title     string      `json:"title"`
	URL       string      `json:"url"`
	LabeledBy string      `json:"labeled_by"`
	Merge     bool        `json:"merge"`
	State     TicketState `json:"state"`
	Summary   string      `json:"summary,omitempty"`
	Questions []string    `json:"questions,omitempty"`
	AskedAt   time.Time   `json:"asked_at,omitempty"`
	BlockedAt time.Time   `json:"blocked_at,omitempty"` // when it last became blocked; a /retry must come after
	Files     []string    `json:"files,omitempty"`
	Plan      string      `json:"plan,omitempty"` // stored plan name, issue-<n>
	Run       string      `json:"run,omitempty"`
	After     string      `json:"after,omitempty"` // the run it waited for
	PR        int         `json:"pr,omitempty"`
	CostUSD   float64     `json:"cost_usd,omitempty"`
	Reason    string      `json:"reason,omitempty"`    // why blocked, ignored or waiting
	Commented TicketState `json:"commented,omitempty"` // the last state a comment was written for
	// Stage is "start" on a blocked ticket whose stored plan's run did not start (v2.11): later polls start it
	// again, StartTries counts those tries.
	Stage      string    `json:"stage,omitempty"`
	StartTries int       `json:"start_tries,omitempty"`
	Updated    time.Time `json:"updated"`
}

// IssueForge is what tickets ask of the repository's forge (GitHub, through gh). internal/forge implements it;
// internal/core/forgetest has an in-memory fake.
type IssueForge interface {
	Me() (string, error)
	LabeledIssues(label string) ([]Issue, error) // open issues carrying label, without comments
	Issue(number int) (Issue, error)             // with comments
	// LabeledBy returns who made the latest "labeled" event that put label on the issue, and when; found is
	// false when there is none.
	LabeledBy(number int, label string) (login string, at time.Time, found bool, err error)
	AddLabels(number int, labels ...string) error // creates missing labels in the repository
	RemoveLabel(number int, label string) error   // no error when absent
	CommentIssue(number int, body string) error
	CreateIssue(title, body string, labels []string) (Issue, error)
	DiffStat(pr int) (lines int, files []string, err error) // added+removed lines and changed paths
}
