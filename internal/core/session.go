package core

import (
	"context"
	"time"
)

// MemProbe reads the machine's memory and a session's cgroup.
type MemProbe interface {
	Available() (int64, error) // MemAvailable
	Total() (int64, error)
	Cgroup(scope string) (current, peak int64, err error)
	ScopesAvailable() bool
	Tree(pid int) (rss int64, err error) // resident memory of pid and every descendant, from /proc
}

// LeaseRequest asks the queue for memory for one session.
type LeaseRequest struct {
	RunID, Project string
	Pkg            PackageID
	Kind           string
	Estimate       int64
	RunMax         int
	Force          bool   // skip the memory test and the "never" test; session counts still apply
	Class          string // memory class: "bare" | "stack" | "svc:a,b"; "" is read as "stack"
	// Score is the seconds of the longest chain of packages that starts with this one (v2.33 SPEC G4); 0: none.
	// Waiting requests of one run are admitted by it, the highest first.
	Score int64 `json:"Score,omitempty"`
}

// Lease is a request in the queue, waiting or running.
type Lease struct {
	ID string
	LeaseRequest
	State                 string // queued | running
	EnqueuedAt, StartedAt time.Time
	OwnerPID              int
	Reason                string // why it waits
}

// Queue admits sessions of every run on this machine by memory.
type Queue interface {
	Estimate(project, kind, class string, planFixed int64) int64 // class "" is read as "stack"
	Enqueue(LeaseRequest) (string, error)
	TryAdmit(id string) (ok bool, reason string, err error) // poll every 2 s; "never" in reason: cannot ever fit
	Used(id string, current int64) error
	Release(id string, peak int64) error
	Snapshot() ([]Lease, error)
	Pause(until time.Time, reason string) error        // no lease is admitted on this machine before until
	Paused() (until time.Time, reason string, ok bool) // ok: paused now
	Estimates() ([]EstimateRow, error)                 // the estimate per project and kind, and its source
	Close() error
}

// EstimateRow is the estimate the queue would use for one project and kind of session.
type EstimateRow struct {
	Project, Kind string
	Class         string // "bare" | "stack" | "svc:a,b"
	Estimate      int64
	Source        string  // "learned" | "default"
	Peaks         []int64 // newest last, at most ten
}

// The sources of EstimateRow.
const (
	EstimateLearned = "learned"
	EstimateDefault = "default"
)

// The kinds of session.
const (
	KindPackage     = "package"
	KindIntegration = "integration"
)

// SessionSpec is everything needed to start one claude session.
type SessionSpec struct {
	Kind, Name, Dir, Prompt string
	Settings
	ModelFrom              string // where Model came from: FromRow and the others (v2.30)
	EffortFrom             string // where Effort came from
	SessionID              string // wavego's choice for a fresh start
	ResumeID               string // set: resume that session with Prompt
	AddDirs                []string
	Env                    []string
	StreamPath, StderrPath string
	Timeout, IdleTimeout   time.Duration
	MemMax                 int64  // 0: no cap
	Scope                  string // unit name when capped
	StrictMCP              bool   // start without the user's MCP servers
	RequireCap             bool   // refuse to start without a scope
}

// SessionResult is how a session ended.
type SessionResult struct {
	Exit                        int
	Signal                      string
	OOM                         bool
	Timeout                     string
	Duration                    time.Duration
	SessionID, FinalText, Error string
	Turns                       int
	Usage                       Usage
	RateLimited                 bool      // the session ended on a rate limit
	ResetsAt                    time.Time // when the limit resets; zero when unknown
}

// Launcher starts claude sessions.
type Launcher interface {
	Start(ctx context.Context, spec SessionSpec, emit func(Event)) (Session, error)
}

// Session is a running claude session.
type Session interface {
	PID() int
	Scope() string
	Wait() SessionResult
	Stop(grace time.Duration)
}
