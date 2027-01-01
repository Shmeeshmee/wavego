package sched

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/check"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// The supervisor's timings.
var (
	termGrace    = session.TermGrace // SIGTERM to SIGKILL (SPEC §7)
	admitPoll    = 2 * time.Second   // how often a queued lease asks again (SPEC §8)
	samplePeriod = 5 * time.Second   // how often a session's memory is measured (SPEC §8)
	firstSample  = time.Second       // the first periodic sample after the start (v1.3 SPEC §3)
)

// evFn emits an event of a package or integration.
type evFn func(typ string, data any)

// scoped returns an emitter for batch n and package pkg under span.
func (r *runner) scoped(n int, pkg core.PackageID, span string) evFn {
	return func(typ string, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg, e.Span = n, pkg, span
		r.emit(e)
	}
}

// services is what a package or an integration may start with Docker (v1.4 SPEC §6).
type services struct {
	names []string // nil: anything (a plan without the setting)
	set   bool     // the plan uses the setting
	class string   // the memory class of its sessions' leases
	stack string   // the class of its containers: class, unless they have leases of their own (v2.34)
}

// pkgServices returns what package id may start.
func (r *runner) pkgServices(id core.PackageID) services {
	names, set := r.plan.ServicesFor(id)
	return r.servicesOf(names, set)
}

// integrationServices returns what an integration session may start.
func (r *runner) integrationServices() services {
	names, set := plan.IntegrationServices(r.plan)
	return r.servicesOf(names, set)
}

// acquire queues a session in the machine-wide queue and waits until it is admitted. ok false: drained
// (nothing to record) when reason is empty, else the reason it can never run. A package passes its brief so
// that pkg.queued records the brief's sizes (v1.7), and its turn budget tb (v2.20); an integration passes nil
// and a zero budget.
func (r *runner) acquire(ev evFn, pkg core.PackageID, kind string, svc services, b *brief.Output, tb budget.Budget) (lease string, est int64, ok bool, reason string) {
	// A cap raised for this package raises its estimate with it, so the queue finds the room first.
	est = max(r.d.Queue.Estimate(r.project, kind, svc.class, r.plan.MemEstimate), r.o.MemCaps[pkg]/3*2)
	req := core.LeaseRequest{RunID: r.id, Project: r.project, Pkg: pkg, Kind: kind, Estimate: est, RunMax: r.runMax(),
		Force: r.o.Force, Class: svc.class, Score: r.leaseScore(pkg, kind)}
	lease, err := r.d.Queue.Enqueue(req)
	if err != nil {
		return "", est, false, fmt.Sprintf("the queue refused the session: %v", err)
	}
	q := core.PkgQueuedData{Lease: lease, Estimate: est}
	if b != nil {
		q.BriefBytes, q.BriefInlinedBytes = b.Bytes, b.BytesWithInlined
		q.Inlined, q.Outlined = b.Inlined, b.Outlined
	}
	if tb.Turns > 0 {
		q.TurnBudget, q.TurnBudgetSource = tb.Turns, tb.Source
	}
	if svc.set {
		q.Class, q.Services = svc.class, svc.names
	}
	ev(core.EvPkgQueued, q)
	start := r.d.Clock.Now()
	for {
		// While the queue is paused for a rate limit no lease is admitted (v1.2 SPEC §3).
		// After a pressure stop nothing starts until memory is back above the reserve (v1.3 SPEC §3).
		if !r.waitPause() || !r.waitMemory() {
			_ = r.d.Queue.Release(lease, 0)
			return "", est, false, ""
		}
		// A changed config file applies from this decision on (v1.5 SPEC §7).
		r.reloadSettings()
		admitted, why, err := r.d.Queue.TryAdmit(lease)
		if err != nil {
			_ = r.d.Queue.Release(lease, 0)
			return "", est, false, fmt.Sprintf("the queue failed: %v", err)
		}
		if admitted {
			ev(core.EvPkgAdmitted, core.PkgAdmittedData{WaitedMS: r.d.Clock.Since(start).Milliseconds()})
			// Answer files are also looked for at each admission (v2.12 SPEC Q3); the continuations start in
			// their own goroutines.
			r.pollAnswers()
			return lease, est, true, ""
		}
		if strings.Contains(why, "never") {
			_ = r.d.Queue.Release(lease, 0)
			return "", est, false, why
		}
		select {
		case <-r.drainCh:
			_ = r.d.Queue.Release(lease, 0)
			return "", est, false, ""
		case <-r.d.Clock.After(admitPoll):
		}
	}
}

// sessionRun is one session to start and watch.
type sessionRun struct {
	n          int
	pkg        core.PackageID
	span       string
	spec       core.SessionSpec
	lease      string
	est        int64
	dockerDir  string // the worktree whose containers count; "" for an integration
	dir        string // the package or batch folder
	briefBytes int
	// watch, when set, runs beside the session until done is closed: the wrap-up watch (v2.20 SPEC B2).
	watch func(s core.Session, done <-chan struct{})
}

// sessionEnd is how a session ended.
type sessionEnd struct {
	res      core.SessionResult
	stopped  bool   // stopped by the second interrupt
	pressure bool   // stopped by the pressure guard
	capped   bool   // it ran in a scope with a memory cap
	startErr string // set: the session never started
}

// runSession starts a session, samples its memory, waits for it and releases its lease.
func (r *runner) runSession(sr sessionRun) sessionEnd { return r.startSession(sr)() }

// startSession starts a session and returns the function that waits for its end.
func (r *runner) startSession(sr sessionRun) func() sessionEnd {
	mem := r.mem()
	sr.spec.RequireCap = r.o.RequireCap || mem.RequireCap
	var (
		lmu      sync.Mutex
		l        *live
		sm       *sampler
		capped   bool
		measured string
	)
	emit := func(e core.Event) {
		e.Batch, e.Pkg, e.Parent = sr.n, sr.pkg, sr.span
		uncappedWhy := "" // set when this event starts an uncapped session and memory.cap is true
		switch e.Type {
		case core.EvSessionStarted:
			var d core.SessionStartedData
			if e.Decode(&d) == nil {
				d.BriefBytes = sr.briefBytes
				// Every start says whether it is capped and how it is measured (v1.3 G3), even when the
				// launcher left it out.
				if d.Measured == "" {
					d.Capped = d.Scope != ""
					d.Measured = core.MeasuredTree
					if d.Capped {
						d.Measured = core.MeasuredCgroup
					}
				}
				lmu.Lock()
				capped, measured = d.Capped, d.Measured
				lmu.Unlock()
				if !d.Capped && mem.Cap {
					uncappedWhy = d.UncappedWhy
					if uncappedWhy == "" {
						uncappedWhy = "no systemd user scope could be made for it"
					}
				}
				e = withData(e, d)
			}
		case core.EvMemKill:
			lmu.Lock()
			m := sm
			lmu.Unlock()
			var d core.MemKillData
			if m != nil && e.Decode(&d) == nil {
				d.SampleAgeMS, d.SampleBytes = m.lastSample()
				e = withData(e, d)
			}
		case core.EvSessionExited:
			lmu.Lock()
			lv := l
			lmu.Unlock()
			if lv != nil && r.stoppedByGuard(lv) {
				var d core.SessionExitedData
				if e.Decode(&d) == nil {
					d.Pressure = true
					e = withData(e, d)
				}
			}
		}
		r.emit(e)
		if uncappedWhy != "" {
			// One per run, with the reason session.started gives (v1.3 SPEC §3).
			r.warnOnce(&r.warnedUncapped, sr.n, sr.pkg, fmt.Sprintf("%s runs without a memory cap although memory.cap is true: "+
				"%s (see `wavego doctor`); its memory is measured from its process tree", sr.pkg, uncappedWhy))
		}
	}
	r.addHome(sr)
	s, err := r.d.Launcher.Start(r.ctx, sr.spec, emit)
	if err != nil {
		_ = r.d.Queue.Release(sr.lease, 0)
		return func() sessionEnd { return sessionEnd{startErr: err.Error()} }
	}
	lmu.Lock()
	if measured == "" {
		capped, measured = s.Scope() != "", core.MeasuredTree
		if capped {
			measured = core.MeasuredCgroup
		}
	}
	sm = &sampler{r: r, scope: s.Scope(), pid: s.PID(), tree: measured == core.MeasuredTree, sr: sr}
	lmu.Unlock()
	reg := r.register(s, sr.n, sr.pkg, sm)
	lmu.Lock()
	l = reg
	lmu.Unlock()
	// A sample at once, so that even the shortest session has a peak; the next one second after the start
	// (v1.3 SPEC §3), then every samplePeriod. Each periodic sample runs the pressure guard.
	sm.sample()
	done := make(chan struct{})
	go func() {
		wait := firstSample
		for {
			select {
			case <-done:
				return
			case <-r.d.Clock.After(wait):
				r.reloadSettings() // a changed floor applies from this sample on (v1.5 SPEC §7)
				sm.sample()
				r.checkPressure()
			}
			wait = samplePeriod
		}
	}()
	if sr.watch != nil {
		go sr.watch(s, done)
	}
	return func() sessionEnd {
		res := s.Wait()
		close(done)
		r.leaveStacks(sr.pkg)
		sm.sample()
		stopped, pressure := r.unregister(reg)
		cg, dk := sm.peaks()
		capHit := res.CapKills > 0
		if capHit {
			cg = max(cg, sr.spec.MemMax) // the samples can miss it, the kernel does not
		}
		peak := cg + dk
		if peak > 0 {
			r.emitData(core.EvMemPeak, sr.n, sr.pkg, core.MemPeakData{CgroupBytes: cg, DockerBytes: dk, Estimate: sr.est, CapHit: capHit})
		} else {
			// A peak of zero is never recorded and never learned from (v1.3 G1).
			r.warnOnce(&r.warnedNoPeak, sr.n, sr.pkg, fmt.Sprintf("the memory of %s could not be measured; no peak is recorded for it", sr.pkg))
		}
		if capHit {
			peak = 0 // what it would have used is not known, and a runaway must not raise later estimates
		}
		_ = r.d.Queue.Release(sr.lease, peak)
		if b, err := json.MarshalIndent(res, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(sr.dir, "result.json"), b, 0o644)
		}
		r.checkBudget()
		return sessionEnd{res: res, stopped: stopped, pressure: pressure, capped: s.Scope() != ""}
	}
}

// stoppedByGuard reports whether the pressure guard (and not the second interrupt) stopped l.
func (r *runner) stoppedByGuard(l *live) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return l.pressure && !l.stopped
}

// warnOnce gives a warning the first time only; flag is one of the runner's once-per-run flags.
func (r *runner) warnOnce(flag *bool, n int, pkg core.PackageID, text string) {
	r.mu.Lock()
	given := *flag
	*flag = true
	r.mu.Unlock()
	if !given {
		r.warn(n, pkg, text)
	}
}

// sampler measures one session's memory and keeps the peaks.
type sampler struct {
	r     *runner
	scope string
	pid   int
	tree  bool // measured from the process tree: the session has no scope
	sr    sessionRun

	mu         sync.Mutex
	cg, dk     int64
	cgroupPeak int64
	last       int64     // the latest sample, cgroup or tree plus Docker
	seenAt     time.Time // when the cgroup or tree last had memory, and how much
	seen       int64
}

// lastSample returns how old the last sample of the running session is, and what it read; 0 without one.
func (m *sampler) lastSample() (ageMS, bytes int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seenAt.IsZero() {
		return 0, 0
	}
	return m.r.d.Clock.Since(m.seenAt).Milliseconds(), m.seen
}

// sample measures once, tells the queue, and appends the sample to mem.jsonl.
func (m *sampler) sample() {
	c, cp, d := m.r.measure(m.scope, m.pid, m.tree, m.sr.dockerDir)
	m.mu.Lock()
	m.cg, m.dk, m.cgroupPeak = max(m.cg, c), max(m.dk, d), max(m.cgroupPeak, cp)
	m.last = c + d
	if c > 0 {
		m.seenAt, m.seen = m.r.d.Clock.Now(), c
	}
	m.mu.Unlock()
	if m.sr.lease != "" {
		_ = m.r.d.Queue.Used(m.sr.lease, c+d)
	}
	appendJSON(filepath.Join(m.sr.dir, "mem.jsonl"), map[string]any{"ts": m.r.d.Clock.Now().UTC(), "cgroup_bytes": c, "docker_bytes": d})
}

// current returns the latest sample.
func (m *sampler) current() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last
}

// peaks returns the cgroup (or process tree) peak and the Docker peak.
func (m *sampler) peaks() (cgroup, docker int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return max(m.cg, m.cgroupPeak), m.dk
}

// measure returns a session's memory, its cgroup peak and its worktree's Docker memory. A capped session is
// measured by its cgroup; one without a scope (tree) by the resident memory of its process tree.
func (r *runner) measure(scope string, pid int, tree bool, dockerDir string) (cg, cgPeak, dk int64) {
	switch {
	case r.d.Mem == nil:
	case tree:
		if pid > 0 {
			cg, _ = r.d.Mem.Tree(pid)
		}
	case scope != "":
		cg, cgPeak, _ = r.d.Mem.Cgroup(scope)
	}
	if dockerDir != "" && r.d.Docker != nil && r.d.Docker.Available() {
		dk = r.d.Docker.Bytes(dockerDir, r.root)
	}
	return cg, cgPeak, dk
}

func withData(e core.Event, data any) core.Event {
	n := core.NewEvent(e.Type, data)
	e.Data = n.Data
	return e
}

func appendJSON(path string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	_ = f.Close()
}

// sessionFailure says why a session that ended is failed or interrupted; empty verdict: it ended well.
func sessionFailure(end sessionEnd) (verdict, stage, reason string) {
	res := end.res
	switch {
	case end.startErr != "":
		return core.VerdictFailed, core.StageSession, "the session did not start: " + end.startErr
	case end.stopped:
		return core.VerdictInterrupted, core.StageSession, "stopped by the second interrupt"
	case end.pressure:
		return core.VerdictFailed, core.StageOOM, "stopped by the memory pressure guard"
	case res.Timeout == "stall" || res.Timeout == "ceiling":
		stage, why := core.StageStalled, "timeout: "+res.Timeout
		if res.Timeout == "ceiling" {
			stage = core.StageCeiling
		}
		if res.Error != "" {
			why = oneLine(res.Error)
		}
		return core.VerdictFailed, stage, why
	case res.Timeout != "":
		return core.VerdictFailed, core.StageTimeout, "timeout: " + res.Timeout
	case res.OOM && res.Error == "":
		return core.VerdictFailed, core.StageOOM, "killed by the memory cap"
	case res.OOM || res.KillCause == core.KillMachine || res.KillCause == core.KillOomd:
		return core.VerdictFailed, core.StageOOM, oneLine(res.Error)
	case res.KillCause != "":
		return core.VerdictFailed, core.StageSession, "the session was " + oneLine(res.Error)
	case res.Signal != "":
		return core.VerdictFailed, core.StageSession, "the session was killed by " + res.Signal
	case res.Exit != 0:
		why := fmt.Sprintf("the session exited with status %d", res.Exit)
		if res.Error != "" {
			why += ": " + oneLine(res.Error)
		}
		return core.VerdictFailed, core.StageSession, why
	case res.Error != "":
		return core.VerdictFailed, core.StageSession, "the session ended with an error: " + oneLine(res.Error)
	}
	return "", "", ""
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// startPackage takes a package from the queue to its started session (SPEC §5.3) and returns the function
// that waits for the session and decides the verdict; nil when the package ended before a session started. A
// package of a graph run starts from the feature branch as it is then, and that commit, not baseHead, is its base;
// its brief carries the notes of everything it waits on (v2.33 SPEC G2).
func (r *runner) startPackage(n int, id core.PackageID, m mode, baseHead string) func() {
	span := newSpan()
	ev := r.scoped(n, id, span)
	if m.queued != nil {
		emit := ev
		ev = func(typ string, data any) {
			emit(typ, data)
			if typ == core.EvPkgQueued {
				m.queued.tell()
			}
		}
	}
	svc := r.pkgServices(id)

	// The brief is built before the package is queued so that pkg.queued carries its sizes (v1.7). The
	// worktree's path is known before the worktree exists; until it does, the inlined reads come from the
	// main checkout, which is what a new worktree starts from. In a graph run it is built again from the worktree.
	wt := r.d.Repo.WorktreePath(r.plan.Prefix, id)
	branch := r.d.Repo.WorktreeBranch(r.plan.Prefix, id)
	dir := r.run.PkgDir(id)
	report := filepath.Join(dir, "report.md")
	pk, _ := r.plan.Package(id)
	notes := ""
	if f := r.o.Notes[id]; f != "" {
		notes = f
		if !filepath.IsAbs(notes) {
			notes = filepath.Join(r.root, notes)
		}
	}
	// The last batch gets the wiring: notes of the batches before it (v1.9 SPEC §4).
	var carried []string
	if r.plan.Graph {
		carried = r.graphWiring(id)
	} else if n == len(r.batches) {
		carried = r.state().Carried
	}
	in := brief.PackageInput{Plan: r.plan, Pkg: pk, RepoRoot: r.root, Worktree: wt,
		Branch: branch, ReportPath: report, BriefPath: filepath.Join(dir, "brief.md"), NotesFile: notes,
		Resume: resumeReason(m), Continue: m.cont, InlineFile: r.d.Cfg.Run.InlineFile, InlineTotal: r.d.Cfg.Run.InlineTotal,
		Source: r.src, PlanDir: r.briefPlanDir(r.run.Dir()), Carried: carried, NoProgress: r.stored(),
		NoteFromOwner: r.resumeNote(), SessionContainers: r.cfg().Containers.Mode == modeSession, Shared: r.sharedNow()}
	out, briefErr := packageBrief(in)

	tb := r.turnBudget(pk, out)
	lease, est, ok, why := r.acquire(ev, id, core.KindPackage, svc, &out, tb)
	if !ok {
		if why != "" {
			r.finalize(ev, n, id, "", core.VerdictFailed, core.StageQueue, why, "")
		}
		return nil
	}
	release := func() { _ = r.d.Queue.Release(lease, 0) }
	from, hadBranch, err := r.feature, false, error(nil)
	if r.plan.Graph {
		// The last checked commit, not the branch: a merge round may be at work on that.
		hadBranch = r.d.Repo.BranchExists(branch)
		from, err = r.checkedHead()
	}
	created := false
	if err == nil {
		wt, created, err = r.d.Repo.EnsureWorktree(r.plan.Prefix, id, from)
	}
	if err != nil {
		release()
		r.finalize(ev, n, id, "", core.VerdictFailed, core.StageWorktree, err.Error(), "")
		return nil
	}
	made := core.PkgWorktreeData{Path: wt, Branch: branch, Created: created}
	if r.plan.Graph {
		baseHead = from
		if !created || hadBranch { // the work of an earlier session goes on from its own base
			baseHead = r.graphBase(id, from)
		}
		made.Base = baseHead
		// What the package waited on is merged, and the main checkout does not have it: the brief is built again from
		// the worktree, so that the files put into it are those the session works on.
		if out, briefErr = packageBrief(in); briefErr == nil {
			made.Brief = &core.BriefData{Bytes: out.Bytes, InlinedBytes: out.BytesWithInlined, Inlined: out.Inlined, Outlined: out.Outlined}
		}
	}
	ev(core.EvPkgWorktree, made)

	if _, err := os.Stat(report); err == nil {
		_ = os.Rename(report, filepath.Join(dir, "report.previous.md"))
	}
	err = briefErr
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "brief.md"), []byte(out.Brief), 0o644)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "prompt.txt"), []byte(out.Prompt), 0o644)
	}
	if err != nil {
		release()
		r.finalize(ev, n, id, wt, core.VerdictFailed, core.StageSession, "cannot write the brief: "+err.Error(), "")
		return nil
	}
	r.checkBrief(n, id, out)
	set := r.plan.ResolveFrom(id, r.below(config.UsePackage))
	spec := core.SessionSpec{
		Kind: core.KindPackage, Name: "wavego-" + r.plan.Prefix + "-" + string(id), Dir: wt, Prompt: out.Prompt,
		Settings: set.Settings, ModelFrom: set.ModelFrom, EffortFrom: set.EffortFrom,
		AddDirs: r.addDirs(dir), StrictMCP: r.strictMCP(),
		Env: slices.Concat([]string{"WAVEGO_RUN_ID=" + r.id, "WAVEGO_PKG=" + string(id), "WAVEGO_PKG_DIR=" + dir,
			"WAVEGO_REPORT=" + report, "WAVEGO_PLAN_DIR=" + r.planCopy()}, r.stackEnv(svc), session.CheckMemEnv(r.plan.CheckMem)),
		StreamPath: filepath.Join(dir, "stream.jsonl"), StderrPath: filepath.Join(dir, "stderr.log"),
		Timeout: r.timeout(), IdleTimeout: r.idleTimeout(),
		Scope: scopeName(r.id, string(id)),
	}
	if r.mem().Cap {
		spec.MemMax = max(session.CapFor(est), r.o.MemCaps[id])
	}
	if m.resumeID != "" {
		spec.ResumeID = m.resumeID
		if m.answer != "" {
			spec.Prompt = m.answer
		}
		spec = r.keepModel(spec, n, id)
	} else {
		spec.SessionID = newUUID()
	}
	r.say("%s: session started in %s", id, wt)
	// A bare package starts no container, or has them counted apart (v2.34 SPEC C4): its Docker memory is not
	// sampled with its session (v1.4 SPEC §6).
	dockerDir := wt
	if svc.class == core.ClassBare {
		dockerDir = ""
	}
	wrap := r.wrapUpWith(func() budget.Budget { return tb })
	watch := wrap.watcher(r, ev, id)
	wait := r.startSession(sessionRun{n: n, pkg: id, span: span, spec: spec, lease: lease, est: est, dockerDir: dockerDir,
		dir: dir, briefBytes: len(out.Brief), watch: watch})
	return func() {
		defer r.endStacks(id, span, nil) // for the ways out that do not finalize, such as a drain
		end := wait()
		wrapped := wrap.ended()
		r.copyChecks(dir, n, id, span)
		// A session that stopped at a rate limit, or that the pressure guard stopped, is not finalized: it is
		// resumed, once after a rate limit, twice after a pressure stop.
		for {
			var note, after string
			switch {
			case limitedEnd(end):
				r.pause(n, id, end.res.ResetsAt)
				if r.rateLimited(n, id) > 1 {
					commit, _ := r.d.Repo.Head(branch)
					r.finalize(ev, n, id, wt, core.VerdictFailed, core.StageRateLimit, "rate limited again after resuming", commit)
					return
				}
				if !r.waitPause() {
					return // drained: the package stays queued and ends as interrupted with the run
				}
				note, after = RateLimitNote, "the rate limit"
			case pressureEnd(end):
				if k := r.pressured(n, id); k > core.MaxPressureRequeues {
					r.endStopped(ev, n, id, wt, branch, core.StageOOM, core.VerdictFailed, core.StageOOM,
						fmt.Sprintf("stopped by the memory pressure guard %d times", k))
					return
				}
				note, after = PressureNote, "a pressure stop"
			case wrapEnd(end, wrapped):
				// Past its turn budget: the same session goes on with the wrap-up prompt (v2.20 SPEC B2).
				note, after = budget.WrapUpPrompt, "passing its turn budget, to wrap up"
			}
			if note == "" {
				break
			}
			if wrap.active() {
				note = budget.WrapUpPrompt // a resume during the wrap-up keeps its prompt
			}
			lease, est, ok, why := r.acquire(ev, id, core.KindPackage, svc, &out, tb)
			if !ok {
				if why != "" {
					r.finalize(ev, n, id, wt, core.VerdictFailed, core.StageQueue, why, "")
				}
				return
			}
			spec = r.keepModel(resumeSpec(spec, sessionIDOf(end.res, spec), note), n, id)
			if r.mem().Cap {
				spec.MemMax = max(session.CapFor(est), r.o.MemCaps[id])
			}
			r.say("%s: resumed after %s (session %s)", id, after, spec.ResumeID)
			end = r.startSession(sessionRun{n: n, pkg: id, span: span, spec: spec, lease: lease, est: est,
				dockerDir: dockerDir, dir: dir, briefBytes: len(out.Brief), watch: watch})()
			wrapped = wrap.ended()
			r.copyChecks(dir, n, id, span)
		}
		r.checkServices(ev, id, wt, svc)
		text := r.collectReport(dir, wt, id, end.res.FinalText)
		if verdict, stage, reason := sessionFailure(end); verdict != "" {
			// The session's processes are gone: its work is checkpointed before anything stops its
			// containers (v2.5 SPEC §3).
			r.endStopped(ev, n, id, wt, branch, checkpointStage(end), verdict, stage, reason)
			return
		}
		r.verdict(ev, n, id, wt, baseHead, text, sessionIDOf(end.res, spec))
	}
}

// below is the model and the effort of a session for use where the plan names none: the project's setting,
// then the machine's (v2.30 SPEC S2).
func (r *runner) below(use config.Use) core.Sourced {
	repo := r.d.Repo.MainCheckout()
	if repo == "" {
		repo = r.root
	}
	c := r.d.Cfg.ChoiceFor(repo, use)
	return core.Sourced{Settings: core.Settings{Model: c.Model, Effort: c.Effort}, ModelFrom: c.ModelFrom, EffortFrom: c.EffortFrom}
}

// keepModel gives a spec that resumes a session the model and the effort that session ran on, and where they
// came from, whatever the plan and the settings say now (v2.30 SPEC S2). A session the run's state does not
// know keeps the spec's own.
func (r *runner) keepModel(spec core.SessionSpec, n int, id core.PackageID) core.SessionSpec {
	st := r.state()
	var ran *core.SessionState
	if core.IntegrationBatch(id) > 0 {
		if b := st.Batch(n); b != nil {
			ran = b.Integration
		}
	} else if j := st.Join(id); j != nil {
		ran = &j.Session
	} else if p := pkgIn(&st, n, id); p != nil {
		ran = &p.Session
	}
	if ran == nil || ran.SessionID == "" || ran.SessionID != spec.ResumeID {
		return spec
	}
	if ran.Model != "" {
		spec.Model, spec.ModelFrom = ran.Model, ran.ModelFrom
		// The context mark of the name asked for ("opus[1m]") stays, should the stream leave it out.
		if i := strings.Index(ran.Asked, "["); i > 0 && !strings.Contains(ran.Model, "[") {
			spec.Model += ran.Asked[i:]
		}
	}
	if ran.Effort != "" {
		spec.Effort, spec.EffortFrom = ran.Effort, ran.EffortFrom
	}
	return spec
}

// checkServices looks, after a package's session, at the compose services that ran in its worktree. Each one
// the plan did not allow gives one services.extra event, a warning in the report; the package is not failed
// for it (v1.4 SPEC §6).
func (r *runner) checkServices(ev evFn, id core.PackageID, wt string, svc services) {
	if !svc.set || wt == "" || r.d.Docker == nil || !r.d.Docker.Available() {
		return
	}
	allowed := map[string]bool{}
	for _, s := range svc.names {
		s, _ = core.OwnService(s)
		if s == core.ServicesAll {
			return
		}
		allowed[s] = true
	}
	ran, err := r.d.Docker.Services(wt, r.root)
	if err != nil {
		r.log.Warn("list the compose services of a worktree failed", "worktree", wt, "err", err)
	}
	var extra []string
	for _, s := range ran {
		if !allowed[s] {
			extra = append(extra, s)
		}
	}
	if len(extra) == 0 {
		return
	}
	ev(core.EvServicesExtra, core.ServicesExtraData{Services: extra})
	r.say("warning: %s started services the plan does not allow it: %s", id, strings.Join(extra, ", "))
}

// verdict decides done, left or question for a session that ended well, from git and the report; session is
// the id of the session that wrote it, kept for the answer of a package that asks (v2.12 SPEC Q2).
func (r *runner) verdict(ev evFn, n int, id core.PackageID, wt, baseHead, report, session string) {
	asks, questions, def := readQuestion(report)
	if asks && len(questions) > 0 {
		r.asked(n, id, core.PkgQuestionData{Questions: questions, Default: def, Session: session})
		return
	}
	v, err := r.d.Repo.Inspect(r.plan.Prefix, id, baseHead)
	if err != nil {
		r.finalize(ev, n, id, wt, core.VerdictLeft, core.StageVerify, err.Error(), "")
		return
	}
	if asks {
		// STATUS: question with no QUESTION: line: stopped, as a STATUS: stopped report is (v2.12 SPEC Q2).
		r.finalize(ev, n, id, wt, core.VerdictLeft, core.StageReport, askedWithoutQuestion, v.Commit)
		return
	}
	if !v.Ready {
		r.finalize(ev, n, id, wt, core.VerdictLeft, v.Stage, v.Reason, v.Commit)
		return
	}
	switch status := brief.Status(report); {
	case status != "done" && r.lastIsCheckpoint(id, v.Commit, baseHead):
		// A branch that ends at a checkpoint is accepted only with a report that says done (v2.5 SPEC §3).
		r.finalize(ev, n, id, wt, core.VerdictLeft, core.StageVerify,
			"the branch ends at a wavego checkpoint and the report does not say STATUS: done", v.Commit)
		return
	case strings.TrimSpace(report) == "":
		r.warn(n, id, fmt.Sprintf("%s left no report and no final message", id))
	case status == "stopped":
		r.finalize(ev, n, id, wt, core.VerdictLeft, core.StageReport, "the report says STATUS: stopped", v.Commit)
		return
	case status != "done":
		why := "the report has no STATUS: done line"
		if _, err := brief.ReadStatus(report); err != nil {
			why = err.Error()
		}
		r.finalize(ev, n, id, wt, core.VerdictLeft, core.StageReport, why, v.Commit)
		return
	}
	r.finalize(ev, n, id, wt, core.VerdictDone, "", "", v.Commit)
}

// finalizeOnly finalizes a package a resume found finished but not finalized; no session starts.
func (r *runner) finalizeOnly(n int, id core.PackageID, baseHead string) {
	ev := r.scoped(n, id, newSpan())
	dir := r.run.PkgDir(id)
	b, _ := os.ReadFile(filepath.Join(dir, "report.md"))
	session := ""
	st := r.state()
	if p := pkgIn(&st, n, id); p != nil {
		session = p.Session.SessionID
	}
	r.verdict(ev, n, id, r.d.Repo.WorktreePath(r.plan.Prefix, id), baseHead, string(b), session)
}

// finalize records the verdict and cleans up: a done package's worktree and compose projects are removed,
// any other package's containers are stopped and its worktree stays.
func (r *runner) finalize(ev evFn, n int, id core.PackageID, wt, verdict, stage, reason, commit string) {
	use := r.inlinedUse(id, wt)
	ev(core.EvPkgFinalized, core.PkgFinalizedData{Verdict: verdict, Stage: stage, Reason: reason, Commit: commit,
		InlinedUsed: use.Used, InlinedUnused: use.Unused})
	line := fmt.Sprintf("%s: %s", id, verdict)
	if reason != "" {
		line += " (" + reason + ")"
	}
	r.say("%s", line)
	if verdict != core.VerdictDone {
		defer r.overShared(id)
	}
	if wt == "" {
		return
	}
	r.dropShared(n, id, r.run.PkgDir(id), wt) // while its worktree is there
	docker := r.d.Docker != nil && r.d.Docker.Available()
	if verdict == core.VerdictDone {
		r.endStacks(id, "", func() {
			if !docker {
				return
			}
			if _, _, _, err := r.d.Docker.Remove(wt, r.root); err != nil {
				r.warn(n, id, fmt.Sprintf("removing the compose projects of %s failed: %v", wt, err))
			}
		})
		if err := r.d.Repo.RemoveWorktree(wt); err != nil {
			r.warn(n, id, err.Error())
		}
		return
	}
	r.endStacks(id, "", func() {
		if !docker {
			return
		}
		// The tails of the logs are saved first: the panel still has them when the containers are gone (J12).
		r.saveContainers(id, wt)
		if _, err := r.d.Docker.Stop(wt, r.root); err != nil {
			r.warn(n, id, fmt.Sprintf("stopping the containers of %s failed: %v", wt, err))
		}
	})
}

// copyChecks copies the lines `wavego check` wrote inside a session that ended into the run's events: check.finished
// and containers.
func (r *runner) copyChecks(dir string, n int, id core.PackageID, span string) {
	r.copyEvents(dir, n, id, span, true)
}

// copyEvents copies the lines not copied yet. While the session runs (last false) the whole lines are taken, and
// how far that went is kept in a file beside them, so that a resume copies none twice.
func (r *runner) copyEvents(dir string, n int, id core.PackageID, span string, last bool) {
	r.copyMu.Lock()
	defer r.copyMu.Unlock()
	path := filepath.Join(dir, "checks", check.EventsFile)
	mark := path + ".offset"
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	from := 0
	if s, err := os.ReadFile(mark); err == nil {
		if k, err := strconv.Atoi(strings.TrimSpace(string(s))); err == nil && k > 0 && k <= len(b) {
			from = k
		}
	}
	to := len(b)
	if !last {
		to = max(bytes.LastIndexByte(b, '\n')+1, from)
	}
	for _, line := range bytes.Split(b[from:to], []byte("\n")) {
		var e core.Event
		if json.Unmarshal(line, &e) != nil || e.Type == "" {
			continue
		}
		e.Seq, e.Batch, e.Pkg, e.Parent = 0, n, id, span
		r.emit(e)
	}
	switch {
	case last:
		_ = os.Rename(path, path+".copied")
		_ = os.Remove(mark)
	case to > from:
		if err := os.WriteFile(mark, []byte(strconv.Itoa(to)+"\n"), 0o644); err != nil {
			r.log.Warn("write how far the check events are copied failed", "err", err)
		}
	}
}

// collectReport returns the package's report: report.md, else a legacy report moved into the store, else the
// session's final message saved as the report (SPEC §5.3 point 5).
func (r *runner) collectReport(dir, wt string, id core.PackageID, final string) string {
	dst := filepath.Join(dir, "report.md")
	legacy := filepath.Join(".claude", "runs", r.plan.Prefix, string(id)+".report.md")
	for i, base := range []string{wt, r.root} {
		if base == "" {
			continue
		}
		src := filepath.Join(base, legacy)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		to := dst
		if _, err := os.Stat(dst); err == nil {
			to = filepath.Join(dir, []string{"report.worktree.md", "report.main.md"}[i])
		}
		if err := moveFile(src, to); err != nil {
			r.log.Warn("move a legacy report failed", "from", src, "err", err)
		}
	}
	if b, err := os.ReadFile(dst); err == nil {
		return string(b)
	}
	if strings.TrimSpace(final) != "" {
		_ = os.WriteFile(dst, []byte(final), 0o644)
		return final
	}
	return ""
}

// timeout is the timeout of a session that starts now: the flag's, the plan's, else the config file's as
// last loaded (v1.5 SPEC §7).
func (r *runner) timeout() time.Duration {
	if r.o.Timeout != 0 {
		return r.o.Timeout
	}
	if r.plan.Timeout != 0 {
		return r.plan.Timeout
	}
	t, _ := r.cfgTimeouts()
	return t
}

// idleTimeout is the idle timeout of a session that starts now, chosen as timeout chooses.
func (r *runner) idleTimeout() time.Duration {
	if r.o.IdleTimeout != 0 {
		return r.o.IdleTimeout
	}
	if r.plan.IdleTimeout != 0 {
		return r.plan.IdleTimeout
	}
	_, t := r.cfgTimeouts()
	return t
}

// scopeName is the systemd unit of a capped session.
func scopeName(runID, pkg string) string {
	clean := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			return c
		}
		return '_'
	}, runID+"-"+pkg)
	return "wavego-" + clean + ".scope"
}

// resumeReason is the reason the brief's resume section gives; a continued package has its own section.
func resumeReason(m mode) string {
	if m.cont != nil {
		return ""
	}
	return m.reason
}
