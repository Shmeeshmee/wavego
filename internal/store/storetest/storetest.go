// Package storetest seeds a store for the packages that only read it.
package storetest

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The seed's fixed facts, for the tests of the packages that read it.
const (
	ProjectA = "alpha"       // runs 0 and 1
	ProjectB = "beta"        // runs 2 and 3
	RepoA    = "/seed/alpha" // the repository of ProjectA
	RepoB    = "/seed/beta"  // the repository of ProjectB
	Model    = "claude-opus-5-5"
	Subagent = "claude-haiku-4-5" // the model of run 1's subagent
	PRURL    = "https://github.com/seed/alpha/pull/1"
)

// Start is when the first seeded run was created; the others follow on later days (see Seed).
var Start = time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)

// seeder writes events with a fake clock that moves one second per event.
type seeder struct {
	t   testing.TB
	clk *core.FakeClock
	r   core.Run
}

// emit writes one event and returns its time.
func (s *seeder) emit(typ string, batch int, pkg core.PackageID, data any) time.Time {
	s.t.Helper()
	at := s.clk.Now().UTC().Truncate(time.Millisecond)
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	if err := s.r.Emit(e); err != nil {
		s.t.Fatalf("storetest: %v", err)
	}
	s.clk.Advance(time.Second)
	return at
}

func usage(in, out int64, cost float64, models ...string) core.Usage {
	u := core.Usage{Input: in, Output: out, CacheRead: 10 * in, CacheWrite: in, CostUSD: cost, ByModel: map[string]core.Usage{}}
	share := int64(len(models))
	for _, m := range models {
		u.ByModel[m] = core.Usage{Input: in / share, Output: out / share, CacheRead: 10 * in / share, CacheWrite: in / share,
			CostUSD: cost / float64(share)}
	}
	return u
}

// pkg runs a whole package: queued, admitted (after waited), worktree, session, tools, checks, peak, done.
func (s *seeder) pkg(batch int, id core.PackageID, waited time.Duration, tools []string, checks []bool, u core.Usage, peak int64) {
	s.emit(core.EvPkgQueued, batch, id, core.PkgQueuedData{Lease: "l-" + string(id), Estimate: 4 << 30})
	s.emit(core.EvPkgAdmitted, batch, id, core.PkgAdmittedData{WaitedMS: waited.Milliseconds()})
	s.emit(core.EvPkgWorktree, batch, id, core.PkgWorktreeData{Path: "/seed/wt-" + string(id), Branch: "wt/seed/" + string(id), Created: true})
	s.emit(core.EvSessionStarted, batch, id, core.SessionStartedData{Kind: "package", PID: 100, Model: Model, Effort: "medium",
		SessionID: "s-" + string(id), BriefBytes: 1000})
	for i, name := range tools {
		tid := "t" + string(rune('a'+i))
		s.emit(core.EvToolStarted, batch, id, core.ToolStartedData{ID: tid, Name: name, Summary: name + " something"})
		s.emit(core.EvToolFinished, batch, id, core.ToolFinishedData{ID: tid, OK: true, DurationMS: int64(1000 * (i + 1))})
	}
	for _, ok := range checks {
		exit := 0
		if !ok {
			exit = 1
		}
		s.emit(core.EvCheckFinished, batch, id, core.CheckFinishedData{Name: "go test", OK: ok, Exit: exit, DurationMS: 4000,
			Log: "checks/1-go-test.log"})
	}
	s.emit(core.EvSessionExited, batch, id, core.SessionExitedData{DurationMS: 60000, Turns: 12, TerminalReason: "completed", Usage: u})
	s.emit(core.EvMemPeak, batch, id, core.MemPeakData{CgroupBytes: peak, DockerBytes: 0, Estimate: 4 << 30})
	s.emit(core.EvPkgFinalized, batch, id, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "c0ffee" + string(id)})
}

// integrate runs batch n's integration through to batch.finished.
func (s *seeder) integrate(n int) {
	ip := core.IntegrationPkg(n)
	s.emit(core.EvIntegrationStarted, n, ip, core.IntegrationStartedData{PreHead: "aaaa"})
	s.emit(core.EvSessionStarted, n, ip, core.SessionStartedData{Kind: "integration", Model: Model, Effort: "medium", SessionID: "s-int"})
	s.emit(core.EvSessionExited, n, ip, core.SessionExitedData{DurationMS: 30000, Turns: 3, Usage: usage(100, 50, 0.1, Model)})
	s.emit(core.EvIntegrationFinished, n, ip, core.IntegrationFinishedData{OK: true, Head: "bbbb"})
	s.emit(core.EvBatchFinished, n, "", core.BatchFinishedData{OK: true})
}

// Seed writes four runs into the store at home and returns their run ids, oldest first:
//
//	0: alpha, prefix a1, started Start; batch 1 = 1.1, 1.2; all done; PR opened (PRURL); finished.
//	   1.1: tools Read (1s) and Bash (2s), checks "go test" failed then passed, waited 1s, peak 3 GiB.
//	   1.2: tool Edit (1s), one passing check, waited 3s, peak 5 GiB.
//	1: alpha, prefix a2, started Start+7d; batch 1 = 2.1 (Read 1s, one passing check, a Subagent share); finished.
//	2: beta, prefix b1, started Start+8d; batch 1 = 1.1 (Grep 1s, Read 2s, a failed then a passed check); finished.
//	3: beta, prefix b2, started Start+9d; batch 1 = 3.1 running (a tool started, not finished), 3.2 queued;
//	   running.
//
// Every finished package's session reports Model; each batch has an integration session.
func Seed(t testing.TB, home string) []string {
	t.Helper()
	clk := core.NewFakeClock(Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatalf("storetest.Seed: %v", err)
	}
	defer st.Close()
	var ids []string
	newRun := func(repo, prefix string, at time.Time, batches [][]core.PackageID) *seeder {
		clk.Set(at)
		r, err := st.CreateRun(core.RunMeta{Repo: repo, PlanDir: "docs/" + prefix, Prefix: prefix, Feature: "feat/" + prefix})
		if err != nil {
			t.Fatalf("storetest.Seed: %v", err)
		}
		ids = append(ids, r.ID())
		s := &seeder{t: t, clk: clk, r: r}
		project := ProjectA
		if repo == RepoB {
			project = ProjectB
		}
		s.emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: project, Repo: repo, Plan: "docs/" + prefix,
			Prefix: prefix, Feature: "feat/" + prefix, PR: core.PRPlan, Max: 3, Argv: []string{"wavego", "run"}, Batches: batches}) // no PID: no supervisor runs
		s.emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: batches[0], BaseHead: "0000"})
		return s
	}
	finish := func(s *seeder) {
		s.emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	}

	s := newRun(RepoA, "a1", Start, [][]core.PackageID{{"1.1", "1.2"}})
	s.pkg(1, "1.1", time.Second, []string{"Read", "Bash"}, []bool{false, true}, usage(1000, 200, 1.5, Model), 3<<30)
	s.pkg(1, "1.2", 3*time.Second, []string{"Edit"}, []bool{true}, usage(2000, 400, 2.5, Model), 5<<30)
	s.integrate(1)
	s.emit(core.EvPushDone, 0, "", core.PushDoneData{Branch: "feat/a1", Head: "bbbb"})
	s.emit(core.EvPROpened, 0, "", core.PROpenedData{Mode: core.PRPlan, URL: PRURL, Base: "main", Head: "feat/a1", Copilot: "requested"})
	finish(s)

	s = newRun(RepoA, "a2", Start.Add(7*24*time.Hour), [][]core.PackageID{{"2.1"}})
	s.pkg(1, "2.1", 0, []string{"Read"}, []bool{true}, usage(3000, 600, 3.0, Model, Subagent), 2<<30)
	s.integrate(1)
	finish(s)

	s = newRun(RepoB, "b1", Start.Add(8*24*time.Hour), [][]core.PackageID{{"1.1"}})
	s.pkg(1, "1.1", 2*time.Second, []string{"Grep", "Read"}, []bool{false, true}, usage(500, 100, 0.5, Model), 1<<30)
	s.integrate(1)
	finish(s)

	s = newRun(RepoB, "b2", Start.Add(9*24*time.Hour), [][]core.PackageID{{"3.1", "3.2"}})
	s.emit(core.EvPkgQueued, 1, "3.1", core.PkgQueuedData{Lease: "l-3.1", Estimate: 4 << 30})
	s.emit(core.EvPkgAdmitted, 1, "3.1", core.PkgAdmittedData{WaitedMS: 0})
	s.emit(core.EvSessionStarted, 1, "3.1", core.SessionStartedData{Kind: "package", Model: Model, Effort: "medium", SessionID: "s-3.1"})
	s.emit(core.EvToolStarted, 1, "3.1", core.ToolStartedData{ID: "ta", Name: "Bash", Summary: "go test ./..."})
	s.emit(core.EvPkgQueued, 1, "3.2", core.PkgQueuedData{Lease: "l-3.2", Estimate: 4 << 30})
	return ids
}

// The seeded land run's facts (SeedLand).
const (
	LandPRBase = "https://github.com/seed/alpha/pull/" // the address of a pull request of RepoA, without its number
	LandCost1  = 1.25                                  // the cost of pr-1's session
	LandCost2  = 0.75                                  // the cost of each of pr-2's two sessions
)

// SeedLand writes a finished land run of RepoA, created at at, and returns its id. Its pull requests:
//
//	pr-1: approved with one comment; one session fixes it, pushes, replies "fixed"; CI passes; merged by squash.
//	      It is the pull request run 0 of Seed opened (PRURL).
//	pr-2: changes requested; two sessions (the second after failing CI), a reply "disagree"; waits for the
//	      reviewer (stage review).
//	pr-3: no word from a reviewer; skipped, never queued.
func SeedLand(t testing.TB, home string, at time.Time) string {
	t.Helper()
	clk := core.NewFakeClock(at)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatalf("storetest.SeedLand: %v", err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Repo: RepoA, Prefix: core.LandPrefix})
	if err != nil {
		t.Fatalf("storetest.SeedLand: %v", err)
	}
	s := &seeder{t: t, clk: clk, r: r}
	prs := []core.PackageID{core.LandPkg(1), core.LandPkg(2), core.LandPkg(3)}
	s.emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: ProjectA, Repo: RepoA, Prefix: core.LandPrefix,
		Max: 2, Argv: []string{"wavego", "land"}, Batches: [][]core.PackageID{prs}})
	s.emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: prs, BaseHead: "0000"})
	session := func(pkg core.PackageID, n int, cost float64) {
		id := string(pkg) + "-" + string(rune('0'+n))
		s.emit(core.EvPkgQueued, 1, pkg, core.PkgQueuedData{Lease: "l-" + id, Estimate: 2 << 30, Class: "bare"})
		s.emit(core.EvPkgAdmitted, 1, pkg, core.PkgAdmittedData{WaitedMS: 1000})
		s.emit(core.EvSessionStarted, 1, pkg, core.SessionStartedData{Kind: "package", Model: Model, Effort: "medium", SessionID: "s-" + id})
		s.emit(core.EvSessionExited, 1, pkg, core.SessionExitedData{DurationMS: 30000, Turns: 5, TerminalReason: "completed",
			Usage: usage(1000, 100, cost, Model)})
	}
	s.emit(core.EvLandRead, 0, prs[0], core.LandReadData{Number: 1, Answer: "approved", Action: "fix_merge", Reason: "approved with 1 comment", Comments: 1})
	s.emit(core.EvLandRead, 0, prs[1], core.LandReadData{Number: 2, Answer: "changes_requested", Action: "fix_wait", Reason: "changes requested by octo-user", Comments: 2})
	s.emit(core.EvLandRead, 0, prs[2], core.LandReadData{Number: 3, Answer: "none", Action: "skip", Reason: "not reviewed"})
	s.emit(core.EvPkgFinalized, 1, prs[2], core.PkgFinalizedData{Verdict: core.VerdictSkipped, Reason: "not reviewed"})

	session(prs[0], 1, LandCost1)
	s.emit(core.EvLandPushed, 0, prs[0], core.LandPushedData{Number: 1, Head: "1111aaaa"})
	s.emit(core.EvLandReplied, 0, prs[0], core.LandRepliedData{Number: 1, Comment: "c1", Verdict: "fixed"})
	s.emit(core.EvLandCI, 0, prs[0], core.LandCIData{Number: 1, State: core.CIPass})
	s.emit(core.EvLandMerged, 0, prs[0], core.LandMergedData{Number: 1, Method: "squash", BranchDeleted: true})
	s.emit(core.EvPkgFinalized, 1, prs[0], core.PkgFinalizedData{Verdict: core.VerdictMerged, Reason: "merged by squash", Commit: "1111aaaa"})

	session(prs[1], 1, LandCost2)
	s.emit(core.EvLandPushed, 0, prs[1], core.LandPushedData{Number: 2, Head: "2222aaaa"})
	s.emit(core.EvLandCI, 0, prs[1], core.LandCIData{Number: 2, State: core.CIFail})
	session(prs[1], 2, LandCost2)
	s.emit(core.EvLandPushed, 0, prs[1], core.LandPushedData{Number: 2, Head: "2222bbbb"})
	s.emit(core.EvLandReplied, 0, prs[1], core.LandRepliedData{Number: 2, Comment: "c2", Verdict: "disagree"})
	s.emit(core.EvLandCI, 0, prs[1], core.LandCIData{Number: 2, State: core.CIPass})
	s.emit(core.EvPkgFinalized, 1, prs[1], core.PkgFinalizedData{Verdict: core.VerdictWaiting, Stage: core.StageReview,
		Reason: "waits for octo-user to review again"})
	s.emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	return r.ID()
}
