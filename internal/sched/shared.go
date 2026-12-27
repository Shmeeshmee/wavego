package sched

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/graph"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/session"
	"github.com/Shmeeshmee/wavego/internal/shared"
)

// The services that the packages of a run share (v2.35 SPEC H4). The first `wavego check --services` that needs them
// starts them, under the lock of the run's shared folder, with a container lease that belongs to the supervisor. The
// supervisor does the rest: it drops what a package had when the package ends, takes the services down when no
// package that may use them is left, and removes their compose project at the end of the run. What a supervisor that
// was killed left is removed by the resume, by a new run of the same plan, by a rollback or by SweepShared.

// The files checks and supervisor share (INTERFACES §4).
const (
	sharedDir       = "shared"      // in the run folder
	sharedStateFile = "state.json"  // in sharedDir: there from the first start until the project is removed
	sharedLockFile  = "lock"        // in sharedDir: held to start, prepare, drop and remove
	sharedNoteFile  = "shared.json" // in a package, batch or join folder: this package's part was made
)

const (
	sharedLockWait = time.Minute // then it is done without the lock: the sessions that could hold it are over
	dropWait       = time.Minute // the time limit of one drop command
	dropTail       = 5           // the last lines of a drop that failed, in its event
)

// Why the shared services were stopped (SharedData.Why).
const (
	sharedWhyUnused = "no package that is left may use them"
	sharedWhyEnded  = "the run ended"
)

// sharedState is what the supervisor reads of sharedStateFile.
type sharedState struct {
	State string `json:"state"`
	Lease string `json:"lease"`
	Start string `json:"start"` // names this start of the services; a package's note has that of its part
}

// sharedRun is what the supervisor knows of its shared services beside the files.
type sharedRun struct {
	prefix string // of the plan; set at the start and not changed, so that the watch may read it

	mu   sync.Mutex
	file *shared.File // the feature branch's at the start of the run; nil: nothing is shared
	// The plan as it is now: the packages that may use a shared service, and whether an integration, join or
	// finishing session may. waits is the graph of a graph plan.
	may      map[core.PackageID]bool
	sessions bool
	waits    *graph.Graph
	over     map[core.PackageID]bool // on hold, or ended without being done: not started again in this run
	warned   bool                    // that the services could not be removed
}

// startShared removes what an earlier supervisor of the run, or an earlier run of the plan, left up, and reads which
// services are shared. The checks start them when they need them, and make their databases again.
func (r *runner) startShared() {
	r.shr.prefix = r.plan.Prefix
	f, err := r.sharedAtStart()
	if err != nil {
		r.warn(0, "", fmt.Sprintf("the shared services cannot be used, so every package gets its own: %v", err))
	}
	if f != nil || sharedLeft(r.run) {
		r.sweepOwnShared()
	}
	if f != nil && r.dockerUp() {
		// The override file is made here once, so that a compose that cannot do it is told once.
		dir := filepath.Join(r.run.Dir(), sharedDir)
		if err = os.MkdirAll(dir, 0o755); err == nil {
			_, err = shared.Prepare(r.d.Docker, f, r.work, dir, r.sharedProject())
		}
		if err == nil {
			err = shared.CheckProject(r.sharedProject(), r.checkouts()...)
		}
		if err != nil {
			f = nil
			r.warn(0, "", fmt.Sprintf("no services are shared in this run, every package gets its own: %v", err))
		}
	}
	r.shr.mu.Lock()
	r.shr.file = f
	r.shr.mu.Unlock()
	r.planShared()
}

// loadSharedAt is shared.LoadAt; the tests whose repository is a fake replace it.
var loadSharedAt = shared.LoadAt

// sharedAtStart reads the file as it was when the run started. A resumed run goes by the commit it started from, as
// its checks do: what a package has changed in the file since counts from the next run on.
func (r *runner) sharedAtStart() (*shared.File, error) {
	base := ""
	if evs, err := r.run.Events(); err == nil {
		base = readGraphEvents(evs).base
	}
	if base == "" {
		return r.sharedFile(r.work)
	}
	f, err := loadSharedAt(r.root, base)
	if err != nil {
		return nil, err
	}
	if f == nil || len(f.Shared) == 0 {
		return nil, nil
	}
	return f, nil
}

func (r *runner) dockerUp() bool { return r.d.Docker != nil && r.d.Docker.Available() }

// checkouts is the folders with compose projects of their own: the main checkout, the run's and the worktrees.
func (r *runner) checkouts() []string {
	dirs := []string{r.root, r.work}
	for _, id := range slices.Concat(r.batches...) {
		dirs = append(dirs, r.d.Repo.WorktreePath(r.plan.Prefix, id))
	}
	return dirs
}

// sharedProject is the compose project of the run's shared services.
func (r *runner) sharedProject() string { return shared.ServerProject(r.project, r.shr.prefix, r.root) }

// sharedFile reads the services.conf of the checkout at root as shared.Load does, through the run's Docker; nil when
// there is none.
func (r *runner) sharedFile(root string) (*shared.File, error) {
	path := filepath.Join(root, filepath.FromSlash(shared.Path))
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	services := []string{}
	if r.d.Docker != nil {
		known, err := r.d.Docker.ComposeServices(root)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		services = append(services, known...)
	}
	f, err := shared.Parse(data, services)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(f.Shared) == 0 {
		return nil, nil // comments only
	}
	return f, nil
}

// sharedNow is the run's file; nil when nothing is shared.
func (r *runner) sharedNow() *shared.File {
	r.shr.mu.Lock()
	defer r.shr.mu.Unlock()
	return r.shr.file
}

// sharedEnv tells the checks of a session what the run shares and the run checkout, whose compose files the shared
// services are started from; nil when nothing is shared.
func (r *runner) sharedEnv() []string {
	f := r.sharedNow()
	if f == nil {
		return nil
	}
	return []string{"WAVEGO_SHARED=" + strings.Join(f.Shared, ","), "WAVEGO_RUN_CHECKOUT=" + r.work}
}

// planShared takes over from the plan who may use the shared services; called again when the plan was reloaded.
func (r *runner) planShared() {
	f := r.sharedNow()
	if f == nil {
		return
	}
	uses := func(names []string, set bool) bool {
		in, _ := f.Uses(names)
		return !set || len(in) > 0 // without the services setting a session may start anything
	}
	may := map[core.PackageID]bool{}
	for _, id := range slices.Concat(r.batches...) {
		if uses(r.plan.ServicesFor(id)) {
			may[id] = true
		}
	}
	svc := r.integrationServices()
	var waits *graph.Graph
	if r.plan.Graph {
		waits, _ = r.graph()
	}
	r.shr.mu.Lock()
	defer r.shr.mu.Unlock()
	r.shr.may, r.shr.sessions, r.shr.waits = may, uses(svc.names, svc.set), waits
}

// overShared says that no session of these packages starts any more in this run.
func (r *runner) overShared(ids ...core.PackageID) {
	r.shr.mu.Lock()
	defer r.shr.mu.Unlock()
	if r.shr.over == nil {
		r.shr.over = map[core.PackageID]bool{}
	}
	for _, id := range ids {
		r.shr.over[id] = true
	}
}

// sharedWanted says whether a session that is still to end or to come may use the shared services: one of a package
// that is not merged, unless it or something it waits on will not run any more, or one in the run checkout.
func (r *runner) sharedWanted() bool {
	merged := map[core.PackageID]bool{}
	st := r.state()
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			merged[p.ID] = b.Status == core.BatchDone
		}
	}
	r.gr.mu.Lock()
	for id := range r.gr.merged {
		merged[id] = true
	}
	r.gr.mu.Unlock()
	r.shr.mu.Lock()
	defer r.shr.mu.Unlock()
	if r.shr.file == nil || r.shr.sessions {
		return true // without the file it is not known who uses them
	}
	over := func(id core.PackageID) bool { return r.shr.over[id] }
	for id := range r.shr.may {
		if merged[id] || over(id) || r.shr.waits != nil && slices.ContainsFunc(r.shr.waits.Ancestors(id), over) {
			continue
		}
		return true
	}
	return false
}

// lookShared is the watch's look at the shared services: they are taken down, with their volumes, once nobody that is
// left may use them. A package that a reloaded plan adds later starts them again.
func (r *runner) lookShared() {
	if !sharedLeft(r.run) || r.sharedWanted() {
		return
	}
	unlock, err := lockFile(r.d.Clock, r.sharedPath(sharedLockFile), 0)
	defer unlock()
	if err != nil {
		return // the next look tries again
	}
	r.downShared(sharedWhyUnused)
}

func (r *runner) sharedPath(name string) string { return filepath.Join(r.run.Dir(), sharedDir, name) }

// endShared removes the shared services at the end of the run, however it ends, and gives their lease back.
func (r *runner) endShared() {
	if !sharedLeft(r.run) {
		r.releaseShared() // a request whose check ended before it wrote the state
		return
	}
	unlock, err := lockFile(r.d.Clock, r.sharedPath(sharedLockFile), sharedLockWait)
	defer unlock()
	if err != nil {
		r.log.Warn("the lock of the shared services is not free", "err", err)
	}
	r.downShared(sharedWhyEnded)
	r.releaseShared()
}

// downShared removes the compose project and gives the lease back. When that fails both stay, for the next try. The
// caller has the lock.
func (r *runner) downShared(why string) {
	st, start := readShared(r.run), r.d.Clock.Now()
	lease := r.sharedLeases()
	if err := removeShared(r.d.Docker, r.run, r.shr.prefix, r.root); err != nil {
		r.log.Warn("remove the shared services failed", "err", err)
		r.shr.mu.Lock()
		first := !r.shr.warned
		r.shr.warned = true
		r.shr.mu.Unlock()
		if first {
			r.warn(0, "", fmt.Sprintf("removing the shared services (compose project %s) failed: %v", r.sharedProject(), err))
		}
		return
	}
	if st.State == core.SharedUp {
		d := core.SharedData{State: core.SharedStopped, Project: r.sharedProject(), Why: why,
			TookMS: r.d.Clock.Since(start).Milliseconds()}
		if f := r.sharedNow(); f != nil {
			d.Services = f.Shared
		}
		r.emitData(core.EvShared, 0, "", d)
		r.say("the shared services are stopped and removed: %s", why)
	}
	r.releaseLeases(lease)
}

// sharedLease says whether l is the lease of this run's shared services, by its name or by the state its check wrote.
func (r *runner) sharedLease(l core.Lease) bool {
	return r.ownContainers(l) && (l.Pkg == queue.SharedPkg || l.ID == readShared(r.run).Lease)
}

func (r *runner) sharedLeases() []core.Lease {
	if _, ok := queue.ContainersOf(r.d.Queue); !ok {
		return nil
	}
	all, err := r.d.Queue.Snapshot()
	if err != nil {
		r.log.Warn("read the lease of the shared services failed", "err", err)
		return nil
	}
	return slices.DeleteFunc(all, func(l core.Lease) bool { return !r.sharedLease(l) })
}

func (r *runner) releaseShared() { r.releaseLeases(r.sharedLeases()) }

func (r *runner) releaseLeases(ls []core.Lease) {
	for _, l := range ls {
		if err := r.d.Queue.Release(l.ID, 0); err != nil {
			r.log.Warn("release the lease of the shared services failed", "lease", l.ID, "err", err)
		}
	}
}

// dropShared removes what package id, whose sessions are over, had in the shared services. dir is the folder of its
// note, wt its worktree, where the command runs. One that fails leaves its part until the services go.
func (r *runner) dropShared(n int, id core.PackageID, dir, wt string) {
	note := filepath.Join(dir, sharedNoteFile)
	b, err := os.ReadFile(note)
	if err != nil {
		return
	}
	var part struct {
		Start string `json:"start"`
	}
	_ = json.Unmarshal(b, &part) // a damaged note is a part of this start
	unlock, err := lockFile(r.d.Clock, r.sharedPath(sharedLockFile), sharedLockWait)
	defer unlock()
	if err != nil {
		r.log.Warn("the lock of the shared services is not free", "err", err)
	}
	defer os.Remove(note)
	f, err := r.sharedFile(wt)
	if err != nil || f == nil {
		f = r.sharedNow() // the package broke or removed its own
	}
	st := readShared(r.run)
	if f == nil || f.Drop == "" || st.State != core.SharedUp {
		return
	}
	if part.Start != "" && part.Start != st.Start {
		return // made on an earlier start of the services, and gone with it
	}
	d := core.SharedData{State: core.SharedDropped, Project: r.sharedProject(), Package: id}
	start := time.Now()
	if err := r.runDrop(f, shared.Name(r.plan.Prefix, id), dir, wt); err != nil {
		d.State, d.Why = core.SharedFailed, "drop: "+err.Error()
		r.say("%s: removing its part of the shared services failed: %s", id, oneLine(err.Error()))
	}
	d.TookMS = time.Since(start).Milliseconds()
	r.emitData(core.EvShared, n, id, d)
}

// errNotShared marks an env line with a port of a service that this run does not share.
var errNotShared = errors.New("not shared in this run")

// dropVars is the variables of f's env lines for name. f may be a package's own file, which may name more services
// than the run shares: such a line is left out, as the package's checks leave it out.
func (r *runner) dropVars(f *shared.File, name string) ([]string, error) {
	in := f.Shared
	if now := r.sharedNow(); now != nil {
		in = now.Shared
	}
	port := func(service string, port int) (int, error) {
		if !slices.Contains(in, service) {
			return 0, errNotShared
		}
		if r.d.Docker == nil {
			return 0, errors.New("no Docker")
		}
		return r.d.Docker.Port(r.sharedProject(), service, port)
	}
	var out []string
	for _, line := range f.Env {
		v, err := (&shared.File{Env: []string{line}}).Vars(name, port)
		if errors.Is(err, errNotShared) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v...)
	}
	return out, nil
}

// runDrop runs the drop command for name in wt with the file's variables. It does not end with the run's context: a
// stopped run drops too.
func (r *runner) runDrop(f *shared.File, name, dir, wt string) error {
	vars, err := r.dropVars(f, name)
	if err != nil {
		return err
	}
	// The command is the package's: like its session it gets a copy of the owner's settings, in dir.
	own, err := session.ConfigEnv(dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dropWait)
	defer cancel()
	// Not through core.Runner: the variables may hold secrets, which have no place in a command line.
	cmd := exec.CommandContext(ctx, "sh", "-c", f.Command(f.Drop, name))
	cmd.Dir, cmd.Env = wt, append(append(os.Environ(), vars...), own)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second // something it started may hold its output open
	err = cmd.Run()
	switch {
	case err == nil || errors.Is(err, exec.ErrWaitDelay):
		return nil
	case ctx.Err() != nil:
		err = fmt.Errorf("not over after %s", dropWait)
	}
	if last := strings.TrimSpace(string(lastLines(out.Bytes(), dropTail))); last != "" {
		err = fmt.Errorf("%w\n%s", err, last)
	}
	return err
}

// sharedLeft says whether run may have shared services up: a check wrote their state and nobody removed them.
func sharedLeft(run core.Run) bool {
	_, err := os.Stat(filepath.Join(run.Dir(), sharedDir, sharedStateFile))
	return err == nil
}

// readShared reads the state of run's shared services; none when it is missing or damaged.
func readShared(run core.Run) sharedState {
	var st sharedState
	b, err := os.ReadFile(filepath.Join(run.Dir(), sharedDir, sharedStateFile))
	if err != nil || json.Unmarshal(b, &st) != nil {
		return sharedState{}
	}
	return st
}

// removeShared removes the compose project of run's shared services with its volumes, and then what the run folder
// says of it: the next check that needs the services starts them and makes its database. root is the main checkout,
// whose own project is never removed.
func removeShared(d core.Docker, run core.Run, prefix, root string) error {
	if d == nil || !d.Available() {
		return errors.New("Docker does not answer")
	}
	if err := shared.RemoveServer(d, projectOf(run.Dir()), prefix, root, root); err != nil {
		return err
	}
	return forgetShared(run)
}

// forgetShared removes the state of run's shared services and its packages' notes.
func forgetShared(run core.Run) error {
	notes := []string{}
	for _, dir := range []string{"packages/*", "batches/*", "batches/*/joins/*"} {
		found, _ := filepath.Glob(filepath.Join(run.Dir(), filepath.FromSlash(dir), sharedNoteFile))
		notes = append(notes, found...)
	}
	var errs []error
	// The state goes last: while it is there, a later try does all of this again.
	for _, f := range append(notes, filepath.Join(run.Dir(), sharedDir, sharedStateFile)) {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// sweepOwnShared removes the shared services an earlier supervisor of this run, or an earlier run of the same plan,
// left up: they have the compose project this run uses. No other run of the plan is alive when a run starts.
func (r *runner) sweepOwnShared() {
	runs := []core.Run{r.run}
	sums, err := r.d.Store.Runs(core.RunFilter{Repo: r.root, Prefix: r.plan.Prefix})
	if err != nil {
		r.log.Warn("list the earlier runs of the plan failed", "err", err)
	}
	for _, s := range sums {
		if s.ID == r.id || s.Prefix != r.plan.Prefix {
			continue
		}
		if run, err := r.d.Store.OpenRun(s.ID); err == nil {
			runs = append(runs, run)
		}
	}
	for _, run := range runs {
		if !sharedLeft(run) {
			continue
		}
		if err := removeShared(r.d.Docker, run, r.plan.Prefix, r.root); err != nil {
			r.warn(0, "", fmt.Sprintf("removing the shared services that run %s left up (compose project %s) failed: %v",
				run.ID(), r.sharedProject(), err))
			continue
		}
		r.say("removed the shared services that run %s left up", run.ID())
	}
}

// rollbackShared removes what a run that is rolled back left up; its supervisor is not alive.
func rollbackShared(d Deps, run core.Run, prefix, root string) {
	if !sharedLeft(run) {
		return
	}
	if err := removeShared(d.Docker, run, prefix, root); err != nil {
		fmt.Fprintf(d.Out, "warning: the shared services of run %s were not removed: %v\n", run.ID(), err)
		return
	}
	fmt.Fprintf(d.Out, "removed the shared services that run %s left up\n", run.ID())
}

// SweepShared removes the shared services that runs whose supervisor is dead left up, for `wavego gc`, and returns
// those runs. While another run of the same plan is alive its services have the same compose project, so nothing is
// removed then. With dryRun it only finds them.
func SweepShared(st core.Store, d core.Docker, dryRun bool) ([]string, error) {
	sums, err := st.Runs(core.RunFilter{})
	if err != nil {
		return nil, err
	}
	type key struct{ project, prefix string }
	runs := map[key][]core.Run{}
	left := map[key]bool{}
	repo := map[key]string{}
	var order []key
	for _, s := range sums {
		run, err := st.OpenRun(s.ID)
		if err != nil {
			continue // its folder is gone
		}
		k := key{projectOf(run.Dir()), s.Prefix}
		runs[k] = append(runs[k], run)
		repo[k] = s.Repo
		if sharedLeft(run) && !left[k] {
			left[k] = true
			order = append(order, k)
		}
	}
	var out []string
	var errs []error
	for _, k := range order {
		if slices.ContainsFunc(runs[k], func(run core.Run) bool { on, _ := runAlive(run); return on }) {
			continue
		}
		for _, run := range runs[k] {
			if !sharedLeft(run) {
				continue
			}
			if !dryRun {
				if err := removeShared(d, run, k.prefix, repo[k]); err != nil {
					errs = append(errs, fmt.Errorf("the shared services of run %s: %w", run.ID(), err))
					continue
				}
			}
			out = append(out, run.ID())
		}
	}
	return out, errors.Join(errs...)
}
