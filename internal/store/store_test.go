package store_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

const helperEnv = "WAVEGO_STORE_TEST_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) != "" {
		os.Exit(helper())
	}
	os.Exit(m.Run())
}

// helper emits N warning events to a run, as a second process would, then a run.finished with HELPER_FINISH.
func helper() int {
	home, id := os.Getenv("WAVEGO_HOME"), os.Getenv("HELPER_RUN")
	n, _ := strconv.Atoi(os.Getenv("HELPER_N"))
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()
	r, err := st.OpenRun(id)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	for i := 0; i < n; i++ {
		if err := r.Emit(core.NewEvent(core.EvWarning, core.WarningData{Text: strconv.Itoa(i)})); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if os.Getenv("HELPER_FINISH") != "" {
		if err := r.Emit(core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished})); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return 0
}

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func open(t *testing.T, home string, clk core.Clock, opt store.Options) (*store.Store, *logBuf) {
	t.Helper()
	lb := &logBuf{}
	opt.Clock = clk
	opt.Logger = slog.New(slog.NewTextHandler(lb, nil))
	st, err := store.OpenWith(home, opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, lb
}

func emit(t *testing.T, r core.Run, typ string, batch int, pkg core.PackageID, data any) {
	t.Helper()
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	if err := r.Emit(e); err != nil {
		t.Fatal(err)
	}
}

func TestOpenSatisfiesCoreStore(t *testing.T) {
	t.Parallel()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := store.Open(""); err == nil {
		t.Fatal("Open(\"\") did not fail")
	}
}

func TestSameSecondRunsGetDifferentFolders(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, _ := open(t, home, core.NewFakeClock(t0), store.Options{})
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		r, err := st.CreateRun(core.RunMeta{Repo: "/x/repo", Prefix: "wgo1"})
		if err != nil {
			t.Fatal(err)
		}
		if seen[r.Dir()] || seen[r.ID()] {
			t.Fatalf("run %d reuses %s", i, r.ID())
		}
		seen[r.Dir()], seen[r.ID()] = true, true
		want := "wgo1-" + t0.Local().Format("20060102-150405")
		if !strings.HasPrefix(r.ID(), want) {
			t.Fatalf("id %q, want prefix %q", r.ID(), want)
		}
		if filepath.Dir(r.Dir()) != filepath.Join(home, "projects", "repo", "runs") {
			t.Fatalf("dir %s", r.Dir())
		}
		for _, f := range []string{"run.json", "events.jsonl"} {
			if _, err := os.Stat(filepath.Join(r.Dir(), f)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.CreateRun(core.RunMeta{Repo: "/x/repo"}); err == nil {
		t.Fatal("a run without a prefix was created")
	}
}

func TestProjectNameRule(t *testing.T) {
	t.Parallel()
	st, _ := open(t, t.TempDir(), core.NewFakeClock(t0), store.Options{})
	a, err := st.ProjectName("/one/app")
	if err != nil || a != "app" {
		t.Fatalf("%q %v", a, err)
	}
	b, _ := st.ProjectName("/two/app")
	if !strings.HasPrefix(b, "app-") || len(b) != len("app-")+4 {
		t.Fatalf("second repo named %q", b)
	}
	if a2, _ := st.ProjectName("/one/app"); a2 != a {
		t.Fatalf("first repo renamed to %q", a2)
	}
	if b2, _ := st.ProjectName("/two/app"); b2 != b {
		t.Fatalf("second repo renamed to %q", b2)
	}
	r, _ := st.CreateRun(core.RunMeta{Repo: "/two/app", Prefix: "p"})
	if !strings.Contains(r.Dir(), filepath.Join("projects", b, "runs")) {
		t.Fatalf("run of second repo in %s", r.Dir())
	}
}

func TestEventsInOrderAfterReopen(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clk := core.NewFakeClock(t0)
	st, _ := open(t, home, clk, store.Options{})
	r, _ := st.CreateRun(core.RunMeta{Repo: "/x/repo", Prefix: "p"})
	for i := 0; i < 3; i++ {
		emit(t, r, core.EvWarning, 0, "", core.WarningData{Text: strconv.Itoa(i)})
		clk.Advance(1500 * time.Microsecond)
	}
	st.Close()

	st2, _ := open(t, home, clk, store.Options{})
	r2, err := st2.OpenRun(r.ID())
	if err != nil {
		t.Fatal(err)
	}
	for i := 3; i < 5; i++ {
		emit(t, r2, core.EvWarning, 0, "", core.WarningData{Text: strconv.Itoa(i)})
	}
	ev, err := r2.Events()
	if err != nil {
		t.Fatal(err)
	}
	if len(ev) != 5 {
		t.Fatalf("%d events", len(ev))
	}
	for i, e := range ev {
		var d core.WarningData
		_ = e.Decode(&d)
		if e.Seq != int64(i+1) || d.Text != strconv.Itoa(i) {
			t.Fatalf("event %d: seq %d text %q", i, e.Seq, d.Text)
		}
		if e.Time.Location() != time.UTC || e.Time.Nanosecond()%int(time.Millisecond) != 0 {
			t.Fatalf("time %v not UTC milliseconds", e.Time)
		}
	}
	if _, err := st2.OpenRun("nope"); err == nil || !strings.Contains(err.Error(), "wavego status") {
		t.Fatalf("unknown run: %v", err)
	}
}

func TestTruncatedLastLineIsSkipped(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, lb := open(t, home, core.NewFakeClock(t0), store.Options{})
	r, _ := st.CreateRun(core.RunMeta{Repo: "/x/repo", Prefix: "p"})
	emit(t, r, core.EvWarning, 0, "", core.WarningData{Text: "a"})
	emit(t, r, core.EvWarning, 0, "", core.WarningData{Text: "b"})
	f, _ := os.OpenFile(filepath.Join(r.Dir(), "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"seq":3,"ts":"2026-12-01T10:00:00.000Z","type":"warn`)
	f.Close()

	r2, err := st.OpenRun(r.ID())
	if err != nil {
		t.Fatalf("a torn line failed the open: %v", err)
	}
	ev, err := r2.Events()
	if err != nil || len(ev) != 2 {
		t.Fatalf("%d events, %v", len(ev), err)
	}
	if !strings.Contains(lb.String(), "truncated last line") {
		t.Fatalf("no warning logged: %s", lb.String())
	}
	emit(t, r2, core.EvWarning, 0, "", core.WarningData{Text: "c"})
	ev, _ = r2.Events()
	if len(ev) != 3 || ev[2].Seq != 3 {
		t.Fatalf("after the torn line: %+v", ev)
	}
	if _, err := r2.State(); err != nil {
		t.Fatal(err)
	}
}

func TestStateFoldsEvents(t *testing.T) {
	t.Parallel()
	st, _ := open(t, t.TempDir(), core.NewFakeClock(t0), store.Options{})
	r, _ := st.CreateRun(core.RunMeta{Repo: "/x/repo", Prefix: "p"})
	emit(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: "repo", Batches: [][]core.PackageID{{"1.1"}}})
	emit(t, r, core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone})
	s, err := r.State()
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != core.RunRunning || s.Pkg("1.1").Status != core.PkgDone {
		t.Fatalf("%+v", s)
	}
	if d := r.PkgDir("1.1"); !strings.HasSuffix(d, filepath.Join("packages", "1.1")) {
		t.Fatal(d)
	} else if _, err := os.Stat(d); err != nil {
		t.Fatal(err)
	}
	if d := r.BatchDir(2); !strings.HasSuffix(d, filepath.Join("batches", "2")) {
		t.Fatal(d)
	}
}

func TestHistoryFailureDoesNotFailEmit(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, lb := open(t, home, core.NewFakeClock(t0), store.Options{})
	r, _ := st.CreateRun(core.RunMeta{Repo: "/x/repo", Prefix: "p"})
	if err := os.Mkdir(filepath.Join(home, "history.jsonl"), 0o755); err != nil { // every history write now fails
		t.Fatal(err)
	}
	emit(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: "repo"})
	emit(t, r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped})
	if !strings.Contains(lb.String(), "write the history line failed") {
		t.Fatalf("no warning: %s", lb.String())
	}
	if ev, _ := r.Events(); len(ev) != 2 {
		t.Fatalf("%d events in the file", len(ev))
	}
	// The run is still listed from its folder, and a reindex writes its line.
	os.Remove(filepath.Join(home, "history.jsonl"))
	runs, _ := st.Runs(core.RunFilter{})
	if len(runs) != 1 || runs[0].Status != core.RunStopped {
		t.Fatalf("%+v", runs)
	}
	if n, err := st.Reindex(); err != nil || n != 1 {
		t.Fatalf("reindex %d %v", n, err)
	}
	if h := historyLines(t, home); len(h) != 1 || h[0].ID != r.ID() || h[0].Status != core.RunStopped {
		t.Fatalf("%+v", h)
	}
}

// historyLines decodes history.jsonl as it is on disk, every line in order.
func historyLines(t *testing.T, home string) []store.HistoryLine {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []store.HistoryLine
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var l store.HistoryLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatalf("history line %q: %v", line, err)
		}
		out = append(out, l)
	}
	return out
}

func TestActive(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	os.Mkdir(filepath.Join(repo, ".git"), 0o755)
	st, _ := open(t, t.TempDir(), core.NewFakeClock(t0), store.Options{})
	if _, ok, err := st.Active(repo, "p"); ok || err != nil {
		t.Fatalf("active before any: %v %v", ok, err)
	}
	r, _ := st.CreateRun(core.RunMeta{Repo: repo, Prefix: "p"})
	if err := st.SetActive(repo, "p", r.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "wavego", "p", "active")); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Active(repo, "p")
	if err != nil || !ok || got.ID() != r.ID() {
		t.Fatalf("%v %v", ok, err)
	}
	if err := st.ClearActive(repo, "p"); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearActive(repo, "p"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := st.Active(repo, "p"); ok {
		t.Fatal("still active")
	}
}

// TestProcessesEndRunsAtOnce runs several processes that each emit to their own run and end it at the same
// moment: every run keeps all its events and gets its history line.
func TestProcessesEndRunsAtOnce(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, _ := open(t, home, core.RealClock{}, store.Options{})
	const n, procs = 40, 4
	var runs []core.Run
	for i := 0; i < procs; i++ {
		r, err := st.CreateRun(core.RunMeta{Repo: "/x/repo" + strconv.Itoa(i), Prefix: "p"})
		if err != nil {
			t.Fatal(err)
		}
		runs = append(runs, r)
	}
	var cmds []*exec.Cmd
	var outs []*bytes.Buffer
	for _, r := range runs {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), helperEnv+"=1", "WAVEGO_HOME="+home, "HELPER_RUN="+r.ID(), "HELPER_N="+strconv.Itoa(n),
			"HELPER_FINISH=1")
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds, outs = append(cmds, c), append(outs, &out)
	}
	for i, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatalf("helper %d: %v: %s", i, err, outs[i])
		}
	}
	for _, r := range runs {
		ev, _ := r.Events()
		if len(ev) != n+1 {
			t.Fatalf("run %s: %d events in the file", r.ID(), len(ev))
		}
		for i, e := range ev {
			if e.Seq != int64(i+1) {
				t.Fatalf("seq %d at %d", e.Seq, i)
			}
		}
	}
	lines := historyLines(t, home)
	got := map[string]int{}
	for _, l := range lines {
		got[l.ID]++
	}
	if len(lines) != procs {
		t.Fatalf("%d history lines: %v", len(lines), got)
	}
	for _, r := range runs {
		if got[r.ID()] != 1 {
			t.Fatalf("run %s has %d history lines", r.ID(), got[r.ID()])
		}
	}
}

func TestTwoEmittersOnOneRun(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	st, _ := open(t, home, core.RealClock{}, store.Options{})
	r, _ := st.CreateRun(core.RunMeta{Repo: "/x/repo", Prefix: "p"})
	st2, _ := open(t, home, core.RealClock{}, store.Options{})
	r2, err := st2.OpenRun(r.ID())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, rr := range []core.Run{r, r2} {
		wg.Add(1)
		go func(rr core.Run) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if err := rr.Emit(core.NewEvent(core.EvWarning, core.WarningData{Text: "x"})); err != nil {
					t.Error(err)
				}
			}
		}(rr)
	}
	wg.Wait()
	ev, _ := r.Events()
	if len(ev) != 50 {
		t.Fatalf("%d events", len(ev))
	}
	for i, e := range ev {
		if e.Seq != int64(i+1) {
			t.Fatalf("seq %d at line %d", e.Seq, i+1)
		}
	}
}

// --- the seed and the queries

func seeded(t *testing.T) (string, []string, *store.Store) {
	t.Helper()
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	st, _ := open(t, home, core.NewFakeClock(storetest.Start.Add(10*24*time.Hour)), store.Options{})
	return home, ids, st
}

func TestSeedRuns(t *testing.T) {
	t.Parallel()
	_, ids, st := seeded(t)
	if len(ids) != 4 {
		t.Fatalf("%d ids", len(ids))
	}
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 4 || runs[0].ID != ids[3] || runs[3].ID != ids[0] {
		t.Fatalf("not newest first: %+v", runs)
	}
	r0 := runs[3]
	if r0.Project != storetest.ProjectA || r0.Status != core.RunFinished || r0.Packages != 2 || r0.Done != 2 ||
		r0.Ended.IsZero() || r0.Read || r0.Prefix != "a1" || r0.Repo != storetest.RepoA {
		t.Fatalf("run 0: %+v", r0)
	}
	if r0.Usage.CostUSD < 4.09 || r0.Usage.CostUSD > 4.11 { // 1.5 + 2.5 + 0.1 for the integration
		t.Fatalf("run 0 cost %v", r0.Usage.CostUSD)
	}
	if runs[0].Status != core.RunRunning || !runs[0].Ended.IsZero() || runs[0].Packages != 2 {
		t.Fatalf("running run: %+v", runs[0])
	}
	if got, _ := st.Runs(core.RunFilter{Project: storetest.ProjectB}); len(got) != 2 {
		t.Fatalf("project filter: %d", len(got))
	}
	if got, _ := st.Runs(core.RunFilter{Repo: storetest.RepoA, Limit: 1}); len(got) != 1 || got[0].ID != ids[1] {
		t.Fatalf("repo filter with limit: %+v", got)
	}
	if got, _ := st.Runs(core.RunFilter{Status: core.RunRunning}); len(got) != 1 {
		t.Fatalf("status filter: %d", len(got))
	}
	since := storetest.Start.Add(7 * 24 * time.Hour)
	if got, _ := st.Runs(core.RunFilter{Since: since, Until: since.Add(36 * time.Hour)}); len(got) != 2 {
		t.Fatalf("time filter: %d", len(got))
	}
	if err := st.MarkRead(ids[0]); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Runs(core.RunFilter{Unread: true}); len(got) != 3 {
		t.Fatalf("unread: %d", len(got))
	}
	if err := st.MarkRead("nope"); err == nil {
		t.Fatal("marked an unknown run read")
	}
}

func TestQueryTools(t *testing.T) {
	t.Parallel()
	_, ids, st := seeded(t)
	q := st.Query()
	tools, err := q.Tools(ids[0], "1.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 || tools[0].Name != "Read" || tools[1].Name != "Bash" || !tools[1].Finished || !tools[1].OK ||
		tools[1].Duration != 2*time.Second || tools[0].Pkg != "1.1" || tools[0].Run != ids[0] {
		t.Fatalf("%+v", tools)
	}
	all, _ := q.Tools(ids[0], "")
	if len(all) != 3 {
		t.Fatalf("all tools: %d", len(all))
	}
	open, _ := q.Tools(ids[3], "3.1")
	if len(open) != 1 || open[0].Finished || open[0].Duration != 0 {
		t.Fatalf("running tool: %+v", open)
	}
}

func TestQueryChecks(t *testing.T) {
	t.Parallel()
	_, ids, st := seeded(t)
	c, err := st.Query().Checks(ids[0], "1.1")
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != 2 || c[0].OK || c[0].Exit != 1 || !c[1].OK || c[0].Name != "go test" || c[0].Duration != 4*time.Second ||
		c[0].Log == "" || c[0].Time.IsZero() {
		t.Fatalf("%+v", c)
	}
}

// --- retention

type gcCase struct {
	name     string
	ended    time.Duration // before now; 0: never finished
	read     bool
	pr       bool
	merged   bool
	active   bool
	wantGone bool
}

func TestGC(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	cases := []gcCase{
		{name: "read-8d", ended: 8 * day, read: true, wantGone: true},
		{name: "read-6d", ended: 6 * day, read: true},
		{name: "read-merged-1d", ended: day, read: true, pr: true, merged: true, wantGone: true},
		{name: "read-open-pr-1d", ended: day, read: true, pr: true},
		{name: "unread-merged-1d", ended: day, pr: true, merged: true},
		{name: "unread-31d", ended: 31 * day, wantGone: true},
		{name: "unread-29d", ended: 29 * day},
		{name: "unfinished-60d", read: true},
		{name: "active-read-60d", ended: 60 * day, read: true, active: true},
	}
	home := t.TempDir()
	now := t0.Add(100 * day)
	clk := &setClock{t: t0}
	var asked []string
	merged := func(repo, url string) (bool, error) {
		asked = append(asked, url)
		return strings.HasSuffix(url, "/merged"), nil
	}
	st, _ := open(t, home, clk, store.Options{Merged: merged})
	ids := map[string]string{}
	repo := t.TempDir()
	os.Mkdir(filepath.Join(repo, ".git"), 0o755)
	for _, c := range cases {
		start := now.Add(-c.ended - time.Hour)
		if c.ended == 0 {
			start = now.Add(-60 * day)
		}
		clk.Set(start)
		r, err := st.CreateRun(core.RunMeta{Repo: repo, Prefix: c.name})
		if err != nil {
			t.Fatal(err)
		}
		ids[c.name] = r.ID()
		emit(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Prefix: c.name, Repo: repo})
		if c.pr {
			url := "https://x/pull/open"
			if c.merged {
				url = "https://x/pull/merged"
			}
			emit(t, r, core.EvPROpened, 0, "", core.PROpenedData{URL: url})
		}
		if c.ended != 0 {
			clk.Set(now.Add(-c.ended))
			emit(t, r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
		}
		if c.read {
			if err := st.MarkRead(r.ID()); err != nil {
				t.Fatal(err)
			}
		}
		if c.active {
			st.SetActive(repo, c.name, r.ID())
		}
	}
	var want []string
	for _, c := range cases {
		if c.wantGone {
			want = append(want, ids[c.name])
		}
	}
	sortStrings(want)

	dry, err := st.GC(now, true)
	if err != nil || !reflect.DeepEqual(dry, want) {
		t.Fatalf("dry run: %v %v, want %v", dry, err, want)
	}
	for _, id := range want {
		if r, err := st.OpenRun(id); err != nil || !exists(r.Dir()) {
			t.Fatalf("dry run removed %s", id)
		}
	}
	got, err := st.GC(now, false)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("gc: %v %v, want %v", got, err, want)
	}
	for _, c := range cases {
		dir := filepath.Join(home, "projects", filepath.Base(repo), "runs", ids[c.name])
		if exists(dir) == c.wantGone {
			t.Errorf("%s: folder exists %v", c.name, exists(dir))
		}
	}
	for _, u := range asked {
		if u == "" {
			t.Fatal("asked about an empty url")
		}
	}
	// The rows stay.
	runs, _ := st.Runs(core.RunFilter{})
	if len(runs) != len(cases) {
		t.Fatalf("%d rows after gc", len(runs))
	}
	if again, _ := st.GC(now, false); len(again) != 0 {
		t.Fatalf("second gc removed %v", again)
	}
}

func TestRowsSurviveFolderDeletion(t *testing.T) {
	t.Parallel()
	home, ids, _ := seeded(t)
	clk := core.NewFakeClock(storetest.Start)
	st, _ := open(t, home, clk, store.Options{})
	before, _ := st.Query().Tools(ids[0], "1.1")
	toolsBefore, err := st.Query().Overview(overviewRange, "day")
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GC(storetest.Start.Add(365*24*time.Hour), false)
	if err != nil || len(got) != 3 {
		t.Fatalf("gc %v %v", got, err)
	}
	runs, _ := st.Runs(core.RunFilter{})
	if len(runs) != 4 {
		t.Fatalf("%d rows", len(runs))
	}
	if len(before) == 0 {
		t.Fatal("no tools before gc")
	}
	// Tools and Checks read the run's events, which went with its folder.
	if after, err := st.Query().Tools(ids[0], "1.1"); err != nil || len(after) != 0 {
		t.Fatalf("tools of a removed run: %v %v", after, err)
	}
	if after, err := st.Query().Checks(ids[0], ""); err != nil || len(after) != 0 {
		t.Fatalf("checks of a removed run: %v %v", after, err)
	}
	// The Overview reads the history lines, which keep the tool times.
	o, err := st.Query().Overview(overviewRange, "day")
	if err != nil || !reflect.DeepEqual(o.Tools, toolsBefore.Tools) || len(o.Tools) == 0 {
		t.Fatalf("tools after gc %+v %v\nbefore %+v", o.Tools, err, toolsBefore.Tools)
	}
}

// overviewRange is a fixed range around the seed, so the Overview does not depend on the clock.
var overviewRange = core.RunFilter{From: storetest.Start.Add(-30 * 24 * time.Hour), To: storetest.Start.Add(60 * 24 * time.Hour)}

// snapshot runs every query over the store.
func snapshot(t *testing.T, st *store.Store, ids []string) map[string]any {
	t.Helper()
	q := st.Query()
	m := map[string]any{}
	add := func(k string, v any, err error) {
		if err != nil {
			t.Fatalf("%s: %v", k, err)
		}
		m[k] = v
	}
	runs, err := st.Runs(core.RunFilter{})
	add("runs", runs, err)
	for _, id := range ids {
		v, err := q.Tools(id, "")
		add("tools "+id, v, err)
		c, err := q.Checks(id, "")
		add("checks "+id, c, err)
	}
	o, err := q.Overview(overviewRange, "day")
	add("overview", o, err)
	return m
}

func TestReindexRebuildsEmptiedHistory(t *testing.T) {
	t.Parallel()
	home, ids, st := seeded(t)
	if err := st.MarkRead(ids[1]); err != nil {
		t.Fatal(err)
	}
	want := snapshot(t, st, ids)
	st.Close()
	for _, f := range []string{"history.jsonl", "projects.json"} {
		if err := os.Remove(filepath.Join(home, f)); err != nil {
			t.Fatal(err)
		}
	}
	st2, _ := open(t, home, core.NewFakeClock(storetest.Start), store.Options{})
	if got := snapshot(t, st2, ids); !reflect.DeepEqual(got, want) {
		t.Fatal("the run folders alone do not give the same answers")
	}
	n, err := st2.Reindex()
	if err != nil || n != 4 {
		t.Fatalf("reindex %d %v", n, err)
	}
	got := snapshot(t, st2, ids)
	for k := range want {
		if !reflect.DeepEqual(got[k], want[k]) {
			t.Errorf("%s after reindex:\n got %+v\nwant %+v", k, got[k], want[k])
		}
	}
	// The project names come back too.
	if p, _ := st2.ProjectName(storetest.RepoB); p != storetest.ProjectB {
		t.Fatalf("project of RepoB: %q", p)
	}
	// Reindexing twice changes nothing.
	if _, err := st2.Reindex(); err != nil {
		t.Fatal(err)
	}
	if again := snapshot(t, st2, ids); !reflect.DeepEqual(again, got) {
		t.Fatal("second reindex changed the results")
	}
}

// setClock is a clock that can be set backwards too.
type setClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *setClock) Now() time.Time                         { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *setClock) Set(t time.Time)                        { c.mu.Lock(); c.t = t; c.mu.Unlock() }
func (c *setClock) Since(t time.Time) time.Duration        { return c.Now().Sub(t) }
func (c *setClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func noDBFiles(t *testing.T, home string) {
	t.Helper()
	err := filepath.WalkDir(home, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".db") {
			t.Errorf("database file %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// --- the files that replace the database

func TestOldDatabaseIsDeleted(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	for _, f := range []string{"wavego.db", "wavego.db-wal", "wavego.db-shm"} {
		if err := os.WriteFile(filepath.Join(home, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := open(t, home, core.NewFakeClock(t0), store.Options{})
	for _, f := range []string{"wavego.db-wal", "wavego.db-shm"} {
		if exists(filepath.Join(home, f)) {
			t.Fatalf("%s left", f)
		}
	}
	r, _ := st.CreateRun(core.RunMeta{Repo: "/x/repo", Prefix: "p"})
	emit(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID()})
	emit(t, r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	noDBFiles(t, home)

	// The seed and every query leave no database behind either.
	home2, ids, st2 := seeded(t)
	snapshot(t, st2, ids)
	if _, err := st2.GC(storetest.Start.Add(365*24*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	if _, err := st2.Reindex(); err != nil {
		t.Fatal(err)
	}
	noDBFiles(t, home2)
	for _, f := range []string{"history.jsonl", "projects.json"} {
		if !exists(filepath.Join(home2, f)) {
			t.Fatalf("no %s", f)
		}
	}
}

func TestHistoryLineOfASeededRun(t *testing.T) {
	t.Parallel()
	home, ids, _ := seeded(t)
	var l store.HistoryLine
	for _, h := range historyLines(t, home) {
		if h.ID == ids[0] {
			l = h
		}
	}
	if l.ID == "" || l.Status != core.RunFinished || l.RunSummary.Packages != 2 || l.Done != 2 || l.Ended.IsZero() {
		t.Fatalf("%+v", l.RunSummary)
	}
	if len(l.Packages) != 3 {
		t.Fatalf("packages %+v", l.Packages)
	}
	p := l.Packages[0]
	if p.ID != "1.1" || p.Batch != 1 || p.Model != storetest.Model || p.Effort != "medium" || p.Verdict != core.PkgDone ||
		p.Usage.Input != 1000 || p.Duration != time.Minute || p.QueueWait != time.Second || p.Waits != 1 ||
		p.Estimate != 4<<30 || p.Peak != 3<<30 || len(p.Checks) != 2 || p.Checks[0].Log != "" ||
		p.Tools["Bash"] != (core.DurRow{Key: "Bash", Count: 1, Total: 2 * time.Second, Max: 2 * time.Second}) {
		t.Fatalf("1.1: %+v", p)
	}
	if ip := l.Packages[2]; ip.ID != core.IntegrationPkg(1) || ip.Verdict != core.PkgDone || ip.Usage.Input != 100 {
		t.Fatalf("integration: %+v", ip)
	}
	// The running run has no line yet.
	for _, h := range historyLines(t, home) {
		if h.ID == ids[3] {
			t.Fatalf("a line for the running run: %+v", h.RunSummary)
		}
	}
}

func TestAggregatesSurviveFolderDeletion(t *testing.T) {
	t.Parallel()
	home, ids, st := seeded(t)
	if err := st.MarkRead(ids[2]); err != nil {
		t.Fatal(err)
	}
	want := snapshot(t, st, nil)
	for _, id := range ids[:2] {
		r, err := st.OpenRun(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(r.Dir()); err != nil {
			t.Fatal(err)
		}
	}
	// The read mark goes into the history when gc removes the folder.
	st2, _ := open(t, home, core.NewFakeClock(storetest.Start), store.Options{ReadDays: 1, UnreadDays: 100000})
	if got, err := st2.GC(storetest.Start.Add(30*24*time.Hour), false); err != nil || !reflect.DeepEqual(got, []string{ids[2]}) {
		t.Fatalf("gc %v %v", got, err)
	}
	if m, _ := filepath.Glob(filepath.Join(home, "projects", "*", "runs", "*")); len(m) != 1 {
		t.Fatalf("folders left: %v", m)
	}
	got := snapshot(t, st, nil)
	for k := range want {
		if !reflect.DeepEqual(got[k], want[k]) {
			t.Errorf("%s after the folders went:\n got %+v\nwant %+v", k, got[k], want[k])
		}
	}
	// A run whose folder is gone can still be marked read.
	if err := st.MarkRead(ids[0]); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Runs(core.RunFilter{Unread: true}); len(got) != 2 {
		t.Fatalf("unread: %+v", got)
	}
}

func TestTornHistoryLineIsSkipped(t *testing.T) {
	t.Parallel()
	home, _, _ := seeded(t)
	f, err := os.OpenFile(filepath.Join(home, "history.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"run":{"ID":"torn","Project":"alp`)
	f.Close()
	st, lb := open(t, home, core.NewFakeClock(storetest.Start), store.Options{})
	runs, err := st.Runs(core.RunFilter{})
	if err != nil || len(runs) != 4 {
		t.Fatalf("%d runs, %v", len(runs), err)
	}
	if !strings.Contains(lb.String(), "truncated last line") {
		t.Fatalf("no warning: %s", lb.String())
	}
	// The next line starts on a line of its own.
	r, _ := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, Prefix: "z"})
	emit(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID()})
	emit(t, r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	if err := os.RemoveAll(r.Dir()); err != nil {
		t.Fatal(err)
	}
	runs, _ = st.Runs(core.RunFilter{})
	found := false
	for _, x := range runs {
		found = found || x.ID == r.ID() && x.Status == core.RunFinished
	}
	if len(runs) != 5 || !found {
		t.Fatalf("%+v", runs)
	}
}

func TestReindexKeepsLinesOfDeletedFolders(t *testing.T) {
	t.Parallel()
	home, ids, st := seeded(t)
	before, _ := st.Runs(core.RunFilter{})
	r, _ := st.OpenRun(ids[0])
	if err := os.RemoveAll(r.Dir()); err != nil {
		t.Fatal(err)
	}
	n, err := st.Reindex()
	if err != nil || n != 3 {
		t.Fatalf("reindex %d %v", n, err)
	}
	after, _ := st.Runs(core.RunFilter{})
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("runs changed:\n%+v\n%+v", before, after)
	}
	ids3 := map[string]bool{}
	for _, l := range historyLines(t, home) {
		if ids3[l.ID] {
			t.Fatalf("two lines for %s after reindex", l.ID)
		}
		ids3[l.ID] = true
	}
	if !ids3[ids[0]] || len(ids3) != 4 {
		t.Fatalf("lines after reindex: %v", ids3)
	}
}

func TestResumedRunIsReadFromItsEvents(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clk := core.NewFakeClock(t0)
	st, _ := open(t, home, clk, store.Options{})
	r, _ := st.CreateRun(core.RunMeta{Repo: "/x/repo", Prefix: "p"})
	emit(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID()})
	emit(t, r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "stop"})
	if runs, _ := st.Runs(core.RunFilter{}); len(runs) != 1 || runs[0].Status != core.RunStopped {
		t.Fatalf("%+v", runs)
	}
	clk.Advance(time.Minute)
	emit(t, r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID()})
	if runs, _ := st.Runs(core.RunFilter{}); len(runs) != 1 || runs[0].Status != core.RunRunning || !runs[0].Ended.IsZero() {
		t.Fatalf("resumed: %+v", runs)
	}
	clk.Advance(time.Minute)
	emit(t, r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	if err := os.RemoveAll(r.Dir()); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.Runs(core.RunFilter{})
	if len(runs) != 1 || runs[0].Status != core.RunFinished || !runs[0].Ended.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("after the second end: %+v", runs)
	}
}

func TestGCPurgesTranscriptsOfReadRuns(t *testing.T) {
	t.Parallel()
	for _, setting := range []string{"read", "finish"} {
		home := t.TempDir()
		ids := storetest.Seed(t, home)
		var purged []string
		hook := func(r core.Run, st core.RunState) (int, int64, error) {
			purged = append(purged, r.ID())
			if st.Status != core.RunFinished {
				t.Errorf("purged a run in state %s", st.Status)
			}
			return 0, 0, core.ErrNotImplemented
		}
		st, lb := open(t, home, core.NewFakeClock(storetest.Start), store.Options{Transcripts: setting, PurgeTranscripts: hook})
		if err := st.MarkRead(ids[1]); err != nil {
			t.Fatal(err)
		}
		want := []string{ids[1]}
		if setting != "read" {
			want = nil
		}
		if !reflect.DeepEqual(purged, want) {
			t.Fatalf("%s: marking read purged %v, want %v", setting, purged, want)
		}
		purged = nil
		if _, err := st.GC(storetest.Start.Add(10*24*time.Hour), true); err != nil {
			t.Fatal(err)
		}
		if len(purged) != 0 {
			t.Fatalf("a dry run purged %v", purged)
		}
		if _, err := st.GC(storetest.Start.Add(10*24*time.Hour), false); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(purged, want) {
			t.Fatalf("%s: purged %v, want %v", setting, purged, want)
		}
		if strings.Contains(lb.String(), "purge the transcripts") {
			t.Fatalf("not implemented was a warning: %s", lb.String())
		}
	}
}

func TestRunsListsWaitingAndCancelledRuns(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clk := core.NewFakeClock(t0)
	st, _ := open(t, home, clk, store.Options{})
	mk := func(prefix string) core.Run {
		r, err := st.CreateRun(core.RunMeta{Project: "example-app", Repo: "/home/user/example-app", PlanDir: "docs/" + prefix,
			Prefix: prefix, Feature: "feat/" + prefix})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := mk("w1")
	emit(t, first, core.EvRunStarted, 0, "", core.RunStartedData{ID: first.ID(), Prefix: "w1"})
	clk.Advance(time.Minute)
	waiting := mk("w2")
	emit(t, waiting, core.EvRunWaiting, 0, "", core.RunWaitingData{After: first.ID(), Branch: "feat/w2"})
	clk.Advance(time.Minute)
	cancelled := mk("w3")
	emit(t, cancelled, core.EvRunWaiting, 0, "", core.RunWaitingData{After: waiting.ID(), Branch: "feat/w3"})
	clk.Advance(time.Minute)
	emit(t, cancelled, core.EvRunCancelled, 0, "", core.RunCancelledData{Reason: "the checkout is not clean"})
	runs, err := st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]core.RunSummary{}
	for _, r := range runs {
		by[r.ID] = r
	}
	if w := by[waiting.ID()]; w.Status != core.RunWaiting || !w.Ended.IsZero() {
		t.Fatalf("waiting run: %+v", w)
	}
	c := by[cancelled.ID()]
	if c.Status != core.RunCancelled || c.Reason != "the checkout is not clean" || !c.Ended.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("cancelled run: %+v", c)
	}
	if got, _ := st.Runs(core.RunFilter{Status: core.RunWaiting}); len(got) != 1 || got[0].ID != waiting.ID() {
		t.Fatalf("filter waiting: %+v", got)
	}
	// A cancelled run has ended: gc removes its folder by the retention rules, a waiting run's never.
	ids, err := st.GC(t0.Add(40*24*time.Hour), true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []string{cancelled.ID()}) {
		t.Fatalf("gc would remove %v, want only the cancelled run", ids)
	}
}

func TestMarkReadPurgesOnlyWithReadSettingAndEndedRuns(t *testing.T) {
	t.Parallel()
	for _, setting := range []string{"read", "finish", "keep"} {
		home := t.TempDir()
		ids := storetest.Seed(t, home)
		var purged []string
		hook := func(r core.Run, st core.RunState) (int, int64, error) {
			purged = append(purged, r.ID())
			return 1, 10, nil
		}
		st, _ := open(t, home, core.NewFakeClock(storetest.Start), store.Options{Transcripts: setting, PurgeTranscripts: hook})
		for _, id := range []string{ids[0], ids[3]} { // a finished run, a running one
			if err := st.MarkRead(id); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.MarkRead(ids[0]); err != nil { // read already: no second purge
			t.Fatal(err)
		}
		var want []string
		if setting == "read" {
			want = []string{ids[0]}
		}
		if !reflect.DeepEqual(purged, want) {
			t.Fatalf("%s: marking read purged %v, want %v", setting, purged, want)
		}
	}
}
