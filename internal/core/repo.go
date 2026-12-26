package core

import (
	"context"
	"time"
)

// Verdict says whether a package's worktree is ready to integrate.
type Verdict struct {
	Ready                 bool
	Reason, Stage, Commit string
}

// Repo is everything wavego does with git.
type Repo interface {
	Root() string
	Name() string
	CommonDir() string
	IsMainCheckout() (bool, error)
	Branch() (string, error)         // "" on a detached HEAD
	Head(ref string) (string, error) // short hash
	Dirty(dir string) (tracked, untracked []string, err error)
	WorktreePath(prefix string, id PackageID) string
	WorktreeBranch(prefix string, id PackageID) string
	IsWorktree(path string) bool
	EnsureWorktree(prefix string, id PackageID, from string) (path string, created bool, err error)
	Inspect(prefix string, id PackageID, baseHead string) (Verdict, error) // branch, clean, commit beyond baseHead
	RemoveWorktree(path string) error
	WaveWorktrees() ([]string, error) // paths of wt/* worktrees of this repo
	MergeInProgress() bool
	AbortMerge() error
	ResetHard(ref string) error            // rollback only
	Log(from, to string) ([]string, error) // one line per commit
	HasRemote() bool
	Contains(ref, commit string) bool
	SetBranch(name, commit string) error
	Push(branch string) error // never forces
	// RemoteHead returns the commit of branch on the remote, asked now; ok false: the remote has none. The commit
	// may not be in this repository.
	RemoteHead(branch string) (commit string, ok bool, err error)
	Switch(branch string) error      // checks out branch in Root; refuses a dirty tree
	Merge(ref, message string) error // --no-ff; on conflict aborts the merge and returns an error
	BranchExists(name string) bool   // a local branch
	// MainCheckout returns the folder of the main checkout, whatever folder the Repo was opened in.
	MainCheckout() string
	// RunCheckoutPath returns ../<repo>-<prefix>-run beside the main checkout.
	RunCheckoutPath(prefix string) string
	// CheckedOutAt returns the folder where branch is checked out (main checkout or any worktree), "" when nowhere.
	CheckedOutAt(branch string) (string, error)
	// EnsureRunCheckout makes branch from `from` when it does not exist, then adds the run checkout on it, or
	// reuses it. A folder at the path that is not a worktree of this repository on branch is refused.
	EnsureRunCheckout(prefix, branch, from string) (path string, created bool, err error)
	// At returns a Repo on the same repository whose Root is dir: Dirty(""), Branch, Head, Switch, Merge,
	// MergeInProgress, AbortMerge and ResetHard then work in dir.
	At(dir string) Repo
}

// Docker is what wavego does with the compose projects of a worktree.
type Docker interface {
	Available() bool
	Projects(worktree, mainCheckout string) []string
	Stop(worktree, mainCheckout string) (containers int, err error)
	Remove(worktree, mainCheckout string) (containers, networks, volumes int, err error)
	Bytes(worktree, mainCheckout string) int64
	Services(worktree, mainCheckout string) ([]string, error)      // compose services that have a container
	ComposeServices(dir string) ([]string, error)                  // names in the compose file of dir; nil when none
	Containers(worktree, mainCheckout string) ([]Container, error) // the containers of the worktree's projects
	Logs(containerID string, tail int) ([]byte, error)             // the last tail lines of a container's log
	// Up starts these services (nil: all) of the compose file in worktree, in the project named after its folder,
	// and waits up to wait until they are healthy, or running without a health check. The error of services that
	// did not get there has the last lines of their logs. ctx bounds the whole call, pulls and builds included.
	Up(ctx context.Context, worktree string, services []string, wait time.Duration) error
	StopServices(worktree, mainCheckout string) error  // stops the running containers, never removes
	ServicesBytes(worktree, mainCheckout string) int64 // memory in use by the running containers; 0 when unknown
	// ComposeConfig returns the resolved compose model of dir as JSON, the services of every profile included.
	ComposeConfig(dir string) ([]byte, error)
	ComposeVersion() (string, error) // such as "2.24.6"
	// UpProject is Up for a run's shared services: a compose project with a name of its own, from the compose files
	// of dir with the override file (dockerx.SharedOverride) on top.
	UpProject(ctx context.Context, dir, project, override string, services []string, wait time.Duration) error
	Port(project, service string, port int) (int, error) // the port on this machine of a service's TCP port
	// RemoveProject removes the containers, networks and volumes of a project UpProject started; it refuses a
	// project with a container that was started otherwise. Nothing left to remove is no error.
	RemoveProject(project string) error
}

// Publisher opens pull requests.
type Publisher interface {
	Open(PRRequest) (PRResult, error) // creates or updates, then requests Copilot once
	Merged(url string) (bool, error)
}

// PRRequest is a pull request to open or update.
type PRRequest struct{ Head, Base, Title, Body string }

// PRResult is the pull request opened or updated; Copilot is "requested", "already" or "failed".
type PRResult struct {
	URL     string
	Updated bool
	Copilot string
}
