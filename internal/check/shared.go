package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/session"
	"github.com/Shmeeshmee/wavego/internal/shared"
)

// Services that the packages of a run share (v2.35 SPEC H3): the first check that needs them starts them in a compose
// project of their own, under one container lease that belongs to the run's supervisor, and runs the file's prepare
// command. Each package's first check then runs create, and every check gets the file's variables. The services a
// package has for itself go the way of services.go.

// The files of the shared services: the first three in SharedDir of the run folder, the others in the package folder.
const (
	SharedDir       = "shared"
	SharedStateFile = "state.json" // SharedState, replaced by rename
	SharedLockFile  = "lock"       // held to read and change SharedStateFile, also while the services start
	sharedUseLock   = "use"        // shared by every check that uses the services; taken while SharedLockFile is held
	SharedPkgFile   = "shared.json"
	sharedPkgLock   = "shared.lock" // shared by the package's checks, held alone while its part is made
)

// SharedPkg is the package that the lease of the shared services names: they are no single package's.
const SharedPkg = queue.SharedPkg

const (
	sharedCommandLimit = 10 * time.Minute // for one create, drop or prepare
	sharedCommandTail  = 20               // the lines of its output that an error shows
)

// SharedState is the content of SharedStateFile.
type SharedState struct {
	// State is "waiting" for room, "starting", or one of core.SharedUp, SharedStopped and SharedFailed. In every state
	// but up the next check starts the services from nothing.
	State    string         `json:"state"`
	Lease    string         `json:"lease"`
	Ports    map[string]int `json:"ports"` // "db:5432": the port on this machine, for each port the env lines name
	Prepared bool           `json:"prepared"`
	// Start names this start of the services. What a package made on another start is gone.
	Start string `json:"start,omitempty"`
}

// SharedPart is the content of SharedPkgFile: what the package has in the shared services.
type SharedPart struct {
	Name  string `json:"name"`
	Made  bool   `json:"made"`  // false: create did not end well, and may have left something
	Start string `json:"start"` // the SharedState.Start it was made on
}

// sharedServices is the part of a check's services that its run shares.
type sharedServices struct {
	file     *shared.File // the worktree's file, with the shared services of the run's start
	names    []string     // the shared services the check asked for
	own      []string     // those it asked for that are the package's own
	apart    []string     // every service the plan gives the package as its own
	name     string       // {name}
	dir      string       // SharedDir of the run folder
	checkout string       // the folder the run works in, whose compose file is used
	project  string       // the compose project
}

// ownServices takes the "own:" words out of names: names without the prefix, and the services that had it.
func ownServices(names []string) (plain, own []string) {
	for _, n := range names {
		s, isOwn := core.OwnService(strings.TrimSpace(n))
		if plain = append(plain, s); isOwn {
			own = append(own, s)
		}
	}
	return plain, own
}

// findShared sets s.shared when the run of the package folder pkgDir shares a service that the check asks for. apart is
// what the plan gives the package as its own; asked is what the check itself wants as its own. An error is the
// worktree's file's; what keeps a run from sharing at all is a note for the log, and the services are the package's own.
func (s *Services) findShared(pkgDir string, apart, asked []string) error {
	if os.Getenv(SharedEnv) == "" {
		return nil // the supervisor found that this run cannot share, and said why
	}
	path := filepath.Join(s.Worktree, filepath.FromSlash(shared.Path))
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	runDir := runFolder(pkgDir)
	if runDir == "" {
		return nil
	}
	compose, err := s.Docker.ComposeServices(s.Worktree)
	if err != nil {
		return fmt.Errorf("%s: %w", shared.Path, err)
	}
	if compose == nil {
		compose = []string{}
	}
	f, err := shared.Parse(data, compose)
	if err != nil {
		return fmt.Errorf("%s: %w", shared.Path, err)
	}
	info, err := readRun(runDir)
	if err == nil {
		f.Shared, err = sharedAt(s.Worktree, info.base)
	}
	if err != nil {
		s.notes = append(s.notes, fmt.Sprintf("wavego check: warning: %v; the services are this package's own", err))
		return nil
	}
	words := s.Names
	if words == nil {
		words = []string{core.ServicesAll}
	}
	words = slices.Clone(words)
	for _, a := range apart {
		if s.Names == nil || slices.Contains(s.Names, a) {
			words = append(words, core.OwnPrefix+a)
		}
	}
	names, own := f.Uses(words)
	if len(names) == 0 {
		return nil
	}
	for _, a := range asked {
		if slices.Contains(names, a) {
			return fmt.Errorf("--services own:%s: the plan lets this package use the run's shared %s; its own needs own:%s in the plan", a, a, a)
		}
	}
	s.shared = &sharedServices{file: f, names: names, own: own, apart: apart, name: shared.Name(info.prefix, core.PackageID(s.Pkg)),
		dir: filepath.Join(runDir, SharedDir), checkout: info.checkout, project: shared.ServerProject(s.Project, info.prefix)}
	return nil
}

// runFolder is the folder of the run that has dir: <home>/projects/<project>/runs/<run>; "" when dir is not in one.
func runFolder(dir string) string {
	for d := filepath.Clean(dir); d != filepath.Dir(d); d = filepath.Dir(d) {
		if filepath.Base(filepath.Dir(d)) == "runs" {
			return d
		}
	}
	return ""
}

// runInfo is what a check needs to know of its run.
type runInfo struct {
	prefix   string
	base     string // the commit of the feature branch when the run started
	checkout string // the folder the run works in
}

func readRun(runDir string) (runInfo, error) {
	var in runInfo
	path := filepath.Join(runDir, "events.jsonl")
	b, err := os.ReadFile(path)
	if err != nil {
		return in, err
	}
	for _, line := range bytes.Split(b, []byte("\n")) {
		var e core.Event
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch e.Type {
		case core.EvRunStarted:
			var d core.RunStartedData
			if e.Decode(&d) == nil && d.Prefix != "" {
				in.prefix = d.Prefix
			}
		case core.EvRunCheckout: // a resumed run may have another
			var d core.RunCheckoutData
			if e.Decode(&d) == nil && d.Path != "" {
				in.checkout = d.Path
			}
		case core.EvBatchStarted:
			var d core.BatchStartedData
			if in.base == "" && e.Decode(&d) == nil {
				in.base = d.BaseHead
			}
		}
	}
	if in.prefix == "" || in.base == "" || in.checkout == "" {
		return in, fmt.Errorf("%s does not say where the run started", path)
	}
	return in, nil
}

// sharedAt is the shared services of the file in commit base of the repository of dir; none when it has no file.
func sharedAt(dir, base string) ([]string, error) {
	git := func(args ...string) (string, error) {
		out, stderr, code, err := core.ExecRunner{}.Run(context.Background(), dir, "git", args...)
		if err == nil && code != 0 {
			err = fmt.Errorf("git %s: exit %d: %s", args[0], code, strings.TrimSpace(stderr))
		}
		return out, err
	}
	out, err := git("ls-tree", "--full-tree", "--name-only", base, "--", shared.Path)
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, err
	}
	if out, err = git("show", base+":"+shared.Path); err != nil {
		return nil, err
	}
	f, err := shared.Parse([]byte(out), nil)
	if err != nil {
		return nil, fmt.Errorf("%s at the run's start: %w", shared.Path, err)
	}
	return f.Shared, nil
}

// servicesUse is one check's use of its services, from start to leave.
type servicesUse struct {
	env    []string // for the command
	stack  *stackUse
	shared *sharedUse
}

// start gets everything the check asked for, the shared services first: they wait for nobody once they are up. After
// an error it has let go of all of it.
func (s *Services) start(ctx context.Context, run config.Run, log io.Writer, emit func(core.Event)) (*servicesUse, error) {
	for _, n := range s.notes {
		fmt.Fprintln(log, n)
	}
	u := &servicesUse{}
	own := *s
	if s.shared != nil {
		su, err := s.enterShared(ctx, run, log, emit)
		switch {
		case errors.Is(err, shared.ErrOldCompose):
			fmt.Fprintf(log, "wavego check: warning: %v; the services are this package's own\n", err)
		case err != nil:
			return nil, err
		default:
			u.shared, u.env, own.Names = su, su.env, s.shared.own
		}
	}
	if u.shared != nil && len(own.Names) == 0 {
		return u, nil
	}
	var err error
	u.stack, err = own.enter(ctx, func(d core.ContainersData) { emit(core.NewEvent(core.EvContainers, d)) })
	if err != nil {
		u.shared.leave()
		return nil, err
	}
	return u, nil
}

// leave ends the use; ran says that the command ran to its end.
func (u *servicesUse) leave(ran bool) error {
	u.shared.leave()
	if u.stack == nil {
		return nil
	}
	return u.stack.leave(ran)
}

// fileError is a failure of what the file says, not of the services: a variable that is not set, or a create, drop or
// prepare that failed, with the last lines of its output.
type fileError struct{ text string }

func (e fileError) Error() string { return e.text }

// sharedUse is a check's use of the shared services.
type sharedUse struct {
	s    *Services
	p    *sharedServices
	run  config.Run
	log  io.Writer
	emit func(core.SharedData)

	q    core.ContainerQueue
	srv  *shared.Server // set once this check had to look at starting them
	use  *os.File       // holds the shared lock on sharedUseLock
	part *os.File       // holds the shared lock on sharedPkgLock

	start string   // the SharedState.Start in use
	all   []string // every variable, for the file's own commands
	env   []string // those for the check's command
}

func (u *sharedUse) leave() {
	if u == nil {
		return
	}
	for _, f := range []*os.File{u.part, u.use} {
		if f != nil {
			_ = f.Close() // which gives the lock back
		}
	}
	if u.q != nil {
		_ = u.q.Close()
	}
}

// enterShared makes sure that the shared services run and that they have the package's part.
func (s *Services) enterShared(ctx context.Context, run config.Run, log io.Writer, emit func(core.Event)) (*sharedUse, error) {
	if ctx.Err() != nil {
		return nil, errInterrupted
	}
	u := &sharedUse{s: s, p: s.shared, run: run, log: log,
		emit: func(d core.SharedData) { emit(core.NewEvent(core.EvShared, d)) }}
	err := u.enter(ctx)
	if err != nil {
		u.leave()
		if ctx.Err() != nil {
			err = errInterrupted
		}
		return nil, err
	}
	return u, nil
}

func (u *sharedUse) enter(ctx context.Context) (err error) {
	// A mistake in this worktree's file must not cost the other packages a start of the services.
	if _, err := u.vars(func(string, int) (int, error) { return 0, nil }); err != nil {
		return fileError{err.Error()}
	}
	if err = os.MkdirAll(u.p.dir, 0o755); err != nil {
		return err
	}
	if u.use, err = openLock(filepath.Join(u.p.dir, sharedUseLock)); err != nil {
		return err
	}
	if u.q, err = u.s.Queue(); err != nil {
		return err
	}
	if err = u.server(ctx); err != nil {
		return err
	}
	return u.makePart(ctx)
}

// server waits until the services are up and holds sharedUseLock then. Whoever finds them down starts them, once there
// is room; SharedLockFile is not held while a check waits for that.
func (u *sharedUse) server(ctx context.Context) error {
	clk := u.s.Clock
	deadline := clk.Now().Add(u.s.Wait)
	for {
		var ready bool
		var wait string
		err := u.locked(ctx, func() (err error) { ready, wait, err = u.try(ctx); return err })
		if err != nil || ready {
			return err
		}
		left := deadline.Sub(clk.Now())
		if left <= 0 {
			return waitingError{wait}
		}
		select {
		case <-ctx.Done():
			return errInterrupted
		case <-clk.After(min(servicesPoll, left)):
		}
	}
}

// try looks at the services once and starts them when it can; while it cannot, wait is the line of a check that gives
// up. The caller holds SharedLockFile.
func (u *sharedUse) try(ctx context.Context) (ready bool, wait string, err error) {
	st := u.read()
	leased := false
	if st.Lease != "" && st.State != "" && st.State != core.SharedStopped {
		if leased, _, err = u.q.TryAdmit(st.Lease); err != nil {
			if u.holds(st.Lease) {
				return false, "", err
			}
			st.Lease = "" // its supervisor ended, or the request was given up
		}
	} else {
		st.Lease = ""
	}
	if leased && st.State == core.SharedUp && st.Prepared {
		ports, err := u.vars(u.port)
		if err == nil {
			if !samePorts(ports, st.Ports) {
				st.Ports = ports
				if err := u.write(st); err != nil {
					return false, "", err
				}
			}
			u.start = st.Start
			return true, "", flock(u.use, syscall.LOCK_SH)
		}
		var down portError
		if !errors.As(err, &down) {
			return false, "", err
		}
		fmt.Fprintf(u.log, "wavego check: the shared services do not answer (%v); they are started again\n", down)
	}

	if u.srv == nil {
		if u.srv, err = shared.Prepare(u.s.Docker, u.p.file, u.p.checkout, u.p.dir, u.p.project); err != nil {
			return false, "", err
		}
	}
	// A start begins from nothing, so it waits for the checks that still use what is left of the last one.
	if err := syscall.Flock(int(u.use.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return false, "waiting for the shared services: they went down and start again when no other check uses them; run the same command again", nil
	}
	free := true
	defer func() {
		if free {
			_ = flock(u.use, syscall.LOCK_UN)
		}
	}()
	if !leased {
		var g grant
		if g, err = u.lease(&st); err != nil {
			return false, "", err
		}
		if !g.ok {
			return false, (&stackUse{s: u.s, q: u.q}).waitLine(g), nil
		}
	}
	if err := u.startServer(ctx, st); err != nil {
		return false, "", err
	}
	free = false
	return true, "", flock(u.use, syscall.LOCK_SH)
}

// holds says whether the queue still has lease id; true when it cannot say.
func (u *sharedUse) holds(id string) bool { return (&stackUse{q: u.q}).known(id) }

// lease asks for the lease of the shared services, with a new request when st has none, and notes it in the state file.
func (u *sharedUse) lease(st *SharedState) (grant, error) {
	s := u.s
	if st.Lease == "" {
		services := slices.Sorted(slices.Values(u.p.file.Shared))
		class := core.ServiceClass(services, true)
		id, err := u.q.Enqueue(core.LeaseRequest{RunID: s.Run, Project: s.Project, Pkg: SharedPkg, Kind: core.KindContainers,
			Class: class, Estimate: u.q.Estimate(s.Project, core.KindContainers, class, 0),
			OwnerPID: s.OwnerPID, OwnerStart: s.OwnerStart, Services: services})
		if err != nil {
			return grant{}, err
		}
		*st = SharedState{State: core.ContainersWaiting, Lease: id}
		if err := u.write(*st); err != nil {
			_ = u.q.Release(id, 0)
			return grant{}, err
		}
	}
	g := grant{id: st.Lease}
	ok, reason, err := u.q.TryAdmit(st.Lease)
	switch {
	case err != nil:
		return g, err
	case ok:
		g.ok = true
		return g, nil
	case strings.HasPrefix(reason, "never"):
		return g, fmt.Errorf("no room for the shared services, %s", reason)
	}
	g.place, g.of, err = u.q.Place(st.Lease)
	return g, err
}

// startServer starts the services from nothing and prepares them. What an earlier start left, whole or half made, goes
// first: prepare and create can then count on an empty server.
func (u *sharedUse) startServer(ctx context.Context, st SharedState) error {
	began := time.Now()
	st = SharedState{State: "starting", Lease: st.Lease, Start: strconv.FormatInt(began.UnixNano(), 36)}
	if err := u.write(st); err != nil {
		return err
	}
	err := u.srv.Remove()
	if err == nil {
		err = u.srv.Up(ctx, u.s.Start)
	}
	if err == nil {
		st.Ports, err = u.vars(u.port)
	}
	if err == nil && u.p.file.Prepare != "" {
		err = u.command(ctx, "prepare", u.p.file.Prepare)
	}
	if ctx.Err() != nil {
		return errInterrupted // the state stays "starting"
	}
	data := core.SharedData{State: core.SharedUp, Services: u.srv.Services, Project: u.p.project, TookMS: time.Since(began).Milliseconds()}
	st.State, st.Prepared = core.SharedUp, true
	if err != nil {
		data.State = core.SharedFailed
		data.Why, _, _ = strings.Cut(err.Error(), "\n")
		st.State, st.Prepared = core.SharedFailed, false
	}
	if werr := u.write(st); err == nil {
		err = werr
	}
	u.start = st.Start
	u.emit(data)
	return err
}

// portError is a port of a shared service that nothing answers for: the service is down.
type portError struct{ err error }

func (e portError) Error() string { return e.err.Error() }
func (e portError) Unwrap() error { return e.err }

// errNotShared marks an env line about a service that this run or this package does not share.
var errNotShared = errors.New("not shared")

func (u *sharedUse) port(service string, port int) (int, error) {
	n, err := u.s.Docker.Port(u.p.project, service, port)
	if err != nil {
		return 0, portError{err}
	}
	return n, nil
}

// vars sets the variables from the ports that ask gives, and returns those ports. The file's own commands get every line: they
// work on the shared services, all of which run. The check's command gets no line with a port of a service that is the
// package's own, so that it finds that one as it does without the file.
func (u *sharedUse) vars(ask func(service string, port int) (int, error)) (ports map[string]int, err error) {
	ports = map[string]int{}
	u.all, u.env = nil, nil
	for _, line := range u.p.file.Env {
		apart := false
		port := func(service string, port int) (int, error) {
			if !slices.Contains(u.p.file.Shared, service) {
				return 0, errNotShared
			}
			apart = apart || slices.Contains(u.p.apart, service)
			key := service + ":" + strconv.Itoa(port)
			if n, ok := ports[key]; ok {
				return n, nil
			}
			n, err := ask(service, port)
			if err != nil {
				return 0, err
			}
			ports[key] = n
			return n, nil
		}
		v, err := (&shared.File{Env: []string{line}}).Vars(u.p.name, port)
		if errors.Is(err, errNotShared) {
			continue // the worktree's file shares more than the run did when it started
		}
		if err != nil {
			return nil, err
		}
		u.all = append(u.all, v...)
		if !apart {
			u.env = append(u.env, v...)
		}
	}
	return ports, nil
}

func samePorts(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// makePart makes what the package needs in the services, at its first use of this start of them and with --fresh, and
// holds sharedPkgLock shared after it, so that a --fresh waits for the package's other checks.
func (u *sharedUse) makePart(ctx context.Context) (err error) {
	f := u.p.file
	if f.Create == "" && f.Drop == "" {
		return nil
	}
	if u.part, err = openLock(filepath.Join(u.s.StateDir, sharedPkgLock)); err != nil {
		return err
	}
	made := func() bool { p := u.readPart(); return p.Made && p.Start == u.start && p.Name == u.p.name }
	if !u.s.Fresh {
		if err := flockWait(ctx, u.part, syscall.LOCK_SH); err != nil {
			return err
		}
		if made() {
			return nil
		}
		_ = flock(u.part, syscall.LOCK_UN) // two checks that change to LOCK_EX would wait for each other
	}
	if err := flockWait(ctx, u.part, syscall.LOCK_EX); err != nil {
		return err
	}
	if u.s.Fresh || !made() {
		if err := u.remake(ctx); err != nil {
			return err
		}
	}
	return flockWait(ctx, u.part, syscall.LOCK_SH)
}

// remake runs drop, when there is something to drop, and create.
func (u *sharedUse) remake(ctx context.Context) error {
	f, was := u.p.file, u.readPart()
	fail := func(err error) error {
		if ctx.Err() == nil {
			why, _, _ := strings.Cut(err.Error(), "\n")
			u.emit(core.SharedData{State: core.SharedFailed, Package: core.PackageID(u.s.Pkg), Why: why})
		}
		return err
	}
	now := SharedPart{Name: u.p.name, Start: u.start}
	if err := u.writePart(now); err != nil {
		return err
	}
	if was.Start == u.start && f.Drop != "" {
		err := u.command(ctx, "drop", f.Drop)
		switch {
		case err != nil && was.Made:
			if ctx.Err() == nil {
				_ = u.writePart(was) // most likely it is all still there
			}
			return fail(err)
		case err != nil: // a create that failed may have left nothing
			fmt.Fprintln(u.log, "wavego check: nothing was dropped; create goes on")
		case was.Made:
			u.emit(core.SharedData{State: core.SharedDropped, Package: core.PackageID(u.s.Pkg)})
		}
	}
	if f.Create != "" {
		began := time.Now()
		if err := u.command(ctx, "create", f.Create); err != nil {
			return fail(err)
		}
		u.emit(core.SharedData{State: core.SharedCreated, Package: core.PackageID(u.s.Pkg), TookMS: time.Since(began).Milliseconds()})
	}
	now.Made = true
	return u.writePart(now)
}

// command runs a command of the file in the worktree with the file's variables. Its output goes to the check's log.
func (u *sharedUse) command(ctx context.Context, key, line string) error {
	limited, cancel := context.WithTimeout(ctx, sharedCommandLimit)
	defer cancel()
	text := u.p.file.Command(line, u.p.name)
	fmt.Fprintf(u.log, "wavego check: %s: %s\n", key, text)
	cmd := exec.CommandContext(limited, "sh", "-c", text)
	cmd.Dir = u.s.Worktree
	cmd.Env = session.Env(slices.Concat(os.Environ(), u.all), u.run)
	var out bytes.Buffer
	w := io.MultiWriter(u.log, &out)
	cmd.Stdout, cmd.Stderr = w, w
	// In a group of its own, so that what the shell started ends with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = cancelledWait
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return errInterrupted
	}
	how := err.Error()
	if limited.Err() != nil {
		how = "it did not end within " + sharedCommandLimit.String()
	}
	msg := fmt.Sprintf("the %s command of %s failed (%s): %s", key, shared.Path, how, text)
	if said := strings.TrimRight(out.String(), "\n"); said != "" {
		lines := strings.Split(said, "\n")
		msg += "\n" + strings.Join(lines[max(len(lines)-sharedCommandTail, 0):], "\n")
	}
	return fileError{msg}
}

func openLock(path string) (*os.File, error) { return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644) }

// flockWait is flock that ends with ctx.
func flockWait(ctx context.Context, f *os.File, how int) error {
	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			return nil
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
}

// locked runs fn while holding SharedLockFile, which another check may hold for as long as the services take to start.
func (u *sharedUse) locked(ctx context.Context, fn func() error) error {
	f, err := openLock(filepath.Join(u.p.dir, SharedLockFile))
	if err != nil {
		return err
	}
	defer f.Close()
	if err := flockWait(ctx, f, syscall.LOCK_EX); err != nil {
		return err
	}
	return fn()
}

// read returns the state of the shared services; the zero value when there is none or it is damaged.
func (u *sharedUse) read() SharedState {
	var st SharedState
	if b, err := os.ReadFile(filepath.Join(u.p.dir, SharedStateFile)); err != nil || json.Unmarshal(b, &st) != nil {
		return SharedState{}
	}
	return st
}

func (u *sharedUse) write(st SharedState) error {
	return writeJSON(filepath.Join(u.p.dir, SharedStateFile), st)
}

func (u *sharedUse) readPart() SharedPart {
	var p SharedPart
	if b, err := os.ReadFile(filepath.Join(u.s.StateDir, SharedPkgFile)); err != nil || json.Unmarshal(b, &p) != nil {
		return SharedPart{}
	}
	return p
}

func (u *sharedUse) writePart(p SharedPart) error {
	return writeJSON(filepath.Join(u.s.StateDir, SharedPkgFile), p)
}

// writeJSON replaces the file at path in one step.
func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
