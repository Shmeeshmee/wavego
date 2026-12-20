package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// interruptedBeforeWorktree is a run interrupted by a signal while 1.1 was only queued and 1.2 only admitted:
// neither has a pkg.worktree, and git has no branch for either. 1.3 had its worktree and a session.
func interruptedBeforeWorktree(t *testing.T, w *world) *fakeRun {
	t.Helper()
	b1 := []core.PackageID{"1.1", "1.2", "1.3"}
	events := []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Prefix: prefix, Plan: planDir, Feature: feature, PID: 99,
			Batches: [][]core.PackageID{b1}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: b1, BaseHead: "base000"}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l"}),
		ev(core.EvPkgQueued, 1, "1.2", core.PkgQueuedData{Lease: "l"}),
		ev(core.EvPkgAdmitted, 1, "1.2", core.PkgAdmittedData{}),
		ev(core.EvPkgQueued, 1, "1.3", core.PkgQueuedData{Lease: "l"}),
		ev(core.EvPkgAdmitted, 1, "1.3", core.PkgAdmittedData{}),
		ev(core.EvPkgWorktree, 1, "1.3", core.PkgWorktreeData{Path: w.repo.WorktreePath(prefix, "1.3")}),
		ev(core.EvSessionStarted, 1, "1.3", core.SessionStartedData{SessionID: "s3"}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunInterrupted, Reason: "signal"}),
	}
	w.repo.worktrees[w.repo.WorktreePath(prefix, "1.3")] = true
	if w.repo.goneBr == nil {
		w.repo.goneBr = map[string]bool{}
	}
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		w.repo.goneBr[w.repo.WorktreeBranch(prefix, id)] = true
	}
	return w.store.add(t, events...)
}

func TestResumeQueuedAndAdmittedStartFresh(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3")
	r := interruptedBeforeWorktree(t, w)
	st, _ := r.State()
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		if p := pkgIn(&st, 1, id); p == nil || p.Status != core.PkgInterrupted {
			t.Fatalf("%s before the resume: %+v", id, p)
		}
	}
	// Their branches are gone because they were never made: no "events and git disagree".
	_, rp, err := prepareResume(w.deps(), r.ID(), Options{DryRun: true})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		if m := rp.modes[id]; m != (mode{}) {
			t.Errorf("%s mode %+v, want a fresh start", id, m)
		}
	}
	if m := rp.modes["1.3"]; m.resumeID != "s3" {
		t.Errorf("1.3 mode %+v, want its session resumed", m)
	}
	if err := Resume(context.Background(), w.deps(), r.ID(), Options{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	if strings.Contains(w.out.String(), "disagree") {
		t.Errorf("output names a disagreement:\n%s", w.out.String())
	}
	for _, s := range w.launc.specs {
		switch pkgOf(s) {
		case "1.1", "1.2":
			if s.ResumeID != "" || s.SessionID == "" {
				t.Errorf("%s not started fresh: %+v", pkgOf(s), s)
			}
		}
	}
	st, _ = r.State()
	if st.Status != core.RunFinished {
		t.Errorf("status %s", st.Status)
	}
}

func TestResumeRecordedWorktreeBranchGoneDisagrees(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3")
	r := interruptedBeforeWorktree(t, w)
	w.repo.goneBr[w.repo.WorktreeBranch(prefix, "1.3")] = true
	err := Resume(context.Background(), w.deps(), r.ID(), Options{})
	if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "the events and git disagree") ||
		!strings.Contains(err.Error(), "1.3") || !strings.Contains(err.Error(), "that branch is gone") {
		t.Fatalf("err %v", err)
	}
	for _, id := range []string{"1.1 ", "1.2 "} {
		if strings.Contains(err.Error(), "events: "+id) {
			t.Errorf("the disagreement names %s, which never had a worktree: %v", id, err)
		}
	}
	if w.launc.started() != 0 {
		t.Fatal("sessions started")
	}
}
