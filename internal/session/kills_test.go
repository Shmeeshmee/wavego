package session

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

const demoScope = "wavego-demo-2_1-0a1b2c3d.scope"

func kernelSample(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../testdata/memory/kernel-cap-kill.log")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// machineKill is the kernel's log of a kill of a process of scope for the machine's memory, not a group's.
func machineKill(scope, process string, pid int) string {
	return "oom-kill:constraint=CONSTRAINT_NONE,nodemask=(null),cpuset=user.slice,mems_allowed=0,global_oom,task_memcg=/user.slice/app.slice/" +
		scope + ",task=" + process + ",pid=" + strconv.Itoa(pid) + ",uid=1000\n" +
		"Out of memory: Killed process " + strconv.Itoa(pid) + " (" + process + ") total-vm:9000kB, anon-rss:3145728kB, file-rss:0kB, shmem-rss:0kB, UID:1000\n"
}

func TestKernelKills(t *testing.T) {
	log := kernelSample(t)
	got := kernelKills(log, demoScope)
	if len(got) != 1 || got[0] != (kernelKill{process: "validate", pid: 4231, bytes: (8301140 + 36) << 10, own: true}) {
		t.Fatalf("kills = %+v", got)
	}
	// Only the exact name of the scope counts.
	for _, other := range []string{"", "wavego-demo-2_1-0a1b2c3e.scope", "demo-2_1-0a1b2c3d.scope", "wavego-demo-2_1-0a1b2c3d", "app"} {
		if got := kernelKills(log, other); len(got) != 0 {
			t.Errorf("scope %q: %+v", other, got)
		}
	}
	both := kernelKills(log+machineKill(demoScope, "a,pid=1,b", 77)+machineKill("other.scope", "x", 78), demoScope)
	if len(both) != 2 || both[1] != (kernelKill{process: "a,pid=1,b", pid: 77, bytes: 3 << 30}) {
		t.Fatalf("with a machine-wide kill: %+v", both)
	}
}

func TestOomdKilled(t *testing.T) {
	line := "Killed /user.slice/app.slice/" + demoScope + " due to memory pressure for /user.slice being 65.00% > 50.00%"
	if !oomdKilled(line, demoScope) {
		t.Error("its own kill is not seen")
	}
	// The second path is the group whose pressure it was, not the one that was killed.
	if oomdKilled("Killed /user.slice/other.scope due to memory pressure for /user.slice/"+demoScope, demoScope) || oomdKilled("", demoScope) {
		t.Error("another group's kill counts")
	}
}

func TestReadMemEvents(t *testing.T) {
	p := filepath.Join(t.TempDir(), "memory.events")
	if _, ok := readMemEvents(p); ok {
		t.Fatal("a missing file reads")
	}
	if err := os.WriteFile(p, []byte("low 0\nhigh 0\nmax 40\noom 2\noom_kill 3\noom_group_kill 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ev, ok := readMemEvents(p); !ok || ev != (memEvents{oom: 2, oomKill: 3}) {
		t.Fatalf("%+v %v", ev, ok)
	}
}

func TestSystemdVersion(t *testing.T) {
	for in, want := range map[string]int{"259.9-0ubuntu0.1\n": 259, "252.22-1~deb12u1": 252, "v253-rc1": 253, "": 0, "n/a": 0} {
		if got := parseSystemdVersion(in); got != want {
			t.Errorf("%q = %d, want %d", in, got, want)
		}
	}
}

// fakeKills is a machine whose cgroup counters and logs a test sets.
type fakeKills struct {
	mu       sync.Mutex
	ev       memEvents
	live     bool
	log      func(scope string) string
	unread   bool
	oomdKill bool
	behind   int   // how many more reads of the log do not show its kills yet
	total    int64 // the machine's count of kills; below 0: it cannot be read
}

func (k *fakeKills) set(f func(k *fakeKills)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	f(k)
}

func (k *fakeKills) source() *killSource {
	return &killSource{
		events: func(int, string) (memEvents, bool) {
			k.mu.Lock()
			defer k.mu.Unlock()
			return k.ev, k.live
		},
		total: func() (int64, bool) {
			k.mu.Lock()
			defer k.mu.Unlock()
			return k.total, k.total >= 0
		},
		kernel: func(scope string) ([]kernelKill, bool) {
			k.mu.Lock()
			defer k.mu.Unlock()
			if k.unread || k.log == nil {
				return nil, !k.unread
			}
			if k.behind > 0 {
				k.behind--
				return nil, true
			}
			return kernelKills(k.log(scope), scope), true
		},
		oomd: func(string) bool {
			k.mu.Lock()
			defer k.mu.Unlock()
			return k.oomdKill
		},
	}
}

// capKills is the sample's log for scope, once per pid.
func capKills(t *testing.T, pids ...string) func(scope string) string {
	text := kernelSample(t)
	return func(scope string) string {
		var b strings.Builder
		for _, p := range pids {
			b.WriteString(strings.NewReplacer(demoScope, scope, "4231", p).Replace(text))
		}
		return b.String()
	}
}

// cappedFixture is a fixture whose sessions run in a scope made by a stand-in for systemd-run.
func cappedFixture(t *testing.T, script string, survives bool, k *fakeKills) *fixture {
	t.Helper()
	bin := t.TempDir()
	fake := "#!/bin/sh\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "systemd-run"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	f := newFixture(t, script)
	f.l.cfg.Memory.Cap = true
	f.l.scopes = func() (bool, string) { return true, "" }
	f.l.survives = func() bool { return survives }
	f.l.kills = k.source
	return f
}

const validateCall = `{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go run ./cmd/gensamples; go run ./cmd/validate"}}]}}`

// waitGo makes a stub wait until the test lets it go on.
const waitGo = "\nwhile [ ! -e go ]; do sleep 0.01; done\n"

func (f *fixture) letGo() {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "go"), nil, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) memKills() []core.MemKillData {
	f.t.Helper()
	var out []core.MemKillData
	for _, e := range f.rec.of(core.EvMemKill) {
		var d core.MemKillData
		if err := e.Decode(&d); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

// poll moves the clock one look at the cgroup on, once the session waits for it: that look's timer is set beside the
// stall clock's, so one waiter alone says nothing.
func (f *fixture) poll() {
	f.t.Helper()
	f.waiters(2)
	f.clock.Advance(oomPoll)
}

// TestSessionSurvivesAChildsKill: a child killed at the cap is recorded and told to the session, which ends well.
func TestSessionSurvivesAChildsKill(t *testing.T) {
	k := &fakeKills{live: true}
	f := cappedFixture(t, "echo '"+validateCall+"'"+waitGo+"cat "+sample("stream-sample.jsonl"), true, k)
	s := f.start(core.SessionSpec{MemMax: 8 << 30})
	f.streamed()
	until(t, func() bool { return len(f.rec.of(core.EvToolStarted)) == 1 })
	k.set(func(k *fakeKills) { k.ev, k.log = memEvents{oom: 1, oomKill: 1}, capKills(t, "4231") })
	f.poll()
	until(t, func() bool { return len(f.memKills()) == 1 })
	want := core.MemKillData{Cause: core.KillCap, Cap: 8 << 30, Process: "validate", PID: 4231, Bytes: (8301140 + 36) << 10,
		Command: "go run ./cmd/gensamples; go run ./cmd/validate", N: 1, OfCommand: 1}
	if got := f.memKills()[0]; got != want {
		t.Errorf("mem.kill = %+v, want %+v", got, want)
	}
	told, _ := os.ReadFile(filepath.Join(f.dir, "run", KillsFile))
	for _, want := range []string{"command 1 of 3, its kill 1", "validate (pid 4231) had 7.9G", "cap of 8G", "go run ./cmd/validate", "Do not run such a command again unchanged"} {
		if !strings.Contains(string(told), want) {
			t.Errorf("%s lacks %q:\n%s", KillsFile, want, told)
		}
	}
	f.letGo()
	if r := f.wait(s); r.OOM || r.Error != "" || r.Exit != 0 || r.CapKills != 1 || r.KillCause != "" {
		t.Errorf("result %+v; want a good end with one kill on record", r)
	}
	if n := len(f.memKills()); n != 1 {
		t.Errorf("%d kills recorded, want 1: the log's line was counted again", n)
	}
}

// TestLateLogNamesTheKill: the kernel's log can show a kill seconds after the cgroup counted it.
func TestLateLogNamesTheKill(t *testing.T) {
	t.Run("while the session runs", func(t *testing.T) {
		k := &fakeKills{live: true}
		f := cappedFixture(t, "echo '"+validateCall+"'"+waitGo, true, k)
		s := f.start(core.SessionSpec{MemMax: 8 << 30})
		f.streamed()
		// Both reads of the first look come too early.
		k.set(func(k *fakeKills) { k.ev, k.log, k.behind = memEvents{oom: 1, oomKill: 1}, capKills(t, "4231"), 2 })
		f.poll()
		f.waiters(2)
		if n := len(f.memKills()); n != 0 {
			t.Errorf("%d kills recorded before the log names the process", n)
		}
		f.poll()
		until(t, func() bool { return len(f.memKills()) == 1 })
		if got := f.memKills()[0]; got.Process != "validate" || got.N != 1 {
			t.Errorf("mem.kill = %+v", got)
		}
		f.letGo()
		if r := f.wait(s); r.CapKills != 1 {
			t.Errorf("result %+v", r)
		}
	})
	t.Run("a log that never shows it", func(t *testing.T) {
		k := &fakeKills{live: true}
		f := cappedFixture(t, "echo '"+validateCall+"'"+waitGo, true, k)
		s := f.start(core.SessionSpec{MemMax: 8 << 30})
		f.streamed()
		k.set(func(k *fakeKills) { k.ev = memEvents{oom: 1, oomKill: 1} })
		f.poll()
		f.poll()
		until(t, func() bool { return len(f.memKills()) == 1 })
		if got := f.memKills()[0]; got.Process != "" || got.Cause != core.KillCap {
			t.Errorf("mem.kill = %+v", got)
		}
		f.letGo()
		f.wait(s)
	})
	for name, c := range map[string]struct {
		script   string
		survives bool
		oom      bool
	}{
		"after a good end":              {"while [ ! -e go ]; do sleep 0.01; done", true, false},
		"after the kill that ended it":  {"while [ ! -e go ]; do sleep 0.01; done; exit 143", false, true},
		"after a kill of claude itself": {"while [ ! -e go ]; do sleep 0.01; done; exit 137", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			k := &fakeKills{}
			f := cappedFixture(t, c.script, c.survives, k)
			s := f.start(core.SessionSpec{MemMax: 8 << 30})
			k.set(func(k *fakeKills) { k.total, k.log, k.behind = 1, capKills(t, "4231"), endLooks-1 })
			f.letGo()
			r := f.wait(s)
			if kills := f.memKills(); r.CapKills != 1 || r.OOM != c.oom || len(kills) != 1 || kills[0].Process != "validate" {
				t.Errorf("result %+v, kills %+v", r, kills)
			}
		})
	}
	// Without a kill on the machine nothing is waited for.
	k := &fakeKills{log: capKills(t, "4231"), behind: 3}
	f := cappedFixture(t, "exit 143", true, k)
	f.wait(f.start(core.SessionSpec{MemMax: 8 << 30}))
	if k.behind != 2 {
		t.Errorf("the log was read %d times, want once", 3-k.behind)
	}
}

func TestReadCounter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "vmstat")
	if err := os.WriteFile(p, []byte("oom_kill_x 1\noom_kill 431\npgfault 9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, ok := readCounter(p, "oom_kill"); !ok || n != 431 {
		t.Errorf("%d %v", n, ok)
	}
	for _, c := range [][2]string{{p, "oom"}, {p + "x", "oom_kill"}} {
		if _, ok := readCounter(c[0], c[1]); ok {
			t.Errorf("%v reads", c)
		}
	}
}

// bash is the stream's line of a shell command.
func bash(id, command string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"id":"m-%s","content":[{"type":"tool_use","id":"%s","name":"Bash","input":{"command":"%s"}}]}}`, id, id, command)
}

// capKill is a kill of the sample's log with another process.
type capKill struct{ process, pid string }

// hit makes the cgroup and the log show kills, of all so far, and looks at them.
func (f *fixture) hit(k *fakeKills, kills ...capKill) {
	f.t.Helper()
	text := kernelSample(f.t)
	k.set(func(k *fakeKills) {
		k.ev = memEvents{oom: int64(len(kills)), oomKill: int64(len(kills))}
		k.log = func(scope string) string {
			var b strings.Builder
			for _, c := range kills {
				b.WriteString(strings.NewReplacer(demoScope, scope, "4231", c.pid, "validate", c.process).Replace(text))
			}
			return b.String()
		}
	})
	f.poll()
	until(f.t, func() bool { return len(f.memKills()) == len(kills) })
}

// TestKillsCountPerCommand: all kills of one tool call count as one, and the third command that hits the cap stops
// the session.
func TestKillsCountPerCommand(t *testing.T) {
	k := &fakeKills{live: true}
	f := cappedFixture(t, "echo '"+bash("a", "make -j alpha")+"'; echo '"+bash("b", "./beta")+"'; echo '"+bash("c", "./gamma")+"'; exec sleep 60", true, k)
	s := f.start(core.SessionSpec{MemMax: 8 << 30})
	until(t, func() bool { return len(f.rec.of(core.EvToolStarted)) == 3 })
	kills := []capKill{{"alpha", "11"}, {"alpha", "12"}, {"alpha", "13"}, {"alpha", "14"}}
	f.hit(k, kills...)
	kills = append(kills, capKill{"alpha", "15"}, capKill{"beta", "16"})
	f.hit(k, kills...)
	f.waiters(2) // the look is over
	select {
	case <-f.terms:
		t.Fatal("two commands stopped the session")
	default:
	}
	f.hit(k, append(kills, capKill{"gamma", "17"})...)
	f.term()
	r := f.wait(s)
	if !r.OOM || r.KillCause != core.KillCap || r.CapKills != 7 || r.Error != "stopped after 3 commands hit the memory cap of 8G; the last: gamma (pid 17) had 7.9G" {
		t.Errorf("result %+v", r)
	}
	var got []string
	for _, d := range f.memKills() {
		got = append(got, fmt.Sprintf("%s %d.%d", d.Process, d.N, d.OfCommand))
	}
	if want := "alpha 1.1, alpha 1.2, alpha 1.3, alpha 1.4, alpha 1.5, beta 2.1, gamma 3.1"; strings.Join(got, ", ") != want {
		t.Errorf("kills %v, want %s", got, want)
	}
}

// TestRespawningRunawayStops: one command whose process starts again after each kill does not go on for ever.
func TestRespawningRunawayStops(t *testing.T) {
	k := &fakeKills{live: true}
	f := cappedFixture(t, "echo '"+bash("a", "while true; do ./validate; done")+"'; exec sleep 60", true, k)
	s := f.start(core.SessionSpec{MemMax: 8 << 30})
	until(t, func() bool { return len(f.rec.of(core.EvToolStarted)) == 1 })
	var kills []capKill
	for i := 1; i <= MaxCommandKills; i++ {
		if kills = append(kills, capKill{"validate", strconv.Itoa(100 + i)}); i == MaxCommandKills-1 {
			f.hit(k, kills...)
			f.waiters(2)
			select {
			case <-f.terms:
				t.Fatalf("stopped at kill %d of one command", i)
			default:
			}
		}
	}
	f.hit(k, kills...)
	f.term()
	if r := f.wait(s); !r.OOM || r.CapKills != 10 || r.Error != "stopped after one command caused 10 kills at the memory cap of 8G; the last: validate (pid 110) had 7.9G" {
		t.Errorf("result %+v", r)
	}
}

// TestStopNamesTheLastCapKill: a machine-wide kill seen in the same look is not named as the one at the cap.
func TestStopNamesTheLastCapKill(t *testing.T) {
	k := &fakeKills{live: true}
	f := cappedFixture(t, "echo '{}'; exec sleep 60", true, k)
	s := f.start(core.SessionSpec{MemMax: 8 << 30})
	f.streamed()
	k.set(func(k *fakeKills) {
		k.ev = memEvents{oom: 3, oomKill: 4}
		k.log = func(scope string) string {
			return capKills(t, "1", "2", "3")(scope) + "\n" + machineKill(scope, "node", 9)
		}
	})
	f.poll()
	f.term()
	if r := f.wait(s); r.CapKills != 3 || !strings.HasSuffix(r.Error, "the last: validate (pid 3) had 7.9G") {
		t.Errorf("result %+v", r)
	}
}

// TestKillsWithoutACommand: with no command known each kill counts on its own, so the session still stops.
func TestKillsWithoutACommand(t *testing.T) {
	k := &fakeKills{live: true}
	f := cappedFixture(t, "echo '{}'; exec sleep 60", true, k)
	s := f.start(core.SessionSpec{MemMax: 8 << 30})
	f.streamed()
	f.hit(k, capKill{"x", "1"}, capKill{"x", "2"}, capKill{"x", "3"})
	f.term()
	if r := f.wait(s); !r.OOM || r.CapKills != 3 || !strings.HasPrefix(r.Error, "stopped after 3 commands") {
		t.Errorf("result %+v", r)
	}
}

// TestKillsCommand: which command a kill is counted for.
func TestKillsCommand(t *testing.T) {
	for _, c := range []struct {
		name, process, want string
		killed              map[string]int
		log                 func(l *commandLog)
	}{
		{"none", "validate", "", nil, func(l *commandLog) {}},
		{"the one that names it", "validate", "a", nil, func(l *commandLog) {
			l.add("a", "./validate", false)
			l.add("b", "./other", false)
		}},
		{"the one that failed, not the next", "cc1", "a", nil, func(l *commandLog) {
			l.add("a", "make", false)
			l.returned("a", true)
			l.add("b", "ls", false)
		}},
		{"one of an earlier look only without another", "validate", "b", nil, func(l *commandLog) {
			l.add("a", "./validate", false)
			l.returned("a", true)
			l.looked()
			l.add("b", "make check", false)
		}},
		{"one in the background still runs", "validate", "a", nil, func(l *commandLog) {
			l.add("a", "./validate", true)
			l.returned("a", false)
			l.looked()
			l.add("b", "make check", false)
		}},
		{"one with kills before", "cc1", "a", map[string]int{"a": 2}, func(l *commandLog) {
			l.add("a", "make", false)
			l.add("b", "make docs", false)
		}},
	} {
		var l commandLog
		c.log(&l)
		if got := l.of(c.process, c.killed).id; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	var l commandLog
	l.add("open", "sleep 100", false)
	for i := range 20 {
		l.add(strconv.Itoa(i), "ls", false)
		l.returned(strconv.Itoa(i), false)
	}
	if l.looked(); len(l.last) != commandsKept+1 || l.last[0].id != "open" {
		t.Errorf("%d commands kept", len(l.last))
	}
}

// TestKillTheReasonIsReal: what ended a session is the cap only when something says so.
func TestKillTheReasonIsReal(t *testing.T) {
	for _, c := range []struct {
		name, script string
		survives     bool
		kills        *fakeKills
		signal       string
		oom          bool
		cause, text  string
		n            int
	}{
		{"missed poll, old systemd", "exit 143", false, &fakeKills{log: capKills(t, "4231")}, "", true, core.KillCap,
			"killed by the memory cap of 8G: validate (pid 4231) had 7.9G", 1},
		{"unreadable log, live cgroup", "exit 143", false, &fakeKills{live: true, ev: memEvents{oom: 1, oomKill: 1}, unread: true}, "", true, core.KillCap,
			"killed by the memory cap of 8G: the process is not known", 1},
		{"unreadable log, cgroup gone", "kill -9 $$", true, &fakeKills{unread: true}, "SIGKILL", false, core.KillUnknown,
			"killed by SIGKILL; the cause is not known: wavego did not send it, and the kernel's log could not be read", 0},
		{"machine out of memory", "exit 143", false, &fakeKills{log: func(s string) string { return machineKill(s, "node", 9) }}, "", false, core.KillMachine,
			"killed because the machine ran out of memory, not at the session's cap of 8G: node (pid 9) had 3G", 0},
		{"machine out of memory, unreadable log", "exit 143", false, &fakeKills{live: true, ev: memEvents{oomKill: 1}, unread: true}, "", false, core.KillMachine,
			"killed because the machine ran out of memory", 0},
		{"systemd-oomd", "kill -9 $$", true, &fakeKills{oomdKill: true}, "SIGKILL", false, core.KillOomd, "killed by systemd-oomd", 0},
		{"nothing explains it", "kill -9 $$", true, &fakeKills{}, "SIGKILL", false, core.KillUnknown, "no kill for memory explains it", 0},
		{"a child's kill does not explain the session's end", "exit 143", true, &fakeKills{log: capKills(t, "4231")}, "", false, core.KillUnknown,
			"the cause is not known", 1},
		{"its own failure", "exit 3", true, &fakeKills{log: capKills(t, "4231")}, "", false, "", "claude exited 3", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := cappedFixture(t, c.script, c.survives, c.kills)
			r := f.wait(f.start(core.SessionSpec{MemMax: 8 << 30}))
			if r.OOM != c.oom || r.KillCause != c.cause || r.Signal != c.signal || r.CapKills != c.n || !strings.Contains(r.Error, c.text) {
				t.Errorf("result %+v; want oom %v, cause %q, %d kills, %q", r, c.oom, c.cause, c.n, c.text)
			}
			var d core.SessionExitedData
			if ex := f.rec.of(core.EvSessionExited); len(ex) != 1 || ex[0].Decode(&d) != nil || d.KillCause != c.cause || d.OOM != c.oom {
				t.Errorf("session.exited %+v", d)
			}
		})
	}
}

// TestSessionItselfKilledAtTheCap: with OOMPolicy=continue the cap ends a session only when claude is the process killed.
func TestSessionItselfKilledAtTheCap(t *testing.T) {
	k := &fakeKills{}
	f := cappedFixture(t, "echo $$ > pid"+waitGo+"kill -9 $$", true, k)
	s := f.start(core.SessionSpec{MemMax: 8 << 30})
	until(t, func() bool { b, _ := os.ReadFile(filepath.Join(f.dir, "pid")); return len(b) > 0 })
	k.set(func(k *fakeKills) { k.log = capKills(t, strconv.Itoa(s.PID())) })
	f.letGo()
	if r := f.wait(s); !r.OOM || r.Signal != "SIGKILL" || !strings.HasPrefix(r.Error, "killed by the memory cap of 8G: ") {
		t.Errorf("result %+v", r)
	}
}

// TestOwnStopIsNotTheCap: a session wavego stopped, as the pressure guard does, is not blamed on a kill it also had.
func TestOwnStopIsNotTheCap(t *testing.T) {
	k := &fakeKills{live: true, ev: memEvents{oom: 1, oomKill: 1}, log: capKills(t, "4231")}
	f := cappedFixture(t, "echo '"+validateCall+"'; exec sleep 60", false, k)
	s := f.start(core.SessionSpec{MemMax: 8 << 30})
	f.streamed()
	s.Stop(TermGrace)
	if r := f.wait(s); r.OOM || r.KillCause != "" || r.Signal != "SIGTERM" || r.CapKills != 1 {
		t.Errorf("result %+v", r)
	}
}

// needsRealScopes skips a test that makes real scopes where it cannot.
func needsRealScopes(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("uses systemd where there is one; skipped with -short")
	}
	if ok, why := ScopeCheck(); !ok {
		t.Skip("no memory-capped scope: " + why)
	}
	if v := SystemdVersion(); v < SurviveSystemd {
		t.Skipf("systemd %d has no OOMPolicy for scopes", v)
	}
	if _, err := exec.LookPath("journalctl"); err != nil {
		t.Skip("no journalctl")
	}
	if _, ok := journal("-k"); !ok {
		t.Skip("the kernel's log cannot be read")
	}
}

// TestRealScopeSurvives: in a real scope only the runaway child dies, and the kernel's log names it.
func TestRealScopeSurvives(t *testing.T) {
	needsRealScopes(t)
	f := newFixture(t, "dd if=/dev/zero of=/dev/null bs=512M count=1\necho $? > child.txt\ncat "+sample("stream-sample.jsonl"))
	f.l = NewLauncher(f.l.cfg).(*launcher)
	f.l.cfg.Memory = config.Memory{Cap: true}
	r := f.wait(f.start(core.SessionSpec{MemMax: 64 << 20, Scope: "wavego-test-survive.scope"}))
	if child, _ := os.ReadFile(filepath.Join(f.dir, "child.txt")); string(child) != "137\n" {
		t.Errorf("the child ended with %q, want 137", child)
	}
	if r.Error != "" || r.OOM || r.CapKills != 1 {
		t.Errorf("result %+v; want a good end and one kill", r)
	}
	if k := f.memKills(); len(k) != 1 || k[0].Process != "dd" || k[0].Cause != core.KillCap || k[0].Bytes < 32<<20 {
		t.Errorf("mem.kill %+v", k)
	}
}
