package land

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/check"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// The smallest local copy of sched's session handling, which sched does not export: the lease, the cap, the
// memory samples, the rate-limit pause and resume. The memory guard itself is the machine's (it closes a
// lease's Stopped); a land answers its stop as v2.0 SPEC §3 says (pressured).

// session writes the brief of one fix session, runs it through the queue and returns its report. failed has a
// verdict when the session did not end well. start is the worktree's HEAD before the session: a session the
// memory guard stopped is run again from there once (v2.0 SPEC §3).
func (x *pr) session(dec landrule.Decision, logs map[string]string, start string) (report string, failed result) {
	r := x.r
	dir := r.run.PkgDir(x.id)
	reportPath := filepath.Join(dir, "report.md")
	if _, err := os.Stat(reportPath); err == nil {
		_ = os.Rename(reportPath, filepath.Join(dir, fmt.Sprintf("report.round%d.md", x.rounds-1)))
	}
	briefPath := filepath.Join(dir, "brief.md")
	out, err := landBrief(brief.LandInput{PR: x.p, Decision: dec, Logs: logs, Worktree: x.wt,
		ReportPath: reportPath, BriefPath: briefPath, Round: x.rounds, Note: r.o.Note, CINote: x.ciNote()})
	if err == nil {
		err = os.WriteFile(briefPath, []byte(out.Brief), 0o644)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "prompt.txt"), []byte(out.Prompt), 0o644)
	}
	if err != nil {
		return "", result{verdict: core.VerdictFailed, stage: core.StageSession, reason: "cannot write the brief: " + err.Error()}
	}
	ch := r.d.Cfg.ChoiceFor(r.root, config.UseFix)
	spec := core.SessionSpec{
		Kind: core.KindPackage, Name: "wavego-land-" + string(x.id), Dir: x.wt, Prompt: out.Prompt,
		Settings: core.Settings{Model: ch.Model, Effort: ch.Effort}, ModelFrom: ch.ModelFrom, EffortFrom: ch.EffortFrom,
		AddDirs: []string{dir}, StrictMCP: r.d.Cfg.Run.MCP == "none",
		Env: []string{"WAVEGO_RUN_ID=" + r.id, "WAVEGO_PKG=" + string(x.id), "WAVEGO_PKG_DIR=" + dir,
			"WAVEGO_REPORT=" + reportPath},
		StreamPath: filepath.Join(dir, "stream.jsonl"), StderrPath: filepath.Join(dir, "stderr.log"),
		Timeout: r.d.Cfg.Run.Timeout, IdleTimeout: r.d.Cfg.Run.StallTimeout,
		Scope:      scopeName(r.id, string(x.id)),
		RequireCap: r.d.Cfg.Memory.RequireCap,
		SessionID:  newUUID(),
	}
	limited := 0
	for {
		h, ok, why := x.acquire()
		if !ok {
			if why == "" {
				return "", x.interrupted()
			}
			return "", result{verdict: core.VerdictFailed, stage: core.StageQueue, reason: why}
		}
		if r.d.Cfg.Memory.Cap {
			spec.MemMax = session.CapFor(h.est)
		}
		r.say("#%d: fix session %d started in %s", x.p.Number, x.rounds, x.wt)
		res, stopped, pressed, startErr := x.start(spec, h, dir, len(out.Brief))
		x.copyChecks(dir)
		if pressed && !stopped && startErr == "" {
			if again, stop := x.pressured("fix session", start); stop != nil {
				return "", *stop
			} else if !again {
				return "", x.interrupted()
			}
			_ = os.Remove(reportPath)
			spec.SessionID, spec.ResumeID, spec.Prompt = newUUID(), "", out.Prompt
			continue
		}
		if res.RateLimited && !stopped && startErr == "" {
			limited++
			until := x.pause(res.ResetsAt)
			if limited > 1 {
				return "", result{verdict: core.VerdictFailed, stage: core.StageRateLimit, reason: "rate limited again after resuming"}
			}
			select {
			case <-r.drainCh:
				return "", x.interrupted()
			case <-r.d.Clock.After(until.Sub(r.d.Clock.Now())):
			}
			sid := res.SessionID
			if sid == "" {
				sid = spec.SessionID
			}
			if sid == "" {
				sid = spec.ResumeID
			}
			spec.ResumeID, spec.SessionID, spec.Prompt = sid, "", sched.RateLimitNote
			continue
		}
		if v, stage, reason := sessionFailure(res, stopped, startErr); v != "" {
			return "", result{verdict: v, stage: stage, reason: reason}
		}
		if b, err := os.ReadFile(reportPath); err == nil {
			return string(b), result{}
		}
		if strings.TrimSpace(res.FinalText) != "" {
			_ = os.WriteFile(reportPath, []byte(res.FinalText), 0o644)
		}
		return res.FinalText, result{}
	}
}

// hold is a lease a pull request holds: from Deps.Leaser (kind "land", v2.0 SPEC §3), or from the queue's
// own calls when no Leaser is given (as before v2.0).
type hold struct {
	q     core.Queue
	id    string            // the queue's lease id, "" when the Leaser does not say it
	est   int64             // the bytes reserved for it, 0 when unknown
	lease core.SessionLease // nil: the queue's own calls
	once  sync.Once
}

// release gives the place back once; a peak above zero is learned from.
func (h *hold) release(peak int64) {
	h.once.Do(func() {
		if h.lease != nil {
			h.lease.Release(peak)
			return
		}
		_ = h.q.Release(h.id, peak)
	})
}

// used records the memory the session uses now.
func (h *hold) used(cur int64) {
	switch {
	case h.lease != nil:
		if u, ok := h.lease.(interface{ Used(int64) error }); ok {
			_ = u.Used(cur)
		}
	case h.id != "":
		_ = h.q.Used(h.id, cur)
	}
}

// stopped is closed when the memory guard chose this lease's session to stop; nil (never) without a Leaser.
func (h *hold) stopped() <-chan struct{} {
	if h.lease == nil {
		return nil
	}
	return h.lease.Stopped()
}

// by names the run or land whose guard asked to stop the lease's session; "" for none or unknown.
func (h *hold) by() string {
	if b, ok := h.lease.(interface{ By() string }); ok {
		return b.By()
	}
	return ""
}

// pressureEvent writes mem.pressure for a stop of the memory guard of h's work, naming who asked (v2.1 SPEC
// §3); used is the memory it used last, 0 when unknown.
func (x *pr) pressureEvent(h *hold, used int64) {
	r := x.r
	var avail int64
	if r.d.Mem != nil {
		avail, _ = r.d.Mem.Available()
	}
	by := h.by()
	if by == r.id {
		by = ""
	}
	x.ev(core.EvMemPressure, core.MemPressureData{Available: avail, Floor: r.d.Cfg.Memory.Floor, StoppedPkg: x.id,
		StoppedBytes: used, By: by})
}

// checkPressure is a land's part of the machine-wide guard (v2.1 SPEC §3), run with every sample of a fix
// session: when available memory is below memory.floor it asks for a stop of the youngest session on the
// machine, of any run or land, through the queue; the owner of that session stops it. Without a queue that
// keeps stop requests it does nothing, as before v2.1.
func (r *runner) checkPressure() {
	st, ok := queue.StopperOf(r.d.Queue)
	floor := r.d.Cfg.Memory.Floor
	if !ok || r.d.Mem == nil || floor <= 0 {
		return
	}
	avail, err := r.d.Mem.Available()
	if err != nil || avail >= floor {
		return
	}
	now := r.d.Clock.Now()
	r.mu.Lock()
	if r.stopping || (!r.pgLast.IsZero() && now.Sub(r.pgLast) < samplePeriod) {
		r.mu.Unlock()
		return
	}
	r.pgLast = now
	r.mu.Unlock()
	a, ok, err := queue.Pick(st, r.id)
	if err != nil || !ok {
		return
	}
	who := a.Run
	if who == r.id {
		who = "this land"
	}
	what := fmt.Sprintf("%s, the youngest session on this machine", a.Pkg)
	if a.Kind == core.KindContainers {
		what = fmt.Sprintf("the idle containers of %s", a.Pkg)
	}
	r.say("memory pressure: available memory %.1f GiB is below the floor of %.1f GiB; asked %s to stop %s",
		float64(avail)/(1<<30), float64(floor)/(1<<30), who, what)
}

// acquire queues the session in the machine's queue and waits until it is admitted, and for a free place
// among this land's sessions. ok false: drained (why empty) or never admitted (why says why).
func (x *pr) acquire() (h *hold, ok bool, why string) {
	r := x.r
	select {
	case r.sem <- struct{}{}:
	case <-r.drainCh:
		return nil, false, ""
	}
	if r.isDraining() {
		<-r.sem
		return nil, false, ""
	}
	if r.d.Leaser != nil {
		h, ok, why = x.lease()
		if !ok {
			<-r.sem
		}
		return h, ok, why
	}
	release := func() { <-r.sem }
	est := r.d.Queue.Estimate(r.project, core.KindPackage, core.ClassStack, 0)
	lease, err := r.d.Queue.Enqueue(core.LeaseRequest{RunID: r.id, Project: r.project, Pkg: x.id,
		Kind: core.KindPackage, Estimate: est, RunMax: r.max, Class: core.ClassStack})
	if err != nil {
		release()
		return nil, false, fmt.Sprintf("the queue refused the session: %v", err)
	}
	x.ev(core.EvPkgQueued, core.PkgQueuedData{Lease: lease, Estimate: est, Class: core.ClassStack})
	start := r.d.Clock.Now()
	for {
		if until, _, paused := r.d.Queue.Paused(); paused {
			select {
			case <-r.drainCh:
				_ = r.d.Queue.Release(lease, 0)
				release()
				return nil, false, ""
			case <-r.d.Clock.After(until.Sub(r.d.Clock.Now())):
			}
			continue
		}
		admitted, reason, err := r.d.Queue.TryAdmit(lease)
		if err != nil {
			_ = r.d.Queue.Release(lease, 0)
			release()
			return nil, false, fmt.Sprintf("the queue failed: %v", err)
		}
		if admitted {
			x.ev(core.EvPkgAdmitted, core.PkgAdmittedData{WaitedMS: r.d.Clock.Since(start).Milliseconds()})
			return &hold{q: r.d.Queue, id: lease, est: est}, true, ""
		}
		if strings.Contains(reason, "never") {
			_ = r.d.Queue.Release(lease, 0)
			release()
			return nil, false, reason
		}
		select {
		case <-r.drainCh:
			_ = r.d.Queue.Release(lease, 0)
			release()
			return nil, false, ""
		case <-r.d.Clock.After(admitPoll):
		}
	}
}

// lease takes a lease of kind "land" from Deps.Leaser for this pull request: for a fix session or its local
// checks (v2.0 SPEC §3). It waits out a paused queue first, as the queue's own calls do. ok false: drained
// (why empty) or never admitted (why says why). It does not take a place among the land's sessions.
func (x *pr) lease() (h *hold, ok bool, why string) {
	r := x.r
	if r.d.Queue != nil {
		for {
			until, _, paused := r.d.Queue.Paused()
			if !paused {
				break
			}
			select {
			case <-r.drainCh:
				return nil, false, ""
			case <-r.d.Clock.After(until.Sub(r.d.Clock.Now())):
			}
		}
	}
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	go func() {
		select {
		case <-r.drainCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	start := r.d.Clock.Now()
	l, err := r.d.Leaser.Acquire(ctx, r.id, string(x.id), core.KindLand, core.ClassStack)
	if err != nil {
		if r.isDraining() || ctx.Err() != nil {
			return nil, false, ""
		}
		return nil, false, err.Error()
	}
	h = &hold{q: r.d.Queue, lease: l}
	if e, ok := l.(interface{ Estimate() int64 }); ok {
		h.est = e.Estimate()
	} else if r.d.Queue != nil {
		h.est = r.d.Queue.Estimate(r.project, core.KindLand, core.ClassStack, 0)
	}
	if i, ok := l.(interface{ ID() string }); ok {
		h.id = i.ID()
	}
	x.ev(core.EvPkgQueued, core.PkgQueuedData{Lease: h.id, Estimate: h.est, Class: core.ClassStack})
	x.ev(core.EvPkgAdmitted, core.PkgAdmittedData{WaitedMS: r.d.Clock.Since(start).Milliseconds()})
	return h, true, ""
}

// pressured handles a stop of the memory guard (v2.0 SPEC §3): the first resets the worktree to start, where
// the pull request stood before (nothing of the stopped work was pushed), and says to run it again; the
// second ends the pull request as left, stage oom, with the advice. again false and stop nil: drained.
func (x *pr) pressured(what, start string) (again bool, stop *result) {
	r := x.r
	x.oomStops++
	if x.oomStops > 1 {
		return false, &result{verdict: core.VerdictLeft, stage: core.StageOOM, commit: x.head, keep: true,
			reason: fmt.Sprintf("the memory guard stopped the %s of #%d twice to free memory; nothing of the stopped work was pushed; "+
				"land fewer pull requests at once (--max 1), or when the machine is less busy", what, x.p.Number)}
	}
	r.say("#%d: the memory guard stopped the %s to free memory; the worktree goes back to %s and it runs once more", x.p.Number, what, start)
	if start != "" {
		if _, err := x.git("reset", "--hard", start); err != nil {
			return false, &result{verdict: core.VerdictFailed, stage: core.StageWorktree, keep: true,
				reason: fmt.Sprintf("the memory guard stopped the %s, and resetting the worktree %s to %s failed: %v", what, x.wt, start, err)}
		}
		if _, err := x.git("clean", "-fd"); err != nil {
			return false, &result{verdict: core.VerdictFailed, stage: core.StageWorktree, keep: true,
				reason: fmt.Sprintf("the memory guard stopped the %s, and cleaning the worktree %s failed: %v", what, x.wt, err)}
		}
	}
	if r.isDraining() {
		return false, nil
	}
	return true, nil
}

// start runs one admitted session to its end: it samples its memory, releases the lease with the peak and
// frees the land's place. stopped: the second interrupt stopped it; pressed: the memory guard did.
func (x *pr) start(spec core.SessionSpec, h *hold, dir string, briefBytes int) (res core.SessionResult, stopped, pressed bool, startErr string) {
	r := x.r
	// The budget is checked before the place is freed, so a waiting session cannot start past it.
	defer func() {
		r.checkBudget()
		<-r.sem
	}()
	emit := func(e core.Event) {
		e.Batch, e.Pkg, e.Parent = 1, x.id, x.span
		if e.Type == core.EvSessionStarted {
			var d core.SessionStartedData
			if e.Decode(&d) == nil {
				d.BriefBytes = briefBytes
				if d.Measured == "" {
					d.Capped, d.Measured = d.Scope != "", core.MeasuredTree
					if d.Capped {
						d.Measured = core.MeasuredCgroup
					}
				}
				n := core.NewEvent(e.Type, d)
				e.Data = n.Data
			}
		}
		r.emit(e)
	}
	// A stop of the memory guard before the session started stops it as soon as it has.
	select {
	case <-h.stopped():
		x.pressureEvent(h, 0)
		h.release(0)
		return core.SessionResult{}, false, true, ""
	default:
	}
	s, err := r.d.Launcher.Start(r.ctx, spec, emit)
	if err != nil {
		h.release(0)
		return core.SessionResult{}, false, false, err.Error()
	}
	r.mu.Lock()
	r.sessions[s] = false
	stopNow := r.stopping
	r.mu.Unlock()
	if stopNow {
		s.Stop(termGrace)
	}
	sm := &sampler{r: r, scope: s.Scope(), pid: s.PID(), h: h, path: filepath.Join(dir, "mem.jsonl")}
	sm.sample()
	done := make(chan struct{})
	var pressMu sync.Mutex
	press := false
	go func() {
		stop := h.stopped()
		for {
			select {
			case <-done:
				return
			case <-stop:
				stop = nil
				pressMu.Lock()
				press = true
				pressMu.Unlock()
				s.Stop(termGrace)
			case <-r.d.Clock.After(samplePeriod):
				sm.sample()
				r.checkPressure()
			}
		}
	}()
	res = s.Wait()
	close(done)
	sm.sample()
	r.mu.Lock()
	stopped = r.sessions[s]
	delete(r.sessions, s)
	r.mu.Unlock()
	pressMu.Lock()
	// A stop the guard chose as the session ended on its own still counts: the session may not have finished.
	select {
	case <-h.stopped():
		press = true
	default:
	}
	p := press
	pressMu.Unlock()
	if p {
		x.pressureEvent(h, sm.current())
	}
	peak, capHit := sm.peak(), res.CapKills > 0
	if capHit {
		peak = max(peak, spec.MemMax)
	}
	if peak > 0 {
		x.ev(core.EvMemPeak, core.MemPeakData{CgroupBytes: peak, Estimate: h.est, CapHit: capHit})
	}
	if capHit {
		peak = 0 // not learned from, as in a run
	}
	h.release(peak)
	if b, err := json.MarshalIndent(res, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "result.json"), b, 0o644)
	}
	return res, stopped, p, ""
}

// pause pauses the machine's queue after a rate limit: until its reset, or for the back-off when that is
// unknown. It returns the end of the pause.
func (x *pr) pause(resetsAt time.Time) time.Time {
	r := x.r
	until, reason := resetsAt, ""
	if until.IsZero() {
		b := r.d.Cfg.Limits.Backoff
		if b <= 0 {
			b = defaultBackoff
		}
		until = r.d.Clock.Now().Add(b)
		reason = fmt.Sprintf("rate limit hit by %s; its reset time is unknown, paused for %s", x.id, b)
	} else {
		reason = fmt.Sprintf("rate limit hit by %s; it resets at %s", x.id, until.UTC().Format(time.RFC3339))
	}
	if err := r.d.Queue.Pause(until, reason); err != nil {
		r.warn(x.id, fmt.Sprintf("pausing the queue failed: %v; this land waits for the limit by itself", err))
	}
	x.ev(core.EvQueuePaused, core.QueuePausedData{Until: until.UTC().Format(time.RFC3339), Reason: reason})
	r.say("queue paused until %s: %s", until.Local().Format("15:04:05"), reason)
	return until
}

// copyChecks copies the check.finished lines `wavego check` wrote inside the session into the run's events.
func (x *pr) copyChecks(dir string) {
	path := filepath.Join(dir, "checks", check.EventsFile)
	f, err := os.Open(path)
	if err != nil {
		return
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var e core.Event
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type == "" {
			continue
		}
		e.Seq, e.Batch, e.Pkg, e.Parent = 0, 1, x.id, x.span
		x.r.emit(e)
	}
	_ = f.Close()
	_ = os.Rename(path, path+".copied")
}

// sampler measures one session's memory and keeps the peak.
type sampler struct {
	r          *runner
	scope      string
	pid        int
	h          *hold
	path       string
	mu         sync.Mutex
	most, last int64
}

func (m *sampler) sample() {
	var cur, peak int64
	switch mp := m.r.d.Mem; {
	case mp == nil:
	case m.scope != "":
		cur, peak, _ = mp.Cgroup(m.scope)
	case m.pid > 0:
		cur, _ = mp.Tree(m.pid)
	}
	m.mu.Lock()
	m.most, m.last = max(m.most, cur, peak), cur
	m.mu.Unlock()
	if m.h != nil {
		m.h.used(cur)
	}
	if b, err := json.Marshal(map[string]any{"ts": m.r.d.Clock.Now().UTC(), "cgroup_bytes": cur}); err == nil {
		if f, err := os.OpenFile(m.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}
}

// current is the latest sample.
func (m *sampler) current() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.last
}

func (m *sampler) peak() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.most
}

// notInPR returns the sentence of a fix session's "NOT IN PR: <why>" line (v2.25 SPEC L4), on one line, or ""
// when the report has none or its sentence is empty. The key is read as brief.Status reads keys: in any case,
// in bold or italic, behind a list, quote or heading mark. The first such line with a sentence wins.
func notInPR(report string) string {
	const key = "not in pr:"
	for _, line := range strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n") {
		t := strings.TrimLeft(strings.TrimSpace(line), "-*#> \t")
		if !strings.HasPrefix(strings.ToLower(strings.ReplaceAll(t, "*", "")), key) {
			continue
		}
		// Drop the key with the stars around it, then the stars that closed a bold key.
		i := strings.IndexByte(t, ':')
		why := strings.TrimSpace(strings.TrimLeft(t[i+1:], "*_"))
		why = strings.TrimSpace(strings.TrimRight(why, "*_"))
		why = strings.Join(strings.Fields(why), " ")
		if why != "" {
			return why
		}
	}
	return ""
}

// sessionFailure says why a session that ended is failed or interrupted; empty verdict: it ended well.
func sessionFailure(res core.SessionResult, stopped bool, startErr string) (verdict, stage, reason string) {
	switch {
	case startErr != "":
		return core.VerdictFailed, core.StageSession, "the session did not start: " + startErr
	case stopped:
		return core.VerdictInterrupted, core.StageSession, "stopped by the second interrupt"
	case res.Timeout != "":
		return core.VerdictFailed, core.StageTimeout, "timeout: " + res.Timeout
	case res.OOM && res.Error == "":
		return core.VerdictFailed, core.StageOOM, "killed by the memory cap"
	case res.OOM || res.KillCause == core.KillMachine || res.KillCause == core.KillOomd:
		return core.VerdictFailed, core.StageOOM, res.Error
	case res.KillCause != "":
		return core.VerdictFailed, core.StageSession, "the session was " + res.Error
	case res.Signal != "":
		return core.VerdictFailed, core.StageSession, "the session was killed by " + res.Signal
	case res.Exit != 0:
		return core.VerdictFailed, core.StageSession, fmt.Sprintf("the session exited with status %d", res.Exit)
	case res.Error != "":
		return core.VerdictFailed, core.StageSession, "the session ended with an error: " + strings.Join(strings.Fields(res.Error), " ")
	}
	return "", "", ""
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

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func newSpan() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
