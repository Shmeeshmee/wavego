// Package flow runs an ordered list of stored plans of one repository on its own: each plan's run starts
// when the plans it overlaps have merged, and is landed when it finishes (v2.14 SPEC F1-F5).
package flow

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/notify"
)

// Plan states and flow states (SPEC F3).
const (
	PlanWaiting = "waiting"
	PlanRunning = "running"
	PlanLanding = "landing"
	PlanMerged  = "merged"
	PlanStuck   = "stuck"
	PlanSkipped = "skipped"

	FlowRunning  = "running"
	FlowStopping = "stopping"
	FlowStopped  = "stopped"
	FlowFinished = "finished"
)

// Meta is a flow as it was made: flow.json.
type Meta struct {
	ID, Name, Project, Repo string
	Plans                   []string // stored plan names, in order
	Target                  string   // the branch runs and lands aim at
	Branch                  bool     // the flow branch flag; Target is then flow/<Name>
	Default                 string   // the repository's default branch
	Created                 time.Time
}

// Footprint is what a plan may touch: paths and services (SPEC F2).
type Footprint struct {
	Everything bool
	Why        string   // when Everything: why
	Paths      []string // cleaned, folders end in "/"
	Services   []string // "all" for the whole stack
	Skipped    []string // backticked §1 tokens not read as paths, in order, once each (SPEC S2)
}

// Lanes are the plans' dependencies and their display in lanes (SPEC F2).
type Lanes struct {
	Deps  map[string][]string // plan -> earlier plans it waits for
	Why   map[string][]string // plan -> one reason per dependency, same order
	Lanes [][]string          // for display (SPEC F2)
	// Shared are the notes of the shared files that did not order a plan (v2.26 SPEC S1): plan -> "also
	// changes <path> with <plan> (merged at its land)"; a plan with none has no entry.
	Shared map[string][]string
}

// Event is one line of a flow's events.jsonl.
type Event struct {
	Type string          `json:"type"` // flow.created | plan.started | plan.run_ended | plan.landing | plan.merged | plan.stuck | plan.skipped | plan.answered | flow.stopping | flow.stopped | flow.finished | flow.pr | supervisor.started
	Time time.Time       `json:"time"`
	Plan string          `json:"plan,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// PlanState is one plan of a flow, as its events leave it.
type PlanState struct {
	Name, State, Run, Land, Reason, Todo string
	PR                                   int
	PRURL                                string
	Question                             string // the open flow question's id, "" when none
	Note                                 string // the owner's note given to the land queued last (SPEC N2)
	// PRs are the pull requests of a run that opened several, in stack order, and PRURLs their addresses
	// (v2.22 SPEC S2); PR and PRURL are then the first part, for older readers. Both are empty for a run
	// with one pull request.
	PRs    []int    `json:"prs,omitempty"`
	PRURLs []string `json:"pr_urls,omitempty"`
}

// State is a flow: its Meta with the fold of its events.
type State struct {
	Meta
	Status  string
	Plans   []PlanState // in Meta.Plans order
	PRURL   string      // the flow branch's closing pull request
	PID     int         // the supervisor's, from supervisor.started
	Started time.Time
	Ended   time.Time // when it finished or stopped; zero while it goes on
}

// Store keeps the flows under Home/flows/<project>/<id>/.
type Store struct{ Home string }

// CreateIn is what Create is asked to make.
type CreateIn struct {
	Repo           string
	Plans          []string
	Name           string
	Branch, DryRun bool
}

// CreateOut is what Create made, or would make, or why it refused.
type CreateOut struct {
	ID       string
	Lanes    Lanes
	Target   string
	Problems []string // refusals; nothing is written when any
	// Estimates is the estimate of each plan and of the flow (v2.21 SPEC E2), in a dry run whose deps' run store
	// estimates; nil otherwise.
	Estimates *Estimates
	// Skipped are each plan's backticked §1 tokens not read as paths (v2.26 SPEC S2): plan -> tokens; a plan
	// with none has no entry.
	Skipped map[string][]string
}

// Estimates are the estimates of a flow's dry run: each plan's, in the order given, and the flow's.
type Estimates struct {
	Plans []PlanEstimate
	Total core.Estimate
}

// PlanEstimate is the estimate of one plan of a flow.
type PlanEstimate struct {
	Plan     string
	Estimate core.Estimate
}

// Deps are what the flow functions use; tests fake each.
type Deps struct {
	Store  Store
	Cfg    config.Config
	Repo   core.Repo
	Plans  func(repo, name string) (core.PlanSource, error) // a stored plan
	Runs   core.Store                                       // wavego's run store
	Forge  core.Forge
	Pub    core.Publisher
	Runner core.Runner
	Exec   func(ctx context.Context, dir string, args ...string) (stdout string, err error) // runs wavego; tests fake it
	Detach func(o detach.Options) (how, warning string, err error)
	Notify func(m notify.Message)
	Clock  core.Clock
	Out    io.Writer
}
