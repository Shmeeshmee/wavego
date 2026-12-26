package sched

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// resumeGraphWorld is a stored graph plan on a real repository whose run has started: 1.3 waits on 1.1, and 1.4 on
// 1.2 and 1.3. The tests write what the run did until it ended with git and events; standIn then runs the resume.
type resumeGraphWorld struct {
	*gitWorld
	r    *runner // the runner that started the run; its events are written by hand
	base string  // the commit before the run
}

var resumeGraphRows = []string{"1.1\tone\t-", "1.2\ttwo\t-", "1.3\tthree\t1.1", "1.4\tfour\t1.2 1.3"}

func (w *resumeGraphWorld) writePlan(dir string, rows ...string) {
	w.t.Helper()
	impl := "# Plan\n\n## Rules for every package\n\nBuild.\n\n"
	for _, row := range rows {
		id, _, _ := strings.Cut(row, "\t")
		impl += "### " + id + " Package\n\nDo it.\n\n"
	}
	writeFile(w.t, filepath.Join(dir, "RUN.tsv"),
		"# prefix: tp\n# title: test plan\n# merge-check: true\n# package\ttitle\tafter\thold\n"+strings.Join(rows, "\n")+"\n")
	writeFile(w.t, filepath.Join(dir, "IMPLEMENTATION_PLAN.md"), impl)
}

func newResumeGraphWorld(t *testing.T, rows ...string) *resumeGraphWorld {
	t.Helper()
	w := &resumeGraphWorld{gitWorld: newGitWorld(t)}
	if len(rows) == 0 {
		rows = resumeGraphRows
	}
	w.writePlan(w.src.Path(), rows...)
	old := w.tune
	w.tune = func(d *Deps) {
		old(d)
		d.Plans = func(string, string) (core.PlanSource, error) { return w.src, nil }
	}
	r, err := prepare(w.deps(), w.opts(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.create(); err != nil {
		t.Fatal(err)
	}
	w.r, w.base = r, w.head(feature)
	emitResumeGraphStart(r, w.base)
	for _, row := range rows {
		id, _, _ := strings.Cut(row, "\t")
		w.launc.scripts[core.PackageID(id)] = func(sp core.SessionSpec) core.SessionResult {
			w.commit(sp.Dir, id)
			writeReport(sp, "STATUS: done")
			return core.SessionResult{}
		}
	}
	return w
}

func emitResumeGraphStart(r *runner, base string) {
	after := map[core.PackageID][]core.PackageID{}
	for _, pk := range r.plan.Packages {
		after[pk.ID] = pk.After
	}
	r.emitData(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.id, Prefix: prefix, Plan: r.plan.Dir, Feature: feature,
		PID: 99, Batches: r.batches, Graph: after})
	r.emitData(core.EvRunCheckout, 0, "", core.RunCheckoutData{Path: r.work})
	r.emitData(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: r.batches[0], BaseHead: base})
}

func (w *resumeGraphWorld) head(ref string) string {
	return git(w.t, w.root, "rev-parse", "--short", ref)
}

// commit makes the commit of package id in its worktree, once.
func (w *resumeGraphWorld) commit(wt, id string) {
	w.t.Helper()
	writeFile(w.t, filepath.Join(wt, "p"+id+".txt"), id+"\n")
	git(w.t, wt, "add", "-A")
	git(w.t, wt, "commit", "--quiet", "--allow-empty", "-m", "package "+id)
}

func (w *resumeGraphWorld) pkgDir(id core.PackageID) string { return w.r.run.PkgDir(id) }

// begin starts package id: its worktree from the feature branch as it is now, and a session.
func (w *resumeGraphWorld) begin(id core.PackageID) string {
	w.t.Helper()
	base := w.head(feature)
	wt, _, err := w.gitWorld.repo.EnsureWorktree(prefix, id, feature)
	if err != nil {
		w.t.Fatal(err)
	}
	w.r.emitData(core.EvPkgQueued, 1, id, core.PkgQueuedData{Lease: "l"})
	w.r.emitData(core.EvPkgAdmitted, 1, id, core.PkgAdmittedData{})
	w.r.emitData(core.EvPkgWorktree, 1, id, core.PkgWorktreeData{Path: wt, Base: base})
	w.r.emitData(core.EvSessionStarted, 1, id, core.SessionStartedData{SessionID: "s" + string(id)})
	return wt
}

func (w *resumeGraphWorld) report(id core.PackageID, text string) {
	writeFile(w.t, filepath.Join(w.pkgDir(id), "report.md"), text+"\n")
}

// done runs package id to its end; notes are lines of its report.
func (w *resumeGraphWorld) done(id core.PackageID, notes ...string) {
	w.t.Helper()
	wt := w.begin(id)
	w.commit(wt, string(id))
	w.report(id, "STATUS: done\n"+strings.Join(notes, "\n"))
	w.r.emitData(core.EvPkgFinalized, 1, id, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: w.head("wt/tp/" + string(id))})
	if err := w.gitWorld.repo.RemoveWorktree(wt); err != nil {
		w.t.Fatal(err)
	}
}

// merge merges the done packages ids into the feature branch as the merger does.
func (w *resumeGraphWorld) merge(ids ...core.PackageID) {
	w.t.Helper()
	for _, id := range ids {
		mergeResumeGraph(w.t, w.r, id)
	}
}

func mergeResumeGraph(t *testing.T, r *runner, id core.PackageID) {
	t.Helper()
	branch := r.d.Repo.WorktreeBranch(prefix, id)
	if err := r.workRepo().Merge(branch, "merge "+string(id)); err != nil {
		t.Fatal(err)
	}
	commit, _ := r.d.Repo.Head(branch)
	head, _ := r.d.Repo.Head(r.feature)
	r.emitData(core.EvPkgMerged, 1, id, core.PkgMergedData{Commit: commit, Head: head, By: core.MergedByCode})
}

func (w *resumeGraphWorld) end(status, reason string) {
	w.r.emitData(core.EvRunFinished, 0, "", core.RunFinishedData{Status: status, Reason: reason})
}

func (w *resumeGraphWorld) prepare(o Options) (*runner, *resumePlan) {
	w.t.Helper()
	r, rp, err := prepareResume(w.deps(), w.r.id, o)
	if err != nil {
		w.t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	return r, rp
}

func (w *resumeGraphWorld) refused(o Options, want ...string) {
	w.t.Helper()
	_, _, err := prepareResume(w.deps(), w.r.id, o)
	if core.ExitCode(err) != 2 {
		w.t.Fatalf("not refused: %v", err)
	}
	for _, s := range want {
		if !strings.Contains(err.Error(), s) {
			w.t.Errorf("the refusal lacks %q: %v", s, err)
		}
	}
}

// standIn takes the place of the graph's loop and merger: it runs what the resume plan says, one package at a time,
// and wants every package merged at the end, with its file in the feature branch.
func (w *resumeGraphWorld) standIn(r *runner, rp *resumePlan) {
	w.t.Helper()
	r.ctx = context.Background()
	if err := r.abortHalfMerge(); err != nil {
		w.t.Fatal(err)
	}
	r.setResumeNote(takeResumeNote(r.run.Dir()))
	emitResumeGraphStart(r, rp.baseHead)
	r.emitUnheld()
	merged := map[core.PackageID]bool{}
	for id := range rp.merged {
		merged[id] = true
	}
	for _, id := range rp.toMerge {
		mergeResumeGraph(w.t, r, id)
		merged[id] = true
	}
	released := r.released()
	for again := true; again; {
		again = false
	next:
		for _, id := range r.batches[0] {
			pk, _ := r.plan.Package(id)
			if merged[id] || pk.Hold && !released[id] {
				continue
			}
			for _, a := range pk.After {
				if !merged[a] {
					continue next
				}
			}
			st := r.state()
			base := pkgIn(&st, 1, id).Base
			if base == "" {
				base = w.head(feature)
				r.emitData(core.EvPkgWorktree, 1, id, core.PkgWorktreeData{Base: base})
			}
			r.setBase(1, base)
			switch m := rp.modes[id]; {
			case m.question:
				if !r.continueAnswered(1, id) {
					continue
				}
				r.waitAsked(1)
			case m.finalize:
				r.finalizeOnly(1, id, base)
			default:
				if wait := r.startPackage(1, id, m, base); wait != nil {
					wait()
				}
			}
			st = r.state()
			if p := pkgIn(&st, 1, id); p.Status != core.PkgDone {
				w.t.Fatalf("%s ended %s: %s", id, p.Status, p.Reason)
			}
			mergeResumeGraph(w.t, r, id)
			merged[id], again = true, true
		}
	}
	for _, id := range r.batches[0] {
		if !merged[id] {
			w.t.Errorf("%s was never merged", id)
			continue
		}
		if got := git(w.t, w.root, "show", feature+":p"+string(id)+".txt"); got != string(id) {
			w.t.Errorf("p%s.txt in %s is %q", id, feature, got)
		}
	}
}

func (w *resumeGraphWorld) sessions() string { return w.launc.startedOrder() }

func mergedOf(rp *resumePlan) string {
	var out []string
	for id := range rp.merged {
		out = append(out, string(id))
	}
	return strings.Join(sorted(out), " ")
}

// A kill while packages ran: the merged one is skipped, the finished one is judged against its own base, a done
// report without a commit of its own does not finish a package, and the others go on in their sessions.
func TestResumeGraphKilledDuringPackage(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1")
	w.merge("1.1")
	w.commit(w.begin("1.2"), "1.2")
	w.report("1.2", "STATUS: done")
	w.begin("1.3")
	w.report("1.3", "STATUS: done") // beyond the run's base only with 1.1's commits
	r, rp := w.prepare(Options{})
	if rp.first != 1 || rp.baseHead != w.base || mergedOf(rp) != "1.1" || len(rp.toMerge) != 0 || rp.integrateOnly {
		t.Errorf("plan %+v", rp)
	}
	if !rp.modes["1.1"].skip || !rp.modes["1.2"].finalize || rp.modes["1.3"].resumeID != "s1.3" || !reflect.DeepEqual(rp.modes["1.4"], mode{}) {
		t.Errorf("modes %+v", rp.modes)
	}
	w.standIn(r, rp)
	if got := w.sessions(); got != "1.3 1.4" {
		t.Errorf("sessions %q", got)
	}
}

// A kill while wavego merged: what is in the branch without a pkg.merged is merged again, in the order the packages
// ended, and the merge left half done is aborted, but not by a dry run.
func TestResumeGraphKilledDuringMerge(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.2")
	w.done("1.1")
	git(t, w.r.work, "merge", "--quiet", "--no-ff", "-m", "merge 1.2", "wt/tp/1.2")
	git(t, w.r.work, "merge", "--quiet", "--no-ff", "--no-commit", "wt/tp/1.1")
	repo := w.r.workRepo()

	r, rp := w.prepare(Options{DryRun: true})
	r.printResume(rp)
	if out := w.out.String(); !repo.MergeInProgress() || !strings.Contains(out, "the merge of 1.1 was cut off; it would be aborted") ||
		!strings.Contains(out, "1.1      done, not merged yet: it is merged first") || !strings.Contains(out, "1.3      fresh session; first it waits on 1.1") {
		t.Errorf("dry run, merging %t:\n%s", repo.MergeInProgress(), out)
	}
	writeFile(t, filepath.Join(w.r.work, "mine.txt"), "x")
	w.refused(Options{}, "1 uncommitted files (mine.txt)")
	if err := os.Remove(filepath.Join(w.r.work, "mine.txt")); err != nil {
		t.Fatal(err)
	}

	r, rp = w.prepare(Options{})
	if joinIDs(rp.toMerge) != "1.2 1.1" || len(rp.merged) != 0 {
		t.Errorf("to merge %v, merged %v", rp.toMerge, rp.merged)
	}
	w.standIn(r, rp)
	if got := w.sessions(); got != "1.3 1.4" || len(r.notes) != 1 || !strings.Contains(r.notes[0], "merge of 1.1 was cut off") {
		t.Errorf("sessions %q, notes %q", got, r.notes)
	}
}

// A merge that wavego did not start is not aborted.
func TestResumeGraphForeignMergeRefused(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1")
	git(t, w.r.work, "merge", "--quiet", "--no-ff", "--no-commit", "other")
	w.refused(Options{}, "a merge is in progress in the run checkout", "somebody other than wavego", "wavego rollback "+w.r.id)
	if !w.r.workRepo().MergeInProgress() {
		t.Error("the merge is gone")
	}
}

// A kill during a join session: the merge it left is refused; without one the run goes on, with the packages it had
// still to merge and every note that no finished join applied.
func TestResumeGraphKilledDuringJoin(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1", "integration: register a in", "  the table", "- integration: none")
	w.merge("1.1")
	w.r.emitData(core.EvJoinStarted, 1, core.JoinPkg(1), core.JoinStartedData{K: 1, Why: core.JoinNotes, PreHead: w.head(feature)})
	w.r.emitData(core.EvJoinFinished, 1, core.JoinPkg(1), core.JoinFinishedData{K: 1, OK: true, Head: w.head(feature)})
	writeFile(t, filepath.Join(core.JoinDir(w.r.run.Dir(), 1), "notes.txt"), "1.1: integration: register a in the table\n")
	w.done("1.2", "integration: add b", "**integration:** add c")
	w.r.emitData(core.EvJoinStarted, 1, core.JoinPkg(2), core.JoinStartedData{K: 2, Why: core.JoinConflict,
		Packages: []core.PackageID{"1.2"}, PreHead: w.head(feature)})
	writeFile(t, filepath.Join(core.JoinDir(w.r.run.Dir(), 2), "notes.txt"), "1.2: integration: add b\n")

	git(t, w.r.work, "merge", "--quiet", "--no-ff", "--no-commit", "wt/tp/1.2")
	w.refused(Options{}, "left by the join session join-2", "wavego rollback "+w.r.id)
	git(t, w.r.work, "merge", "--abort")
	writeFile(t, filepath.Join(w.r.work, "half.txt"), "x")
	w.refused(Options{}, "half.txt", "wavego rollback "+w.r.id)
	if err := os.Remove(filepath.Join(w.r.work, "half.txt")); err != nil {
		t.Fatal(err)
	}

	r, rp := w.prepare(Options{})
	if mergedOf(rp) != "1.1" || joinIDs(rp.toMerge) != "1.2" {
		t.Errorf("merged %v, to merge %v", rp.merged, rp.toMerge)
	}
	if want := []string{"1.2: integration: add b", "1.2: integration: add c"}; !reflect.DeepEqual(rp.openNotes, want) {
		t.Errorf("open notes %q", rp.openNotes)
	}
	w.standIn(r, rp)
	if got := w.sessions(); got != "1.3 1.4" {
		t.Errorf("sessions %q", got)
	}
}

// A kill between the last merge and the finish: nothing is run or merged again. Once the finishing session is done,
// the resumed run only completes.
func TestResumeGraphKilledBeforeFinish(t *testing.T) {
	w := newResumeGraphWorld(t)
	for _, id := range []core.PackageID{"1.1", "1.2", "1.3", "1.4"} {
		w.done(id, "integration: note of "+string(id))
		w.merge(id)
	}
	r, rp := w.prepare(Options{})
	if rp.first != 1 || !rp.integrateOnly || len(rp.toMerge) != 0 || mergedOf(rp) != "1.1 1.2 1.3 1.4" || len(rp.openNotes) != 4 {
		t.Errorf("plan %+v", rp)
	}
	w.standIn(r, rp)

	// The finishing session left a merge: it is not wavego's to abort.
	r.emitData(core.EvIntegrationStarted, 1, core.IntegrationPkg(1), core.IntegrationStartedData{PreHead: w.head(feature)})
	git(t, r.work, "merge", "--quiet", "--no-ff", "--no-commit", "other")
	w.refused(Options{}, "left by the finishing session")
	git(t, r.work, "merge", "--abort")

	r.emitData(core.EvIntegrationFinished, 1, core.IntegrationPkg(1), core.IntegrationFinishedData{OK: true, Head: w.head(feature)})
	r.emitData(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true})
	if err := Resume(context.Background(), w.deps(), w.r.id, Options{}); err != nil {
		t.Fatalf("resume of a done batch: %v", err)
	}
	if st := w.runState(); st.Status != core.RunFinished || w.sessions() != "" {
		t.Errorf("status %s, sessions %q", st.Status, w.sessions())
	}
}

// A stop on a failed and a left package: the first goes on in its session, the second from its branch, whose log
// starts at its own base.
func TestResumeGraphStoppedOnFailedPackage(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1")
	w.merge("1.1")
	w.begin("1.2")
	w.r.emitData(core.EvPkgFinalized, 1, "1.2", core.PkgFinalizedData{Verdict: core.VerdictFailed, Stage: core.StageSession, Reason: "killed"})
	w.commit(w.begin("1.3"), "1.3")
	w.report("1.3", "STATUS: stopped")
	w.r.emitData(core.EvPkgFinalized, 1, "1.3", core.PkgFinalizedData{Verdict: core.VerdictLeft, Stage: core.StageReport, Reason: "stopped"})
	w.end(core.RunStopped, "1.2 failed")
	if _, err := WriteResumeNote(w.r.run.Dir(), "Mind the tests."); err != nil {
		t.Fatal(err)
	}
	r, rp := w.prepare(Options{})
	if m := rp.modes["1.2"]; m.resumeID != "s1.2" || !strings.Contains(m.reason, "killed") {
		t.Errorf("1.2 %+v", m)
	}
	if c := rp.modes["1.3"].cont; c == nil || len(c.Log) != 1 || !reflect.DeepEqual(c.Files, []string{"p1.3.txt"}) {
		t.Errorf("1.3 continues with %+v", c)
	}
	w.standIn(r, rp)
	if got := w.sessions(); got != "1.2 1.3 1.4" {
		t.Errorf("sessions %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(w.pkgDir("1.4"), "brief.md")); !strings.Contains(string(b), "Mind the tests.") {
		t.Error("1.4's brief lacks the note of the resume")
	}
}

// An answered question goes on in its session; an unanswered one stays in question.
func TestResumeGraphAnsweredQuestion(t *testing.T) {
	w := newResumeGraphWorld(t)
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		w.begin(id)
		w.r.emitData(core.EvPkgQuestion, 1, id, core.PkgQuestionData{Questions: []string{"1. Which?"}, Session: "s" + string(id)})
	}
	w.end(core.RunStopped, "questions")
	writeFile(t, answerPath(w.r.run.Dir(), "1.1"), "The first.\n")
	r, rp := w.prepare(Options{})
	if asked := r.resumeExtra().asked; !rp.modes["1.1"].question || !rp.modes["1.2"].question || !asked["1.1"].answered() || !asked["1.2"].waiting() {
		t.Errorf("modes %+v, asked %+v", rp.modes, asked)
	}
	writeFile(t, answerPath(w.r.run.Dir(), "1.2"), "The second.\n")
	r, rp = w.prepare(Options{})
	w.standIn(r, rp)
	if got := w.sessions(); got != "1.1 1.2 1.3 1.4" {
		t.Errorf("sessions %q", got)
	}
	if s := w.launc.specs[0]; s.ResumeID != "s1.1" || !strings.Contains(s.Prompt, "The first.") {
		t.Errorf("1.1 went on with %+v", s)
	}
}

// Rollback goes back to the commit before the run, refuses a batch or a join of its own, and the resume after it
// merges the done packages again, whose notes are open again.
func TestRollbackGraph(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1", "integration: add a")
	w.merge("1.1")
	w.done("1.2")
	w.merge("1.2")
	w.r.emitData(core.EvJoinStarted, 1, core.JoinPkg(1), core.JoinStartedData{K: 1, Why: core.JoinNotes})
	w.r.emitData(core.EvJoinFinished, 1, core.JoinPkg(1), core.JoinFinishedData{K: 1, OK: true})
	writeFile(t, filepath.Join(core.JoinDir(w.r.run.Dir(), 1), "notes.txt"), "1.1: integration: add a\n")
	// The finishing session's pre-head is not the commit before the run.
	writeFile(t, filepath.Join(w.r.run.BatchDir(1), "pre-head"), w.head(feature)+"\n")
	w.r.emitData(core.EvIntegrationStarted, 1, core.IntegrationPkg(1), core.IntegrationStartedData{PreHead: w.head(feature)})
	w.end(core.RunStopped, "x")
	before := w.head(feature)

	if err := Rollback(w.deps(), w.r.id, 2, true, nil); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "has no batch 2") ||
		!strings.Contains(err.Error(), "`wavego rollback "+w.r.id+"`") {
		t.Errorf("--batch 2: %v", err)
	}
	if w.head(feature) != before {
		t.Fatal("the refused rollback moved the branch")
	}
	if err := Rollback(w.deps(), w.r.id, 0, false, strings.NewReader("y\n")); err != nil {
		t.Fatal(err)
	}
	if got := w.head(feature); got != w.base {
		t.Errorf("%s is at %s, want %s", feature, got, w.base)
	}
	if out := w.out.String(); !strings.Contains(out, "the whole graph: feat/tp goes from "+before+" back to "+w.base+" (the commit before the run)") ||
		strings.Contains(out, "batch 1") {
		t.Errorf("output:\n%s", out)
	}
	evs, err := w.r.run.Events()
	if err != nil {
		t.Fatal(err)
	}
	st := core.Fold(evs)
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		if p := st.Pkg(id); p.Merged || !p.MergedAt.IsZero() || p.Status != core.PkgDone {
			t.Errorf("after the rollback %s is %s, merged %t", id, p.Status, p.Merged)
		}
	}
	r, rp := w.prepare(Options{})
	if len(rp.merged) != 0 || joinIDs(rp.toMerge) != "1.1 1.2" || !reflect.DeepEqual(rp.openNotes, []string{"1.1: integration: add a"}) {
		t.Errorf("after the rollback: %+v", rp)
	}
	w.standIn(r, rp)
	if got := w.sessions(); got != "1.3 1.4" {
		t.Errorf("sessions %q", got)
	}
	// The run's base stays the first one after a resume.
	r.emitData(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: r.batches[0], BaseHead: w.head(feature)})
	if err := Rollback(w.deps(), w.r.id, 1, true, nil); err != nil || w.head(feature) != w.base {
		t.Errorf("the second rollback: %v, at %s", err, w.head(feature))
	}
}

// A rollback that was killed between the reset and its events is finished by the next one.
func TestRollbackGraphCutOff(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1")
	w.merge("1.1")
	w.end(core.RunStopped, "x")
	git(t, w.r.work, "reset", "--quiet", "--hard", w.base)
	if err := Rollback(w.deps(), w.r.id, 0, true, nil); err != nil {
		t.Fatal(err)
	}
	evs, err := w.r.run.Events()
	if err != nil {
		t.Fatal(err)
	}
	if st := core.Fold(evs); st.Pkg("1.1").Merged {
		t.Error("1.1 is still on record as merged")
	}
	if _, rp := w.prepare(Options{}); joinIDs(rp.toMerge) != "1.1" {
		t.Errorf("the resume merges %q, want 1.1", joinIDs(rp.toMerge))
	}
}

func TestRollbackGraphNothingStarted(t *testing.T) {
	w := newWorld(t, "1.1")
	r := w.store.add(t, ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: prefix, Plan: planDir, Feature: feature,
		Graph: map[core.PackageID][]core.PackageID{"1.1": nil}}))
	if err := Rollback(w.deps(), r.ID(), 0, true, nil); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "started no package") {
		t.Errorf("err %v", err)
	}
}

// --trust-git takes git's side of a merge that is not in the branch and of a branch that is gone.
func TestResumeGraphGitDisagrees(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1")
	w.merge("1.1")
	w.done("1.2")
	git(t, w.r.work, "reset", "--quiet", "--hard", w.base)
	git(t, w.root, "branch", "-D", "wt/tp/1.2")
	w.refused(Options{}, "1.1 is merged with the commit", "feat/tp does not have it", "1.2 is done on the branch wt/tp/1.2", "--trust-git")
	r, rp := w.prepare(Options{TrustGit: true})
	if joinIDs(rp.toMerge) != "1.1" || rp.modes["1.2"].skip || len(rp.merged) != 0 {
		t.Errorf("plan %+v", rp)
	}
	w.standIn(r, rp)
	if got := w.sessions(); got != "1.2 1.3 1.4" {
		t.Errorf("sessions %q", got)
	}
}

// --reload-plan takes new and changed rows of packages that did not start; a started package's row must be the one
// it started with. Without it the run's copy is used.
func TestResumeGraphReloadPlan(t *testing.T) {
	w := newResumeGraphWorld(t)
	w.done("1.1")
	w.merge("1.1")
	w.begin("1.2")
	reload := Options{ReloadPlan: true}

	w.writePlan(w.src.Path(), "1.1\tone\t-", "1.2\ttwo\t1.1", "1.3\tthree\t1.1", "1.4\tfour\t1.2 1.3")
	w.refused(reload, "changed the rows of 1.2, which already started")
	w.writePlan(w.src.Path(), "1.2\ttwo\t-", "1.3\tthree\t-", "1.4\tfour\t1.2 1.3")
	w.refused(reload, "no longer has 1.1, which already started")

	w.writePlan(w.src.Path(), "1.1\tone\t-", "1.2\ttwo\t-", "1.3\tthree\t1.1 1.5", "1.4\tfour\t1.2 1.3", "1.5\tfive\t1.1")
	if r, _ := w.prepare(Options{}); joinIDs(r.batches[0]) != "1.1 1.2 1.3 1.4" {
		t.Errorf("without --reload-plan: %v", r.batches)
	}
	w.launc.scripts["1.5"] = func(sp core.SessionSpec) core.SessionResult {
		w.commit(sp.Dir, "1.5")
		writeReport(sp, "STATUS: done")
		return core.SessionResult{}
	}
	r, rp := w.prepare(reload)
	if joinIDs(r.batches[0]) != "1.1 1.2 1.3 1.4 1.5" || rp.modes["1.2"].resumeID != "s1.2" {
		t.Errorf("batches %v, modes %+v", r.batches, rp.modes)
	}
	w.standIn(r, rp)
	if got := w.sessions(); got != "1.2 1.5 1.3 1.4" {
		t.Errorf("sessions %q", got)
	}
}

// A repository plan is read from its folder at every resume; the run's copy follows, so that a row changed before
// its package started is not refused later.
func TestResumeGraphRepoPlanRows(t *testing.T) {
	g := &resumeGraphWorld{gitWorld: &gitWorld{world: newWorld(t, "1.1")}}
	w := g.world
	dir := filepath.Join(w.root, planDir)
	g.writePlan(dir, "1.1\tone\t-", "1.2\ttwo\t-")
	run := w.store.add(t, ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: prefix, Plan: planDir, Feature: feature,
		Batches: [][]core.PackageID{{"1.1", "1.2"}}, Graph: map[core.PackageID][]core.PackageID{"1.1": nil, "1.2": nil}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}, BaseHead: "base000"}))
	g.writePlan(filepath.Join(run.Dir(), "plan"), "1.1\tone\t-", "1.2\ttwo\t-")
	start := func(id core.PackageID) {
		w.repo.worktrees[w.repo.WorktreePath(prefix, id)] = true
		_ = run.Emit(ev(core.EvPkgWorktree, 1, id, core.PkgWorktreeData{Base: "base000"}))
	}
	start("1.1")
	g.writePlan(dir, "1.1\tone\t-", "1.2\ttwo\t1.1")
	if _, _, err := prepareResume(w.deps(), run.ID(), Options{}); err != nil || !strings.Contains(w.out.String(), "RUN.tsv changed: 1.2: its row changed") {
		t.Fatalf("a waiting row: %v\n%s", err, w.out.String())
	}
	start("1.2")
	if _, _, err := prepareResume(w.deps(), run.ID(), Options{}); err != nil {
		t.Errorf("the row 1.2 started with: %v", err)
	}
	g.writePlan(dir, "1.1\tone\t-", "1.2\ttwo\t-")
	if _, _, err := prepareResume(w.deps(), run.ID(), Options{}); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "the rows of 1.2") {
		t.Errorf("a started row: %v", err)
	}
}

// A run keeps its kind: batches do not become a graph, nor a graph batches.
func TestResumeGraphKindKept(t *testing.T) {
	w := newResumeGraphWorld(t)
	writeFile(t, filepath.Join(w.src.Path(), "RUN.tsv"), "# prefix: tp\n# package\ttitle\n1.1\tone\n1.2\ttwo\n1.3\tthree\n1.4\tfour\n")
	w.refused(Options{ReloadPlan: true}, "no after column any more")

	b := newWorld(t, "1.1 1.2 1.3 1.4 1.5", "2.1")
	r := stoppedRun(t, b)
	(&resumeGraphWorld{gitWorld: &gitWorld{world: b}}).writePlan(filepath.Join(b.root, planDir), "1.1\tone\t-")
	if _, _, err := prepareResume(b.deps(), r.ID(), Options{}); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "was started with batches") {
		t.Errorf("err %v", err)
	}
}

// --unhold releases a package of the graph; the dry run says what a hold keeps from starting.
func TestResumeGraphUnhold(t *testing.T) {
	w := newResumeGraphWorld(t, "1.1\tone\t-\thold", "1.2\ttwo\t1.1\t")
	w.end(core.RunStopped, "on hold: 1.1")
	r, rp := w.prepare(Options{DryRun: true})
	r.printResume(rp)
	if out := w.out.String(); !strings.Contains(out, "1.1      on hold: it does not start, nor does what waits on it") {
		t.Errorf("output:\n%s", out)
	}
	w.refused(Options{UnholdPkgs: []string{"9.9"}}, "9.9 is no package of run")
	r, rp = w.prepare(Options{UnholdPkgs: []string{"1.1"}})
	w.standIn(r, rp)
	if st := w.runState(); w.sessions() != "1.1 1.2" || !st.Pkg("1.1").Unheld {
		t.Errorf("sessions %q", w.sessions())
	}
}
