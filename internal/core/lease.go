package core

import (
	"context"
	"strconv"
	"strings"
)

// SessionLease is what a session holds while it runs: a place in the machine's queue with its memory
// estimate (v2.0 INTERFACES §3, named Lease there; the name Lease is the queue's record of a request).
type SessionLease interface {
	// Release gives the place back; peakBytes above zero is the session's peak, for the estimate to learn.
	Release(peakBytes int64)
	// Stopped is closed when the guard chose this session to stop.
	Stopped() <-chan struct{}
}

// Leaser hands out leases; the queue implements it. Acquire waits until the session is admitted, the context
// ends, or the queue says it can never run.
type Leaser interface {
	Acquire(ctx context.Context, run, pkg, kind, class string) (SessionLease, error)
}

// The kinds of session v2.0 adds to KindPackage and KindIntegration: a land's fix session under the queue
// (SPEC §3) and a run's triage session (SPEC §4).
const (
	KindLand   = "land"
	KindTriage = "triage"
)

// KindTicketPlan is the kind of a ticket's planning session (v2.9 SPEC Q1). Its lease's run and package are
// TicketPlanPkg of the issue, which TicketPlanLabel shows as "ticket plan #<n>".
const KindTicketPlan = "ticketplan"

// KindTest is the kind of a test run's session, one per area (v2.23 T2). Until a peak is measured the queue
// estimates it as a "bare" session, 2 GB by default.
const KindTest = "test"

// KindProgress is the kind of the session that writes the story of a progress report (v2.28 SPEC S8). Its
// lease's package is ProgressPkg, shown as ProgressLabel, and its run ProgressPkg, a dash and the project.
const (
	KindProgress  = "progress"
	ProgressPkg   = "progress"
	ProgressLabel = "progress report"
)

// KindContainers is the kind of a lease for the compose services of a package's worktree, held from the check that
// needs them until they are stopped (v2.34 SPEC C4). Its class is "svc:<sorted names>" or "stack".
const KindContainers = "containers"

// TicketPlanPkg is the run and package of the planning session of issue n in the queue: "issue-<n>".
func TicketPlanPkg(n int) PackageID { return PackageID("issue-" + strconv.Itoa(n)) }

// TicketPlanLabel is how the queue shows a planning session's package: "ticket plan #<n>"; a package that is
// not TicketPlanPkg of an issue is shown as it is.
func TicketPlanLabel(pkg PackageID) string {
	if n, err := strconv.Atoi(strings.TrimPrefix(string(pkg), "issue-")); err == nil && n > 0 && TicketPlanPkg(n) == pkg {
		return "ticket plan #" + strconv.Itoa(n)
	}
	return string(pkg)
}
