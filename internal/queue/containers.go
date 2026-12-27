package queue

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Container leases (v2.34 SPEC C3 to C5). A check that needs containers holds a lease of its own kind, from the
// memory the sessions draw on too. It is in use while the check runs and idle after it; an idle one is named for
// stopping by IdleToStop when its time is over, when a waiting request needs its place, or when the memory guard
// chose it. Its owner stops the containers and releases the lease.

// kindContainers is the kind of a container lease.
const kindContainers = core.KindContainers

const (
	// ServicesEstimate is the estimate of the containers of a list of services before anything is learned.
	ServicesEstimate = int64(2 << 30)
	// DefaultIdle is how long a stack stays up idle when SetContainers was not called.
	DefaultIdle = 3 * time.Minute
	// TouchLimit is how long a waiting container request keeps its place without Touch or TryAdmit.
	TouchLimit = 5 * time.Minute
	// StackStopLimit is how long a stack that IdleToStop named cannot be used again: its owner is stopping it.
	StackStopLimit = time.Minute
)

// SharedPkg is the Pkg of the lease that a run's shared services hold (v2.35 SPEC H4). It is no package id, so no
// package has it. The lease is in use from its admission to its release, whatever SetIdle said: it is never named
// for stopping, neither for its time nor for another request nor by the memory guard. Its owner stops the services
// and releases it when no package that may use them is left.
const SharedPkg = core.PackageID("(shared)")

// ErrStopping is wrapped by SetIdle's error when the stack is being stopped: ask for a new lease.
var ErrStopping = errors.New("the containers are being stopped")

// errStackInUse is what RequestStop answers for a stack that a check uses, or that is held.
var errStackInUse = errors.New("queue: the containers are in use")

var _ core.ContainerQueue = (*Queue)(nil)

// ContainersOf returns q as a core.ContainerQueue when it keeps container leases; a test fake may not.
func ContainersOf(q core.Queue) (core.ContainerQueue, bool) {
	c, ok := q.(core.ContainerQueue)
	return c, ok
}

// SetContainers sets how many stacks run at once on this machine (0: memory alone decides) and how long an idle
// one stays up (0: DefaultIdle).
func (q *Queue) SetContainers(maxStacks int, idle time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.maxStacks, q.idle = maxStacks, idle
}

func isStack(l core.Lease) bool { return l.Kind == kindContainers }

// untouched says whether a waiting container request was given up: nobody asked for it for TouchLimit.
func (r entry) untouched(now time.Time) bool {
	return isStack(r.Lease) && r.State == StateQueued && !r.Touched.IsZero() && now.Sub(r.Touched) >= TouchLimit
}

// spare says whether r is a stack that may be stopped: up, idle, not held and not the shared services of a run.
func (r entry) spare(now time.Time) bool {
	return isStack(r.Lease) && r.Pkg != SharedPkg && r.State == StateRunning && !r.Idle.IsZero() && !now.Before(r.HoldUntil)
}

// stopping says whether IdleToStop named r less than limit ago.
func (r entry) stopping(now time.Time, limit time.Duration) bool {
	return !r.Stopping.IsZero() && now.Sub(r.Stopping) < limit
}

// keep remembers r as last seen when this queue enqueued it.
func (q *Queue) keep(r entry) {
	if _, mine := q.mine[r.ID]; mine {
		q.mine[r.ID] = r
	}
}

// change runs fn on lease id and writes it back.
func (q *Queue) change(id string, fn func(r *entry, now time.Time) error) error {
	return q.with(func(st *state) (bool, error) {
		changed := q.live(st)
		i := st.find(id)
		if i < 0 {
			return changed, fmt.Errorf("queue: no lease %s; it was released, given up or its owner died", id)
		}
		if err := fn(&st.Leases[i], q.opt.Clock.Now()); err != nil {
			return changed, err
		}
		q.keep(st.Leases[i])
		return true, nil
	})
}

// SetIdle marks the running container lease id as idle since since, and held until holdUntil when that is set; a
// zero since marks it as in use again. While the stack is being stopped the error wraps ErrStopping.
func (q *Queue) SetIdle(id string, since, holdUntil time.Time) error {
	return q.change(id, func(r *entry, now time.Time) error {
		if !isStack(r.Lease) || r.State != StateRunning {
			return fmt.Errorf("queue: lease %s holds no containers", id)
		}
		if r.stopping(now, StackStopLimit) {
			return fmt.Errorf("queue: lease %s: %w; ask for a new one", id, ErrStopping)
		}
		if since.IsZero() {
			holdUntil = time.Time{}
		}
		r.Idle, r.HoldUntil, r.Stopping, r.Stop = since, holdUntil, time.Time{}, nil
		return nil
	})
}

// Touch says that the waiting container request id is still wanted. TryAdmit does it too.
func (q *Queue) Touch(id string) error {
	return q.change(id, func(r *entry, now time.Time) error {
		if isStack(r.Lease) && r.State == StateQueued {
			r.Touched = now
		}
		return nil
	})
}

// SetScore sets the score of lease id, by which the waiting requests of one run are ordered.
func (q *Queue) SetScore(id string, score int64) error {
	return q.change(id, func(r *entry, _ time.Time) error {
		r.Score = score
		return nil
	})
}

// Place returns the place of the waiting request id, from 1, and how many wait: container requests are counted
// among container requests, sessions among sessions. The place of a running lease is 0.
func (q *Queue) Place(id string) (place, of int, err error) {
	err = q.with(func(st *state) (bool, error) {
		changed := q.live(st)
		i := st.find(id)
		if i < 0 {
			return changed, fmt.Errorf("queue: no lease %s; it was released, given up or its owner died", id)
		}
		for _, e := range waiting(st.Leases) {
			if isStack(e.Lease) != isStack(st.Leases[i].Lease) {
				continue
			}
			if of++; e.ID == id {
				place = of
			}
		}
		return changed, nil
	})
	return place, of, err
}

// Containers returns what the containers of every run on this machine use. The bytes of a stack are the measured
// ones, or its estimate until it was measured.
func (q *Queue) Containers() (core.ContainerUse, error) {
	var use core.ContainerUse
	err := q.with(func(st *state) (bool, error) {
		changed := q.live(st)
		for _, r := range st.Leases {
			switch {
			case !isStack(r.Lease):
			case r.State == StateQueued:
				use.Waiting++
			default:
				use.Stacks++
				if r.Used > 0 {
					use.Bytes += r.Used
				} else {
					use.Bytes += r.Estimate
				}
			}
		}
		return changed, nil
	})
	return use, err
}

// IdleToStop returns the idle stacks of the process owner that it must stop and release now: those over their
// time, those a waiting request of any run needs, the longest idle first, and those the memory guard chose. A
// held stack is never among them. From here until its release, at most StackStopLimit, a stack that was
// returned cannot be used again, so that no check starts on containers that are going down.
func (q *Queue) IdleToStop(owner int) ([]core.Lease, error) {
	out := []core.Lease{}
	err := q.with(func(st *state) (bool, error) {
		now := q.opt.Clock.Now()
		changed := q.live(st)
		if st.expireStops(now) {
			changed = true
		}
		stop, err := q.toStop(st, now)
		if err != nil {
			return false, fmt.Errorf("queue: %w", err)
		}
		for i := range st.Leases {
			r := &st.Leases[i]
			if r.OwnerPID != owner || !stop[r.ID] {
				continue
			}
			if !r.stopping(now, StackStopLimit) {
				r.Stopping, changed = now, true
			}
			if r.Stop.open(now) && !r.Stop.Taken {
				r.Stop.Taken, r.Stop.At, changed = true, now, true
			}
			q.keep(*r)
			out = append(out, r.Lease)
		}
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// toStop is the ids of the stacks of every owner that must stop now. Every process finds the same ones, so two
// owners do not both stop a stack for one request.
func (q *Queue) toStop(st *state, now time.Time) (map[string]bool, error) {
	v, err := q.view(st.Leases)
	if err != nil {
		return nil, err
	}
	idle := q.idle
	if idle <= 0 {
		idle = DefaultIdle
	}
	stop := map[string]bool{}
	take := func(r entry) { // v is then the machine without r
		stop[r.ID] = true
		v.stacks--
		v.avail += r.Used
		v.headroom -= r.headroom()
	}
	var spare []entry
	for _, r := range st.Leases {
		switch {
		case !r.spare(now):
		case r.stopping(now, StackStopLimit), r.Stop.open(now), now.Sub(r.Idle) >= idle:
			take(r)
		default:
			spare = append(spare, r)
		}
	}
	if st.Pause != nil {
		return stop, nil // nobody is admitted now, so nobody needs a place
	}
	slices.SortStableFunc(spare, func(a, b entry) int { return a.Idle.Compare(b.Idle) })
	for _, e := range waiting(st.Leases) {
		stack := isStack(e.Lease)
		if v.never(e) || (!stack && (v.running >= v.maxSessions || v.runFull(e))) {
			continue // no stack stands in its way
		}
		for len(spare) > 0 && (!v.fits(e) || (stack && v.stacksFull())) {
			take(spare[0])
			spare = spare[1:]
		}
		if len(spare) == 0 {
			break
		}
		// e fits: what is left is for the next one.
		v.headroom += e.Estimate
		if stack {
			v.stacks++
		} else {
			v.running++
			v.runningByRun[e.RunID]++
		}
	}
	return stop, nil
}
