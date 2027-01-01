// Package session launches claude sessions, parses their stream and enforces their timeouts.
package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
)

// scopeCheck is ScopeCheck; tests replace it.
var scopeCheck = ScopeCheck

// TermGrace is how long a timed-out session has between SIGTERM and SIGKILL (SPEC §7).
const TermGrace = 10 * time.Second

// oomPoll is how often a capped session's cgroup is checked for kills.
const oomPoll = 2 * time.Second

// NewLauncher returns the launcher that runs cfg.Claude.
func NewLauncher(cfg config.Config) core.Launcher {
	l := &launcher{cfg: cfg, clock: core.RealClock{}, cli: Installed, exe: os.Executable, kills: liveKills, logLag: logLag,
		survives: sync.OnceValue(func() bool { return SystemdVersion() >= SurviveSystemd })}
	var once sync.Once
	var ok bool
	var why string
	// Worked out by this process at its first capped session, never taken from another process.
	l.scopes = func() (bool, string) {
		once.Do(func() { ok, why = scopeCheck() })
		return ok, why
	}
	return l
}

type launcher struct {
	cfg       config.Config
	clock     core.Clock
	cli       CLI
	scopes    func() (ok bool, why string) // whether a memory-capped scope can be made, and if not, why
	survives  func() bool                  // whether a process killed at the cap dies alone; nil: no
	kills     func() *killSource           // makes what a session's kills are read from; nil: they are not looked for
	logLag    time.Duration                // how long to wait for a kill to show in the kernel's log
	afterTerm func()                       // test hook: called after SIGTERM was sent and the SIGKILL timer set
	exe       func() (string, error)       // the running binary, whose folder goes first on the child's PATH
	signals   func(s *session) signals     // the signals the stall clock samples; nil: the live ones
	sampled   func()                       // test hook: called after every sample and its look at the stall clock
}

// Start launches one session and returns at once; the session is watched until it exits.
// Empty model, effort and zero timeouts take the config's values; a negative timeout means none.
// spec.IdleTimeout is the stall timeout (v2.5): zero takes run.stall_timeout.
func (l *launcher) Start(ctx context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	if spec.Model == "" {
		spec.Model, spec.ModelFrom = l.cfg.Run.Model, core.FromMachine
		if spec.Model == "" {
			spec.ModelFrom = core.FromClaude
		}
	}
	if spec.Effort == "" {
		spec.Effort, spec.EffortFrom = l.cfg.Run.Effort, core.FromMachine
		if spec.Effort == "" {
			spec.EffortFrom = core.FromClaude
		}
	}
	if spec.Timeout == 0 {
		spec.Timeout = l.cfg.Run.Timeout
	}
	if spec.IdleTimeout == 0 {
		spec.IdleTimeout = l.cfg.Run.StallTimeout
	}
	if spec.IdleTimeout == 0 {
		spec.IdleTimeout = config.Default().Run.StallTimeout
	}
	args, warns := Args(l.cli, spec)
	if !l.cli.Effort {
		spec.Effort, spec.EffortFrom = "", core.FromClaude // record what was passed
	}
	claude := l.cfg.Claude
	if claude == "" {
		claude = config.Claude()
	}
	argv := append([]string{claude}, args...)
	scope, why, survives := "", "", false
	switch {
	case !l.cfg.Memory.Cap:
		why = "memory.cap is off in the config"
	case spec.MemMax <= 0:
		why = "the session was given no memory cap"
	case l.scopes == nil:
		why = "this launcher cannot make scopes"
	default:
		var ok bool
		if ok, why = l.scopes(); ok {
			scope = uniqueScope(spec.Scope)
			survives = l.survives != nil && l.survives()
			argv = ScopeArgv(scope, spec.MemMax, survives, argv)
		}
	}
	if scope != "" {
		why = ""
	}
	if scope == "" && spec.RequireCap {
		return nil, fmt.Errorf("session: not started: it cannot run in a memory-capped scope (%s), and a cap is required "+
			"(--require-cap or memory.require_cap); fix that or run without requiring a cap", why)
	}

	if spec.StreamPath == "" {
		return nil, errors.New("session: no stream path; set SessionSpec.StreamPath")
	}
	if err := os.MkdirAll(filepath.Dir(spec.StreamPath), 0o755); err != nil {
		return nil, fmt.Errorf("session: create the stream folder: %w", err)
	}
	ownConfig, err := ConfigEnv(filepath.Dir(spec.StreamPath))
	if err != nil {
		return nil, err
	}
	stream, err := os.OpenFile(spec.StreamPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("session: open %s: %w", spec.StreamPath, err)
	}
	var stderr *os.File
	if spec.StderrPath != "" {
		if err := os.MkdirAll(filepath.Dir(spec.StderrPath), 0o755); err == nil {
			stderr, err = os.OpenFile(spec.StderrPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
			if err != nil {
				stream.Close()
				return nil, fmt.Errorf("session: open %s: %w", spec.StderrPath, err)
			}
		}
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		stream.Close()
		closeFile(stderr)
		return nil, fmt.Errorf("session: make a pipe: %w", err)
	}

	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = spec.Dir
	cmd.Stdin = nil // /dev/null: stdin closed
	cmd.Stdout = pw
	if stderr != nil {
		cmd.Stderr = stderr
	}
	env := append(os.Environ(), "CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1")
	if l.cfg.Home != "" {
		env = append(env, "WAVEGO_HOME="+l.cfg.Home)
	}
	env = append(env, spec.Env...)
	env = CacheEnv(env, l.cfg.Run)
	env = append(env, ownConfig) // last, so that it counts: never the owner's file
	if scope != "" {
		env = mem.SessionEnv(env) // systemd-run --user needs the user's manager
	}
	cmd.Env = Env(l.withPath(env), l.cfg.Run) // run.path goes in front of everything
	cmd.SysProcAttr = sysProcAttr()

	recorded := append([]string(nil), argv...)
	recorded[len(recorded)-1] = core.PromptPlaceholder // Args puts the prompt last
	s := &session{
		l: l, spec: spec, scope: scope, survives: survives, uncappedWhy: why, argv: recorded, strictMCP: spec.StrictMCP && l.cli.StrictMCP != "", emitFn: emit, stream: stream, stderr: stderr, pipe: pr,
		stopCh:   make(chan time.Duration, 1),
		readDone: make(chan struct{}), exited: make(chan struct{}), done: make(chan struct{}),
	}
	if l.kills != nil {
		s.killSrc = l.kills()
		s.kills.total, s.kills.totalOK = s.killSrc.total()
	}
	s.start = l.clock.Now()
	if err := cmd.Start(); err != nil {
		pr.Close()
		pw.Close()
		stream.Close()
		closeFile(stderr)
		return nil, fmt.Errorf("session: start %s: %w (is the claude command installed, or WAVE_CLAUDE set?)", claude, err)
	}
	pw.Close()
	s.cmd = cmd
	s.pid = cmd.Process.Pid
	var sig signals = liveSignals{scope: scope, pid: s.pid, dir: spec.Dir}
	if l.signals != nil {
		sig = l.signals(s)
	}
	s.watch = newStallWatch(l.clock.Now, spec.IdleTimeout, sig)
	for _, w := range warns {
		s.emit(core.NewEvent(core.EvWarning, core.WarningData{Text: w}))
	}
	s.parser = newParser(toolEvents(s.watch, s.emit), l.clock.Now, s.started)
	s.parser.rateLimited = s.rateLimited
	s.parser.turn = s.watch.Turn
	s.parser.command, s.parser.returned = s.commands.add, s.commands.returned
	go s.read()
	go func() {
		s.waitErr = cmd.Wait()
		close(s.exited)
	}()
	go s.supervise(ctx)
	return s, nil
}

type session struct {
	l           *launcher
	spec        core.SessionSpec
	scope       string
	uncappedWhy string   // why the session has no scope; set only when scope is empty
	argv        []string // the command line, prompt replaced by core.PromptPlaceholder
	strictMCP   bool     // the MCP servers flag was passed
	cmd         *exec.Cmd
	pid         int
	start       time.Time
	parser      *parser

	emitMu      sync.Mutex
	emitFn      func(core.Event)
	startedSent bool

	stream, stderr, pipe *os.File
	watch                *stallWatch
	stopCh               chan time.Duration
	readDone, exited     chan struct{}
	waitErr              error

	timeout  string
	stallWhy string // the reason of a stop for time: "stalled: …" or "ceiling: ran 4h" (v2.5)
	sentKill bool
	asked    bool // wavego sent the signal the session ended by
	capStop  bool // that was for its last allowed kill at the memory cap

	survives bool        // a process killed at the cap dies alone
	killSrc  *killSource // nil: kills are not looked for
	kills    killWatch
	commands commandLog

	done   chan struct{}
	result core.SessionResult
}

// measured says how the session's memory is measured: its cgroup when it has a scope, else its process tree.
func (s *session) measured() string {
	if s.scope != "" {
		return core.MeasuredCgroup
	}
	return core.MeasuredTree
}

func (s *session) PID() int { return s.pid }

// Progress returns the last progress of the session, zero before any (v2.5 SPEC §2): the supervisor keeps
// it in its RunState for the status (see ProgressOf).
func (s *session) Progress() core.Progress {
	if s.watch == nil {
		return core.Progress{}
	}
	return s.watch.Progress()
}
func (s *session) Scope() string { return s.scope }

// Wait blocks until the session has exited and returns how it ended.
func (s *session) Wait() core.SessionResult {
	<-s.done
	return s.result
}

// Stop sends SIGTERM to the session's process group, then SIGKILL after grace. It does not wait.
func (s *session) Stop(grace time.Duration) {
	select {
	case <-s.done:
	case s.stopCh <- grace:
	default: // a stop is already pending
	}
}

func (s *session) emit(e core.Event) {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	if e.Time.IsZero() {
		e.Time = s.l.clock.Now()
	}
	if s.emitFn != nil {
		s.emitFn(e)
	}
}

// started emits session.started once, with the model and session id the stream shows (spec values if empty).
func (s *session) started(model, sid string) {
	s.emitMu.Lock()
	sent := s.startedSent
	s.startedSent = true
	s.emitMu.Unlock()
	if sent {
		return
	}
	if model == "" {
		model = s.spec.Model
	}
	asked := s.spec.Model
	if asked == model {
		asked = ""
	}
	if sid == "" {
		sid = s.specSessionID()
	}
	s.emit(core.NewEvent(core.EvSessionStarted, core.SessionStartedData{
		Kind: s.spec.Kind, PID: s.pid, Scope: s.scope, Model: model, Effort: s.spec.Effort,
		SessionID: sid, Resumed: s.spec.ResumeID != "", BriefBytes: len(s.spec.Prompt),
		Argv: s.argv, StrictMCP: s.strictMCP, Capped: s.scope != "", Measured: s.measured(),
		UncappedWhy: s.uncappedWhy, ModelFrom: s.spec.ModelFrom, EffortFrom: s.spec.EffortFrom, Asked: asked,
	}))
}

// rateLimited emits session.rate_limited; the parser calls it at most once.
func (s *session) rateLimited(resetsAt time.Time, message string) {
	s.started("", "") // keep session.started first
	at := ""
	if !resetsAt.IsZero() {
		at = resetsAt.UTC().Format(time.RFC3339)
	}
	s.emit(core.NewEvent(core.EvSessionRateLimited, core.SessionRateLimitedData{ResetsAt: at, Message: message}))
}

// withPath puts the folder of the running binary first on env's PATH, once, so the child finds this wavego.
// The last PATH entry of env is the one that counts; it replaces every other.
func (l *launcher) withPath(env []string) []string {
	if l.exe == nil {
		return env
	}
	exe, err := l.exe()
	if err != nil || exe == "" {
		return env
	}
	dir := filepath.Dir(exe)
	path, out := "", make([]string, 0, len(env)+1)
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
			continue
		}
		out = append(out, kv)
	}
	switch first, _, _ := strings.Cut(path, string(os.PathListSeparator)); {
	case path == "":
		path = dir
	case first != dir:
		path = dir + string(os.PathListSeparator) + path
	}
	return append(out, "PATH="+path)
}

func (s *session) specSessionID() string {
	if s.spec.ResumeID != "" {
		return s.spec.ResumeID
	}
	return s.spec.SessionID
}

// read copies every line to stream.jsonl as it arrives and parses it, one line at a time (SPEC §6).
func (s *session) read() {
	defer close(s.readDone)
	copyLines(s.pipe, s.stream, s.watch.Output, s.parser.Line)
}

// supervise enforces the stall clock, the ceiling and Stop, and finishes the session when the process exits.
func (s *session) supervise(ctx context.Context) {
	clock := s.l.clock
	var totalCh, warnCh, sampleCh, killCh, oomCh <-chan time.Time
	if s.spec.Timeout > 0 {
		totalCh = clock.After(s.spec.Timeout)
		warnCh = clock.After(time.Duration(CeilingWarnAt * float64(s.spec.Timeout)))
	}
	every := sampleEvery(s.spec.IdleTimeout)
	if s.spec.IdleTimeout > 0 {
		sampleCh = clock.After(every)
	}
	if s.scope != "" {
		oomCh = clock.After(oomPoll)
	}
	ctxDone := ctx.Done()
	term := func(grace time.Duration) {
		if killCh != nil || s.sentKill {
			return
		}
		s.asked = true
		s.signalGroup(syscall.SIGTERM)
		killCh = clock.After(grace)
		if s.l.afterTerm != nil {
			s.l.afterTerm()
		}
	}
	stop := func(timeout, why string) {
		totalCh, warnCh, sampleCh = nil, nil, nil
		if s.timeout == "" {
			s.timeout, s.stallWhy = timeout, why
		}
		term(TermGrace)
	}
	for running := true; running; {
		select {
		case <-s.exited:
			running = false
		case <-totalCh:
			stop("ceiling", ceilingReason(s.spec.Timeout))
		case <-warnCh:
			warnCh = nil
			s.emit(core.NewEvent(core.EvWarning, core.WarningData{Text: ceilingWarning(s.spec.Timeout)}))
		case <-sampleCh:
			sampleCh = clock.After(every)
			s.watch.sample()
			if stalled, why := s.watch.check(); stalled {
				stop("stall", why)
			}
			if s.l.sampled != nil {
				s.l.sampled()
			}
		case g := <-s.stopCh:
			term(g)
		case <-ctxDone:
			ctxDone = nil
			term(TermGrace)
		case <-killCh:
			killCh = nil
			s.sentKill = true
			s.signalGroup(syscall.SIGKILL)
		case <-oomCh:
			s.lookKills(false)
			if s.kills.tooMany() && !s.asked {
				s.capStop = true
				term(TermGrace)
			}
			oomCh = clock.After(oomPoll)
		}
	}
	// Nothing of the session keeps running unwatched: its process group goes with it.
	s.signalGroup(syscall.SIGKILL)
	select {
	case <-s.readDone:
	case <-time.After(5 * time.Second): // a descendant that left the group still holds the pipe
		s.pipe.Close()
		<-s.readDone
	}
	s.pipe.Close()
	s.stream.Close()
	closeFile(s.stderr)
	s.lookKills(true)
	s.finish()
}

func (s *session) signalGroup(sig syscall.Signal) {
	if s.pid > 0 {
		_ = syscall.Kill(-s.pid, sig)
	}
}

func (s *session) finish() {
	res := s.parser.res
	r := core.SessionResult{
		Timeout: s.timeout, Duration: s.l.clock.Since(s.start), FinalText: res.Text, Turns: res.Turns,
		Usage: res.Usage, SessionID: s.specSessionID(),
	}
	if s.parser.sid != "" {
		r.SessionID = s.parser.sid
	}
	if res.SessionID != "" {
		r.SessionID = res.SessionID
	}
	if st := s.cmd.ProcessState; st != nil {
		if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			r.Exit = -1
			r.Signal = SignalName(ws.Signal())
		} else {
			r.Exit = st.ExitCode()
		}
	} else if s.waitErr != nil {
		r.Exit = -1
	}
	var killed string
	r.KillCause, killed = s.killEnd(r.Signal, r.Exit)
	r.OOM, r.CapKills = r.KillCause == core.KillCap, s.kills.atCap
	switch {
	case killed != "":
		r.Error = killed
	case res.IsError:
		r.Error = res.Text
		if r.Error == "" {
			r.Error = "claude reported an error: " + res.TerminalReason
		}
	case s.stallWhy != "":
		r.Error = s.stallWhy
	case s.timeout != "":
		r.Error = "timeout: " + s.timeout
	case r.Signal != "":
		r.Error = "killed by " + r.Signal
	case r.Exit != 0:
		r.Error = fmt.Sprintf("claude exited %d; see %s", r.Exit, s.spec.StderrPath)
	case !res.Seen:
		r.Error = "claude ended without a result line; see " + s.spec.StreamPath
	}
	// A limit the session went on past (a result that did not fail) did not end it.
	if s.parser.limited && (!res.Seen || res.IsError) && r.Error != "" {
		r.RateLimited, r.ResetsAt = true, s.parser.resetsAt
	}
	s.started("", "") // a session that died before init still has its start recorded
	s.emit(core.NewEvent(core.EvSessionExited, core.SessionExitedData{
		Exit: r.Exit, Signal: r.Signal, OOM: r.OOM, Timeout: r.Timeout, DurationMS: r.Duration.Milliseconds(),
		Turns: r.Turns, Error: r.Error, TerminalReason: res.TerminalReason, Usage: r.Usage,
		RateLimited: r.RateLimited, StallReason: s.stallWhy, KillCause: r.KillCause,
	}))
	s.result = r
	close(s.done)
}

func closeFile(f *os.File) {
	if f != nil {
		f.Close()
	}
}

// toolEvents returns emit that also tells w of every tool.started and tool.finished the parser emits.
func toolEvents(w ToolWatch, emit func(core.Event)) func(core.Event) {
	return func(e core.Event) {
		switch e.Type {
		case core.EvToolStarted:
			var d core.ToolStartedData
			if e.Decode(&d) == nil && d.ID != "" {
				w.Started(d.ID, d.Name, d.Summary)
			}
		case core.EvToolFinished:
			var d core.ToolFinishedData
			if e.Decode(&d) == nil && d.ID != "" {
				w.Ended(d.ID)
			}
		}
		emit(e)
	}
}
