package sched

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// The containers of this run's sessions (v2.34 SPEC C3 to C5). A `wavego check --services` inside a session takes a
// container lease that belongs to the supervisor, starts the services and marks the lease idle when it ends. The
// supervisor does the rest: it measures each stack, stops the idle ones the queue names, and leaves neither
// containers nor leases behind when a package or the run ends.

// stackPoll is how often the supervisor looks at its container leases.
var stackPoll = 5 * time.Second

const (
	// modeSession is the containers.mode that counts containers in their session's lease, as before v2.34.
	modeSession = "session"

	stackFile = "containers.json" // in the package folder: the check's note of its lease
	// stackLockFile is the check's lock beside stackFile (flock). The supervisor holds it while it stops a stack.
	stackLockFile = "containers.lock"
	stackLockWait = 10 * time.Second // then the stack is stopped without the lock
	stackLockPoll = 200 * time.Millisecond
)

// stackHome is where the containers of a session's checks run and what their events are recorded under.
type stackHome struct {
	n    int
	dir  string // the package or batch folder
	wt   string // the worktree of the compose project
	span string
}

// busyStack is a stack being stopped; done is closed when it is over.
type busyStack struct {
	pkg  core.PackageID
	done chan struct{}
}

// stacks is what the supervisor knows of its containers beside the queue.
type stacks struct {
	mu    sync.Mutex
	homes map[core.PackageID]stackHome // from a package's first session to its end
	peaks map[string]int64             // by lease
	busy  map[string]busyStack         // by lease

	wake  chan struct{} // look now
	quit  chan struct{}
	ended chan struct{} // nil: no watch runs
	once  sync.Once
}

func newStacks() *stacks {
	return &stacks{homes: map[core.PackageID]stackHome{}, peaks: map[string]int64{}, busy: map[string]busyStack{},
		wake: make(chan struct{}, 1), quit: make(chan struct{})}
}

// countedApart says whether the containers of a plan with the services setting have leases of their own. A queue
// that keeps none (a test fake) counts them with the session.
func (r *runner) countedApart() bool {
	_, ok := queue.ContainersOf(r.d.Queue)
	return ok && r.cfg().Containers.Mode != modeSession
}

// servicesOf is what a session with the plan's services value names may start, and how it is counted: without its
// containers when they have leases of their own.
func (r *runner) servicesOf(names []string, set bool) services {
	svc := services{names: names, set: set, stack: core.ServiceClass(names, set)}
	svc.class = svc.stack
	if set && r.countedApart() {
		svc.class = core.ClassBare
	}
	return svc
}

// words is the plan's value as `wavego check` reads it: "none", "all" or the names, each once. A service that the
// package has for itself keeps its "own:", also beside "all" (v2.35 SPEC H3).
func (svc services) words() string {
	var own []string
	for _, w := range svc.names {
		if s, isOwn := core.OwnService(strings.TrimSpace(w)); isOwn {
			own = append(own, s)
		}
	}
	slices.Sort(own)
	own = slices.Compact(own)
	var words []string
	switch svc.stack {
	case core.ClassBare:
		return core.ServicesNone
	case core.ClassStack:
		words = append([]string{core.ServicesAll}, own...)
	default:
		words = strings.Split(strings.TrimPrefix(svc.stack, core.ClassSvc), ",")
	}
	for i, w := range words {
		if slices.Contains(own, w) {
			words[i] = core.OwnPrefix + w
		}
	}
	return strings.Join(words, ",")
}

// stackEnv is the environment by which `wavego check` inside a session asks for containers: the process that owns
// their leases, the services the session may start (words) and the main checkout. Without the
// services setting the session's own lease counts its containers: it names no owner, and the check asks for no lease.
func (r *runner) stackEnv(svc services) []string {
	may := svc.words()
	if !svc.set {
		return []string{"WAVEGO_SERVICES=" + may, "WAVEGO_MAIN=" + r.root}
	}
	pid := os.Getpid()
	start, _ := procTicks(pid)
	return append([]string{fmt.Sprintf("WAVEGO_OWNER=%d:%d", pid, start), "WAVEGO_SERVICES=" + may, "WAVEGO_MAIN=" + r.root},
		r.sharedEnv()...)
}

// startStacks starts the watch over this run's stacks, when the queue keeps container leases.
func (r *runner) startStacks() {
	q, ok := queue.ContainersOf(r.d.Queue)
	if !ok {
		return
	}
	c := r.cfg().Containers
	q.SetContainers(c.Max, c.Idle)
	ended := make(chan struct{})
	r.stk.ended = ended
	go func() {
		defer close(ended)
		for {
			select {
			case <-r.stk.quit:
				return
			case <-r.stk.wake:
			case <-r.d.Clock.After(stackPoll):
			}
			r.lookStacks(q)
			r.lookShared()
		}
	}()
}

// wakeStacks makes the watch look now.
func (r *runner) wakeStacks() {
	select {
	case r.stk.wake <- struct{}{}:
	default:
	}
}

// endRunStacks ends the watch and whatever is left of the run's stacks and requests.
func (r *runner) endRunStacks() {
	q, ok := queue.ContainersOf(r.d.Queue)
	if !ok {
		return
	}
	r.stk.once.Do(func() {
		close(r.stk.quit)
		if r.stk.ended != nil {
			<-r.stk.ended
		}
		for id := range r.stackHomes(true) {
			r.endStacks(id, "", nil)
		}
		for _, l := range r.ownStacks(q, "") {
			r.releaseStack(q, l)
		}
	})
}

// addHome records where the containers of a session that starts now run.
func (r *runner) addHome(sr sessionRun) {
	r.stk.mu.Lock()
	defer r.stk.mu.Unlock()
	r.stk.homes[sr.pkg] = stackHome{n: sr.n, dir: sr.dir, wt: sr.spec.Dir, span: sr.span}
}

// stackHomes returns the homes now; without busy, those of packages whose stack is being stopped are left out.
func (r *runner) stackHomes(busy bool) map[core.PackageID]stackHome {
	r.stk.mu.Lock()
	defer r.stk.mu.Unlock()
	out := map[core.PackageID]stackHome{}
	for id, h := range r.stk.homes {
		out[id] = h
	}
	if !busy {
		for _, b := range r.stk.busy {
			delete(out, b.pkg)
		}
	}
	return out
}

// ownStacks is this supervisor's container leases, waiting ones too, of package id, or of every one for "".
func (r *runner) ownStacks(q core.ContainerQueue, id core.PackageID) []core.Lease {
	all, err := q.Snapshot()
	if err != nil {
		r.log.Warn("read the container leases failed", "err", err)
		return nil
	}
	var out []core.Lease
	for _, l := range all {
		if r.ownStack(l) && (id == "" || l.Pkg == id) {
			out = append(out, l)
		}
	}
	return out
}

// ownStack says whether l is a container lease of this supervisor for the services of one package. The lease of the
// run's shared services is not among them (shared.go).
func (r *runner) ownStack(l core.Lease) bool { return r.ownContainers(l) && !r.sharedLease(l) }

func (r *runner) ownContainers(l core.Lease) bool {
	return l.Kind == core.KindContainers && l.RunID == r.id && l.OwnerPID == os.Getpid()
}

// lookStacks is one look of the watch: the events of the checks, the scores of what waits, the idle stacks to
// stop, and the memory of the others.
func (r *runner) lookStacks(q core.ContainerQueue) {
	homes := r.stackHomes(false)
	// A stack that is being stopped keeps its package's events back: what its checks do next comes after
	// "stopped".
	for id, h := range homes {
		r.copyEvents(h.dir, h.n, id, h.span, false)
	}
	leases, err := q.Snapshot()
	if err != nil {
		r.log.Warn("read the queue for the containers failed", "err", err)
		return
	}
	r.scoreWaiting(q, leases)
	byGuard := map[string]bool{}
	if st, ok := queue.StopperOf(r.d.Queue); ok {
		for _, l := range leases {
			if r.ownStack(l) && !l.Idle.IsZero() {
				_, byGuard[l.ID], _ = st.StopRequested(l.ID)
			}
		}
	}
	stop, err := q.IdleToStop(os.Getpid())
	if err != nil {
		r.log.Warn("look for idle containers failed", "err", err)
	}
	stopping := map[string]bool{}
	for _, l := range stop {
		if r.ownStack(l) {
			stopping[l.ID] = true
			r.stopIdle(q, l, byGuard[l.ID])
		}
	}
	var wg sync.WaitGroup
	for _, l := range leases {
		h, ok := homes[l.Pkg]
		if !ok || !r.ownStack(l) || l.State != queue.StateRunning || stopping[l.ID] {
			continue
		}
		wg.Add(1)
		go func() { // docker stats takes a second or two for each
			defer wg.Done()
			r.sampleStack(q, l, h)
		}()
	}
	wg.Wait()
}

// scoreWaiting gives the waiting requests of a graph run, for containers and for sessions, their score of now.
func (r *runner) scoreWaiting(q core.ContainerQueue, leases []core.Lease) {
	if !r.plan.Graph {
		return
	}
	var score map[core.PackageID]time.Duration
	for _, l := range leases {
		if l.State != queue.StateQueued || l.RunID != r.id || l.OwnerPID != os.Getpid() || r.sharedLease(l) {
			continue // the request for the shared services keeps its place: it is no one package's
		}
		kind := l.Kind
		if kind == core.KindContainers {
			kind = core.KindIntegration
			if _, ok := r.plan.Package(l.Pkg); ok {
				kind = core.KindPackage
			}
		}
		if kind != core.KindPackage && kind != core.KindIntegration {
			continue
		}
		if score == nil {
			if score = r.scores(); score == nil {
				return
			}
		}
		if now := leaseScoreOf(score, l.Pkg, kind); now != l.Score {
			if err := q.SetScore(l.ID, now); err != nil {
				r.log.Warn("set the score of a request failed", "lease", l.ID, "err", err)
			}
		}
	}
}

// sampleStack measures the containers of lease l and tells the queue.
func (r *runner) sampleStack(q core.ContainerQueue, l core.Lease, h stackHome) {
	if r.d.Docker == nil || !r.d.Docker.Available() {
		return
	}
	b := r.d.Docker.ServicesBytes(h.wt, r.root)
	if b <= 0 {
		return // unknown, or not started yet
	}
	r.stk.mu.Lock()
	r.stk.peaks[l.ID] = max(r.stk.peaks[l.ID], b)
	r.stk.mu.Unlock()
	_ = q.Used(l.ID, b)
}

func (r *runner) stackPeak(lease string) int64 {
	r.stk.mu.Lock()
	defer r.stk.mu.Unlock()
	return r.stk.peaks[lease]
}

// releaseStack gives lease l back with the peak of its containers.
func (r *runner) releaseStack(q core.ContainerQueue, l core.Lease) {
	if err := q.Release(l.ID, r.stackPeak(l.ID)); err != nil {
		r.log.Warn("release a container lease failed", "lease", l.ID, "err", err)
	}
	r.stk.mu.Lock()
	delete(r.stk.peaks, l.ID)
	r.stk.mu.Unlock()
}

// stopIdle stops the idle stack of l beside the watch, unless that goes on already or its package just ended,
// which stops it too. memory: the pressure guard chose it.
func (r *runner) stopIdle(q core.ContainerQueue, l core.Lease, memory bool) {
	limit := r.cfg().Containers.Idle
	if limit <= 0 {
		limit = queue.DefaultIdle
	}
	why := core.ContainersWhyWanted
	switch {
	case memory:
		why = core.ContainersWhyMemory
	case r.d.Clock.Since(l.Idle) >= limit:
		why = core.ContainersWhyIdle
	}
	r.stk.mu.Lock()
	defer r.stk.mu.Unlock()
	h, ok := r.stk.homes[l.Pkg]
	if _, busy := r.stk.busy[l.ID]; busy || !ok {
		return
	}
	done := make(chan struct{})
	r.stk.busy[l.ID] = busyStack{pkg: l.Pkg, done: done}
	go func() {
		defer func() {
			r.stk.mu.Lock()
			delete(r.stk.busy, l.ID)
			r.stk.mu.Unlock()
			close(done)
		}()
		r.takeDown(q, l, h, why)
	}()
}

// takeDown stops the containers of l and releases it. When stopping fails the lease stays, and a later look tries
// again.
func (r *runner) takeDown(q core.ContainerQueue, l core.Lease, h stackHome, why string) {
	defer r.lockStack(h.dir)()
	held := false
	for _, o := range r.ownStacks(q, l.Pkg) {
		switch {
		case o.ID == l.ID:
			held = !o.Idle.IsZero() // else a check took it back before the lock was ours
		case o.State == queue.StateRunning:
			// A check has a new lease for the same containers: they are its own now.
			r.releaseStack(q, l)
			return
		}
	}
	if !held {
		return
	}
	r.copyEvents(h.dir, h.n, l.Pkg, h.span, false)
	if r.stackPeak(l.ID) == 0 {
		r.sampleStack(q, l, h)
	}
	if err := r.stopServices(h.wt); err != nil {
		r.log.Warn("stop idle containers failed", "worktree", h.wt, "err", err)
		return
	}
	r.stackStopped(l, h, why)
	r.releaseStack(q, l)
	r.say("%s: stopped its idle containers (%s)", l.Pkg, why)
}

func (r *runner) stopServices(wt string) error {
	if r.d.Docker == nil || !r.d.Docker.Available() {
		return nil
	}
	return r.d.Docker.StopServices(wt, r.root)
}

// stackStopped records the end of l's stack, or of its wait. It comes before the release, after which a check may
// have the next one up.
func (r *runner) stackStopped(l core.Lease, h stackHome, why string) {
	r.emitData(core.EvContainers, h.n, l.Pkg, core.ContainersData{State: core.ContainersStopped, Services: l.Services,
		Lease: l.ID, Why: why, Bytes: r.stackPeak(l.ID)})
}

// lockStack takes the lock the checks of a package share and returns its release. A lock that cannot be had within
// stackLockWait is done without: the queue lets no check use a stack that is being stopped.
func (r *runner) lockStack(dir string) (unlock func()) {
	unlock, err := lockFile(r.d.Clock, filepath.Join(dir, stackLockFile), stackLockWait)
	if err != nil {
		r.log.Warn("the lock of a package's containers is not free", "dir", dir, "err", err)
	}
	return unlock
}

// lockFile takes the lock (flock) on path within wait and returns its release, which is never nil: after an error
// it does nothing.
func lockFile(clk core.Clock, path string, wait time.Duration) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}, err
	}
	for until := clk.Now().Add(wait); ; {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil // which gives the lock back
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) || !clk.Now().Before(until) {
			_ = f.Close()
			return func() {}, fmt.Errorf("cannot lock %s: %w", path, err)
		}
		<-clk.After(stackLockPoll)
	}
}

// leaveStacks marks the stacks of package id as idle when its session ended: the checks that used them are gone
// with it. A session that is resumed later finds them, or they are stopped after their time.
func (r *runner) leaveStacks(id core.PackageID) {
	q, ok := queue.ContainersOf(r.d.Queue)
	if !ok {
		return
	}
	for _, l := range r.ownStacks(q, id) {
		if l.State == queue.StateRunning && l.Idle.IsZero() {
			if err := q.SetIdle(l.ID, r.d.Clock.Now(), time.Time{}); err != nil && !errors.Is(err, queue.ErrStopping) {
				r.log.Warn("mark containers as idle failed", "lease", l.ID, "err", err)
			}
		}
	}
}

// endStacks ends the stacks and requests of a package or integration whose sessions are over. down removes or
// stops the containers as the package's end wants it; with nil they are stopped if a lease held them. span, when
// set, is that of the sessions meant: a package that goes on under another one is left alone.
func (r *runner) endStacks(id core.PackageID, span string, down func()) {
	r.stk.mu.Lock()
	h, known := r.stk.homes[id]
	known = known && (span == "" || span == h.span)
	var wait []chan struct{}
	if known {
		delete(r.stk.homes, id) // the watch starts no stop from here on
		for _, b := range r.stk.busy {
			if b.pkg == id {
				wait = append(wait, b.done)
			}
		}
	}
	r.stk.mu.Unlock()
	for _, done := range wait {
		<-done
	}
	q, ok := queue.ContainersOf(r.d.Queue)
	if !known || !ok {
		if down != nil {
			down()
		}
		return
	}
	leases := r.ownStacks(q, id)
	up := false
	for _, l := range leases {
		if l.State == queue.StateRunning {
			up = true
			r.sampleStack(q, l, h)
		}
	}
	if down != nil {
		down()
	} else if up {
		if err := r.stopServices(h.wt); err != nil {
			r.warn(h.n, id, fmt.Sprintf("stopping the containers of %s failed: %v", h.wt, err))
		}
	}
	for _, l := range leases {
		r.stackStopped(l, h, core.ContainersWhyEnded)
		r.releaseStack(q, l)
	}
	_ = os.Remove(filepath.Join(h.dir, stackFile))
}

// resumeStacks clears up after a supervisor that died: its leases are gone, and stopIdleContainers stopped the
// containers of the packages. Those of the run checkout are stopped here, and the run's events say that nothing is
// up or waits any more.
func (r *runner) resumeStacks() {
	r.stopCheckout()
	st := r.state()
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			switch p.Containers.State {
			case core.ContainersUp, core.ContainersIdle, core.ContainersWaiting:
				r.emitData(core.EvContainers, b.N, p.ID, core.ContainersData{State: core.ContainersStopped,
					Services: p.Containers.Services, Why: core.ContainersWhyEnded})
			}
		}
	}
}
