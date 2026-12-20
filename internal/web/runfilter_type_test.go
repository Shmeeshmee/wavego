package web

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestRecentRunsMatcherType: the run list's `type:` term reads each package's type from the plan in run.json,
// "none" matches a package without one, "integration" a run with an integration, and `-type:` excludes.
func TestRecentRunsMatcherType(t *testing.T) {
	t.Parallel()
	f := setup(t)
	pl := &core.Plan{Prefix: "ty", DefaultType: "feature",
		Packages: []core.Package{{ID: "1.1", Type: "docs"}, {ID: "1.2"}}}
	for _, m := range []core.RunMeta{
		{Repo: storetest.RepoA, PlanDir: "docs/ty", Prefix: "ty", Feature: "feat/ty", Plan: pl},
		{Repo: storetest.RepoA, PlanDir: "docs/tn", Prefix: "tn", Feature: "feat/tn"},
	} {
		r, err := f.st.CreateRun(m)
		if err != nil {
			t.Fatal(err)
		}
		evs := []core.Event{
			ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: m.Prefix, Batches: [][]core.PackageID{{"1.1", "1.2"}}}),
			ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}}),
			ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l1"}),
			ev(core.EvPkgQueued, 1, "1.2", core.PkgQueuedData{Lease: "l2"}),
			ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped}),
		}
		for _, e := range evs {
			if err := r.Emit(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	s, err := New(Options{Store: f.st})
	if err != nil {
		t.Fatal(err)
	}
	runs, err := f.st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	kept := func(fl core.RunFilter) string {
		m := s.newMatcher(fl)
		var ids []string
		for _, row := range runs {
			if (row.Prefix == "ty" || row.Prefix == "tn") && m.match(row) {
				ids = append(ids, row.Prefix)
			}
		}
		return strings.Join(ids, " ")
	}
	for name, c := range map[string]struct {
		f    core.RunFilter
		want string
	}{
		"own type":     {core.RunFilter{Types: []string{"docs"}}, "ty"},
		"plan default": {core.RunFilter{Types: []string{"FEATURE"}}, "ty"},
		"none":         {core.RunFilter{Types: []string{"none"}}, "tn"},
		"two values":   {core.RunFilter{Types: []string{"docs", "none"}}, "tn ty"},
		"negated":      {core.RunFilter{Not: map[string][]string{"type": {"docs"}}}, "tn"},
		"unknown":      {core.RunFilter{Types: []string{"wiring"}}, ""},
	} {
		got := strings.Fields(kept(c.f))
		slices.Sort(got)
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
