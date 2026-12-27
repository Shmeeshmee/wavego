// Package queue admits sessions of every run on this machine by memory, through leases in queue.json.
//
// The rules are SPEC §8: an estimate per session (plan-fixed, learned from the last ten peaks, or the
// default; never below 2 GB, 512 MB for class "bare"); a lease is granted when the estimate fits in MemAvailable
// minus the reserve minus the unused part of every running lease, when fewer than max_sessions leases run on the machine and
// fewer than the run's max run in that run; first come, first served, except that a later request may pass a
// head that does not fit and has waited less than ten minutes; leases of dead owners are released by whoever
// looks next. Requests of one run with a score go by it, the highest first, but never before an older request
// of another run (v2.33 SPEC G4). Leases of containers draw on the same memory, count against containers.max
// instead of the sessions, and go before sessions (v2.34 SPEC C4, C5; containers.go).
//
// The queue is one file, $WAVEGO_HOME/queue.json, read and written only while holding an exclusive flock on
// $WAVEGO_HOME/queue.lock, so processes admitting at the same time never grant more than fits. The file is
// replaced by rename, so a reader never sees half of it. A file that cannot be parsed is moved aside as
// queue.json.bad and a new one is started, with a warning; the leases this process holds are entered again
// at their next memory sample (v1.1 SPEC §4).
package queue

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// The fixed numbers of SPEC §8.
const (
	MinEstimate     = int64(2 << 30)   // no estimate is below 2 GB,
	MinBareEstimate = int64(512 << 20) // but one of class "bare" (v2.34 SPEC C4)
	DefaultEstimate = int64(6 << 30)   // before anything is learned, when the config gives none
	LearnFactor     = 1.15             // learned estimate: 1.15 × p90 of the last peaks
	LearnWindow     = 10               // how many recent peaks the estimate learns from
	OvertakeLimit   = 10 * time.Minute // a head that waited this long is no longer passed
	DefaultMaxSess  = 4                // max_sessions when the config gives none
)

// The states of a lease.
const (
	StateQueued  = "queued"
	StateRunning = "running"
)

// The files in the home folder.
const (
	FileName = "queue.json"
	LockName = "queue.lock"
	BadName  = "queue.json.bad"
)

// Options changes how Open behaves; tests use it for a fake clock and fake owners.
type Options struct {
	Clock core.Clock // default core.RealClock
	PID   int        // owner of leases this queue enqueues; default this process
	// Alive tells whether the process pid that started at start (clock ticks after boot, /proc/<pid>/stat
	// field 22) still runs; default reads /proc.
	Alive func(pid int, start int64) bool
	// StartTime returns the start of process pid as Alive compares it; default reads /proc.
	StartTime func(pid int) int64
	// Warn reports a damaged queue file; default writes "warning: ..." to stderr.
	Warn func(msg string)
}

// Open opens (creating if needed) the queue in home.
func Open(home string, cfg config.Memory, probe core.MemProbe) (core.Queue, error) {
	return OpenOptions(home, cfg, probe, Options{})
}

// OpenOptions is Open with options.
func OpenOptions(home string, cfg config.Memory, probe core.MemProbe, opt Options) (*Queue, error) {
	if probe == nil {
		return nil, errors.New("queue: no memory probe given")
	}
	if home == "" {
		return nil, errors.New("queue: no home folder; set WAVEGO_HOME")
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, fmt.Errorf("cannot create %s: %w; check its permissions or set WAVEGO_HOME", home, err)
	}
	if opt.Clock == nil {
		opt.Clock = core.RealClock{}
	}
	if opt.PID == 0 {
		opt.PID = os.Getpid()
	}
	if opt.Alive == nil {
		opt.Alive = procAlive
	}
	if opt.StartTime == nil {
		opt.StartTime = procStart
	}
	if opt.Warn == nil {
		opt.Warn = func(msg string) { fmt.Fprintln(os.Stderr, "warning: "+msg) }
	}
	// The v1 database is not migrated (v1.1 SPEC §3): delete it and its WAL files when found.
	if old, _ := filepath.Glob(filepath.Join(home, "queue.db*")); len(old) > 0 {
		for _, f := range old {
			_ = os.Remove(f)
		}
	}
	lockPath := filepath.Join(home, LockName)
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("cannot open %s: %w; check the permissions of %s", lockPath, err, home)
	}
	return &Queue{home: home, path: filepath.Join(home, FileName), lock: lock, cfg: cfg, probe: probe, opt: opt,
		ownerStart: opt.StartTime(opt.PID), mine: map[string]entry{}}, nil
}

// Queue is the machine-wide queue in queue.json.
type Queue struct {
	mu         sync.Mutex
	home, path string
	lock       *os.File
	cfg        config.Memory
	probe      core.MemProbe
	opt        Options
	ownerStart int64
	// mine holds the leases this queue enqueued for its own process and has not released, as last seen, so that
	// a lease lost with a damaged file is entered again. One enqueued for another process is not among them:
	// that process may release it, and it must not come back.
	mine map[string]entry
	// The settings of SetContainers.
	maxStacks int
	idle      time.Duration
}

var _ core.Queue = (*Queue)(nil)

// entry is a lease as stored in queue.json: core.Lease and what admission needs besides.
type entry struct {
	core.Lease
	OwnerStart int64 `json:"OwnerStart,omitempty"`
	Used       int64 `json:"Used,omitempty"`
	// Stop is the machine-wide guard's stop request on this lease (v2.1 SPEC §3); nil: none.
	Stop *stopReq `json:"Stop,omitempty"`
	// Touched is when somebody last asked for a waiting container request, Stopping when IdleToStop named a
	// stack (v2.34).
	Touched  time.Time `json:"Touched,omitzero"`
	Stopping time.Time `json:"Stopping,omitzero"`
}

func (r entry) headroom() int64 { return max(r.Estimate-r.Used, 0) }

// state is the content of queue.json.
type state struct {
	Leases []entry            `json:"leases"`
	Peaks  map[string][]int64 `json:"peaks"`
	Pause  *pause             `json:"pause,omitempty"`
}

// pause holds every admission on this machine until Until (v1.2 SPEC §3).
type pause struct {
	Until  time.Time `json:"until"`
	Reason string    `json:"reason"`
}

// expire removes a pause that has ended and says whether it removed one.
func (st *state) expire(now time.Time) bool {
	if st.Pause != nil && !now.Before(st.Pause.Until) {
		st.Pause = nil
		return true
	}
	return false
}

// pausedReason is the reason TryAdmit gives while the queue is paused.
func pausedReason(p *pause) string {
	return fmt.Sprintf("paused until %s: %s", p.Until.Format(time.RFC3339), p.Reason)
}

// peakKey is the key of a project's, kind's and class's peaks: "<project>/<kind>" for the class "stack" (the
// key of every peak before v1.4), else "<project>/<kind>#<class>".
func peakKey(project, kind, class string) string {
	if class = normClass(class); class != core.ClassStack {
		return project + "/" + kind + "#" + class
	}
	return project + "/" + kind
}

// splitPeakKey reads a peakKey back; ok is false for a key without a kind.
func splitPeakKey(k string) (project, kind, class string, ok bool) {
	// A project name may hold a slash; the kind and the class never do.
	i := strings.LastIndexByte(k, '/')
	if i < 0 {
		return "", "", "", false
	}
	kind, class, _ = strings.Cut(k[i+1:], "#")
	return k[:i], kind, normClass(class), true
}

// normClass reads "" as "stack".
func normClass(class string) string {
	if class = strings.TrimSpace(class); class == "" {
		return core.ClassStack
	}
	return class
}

// with runs fn on the queue file while holding the lock, and writes the file back when fn says it changed.
func (q *Queue) with(fn func(st *state) (changed bool, err error)) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.lock == nil {
		return errors.New("queue: closed")
	}
	if err := syscall.Flock(int(q.lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("queue: cannot lock %s: %w", q.lock.Name(), err)
	}
	defer syscall.Flock(int(q.lock.Fd()), syscall.LOCK_UN) //nolint:errcheck
	st, reset, err := q.read()
	if err != nil {
		return err
	}
	expired := st.expire(q.opt.Clock.Now()) // a pause in the past is removed by whoever looks next
	changed, err := fn(st)
	if err != nil {
		return err
	}
	if changed || reset || expired {
		return q.write(st)
	}
	return nil
}

// read loads queue.json. A missing file is an empty queue; a file that cannot be parsed is moved aside as
// queue.json.bad, with a warning, and an empty queue is returned with reset true.
func (q *Queue) read() (*state, bool, error) {
	st := &state{Peaks: map[string][]int64{}}
	b, err := os.ReadFile(q.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("queue: cannot read %s: %w", q.path, err)
	}
	if err := json.Unmarshal(b, st); err != nil {
		bad := filepath.Join(q.home, BadName)
		if rerr := os.Rename(q.path, bad); rerr != nil {
			return nil, false, fmt.Errorf("queue: %s is damaged (%v) and cannot be moved aside: %w", q.path, err, rerr)
		}
		q.opt.Warn(fmt.Sprintf("the queue file %s was damaged (%v); moved it to %s and started a new one. "+
			"Running sessions keep running and are entered again at their next memory sample.", q.path, err, bad))
		return &state{Peaks: map[string][]int64{}}, true, nil
	}
	if st.Peaks == nil {
		st.Peaks = map[string][]int64{}
	}
	return st, false, nil
}

// write replaces queue.json by rename, so a reader sees the old file or the new one, never half of one.
func (q *Queue) write(st *state) error {
	if st.Leases == nil {
		st.Leases = []entry{}
	}
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("queue: %w", err)
	}
	f, err := os.CreateTemp(q.home, FileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("queue: cannot write in %s: %w", q.home, err)
	}
	tmp := f.Name()
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("queue: cannot write %s: %w", tmp, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("queue: cannot write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, q.path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("queue: cannot replace %s: %w", q.path, err)
	}
	return nil
}

func (st *state) find(id string) int {
	for i := range st.Leases {
		if st.Leases[i].ID == id {
			return i
		}
	}
	return -1
}

// Estimate returns the memory estimate of a session: planFixed when set; else 1.15 × the 90th percentile of
// the last ten peaks measured for this project, kind and class (v1.4 SPEC §6); else the default of the class:
// memory.bare_estimate for "bare", 2 GB for the containers of a list of services, the default estimate for any
// other. Never below 2 GB, for "bare" 512 MB. It reads the peaks recorded so far, so a session enqueued after
// another of its project finished uses that peak.
func (q *Queue) Estimate(project, kind, class string, planFixed int64) int64 {
	if planFixed > 0 {
		return max(planFixed, minEstimate(class))
	}
	peaks, err := q.peaks(project, kind, class)
	if err != nil {
		peaks = nil
	}
	return q.learned(peaks, kind, class)
}

// minEstimate is the floor of an estimate of class.
func minEstimate(class string) int64 {
	if normClass(class) == core.ClassBare {
		return MinBareEstimate
	}
	return MinEstimate
}

// BareEstimate is the estimate of a "bare" session before anything is learned, when the config gives none.
const BareEstimate = int64(1 << 30)

// learned is the estimate of the given peaks: 1.15 × their 90th percentile, or the default of the
// kind and class without any.
func (q *Queue) learned(peaks []int64, kind, class string) int64 {
	if len(peaks) == 0 {
		cfg := q.memory()
		def := cfg.DefaultEstimate
		if def <= 0 {
			def = DefaultEstimate
		}
		switch c := normClass(class); {
		case c == core.ClassBare:
			def = cfg.BareEstimate
			if def <= 0 {
				def = BareEstimate
			}
		case kind == kindContainers && c != core.ClassStack:
			def = ServicesEstimate
		}
		return max(def, minEstimate(class))
	}
	return max(int64(math.Ceil(LearnFactor*float64(p90(peaks)))), minEstimate(class))
}

// p90 is the nearest-rank 90th percentile.
func p90(v []int64) int64 {
	s := append([]int64(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(math.Ceil(0.9*float64(len(s)))) - 1
	return s[max(i, 0)]
}

func (q *Queue) peaks(project, kind, class string) ([]int64, error) {
	var out []int64
	err := q.with(func(st *state) (bool, error) {
		p := st.Peaks[peakKey(project, kind, class)]
		out = append(out, p[max(len(p)-LearnWindow, 0):]...)
		return false, nil
	})
	return out, err
}

// Enqueue adds a request at the end of the queue and returns its lease id. A request with Force set skips
// the memory test and the "never" test, and still counts against max_sessions and the run's max. The lease is
// the process's that req names as its owner, else this queue's.
func (q *Queue) Enqueue(req core.LeaseRequest) (string, error) {
	if req.Estimate <= 0 {
		return "", fmt.Errorf("queue: request of %s %s has no estimate; call Estimate first", req.RunID, req.Pkg)
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	pid, start := q.opt.PID, q.ownerStart
	if req.OwnerPID != 0 {
		if pid, start = req.OwnerPID, req.OwnerStart; start == 0 {
			start = q.opt.StartTime(pid)
		}
	}
	e := entry{Lease: core.Lease{ID: id, LeaseRequest: req, State: StateQueued,
		EnqueuedAt: q.opt.Clock.Now(), OwnerPID: pid}, OwnerStart: start}
	if isStack(e.Lease) {
		e.Touched = e.EnqueuedAt
	}
	err = q.with(func(st *state) (bool, error) {
		st.Leases = append(st.Leases, e)
		if pid == q.opt.PID {
			q.mine[id] = e
		}
		return true, nil
	})
	if err != nil {
		return "", fmt.Errorf("queue: cannot add the request of %s: %w", req.Pkg, err)
	}
	return id, nil
}

func newID() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("queue: no random id: %w", err)
	}
	return "L" + hex.EncodeToString(b), nil
}

// restore enters a lease of this queue again when the file lost it (a damaged file was replaced). It
// returns the index of the lease in st, or -1 when the lease is not this queue's or was given up.
func (q *Queue) restore(st *state, id string) int {
	e, ok := q.mine[id]
	if !ok {
		return -1
	}
	if e.untouched(q.opt.Clock.Now()) {
		delete(q.mine, id)
		return -1
	}
	st.Leases = append(st.Leases, e)
	return len(st.Leases) - 1
}

// live drops the leases whose owner died and the container requests that were given up, and says whether it
// changed any lease.
func (q *Queue) live(st *state) bool {
	now := q.opt.Clock.Now()
	changed := false
	out := st.Leases[:0]
	for _, r := range st.Leases {
		if !q.opt.Alive(r.OwnerPID, r.OwnerStart) || r.untouched(now) {
			changed = true
			continue
		}
		if isStack(r.Lease) && r.State == StateQueued && r.Touched.IsZero() {
			r.Touched, changed = now, true // an older wavego wrote the file and left the field out
		}
		out = append(out, r)
	}
	st.Leases = out
	return changed
}

// view is what one admission decision looks at.
type view struct {
	q                     *Queue
	leases                []entry
	avail, total, reserve int64
	headroom              int64
	running               int
	runningByRun          map[string]int
	maxSessions           int
	stacks, maxStacks     int // running container leases, and how many may; 0: any number
}

func (q *Queue) view(leases []entry) (*view, error) {
	avail, err := q.probe.Available()
	if err != nil {
		return nil, err
	}
	total, err := q.probe.Total()
	if err != nil {
		return nil, err
	}
	v := &view{q: q, leases: leases, avail: avail, total: total, reserve: q.cfg.Reserve,
		runningByRun: map[string]int{}, maxSessions: q.cfg.MaxSessions, maxStacks: q.maxStacks}
	if v.maxSessions <= 0 {
		v.maxSessions = DefaultMaxSess
	}
	for _, r := range leases {
		if r.State != StateRunning {
			continue
		}
		v.headroom += r.headroom()
		if isStack(r.Lease) {
			v.stacks++
		} else {
			v.running++
			v.runningByRun[r.RunID]++
		}
	}
	return v, nil
}

func (v *view) free() int64 { return v.avail - v.reserve - v.headroom }

func (v *view) never(r entry) bool { return !r.Force && r.Estimate > v.total-v.reserve }

func (v *view) fits(r entry) bool { return r.Force || r.Estimate <= v.free() }

func (v *view) runFull(r entry) bool { return r.RunMax > 0 && v.runningByRun[r.RunID] >= r.RunMax }

func (v *view) stacksFull() bool { return v.maxStacks > 0 && v.stacks >= v.maxStacks }

// full says whether a limit of its own kind keeps r from starting: the run's sessions, or the stacks at once.
func (v *view) full(r entry) bool {
	if isStack(r.Lease) {
		return v.stacksFull()
	}
	return v.runFull(r)
}

func sz(n int64) string {
	if n < 0 {
		return "-" + config.FormatSize(-n)
	}
	return config.FormatSize(n)
}

// waiting is the queued requests in the order they are served: those for containers before those for sessions
// (v2.34 SPEC C5), each as they came, except that neighbours of one run that all have a score go by it, the
// highest first (v2.33 SPEC G4). A request of another run, or one without a score, keeps its place: nothing of
// its kind that came later goes before it.
func waiting(leases []entry) []entry {
	return waitingOf(leases, func(e entry) core.Lease { return e.Lease })
}

// Waiting is the queued leases of the queue's file in the order they are served.
func Waiting(leases []core.Lease) []core.Lease {
	return waitingOf(leases, func(l core.Lease) core.Lease { return l })
}

func waitingOf[T any](leases []T, of func(T) core.Lease) []T {
	var out []T
	for _, e := range leases {
		if of(e).State == StateQueued {
			out = append(out, e)
		}
	}
	first := func(e T) int {
		if isStack(of(e)) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(out, func(a, b T) int { return cmp.Compare(first(a), first(b)) })
	for i := 0; i < len(out); {
		j := i + 1
		for of(out[i]).Score > 0 && j < len(out) && first(out[j]) == first(out[i]) &&
			of(out[j]).Score > 0 && of(out[j]).RunID == of(out[i]).RunID {
			j++
		}
		slices.SortStableFunc(out[i:j], func(a, b T) int { return cmp.Compare(of(b).Score, of(a).Score) })
		i = j
	}
	return out
}

// decide says whether r may start now, and if not, why.
func (v *view) decide(r entry) (bool, string) {
	if v.never(r) {
		return false, fmt.Sprintf("never: needs %s, more than this machine's %s total minus the %s reserve; lower the plan's # mem: or the reserve",
			sz(r.Estimate), sz(v.total), sz(v.reserve))
	}
	stack := isStack(r.Lease)
	switch {
	case stack && v.stacksFull():
		return false, fmt.Sprintf("containers.max: %d of %d stacks are up on this machine", v.stacks, v.maxStacks)
	case stack: // the limits of sessions are not its own
	case v.running >= v.maxSessions:
		return false, fmt.Sprintf("max_sessions: %d of %d sessions run on this machine", v.running, v.maxSessions)
	case v.runFull(r):
		return false, fmt.Sprintf("run max: %d of %d sessions of this run are running", v.runningByRun[r.RunID], r.RunMax)
	}
	now := v.q.opt.Clock.Now()
	for _, e := range waiting(v.leases) {
		if e.ID == r.ID {
			break
		}
		if v.never(e) || v.full(e) {
			continue // e cannot go now for a limit of its own, or ever: it holds nobody up
		}
		why := "first come, first served"
		if e.RunID == r.RunID && e.Score > r.Score && r.Score > 0 {
			why = "longest chain first"
		}
		before := isStack(e.Lease) && !stack
		if before {
			why = "containers before sessions"
		}
		if v.fits(e) {
			return false, fmt.Sprintf("%s: behind %s (%s %s), which fits and starts first", why, e.ID, e.RunID, e.Pkg)
		}
		if before {
			// No overtaking here: a session would take the memory a running one waits for to finish.
			return false, fmt.Sprintf("%s: behind %s (%s %s), which waits for memory", why, e.ID, e.RunID, e.Pkg)
		}
		if waited := now.Sub(e.EnqueuedAt); waited >= OvertakeLimit {
			return false, fmt.Sprintf("%s: behind %s (%s %s), which has waited %s for memory; nothing passes it now",
				why, e.ID, e.RunID, e.Pkg, waited.Round(time.Second))
		}
	}
	if !v.fits(r) {
		return false, fmt.Sprintf("memory: needs %s, %s free (available %s - reserve %s - headroom of running sessions and containers %s)",
			sz(r.Estimate), sz(max(v.free(), 0)), sz(v.avail), sz(v.reserve), sz(v.headroom))
	}
	return true, ""
}

// TryAdmit grants lease id when the rules of SPEC §8 allow it; otherwise it says why it waits. A reason
// that starts with "never" means the request can never fit.
func (q *Queue) TryAdmit(id string) (bool, string, error) {
	var ok bool
	var reason string
	err := q.with(func(st *state) (bool, error) {
		changed := q.live(st)
		i := st.find(id)
		if i < 0 {
			if e, mine := q.mine[id]; mine && q.opt.Alive(e.OwnerPID, e.OwnerStart) {
				i = q.restore(st, id)
			}
			if i < 0 {
				return changed, fmt.Errorf("queue: no lease %s; it was released, given up or its owner died, enqueue again", id)
			}
			changed = true
		}
		me := &st.Leases[i]
		if me.State == StateRunning {
			ok = true
			return changed, nil
		}
		if isStack(me.Lease) {
			me.Touched, changed = q.opt.Clock.Now(), true
		}
		if st.Pause != nil {
			// Paused: nobody is granted, forced requests included; running leases are left alone.
			ok, reason = false, pausedReason(st.Pause)
		} else {
			v, err := q.view(st.Leases)
			if err != nil {
				return false, fmt.Errorf("queue: %w", err)
			}
			ok, reason = v.decide(*me)
		}
		if ok {
			me.State, me.StartedAt, me.Used, me.Reason = StateRunning, q.opt.Clock.Now(), 0, ""
			changed = true
		} else if me.Reason != reason {
			me.Reason = reason
			changed = true
		}
		q.keep(*me)
		return changed, nil
	})
	if err != nil {
		return false, "", err
	}
	return ok, reason, nil
}

// Used records the memory a running lease uses now; the rest of its estimate is its headroom. A lease of
// this queue that the file lost (a damaged file was replaced) is entered again here.
func (q *Queue) Used(id string, current int64) error {
	return q.with(func(st *state) (bool, error) {
		i := st.find(id)
		if i < 0 {
			if i = q.restore(st, id); i < 0 {
				return false, fmt.Errorf("queue: no lease %s", id)
			}
		}
		st.Leases[i].Used = max(current, 0)
		q.keep(st.Leases[i])
		return true, nil
	})
}

// Release removes lease id and, when peak is above zero, stores it for the estimate to learn from.
func (q *Queue) Release(id string, peak int64) error {
	return q.with(func(st *state) (bool, error) {
		var project, kind, class string
		if i := st.find(id); i >= 0 {
			project, kind, class = st.Leases[i].Project, st.Leases[i].Kind, st.Leases[i].Class
			st.Leases = append(st.Leases[:i], st.Leases[i+1:]...)
		} else if e, mine := q.mine[id]; mine {
			project, kind, class = e.Project, e.Kind, e.Class // lost with a damaged file: the peak still counts
		} else {
			return false, fmt.Errorf("queue: no lease %s; it was already released", id)
		}
		delete(q.mine, id)
		if peak > 0 {
			k := peakKey(project, kind, class)
			p := append(st.Peaks[k], peak)
			st.Peaks[k] = append([]int64(nil), p[max(len(p)-LearnWindow, 0):]...)
		}
		return true, nil
	})
}

// Snapshot returns the leases of live owners, running first, then waiting in queue order, with the reason
// each waiting one gave at its last try. It releases the leases of dead owners.
func (q *Queue) Snapshot() ([]core.Lease, error) {
	var leases []entry
	err := q.with(func(st *state) (bool, error) {
		changed := q.live(st)
		leases = st.Leases
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]core.Lease, 0, len(leases))
	for _, r := range leases {
		if r.State == StateRunning {
			out = append(out, r.Lease)
		}
	}
	for _, r := range waiting(leases) {
		out = append(out, r.Lease)
	}
	return out, nil
}

// Pause holds every admission on this machine until until, with reason. It only ever extends a pause: a
// pause that ends later than until is kept as it is, and an until that has already passed changes nothing.
func (q *Queue) Pause(until time.Time, reason string) error {
	if !until.After(q.opt.Clock.Now()) {
		return nil
	}
	err := q.with(func(st *state) (bool, error) {
		if st.Pause != nil && !until.After(st.Pause.Until) {
			return false, nil
		}
		st.Pause = &pause{Until: until, Reason: reason}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("queue: cannot pause: %w", err)
	}
	return nil
}

// Paused says whether the queue is paused now, until when and why. A queue that cannot be read is
// reported as not paused.
func (q *Queue) Paused() (time.Time, string, bool) {
	var p *pause
	err := q.with(func(st *state) (bool, error) {
		p = st.Pause
		return false, nil
	})
	if err != nil || p == nil {
		return time.Time{}, "", false
	}
	return p.Until, p.Reason, true
}

// Close closes the lock file. Leases stay in queue.json until they are released or their owner dies.
func (q *Queue) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.lock == nil {
		return nil
	}
	err := q.lock.Close()
	q.lock = nil
	return err
}

// procStart returns field 22 of /proc/<pid>/stat (start time in clock ticks after boot), or 0.
func procStart(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(s[i+1:])
	// f[0] is field 3 (state); field 22 is f[19].
	if len(f) < 20 {
		return 0
	}
	n, _ := strconv.ParseInt(f[19], 10, 64)
	return n
}

// procAlive tells whether pid runs and started at start.
func procAlive(pid int, start int64) bool {
	if pid <= 0 {
		return false
	}
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err != nil {
		return false
	}
	return start == 0 || procStart(pid) == start
}

// Estimates returns the estimate the queue would use per project, kind and class, and where it comes from:
// every project, kind and class with a recorded peak, and those of the leases in the queue, sorted by project,
// kind and class. A plan's fixed # mem: is not known here; the callers that know the plan say so themselves.
func (q *Queue) Estimates() ([]core.EstimateRow, error) {
	type key struct{ project, kind, class string }
	rows := map[key][]int64{}
	err := q.with(func(st *state) (bool, error) {
		changed := q.live(st)
		for k, p := range st.Peaks {
			project, kind, class, ok := splitPeakKey(k)
			if !ok || len(p) == 0 {
				continue
			}
			rows[key{project, kind, class}] = append([]int64(nil), p[max(len(p)-LearnWindow, 0):]...)
		}
		for _, l := range st.Leases {
			k := key{l.Project, l.Kind, normClass(l.Class)}
			if _, ok := rows[k]; !ok {
				rows[k] = nil
			}
		}
		return changed, nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]core.EstimateRow, 0, len(rows))
	for k, p := range rows {
		r := core.EstimateRow{Project: k.project, Kind: k.kind, Class: k.class, Estimate: q.learned(p, k.kind, k.class),
			Source: core.EstimateDefault, Peaks: p}
		if len(p) > 0 {
			r.Source = core.EstimateLearned
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Class < out[j].Class
	})
	return out, nil
}
