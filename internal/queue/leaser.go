package queue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// AdmitPoll is how often Leaser asks the queue again while a session waits (SPEC §8: every 2 s).
const AdmitPoll = 2 * time.Second

// ErrNever is wrapped by Acquire's error when the queue says the session can never run.
var ErrNever = errors.New("the session can never run on this machine")

// Leaser makes a core.Queue a core.Leaser: Acquire enqueues, asks TryAdmit every Poll until the session is
// admitted, and releases the request when the context ends or the queue says it can never run, as the
// supervisor's own calls do (v2.0 INTERFACES §3).
type Leaser struct {
	Q         core.Queue
	Project   string     // the project every lease is for
	RunMax    int        // sessions of the run at once
	Force     bool       // skip the memory test and the "never" test
	PlanFixed int64      // the plan's fixed estimate in bytes; 0: learned or the default
	Clock     core.Clock // nil: the real clock
	Poll      time.Duration
}

var _ core.Leaser = (*Leaser)(nil)

// Acquire waits until the session pkg of run is admitted and returns its lease.
func (l *Leaser) Acquire(ctx context.Context, run, pkg, kind, class string) (core.SessionLease, error) {
	clk, poll := l.Clock, l.Poll
	if clk == nil {
		clk = core.RealClock{}
	}
	if poll <= 0 {
		poll = AdmitPoll
	}
	est := l.Q.Estimate(l.Project, kind, class, l.PlanFixed)
	id, err := l.Q.Enqueue(core.LeaseRequest{RunID: run, Project: l.Project, Pkg: core.PackageID(pkg), Kind: kind,
		Estimate: est, RunMax: l.RunMax, Force: l.Force, Class: class})
	if err != nil {
		return nil, fmt.Errorf("the queue refused the session: %w", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			_ = l.Q.Release(id, 0)
			return nil, err
		}
		ok, why, err := l.Q.TryAdmit(id)
		if err != nil {
			_ = l.Q.Release(id, 0)
			return nil, fmt.Errorf("the queue failed: %w", err)
		}
		if ok {
			return &Held{q: l.Q, id: id, estimate: est, stopped: make(chan struct{}), done: make(chan struct{}),
				clk: clk, poll: poll}, nil
		}
		if strings.Contains(why, "never") {
			_ = l.Q.Release(id, 0)
			return nil, fmt.Errorf("%w: %s", ErrNever, why)
		}
		select {
		case <-ctx.Done():
			_ = l.Q.Release(id, 0)
			return nil, ctx.Err()
		case <-clk.After(poll):
		}
	}
}

// Held is an admitted session's lease from Leaser.
type Held struct {
	q        core.Queue
	id       string
	estimate int64
	once     sync.Once
	stopOnce sync.Once
	stopped  chan struct{}
	// The machine-wide guard (v2.1 SPEC §3): the first Stopped starts polling the queue for a stop request on
	// this lease, until Release.
	done      chan struct{}
	clk       core.Clock
	poll      time.Duration
	watchOnce sync.Once
	mu        sync.Mutex
	by        string
}

var _ core.SessionLease = (*Held)(nil)

// ID is the lease's id in the queue.
func (h *Held) ID() string { return h.id }

// Estimate is the bytes the queue reserved for the session.
func (h *Held) Estimate() int64 { return h.estimate }

// Used records the memory the session uses now, as the supervisor's samples do.
func (h *Held) Used(current int64) error { return h.q.Used(h.id, current) }

// Release gives the place back once; a peak above zero is learned from.
func (h *Held) Release(peakBytes int64) {
	h.once.Do(func() {
		if h.done != nil {
			close(h.done)
		}
		_ = h.q.Release(h.id, peakBytes)
	})
}

// Stop closes Stopped: the guard chose this session to stop. Calling it again does nothing.
func (h *Held) Stop() { h.stopOnce.Do(func() { close(h.stopped) }) }

// Stopped is closed when the guard chose this session to stop. The first call starts watching the queue for a
// stop request another process's guard wrote for this lease (v2.1 SPEC §3), every Poll until Release.
func (h *Held) Stopped() <-chan struct{} {
	h.watchOnce.Do(func() {
		s, ok := StopperOf(h.q)
		if !ok || h.done == nil {
			return
		}
		go Watch(s, h.clk, h.poll, h.id, h.done, func(by string) {
			h.mu.Lock()
			h.by = by
			h.mu.Unlock()
			h.Stop()
		})
	})
	return h.stopped
}

// By names the run or land whose guard asked for the stop; empty before a stop request was taken.
func (h *Held) By() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.by
}
