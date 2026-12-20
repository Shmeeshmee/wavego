package store_test

import (
	"sort"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// v2.7 SPEC §5: kind:integration selects the runs with an integration session, the runs type:integration
// selects, and keeps all their packages; the facets list it under kind and never under type.

func runIDs(t *testing.T, st *store.Store, q string) []string {
	t.Helper()
	f, probs := filterq.Parse(q)
	if len(probs) > 0 {
		t.Fatalf("%s: %v", q, probs)
	}
	runs, err := st.Runs(f)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	return ids
}

func wideWithIntegration(ws []storetest.WideRun) (with, without []string) {
	for _, r := range ws {
		has := false
		for _, p := range r.Packages {
			has = has || p.Integration
		}
		if has {
			with = append(with, r.ID)
		} else {
			without = append(without, r.ID)
		}
	}
	sort.Strings(with)
	sort.Strings(without)
	return with, without
}

func sameIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestKindIntegrationMatchesType: kind:integration and the saved type:integration keep the same runs, those
// with an integration session; -kind:integration keeps the others; kind:integration keeps every package of a
// run, type:integration only its integrations.
func TestKindIntegrationMatchesType(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	with, without := wideWithIntegration(ws)
	if len(with) == 0 || len(without) == 0 {
		t.Fatalf("the seed should have runs with and without an integration: %d %d", len(with), len(without))
	}
	if got := runIDs(t, st, "kind:integration"); !sameIDs(got, with) {
		t.Errorf("kind:integration keeps %v, want %v", got, with)
	}
	if got := runIDs(t, st, "type:integration"); !sameIDs(got, with) {
		t.Errorf("type:integration keeps %v, want %v", got, with)
	}
	if got := runIDs(t, st, "-kind:integration"); !sameIDs(got, without) {
		t.Errorf("-kind:integration keeps %v, want %v", got, without)
	}
	if got := runIDs(t, st, "kind:plan,integration"); len(got) != len(runIDs(t, st, "kind:plan")) {
		t.Errorf("kind:plan,integration keeps %d runs; every integration is in a plan run", len(got))
	}
	all := func(q string) int {
		f, _ := filterq.Parse(q)
		rows, _, err := st.Query().TopPackages(f, "cost", 100000)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	want := 0
	for _, r := range ws {
		for _, id := range with {
			if r.ID == id {
				want += len(r.Packages)
			}
		}
	}
	if n := all("kind:integration"); n != want {
		t.Errorf("kind:integration keeps %d packages, want every package of its runs, %d", n, want)
	}
	if n := all("type:integration"); n != len(with) {
		t.Errorf("type:integration keeps %d packages, want the %d integrations", n, len(with))
	}
}

// TestKindIntegrationFacets: the kind facet counts the runs with an integration (so the filter bar suggests
// kind:integration), and the type facet lists no integration, even for a filter that names type:integration.
func TestKindIntegrationFacets(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	with, _ := wideWithIntegration(ws)
	for _, q := range []string{"", "type:integration", "-type:integration", "kind:integration"} {
		f, _ := filterq.Parse(q)
		o, err := st.Query().Overview(f, "auto")
		if err != nil {
			t.Fatal(err)
		}
		var kind *core.FacetValue
		for i, v := range o.Facets["kind"] {
			if v.Value == "integration" {
				kind = &o.Facets["kind"][i]
			}
		}
		if kind == nil {
			t.Errorf("%q: the kind facet lacks integration: %v", q, o.Facets["kind"])
		} else if q != "-type:integration" && kind.Count != len(with) {
			t.Errorf("%q: kind:integration counts %d runs, want %d", q, kind.Count, len(with))
		} else if kind.Active != (q == "kind:integration") {
			t.Errorf("%q: kind:integration %+v", q, *kind)
		}
		for _, v := range o.Facets["type"] {
			if v.Value == "integration" {
				t.Errorf("%q: the type facet lists integration: %v", q, o.Facets["type"])
			}
		}
	}
	// with no run in the range, kind:integration is still offered, at 0
	o, err := st.Query().Overview(core.RunFilter{From: storetest.WideStart.AddDate(-1, 0, 0), To: storetest.WideStart.AddDate(0, 0, -300)}, "auto")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range o.Facets["kind"] {
		found = found || (v.Value == "integration" && v.Count == 0)
	}
	if !found {
		t.Errorf("an empty range should offer kind:integration at 0: %v", o.Facets["kind"])
	}
}
