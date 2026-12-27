package sched

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// realGraph is a stored graph plan on a real repository, run by the real loop, merger and resume; only the sessions
// are scripted. A package's session writes its file, by default p<id>.txt, commits it, and reports done.
type realGraph struct {
	*gitWorld
	files map[core.PackageID]string // the file a package writes, when not its own
	notes map[core.PackageID]string // a line of its report
	hold  map[core.PackageID]chan struct{}
	dir   string // for what the merge check looks at
}

// newRealGraph makes the plan of rows "id\ttitle\tafter". The merge check fails while the checkout has red.txt.
func newRealGraph(t *testing.T, rows ...string) *realGraph {
	t.Helper()
	w := &realGraph{gitWorld: newGitWorld(t), files: map[core.PackageID]string{}, notes: map[core.PackageID]string{},
		hold: map[core.PackageID]chan struct{}{}, dir: t.TempDir()}
	impl := "# Plan\n\n## Check sets\n\n- Integration: `true`\n\n"
	for _, row := range rows {
		id, _, _ := strings.Cut(row, "\t")
		impl += "### " + id + " Package\n\nDo it.\n\n"
		w.launc.scripts[core.PackageID(id)] = w.work
	}
	w.mergeCheck("test ! -e red.txt", rows...)
	writeFile(t, filepath.Join(w.src.Path(), "IMPLEMENTATION_PLAN.md"), impl)
	if err := os.Remove(filepath.Join(w.src.Path(), "INTEGRATE.md")); err != nil {
		t.Fatal(err)
	}
	old := w.tune
	w.tune = func(d *Deps) {
		old(d)
		d.Cfg.Check.Memory = 0 // no systemd scope
		d.Plans = func(string, string) (core.PlanSource, error) { return w.src, nil }
	}
	return w
}

func (w *realGraph) mergeCheck(command string, rows ...string) {
	writeFile(w.t, filepath.Join(w.src.Path(), "RUN.tsv"),
		"# prefix: tp\n# base: main\n# merge-check: "+command+"\n# package\ttitle\tafter\n"+strings.Join(rows, "\n")+"\n")
}

func (w *realGraph) work(sp core.SessionSpec) core.SessionResult {
	id := pkgOf(sp)
	if c := w.hold[id]; c != nil {
		<-c
	}
	file := w.files[id]
	if file == "" {
		file = "p" + string(id) + ".txt"
	}
	writeFile(w.t, filepath.Join(sp.Dir, file), string(id)+"\n")
	git(w.t, sp.Dir, "add", file)
	git(w.t, sp.Dir, "commit", "--quiet", "-m", "package "+string(id))
	writeReport(sp, "STATUS: done\n"+w.notes[id])
	return core.SessionResult{SessionID: sp.SessionID}
}

// resumed runs the run's resume to its end.
func (w *realGraph) resumed() error {
	return Resume(context.Background(), w.deps(), w.store.only(w.t).ID(), Options{})
}

// inBranch wants the file of each package in the feature branch, and every package merged.
func (w *realGraph) inBranch(ids ...core.PackageID) {
	w.t.Helper()
	st := w.runState()
	for _, id := range ids {
		if !st.Pkg(id).Merged {
			w.t.Errorf("%s is not merged", id)
		}
		if !w.repo.Contains(feature, st.Pkg(id).Commit) {
			w.t.Errorf("%s has no commit of %s", feature, id)
		}
	}
}

func (w *realGraph) starts(id core.PackageID) int {
	return strings.Count(" "+w.launc.startedOrder()+" ", " "+string(id)+" ")
}

// The whole of a graph run in code: a diamond ends finished, without a session of wavego's own.
func TestRealGraphDiamond(t *testing.T) {
	w := newRealGraph(t, "1.1\tA\t-", "1.2\tB\t1.1", "1.3\tC\t1.1", "1.4\tD\t1.2 1.3")
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	w.inBranch("1.1", "1.2", "1.3", "1.4")
	if st := w.runState(); st.Status != core.RunFinished || st.Batches[0].Status != core.BatchDone || w.launc.started() != 4 {
		t.Errorf("%s, batch %s, sessions %s", st.Status, st.Batches[0].Status, w.launc.startedOrder())
	}
}

// A package that ends while a join session runs is merged after it when the join is done. When the join stops, the
// run ends stopped with its sentence; the package stays done, and the resume merges it without running it again.
func TestRealGraphPackageEndsDuringJoin(t *testing.T) {
	for _, stops := range []bool{false, true} {
		t.Run(fmt.Sprintf("the join stops %t", stops), func(t *testing.T) {
			w := newRealGraph(t, "1.1\tA\t-", "1.2\tB\t-", "1.3\tC\t1.1")
			w.files["1.1"] = "red.txt"
			w.hold["1.2"], w.hold["join-1"] = make(chan struct{}), make(chan struct{})
			repair := func(sp core.SessionSpec) core.SessionResult {
				git(t, sp.Dir, "rm", "--quiet", "red.txt")
				git(t, sp.Dir, "commit", "--quiet", "-m", "green")
				writeReport(sp, "STATUS: done")
				return core.SessionResult{}
			}
			w.launc.scripts["join-1"] = func(sp core.SessionSpec) core.SessionResult {
				<-w.hold["join-1"]
				if stops {
					writeReport(sp, "STATUS: stopped\nSTOPPED FOR: who owns red.txt")
					return core.SessionResult{}
				}
				return repair(sp)
			}
			w.launc.scripts["join-2"] = repair
			ch := w.start(w.opts())
			w.created()
			until(t, "the join", func() bool {
				st := w.runState()
				j := st.Join("join-1")
				return j != nil && j.Session.SessionID != ""
			})
			close(w.hold["1.2"])
			until(t, "1.2 done", func() bool { st := w.runState(); return st.Pkg("1.2").Status == core.PkgDone })
			close(w.hold["join-1"])
			err := w.wait(ch)
			if stops {
				if d := w.finished(t); !errors.Is(err, core.ErrStopped) || d.Reason != "join 1 failed: who owns red.txt" {
					t.Fatalf("err %v, finished %+v", err, d)
				}
				if st := w.runState(); st.Pkg("1.2").Merged || w.starts("1.3") != 0 {
					t.Errorf("1.2 %+v, sessions %s", st.Pkg("1.2"), w.launc.startedOrder())
				}
				err = w.resumed()
			}
			if err != nil {
				t.Fatalf("err %v\n%s", err, w.out.String())
			}
			w.inBranch("1.1", "1.2", "1.3")
			if w.starts("1.1") != 1 || w.starts("1.2") != 1 || w.starts("1.3") != 1 {
				t.Errorf("sessions %s", w.launc.startedOrder())
			}
		})
	}
}

// A drain during a merge: the merge check under way ends. Green, its packages are merged; red, no join session
// starts. Either way nothing else starts and the run says it was drained; with a question it ends stopped and keeps
// it. The resume goes on from there.
func TestRealGraphDrainDuringMerge(t *testing.T) {
	for _, tc := range []struct {
		name           string
		red, question  bool
		status, reason string
	}{
		{"green", false, false, core.RunInterrupted, "drained with 1 of 2 packages merged"},
		{"red", true, false, core.RunInterrupted, "drained with 0 of 2 packages merged (drained before join 1 (the merge check failed))"},
		{"red with a question", true, true, core.RunStopped,
			"drained with 0 of 3 packages merged (drained before join 1 (the merge check failed)); 1 question(s) wait on you"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captureQuestions(t)
			rows := []string{"1.1\tA\t-", "1.2\tB\t1.1"}
			if tc.question {
				rows = append(rows, "1.3\tC\t-")
			}
			w := newRealGraph(t, rows...)
			in, out := filepath.Join(w.dir, "in"), filepath.Join(w.dir, "out")
			w.mergeCheck("touch "+in+"; while ! test -e "+out+"; do sleep 0.01; done; test ! -e red.txt", rows...)
			if tc.red {
				w.files["1.1"] = "red.txt"
			}
			if tc.question {
				w.hold["1.1"] = make(chan struct{})
				w.launc.scripts["1.3"] = (&asker{reports: []string{askReport}}).script
			}
			ch := w.start(w.opts())
			w.created()
			if tc.question {
				until(t, "the question", func() bool { return w.runState().Questions == 1 })
				close(w.hold["1.1"])
			}
			until(t, "the merge check", func() bool { _, err := os.Stat(in); return err == nil })
			w.ints <- Interrupt{By: "stop"}
			until(t, "draining", func() bool { return w.has(core.EvRunDraining) })
			writeFile(t, out, "")
			if err := w.wait(ch); err == nil {
				t.Fatal("a drained run ended well")
			}
			d, st := w.finished(t), w.runState()
			if d.Status != tc.status || d.Reason != tc.reason || w.starts("1.2") != 0 || w.has(core.EvJoinStarted) {
				t.Errorf("finished %+v, sessions %s", d, w.launc.startedOrder())
			}
			if st.Pkg("1.1").Merged == tc.red || tc.question && st.Questions != 1 {
				t.Errorf("1.1 %+v, %d questions", st.Pkg("1.1"), st.Questions)
			}
			if tc.question {
				return
			}
			w.launc.scripts["join-1"] = func(sp core.SessionSpec) core.SessionResult {
				git(t, sp.Dir, "rm", "--quiet", "red.txt")
				git(t, sp.Dir, "commit", "--quiet", "-m", "green")
				writeReport(sp, "STATUS: done")
				return core.SessionResult{}
			}
			if err := w.resumed(); err != nil {
				t.Fatalf("resume: %v\n%s", err, w.out.String())
			}
			w.inBranch("1.1", "1.2")
			if w.starts("1.1") != 1 || (w.starts("join-1") == 1) != tc.red {
				t.Errorf("sessions %s", w.launc.startedOrder())
			}
		})
	}
}

// A question answered while another package runs: its session goes on at once, what waits on it starts when it is
// merged, and the run finishes.
func TestRealGraphAnswerWhileOthersRun(t *testing.T) {
	captureQuestions(t)
	w := newRealGraph(t, "1.1\tA\t-", "1.2\tB\t-", "1.3\tC\t1.1")
	w.hold["1.2"] = make(chan struct{})
	asked := false
	w.launc.scripts["1.1"] = func(sp core.SessionSpec) core.SessionResult {
		if !asked {
			asked = true
			writeReport(sp, askReport)
			return core.SessionResult{SessionID: sp.SessionID}
		}
		return w.work(sp)
	}
	ch := w.start(w.opts())
	w.created()
	until(t, "the question", func() bool { return w.runState().Questions == 1 })
	w.answer("1.1", "keep it", 1)
	until(t, "1.3 merged", func() bool { st := w.runState(); return st.Pkg("1.3").Merged })
	if st := w.runState(); st.Pkg("1.2").Status != core.PkgRunning || w.has(core.EvRunFinished) {
		t.Errorf("1.2 %+v", st.Pkg("1.2"))
	}
	close(w.hold["1.2"])
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	w.inBranch("1.1", "1.2", "1.3")
}

// After a rollback the joins it undid count for nothing: the resume merges the packages again, without running
// them, and their notes are applied again, once each.
func TestRealGraphResumeAfterRollback(t *testing.T) {
	w := newRealGraph(t, "1.1\tA\t-", "1.2\tB\t1.1")
	w.notes["1.1"] = "integration: list a in index.txt"
	prompts := map[core.PackageID]string{}
	for _, id := range []core.PackageID{"join-1", "join-2"} {
		w.launc.scripts[id] = func(sp core.SessionSpec) core.SessionResult {
			prompts[id] = sp.Prompt
			writeFile(t, filepath.Join(sp.Dir, "index.txt"), "a\n")
			git(t, sp.Dir, "add", "index.txt")
			git(t, sp.Dir, "commit", "--quiet", "-m", "index")
			writeReport(sp, "STATUS: done")
			return core.SessionResult{}
		}
	}
	w.launc.scripts["1.2"] = fails
	if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v\n%s", err, w.out.String())
	}
	if err := Rollback(w.deps(), w.store.only(t).ID(), 0, true, nil); err != nil {
		t.Fatal(err)
	}
	w.launc.scripts["1.2"] = w.work
	if err := w.resumed(); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	w.inBranch("1.1", "1.2")
	if n := strings.Count(prompts["join-2"], "- 1.1: integration: list a in index.txt"); n != 1 || w.starts("1.1") != 1 {
		t.Errorf("the note is %d times in the second join's prompt; sessions %s", n, w.launc.startedOrder())
	}
	if got := git(t, w.root, "show", feature+":index.txt"); got != "a" {
		t.Errorf("index.txt %q", got)
	}
}

// The files put into a graph package's brief are those of its worktree, with what it waited on, and not the main
// checkout's (v2.33 SPEC G2).
func TestRealGraphBriefHasWhatWasMerged(t *testing.T) {
	w := newRealGraph(t, "1.1\tA\t-", "1.2\tB\t1.1")
	old := w.tune
	w.tune = func(d *Deps) {
		old(d)
		d.Cfg.Run.InlineFile, d.Cfg.Run.InlineTotal = 1<<20, 1<<20
	}
	writeFile(t, filepath.Join(w.src.Path(), "IMPLEMENTATION_PLAN.md"), "# Plan\n\n## Check sets\n\n- Integration: `true`\n\n"+
		"### 1.1 A\n\nDo it.\n\n### 1.2 B\n\n**Reads:** `api.txt`\n\nDo it.\n")
	writeFile(t, filepath.Join(w.root, "api.txt"), "the old call\n")
	git(t, w.root, "add", "api.txt")
	git(t, w.root, "commit", "--quiet", "-m", "api")
	w.launc.scripts["1.1"] = func(sp core.SessionSpec) core.SessionResult {
		writeFile(t, filepath.Join(sp.Dir, "api.txt"), "the new call\n")
		git(t, sp.Dir, "add", "api.txt")
		git(t, sp.Dir, "commit", "--quiet", "-m", "new api")
		writeReport(sp, "STATUS: done")
		return core.SessionResult{SessionID: sp.SessionID}
	}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	run := w.store.only(t)
	b, err := os.ReadFile(filepath.Join(run.PkgDir("1.2"), "brief.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "the new call") || strings.Contains(string(b), "the old call") {
		t.Errorf("the brief of 1.2 has not the merged file:\n%s", b)
	}
	for _, e := range eventsOf(t, run, core.EvPkgWorktree) {
		var d core.PkgWorktreeData
		if e.Decode(&d) != nil || d.Brief == nil || e.Pkg == "1.2" && (d.Brief.InlinedBytes != len(b) || len(d.Brief.Inlined) != 1) {
			t.Errorf("%s: %+v, the brief is %d bytes", e.Pkg, d.Brief, len(b))
		}
	}
}

// A package that starts while a merge is being checked starts from the last checked commit: the merge may be repaired or
// given up (v2.33 SPEC G2, G3).
func TestRealGraphStartsFromTheLastCheckedCommit(t *testing.T) {
	rows := []string{"1.1\tA\t-", "1.2\tB\t-", "1.3\tC\t-", "1.4\tD\t1.1"}
	w := newRealGraph(t, rows...)
	in, out := filepath.Join(w.dir, "in"), filepath.Join(w.dir, "out")
	w.mergeCheck("touch "+in+"; while ! test -e "+out+"; do sleep 0.01; done", rows...)
	w.hold["1.2"], w.hold["1.3"] = make(chan struct{}), make(chan struct{})
	o := w.opts()
	o.Max = 1
	ch := w.start(o)
	w.created()
	until(t, "the merge check", func() bool { _, err := os.Stat(in); return err == nil })
	close(w.hold["1.2"])
	until(t, "1.3", func() bool { st := w.runState(); return st.Pkg("1.3").Base != "" })
	unchecked := git(t, w.root, "rev-parse", feature)
	close(w.hold["1.3"])
	writeFile(t, out, "")
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	w.inBranch("1.1", "1.2", "1.3", "1.4")
	st := w.runState()
	first, third, last := st.Pkg("1.1").Base, st.Pkg("1.3").Base, st.Pkg("1.4").Base
	if !w.repo.Contains(unchecked, st.Pkg("1.1").Commit) {
		t.Fatal("1.1 was not in the branch when 1.3 started: the test shows nothing")
	}
	if third != first {
		t.Errorf("1.3 started from %s, want %s; the branch was at %s, not checked", third, first, unchecked)
	}
	if !w.repo.Contains(last, st.Pkg("1.1").Commit) {
		t.Errorf("1.4 started from %s, which does not have 1.1", last)
	}
}

// After a wavego that was killed during a merge check, the branch's head is not taken for a checked one; a commit the
// owner made there before the resume is.
func TestStartHeadAfterAResume(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1")
	w.merge("1.1")
	checked := w.head(feature)
	w.done("1.2")
	if got := w.r.startHead(&resumePlan{toMerge: ids("1.2")}, w.base); got != checked {
		t.Errorf("1.2 not in the branch: %s, want its head %s", got, checked)
	}
	git(t, w.r.work, "merge", "--quiet", "--no-ff", "-m", "cut off", w.repo.WorktreeBranch(prefix, "1.2"))
	if got := w.r.startHead(&resumePlan{toMerge: ids("1.2")}, w.base); got != checked {
		t.Errorf("1.2 merged and not checked: %s, want %s", got, checked)
	}
	if got := w.r.startHead(&resumePlan{}, w.base); got != w.head(feature) {
		t.Errorf("nothing unchecked: %s, want the branch's head %s", got, w.head(feature))
	}
}
