package web

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// Every run row has a title, whatever is known of the run.
func TestRunTitleFallback(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		r    core.RunSummary
		want string
	}{
		{core.RunSummary{ID: "i", Plan: "docs/v3", Title: "Due dates"}, "Due dates"},
		{core.RunSummary{ID: "i", Plan: "store:v3", Prefix: "ex"}, "v3"},
		{core.RunSummary{ID: "i", Prefix: "ex", Feature: "feat/ex"}, "feat/ex"},
		{core.RunSummary{ID: "i"}, "i"},
	} {
		if got := runTitle(c.r); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
}

// A resumed package shows the time of all its sessions, a running integration the time it has run.
func TestSessionTimes(t *testing.T) {
	t.Parallel()
	clk := core.NewFakeClock(storetest.Start)
	st, err := store.OpenWith(t.TempDir(), store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/ex", Prefix: "ex",
		Plan: &core.Plan{Prefix: "ex", Title: "ex: due dates"}})
	if err != nil {
		t.Fatal(err)
	}
	emit := func(e core.Event, after time.Duration) {
		t.Helper()
		clk.Advance(after)
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	emit(ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Plan: "docs/ex", Prefix: "ex", Batches: [][]core.PackageID{{"1.1"}}}), 0)
	for _, d := range []time.Duration{20 * time.Minute, 15 * time.Second} {
		emit(ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package"}), time.Hour)
		emit(ev(core.EvSessionExited, 1, "1.1", core.SessionExitedData{DurationMS: d.Milliseconds()}), d)
	}
	emit(ev(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone}), time.Second)
	emit(ev(core.EvIntegrationStarted, 1, "batch-1", core.IntegrationStartedData{}), time.Second)
	emit(ev(core.EvSessionStarted, 1, "batch-1", core.SessionStartedData{Kind: "integration"}), time.Second)
	clk.Advance(4 * time.Minute)

	s, err := New(Options{Store: st, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/runs/"+r.ID(), nil)
	req.SetPathValue("id", r.ID())
	d, err := s.runData(req)
	if err != nil {
		t.Fatal(err)
	}
	p := d.(RunPage)
	if p.Run.Title != "Due dates" {
		t.Errorf("title %q", p.Run.Title)
	}
	b := p.Batches[0]
	if got := b.Packages[0]; got.Duration != "20m15s" || got.DurationMS != 1215000 {
		t.Errorf("package: %s, %d ms, want 20m15s", got.Duration, got.DurationMS)
	}
	if b.Integration == nil || b.Integration.DurationMS != 240000 {
		t.Errorf("integration: %+v, want 4 minutes", b.Integration)
	}
}
