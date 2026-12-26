package queue

import (
	"errors"
	"fmt"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The machine-wide memory guard (v2.1 SPEC §3). The guard of every supervisor and of every land reads the same
// picture, the running leases of queue.json; under pressure it picks the youngest session on the machine and
// writes a stop request for it into queue.json. The owner of that lease polls for it (Watch), takes it
// (ClearStop) and stops its session the way it always has. Only one request is open on the machine at a time:
// while one waits to be taken, or was taken less than StopExpiry ago and its session has not ended, every
// other RequestStop answers ErrStopPending. A request nobody takes within StopExpiry is cleared, and its lease
// is never chosen again.

// StopExpiry is how long a stop request waits to be taken, and how long a taken one keeps the other guards
// from choosing while its session ends (SPEC §3: 30 s).
const StopExpiry = 30 * time.Second

// ErrStopPending is what RequestStop answers while another stop request is open on this machine.
var ErrStopPending = errors.New("queue: another stop request is open on this machine")

// Admitted is a running session, or an idle stack of containers (v2.34 SPEC C5), of any run on this machine as
// the machine-wide memory guard sees it (v2.1).
type Admitted struct {
	Lease, Run, Pkg, Kind string
	Owner                 int // pid of the wavego process that holds the lease
	Since                 time.Time
	Estimate              int64     // bytes
	Idle                  time.Time // of an idle stack of containers (v2.34): since when; zero for a session
}

// stopReq is a stop request on a lease, kept in its entry in queue.json.
type stopReq struct {
	By      string    `json:"by"`              // the run or land that asked
	At      time.Time `json:"at"`              // when it was asked, or when it was taken
	Taken   bool      `json:"taken,omitempty"` // the owner took it: its session is being stopped
	Expired bool      `json:"expired,omitempty"`
}

// open says whether the request still keeps the other guards from choosing at now.
func (s *stopReq) open(now time.Time) bool {
	return s != nil && !s.Expired && now.Sub(s.At) < StopExpiry
}

// expireStops marks the requests older than StopExpiry as expired: one never taken is cleared (its owner did
// not answer) and its lease is not chosen again. It says whether it changed any.
func (st *state) expireStops(now time.Time) bool {
	changed := false
	for i := range st.Leases {
		if s := st.Leases[i].Stop; s != nil && !s.Expired && !s.open(now) {
			s.Expired = true
			changed = true
		}
	}
	return changed
}

// stops runs fn under the queue's lock after dropping dead owners' leases and expiring old requests.
func (q *Queue) stops(fn func(st *state, now time.Time) (bool, error)) error {
	return q.with(func(st *state) (bool, error) {
		now := q.opt.Clock.Now()
		changed := q.live(st)
		if st.expireStops(now) {
			changed = true
		}
		c, err := fn(st, now)
		return changed || c, err
	})
}

// Admitted returns the running leases of live owners, of every run on this machine, that the guard may still
// choose: those with a stop request, open, taken or expired, are left out, and so are containers in use or held.
func (q *Queue) Admitted() ([]Admitted, error) {
	out := []Admitted{}
	err := q.stops(func(st *state, now time.Time) (bool, error) {
		for _, l := range st.Leases {
			if l.State != StateRunning || l.Stop != nil || (isStack(l.Lease) && !l.spare(now)) {
				continue
			}
			out = append(out, Admitted{Lease: l.ID, Run: l.RunID, Pkg: string(l.Pkg), Kind: l.Kind, Owner: l.OwnerPID,
				Since: l.StartedAt, Estimate: l.Estimate, Idle: l.Idle})
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RequestStop asks the owner of lease to stop its session; by names the run or land that asks. It answers
// ErrStopPending while another request is open on this machine, so two guards under pressure at once make
// one request, and while an idle stack is being stopped, whose memory is about to come back.
func (q *Queue) RequestStop(lease, by string) error {
	return q.stops(func(st *state, now time.Time) (bool, error) {
		for _, l := range st.Leases {
			if l.Stop.open(now) || l.stopping(now, StopExpiry) {
				return false, ErrStopPending
			}
		}
		i := st.find(lease)
		if i < 0 || st.Leases[i].State != StateRunning {
			return false, fmt.Errorf("queue: no running lease %s; it ended or its owner died", lease)
		}
		if isStack(st.Leases[i].Lease) && !st.Leases[i].spare(now) {
			return false, errStackInUse // a check took it since the guard looked
		}
		if st.Leases[i].Stop != nil {
			return false, fmt.Errorf("queue: lease %s was asked to stop before", lease)
		}
		st.Leases[i].Stop = &stopReq{By: by, At: now}
		return true, nil
	})
}

// StopRequested tells whether a stop of lease was requested and not taken yet, and by which run or land.
func (q *Queue) StopRequested(lease string) (by string, ok bool, err error) {
	err = q.stops(func(st *state, now time.Time) (bool, error) {
		if i := st.find(lease); i >= 0 {
			if s := st.Leases[i].Stop; s.open(now) && !s.Taken {
				by, ok = s.By, true
			}
		}
		return false, nil
	})
	return by, ok, err
}

// ClearStop takes the stop request of lease: the owner is stopping its session. The other guards keep from
// choosing until the lease is released or StopExpiry has passed. A lease without an open request is left as
// it is.
func (q *Queue) ClearStop(lease string) error {
	return q.stops(func(st *state, now time.Time) (bool, error) {
		i := st.find(lease)
		if i < 0 {
			return false, nil
		}
		s := st.Leases[i].Stop
		if !s.open(now) || s.Taken {
			return false, nil
		}
		s.Taken, s.At = true, now
		return true, nil
	})
}

// Stopper is what the machine-wide guard needs of a queue; *Queue has it.
type Stopper interface {
	Admitted() ([]Admitted, error)
	RequestStop(lease, by string) error
	StopRequested(lease string) (by string, ok bool, err error)
	ClearStop(lease string) error
}

var _ Stopper = (*Queue)(nil)

// StopperOf returns q as a Stopper when it keeps stop requests. A queue that does not (a test fake) leaves
// every guard to its own sessions, as before v2.1.
func StopperOf(q core.Queue) (Stopper, bool) {
	s, ok := q.(Stopper)
	return s, ok
}

// kindRank orders sessions of the same age: a package is chosen before a land or any other kind (SPEC §6).
func kindRank(kind string) int {
	if kind == core.KindPackage {
		return 0
	}
	return 1
}

// Youngest returns what the guard stops: the stack of containers that is idle longest, when there is one (v2.34
// SPEC C5), else the session admitted last, never an integration; of the same age, a package before a land
// (SPEC §6). ok false: nothing may be chosen.
func Youngest(adm []Admitted) (Admitted, bool) {
	best := -1
	for i, a := range adm {
		if a.Kind == kindContainers && !a.Idle.IsZero() && (best < 0 || a.Idle.Before(adm[best].Idle)) {
			best = i
		}
	}
	if best >= 0 {
		return adm[best], true
	}
	for i, a := range adm {
		if a.Kind == kindContainers {
			continue // in use
		}
		if a.Kind == core.KindIntegration {
			continue
		}
		if best < 0 {
			best = i
			continue
		}
		b := adm[best]
		if a.Since.After(b.Since) || (a.Since.Equal(b.Since) && kindRank(a.Kind) < kindRank(b.Kind)) {
			best = i
		}
	}
	if best < 0 {
		return Admitted{}, false
	}
	return adm[best], true
}

// Pick is one guard acting under pressure: it chooses with Youngest and writes a stop request for the choice, by
// naming the run or land that asks. ok false: nothing could be chosen, or another request is open (another
// guard acts).
func Pick(s Stopper, by string) (Admitted, bool, error) {
	adm, err := s.Admitted()
	if err != nil {
		return Admitted{}, false, err
	}
	a, ok := Youngest(adm)
	if !ok {
		return Admitted{}, false, nil
	}
	if err := s.RequestStop(a.Lease, by); err != nil {
		if errors.Is(err, ErrStopPending) || errors.Is(err, errStackInUse) {
			return Admitted{}, false, nil
		}
		return Admitted{}, false, err
	}
	return a, true, nil
}

// Watch polls every poll for a stop request on lease until done is closed. When it finds one it takes it
// (ClearStop), calls take with the run or land that asked, and returns.
func Watch(s Stopper, clk core.Clock, poll time.Duration, lease string, done <-chan struct{}, take func(by string)) {
	if clk == nil {
		clk = core.RealClock{}
	}
	if poll <= 0 {
		poll = AdmitPoll
	}
	for {
		select {
		case <-done:
			return
		case <-clk.After(poll):
		}
		select {
		case <-done:
			return
		default:
		}
		by, ok, err := s.StopRequested(lease)
		if err != nil || !ok {
			continue
		}
		_ = s.ClearStop(lease)
		take(by)
		return
	}
}
