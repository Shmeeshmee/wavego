package store_test

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

const outcomePR = "https://example.com/example-app/pull/7"

// outcomeRun writes a run that waited for another, resumed 1.1 once, had 1.2 stopped twice by the pressure
// guard, paused once for a rate limit, failed an integration once, ran one session capped, opened a pull
// request and ended stopped.
func outcomeRun(t *testing.T, st *store.Store, clk *setClock, repo string) core.Run {
	t.Helper()
	r, err := st.CreateRun(core.RunMeta{Project: "example-app", Repo: repo, PlanDir: "docs/demo", Prefix: "oc", Feature: "feat/demo"})
	if err != nil {
		t.Fatal(err)
	}
	step := func(typ string, batch int, pkg core.PackageID, data any) {
		t.Helper()
		emit(t, r, typ, batch, pkg, data)
		clk.Set(clk.Now().Add(time.Second))
	}
	step(core.EvRunWaiting, 0, "", core.RunWaitingData{After: "earlier-run", Branch: "feat/demo"})
	step(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: "example-app", Repo: repo, Plan: "docs/demo",
		Prefix: "oc", Feature: "feat/demo", Budget: 25, Batches: [][]core.PackageID{{"1.1", "1.2"}}})
	step(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}})
	step(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s-a", Capped: true, Measured: core.MeasuredCgroup})
	step(core.EvSessionExited, 1, "1.1", core.SessionExitedData{Exit: 1, RateLimited: true})
	step(core.EvQueuePaused, 0, "", core.QueuePausedData{Reason: "rate limit"})
	step(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s-a", Resumed: true, Measured: core.MeasuredTree})
	step(core.EvSessionExited, 1, "1.1", core.SessionExitedData{})
	step(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone})
	for i := 0; i < 2; i++ {
		step(core.EvSessionStarted, 1, "1.2", core.SessionStartedData{Kind: "package", SessionID: "s-b", Measured: core.MeasuredTree})
		step(core.EvSessionExited, 1, "1.2", core.SessionExitedData{Exit: -1, Pressure: true})
	}
	step(core.EvSessionStarted, 1, "1.2", core.SessionStartedData{Kind: "package", SessionID: "s-b", Measured: core.MeasuredTree})
	step(core.EvSessionExited, 1, "1.2", core.SessionExitedData{})
	step(core.EvPkgFinalized, 1, "1.2", core.PkgFinalizedData{Verdict: core.VerdictDone})
	step(core.EvIntegrationStarted, 1, core.IntegrationPkg(1), core.IntegrationStartedData{PreHead: "aaaa"})
	step(core.EvIntegrationFinished, 1, core.IntegrationPkg(1), core.IntegrationFinishedData{OK: false, Stage: "verify"})
	step(core.EvPROpened, 0, "", core.PROpenedData{Mode: core.PRPlan, URL: outcomePR})
	step(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "integration failed"})
	return r
}

func TestHistoryLineCarriesTheOutcome(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := t.TempDir()
	clk := &setClock{t: t0}
	st, _ := open(t, home, clk, store.Options{Merged: func(string, string) (bool, error) { return true, nil }})
	r := outcomeRun(t, st, clk, repo)

	want := core.Outcome{Resumes: 1, FailedIntegrations: 1, RateLimitPauses: 1, PressureStops: 2, Uncapped: 4, PRURL: outcomePR}
	check := func(when string, merged bool) {
		t.Helper()
		w := want
		w.PRMerged = merged
		runs, err := st.Runs(core.RunFilter{})
		if err != nil || len(runs) != 1 {
			t.Fatalf("%s: %v %v", when, runs, err)
		}
		s := runs[0]
		if s.ID != r.ID() || s.After != "earlier-run" || s.Budget != 25 || s.Outcome != w {
			t.Fatalf("%s: summary %+v", when, s)
		}
		var line *store.HistoryLine
		for _, l := range historyLines(t, home) {
			if l.ID == r.ID() {
				l := l
				line = &l
			}
		}
		if line == nil || line.After != "earlier-run" || line.Budget != 25 || line.Outcome != w {
			t.Fatalf("%s: history line %+v", when, line)
		}
		per := map[core.PackageID][2]int{}
		for _, p := range line.Packages {
			per[p.ID] = [2]int{p.Resumes, p.Pressure}
		}
		if per["1.1"] != [2]int{1, 0} || per["1.2"] != [2]int{0, 2} {
			t.Fatalf("%s: per package resumes and pressure stops %v", when, per)
		}
	}
	check("on finish", false)

	// gc learns the pull request is merged; the line keeps it.
	if _, err := st.GC(t0.Add(time.Hour), false); err != nil {
		t.Fatal(err)
	}
	check("after gc", true)

	// A reindex rebuilds the line from the folder and keeps what gc learned.
	if n, err := st.Reindex(); err != nil || n != 1 {
		t.Fatalf("reindex %d %v", n, err)
	}
	check("after reindex", true)
}

func TestGCAsksAboutAPullRequestOnceADay(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := t.TempDir()
	clk := &setClock{t: t0}
	asked := 0
	merged := false
	remote := true
	st, _ := open(t, home, clk, store.Options{
		Merged:    func(string, string) (bool, error) { asked++; return merged, nil },
		HasRemote: func(string) bool { return remote },
	})
	outcomeRun(t, st, clk, repo)
	now := t0.Add(time.Hour)
	for i := 0; i < 3; i++ {
		if _, err := st.GC(now.Add(time.Duration(i)*time.Hour), false); err != nil {
			t.Fatal(err)
		}
	}
	if asked != 1 {
		t.Fatalf("asked %d times within a day", asked)
	}
	// A day later it asks again, and learns it is merged; after that it never asks again.
	merged = true
	if _, err := st.GC(now.Add(25*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	if asked != 2 {
		t.Fatalf("asked %d times after a day", asked)
	}
	runs, _ := st.Runs(core.RunFilter{})
	if !runs[0].Outcome.PRMerged {
		t.Fatalf("merged not recorded: %+v", runs[0].Outcome)
	}
	if _, err := st.GC(now.Add(50*time.Hour), false); err != nil || asked != 2 {
		t.Fatalf("asked %d times about a merged pull request (%v)", asked, err)
	}
}

func TestGCNeverAsksWithoutARemote(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := t.TempDir()
	clk := &setClock{t: t0}
	asked := 0
	var remoteOf []string
	st, _ := open(t, home, clk, store.Options{
		Merged:    func(string, string) (bool, error) { asked++; return true, nil },
		HasRemote: func(r string) bool { remoteOf = append(remoteOf, r); return false },
	})
	outcomeRun(t, st, clk, repo)
	for i := 0; i < 3; i++ {
		if _, err := st.GC(t0.Add(time.Duration(i+1)*48*time.Hour), false); err != nil {
			t.Fatal(err)
		}
	}
	if asked != 0 || len(remoteOf) == 0 || remoteOf[0] != repo {
		t.Fatalf("asked %d times; remote looked up for %v", asked, remoteOf)
	}
}
