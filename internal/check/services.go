package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// Compose services for a check (v2.34 SPEC C1 to C3): after the check slot the check gets a container lease,
// starts the services that do not run, runs its command and marks the lease idle. Inside a session the lease
// belongs to the session's supervisor, which stops an idle stack; outside one the check stops it itself.

// ExitWaiting is the exit status of a check that found no room for its containers in time, and of nothing else.
const ExitWaiting = 75

// MaxHold is the longest --hold.
const MaxHold = 30 * time.Minute

// The variables a supervisor gives a session, besides WAVEGO_PKG_DIR, WAVEGO_RUN_ID and WAVEGO_PKG.
const (
	OwnerEnv    = "WAVEGO_OWNER"    // <pid>:<start> of the supervisor, which owns the leases
	ServicesEnv = "WAVEGO_SERVICES" // what the package may start: none, all or a,b; own:a is its own (v2.35)
	SharedEnv   = "WAVEGO_SHARED"   // the services the run shares, a,b; unset: it shares none (v2.35)
	MainEnv     = "WAVEGO_MAIN"     // the main checkout
)

// The files in Services.StateDir.
const (
	StackFile     = "containers.json"    // stackState, replaced by rename
	stackLock     = "containers.lock"    // held to read and change StackFile, never for long
	stackUseLock  = "containers.use"     // shared by every check that uses or waits for the stack
	stackUpLock   = "containers.up.lock" // held while services start, so that two checks do not both start them
	servicesPoll  = 2 * time.Second      // how often a waiting check asks the queue
	waitPerPlace  = 90 * time.Second     // the guess behind "about 3 min"
	upLockPoll    = 50 * time.Millisecond
	cancelledWait = 2 * time.Second // how long the command of an interrupted check may take to end
)

var errInterrupted = errors.New("interrupted")

// waitingError ends a check that waited long enough; its text is the one line the check prints.
type waitingError struct{ line string }

func (e waitingError) Error() string { return e.line }

// Services are the compose services a check needs.
type Services struct {
	Names   []string      // sorted; nil: the whole compose file
	Allowed []string      // what the package may start, as in the plan without "own:"; nil: anything
	Fresh   bool          // drop and make the package's part of the shared services again first (v2.35)
	Hold    time.Duration // keep the stack up this long after the command

	Worktree string // the folder of the compose file
	Main     string // the main checkout, whose containers are left alone; "" when Worktree is the main checkout
	StateDir string // the package folder, or a folder of the worktree's own outside a session

	Session bool // the lease is the supervisor's, which stops the stack; else the check's own
	Counted bool // the session's own lease counts its containers: no lease, and they stay up

	Run, Pkg, Project string
	OwnerPID          int
	OwnerStart        int64

	Wait, Start time.Duration // containers.wait, containers.start

	Docker core.Docker
	Queue  func() (core.ContainerQueue, error)
	Clock  core.Clock

	shared *sharedServices // those the run shares; nil: every service is the package's own
	notes  []string        // for the check's log
}

var serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ParseServices reads the value of --services: names with commas between them, sorted and each once, or nil for
// "all". "own:db" is db: which services are the package's own is the plan's word.
func ParseServices(v string) ([]string, error) {
	var names []string
	for _, s := range strings.Split(v, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		s, own := core.OwnService(s)
		if !serviceName.MatchString(s) || s == core.ServicesNone || own && s == core.ServicesAll {
			return nil, fmt.Errorf("--services %q: %q is not the name of a compose service; give names such as db,cache, or all", v, s)
		}
		names = append(names, s)
	}
	if len(names) == 0 {
		return nil, errors.New("--services needs the names of compose services, such as db,cache, or all")
	}
	if slices.Contains(names, core.ServicesAll) {
		return nil, nil
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// ServicesFor returns the services of a check in the working directory: list is the value of --services, hold the
// one of --hold. It reads the variables of the session around it, if any.
func ServicesFor(list string, hold time.Duration, cfg config.Config, docker core.Docker) (*Services, error) {
	names, err := ParseServices(list)
	if err != nil {
		return nil, err
	}
	s := &Services{Names: names, Hold: hold, Wait: cfg.Containers.Wait, Start: cfg.Containers.Start,
		Docker: docker, Clock: core.RealClock{}}
	if hold < 0 || hold > MaxHold {
		return nil, fmt.Errorf("--hold %s: give a time above 0, up to 30m", hold)
	}
	home, err := config.Home()
	if err != nil {
		return nil, err
	}
	s.Queue = func() (core.ContainerQueue, error) {
		q, err := queue.Open(home, cfg.Memory, mem.NewProbe())
		if err != nil {
			return nil, err
		}
		cq, ok := queue.ContainersOf(q)
		if !ok {
			return nil, errors.New("this queue keeps no container leases")
		}
		cq.SetContainers(cfg.Containers.Max, cfg.Containers.Idle)
		return cq, nil
	}

	dir, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("no working directory: %w", err)
	}
	s.Worktree = dir
	if repo, err := gitx.Open(dir); err == nil {
		s.Worktree, s.Main = repo.Root(), repo.MainCheckout()
	}
	if m := os.Getenv(MainEnv); m != "" {
		s.Main = m
	}
	s.Project = filepath.Base(s.Worktree)
	if s.Main != "" {
		s.Project = filepath.Base(s.Main)
	}
	if s.Main != "" && filepath.Clean(s.Main) == filepath.Clean(s.Worktree) {
		s.Main = "" // the main checkout's own containers are meant
	}

	pkgDir := os.Getenv("WAVEGO_PKG_DIR")
	if pkgDir == "" {
		if hold > 0 {
			return nil, errors.New("--hold works inside a wavego session only: outside one nothing would stop the containers; start them with docker compose up")
		}
		h := fnv.New32a()
		_, _ = h.Write([]byte(s.Worktree))
		s.StateDir = filepath.Join(home, "checks", "stacks", fmt.Sprintf("%s-%08x", dockerx.ProjectName(s.Worktree), h.Sum32()))
		s.Run, s.Pkg = "check", filepath.Base(s.Worktree)
		return s, nil
	}

	s.Session, s.StateDir = true, pkgDir
	owner, allowed := os.Getenv(OwnerEnv), strings.TrimSpace(os.Getenv(ServicesEnv))
	var apart []string
	if allowed != "" {
		s.Allowed, apart = ownServices(strings.Split(allowed, ","))
	}
	if owner == "" || allowed == "" || cfg.Containers.Mode == "session" {
		s.Counted = true
		return s, nil
	}
	pid, start, _ := strings.Cut(owner, ":")
	s.OwnerPID, err = strconv.Atoi(pid)
	if err == nil {
		s.OwnerStart, err = strconv.ParseInt(start, 10, 64)
	}
	if err != nil || s.OwnerPID <= 0 {
		return nil, fmt.Errorf("%s=%q is not <pid>:<start>", OwnerEnv, owner)
	}
	s.Run, s.Pkg = os.Getenv("WAVEGO_RUN_ID"), os.Getenv("WAVEGO_PKG")
	if p := projectOf(pkgDir); p != "" {
		s.Project = p
	}
	_, asked := ownServices(strings.Split(list, ","))
	if err := s.findShared(pkgDir, apart, asked); err != nil {
		return nil, err
	}
	return s, nil
}

// projectOf is the store's name of the project whose run has dir, the folder of a package, a batch or a join:
// <home>/projects/<project>/runs/<run>/...; "" when dir is not in a run.
func projectOf(dir string) string {
	for d := filepath.Clean(dir); d != filepath.Dir(d); d = filepath.Dir(d) {
		if filepath.Base(d) == "runs" {
			return filepath.Base(filepath.Dir(d))
		}
	}
	return ""
}

// refused says why the package may not start the services; nil when it may.
func (s *Services) refused() error {
	if s.Allowed == nil || slices.Contains(s.Allowed, core.ServicesAll) {
		return nil
	}
	var may, not []string
	for _, a := range s.Allowed {
		if a = strings.TrimSpace(a); a != "" && a != core.ServicesNone {
			may = append(may, a)
		}
	}
	for _, n := range s.Names {
		if !slices.Contains(may, n) {
			not = append(not, n)
		}
	}
	if s.Names == nil {
		not = []string{core.ServicesAll}
	}
	switch {
	case len(not) == 0:
		return nil
	case len(may) == 0:
		return fmt.Errorf("the plan lets this package start no services, not %s", strings.Join(not, ", "))
	}
	return fmt.Errorf("the plan does not let this package start %s; it may start: %s", strings.Join(not, ", "), strings.Join(may, ", "))
}

// missing returns the asked services that are not ready, and whether any container of the worktree runs.
func (s *Services) missing() (names []string, running bool, err error) {
	want := s.Names
	if want == nil {
		if want, err = s.Docker.ComposeServices(s.Worktree); err != nil {
			return nil, false, err
		}
		if len(want) == 0 {
			return nil, false, fmt.Errorf("%s has no compose file with services", s.Worktree)
		}
	}
	cs, err := s.Docker.Containers(s.Worktree, s.Main)
	if err != nil && len(cs) == 0 {
		return nil, false, err
	}
	ready := map[string]bool{}
	for _, c := range cs {
		if c.State != "running" {
			continue
		}
		running = true
		if c.Health == "" || c.Health == "healthy" {
			ready[c.Service] = true
		}
	}
	for _, n := range want {
		if !ready[n] {
			names = append(names, n)
		}
	}
	if s.Names == nil && len(names) == len(want) {
		return nil, running, errAllMissing
	}
	return names, running, nil
}

// errAllMissing is what missing answers when the whole compose file is asked for and nothing of it is ready.
var errAllMissing = errors.New("no service is ready")

// up starts the asked services that are not ready, one check at a time, and waits until they are.
func (s *Services) up(ctx context.Context) error {
	f, err := os.OpenFile(filepath.Join(s.StateDir, stackUpLock), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			return fmt.Errorf("cannot lock %s: %w", f.Name(), err)
		}
		select {
		case <-ctx.Done():
			return errInterrupted
		case <-time.After(upLockPoll):
		}
	}
	names, _, err := s.missing()
	if errors.Is(err, errAllMissing) {
		names, err = nil, nil
	} else if err == nil && len(names) == 0 {
		return nil
	}
	if err == nil {
		err = s.Docker.Up(ctx, s.Worktree, names, s.Start)
	}
	if err != nil && ctx.Err() != nil {
		return errInterrupted
	}
	return err
}

// stackState is the content of StackFile: the package's request or stack.
type stackState struct {
	Lease    string   `json:"lease"`
	Services []string `json:"services"` // null: all
	Project  string   `json:"project"`  // the compose project
	// Asked is when the request was made, until a check was given the lease.
	Asked     time.Time `json:"asked,omitzero"`
	HoldUntil time.Time `json:"hold_until,omitzero"`
	// Keep is set outside a session when containers ran before the check: they are not stopped.
	Keep bool `json:"keep,omitempty"`
}

// covers says whether a request for have is one for want too; nil is all.
func covers(have, want []string) bool {
	if have == nil || want == nil {
		return have == nil
	}
	return !slices.ContainsFunc(want, func(n string) bool { return !slices.Contains(have, n) })
}

// stackUse is one check's use of a stack, from enter to leave.
type stackUse struct {
	s    *Services
	q    core.ContainerQueue
	use  *os.File // holds the shared lock on stackUseLock
	emit func(core.ContainersData)

	keep     bool // for a request this check makes
	tried    bool
	timedOut bool // the request stays in the queue
	failed   bool // the services did not start
}

// enter gets the lease and starts the services. The caller calls leave when the command ended; after an error
// enter has done so itself.
func (s *Services) enter(ctx context.Context, emit func(core.ContainersData)) (*stackUse, error) {
	if ctx.Err() != nil {
		return nil, errInterrupted
	}
	if err := os.MkdirAll(s.StateDir, 0o755); err != nil {
		return nil, err
	}
	u := &stackUse{s: s, emit: emit}
	if s.Counted {
		return u, s.up(ctx)
	}
	ready := false
	err := u.locked(func() (err error) {
		if !s.Session && u.read().Lease == "" {
			missing, running, err := s.missing()
			if err != nil && !errors.Is(err, errAllMissing) {
				return err
			}
			if err == nil && len(missing) == 0 {
				ready = true // they run already, without a check's doing: nothing to start, nothing to stop
				return nil
			}
			u.keep = running
		}
		if u.q, err = s.Queue(); err != nil {
			return err
		}
		u.use, err = os.OpenFile(filepath.Join(s.StateDir, stackUseLock), os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return err
		}
		return flock(u.use, syscall.LOCK_SH)
	})
	if err == nil && !ready {
		if err = u.lease(ctx); err == nil {
			err = s.up(ctx)
			if err != nil && !errors.Is(err, errInterrupted) {
				u.failed = true
				why, _, _ := strings.Cut(err.Error(), "\n")
				emit(core.ContainersData{State: core.ContainersFailed, Services: s.shown(), Why: why})
			}
		}
	}
	if err != nil {
		return nil, errors.Join(err, u.leave(false))
	}
	return u, nil
}

// shown is the services as an event names them.
func (s *Services) shown() []string {
	if s.Names == nil {
		return []string{core.ServicesAll}
	}
	return s.Names
}

// lease waits for the container lease, at most Wait.
func (u *stackUse) lease(ctx context.Context) error {
	clk := u.s.Clock
	deadline := clk.Now().Add(u.s.Wait)
	last := -1
	for {
		if ctx.Err() != nil {
			return errInterrupted
		}
		var g grant
		err := u.locked(func() (err error) { g, err = u.try(); return err })
		if err != nil {
			return err
		}
		if g.ok {
			u.emit(core.ContainersData{State: core.ContainersUp, Services: u.s.shown(), Lease: g.id, WaitedMS: g.waited.Milliseconds()})
			return nil
		}
		if g.place != last {
			last = g.place
			u.emit(core.ContainersData{State: core.ContainersWaiting, Services: u.s.shown(), Lease: g.id, Place: g.place})
		}
		left := deadline.Sub(clk.Now())
		if left <= 0 {
			u.timedOut = true
			return waitingError{u.waitLine(g)}
		}
		select {
		case <-ctx.Done():
		case <-clk.After(min(servicesPoll, left)):
		}
	}
}

// waitLine is the line of a check that gives its turn back.
func (u *stackUse) waitLine(g grant) string {
	if g.place == 0 {
		return "waiting for containers: the package's own are just being stopped; run the same command again"
	}
	about := time.Duration(g.place) * waitPerPlace
	if until, _, ok := u.q.Paused(); ok {
		about = max(about, until.Sub(u.s.Clock.Now()))
	}
	return fmt.Sprintf("waiting for containers: place %d of %d, about %d min; run the same command again",
		g.place, g.of, int((about+time.Minute-1)/time.Minute))
}

// grant is the queue's answer to one try.
type grant struct {
	id        string
	ok        bool
	waited    time.Duration // from the request to the lease, for the check that got it
	place, of int           // 0: the stack is being stopped
}

// try asks the queue once for the package's lease, and makes the request when there is none.
func (u *stackUse) try() (grant, error) {
	s, now := u.s, u.s.Clock.Now()
	st := u.read()
	if !u.tried {
		u.tried = true
		// A request left by an earlier call for fewer services was counted too small. A stack that is up just
		// gets the service it lacks.
		if st.Lease != "" && !st.Asked.IsZero() && !covers(st.Services, s.Names) && u.alone() {
			_ = u.q.Release(st.Lease, 0)
			st.Lease = ""
		}
	}
	fresh := st.Lease == ""
	if fresh {
		if err := u.ask(&st, now); err != nil {
			return grant{}, err
		}
	}
	ok, reason, err := u.q.TryAdmit(st.Lease)
	if err != nil && !fresh && !u.known(st.Lease) {
		// Its stack was stopped, or its place was given up.
		if err := u.ask(&st, now); err != nil {
			return grant{}, err
		}
		ok, reason, err = u.q.TryAdmit(st.Lease)
	}
	if err != nil {
		return grant{}, err
	}
	g := grant{id: st.Lease}
	if !ok {
		if strings.HasPrefix(reason, "never") {
			return g, fmt.Errorf("no room for the containers, %s", reason)
		}
		g.place, g.of, err = u.q.Place(st.Lease)
		return g, err
	}
	if err := u.q.SetIdle(st.Lease, time.Time{}, time.Time{}); err != nil {
		if errors.Is(err, queue.ErrStopping) {
			return g, nil // gone in a moment: the next try asks for a new one
		}
		return g, err
	}
	g.ok = true
	if !st.Asked.IsZero() {
		g.waited, st.Asked = now.Sub(st.Asked), time.Time{}
	}
	if !covers(st.Services, s.Names) {
		if s.Names == nil {
			st.Services = nil
		} else {
			st.Services = append(st.Services, s.Names...)
			slices.Sort(st.Services)
			st.Services = slices.Compact(st.Services)
		}
	}
	return g, u.write(st)
}

// ask puts a new request in the queue and in StackFile.
func (u *stackUse) ask(st *stackState, now time.Time) error {
	s := u.s
	class := core.ServiceClass(s.shown(), true)
	id, err := u.q.Enqueue(core.LeaseRequest{RunID: s.Run, Project: s.Project, Pkg: core.PackageID(s.Pkg),
		Kind: core.KindContainers, Class: class, Estimate: u.q.Estimate(s.Project, core.KindContainers, class, 0),
		OwnerPID: s.OwnerPID, OwnerStart: s.OwnerStart, Services: s.Names})
	if err != nil {
		return err
	}
	*st = stackState{Lease: id, Services: s.Names, Project: dockerx.ProjectName(s.Worktree), Asked: now, Keep: u.keep || st.Keep}
	if err := u.write(*st); err != nil {
		_ = u.q.Release(id, 0)
		return err
	}
	return nil
}

// known says whether the queue still has lease id; true when it cannot say.
func (u *stackUse) known(id string) bool {
	ls, err := u.q.Snapshot()
	return err != nil || slices.ContainsFunc(ls, func(l core.Lease) bool { return l.ID == id })
}

// leave ends the use. The last check of the package to leave marks the stack idle, or outside a session stops it,
// and takes back a request that nobody waits for any more; ran says that the command ran to its end.
func (u *stackUse) leave(ran bool) error {
	if u.use == nil {
		if u.q != nil {
			_ = u.q.Close()
		}
		return nil
	}
	defer u.q.Close() //nolint:errcheck
	return u.locked(func() error {
		s, now := u.s, u.s.Clock.Now()
		last := u.alone()
		defer u.use.Close()
		st := u.read()
		if ran && s.Hold > 0 && st.Lease != "" {
			if h := now.Add(s.Hold); h.After(st.HoldUntil) {
				st.HoldUntil = h
				if err := u.write(st); err != nil {
					return err
				}
			}
		}
		if !last || st.Lease == "" {
			return nil
		}
		if !s.Session {
			var err error
			if st.Asked.IsZero() && !st.Keep {
				if err = s.Docker.StopServices(s.Worktree, s.Main); err != nil {
					err = fmt.Errorf("the containers were not stopped: %w", err)
				}
			}
			_ = u.q.Release(st.Lease, 0) // it may have been another check's, gone with it
			return errors.Join(err, os.Remove(u.path(StackFile)))
		}
		hold := st.HoldUntil
		if !hold.After(now) {
			hold = time.Time{}
		}
		err := u.q.SetIdle(st.Lease, now, hold)
		switch {
		case err == nil:
			if !u.failed {
				u.emit(core.ContainersData{State: core.ContainersIdle, Services: st.shown(), Lease: st.Lease})
			}
		case u.timedOut || errors.Is(err, queue.ErrStopping):
			// The request keeps its place, or the supervisor has the stack already.
		default:
			_ = u.q.Release(st.Lease, 0) // a request, or gone already
			return os.Remove(u.path(StackFile))
		}
		return nil
	})
}

func (st stackState) shown() []string { return (&Services{Names: st.Services}).shown() }

func (u *stackUse) path(name string) string { return filepath.Join(u.s.StateDir, name) }

// locked runs fn while holding stackLock.
func (u *stackUse) locked(fn func() error) error {
	f, err := os.OpenFile(u.path(stackLock), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := flock(f, syscall.LOCK_EX); err != nil {
		return err
	}
	return fn()
}

// alone says whether no other check uses or waits for the stack. Joining and leaving happen under stackLock, which
// the caller holds, and a check that was killed holds no lock.
func (u *stackUse) alone() bool {
	if syscall.Flock(int(u.use.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		_ = flock(u.use, syscall.LOCK_SH)
		return true
	}
	_ = flock(u.use, syscall.LOCK_SH) // a conversion that fails drops the lock
	return false
}

// flock waits for the lock how on f.
func flock(f *os.File, how int) error {
	for {
		err := syscall.Flock(int(f.Fd()), how)
		if err == nil {
			return nil
		}
		if err != syscall.EINTR {
			return fmt.Errorf("cannot lock %s: %w", f.Name(), err)
		}
	}
}

// read returns the content of StackFile; none when it is missing or damaged.
func (u *stackUse) read() stackState {
	var st stackState
	b, err := os.ReadFile(u.path(StackFile))
	if err != nil || json.Unmarshal(b, &st) != nil {
		return stackState{}
	}
	return st
}

func (u *stackUse) write(st stackState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := u.path(StackFile + ".tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, u.path(StackFile))
}
