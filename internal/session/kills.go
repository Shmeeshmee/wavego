package session

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
)

const (
	// MaxCapCommands is at how many commands with kills at its memory cap a session is stopped. A command counts
	// once, however many of its processes were killed.
	MaxCapCommands = 3
	// MaxCommandKills is at how many kills of one command it is stopped: a runaway that starts again each time.
	MaxCommandKills = 10
	// KillsFile is the file beside a session's stream that tells it which of its processes were killed at the
	// memory cap: a headless session takes no message while it runs, so its brief names the file instead.
	KillsFile = "memory-kills.md"
	// SurviveSystemd is the first systemd version with OOMPolicy for scopes: from it on, a process killed at
	// the cap dies alone; before it, systemd ends the whole session.
	SurviveSystemd = 253

	// kernelLines is how much of the end of the kernel's log is searched for a scope.
	kernelLines = 10000
	// logLag is how long a look waits for the kernel's log to show a kill the cgroup already counts. It mostly takes
	// a tenth of a second, and now and then two seconds.
	logLag = 300 * time.Millisecond
	// endLooks is how many times logLag a session that ended waits for its kill: there is no later look.
	endLooks = 17
)

// killSource is where a session's kills are read from; tests replace it.
type killSource struct {
	// events reads the memory.events of the cgroup of scope, which pid is in or was in when it is gone.
	events func(pid int, scope string) (memEvents, bool)
	// total returns how many processes the kernel killed for memory on the whole machine: it says whether a
	// cgroup that is gone may have had a kill nobody saw.
	total func() (int64, bool)
	// kernel returns the kills of scope in the kernel's log, oldest first; ok is false when the log cannot be read.
	kernel func(scope string) (kills []kernelKill, ok bool)
	// oomd reports whether systemd-oomd logged that it killed scope.
	oomd func(scope string) bool
}

// liveKills reads this machine's cgroups and journal.
func liveKills() *killSource {
	var cgroup string
	return &killSource{
		events: func(pid int, scope string) (memEvents, bool) {
			// Until systemd-run has made the scope, pid is still in wavego's own group.
			if p := cgroupOf(pid); path.Base(p) == scope {
				cgroup = p
			}
			if cgroup == "" {
				return memEvents{}, false
			}
			return readMemEvents(filepath.Join("/sys/fs/cgroup", cgroup, "memory.events"))
		},
		total: func() (int64, bool) { return readCounter("/proc/vmstat", "oom_kill") },
		kernel: func(scope string) ([]kernelKill, bool) {
			text, ok := journal("-k", "-b")
			if !ok {
				return nil, false
			}
			return kernelKills(text, scope), true
		},
		oomd: func(scope string) bool {
			text, ok := journal("-b", "-u", "systemd-oomd.service")
			return ok && oomdKilled(text, scope)
		},
	}
}

// journal returns the last lines of the journal args select, messages only; ok is false when it cannot be read
// or shows nothing, as for a user who may not read it.
func journal(args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args = append(args, "-o", "cat", "--no-pager", "-q", "-n", strconv.Itoa(kernelLines))
	out, err := exec.CommandContext(ctx, "journalctl", args...).Output()
	return string(out), err == nil && len(out) > 0
}

// memEvents are the counters of a memory.events file that say why processes died.
type memEvents struct {
	oom     int64 // the group's own limit was hit and nothing could be freed
	oomKill int64 // processes of the group the kernel killed, for whatever limit
}

func readMemEvents(path string) (memEvents, bool) {
	f, err := os.Open(path)
	if err != nil {
		return memEvents{}, false
	}
	defer f.Close()
	var ev memEvents
	found := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), " ")
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			continue
		}
		switch k {
		case "oom":
			ev.oom = n
		case "oom_kill":
			ev.oomKill, found = n, true
		}
	}
	return ev, found
}

// readCounter returns the value of key in a file of "key value" lines.
func readCounter(path, key string) (int64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, key+" "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// kernelKill is one kill of the kernel's log.
type kernelKill struct {
	process string
	pid     int
	bytes   int64 // its resident memory
	own     bool  // the scope's own limit was hit, not the machine's or a group's above it
}

// kernelKills returns the kills of processes of scope in the kernel's log. A kill is two lines: "oom-kill:" with
// the groups and the process, then "Killed process" with its memory. Only the exact name of the scope counts.
func kernelKills(text, scope string) []kernelKill {
	if scope == "" {
		return nil
	}
	var out []kernelKill
	for _, l := range strings.Split(text, "\n") {
		if _, rest, ok := strings.Cut(l, "oom-kill:"); ok {
			group, ok := logField(rest, "task_memcg=")
			if !ok || !hasUnit(group, scope) {
				continue
			}
			// The process name is between ",task=" and the last ",pid=": it may hold a comma itself.
			_, t, _ := strings.Cut(rest, ",task=")
			i := strings.LastIndex(t, ",pid=")
			if i < 0 {
				continue
			}
			digits, _, _ := strings.Cut(t[i+len(",pid="):], ",")
			pid, err := strconv.Atoi(digits)
			if err != nil {
				continue
			}
			limit, _ := logField(rest, "oom_memcg=")
			out = append(out, kernelKill{process: t[:i], pid: pid, own: path.Base(limit) == scope})
			continue
		}
		if _, rest, ok := strings.Cut(l, "Killed process "); ok && len(out) > 0 {
			k := &out[len(out)-1]
			if strings.HasPrefix(rest, strconv.Itoa(k.pid)+" (") && k.bytes == 0 {
				k.bytes = logKB(rest, "anon-rss:") + logKB(rest, "file-rss:") + logKB(rest, "shmem-rss:")
			}
		}
	}
	return out
}

// logField returns the value after key in the comma separated fields of an oom-kill line.
func logField(l, key string) (string, bool) {
	for _, f := range strings.Split(l, ",") {
		if v, ok := strings.CutPrefix(f, key); ok {
			return v, true
		}
	}
	return "", false
}

// logKB returns the kB after key in bytes, 0 when it is not there.
func logKB(l, key string) int64 {
	_, v, ok := strings.Cut(l, key)
	if !ok {
		return 0
	}
	v, _, _ = strings.Cut(v, "kB")
	n, _ := strconv.ParseInt(v, 10, 64)
	return n << 10
}

// hasUnit reports whether a cgroup path is the group of unit or below it.
func hasUnit(group, unit string) bool {
	for _, p := range strings.Split(group, "/") {
		if p == unit {
			return true
		}
	}
	return false
}

// oomdKilled reports whether a line of systemd-oomd's log says it killed scope: the first path of the line is the
// group it killed, the second one the group whose pressure made it.
func oomdKilled(text, scope string) bool {
	for _, l := range strings.Split(text, "\n") {
		if !strings.Contains(strings.ToLower(l), "kill") {
			continue
		}
		for _, w := range strings.Fields(l) {
			if strings.HasPrefix(w, "/") {
				if hasUnit(strings.TrimRight(w, ",.:;"), scope) {
					return true
				}
				break
			}
		}
	}
	return false
}

// kill is a kill of this session with when it was seen.
type kill struct {
	core.MemKillData
	at time.Time
}

// killWatch is what a session knows of its kills. Only the supervising goroutine uses it.
type killWatch struct {
	counted int64 // the oom_kill count already recorded
	oom     int64 // the oom count already seen
	pids    map[int]bool
	unnamed int // kills recorded before the kernel's log showed them
	all     []kill
	atCap   int // those of all at the session's own cap
	// commands are the commands with kills at the session's own cap, by tool call, and how many each had.
	commands map[string]int
	unread   bool // the kernel's log could not be read at the last look
	late     bool // the last look left a kill for this one, as the log did not show it yet
	// total is the machine's count of kills when this session's were last all recorded; totalOK: it could be read.
	total   int64
	totalOK bool
}

// tooMany reports whether the session is to be stopped for its kills at the cap.
func (w *killWatch) tooMany() bool {
	_, n := w.worst()
	return len(w.commands) >= MaxCapCommands || n >= MaxCommandKills
}

// worst returns the command with the most kills at the cap and how many it had.
func (w *killWatch) worst() (id string, n int) {
	for c, k := range w.commands {
		if k > n {
			id, n = c, k
		}
	}
	return id, n
}

// lookKills records the kills since the last look. ended says the session has exited: its cgroup may be gone, and
// then the kernel's log alone says what the last polls missed.
func (s *session) lookKills(ended bool) {
	src := s.killSrc
	if s.scope == "" || src == nil {
		return
	}
	w := &s.kills
	total, totalOK := src.total() // before the events: a kill between the two is then looked for again
	ev, live := src.events(s.pid, s.scope)
	need := int(ev.oomKill - w.counted)
	if live && need <= 0 {
		w.oom, w.total, w.totalOK = max(w.oom, ev.oom), total, totalOK
		s.commands.looked()
		return
	}
	if !live && !ended {
		return
	}
	want, looks := need, 1
	if !live {
		// Whether there was a kill is not known: one is waited for when the machine had any since the last look, or
		// when that cannot be told and the session died.
		want = 0
		if totalOK && w.totalOK {
			if total > w.total {
				want = 1
			}
		} else if s.died() {
			want = 1
		}
	}
	if ended {
		looks = endLooks
	}
	fresh, readable := s.newInLog(src)
	for i := 0; i < looks && readable && len(fresh) < want; i++ {
		time.Sleep(s.l.logLag)
		fresh, readable = s.newInLog(src)
	}
	w.unread = !readable
	if !ended && readable && len(fresh) < need && !w.late {
		w.late = true // the next look names it, or records it without a name
		return
	}
	w.late = false
	// Kills recorded without a name that the log shows by now are not new.
	late := min(w.unnamed, len(fresh))
	if live {
		late = min(late, max(len(fresh)-need, 0))
	}
	w.unnamed -= late
	for _, k := range fresh {
		if w.pids == nil {
			w.pids = map[int]bool{}
		}
		w.pids[k.pid] = true
	}
	fresh = fresh[late:]
	for _, k := range fresh {
		cause := core.KillMachine
		if k.own {
			cause = core.KillCap
		}
		s.addKill(core.MemKillData{Cause: cause, Process: k.process, PID: k.pid, Bytes: k.bytes})
	}
	if !live {
		return
	}
	for range need - len(fresh) {
		cause := core.KillMachine // no limit of this group was hit
		if ev.oom > w.oom {
			cause = core.KillCap
		}
		w.unnamed++
		s.addKill(core.MemKillData{Cause: cause})
	}
	w.counted, w.oom, w.total, w.totalOK = ev.oomKill, max(w.oom, ev.oom), total, totalOK
	s.commands.looked()
}

// newInLog returns the kills of the kernel's log that are not recorded yet.
func (s *session) newInLog(src *killSource) ([]kernelKill, bool) {
	all, ok := src.kernel(s.scope)
	var out []kernelKill
	for _, k := range all {
		if !s.kills.pids[k.pid] {
			out = append(out, k)
		}
	}
	return out, ok
}

// addKill records one kill: the event, and for one at the session's cap the file its brief names.
func (s *session) addKill(d core.MemKillData) {
	w := &s.kills
	from := s.commands.of(d.Process, w.commands)
	d.Cap, d.Command = s.spec.MemMax, from.text
	if d.Cause == core.KillCap {
		w.atCap++
		if w.commands == nil {
			w.commands = map[string]int{}
		}
		if from.id == "" { // no command is known: the kill counts on its own
			from.id = "kill " + strconv.Itoa(w.atCap)
		}
		w.commands[from.id]++
		d.N, d.OfCommand = len(w.commands), w.commands[from.id]
	}
	w.all = append(w.all, kill{MemKillData: d, at: s.l.clock.Now()})
	s.started("", "") // keep session.started first
	s.emit(core.NewEvent(core.EvMemKill, d))
	if d.Cause == core.KillCap {
		if err := s.tellKill(d); err != nil {
			s.emit(core.NewEvent(core.EvWarning, core.WarningData{Text: "the session could not be told of a kill at its memory cap: " + err.Error()}))
		}
	}
}

// tellKill adds a kill to KillsFile.
func (s *session) tellKill(d core.MemKillData) error {
	p := filepath.Join(filepath.Dir(s.spec.StreamPath), KillsFile)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil && st.Size() == 0 {
		fmt.Fprintf(f, "# Killed at the memory cap\n\nThe kernel killed these processes because the session reached its memory "+
			"cap. Do not run such a command again unchanged: find out why it needs that much (an endless loop is the usual "+
			"reason), fix that, and run it through `wavego check`. The session is stopped "+
			"at the command number %d that does this, and at kill %d of one command.\n", MaxCapCommands, MaxCommandKills)
	}
	fmt.Fprintf(f, "\n## %s, command %d of %d, its kill %d\n\nThe session's cap of %s was reached: %s.\n", s.l.clock.Now().Format("15:04:05"),
		d.N, MaxCapCommands, d.OfCommand, config.FormatSize(d.Cap), KilledText(d))
	if d.Command != "" {
		fmt.Fprintf(f, "\nThe command it most likely came from:\n\n    %s\n", strings.ReplaceAll(d.Command, "\n", "\n    "))
	}
	return nil
}

// KilledText names the process of a kill: "validate (pid 4711) had 7.9G", or that it is not known.
func KilledText(d core.MemKillData) string {
	if d.Process == "" {
		return "the process is not known, as the kernel's log does not show it"
	}
	t := fmt.Sprintf("%s (pid %d)", d.Process, d.PID)
	if d.Bytes > 0 {
		t += " had " + config.FormatSize(d.Bytes)
	}
	return t
}

// killEnd says what killed a session that died by a signal wavego did not send: one of the Kill causes and its
// text; "" when the session ended in another way.
func (s *session) killEnd(signal string, exit int) (cause, text string) {
	size := config.FormatSize(s.spec.MemMax)
	all := s.kills.all
	if s.capStop {
		last := all[len(all)-1]
		for _, k := range all { // the machine may have run out of memory in the same look
			if k.Cause == core.KillCap {
				last = k
			}
		}
		why := fmt.Sprintf("%d commands hit the memory cap of %s", len(s.kills.commands), size)
		if _, n := s.kills.worst(); len(s.kills.commands) < MaxCapCommands {
			why = fmt.Sprintf("one command caused %d kills at the memory cap of %s", n, size)
		}
		return core.KillCap, "stopped after " + why + "; the last: " + KilledText(last.MemKillData)
	}
	byKill, byTerm := signal == "SIGKILL" || exit == 137, signal == "SIGTERM" || exit == 143
	if s.asked || !byKill && !byTerm {
		return "", ""
	}
	if n := len(all); n > 0 {
		// The newest kill ended the session when systemd ends the scope with any kill, when the session itself was
		// the process killed, or when a wrapper or an unnamed process took it along just now.
		k := all[n-1]
		now := s.l.clock.Since(k.at) <= 2*oomPoll
		if !s.survives || byKill && (k.PID == s.pid || now && (k.PID == 0 || exit == 137)) {
			if k.Cause == core.KillMachine {
				return k.Cause, "killed because the machine ran out of memory, not at the session's cap of " + size + ": " + KilledText(k.MemKillData)
			}
			return k.Cause, "killed by the memory cap of " + size + ": " + KilledText(k.MemKillData)
		}
	}
	if s.scope != "" && s.killSrc != nil && s.byOomd() {
		return core.KillOomd, "killed by systemd-oomd because the machine was short of memory, not at the session's cap of " + size
	}
	text = "killed by " + signal
	if signal == "" {
		text = "killed by a signal (exit " + strconv.Itoa(exit) + ")"
	}
	text += "; the cause is not known: wavego did not send it"
	switch {
	case s.scope == "" || s.killSrc == nil:
	case s.kills.unread:
		text += ", and the kernel's log could not be read"
	default:
		text += ", and no kill for memory explains it"
	}
	return core.KillUnknown, text
}

// byOomd reports whether systemd-oomd's log says it killed the session, waiting a moment for a log that is behind.
func (s *session) byOomd() bool {
	for i := 0; i < 3; i++ {
		if s.killSrc.oomd(s.scope) {
			return true
		}
		time.Sleep(s.l.logLag)
	}
	return s.killSrc.oomd(s.scope)
}

// died reports whether the session's process ended by SIGKILL or SIGTERM, its own or a wrapper's.
func (s *session) died() bool {
	if s.cmd == nil || s.cmd.ProcessState == nil {
		return false
	}
	if ws, ok := s.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return ws.Signal() == syscall.SIGKILL || ws.Signal() == syscall.SIGTERM
	}
	c := s.cmd.ProcessState.ExitCode()
	return c == 137 || c == 143
}

// shellCommand is one shell command of a session.
type shellCommand struct {
	id, text string // its tool call, and the command
	// background: its call returns at once and it runs on, so it is never seen to end.
	background bool
	ended      bool // the call returned
	failed     bool // with an error
	old        bool // it had returned before the last look at the kills
}

// commandLog keeps the last shell commands of a session, whole, for the kill they may cause.
type commandLog struct {
	mu   sync.Mutex // the stream's goroutine adds, the supervising one reads
	last []*shellCommand
}

const (
	commandsKept = 5   // how many commands that returned before the last look are kept
	commandsMost = 200 // how many are kept at all, for a session nobody looks at
)

func (l *commandLog) add(id, c string, background bool) {
	if c = strings.TrimSpace(c); c == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last = append(l.last, &shellCommand{id: id, text: clipMiddle(c, 1200), background: background})
	l.last = l.last[max(len(l.last)-commandsMost, 0):]
}

func (l *commandLog) returned(id string, failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.last {
		if c.id == id && !c.background {
			c.ended, c.failed = true, failed
		}
	}
}

// looked says that the kills so far are recorded: a command that has returned by now caused none of the next ones.
func (l *commandLog) looked() {
	l.mu.Lock()
	defer l.mu.Unlock()
	old := 0
	for _, c := range l.last {
		if c.old = c.ended; c.old {
			old++
		}
	}
	l.last = slices.DeleteFunc(l.last, func(c *shellCommand) bool {
		if !c.old || old <= commandsKept {
			return false
		}
		old--
		return true
	})
}

// of returns the command a killed process most likely came from, the zero one when none is known. Those that ran
// since the last look come before older ones, then those that name the process before the others. Of several left, it
// is one that had a kill already (by killed), then one that failed, one that still runs, and the newest.
func (l *commandLog) of(process string, killed map[string]int) shellCommand {
	l.mu.Lock()
	defer l.mu.Unlock()
	var best *shellCommand
	top := -1
	for _, c := range l.last {
		score := 0
		for _, is := range []bool{!c.old, process != "" && strings.Contains(c.text, process), killed[c.id] > 0, c.ended && c.failed, !c.ended} {
			score *= 2
			if is {
				score++
			}
		}
		if score >= top {
			best, top = c, score
		}
	}
	if best == nil {
		return shellCommand{}
	}
	return *best
}

// clipMiddle cuts s to n characters in its middle: the start says what a command is, and the program that used
// the memory is often at its end.
func clipMiddle(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	head := n / 3
	return string(r[:head]) + " [...] " + string(r[len(r)-(n-head):])
}

// SystemdVersion returns the version of the user's running systemd manager, 0 when it cannot be read.
func SystemdVersion() int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "systemctl", "--user", "show", "-p", "Version", "--value")
	cmd.Env = mem.SessionEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return 0
	}
	return parseSystemdVersion(string(out))
}

// parseSystemdVersion reads the leading number of "259.9-0ubuntu0.1" or "v259"; 0 when there is none.
func parseSystemdVersion(s string) int {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	n, _ := strconv.Atoi(s[:i])
	return n
}
