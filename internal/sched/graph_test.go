package sched

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// graphWorld is a world with a graph plan and a stand-in for the merger and the finishing session.
type graphWorld struct {
	*world
	m *fakeMerger
}

// newGraph writes a graph plan. A row is "id after,after type"; an id ending in "!" is on hold, "-" is nothing.
func newGraph(t *testing.T, rows ...string) *graphWorld {
	t.Helper()
	var ids, lines []string
	for _, row := range rows {
		f := append(strings.Fields(row), "-", "-")
		id, hold := strings.TrimSuffix(f[0], "!"), "-"
		if id != f[0] {
			hold = "hold"
		}
		ids = append(ids, id)
		lines = append(lines, strings.Join([]string{id, "-", "Package " + id, hold, strings.ReplaceAll(f[2], "-", ""),
			strings.ReplaceAll(f[1], ",", " ")}, "\t"))
	}
	w := &graphWorld{world: newWorld(t, strings.Join(ids, " "))}
	writeFile(t, filepath.Join(w.root, planDir, "RUN.tsv"), "# prefix: "+prefix+"\n# merge-check: make check\n"+
		"# package\ttickets\ttitle\thold\ttype\tafter\n"+strings.Join(lines, "\n")+"\n")
	w.m = &fakeMerger{w: w, groups: make(chan []core.PackageID, 100), finishOK: true}
	oldOpen, oldFinish := openMerger, finishMerge
	openMerger = func(r *runner, open []string) graphMerger {
		w.m.r, w.m.open = r, open
		return w.m
	}
	finishMerge = func(_ *runner, _, open []string) (bool, bool, string) {
		w.m.mu.Lock()
		defer w.m.mu.Unlock()
		w.m.finished, w.m.finishOpen = w.m.finished+1, open
		return w.m.finishOK, false, "the full check failed"
	}
	t.Cleanup(func() { openMerger, finishMerge = oldOpen, oldFinish })
	return w
}

// fakeMerger merges each package at once, or with manual set when the test says so.
type fakeMerger struct {
	w      *graphWorld
	r      *runner
	manual bool

	mu         sync.Mutex
	open       []string
	got        []core.PackageID // what done was given
	groups     chan []core.PackageID
	why        string // set: a join session stopped the run
	notes      func(ready []core.PackageID) bool
	closed     bool
	finished   int
	finishOK   bool
	finishOpen []string
}

func (m *fakeMerger) done(id core.PackageID) {
	m.mu.Lock()
	m.got = append(m.got, id)
	m.mu.Unlock()
	if !m.manual {
		m.merge(id)
	}
}

// merge moves the feature branch to "m-<id>" and delivers the group.
func (m *fakeMerger) merge(ids ...core.PackageID) {
	for _, id := range ids {
		m.w.repo.mu.Lock()
		m.w.repo.head = "m-" + string(id)
		m.w.repo.mu.Unlock()
		m.r.setCheckedHead("m-" + string(id))
		m.r.emitData(core.EvPkgMerged, 1, id, core.PkgMergedData{Commit: "c" + string(id), Head: "m-" + string(id), By: core.MergedByCode})
	}
	m.groups <- ids
}

func (m *fakeMerger) merged() <-chan []core.PackageID { return m.groups }
func (m *fakeMerger) failed() (string, bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.why, false, m.why != ""
}
func (m *fakeMerger) needNotes(ready []core.PackageID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.notes != nil && m.notes(ready)
}
func (m *fakeMerger) close() { m.closed = true; close(m.groups) }

func (m *fakeMerger) handed() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return joinIDs(m.got)
}

func (w *graphWorld) max(n int) Options { o := w.opts(); o.Max = n; return o }

// ran waits until exactly the given sessions have started, in any order.
func (w *graphWorld) ran(pkgs string) {
	w.t.Helper()
	want := sorted(strings.Fields(pkgs))
	until(w.t, "the sessions "+pkgs+"; started: "+w.launc.startedOrder(), func() bool {
		return slices.Equal(sorted(strings.Fields(w.launc.startedOrder())), want)
	})
}

// settled gives the loop time to start something it must not start.
func (w *graphWorld) settled(pkgs string) {
	w.t.Helper()
	time.Sleep(30 * time.Millisecond)
	w.ran(pkgs)
}

func fails(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1, Error: "boom"} }

// timed makes every session take the given minutes of work, or its own: the launcher reports them when it exits.
type timed struct {
	core.Launcher
	minutes int64
	own     map[core.PackageID]int64
}

func (l timed) Start(ctx context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	m := l.minutes
	if own, ok := l.own[pkgOf(spec)]; ok {
		m = own
	}
	return l.Launcher.Start(ctx, spec, func(e core.Event) {
		if e.Type == core.EvSessionExited {
			e = withData(e, core.SessionExitedData{DurationMS: m * 60000})
		}
		emit(e)
	})
}

// A diamond starts its last package only after both sides are merged; every package is made from the feature
// branch as it is when it starts, and that commit is its base.
func TestGraphDiamond(t *testing.T) {
	w := newGraph(t, "a", "b a", "c a", "d b,c")
	w.m.manual = true
	repo := &baseRepo{fakeRepo: w.repo, from: map[core.PackageID]string{}, judged: map[core.PackageID]string{}}
	w.tune = func(d *Deps) { d.Repo = repo }
	ch := w.start(w.max(4))
	until(t, "a done", func() bool { return w.m.handed() == "a" })
	w.settled("a")
	w.m.merge("a")
	until(t, "b and c done", func() bool { return len(w.m.handed()) == len("a b c") })
	w.m.merge("b")
	w.settled("a b c")
	w.m.merge("c")
	until(t, "d done", func() bool { return strings.HasSuffix(w.m.handed(), " d") })
	w.m.merge("d")
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	want := map[core.PackageID]string{"a": "base000", "b": "m-a", "c": "m-a", "d": "m-c"}
	if !reflect.DeepEqual(repo.from, want) || !reflect.DeepEqual(repo.judged, want) {
		t.Errorf("made from %v, judged against %v, want %v", repo.from, repo.judged, want)
	}
	st := w.runState()
	for id, base := range want {
		if p := st.Pkg(id); p.Base != base || !p.Merged || p.Status != core.PkgDone {
			t.Errorf("%s: %+v", id, p)
		}
	}
	if st.Batches[0].Status != core.BatchDone || st.Batches[0].PreHead != "base000" || w.m.finished != 1 || w.has(core.EvIntegrationStarted) {
		t.Errorf("batch %+v, finished %d", st.Batches[0], w.m.finished)
	}
	if !reflect.DeepEqual(st.Graph, map[core.PackageID][]core.PackageID{"a": {}, "b": {"a"}, "c": {"a"}, "d": {"b", "c"}}) {
		t.Errorf("graph %v", st.Graph)
	}
}

// baseRepo records what each worktree was made from and what each verdict was judged against.
type baseRepo struct {
	*fakeRepo
	from, judged map[core.PackageID]string
}

func (b *baseRepo) EnsureWorktree(p string, id core.PackageID, from string) (string, bool, error) {
	path, created, err := b.fakeRepo.EnsureWorktree(p, id, from)
	b.mu.Lock()
	defer b.mu.Unlock()
	if created {
		b.from[id] = from
	}
	return path, created, err
}

func (b *baseRepo) Inspect(p string, id core.PackageID, base string) (core.Verdict, error) {
	b.mu.Lock()
	b.judged[id] = base
	b.mu.Unlock()
	return b.fakeRepo.Inspect(p, id, base)
}

// With one slot, the first package of a long chain starts before ten short ones that stand before it in the plan.
func TestGraphLongChainFirst(t *testing.T) {
	var rows []string
	for i := range 10 {
		rows = append(rows, fmt.Sprintf("s%d", i))
	}
	w := newGraph(t, append(rows, "c1", "c2 c1", "c3 c2")...)
	w.tune = func(d *Deps) { d.Launcher = timed{w.launc, 10, nil} }
	if err := w.wait(w.start(w.max(1))); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	// c3 has the same score as each short one: the plan's order decides.
	if got := w.launc.startedOrder(); got != "c1 c2 s0 s1 s2 s3 s4 s5 s6 s7 s8 s9 c3" {
		t.Errorf("order %q", got)
	}
	var scores []int64
	for _, q := range w.queue.reqs[:3] {
		scores = append(scores, q.Score)
	}
	if !slices.Equal(scores, []int64{1800, 1200, 600}) {
		t.Errorf("scores in the queue %v", scores)
	}
}

// The order changes after a package took longer than thought: the plan's others of its type are now long too.
func TestGraphOrderFollowsTimes(t *testing.T) {
	for _, c := range []struct {
		minutes int64
		want    string
	}{{5, "s t q1 p q2"}, {60, "s t p q1 q2"}} {
		w := newGraph(t, "s - slow", "t - quick", "p s,t slow", "q1 s,t quick", "q2 q1 quick")
		w.tune = func(d *Deps) { d.Launcher = timed{w.launc, 5, map[core.PackageID]int64{"s": c.minutes}} }
		if err := w.wait(w.start(w.max(1))); err != nil {
			t.Fatalf("run: %v\n%s", err, w.out.String())
		}
		if got := w.launc.startedOrder(); got != c.want {
			t.Errorf("s took %d minutes: order %q, want %q", c.minutes, got, c.want)
		}
	}
}

// A failed package holds up only what is behind it; the reason names it with the count.
func TestGraphFailedHoldsUpItsOwn(t *testing.T) {
	w := newGraph(t, "a", "b a", "c b", "d a", "e d")
	w.launc.scripts["b"] = fails
	err := w.wait(w.start(w.max(2)))
	if !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v", err)
	}
	w.ran("a b d e")
	want := "nothing more can start: b failed: the session exited with status 1: boom (holds up 1 package)"
	if d := w.finished(t); d.Reason != want {
		t.Errorf("reason %q, want %q", d.Reason, want)
	}
	st := w.runState()
	if !st.Pkg("e").Merged || st.Pkg("c").Status != core.PkgPending || st.Batches[0].Status != core.BatchFailed || w.m.finished != 0 {
		t.Errorf("e %+v, c %+v, batch %s", st.Pkg("e"), st.Pkg("c"), st.Batches[0].Status)
	}
}

// A held package and what waits on it do not start; the rest goes on, and the run ends stopped, on hold.
func TestGraphHold(t *testing.T) {
	w := newGraph(t, "a", "b! a", "c b", "d a")
	calls := recordTriage(t, w.world)
	if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v", err)
	}
	w.ran("a d")
	d := w.finished(t)
	if !strings.HasPrefix(d.Reason, "on hold: b (holds up 1 package); release it with `wavego resume ") || !strings.Contains(d.Reason, "--unhold b") {
		t.Errorf("reason %q", d.Reason)
	}
	if st := w.runState(); st.Pkg("b").Status != core.PkgHeld || !st.Pkg("d").Merged || st.Batches[0].Status != core.BatchHeld || w.has(core.EvBatchFinished) || len(*calls) != 0 {
		t.Errorf("b %+v, events %v, triage %v", st.Pkg("b"), w.types(), *calls)
	}
	w = newGraph(t, "a", "b! a")
	o := w.opts()
	o.Unhold = true
	if err := w.wait(w.start(o)); err != nil {
		t.Fatalf("--unhold: %v", err)
	}
	w.ran("a b")
}

// A question holds up only what waits on it; the answer continues the session on the package's own base, and the
// run finishes.
func TestGraphQuestion(t *testing.T) {
	captureQuestions(t)
	w := newGraph(t, "a", "b a", "c b", "d a", "e d")
	a := &asker{reports: []string{askReport, "STATUS: done\n"}}
	w.launc.scripts["b"] = a.script
	ch := w.start(w.opts())
	w.created()
	until(t, "the waiting line", func() bool { return strings.Contains(w.out.String(), "waiting on you: 1 question(s)") })
	w.ran("a b d e")
	if w.has(core.EvRunFinished) {
		t.Fatal("the run did not wait for the answer")
	}
	w.answer("b", "keep it", 1)
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	specs := a.got()
	if len(specs) != 2 || specs[1].ResumeID != specs[0].SessionID || !strings.Contains(specs[1].Prompt, "keep it") {
		t.Fatalf("specs of b %+v", specs)
	}
	st := w.runState()
	if p := st.Pkg("b"); p.Base != "m-a" || !p.Merged || !st.Pkg("c").Merged {
		t.Errorf("b %+v", p)
	}
}

// A drain ends the run as with batches: running sessions finish, nothing starts and nothing more is merged; with an
// open question it ends stopped and keeps the question.
func TestGraphDrain(t *testing.T) {
	w := newGraph(t, "a", "b", "c a")
	w.launc.gate = true
	ch := w.start(w.opts())
	w.ran("a b")
	w.ints <- Interrupt{By: "signal"}
	until(t, "draining", func() bool { return w.has(core.EvRunDraining) })
	w.launc.finish("a")
	w.launc.finish("b")
	if err := w.wait(ch); core.ExitCode(err) != 130 {
		t.Fatalf("err %v", err)
	}
	if d := w.finished(t); d.Status != core.RunInterrupted || d.Reason != "drained with 0 of 3 packages merged" {
		t.Errorf("finished %+v", d)
	}
	if st := w.runState(); w.m.handed() != "" || !w.m.closed || w.m.finished != 0 || st.Pkg("a").Status != core.PkgDone || st.Pkg("c").Status != core.PkgPending {
		t.Errorf("handed %q, a %+v, c %+v", w.m.handed(), st.Pkg("a"), st.Pkg("c"))
	}

	captureQuestions(t)
	w = newGraph(t, "a", "b a")
	w.launc.scripts["a"] = (&asker{reports: []string{askReport}}).script
	ch = w.start(w.opts())
	w.created()
	until(t, "the waiting line", func() bool { return strings.Contains(w.out.String(), "waiting on you: 1 question(s)") })
	w.ints <- Interrupt{By: "stop"}
	if err := w.wait(ch); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v", err)
	}
	if d := w.finished(t); !strings.Contains(d.Reason, "1 question(s) wait on you") || w.runState().Questions != 1 {
		t.Errorf("finished %+v", d)
	}
}

// The second interrupt stops the running sessions and the run ends interrupted.
func TestGraphStop(t *testing.T) {
	w := newGraph(t, "a", "b", "c a")
	w.launc.gate = true
	ch := w.start(w.opts())
	w.ran("a b")
	w.ints <- Interrupt{By: "stop", Now: true}
	if err := w.wait(ch); core.ExitCode(err) != 130 {
		t.Fatalf("err %v", err)
	}
	st := w.runState()
	if !w.launc.stopped("a") || !w.launc.stopped("b") || st.Pkg("a").Status != core.PkgInterrupted || st.Status != core.RunInterrupted {
		t.Errorf("state %s, a %+v", st.Status, st.Pkg("a"))
	}
	if d := w.finished(t); d.Reason != "stopped with 0 of 3 packages merged" {
		t.Errorf("reason %q", d.Reason)
	}
}

// A run that reaches its budget drains and ends stopped with the budget's reason.
func TestGraphBudget(t *testing.T) {
	w := newGraph(t, "a", "b a", "c b")
	for _, id := range []core.PackageID{"a", "b", "c"} {
		w.launc.scripts[id] = costing(10)
	}
	o := w.opts()
	o.Budget = 15
	if err := w.wait(w.start(o)); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v", err)
	}
	w.ran("a b")
	if d := w.finished(t); !strings.Contains(d.Reason, "reached its budget of $15.00") {
		t.Errorf("reason %q", d.Reason)
	}
}

// A rate limit pauses the queue and the package is resumed once the pause ends; the run finishes.
func TestGraphRateLimit(t *testing.T) {
	w := newGraph(t, "a", "b a")
	reset := w.clock.Now().Add(20 * time.Minute)
	w.launc.scripts["a"] = limitedOnce(func() time.Time { return reset })
	ch := w.start(w.opts())
	until(t, "the pause", func() bool { return w.launc.started() == 1 && w.has(core.EvQueuePaused) })
	w.settled("a")
	until(t, "the resume", func() bool {
		if w.launc.started() > 1 {
			return true
		}
		w.clock.Advance(time.Minute)
		return false
	})
	if w.clock.Now().Before(reset) {
		t.Errorf("resumed at %s, before the reset", w.clock.Now())
	}
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	w.ran("a a b")
}

// A join session that stops the run: the running sessions finish, nothing starts, a question stays open and is not
// waited for, and the run ends with its reason.
func TestGraphMergingStops(t *testing.T) {
	captureQuestions(t)
	w := newGraph(t, "a", "b", "q", "c a", "d b")
	w.m.manual, w.launc.gate = true, true
	w.launc.scripts["q"] = (&asker{reports: []string{askReport}}).script
	ch := w.start(w.opts())
	w.ran("a b q")
	w.launc.finish("q")
	until(t, "the question", func() bool { return w.has(core.EvPkgQuestion) })
	w.launc.finish("a")
	until(t, "a handed over", func() bool { return w.m.handed() == "a" })
	w.m.mu.Lock()
	w.m.why = "join 1 stopped: two designs of one table"
	w.m.mu.Unlock()
	w.launc.finish("b")
	if err := w.wait(ch); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v", err)
	}
	w.ran("a b q")
	st := w.runState()
	if d := w.finished(t); d.Reason != "join 1 stopped: two designs of one table" || st.Pkg("b").Status != core.PkgDone || w.m.finished != 0 || st.Questions != 1 {
		t.Errorf("finished %+v, b %+v", d, st.Pkg("b"))
	}
}

// A package whose ancestors left notes that are not applied waits for them; others start meanwhile. The merger may
// give back the id that waited: it is not taken for merged.
func TestGraphWaitsForNotes(t *testing.T) {
	w := newGraph(t, "a", "b a", "c a")
	applied := false
	w.m.notes = func(ready []core.PackageID) bool { return !applied && slices.Contains(ready, "b") }
	ch := w.start(w.opts())
	w.created()
	until(t, "c merged", func() bool { return w.has(core.EvPkgMerged) && strings.Contains(w.m.handed(), "c") })
	w.settled("a c")
	w.m.mu.Lock()
	applied = true
	w.m.mu.Unlock()
	w.m.groups <- []core.PackageID{"b"}
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	w.ran("a b c")
}

// More slots in the config file start more ready packages while the run goes on.
func TestGraphFreedSlots(t *testing.T) {
	w := newGraph(t, "a", "b", "c")
	w.launc.gate = true
	ch := w.start(w.max(1))
	w.ran("a")
	r := w.m.r
	r.cfgMu.Lock()
	r.max = 2
	r.wakeSlots()
	r.cfgMu.Unlock()
	w.ran("a b")
	w.launc.finish("b")
	w.ran("a b c")
	w.launc.finish("a")
	w.launc.finish("c")
	if err := w.wait(ch); err != nil || w.launc.maxSeen != 2 {
		t.Fatalf("run: %v, %d at once", err, w.launc.maxSeen)
	}
}

// A package's brief carries the wiring notes of everything it waits on, directly or not, and of nothing else; the
// finishing session gets the notes no join session applied.
func TestGraphNotes(t *testing.T) {
	w := newGraph(t, "a", "x", "b a", "c b")
	for id, text := range map[core.PackageID]string{"a": "wiring: call Open first\nintegration: add a to list.go\n  and sort it",
		"x": "wiring: x is off\nintegration: none", "b": "wiring: none"} {
		w.launc.scripts[id] = func(spec core.SessionSpec) core.SessionResult {
			writeReport(spec, "STATUS: done\n"+text)
			return core.SessionResult{SessionID: spec.SessionID}
		}
	}
	if err := w.wait(w.start(w.max(1))); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	b, err := os.ReadFile(filepath.Join(w.store.only(t).PkgDir("c"), "brief.md"))
	if err != nil || !strings.Contains(string(b), "a: wiring: call Open first") || strings.Contains(string(b), "x is off") {
		t.Errorf("brief of c (%v):\n%s", err, b)
	}
	if want := []string{"a: integration: add a to list.go and sort it"}; !slices.Equal(w.m.finishOpen, want) {
		t.Errorf("open notes %q, want %q", w.m.finishOpen, want)
	}
	r := w.m.r
	r.emitData(core.EvJoinStarted, 1, core.JoinPkg(1), core.JoinStartedData{K: 1, Why: core.JoinNotes})
	writeFile(t, filepath.Join(core.JoinDir(r.run.Dir(), 1), "notes.txt"), "a: integration: add a to list.go and sort it\n")
	if got := r.openNotes(nil, r.batches[0]); len(got) != 1 {
		t.Errorf("open while the join runs %q", got)
	}
	r.emitData(core.EvJoinFinished, 1, core.JoinPkg(1), core.JoinFinishedData{K: 1, OK: true})
	if got := r.openNotes(nil, r.batches[0]); len(got) != 0 {
		t.Errorf("open after the join %q", got)
	}
}

// A finishing session that fails ends the run stopped with its reason.
func TestGraphFinishFails(t *testing.T) {
	w := newGraph(t, "a")
	w.m.finishOK = false
	if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) || w.finished(t).Reason != "the full check failed" {
		t.Fatalf("err %v, %+v", err, w.finished(t))
	}
}

// A resumed run starts from what is merged, hands over what is done in the order it ended, and resumes the rest on
// its own base.
func TestGraphResumed(t *testing.T) {
	w := newGraph(t, "a", "b", "c", "d b,c", "e a")
	run := w.store.add(t,
		core.Event{Type: core.EvRunStarted, Data: core.NewEvent("", core.RunStartedData{Prefix: prefix, Batches: [][]core.PackageID{{"a", "b", "c", "d", "e"}}}).Data},
		graphEvent(core.EvPkgWorktree, "e", core.PkgWorktreeData{Base: "old"}))
	r, err := prepare(w.deps(), w.opts(), false)
	if err != nil {
		t.Fatal(err)
	}
	r.run, r.id, r.project = run, run.ID(), "repo"
	repo := &baseRepo{fakeRepo: w.repo, from: map[core.PackageID]string{}, judged: map[core.PackageID]string{}}
	r.d.Repo = repo
	w.repo.worktrees[w.repo.WorktreePath(prefix, "e")] = true
	err = r.loop(context.Background(), 1, &resumePlan{first: 1, baseHead: "before", merged: map[core.PackageID]bool{"a": true},
		toMerge: []core.PackageID{"c", "b"}, openNotes: []string{"a: integration: x"},
		modes: map[core.PackageID]mode{"a": {skip: true}, "b": {skip: true}, "c": {skip: true}, "e": {resumeID: "sess-e"}}})
	if err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	w.ran("d e")
	if got := w.m.handed(); !strings.HasPrefix(got, "c b ") || !slices.Equal(w.m.open, []string{"a: integration: x"}) {
		t.Errorf("handed over %q, open %q", got, w.m.open)
	}
	if repo.judged["e"] != "old" || w.launc.get("e").spec.ResumeID != "sess-e" {
		t.Errorf("e judged against %q, resumed %q", repo.judged["e"], w.launc.get("e").spec.ResumeID)
	}
	if st := w.runState(); st.Batches[0].PreHead != "before" {
		t.Errorf("pre head %q", st.Batches[0].PreHead)
	}
}

func graphEvent(typ string, id core.PackageID, data any) core.Event {
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = 1, id
	return e
}

// The estimates: the project's packages with the same model, effort and type; else every project's with the model and
// type; else the median of the plan's others; else ten minutes. A dry run, which has no run, gets scores too.
func TestGraphEstimates(t *testing.T) {
	w := newGraph(t, "a - feature", "b a docs", "c a tests", "d - fix")
	r, err := prepare(w.deps(), w.opts(), false)
	if err != nil {
		t.Fatal(err)
	}
	r.plan.Defaults = core.Settings{Model: "opus", Effort: "high"}
	if got := r.scores(); got["a"] != 20*time.Minute || got["b"] != 10*time.Minute {
		t.Errorf("scores without a history %v", got)
	}
	project := filepath.Base(w.root)
	pkg := func(typ, effort string, minutes int) store.HistoryPkg {
		return store.HistoryPkg{ID: "1.1", Model: "claude-opus-5-5", Effort: effort, Type: typ, Verdict: core.PkgDone,
			Duration: time.Duration(minutes) * time.Minute}
	}
	line := func(id, project string, ago time.Duration, pkgs ...store.HistoryPkg) string {
		l := store.HistoryLine{RunSummary: core.RunSummary{ID: id, Project: project, Prefix: "old", Ended: w.clock.Now().Add(-ago)}, Packages: pkgs}
		b, err := l.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	writeFile(t, filepath.Join(w.store.home, "history.jsonl"),
		line("r1", project, time.Hour, pkg("feature", "high", 30), pkg("feature", "high", 50), pkg("feature", "low", 500))+
			line("r2", "other", time.Hour, pkg("feature", "high", 900), pkg("docs", "low", 8))+
			line("r3", project, 100*24*time.Hour, pkg("tests", "high", 700)))
	r.gr.read = false
	got := r.graphEstimates()
	want := map[core.PackageID]time.Duration{"a": 40 * time.Minute, "b": 8 * time.Minute, "c": 24 * time.Minute, "d": 24 * time.Minute}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("estimates %v, want %v", got, want)
	}
	if s := r.scores(); s["a"] != 64*time.Minute {
		t.Errorf("score of a %v", s["a"])
	}
	if join, a := r.leaseScore(core.JoinPkg(1), core.KindIntegration), r.leaseScore("a", core.KindPackage); join <= a || a != 64*60 {
		t.Errorf("score of a join %d, of a %d", join, a)
	}
}
