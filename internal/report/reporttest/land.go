// Package reporttest seeds runs for the tests of the reports, the status and the chat tools.
package reporttest

import (
	"strconv"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// WaitingPRBase is the address of the pull requests of SeedWaitingLand, without their number.
const WaitingPRBase = "https://github.com/example-org/example-app/pull/"

// SeedWaitingLand writes a finished land run of storetest.RepoA, created at at, and returns its id. Its six
// pull requests, each read with its address:
//
//	pr-11: approved; one session; merged by squash.
//	pr-12: waiting on you, stage review: waits for octo-user to review again.
//	pr-13: waiting on you, stage ci_blocked: CI could not start and no local checks are known.
//	pr-14: waiting on you, stage protected: the forge refused the merge, required checks did not run.
//	pr-15: left: the fix needs a decision.
//	pr-16: failed: the push was refused.
func SeedWaitingLand(t testing.TB, home string, at time.Time) string {
	t.Helper()
	clk := core.NewFakeClock(at)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatalf("reporttest: %v", err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, Prefix: core.LandPrefix})
	if err != nil {
		t.Fatalf("reporttest: %v", err)
	}
	emit := func(typ string, batch int, pkg core.PackageID, data any) {
		t.Helper()
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = batch, pkg
		if err := r.Emit(e); err != nil {
			t.Fatalf("reporttest: %v", err)
		}
		clk.Advance(time.Second)
	}
	var prs []core.PackageID
	for n := 11; n <= 16; n++ {
		prs = append(prs, core.LandPkg(n))
	}
	emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Prefix: core.LandPrefix, Max: 2, Argv: []string{"wavego", "land"}, Batches: [][]core.PackageID{prs}})
	emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: prs, BaseHead: "0000"})
	read := func(n int, answer, action, reason string) {
		emit(core.EvLandRead, 0, core.LandPkg(n), core.LandReadData{Number: n, Answer: answer, Action: action, Reason: reason,
			URL: WaitingPRBase + strconv.Itoa(n)})
	}
	read(11, "approved", "merge", "approved")
	read(12, "changes_requested", "fix_wait", "changes requested by octo-user")
	read(13, "approved", "merge", "approved")
	read(14, "approved", "merge", "approved")
	read(15, "changes_requested", "fix_wait", "changes requested by octo-user")
	read(16, "approved", "fix_merge", "approved with 1 comment")

	emit(core.EvPkgQueued, 1, prs[0], core.PkgQueuedData{Lease: "l-11", Estimate: 2 << 30, Class: "bare"})
	emit(core.EvPkgAdmitted, 1, prs[0], core.PkgAdmittedData{WaitedMS: 1000})
	emit(core.EvSessionStarted, 1, prs[0], core.SessionStartedData{Kind: "package", Model: storetest.Model, Effort: "medium", SessionID: "s-11"})
	emit(core.EvSessionExited, 1, prs[0], core.SessionExitedData{DurationMS: 30000, Turns: 5, TerminalReason: "completed",
		Usage: core.Usage{Input: 1000, Output: 100, CostUSD: 0.5, ByModel: map[string]core.Usage{storetest.Model: {Input: 1000, Output: 100, CostUSD: 0.5}}}})
	emit(core.EvLandCI, 0, prs[0], core.LandCIData{Number: 11, State: core.CIPass})
	emit(core.EvLandMerged, 0, prs[0], core.LandMergedData{Number: 11, Method: "squash", BranchDeleted: true})
	final := func(n int, verdict, stage, reason string) {
		emit(core.EvPkgFinalized, 1, core.LandPkg(n), core.PkgFinalizedData{Verdict: verdict, Stage: stage, Reason: reason})
	}
	final(11, core.VerdictMerged, "", "merged by squash")
	final(12, core.VerdictWaiting, core.StageReview, "waits for octo-user to review again")
	final(13, core.VerdictWaiting, core.StageCIBlocked, "CI could not start: the account's payments failed")
	final(14, core.VerdictWaiting, core.StageProtected, "the forge refused the merge: required checks did not run")
	final(15, core.VerdictLeft, core.StageReview, "the fix needs a decision")
	final(16, core.VerdictFailed, core.StagePush, "the push was refused")
	emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	return r.ID()
}
