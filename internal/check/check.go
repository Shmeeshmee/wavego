// Package check runs a command quietly: one line when it passes, the tail and the log path when it fails.
package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// DefaultTail is the number of log lines shown when a check fails and Options.Tail is not set.
const DefaultTail = 40

// EventsFile is the file under <PkgDir>/checks that collects check.finished lines inside a session.
const EventsFile = "events.jsonl"

// Exit statuses Run returns when the command could not be started.
const (
	ExitNotFound  = 127 // the command does not exist
	ExitNoExecute = 126 // the command exists but cannot be run
)

// Options say what to run and where its log and event go.
type Options struct {
	Name   string           // shown in the status line; default: the command line
	Tail   int              // lines of the log shown on failure; 0: DefaultTail, negative: none
	Argv   []string         // the command and its arguments
	PkgDir string           // the package folder: the log goes to <PkgDir>/checks; empty: a temporary folder
	Emit   func(core.Event) // set inside a run: receives check.finished instead of <PkgDir>/checks/events.jsonl

	// The machine's share (SPEC v1.6 §3).
	Slots   int    // at most this many checks at once on the machine; 0: no slot
	SlotDir string // the folder of the slot lock files
	Nice    int    // niceness of the command; 0: unchanged
	Procs   int    // GOMAXPROCS and GOFLAGS -p for the command when the environment sets neither; 0: unchanged

	// Run gives run.path, the folders put in front of the command's PATH as for a session (v1.7).
	Run config.Run

	// Mem is the memory cap of the command in bytes, in its own systemd user scope; 0: no cap (v2.7).
	Mem int64
	// Room reads how much memory the command may use now: what is free less the reserve. Mem is lowered to it, but
	// not below MinMem; ok false leaves Mem as it is. nil: Mem holds.
	Room func() (bytes int64, ok bool)
	// SessionCap reads the memory limit of the group this process is in, 0 for none, such as GroupLimit; when
	// the command runs without a cap of its own, a line on stdout says that this limit holds. nil: nothing is
	// said (v2.36).
	SessionCap func() int64

	// Services are the compose services the command needs; nil: none, and nothing about containers happens (v2.34).
	Services *Services

	env []string // more variables for the command, from Services (v2.35)
}

// Run runs o.Argv with its output captured to a log, prints one line when it passes and the status line, the
// last o.Tail lines and the log path when it fails, records a check.finished event, and returns the command's
// exit status. With o.Services it first gets a container lease and starts them, after the check slot; when there is
// no room for them in time it returns ExitWaiting and prints one line.
func Run(ctx context.Context, o Options, stdout io.Writer) (exit int) {
	if len(o.Argv) == 0 {
		fmt.Fprintln(stdout, "FAIL wavego check: no command given; usage: wavego check -- <command>...")
		return core.ExitUsage
	}
	name := o.Name
	if name == "" {
		name = strings.Join(o.Argv, " ")
	}
	tail := o.Tail
	if tail == 0 {
		tail = DefaultTail
	}
	if o.Services != nil {
		if err := o.Services.refused(); err != nil {
			fmt.Fprintf(stdout, "FAIL %s: %v\n", name, err)
			return core.ExitUsage
		}
	}

	logFile, err := openLog(o.PkgDir, name)
	if err != nil {
		fmt.Fprintf(stdout, "FAIL %s: cannot create the log: %v; check that the folder is writable\n", name, err)
		return core.ExitUsage
	}
	logPath := logFile.Name()

	var wait time.Duration
	if o.Slots > 0 {
		var held *slot
		var warning string
		held, wait, warning = takeSlot(ctx, o.SlotDir, o.Slots)
		defer held.release()
		if warning != "" {
			fmt.Fprintln(logFile, warning)
		}
	}

	var use *servicesUse
	if o.Services != nil {
		var err error
		use, err = o.Services.start(ctx, o.Run, logFile, func(e core.Event) { send(o, e, stdout) })
		if err != nil {
			return servicesFailed(o, name, logFile, wait, err, stdout)
		}
		if o.Services.Fresh && use.shared == nil {
			fmt.Fprintln(stdout, "wavego check: warning: --fresh changed nothing: the check uses no shared service")
		}
		o.env = use.env
	}

	// The room is read when the command starts: a check may have waited long for its slot and its services.
	asked := o.Mem
	if o.Mem = fitRoom(o); o.Mem < asked {
		fmt.Fprintln(logFile, loweredLine(asked, o.Mem)) // the output stays one line; a kill at the cap says it there
	}

	start := time.Now()
	res := runCmd(ctx, o, logFile, stdout)
	elapsed := time.Since(start)
	if use != nil {
		if ctx.Err() != nil {
			res = cmdResult{exit: core.ExitInterrupted, memCap: res.memCap}
		}
		if err := use.leave(ctx.Err() == nil); err != nil {
			fmt.Fprintf(stdout, "wavego check: warning: %v\n", err)
		}
	}
	exit, startErr := res.exit, res.startErr
	secs := int64(elapsed.Round(time.Second) / time.Second)
	if startErr != "" {
		fmt.Fprintln(logFile, startErr)
	}
	status := fmt.Sprintf("FAIL %s (exit %d, %ds)", name, exit, secs)
	if res.oom {
		status = oomLine(name, res.memCap, asked, secs)
		fmt.Fprintln(logFile, status)
	}
	_ = logFile.Close()

	record(o, core.CheckFinishedData{
		Name: name, OK: exit == 0, Exit: exit, DurationMS: elapsed.Milliseconds(), Log: logPath,
		WaitMS: wait.Milliseconds(), OOM: res.oom, MemCap: res.memCap,
	}, stdout)

	if exit == 0 {
		fmt.Fprintf(stdout, "ok  %s  (%ds)  log: %s\n", name, secs, logPath)
		return 0
	}
	fmt.Fprintln(stdout, status)
	if startErr != "" {
		fmt.Fprintln(stdout, startErr)
	} else if tail > 0 {
		for _, line := range lastLines(logPath, tail) {
			fmt.Fprintln(stdout, line)
		}
	}
	fmt.Fprintf(stdout, "log: %s\n", logPath)
	return exit
}

// servicesFailed ends a check whose command did not run because of its services, and returns its exit status.
func servicesFailed(o Options, name string, logFile *os.File, wait time.Duration, err error, stdout io.Writer) int {
	var w waitingError
	if errors.As(err, &w) {
		_ = logFile.Close()
		_ = os.Remove(logFile.Name()) // nothing ran: the next call is the check
		fmt.Fprintln(stdout, w.line)
		return ExitWaiting
	}
	exit, line := core.ExitStopped, fmt.Sprintf("FAIL %s: the services did not start: %v", name, err)
	var f fileError
	if errors.As(err, &f) {
		line = fmt.Sprintf("FAIL %s: %v", name, err)
	}
	if errors.Is(err, errInterrupted) {
		exit, line = core.ExitInterrupted, fmt.Sprintf("FAIL %s: interrupted before the command ran", name)
	}
	fmt.Fprintln(logFile, line)
	_ = logFile.Close()
	record(o, core.CheckFinishedData{Name: name, Exit: exit, Log: logFile.Name(), WaitMS: wait.Milliseconds()}, stdout)
	fmt.Fprintf(stdout, "%s\nlog: %s\n", line, logFile.Name())
	return exit
}

// cmdResult is how a check's command ended.
type cmdResult struct {
	exit     int
	startErr string // set when the command could not be started
	oom      bool   // its scope was killed at the memory cap
	memCap   int64  // the memory cap it ran under; 0: none
}

// runCmd runs o.Argv with stdout and stderr to w, at the niceness o.Nice, with the core limit o.Procs, and in
// its own memory-capped user scope when o.Mem is set. When no scope can be made it writes a warning to w and
// runs the command uncapped. An uncapped command in a limited memory group is told on stdout, not in the log,
// see Options.SessionCap. When the command cannot be started it returns 127 or 126 and a line that says why.
func runCmd(ctx context.Context, o Options, w, stdout io.Writer) cmdResult {
	argv := o.Argv
	env := session.Env(limitEnv(append(os.Environ(), o.env...), o.Procs), o.Run)
	setEnv := o.Procs > 0 || len(o.Run.Path) > 0 || len(o.env) > 0
	unit, memCap := "", int64(0)
	if o.Mem > 0 {
		// A command that cannot be started fails as without a scope, before one is made for it.
		if _, err := exec.LookPath(argv[0]); err != nil {
			code, line := startFailure(argv[0], err)
			return cmdResult{exit: code, startErr: line}
		}
		if ok, why := scopes.check(); ok {
			unit, memCap = scopeUnit(), o.Mem
			argv = scopes.argv(unit, o.Mem, argv)
			env, setEnv = mem.SessionEnv(env), true
		} else {
			fmt.Fprintf(w, "wavego check: warning: no memory cap (%s); the check runs uncapped\n", why)
		}
	}
	if memCap == 0 && o.SessionCap != nil {
		if limit := o.SessionCap(); limit > 0 {
			fmt.Fprintln(stdout, sessionCapLine(limit))
		}
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout = w
	cmd.Stderr = w
	if o.Services != nil {
		// The check outlives an interrupt to let go of its containers, so the command is told to end first.
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = cancelledWait
	}
	if setEnv {
		cmd.Env = env
	}
	warning, err := startNiced(cmd, o.Nice)
	if warning != "" {
		fmt.Fprintln(w, warning)
	}
	if err == nil {
		err = cmd.Wait()
	}
	r := cmdResult{memCap: memCap}
	r.exit, r.startErr = exitOf(err, o.Argv[0])
	if unit != "" && r.exit != 0 && r.startErr == "" {
		r.oom = scopes.result(unit) == "oom-kill"
	}
	return r
}

// exitOf returns the exit status of a command that ended with err, and when it could not be started, 127 or
// 126 and a line that says why.
func exitOf(err error, name string) (int, string) {
	if err == nil {
		return 0, ""
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), ""
		}
		if code := ee.ExitCode(); code > 0 {
			return code, ""
		}
		return 1, ""
	}
	return startFailure(name, err)
}

// startFailure returns the exit status and the line of a command that could not be started.
func startFailure(name string, err error) (int, string) {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return ExitNotFound, fmt.Sprintf("wavego check: command not found: %s; check its name and PATH", name)
	}
	if errors.Is(err, fs.ErrPermission) {
		return ExitNoExecute, fmt.Sprintf("wavego check: cannot execute %s: %v; check that it is executable", name, err)
	}
	return ExitNoExecute, fmt.Sprintf("wavego check: cannot start %s: %v", name, err)
}

// openLog creates checks/<n>-<slug>.log in pkgDir, n one more than the highest there, or a log in a new
// temporary folder when pkgDir is empty.
func openLog(pkgDir, name string) (*os.File, error) {
	slug := Slug(name)
	if pkgDir == "" {
		dir, err := os.MkdirTemp("", "wavego-check-")
		if err != nil {
			return nil, err
		}
		return os.OpenFile(filepath.Join(dir, "1-"+slug+".log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	}
	dir := filepath.Join(pkgDir, "checks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	for range 1000 {
		n := nextNumber(dir)
		f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("%d-%s.log", n, slug)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue // another check took this number
		}
		return f, err
	}
	return nil, fmt.Errorf("no free log name in %s", dir)
}

// nextNumber returns one more than the highest <n>- prefix of a .log file in dir.
func nextNumber(dir string) int {
	entries, _ := os.ReadDir(dir)
	max := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		prefix, _, ok := strings.Cut(e.Name(), "-")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(prefix); err == nil && n > max {
			max = n
		}
	}
	return max + 1
}

// Slug turns a check name into a file name part: lower case letters, digits, dots and dashes, at most 40 long.
func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_'
		if ok {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	s := strings.Trim(b.String(), "-.")
	if s == "" {
		return "check"
	}
	return s
}

// record sends the check.finished event.
func record(o Options, d core.CheckFinishedData, stdout io.Writer) {
	send(o, core.NewEvent(core.EvCheckFinished, d), stdout)
}

// send gives ev to o.Emit, or appends it to <PkgDir>/checks/events.jsonl, or drops it when there is neither.
func send(o Options, ev core.Event, stdout io.Writer) {
	ev.Time = time.Now().UTC()
	if o.Emit != nil {
		o.Emit(ev)
		return
	}
	if o.PkgDir == "" {
		return
	}
	line, err := json.Marshal(ev)
	if err == nil {
		err = appendLine(filepath.Join(o.PkgDir, "checks", EventsFile), line)
	}
	if err != nil {
		fmt.Fprintf(stdout, "wavego check: warning: the check event was not recorded: %v\n", err)
	}
}

// appendLine appends line and a newline to path in one write.
func appendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// lastLines returns the last n lines of the file at path, reading at most its last 1 MiB.
func lastLines(path string, n int) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	const window = 1 << 20
	if st, err := f.Stat(); err == nil && st.Size() > window {
		if _, err := f.Seek(st.Size()-window, io.SeekStart); err != nil {
			return nil
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil
	}
	text := strings.TrimRight(string(data), "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
