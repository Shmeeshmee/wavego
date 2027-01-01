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
	// OwnerPID and OwnerStart are the process the lease belongs to, when that is not the one that asks: a check
	// inside a session asks for its supervisor (v2.34). 0: this process. Lease.OwnerPID is the one to read.
	OwnerPID   int      `json:"OwnerPID,omitempty"`
	OwnerStart int64    `json:"OwnerStart,omitempty"`
	Services   []string `json:"Services,omitempty"` // the compose services of a container request; nil: all
}

// Lease is a request in the queue, waiting or running.
type Lease struct {
	ID string
	LeaseRequest
	State                 string // queued | running
	EnqueuedAt, StartedAt time.Time
	OwnerPID              int
	Reason                string // why it waits
	// Idle and HoldUntil are of a running container lease (v2.34 SPEC C3): since when no check uses its
	// containers, zero while one does, and until when they stay up for work by hand, zero when not held.
	Idle      time.Time `json:"Idle,omitzero"`
	HoldUntil time.Time `json:"HoldUntil,omitzero"`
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

// ContainerQueue is a Queue that keeps container leases too (v2.34 SPEC C3 to C5); the machine's queue is one.
type ContainerQueue interface {
	Queue
	// SetIdle marks a running container lease as idle since since, held until holdUntil when set; a zero since:
	// in use again. It fails when the containers are being stopped: ask for a new lease.
	SetIdle(id string, since, holdUntil time.Time) error
	Touch(id string) error                           // a waiting request is still wanted; one not touched for 5 min is dropped
	Place(id string) (place, of int, err error)      // among the waiting requests of its kind, from 1; 0: running
	SetScore(id string, score int64) error           // the score of now
	IdleToStop(owner int) ([]Lease, error)           // the idle leases of process owner to stop and release now
	Containers() (ContainerUse, error)               // for the pages
	SetContainers(maxStacks int, idle time.Duration) // containers.max and containers.idle
}

// ContainerUse is what the containers of every run on this machine use.
type ContainerUse struct {
	Stacks  int   // container leases that run, idle ones too
	Bytes   int64 // their memory
	Waiting int   // container requests that wait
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
	// CapKills is how many of its processes the kernel killed at its memory cap. Above zero with OOM false the
	// session lived on.
	CapKills  int
	KillCause string // see SessionExitedData.KillCause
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
