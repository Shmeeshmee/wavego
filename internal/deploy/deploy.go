// Package deploy deploys a commit of a repository's default branch to staging through the repository's own
// GitHub Actions workflow, follows the workflow run to its end, and starts a fix session when it fails (v2.18).
// Production is never deployed.
//
// A deploy is a run of kind core.RunKindDeploy, prefix core.DeployPrefix, with one package core.DeployPkg of
// its commit.
package deploy

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

// Actions are the GitHub Actions calls a deploy makes. core.Forge is not changed: internal/forge's gh has
// these methods, and tests pass a fake.
type Actions interface {
	// WorkflowRuns lists the runs of a workflow file for commit sha on branch, the newest first.
	WorkflowRuns(file, branch, sha string) ([]forge.WorkflowRun, error)
	// DispatchWorkflow starts the workflow file on ref (`gh workflow run <file> --ref <ref>`).
	DispatchWorkflow(file, ref string) error
	// WorkflowInfo tells whether the workflow file on ref has a push trigger on ref and workflow_dispatch.
	WorkflowInfo(file, ref string) (push, dispatch bool, err error)
	// FailedJobLogs returns the last maxBytes of the log of each failed job of a run, by job name.
	FailedJobLogs(runID int64, maxBytes int) (map[string]string, error)
}

// The verdicts of a deploy's Result.
const (
	VerdictDone    = core.VerdictDone    // the workflow run succeeded
	VerdictWaiting = core.VerdictWaiting // it needs the owner: not started, cancelled, skipped, billing, a failure outside the repository
	VerdictFailed  = core.VerdictFailed  // it failed and wavego could not fix it
)

// Result is how a deploy, or one step of it, ended.
type Result struct{ Verdict, Stage, Reason, RunURL, Commit string } // verdict: done | waiting | failed

// Options are a deploy's choices from the command line.
type Options struct {
	Commit string // the commit to deploy; "": the head of the default branch
	Detach bool   // run in the background
}

// Deps are what a deploy run works with; the command line builds them and tests pass fakes.
type Deps struct {
	Cfg      config.Config
	Repo     core.Repo
	Store    core.Store
	Queue    core.Queue
	Launcher core.Launcher
	Leaser   core.Leaser
	Forge    core.Forge
	Actions  Actions
	Pub      core.Publisher
	Clock    core.Clock
	Runner   core.Runner
	Out      io.Writer
}

// ErrNotBuilt is what a stub of this package returns until the package of v2.18 that builds it is merged.
//
// Follow, Run and Fix are variables so that the package building one sets it from an init of its own file
// (`func init() { Follow = follow }`) without touching this one, and so that tests of the others can fake it.
var ErrNotBuilt = errors.New("deploy: not built yet")

// Follow finds the workflow run of target t for commit sha on branch, dispatching the workflow when none
// appeared and it can be, and follows it until it completes or timeout passes (v2.18 D2). Package 1.1.
var Follow = func(ctx context.Context, a Actions, clock core.Clock, t config.Target, branch, sha string, timeout time.Duration) (forge.WorkflowRun, Result) {
	return forge.WorkflowRun{}, Result{Verdict: VerdictFailed, Reason: ErrNotBuilt.Error(), Commit: sha}
}

// Run is the deploy run of a commit: it returns the run's id (v2.18 D2). Package 1.2.
var Run = func(ctx context.Context, d Deps, o Options) (runID string, err error) {
	return "", ErrNotBuilt
}

// Fix runs the fix session of a failed workflow run and opens its pull request (v2.18 D4). Package 1.3.
var Fix = func(ctx context.Context, d Deps, run forge.WorkflowRun, logs map[string]string, sha string) (prURL string, res Result) {
	return "", Result{Verdict: VerdictFailed, Reason: ErrNotBuilt.Error(), Commit: sha, RunURL: run.URL}
}
