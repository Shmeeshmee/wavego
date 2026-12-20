package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func ev(typ string, batch int, pkg core.PackageID, data any) core.Event {
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	return e
}

// stoppedRun is a run whose batch 1 stopped with one package in every row of the resume table.
func stoppedRun(t *testing.T, w *world) *fakeRun {
	t.Helper()
	b1 := []core.PackageID{"1.1", "1.2", "1.3", "1.4", "1.5"}
	worked := func(id core.PackageID, sid string) []core.Event {
		out := []core.Event{
			ev(core.EvPkgQueued, 1, id, core.PkgQueuedData{Lease: "l"}),
			ev(core.EvPkgAdmitted, 1, id, core.PkgAdmittedData{}),
			ev(core.EvPkgWorktree, 1, id, core.PkgWorktreeData{Path: w.repo.WorktreePath(prefix, id)}),
		}
		if sid != "" {
			out = append(out, ev(core.EvSessionStarted, 1, id, core.SessionStartedData{SessionID: sid}))
		}
		w.repo.worktrees[w.repo.WorktreePath(prefix, id)] = true
		return out
	}
	events := []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Prefix: prefix, Plan: planDir, Feature: feature, PID: 99,
			Batches: [][]core.PackageID{b1, {"2.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: b1, BaseHead: "base000"}),
		ev(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "c1.1"}),
	}
	events = append(events, worked("1.2", "s2")...)
	events = append(events, worked("1.3", "s3")...)
	events = append(events, ev(core.EvPkgFinalized, 1, "1.3", core.PkgFinalizedData{Verdict: core.VerdictLeft, Stage: core.StageVerify, Reason: "dirty tree"}))
	events = append(events, worked("1.4", "")...)
	events = append(events, ev(core.EvPkgFinalized, 1, "1.4", core.PkgFinalizedData{Verdict: core.VerdictFailed, Stage: core.StageSession, Reason: "killed"}))
	events = append(events, ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunInterrupted, Reason: "signal"}))
	r := w.store.add(t, events...)
	writeFile(t, filepath.Join(r.Dir(), "packages", "1.2", "report.md"), "STATUS: done\n")
	for _, id := range []core.PackageID{"1.3", "1.4"} {
		w.repo.verdicts[id] = core.Verdict{Stage: core.StageVerify, Reason: "not committed"}
		id := id
		w.launc.scripts[id] = func(s core.SessionSpec) core.SessionResult {
			w.repo.mu.Lock()
			delete(w.repo.verdicts, id)
			w.repo.mu.Unlock()
			writeReport(s, "STATUS: done")
			return core.SessionResult{}
		}
	}
	return r
}

func TestResumeTable(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3 1.4 1.5", "2.1")
	r := stoppedRun(t, w)
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	if got := w.launc.startedOrder(); got != "1.3 1.4 1.5 batch-1 2.1 batch-2" {
		t.Errorf("sessions %q", got)
	}
	byPkg := map[string]core.SessionSpec{}
	for _, s := range w.launc.specs {
		byPkg[string(pkgOf(s))] = s
	}
	if s := byPkg["1.3"]; s.ResumeID != "s3" || s.SessionID != "" || !strings.Contains(s.Prompt+readBrief(t, r, "1.3"), "dirty tree") {
		t.Errorf("1.3 spec %+v", s)
	}
	if s := byPkg["1.4"]; s.ResumeID != "" || s.SessionID == "" || s.Dir != w.repo.WorktreePath(prefix, "1.4") {
		t.Errorf("1.4 spec %+v", s)
	}
	if s := byPkg["1.5"]; s.ResumeID != "" || s.SessionID == "" {
		t.Errorf("1.5 spec %+v", s)
	}
	st, _ := r.State()
	if st.Status != core.RunFinished {
		t.Errorf("status %s", st.Status)
	}
	for _, p := range st.Batches[0].Packages {
		if p.Status != core.PkgDone {
			t.Errorf("%s %s", p.ID, p.Status)
		}
	}
	if w.store.active[prefix] != "" {
		t.Error("the run is still active after it finished")
	}
}

func readBrief(t *testing.T, r *fakeRun, id string) string {
	b, _ := os.ReadFile(filepath.Join(r.Dir(), "packages", id, "brief.md"))
	return string(b)
}

func TestResumeRefusals(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3 1.4 1.5", "2.1")
	r := stoppedRun(t, w)
	running := w.store.add(t, ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: prefix, Plan: planDir, Feature: feature, PID: 99}))
	alive = func(pid int, at time.Time) bool { return pid == 99 }
	if err := Resume(context.Background(), w.deps(), running.ID(), Options{}); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "still running") {
		t.Errorf("alive: %v", err)
	}
	alive = func(int, time.Time) bool { return false }
	// v2.11: the main checkout may be on any branch; a feature branch that is gone refuses.
	w.repo.branch = "other"
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "feat/tp of run") {
		t.Errorf("branch: %v", err)
	}
	w.repo.branch = feature
	w.repo.dirty = func() ([]string, []string) { return []string{"x.go"}, nil }
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); core.ExitCode(err) != 2 {
		t.Errorf("dirty: %v", err)
	}
	w.repo.dirty = nil
	if w.launc.started() != 0 {
		t.Error("a refused resume started a session")
	}
}

func TestResumeGitDisagrees(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3 1.4 1.5", "2.1")
	r := stoppedRun(t, w)
	delete(w.repo.worktrees, w.repo.WorktreePath(prefix, "1.3"))
	err := Resume(context.Background(), w.deps(), r.ID(), Options{})
	if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "that worktree is gone") || !strings.Contains(err.Error(), "--trust-git") {
		t.Fatalf("err %v", err)
	}
	if w.launc.started() != 0 {
		t.Fatal("sessions started")
	}
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{TrustGit: true}); err != nil {
		t.Fatalf("--trust-git: %v", err)
	}
	for _, s := range w.launc.specs {
		if pkgOf(s) == "1.3" && (s.ResumeID != "" || s.SessionID == "") {
			t.Errorf("1.3 with --trust-git: %+v", s)
		}
	}
}

// failedIntegration is a run whose batch 1 packages are done and whose integration failed.
func failedIntegration(t *testing.T, w *world) *fakeRun {
	return failedIntegrationRun(t, w, true)
}

func failedIntegrationRun(t *testing.T, w *world, finished bool) *fakeRun {
	b1 := []core.PackageID{"1.1"}
	events := []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Prefix: prefix, Plan: planDir, Feature: feature, PID: 99,
			Batches: [][]core.PackageID{b1, {"2.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: b1, BaseHead: "base000"}),
		ev(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "c1.1"}),
		ev(core.EvIntegrationStarted, 1, "", core.IntegrationStartedData{PreHead: "pre111"}),
		ev(core.EvIntegrationFinished, 1, "", core.IntegrationFinishedData{OK: false, Stage: core.StageReport}),
		ev(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: false}),
	}
	if finished {
		events = append(events, ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "integration"}))
	}
	r := w.store.add(t, events...)
	writeFile(t, filepath.Join(r.Dir(), "batches", "1", "pre-head"), "pre111\n")
	return r
}

func TestResumeIntegration(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	r := failedIntegration(t, w)
	w.repo.merging = true
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "wavego rollback") {
		t.Errorf("merging: %v", err)
	}
	w.repo.merging = false
	w.repo.dirty = func() ([]string, []string) { return nil, []string{"half.txt"} }
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "rollback") {
		t.Errorf("dirty: %v", err)
	}
	w.repo.dirty = nil
	w.repo.contains = func(ref, commit string) bool { return commit != "pre111" }
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "rollback") {
		t.Errorf("not at pre-head: %v", err)
	}
	w.repo.contains = nil
	if w.launc.started() != 0 {
		t.Fatal("a refused resume started a session")
	}
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := w.launc.startedOrder(); got != "batch-1 2.1 batch-2" {
		t.Errorf("sessions %q", got)
	}
}

func TestResumeFinishedRefused(t *testing.T) {
	w := newWorld(t, "1.1")
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	err := Resume(context.Background(), w.deps(), w.store.only(t).ID(), Options{})
	if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "nothing to resume") {
		t.Errorf("err %v", err)
	}
}

func TestRollback(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	running := failedIntegrationRun(t, w, false)
	alive = func(pid int, at time.Time) bool { return pid == 99 }
	if err := Rollback(w.deps(), running.ID(), 0, true, nil); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "active") {
		t.Errorf("active: %v", err)
	}
	if len(w.repo.resets) != 0 {
		t.Fatal("reset while active")
	}
	alive = func(int, time.Time) bool { return false }
	r := failedIntegration(t, w)

	if err := Rollback(w.deps(), r.ID(), 0, false, strings.NewReader("n\n")); err != nil || len(w.repo.resets) != 0 {
		t.Errorf("declined: %v, resets %v", err, w.repo.resets)
	}
	if out := w.out.String(); !strings.Contains(out, "batch 1") || !strings.Contains(out, "pre111") || !strings.Contains(out, "m1 merge") {
		t.Errorf("output:\n%s", out)
	}

	w.repo.remote = true
	w.repo.contains = func(ref, commit string) bool { return false }
	if err := Rollback(w.deps(), r.ID(), 0, false, strings.NewReader("y\n")); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "--yes") {
		t.Errorf("pushed past: %v", err)
	}
	w.repo.remote, w.repo.contains = false, nil

	w.repo.merging = true
	if err := Rollback(w.deps(), r.ID(), 1, false, strings.NewReader("yes\n")); err != nil {
		t.Fatal(err)
	}
	if strings.Join(w.repo.resets, " ") != "pre111" || !w.repo.aborted {
		t.Errorf("resets %v, aborted %v", w.repo.resets, w.repo.aborted)
	}
	st, _ := r.State()
	if st.Batches[0].Status != core.BatchFailed || st.Status != core.RunStopped {
		t.Errorf("state %s %s", st.Status, st.Batches[0].Status)
	}
	if w.store.active[prefix] != r.ID() {
		t.Error("the rolled-back run is not active")
	}
}

func TestRollbackNothing(t *testing.T) {
	w := newWorld(t, "1.1")
	r := w.store.add(t, ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: prefix, Plan: planDir, Feature: feature}))
	if err := Rollback(w.deps(), r.ID(), 0, true, nil); core.ExitCode(err) != 2 || !errors.Is(err, err) || !strings.Contains(err.Error(), "no integration") {
		t.Errorf("err %v", err)
	}
}
