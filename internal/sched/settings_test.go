package sched

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// TestMain points config.Path at a file no test has written, so that no test reads the real config file.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "wavego-sched-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("WAVEGO_CONFIG", filepath.Join(dir, "absent", "config.toml"))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// liveConfig is a config file the supervisor watches; each write gets a later modification time.
type liveConfig struct {
	t    *testing.T
	path string
	k    int
}

// baseConfig is the world's config as a file: the defaults with memory.cap off.
const baseConfig = "[memory]\ncap = false\n"

func newLiveConfig(t *testing.T, text string) *liveConfig {
	t.Helper()
	c := &liveConfig{t: t, path: filepath.Join(t.TempDir(), "config.toml")}
	t.Setenv("WAVEGO_CONFIG", c.path)
	c.write(text)
	return c
}

func (c *liveConfig) write(text string) {
	c.t.Helper()
	if err := os.WriteFile(c.path, []byte(text), 0o644); err != nil {
		c.t.Fatal(err)
	}
	c.k++
	at := time.Date(2026, 12, 4, 9, 0, c.k, 0, time.UTC)
	if err := os.Chtimes(c.path, at, at); err != nil {
		c.t.Fatal(err)
	}
}

// settingsRunner is a created run whose loop has not started, watching the config file as the loop does.
func settingsRunner(t *testing.T, w *world, o Options) *runner {
	t.Helper()
	r, err := prepare(w.deps(), o, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.create(); err != nil {
		t.Fatal(err)
	}
	r.watchSettings()
	return r
}

func settingsEvents(t *testing.T, w *world) [][]string {
	t.Helper()
	var out [][]string
	for _, e := range eventsOf(t, w.store.only(t), core.EvSettingsChanged) {
		var d core.SettingsChangedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d.Keys)
	}
	return out
}

// realQueue opens the machine-wide queue in a temporary home with the world's memory and clock.
func realQueue(t *testing.T, w *world, m config.Memory) *queue.Queue {
	t.Helper()
	q, err := queue.OpenOptions(t.TempDir(), m, w.mem, queue.Options{Clock: w.clock})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	return q
}

// A changed max_sessions lets a waiting session start, with no restart, and gives one settings.changed.
func TestLiveMaxSessionsStartsWaitingSession(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	w.launc.gate = true
	cfg := newLiveConfig(t, baseConfig+"max_sessions = 1\n")
	m := w.deps().Cfg.Memory
	m.MaxSessions = 1
	q := realQueue(t, w, m)
	w.tune = func(d *Deps) { d.Cfg.Memory = m; d.Queue = q }
	ch := w.start(w.opts())
	until(t, "1.1 started", func() bool { return w.launc.started() == 1 })
	until(t, "1.2 waits for max_sessions", func() bool {
		ls, _ := q.Snapshot()
		return len(ls) == 2 && strings.HasPrefix(ls[1].Reason, "max_sessions")
	})
	for i := 0; i < 3; i++ {
		w.clock.Advance(admitPoll)
		time.Sleep(5 * time.Millisecond)
	}
	if n := w.launc.started(); n != 1 {
		t.Fatalf("%d sessions started under max_sessions = 1", n)
	}

	cfg.write(baseConfig + "max_sessions = 2\n")
	advanceUntil(t, w, "1.2 started", func() bool { return w.launc.started() == 2 })
	if got := settingsEvents(t, w); !reflect.DeepEqual(got, [][]string{{"memory.max_sessions"}}) {
		t.Errorf("settings.changed %v", got)
	}
	w.launc.finish("1.1")
	w.launc.finish("1.2")
	w.finishWhenStarted(t, "batch-1")
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
}

// A changed reserve is used by the queue's next decision.
func TestLiveReserveNextDecision(t *testing.T) {
	w := newWorld(t, "1.1")
	cfg := newLiveConfig(t, baseConfig+"reserve = \"45G\"\n")
	m := w.deps().Cfg.Memory
	m.Reserve = 45 << 30 // 48 GB available - 45 GB: a 6 GB estimate does not fit
	q := realQueue(t, w, m)
	w.tune = func(d *Deps) { d.Cfg.Memory = m; d.Queue = q }
	ch := w.start(w.opts())
	until(t, "1.1 waits for memory", func() bool {
		ls, _ := q.Snapshot()
		return len(ls) == 1 && strings.HasPrefix(ls[0].Reason, "memory")
	})
	cfg.write(baseConfig + "reserve = \"8G\"\n")
	// >= 1: the session is not gated, so the run's integration session may already have started too.
	advanceUntil(t, w, "1.1 started", func() bool { return w.launc.started() >= 1 })
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if got := settingsEvents(t, w); !reflect.DeepEqual(got, [][]string{{"memory.reserve"}}) {
		t.Errorf("settings.changed %v", got)
	}
}

// A changed floor is used by the next memory sample: the pressure guard stops a session under the new floor.
func TestLiveFloorNextSample(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.gate = true
	cfg := newLiveConfig(t, baseConfig)
	w.mem.setAvail(3 << 30) // above the 2 GB floor
	ch := w.start(w.opts())
	until(t, "1.1 started", func() bool { return w.launc.started() == 1 })
	for i := 0; i < 3; i++ {
		w.clock.Advance(samplePeriod)
		time.Sleep(5 * time.Millisecond)
	}
	if w.launc.stopped("1.1") {
		t.Fatal("stopped above the floor")
	}
	cfg.write(baseConfig + "floor = \"4G\"\n")
	advanceUntil(t, w, "the pressure stop", func() bool { return w.launc.stopped("1.1") })
	mp := eventsOf(t, w.store.only(t), core.EvMemPressure)
	if len(mp) != 1 {
		t.Fatalf("%d mem.pressure events", len(mp))
	}
	var d core.MemPressureData
	_ = mp[0].Decode(&d)
	if d.Floor != 4<<30 {
		t.Errorf("floor %d, want 4 GB", d.Floor)
	}
	w.stopAll(t, ch)
}

// stopAll ends a run by the second interrupt.
func (w *world) stopAll(t *testing.T, ch <-chan error) {
	t.Helper()
	w.ints <- Interrupt{Now: true}
	if err := w.wait(ch); err == nil {
		t.Fatal("the stopped run reported success")
	}
}

// run.max follows the file only when --max was not given.
func TestLiveRunMaxFollowsFileUnlessFlag(t *testing.T) {
	for _, flag := range []int{0, 2} {
		t.Run(fmt.Sprint("max=", flag), func(t *testing.T) {
			w := newWorld(t, "1.1")
			cfg := newLiveConfig(t, baseConfig)
			o := w.opts()
			o.Max = flag
			r := settingsRunner(t, w, o)
			want := r.runMax()
			cfg.write(baseConfig + "[run]\nmax = 7\n")
			r.reloadSettings()
			var keys [][]string
			if flag == 0 {
				want, keys = 7, [][]string{{"run.max"}}
			}
			if got := r.runMax(); got != want {
				t.Errorf("max %d, want %d", got, want)
			}
			if got := settingsEvents(t, w); !reflect.DeepEqual(got, keys) {
				t.Errorf("settings.changed %v, want %v", got, keys)
			}
		})
	}
}

// A larger run.max lets a package that waits for a slot of the run start.
func TestLiveRunMaxStartsWaitingPackage(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	w.launc.gate = true
	cfg := newLiveConfig(t, baseConfig+"[run]\nmax = 1\n")
	w.tune = func(d *Deps) { d.Cfg.Run.Max = 1 }
	ch := w.start(w.opts())
	until(t, "1.1 started", func() bool { return w.launc.started() == 1 })
	for i := 0; i < 3; i++ {
		w.clock.Advance(samplePeriod)
		time.Sleep(5 * time.Millisecond)
	}
	if n := w.launc.started(); n != 1 {
		t.Fatalf("%d sessions started under run.max = 1", n)
	}
	cfg.write(baseConfig + "[run]\nmax = 2\n")
	advanceUntil(t, w, "1.2 started", func() bool { return w.launc.started() == 2 })
	w.launc.finish("1.1")
	w.launc.finish("1.2")
	w.finishWhenStarted(t, "batch-1")
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
}

// run.budget follows the file only when neither --budget nor the plan set one.
func TestLiveBudgetFollowsFileUnlessFlagOrPlan(t *testing.T) {
	for _, tc := range []struct {
		name         string
		flag, inPlan float64
		want         float64
	}{
		{"neither", 0, 0, 25},
		{"flag", 10, 0, 10},
		{"plan", 0, 15, 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, "1.1")
			cfg := newLiveConfig(t, baseConfig)
			o := w.opts()
			o.Budget = tc.flag
			r := settingsRunner(t, w, o)
			if tc.inPlan > 0 {
				r.plan.Budget, r.budget = tc.inPlan, tc.inPlan
			}
			cfg.write(baseConfig + "[run]\nbudget = 25.0\n")
			r.reloadSettings()
			if got := r.runBudget(); got != tc.want {
				t.Errorf("budget %v, want %v", got, tc.want)
			}
			changed := len(settingsEvents(t, w)) > 0
			if changed != (tc.name == "neither") {
				t.Errorf("settings.changed given: %v", changed)
			}
		})
	}
}

// A resumed run keeps --max and --budget as given, and follows the file when they were not.
func TestLiveGivenFlagsRecorded(t *testing.T) {
	o := Options{All: true}
	m := encodeOptions(o, 3, core.PRNone, false)
	if m["max_given"] != "false" || m["budget_given"] != "false" {
		t.Errorf("options %v", m)
	}
	o.Max = 2
	if m := encodeOptions(o, 2, core.PRNone, true); m["max_given"] != "true" || m["budget_given"] != "true" {
		t.Errorf("options %v", m)
	}
}

// Timeouts apply to the sessions started after the change and not to running ones.
func TestLiveTimeoutsApplyToLaterSessions(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	w.launc.gate = true
	cfg := newLiveConfig(t, baseConfig)
	o := w.opts()
	o.Max = 1
	ch := w.start(o)
	until(t, "1.1 started", func() bool { return w.launc.started() == 1 })
	cfg.write(baseConfig + "[run]\ntimeout = \"30m\"\nidle_timeout = \"5m\"\n")
	advanceUntil(t, w, "the reload", func() bool { return w.has(core.EvSettingsChanged) })
	w.launc.finish("1.1")
	w.finishWhenStarted(t, "1.2")
	w.finishWhenStarted(t, "batch-1")
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	first, second := w.specsOf("1.1")[0], w.specsOf("1.2")[0]
	if dflt := config.Default().Run; first.Timeout != dflt.Timeout || first.IdleTimeout != dflt.StallTimeout {
		t.Errorf("1.1 started with %v/%v, want the defaults %v/%v", first.Timeout, first.IdleTimeout, dflt.Timeout, dflt.StallTimeout)
	}
	if second.Timeout != 30*time.Minute || second.IdleTimeout != 5*time.Minute {
		t.Errorf("1.2 started with %v/%v, want the new 30m/5m", second.Timeout, second.IdleTimeout)
	}
	if got := settingsEvents(t, w); !reflect.DeepEqual(got, [][]string{{"run.stall_timeout", "run.timeout"}}) {
		t.Errorf("settings.changed %v", got)
	}
	// A flag's timeout is not replaced by the file.
	w2 := newWorld(t, "1.1")
	cfg2 := newLiveConfig(t, baseConfig)
	o2 := w2.opts()
	o2.Timeout = time.Hour
	r := settingsRunner(t, w2, o2)
	cfg2.write(baseConfig + "[run]\ntimeout = \"30m\"\n")
	r.reloadSettings()
	if r.timeout() != time.Hour {
		t.Errorf("timeout %v, want the flag's hour", r.timeout())
	}
}

// One settings.changed per change, naming every key that changed; a write with the same values gives none.
func TestLiveOneEventPerChange(t *testing.T) {
	w := newWorld(t, "1.1")
	cfg := newLiveConfig(t, baseConfig)
	fq := &memQueue{fakeQueue: w.queue}
	w.tune = func(d *Deps) { d.Queue = fq }
	r := settingsRunner(t, w, w.opts())
	r.reloadSettings() // unchanged: nothing
	cfg.write(baseConfig + "max_sessions = 6\nfloor = \"3G\"\n")
	r.reloadSettings()
	r.reloadSettings()
	cfg.write(baseConfig + "max_sessions = 6\nfloor = \"3G\"\n# the same values\n")
	r.reloadSettings()
	cfg.write(baseConfig + "max_sessions = 6\nfloor = \"3G\"\nreserve = \"7G\"\n")
	r.reloadSettings()
	want := [][]string{{"memory.floor", "memory.max_sessions"}, {"memory.reserve"}}
	if got := settingsEvents(t, w); !reflect.DeepEqual(got, want) {
		t.Errorf("settings.changed %v, want %v", got, want)
	}
	if m := r.mem(); m.MaxSessions != 6 || m.Floor != 3<<30 || m.Reserve != 7<<30 {
		t.Errorf("memory %+v", m)
	}
	if len(fq.set) != 2 || fq.set[1].Reserve != 7<<30 {
		t.Errorf("the queue got %+v", fq.set)
	}
}

// memQueue is the fake queue that records SetMemory.
type memQueue struct {
	*fakeQueue
	set []config.Memory
}

func (q *memQueue) SetMemory(m config.Memory) { q.set = append(q.set, m) }

// A config that does not load keeps the old values and warns once.
func TestLiveBadConfigKeepsValuesWarnsOnce(t *testing.T) {
	w := newWorld(t, "1.1")
	cfg := newLiveConfig(t, baseConfig)
	r := settingsRunner(t, w, w.opts())
	before := r.mem()
	cfg.write("[memory]\nmax_sessions = \"many\"\n")
	for i := 0; i < 3; i++ {
		r.reloadSettings()
	}
	if r.mem() != before {
		t.Errorf("memory changed to %+v", r.mem())
	}
	if got := w.warnings("does not load"); len(got) != 1 {
		t.Errorf("%d warnings: %v", len(got), got)
	}
	if w.has(core.EvSettingsChanged) {
		t.Error("settings.changed for a config that does not load")
	}
	// Fixed, it applies.
	cfg.write(baseConfig + "max_sessions = 2\n")
	r.reloadSettings()
	if r.mem().MaxSessions != 2 {
		t.Errorf("max_sessions %d after the fix", r.mem().MaxSessions)
	}
}

// twoContainers gives the fake Docker two containers, one with a log longer than the saved tail.
func twoContainers(w *world) {
	var long strings.Builder
	for i := 1; i <= 700; i++ {
		fmt.Fprintf(&long, "line %d\n", i)
	}
	w.dock.containers = []core.Container{
		{ID: "c1", Name: "tp-1-db-1", Service: "db", Project: "tp-1", Image: "postgres:17", State: "running"},
		{ID: "c2", Name: "tp-1-web-1", Service: "web", Project: "tp-1", Image: "example-app:dev", State: "exited", ExitCode: 1},
	}
	w.dock.logs = map[string][]byte{"c1": []byte(long.String()), "c2": []byte("starting\npanic: boom\n")}
}

// A failed package with two containers leaves containers.json and two logs of at most 500 lines, written
// before its containers are stopped.
func TestSavedContainersOfFailedPackage(t *testing.T) {
	w := newWorld(t, "1.1")
	twoContainers(w)
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1} }
	var atStop []string
	w.dock.onStop = func(string) {
		dir := filepath.Join(w.store.only(t).PkgDir("1.1"), ContainersDir)
		names, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, n := range names {
			atStop = append(atStop, filepath.Base(n))
		}
	}
	err := w.wait(w.start(w.opts()))
	if !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v", err)
	}
	if want := []string{"containers.json", "db.log", "web.log"}; !reflect.DeepEqual(atStop, want) {
		t.Fatalf("files when Stop was called: %v, want %v", atStop, want)
	}
	dir := filepath.Join(w.store.only(t).PkgDir("1.1"), ContainersDir)
	b, err := os.ReadFile(filepath.Join(dir, ContainersFile))
	if err != nil {
		t.Fatal(err)
	}
	var cs []core.Container
	if err := json.Unmarshal(b, &cs); err != nil || len(cs) != 2 || cs[1].Service != "web" || cs[1].ExitCode != 1 {
		t.Fatalf("containers.json %v %+v", err, cs)
	}
	db, _ := os.ReadFile(filepath.Join(dir, "db.log"))
	lines := strings.Split(strings.TrimSuffix(string(db), "\n"), "\n")
	if len(lines) != SavedLogLines || lines[0] != "line 201" || lines[len(lines)-1] != "line 700" {
		t.Errorf("db.log has %d lines, %q to %q", len(lines), lines[0], lines[len(lines)-1])
	}
	if web, _ := os.ReadFile(filepath.Join(dir, "web.log")); string(web) != "starting\npanic: boom\n" {
		t.Errorf("web.log %q", web)
	}
}

// A done package leaves no saved containers.
func TestSavedContainersNotForDone(t *testing.T) {
	w := newWorld(t, "1.1")
	twoContainers(w)
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if _, err := os.Stat(filepath.Join(w.store.only(t).PkgDir("1.1"), ContainersDir)); !os.IsNotExist(err) {
		t.Errorf("a done package has a containers folder: %v", err)
	}
}

// Without Docker a failed package leaves nothing and no warning.
func TestSavedContainersWithoutDocker(t *testing.T) {
	w := newWorld(t, "1.1")
	twoContainers(w)
	w.dock.off = true
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1} }
	if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.store.only(t).PkgDir("1.1"), ContainersDir)); !os.IsNotExist(err) {
		t.Errorf("a containers folder without Docker: %v", err)
	}
	if got := w.warnings("container"); len(got) > 0 {
		t.Errorf("warnings %v", got)
	}
}

func TestLastLines(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"", 3, ""},
		{"a\nb\nc\n", 2, "b\nc\n"},
		{"a\nb", 5, "a\nb\n"},
		{"a\nb\nc", 1, "c\n"},
	} {
		if got := string(lastLines([]byte(tc.in), tc.n)); got != tc.want {
			t.Errorf("lastLines(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}
