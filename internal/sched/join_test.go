package sched

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// joinWorld is a created graph run on a real temporary repository: 1.1, 1.2 and 1.3 wait on nothing, 2.1 on 1.1 and
// 2.2 on 1.2. Its merge check and its full check count their runs; the first fails while the branch has a file
// red.txt, the second while it has full.txt.
type joinWorld struct {
	*gitWorld
	r      *runner
	counts string
}

func newJoinWorld(t *testing.T) *joinWorld {
	t.Helper()
	w := &joinWorld{gitWorld: newGitWorld(t), counts: t.TempDir()}
	tsv := "# prefix: tp\n# base: main\n# merge-check: " + w.counting("merge", "red.txt") + "\n# package\ttitle\tafter\n" +
		"1.1\tOne\t-\n1.2\tTwo\t-\n1.3\tThree\t-\n2.1\tFour\t1.1\n2.2\tFive\t1.2\n"
	impl := "# Plan\n\n## Check sets\n\n- Integration: `" + w.counting("full", "full.txt") + "`\n\n"
	for _, id := range []string{"1.1", "1.2", "1.3", "2.1", "2.2"} {
		impl += "### " + id + " Package\n\nDo it.\n\n"
	}
	writeFile(t, filepath.Join(w.src.Path(), "RUN.tsv"), tsv)
	writeFile(t, filepath.Join(w.src.Path(), "IMPLEMENTATION_PLAN.md"), impl)
	if err := os.Remove(filepath.Join(w.src.Path(), "INTEGRATE.md")); err != nil {
		t.Fatal(err)
	}
	old := w.tune
	w.tune = func(d *Deps) { old(d); d.Cfg.Check.Memory = 0 } // no systemd scope
	r, err := prepare(w.deps(), w.opts(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.create(); err != nil {
		t.Fatal(err)
	}
	r.ctx = context.Background()
	w.r = r
	after := map[core.PackageID][]core.PackageID{}
	for _, pk := range r.plan.Packages {
		after[pk.ID] = pk.After
	}
	r.emitData(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.id, Prefix: prefix, Batches: r.batches, Graph: after})
	r.emitData(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: r.batches[0]})
	return w
}

// counting is a check that notes its run and fails while the checkout has the file bad.
func (w *joinWorld) counting(name, bad string) string {
	return fmt.Sprintf("echo run >> %s && test ! -e %s", filepath.Join(w.counts, name), bad)
}

func (w *joinWorld) count(name string) int {
	b, _ := os.ReadFile(filepath.Join(w.counts, name))
	return strings.Count(string(b), "run")
}

// ended makes package id end done: a commit of file with text on its branch, and a report with note.
func (w *joinWorld) ended(id core.PackageID, file, text, note string) core.PackageID {
	w.t.Helper()
	wt, _, err := w.repo.EnsureWorktree(prefix, id, w.r.feature)
	if err != nil {
		w.t.Fatal(err)
	}
	writeFile(w.t, filepath.Join(wt, file), text)
	git(w.t, wt, "add", file)
	git(w.t, wt, "commit", "--quiet", "-m", string(id))
	writeFile(w.t, filepath.Join(w.r.run.PkgDir(id), "report.md"), "STATUS: done\nintegration: "+note+"\n")
	w.r.emitData(core.EvPkgFinalized, 1, id, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: git(w.t, wt, "rev-parse", "--short", "HEAD")})
	return id
}

// join scripts join session k: do works in the run checkout, then the report says done.
func (w *joinWorld) join(k int, do func(sp core.SessionSpec)) {
	w.launc.scripts[core.JoinPkg(k)] = func(sp core.SessionSpec) core.SessionResult {
		do(sp)
		writeReport(sp, "STATUS: done")
		return core.SessionResult{}
	}
}

func (w *joinWorld) next(m *merger) []core.PackageID {
	w.t.Helper()
	select {
	case ids := <-m.merged():
		return ids
	case <-time.After(20 * time.Second):
		w.t.Fatalf("nothing was merged; output:\n%s", w.out.String())
		return nil
	}
}

func (w *joinWorld) joins() []core.JoinStartedData {
	var out []core.JoinStartedData
	for _, e := range eventsOf(w.t, w.store.only(w.t), core.EvJoinStarted) {
		var d core.JoinStartedData
		if err := e.Decode(&d); err != nil {
			w.t.Fatal(err)
		}
		d.PreHead = ""
		out = append(out, d)
	}
	return out
}

// by says who merged each package.
func (w *joinWorld) by() map[core.PackageID]string {
	out := map[core.PackageID]string{}
	for _, e := range eventsOf(w.t, w.store.only(w.t), core.EvPkgMerged) {
		var d core.PkgMergedData
		if err := e.Decode(&d); err != nil || d.Commit == "" || d.Head == "" {
			w.t.Errorf("pkg.merged of %s: %+v %v", e.Pkg, d, err)
		}
		out[e.Pkg] = d.By
	}
	return out
}

func ids(s string) []core.PackageID {
	var out []core.PackageID
	for _, f := range strings.Fields(s) {
		out = append(out, core.PackageID(f))
	}
	return out
}

func wantIDs(t *testing.T, got []core.PackageID, want string) {
	t.Helper()
	if !slices.Equal(got, ids(want)) {
		t.Errorf("merged %v, want %s", got, want)
	}
}

func (w *joinWorld) clean(m *merger) {
	w.t.Helper()
	m.close()
	if why, _, failed := m.failed(); failed {
		w.t.Errorf("the merger failed: %s", why)
	}
	if _, open := <-m.merged(); open {
		w.t.Error("merged is not closed after close")
	}
}

// Three packages that end together are merged in that order and checked once; no session starts.
func TestJoinGroupMergedAndCheckedOnce(t *testing.T) {
	w := newJoinWorld(t)
	pre := git(t, w.r.work, "rev-parse", "--short", "HEAD")
	m := w.r.newMerger(nil)
	m.add(w.ended("1.2", "2.txt", "2\n", "none"), w.ended("1.1", "1.txt", "1\n", "none"), w.ended("1.3", "3.txt", "3\n", "none"))
	wantIDs(t, w.next(m), "1.2 1.1 1.3")
	if m.needNotes(ids("2.1 2.2")) {
		t.Error("packages wait for notes nobody wrote")
	}
	w.clean(m)
	if n := w.count("merge"); n != 1 || w.launc.started() != 0 || len(w.joins()) > 0 {
		t.Errorf("%d merge checks, %d sessions, joins %v", n, w.launc.started(), w.joins())
	}
	if log := git(t, w.r.work, "log", "--first-parent", "--format=%s", "-3"); log != "tp: merge 1.3\ntp: merge 1.1\ntp: merge 1.2" {
		t.Errorf("commits:\n%s", log)
	}
	if got := w.by(); !reflect.DeepEqual(got, map[core.PackageID]string{"1.1": "code", "1.2": "code", "1.3": "code"}) {
		t.Errorf("merged by %v", got)
	}
	logs, _ := filepath.Glob(filepath.Join(w.r.run.Dir(), "batches/1/joins/checks/*.log"))
	if len(logs) != 1 {
		t.Errorf("logs of the merge check: %v", logs)
	}
	if got, err := w.r.graphPreHead(); got != pre || err != nil {
		t.Errorf("pre-head %s %v, want the commit before the first merge %s", got, err, pre)
	}
}

// A conflict starts one join session, which takes the open notes too; the rest is merged in code.
func TestJoinConflictAndNoteStartOneSession(t *testing.T) {
	w := newJoinWorld(t)
	w.join(1, func(sp core.SessionSpec) {
		for _, want := range []string{"- 1.3: `wt/tp/1.3`", "- 1.1: integration: call X in b.go", "- 1.2: integration: Y"} {
			if !strings.Contains(sp.Prompt, want) {
				t.Errorf("the prompt has no %q:\n%s", want, sp.Prompt)
			}
		}
		if strings.Contains(sp.Prompt, "- 1.1: `wt/tp/1.1`") {
			t.Error("the prompt asks for a merge that is made")
		}
		git(t, sp.Dir, "merge", "--quiet", "--no-ff", "-X", "ours", "-m", "tp: merge 1.3", "wt/tp/1.3")
	})
	m := w.r.newMerger(nil)
	m.add(w.ended("1.1", "same.txt", "1\n", "call X in b.go\n  after Y"), w.ended("1.3", "same.txt", "3\n", "none"), w.ended("1.2", "2.txt", "2\n", "Y"))
	wantIDs(t, w.next(m), "1.1 1.3 1.2")
	if m.needNotes(ids("2.1")) {
		t.Error("the join session applied the notes, but 2.1 waits for them")
	}
	w.clean(m)
	if got := w.joins(); !reflect.DeepEqual(got, []core.JoinStartedData{{K: 1, Packages: ids("1.3"), Why: core.JoinConflict, Notes: 2}}) {
		t.Errorf("joins %+v", got)
	}
	if got := w.by(); !reflect.DeepEqual(got, map[core.PackageID]string{"1.1": "code", "1.2": "code", "1.3": "join-1"}) {
		t.Errorf("merged by %v", got)
	}
	b, _ := os.ReadFile(filepath.Join(core.JoinDir(w.r.run.Dir(), 1), "notes.txt"))
	if string(b) != "1.1: integration: call X in b.go after Y\n1.2: integration: Y\n" {
		t.Errorf("notes.txt %q", b)
	}
	req := w.queue.reqs[0]
	if len(w.queue.reqs) != 1 || req.Kind != core.KindIntegration || req.Pkg != "join-1" || len(w.queue.released) != 1 {
		t.Errorf("leases %+v, released %v", w.queue.reqs, w.queue.released)
	}
}

// A red merge check starts one join session with the check's log.
func TestJoinRedCheck(t *testing.T) {
	w := newJoinWorld(t)
	w.join(1, func(sp core.SessionSpec) {
		if !strings.Contains(sp.Prompt, "## The merge check failed") || !strings.Contains(sp.Prompt, "joins/checks/1-") {
			t.Errorf("the prompt has no log:\n%s", sp.Prompt)
		}
		git(t, sp.Dir, "rm", "--quiet", "red.txt")
		git(t, sp.Dir, "commit", "--quiet", "-m", "tp(join 1): green again")
	})
	m := w.r.newMerger(nil)
	m.done(w.ended("1.1", "red.txt", "x\n", "none"))
	wantIDs(t, w.next(m), "1.1")
	w.clean(m)
	if got := w.joins(); !reflect.DeepEqual(got, []core.JoinStartedData{{K: 1, Why: core.JoinCheck}}) {
		t.Errorf("joins %+v", got)
	}
}

// An open note starts a join session when a package that waits on its author is ready, and not before.
func TestJoinOpenNote(t *testing.T) {
	w := newJoinWorld(t)
	w.join(1, func(core.SessionSpec) {})
	m := w.r.newMerger(nil)
	m.done(w.ended("1.1", "1.txt", "1\n", "call X"))
	wantIDs(t, w.next(m), "1.1")
	m.done(w.ended("1.2", "2.txt", "2\n", "none"))
	wantIDs(t, w.next(m), "1.2")
	if m.needNotes(ids("2.2")) || len(w.joins()) > 0 {
		t.Errorf("2.2 waits for a note of 1.1; joins %v", w.joins())
	}
	if !m.needNotes(ids("2.1")) {
		t.Fatal("2.1 does not wait for the note of 1.1")
	}
	wantIDs(t, w.next(m), "2.1")
	if m.needNotes(ids("2.1")) {
		t.Error("2.1 waits again")
	}
	w.clean(m)
	if got := w.joins(); !reflect.DeepEqual(got, []core.JoinStartedData{{K: 1, Why: core.JoinNotes, Notes: 1}}) {
		t.Errorf("joins %+v", got)
	}
	if _, merged := w.by()["2.1"]; merged {
		t.Error("2.1 is marked merged although it only may start")
	}
}

// A package that ends while a join session works is merged after it, and the run's next merger goes on counting.
func TestJoinPackageEndsDuringJoin(t *testing.T) {
	w := newJoinWorld(t)
	w.launc.gate = true
	w.join(1, func(sp core.SessionSpec) {
		git(t, sp.Dir, "merge", "--quiet", "--no-ff", "-X", "ours", "-m", "tp: merge 1.2", "wt/tp/1.2")
	})
	m := w.r.newMerger(nil)
	m.add(w.ended("1.1", "same.txt", "1\n", "none"), w.ended("1.2", "same.txt", "2\n", "none"))
	until(t, "join 1 works", func() bool { return w.launc.started() == 1 })
	m.done(w.ended("1.3", "3.txt", "3\n", "none"))
	time.Sleep(50 * time.Millisecond)
	if got := w.by(); len(got) > 0 || len(m.merged()) > 0 {
		t.Errorf("merged %v while the join session works", got)
	}
	w.launc.finish("join-1")
	wantIDs(t, w.next(m), "1.1 1.2")
	wantIDs(t, w.next(m), "1.3")
	w.clean(m)
	if n := w.count("merge"); n != 1 || len(w.joins()) != 1 {
		t.Errorf("%d merge checks by wavego, joins %v", n, w.joins())
	}
	if again := w.r.newMerger(nil); again.nextK != 2 {
		t.Errorf("the next join is %d", again.nextK)
	} else {
		again.close()
	}
}

// A join session that stops ends the run with its sentence; what ends later stays done and not merged.
func TestJoinStopsTheRun(t *testing.T) {
	for _, tc := range []struct{ name, report, want string }{
		{"with a sentence", "STATUS: stopped\nSTOPPED FOR: 1.1 and 1.2 disagree on same.txt", "join 1 failed: 1.1 and 1.2 disagree on same.txt"},
		{"without", "STATUS: stopped", "join 1 failed: the report of join 1 has no STATUS: done line"},
		{"done but not merged", "STATUS: done", "join 1 failed: its report says done, but 1.2 is not merged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newJoinWorld(t)
			w.launc.scripts["join-1"] = func(sp core.SessionSpec) core.SessionResult {
				writeReport(sp, tc.report)
				return core.SessionResult{}
			}
			m := w.r.newMerger(nil)
			m.add(w.ended("1.1", "same.txt", "1\n", "X"), w.ended("1.2", "same.txt", "2\n", "none"))
			if got, open := <-m.merged(); open {
				t.Fatalf("merged %v", got)
			}
			if why, interrupted, failed := m.failed(); why != tc.want || interrupted || !failed {
				t.Errorf("failed: %q %t %t, want %q", why, interrupted, failed, tc.want)
			}
			m.done(w.ended("1.3", "3.txt", "3\n", "none"))
			m.close()
			if got := w.by(); len(got) > 0 {
				t.Errorf("merged %v", got)
			}
			// Its notes are still open: only a join that finished well applied them.
			if got := w.r.openNotes(nil, ids("1.1")); !slices.Equal(got, []string{"1.1: integration: X"}) {
				t.Errorf("open notes %q", got)
			}
		})
	}
}

// A draining run merges nothing more and starts no join session.
func TestJoinDrain(t *testing.T) {
	w := newJoinWorld(t)
	m := w.r.newMerger(nil)
	w.r.drain("stop")
	m.done(w.ended("1.1", "1.txt", "1\n", "none"))
	w.clean(m)
	if len(w.by()) > 0 || w.count("merge") > 0 {
		t.Errorf("merged %v after the drain", w.by())
	}

	w = newJoinWorld(t)
	m = w.r.newMerger(nil)
	drain := filepath.Join(w.counts, "go") // the merge check waits for it
	w.r.plan.MergeCheck = "touch " + drain + ".in; while ! test -e " + drain + "; do sleep 0.01; done; false"
	m.done(w.ended("1.1", "1.txt", "1\n", "none"))
	until(t, "the merge check", func() bool { _, err := os.Stat(drain + ".in"); return err == nil })
	w.r.drain("stop")
	writeFile(t, drain, "")
	m.close()
	if why, interrupted, failed := m.failed(); !failed || !interrupted || why != "drained before join 1 (the merge check failed)" {
		t.Errorf("failed: %q %t %t", why, interrupted, failed)
	}
	if w.launc.started() > 0 || len(w.joins()) > 0 {
		t.Errorf("sessions %d, joins %v", w.launc.started(), w.joins())
	}
}

// The second interrupt stops the merge check at once.
func TestJoinStopDuringCheck(t *testing.T) {
	w := newJoinWorld(t)
	in := filepath.Join(w.counts, "in")
	w.r.plan.MergeCheck = "touch " + in + "; exec sleep 60"
	m := w.r.newMerger(nil)
	m.done(w.ended("1.1", "1.txt", "1\n", "none"))
	until(t, "the merge check", func() bool { _, err := os.Stat(in); return err == nil })
	start := time.Now()
	w.r.stopNow("stop")
	m.close()
	if why, interrupted, failed := m.failed(); !failed || !interrupted || time.Since(start) > 10*time.Second {
		t.Errorf("failed: %q %t %t after %s", why, interrupted, failed, time.Since(start))
	}
}

// A rate limit resumes a join session as it resumes an integration.
func TestJoinRateLimit(t *testing.T) {
	w := newJoinWorld(t)
	calls := 0
	w.launc.scripts["join-1"] = func(sp core.SessionSpec) core.SessionResult {
		if calls++; calls == 1 {
			return core.SessionResult{RateLimited: true, Exit: 1, SessionID: "s1", ResetsAt: w.clock.Now().Add(-time.Second)}
		}
		if sp.ResumeID != "s1" || sp.Prompt != RateLimitNote {
			t.Errorf("resumed %q with %q", sp.ResumeID, sp.Prompt)
		}
		writeReport(sp, "STATUS: done")
		return core.SessionResult{SessionID: "s1"}
	}
	m := w.r.newMerger([]string{"1.1: integration: X"}) // left open by the run before the resume
	if !m.needNotes(ids("2.1")) {
		t.Fatal("the note given is not open")
	}
	wantIDs(t, w.next(m), "2.1")
	w.clean(m)
	if calls != 2 || len(w.queue.reqs) != 2 {
		t.Errorf("%d sessions, %d leases", calls, len(w.queue.reqs))
	}
}

// mergeAll merges 1.1 with the note and ends the merger.
func (w *joinWorld) mergeAll(file, note string) {
	w.t.Helper()
	m := w.r.newMerger(nil)
	m.done(w.ended("1.1", file, "1\n", note))
	wantIDs(w.t, w.next(m), "1.1")
	w.clean(m)
	w.r.batches = [][]core.PackageID{ids("1.1")}
}

// Without open notes and with a green full check no finishing session starts, and wavego writes the report.
func TestJoinFinishWithoutSession(t *testing.T) {
	w := newJoinWorld(t)
	pre := git(t, w.r.work, "rev-parse", "--short", "HEAD")
	w.mergeAll("1.txt", "none")
	if ok, _, why := w.r.finishGraph(nil, nil); !ok {
		t.Fatalf("finish: %s", why)
	}
	if w.count("full") != 1 || w.launc.started() != 0 {
		t.Errorf("%d full checks, %d sessions", w.count("full"), w.launc.started())
	}
	b, _ := os.ReadFile(filepath.Join(w.r.run.BatchDir(1), "report.md"))
	if !strings.Contains(string(b), "\nSTATUS: done\n") || !strings.Contains(string(b), "- 1.1: ") || !strings.Contains(string(b), "full.txt`: passed") {
		t.Errorf("the short report:\n%s", b)
	}
	st := w.r.state()
	if bt := st.Batch(1); bt.PreHead != pre || bt.Head == "" || bt.Head == pre || bt.Integration != nil {
		t.Errorf("batch %+v, want pre-head %s", bt, pre)
	}
}

// An open note or a red full check starts the finishing session, which is told what is left.
func TestJoinFinishingSession(t *testing.T) {
	for _, tc := range []struct {
		name, file, note, want string
		full                   int
	}{
		{"a note", "1.txt", "call X", "- 1.1: integration: call X", 0},
		{"a red check", "full.txt", "none", "### The full check failed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newJoinWorld(t)
			w.mergeAll(tc.file, tc.note)
			prompt := ""
			w.launc.scripts["batch-1"] = func(sp core.SessionSpec) core.SessionResult {
				prompt = sp.Prompt
				writeReport(sp, "STATUS: done")
				return core.SessionResult{}
			}
			if ok, _, why := w.r.finishGraph(nil, nil); !ok {
				t.Fatalf("finish: %s", why)
			}
			if !strings.Contains(prompt, tc.want) || !strings.Contains(prompt, "This is the finishing session") || w.count("full") != tc.full {
				t.Errorf("%d full checks, prompt:\n%s", w.count("full"), prompt)
			}
		})
	}
}

// A finishing session that stops ends the run with its sentence.
func TestJoinFinishingSessionStops(t *testing.T) {
	w := newJoinWorld(t)
	w.mergeAll("1.txt", "call X")
	w.launc.scripts["batch-1"] = func(sp core.SessionSpec) core.SessionResult {
		writeReport(sp, "STATUS: stopped\nSTOPPED FOR: what is X")
		return core.SessionResult{}
	}
	if ok, interrupted, why := w.r.finishGraph(nil, nil); ok || interrupted || why != "the end of the run failed: what is X" {
		t.Errorf("finish: %t %t %q", ok, interrupted, why)
	}
}
