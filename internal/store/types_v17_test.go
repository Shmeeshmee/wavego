package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// wideType is the type of a seeded package as the filter names it.
func wideType(p storetest.WidePkg) string {
	if p.Integration {
		return store.TypeIntegration
	}
	return p.Type
}

// TestHistoryLineV17: a history line built from the seeded events has each package's type (from the plan in
// run.json), turns and brief sizes; an integration has its turns and no type.
func TestHistoryLineV17(t *testing.T) {
	t.Parallel()
	_, ws, home := openWide(t)
	byID := map[string]store.HistoryLine{}
	for _, l := range historyLines(t, home) {
		byID[l.ID] = l
	}
	checked := map[string]bool{}
	for _, r := range []storetest.WideRun{ws[4], ws[5], ws[8], ws[12]} {
		l, ok := byID[r.ID]
		if !ok || len(l.Packages) != len(r.Packages) {
			t.Fatalf("%s: line %v, packages %+v", r.ID, ok, l.Packages)
		}
		for i, w := range r.Packages {
			p := l.Packages[i]
			if p.ID != w.ID || p.Type != w.Type || p.Turns != w.Turns || p.BriefBytes != w.BriefBytes ||
				p.BriefInlinedBytes != w.BriefInlinedBytes || p.Model != w.Model {
				t.Errorf("%s %s: type %q turns %d brief %d/%d model %s, want %q %d %d/%d %s", r.ID, p.ID, p.Type, p.Turns,
					p.BriefBytes, p.BriefInlinedBytes, p.Model, w.Type, w.Turns, w.BriefBytes, w.BriefInlinedBytes, w.Model)
			}
			checked[w.Type] = true
		}
	}
	// Run 4 (beta): 1.1 docs, 1.2 tests; run 5 (gamma, no header): 1.1 none, 1.2 tests, 1.3 none; run 8: 1.3 on
	// the second model; run 12 (alpha): 1.1 feature.
	for _, typ := range []string{"docs", "tests", "feature", ""} {
		if !checked[typ] {
			t.Errorf("no package of type %q was checked", typ)
		}
	}
	if p := byID[ws[4].ID].Packages[0]; p.Type != "docs" || p.Turns != 10 || p.BriefBytes != 1000 || p.BriefInlinedBytes != 3000 {
		t.Fatalf("run 4, 1.1: %+v", p)
	}
	if p := byID[ws[8].ID].Packages[2]; p.Model != storetest.ModelB || p.Type != "" { // gamma: no header
		t.Fatalf("run 8, 1.3: %s %q", p.Model, p.Type)
	}
	if p := byID[ws[2].ID].Packages[0]; p.Turns != 20 || p.Sessions != 2 { // resumed: two sessions of 10 turns
		t.Fatalf("run 2, 1.1: turns %d sessions %d", p.Turns, p.Sessions)
	}
	last := byID[ws[4].ID].Packages
	if ip := last[len(last)-1]; ip.ID != core.IntegrationPkg(1) || ip.Type != "" || ip.Turns != 3 || ip.BriefBytes != 0 {
		t.Fatalf("integration: %+v", ip)
	}
}

// TestHistoryPkgOlderLine: a line written before v1.7 reads without type, turns or brief sizes, and zero values
// are left out when a line is written.
func TestHistoryPkgOlderLine(t *testing.T) {
	var l store.HistoryLine
	old := `{"run":{"ID":"r1","Status":"finished"},"packages":[{"ID":"1.1","Verdict":"done","Sessions":1}]}`
	if err := json.Unmarshal([]byte(old), &l); err != nil || len(l.Packages) != 1 {
		t.Fatalf("%v %+v", err, l)
	}
	if p := l.Packages[0]; p.Type != "" || p.Turns != 0 || p.BriefBytes != 0 || p.BriefInlinedBytes != 0 || p.Sessions != 1 {
		t.Fatalf("%+v", p)
	}
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"Type"`, `"Turns"`, `"BriefBytes"`, `"BriefInlinedBytes"`} {
		if strings.Contains(string(b), k) {
			t.Fatalf("%s written for a zero value: %s", k, b)
		}
	}
	l.Packages[0].Type, l.Packages[0].Turns, l.Packages[0].BriefBytes, l.Packages[0].BriefInlinedBytes = "docs", 12, 900, 4000
	b, _ = json.Marshal(l)
	var back store.HistoryLine
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back.Packages, l.Packages) {
		t.Fatalf("round trip: %v %+v", err, back.Packages)
	}
}

// TestTypeFilter: type: narrows every query (Runs, Overview, RunsPage, TopPackages, Insights), alone, combined
// with other keys and negated; "none" selects packages without a type, "integration" the integration sessions.
func TestTypeFilter(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	q := st.Query()
	allCost, _ := want(ws, oracle{}, time.Time{}, time.Time{})
	is := func(typ string) func(storetest.WidePkg) bool {
		return func(p storetest.WidePkg) bool { return wideType(p) == typ }
	}
	cases := []struct {
		name  string
		f     core.RunFilter
		o     oracle
		types map[string]bool // the types Insights.Models may hold
	}{
		{"type", core.RunFilter{Types: []string{"docs"}}, oracle{pkg: is("docs"), positive: true}, map[string]bool{"docs": true}},
		{"two types", core.RunFilter{Types: []string{"docs", "Tests"}},
			oracle{pkg: func(p storetest.WidePkg) bool { return p.Type == "docs" || p.Type == "tests" }, positive: true},
			map[string]bool{"docs": true, "tests": true}},
		{"type none", core.RunFilter{Types: []string{"none"}}, oracle{pkg: is(""), positive: true}, map[string]bool{"": true}},
		{"type integration", core.RunFilter{Types: []string{"integration"}}, oracle{pkg: is(store.TypeIntegration), positive: true},
			map[string]bool{store.TypeIntegration: true}},
		{"-type", core.RunFilter{Not: map[string][]string{"type": {"feature"}}},
			oracle{pkg: func(p storetest.WidePkg) bool { return wideType(p) != "feature" }},
			map[string]bool{"docs": true, "tests": true, "": true, store.TypeIntegration: true}},
		{"combined", core.RunFilter{Projects: []string{storetest.ProjectB}, Types: []string{"feature"}, Models: []string{"sonnet"}},
			oracle{run: func(r storetest.WideRun) bool { return r.Project == storetest.ProjectB },
				pkg: func(p storetest.WidePkg) bool { return p.Type == "feature" && strings.Contains(p.Model, "sonnet") }, positive: true},
			map[string]bool{"feature": true}},
		{"combined negations", core.RunFilter{Not: map[string][]string{"type": {"tests", "none"}, "pkg": {"1.1"}}},
			oracle{pkg: func(p storetest.WidePkg) bool { return p.ID != "1.1" && p.Type != "tests" && wideType(p) != "" }},
			map[string]bool{"feature": true, store.TypeIntegration: true}},
	}
	for _, c := range cases {
		w, tok := want(ws, c.o, time.Time{}, time.Time{})
		if w.Runs == 0 || (w.Runs == allCost.Runs && w.Cost == allCost.Cost) {
			t.Fatalf("%s: the case does not narrow the seed (%d runs)", c.name, w.Runs)
		}
		o, err := q.Overview(c.f, "week")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		checkCards(t, c.name, o.Cards, w, tok)
		runs, err := st.Runs(c.f)
		if err != nil || len(runs) != w.Runs {
			t.Errorf("%s: Runs gives %d runs, want %d (%v)", c.name, len(runs), w.Runs, err)
		}
		if _, total, err := q.RunsPage(c.f, "start", 1, 5); err != nil || total.Rows != w.Runs {
			t.Errorf("%s: RunsPage gives %d runs, want %d (%v)", c.name, total.Rows, w.Runs, err)
		}
		// TopPackages: every package the oracle keeps, and only those.
		keep := map[string]bool{}
		n := 0
		for _, r := range ws {
			if r, ok := c.o.keep(r); ok {
				for _, p := range r.Packages {
					keep[r.ID+" "+string(p.ID)] = true
					n++
				}
			}
		}
		rows, other, err := q.TopPackages(c.f, "cost", 1000)
		if err != nil || len(rows) != n || other.Cost != 0 {
			t.Errorf("%s: TopPackages %d rows (other %v), want %d (%v)", c.name, len(rows), other.Cost, n, err)
		}
		for _, r := range rows {
			if !keep[r.Run+" "+string(r.Pkg)] {
				t.Errorf("%s: TopPackages has %s %s", c.name, r.Run, r.Pkg)
			}
		}
		in, err := q.Insights(c.f)
		if err != nil || len(in.Models) == 0 {
			t.Fatalf("%s: %v %+v", c.name, err, in.Models)
		}
		for _, m := range in.Models {
			if !c.types[m.Type] {
				t.Errorf("%s: Insights.Models has type %q", c.name, m.Type)
			}
		}
		for _, r := range in.Context {
			if !c.types[r.Type] {
				t.Errorf("%s: Insights.Context has type %q", c.name, r.Type)
			}
		}
	}
}

// TestInsightsModelsWide: on the wide seed, a row per model and type with the packages, first-time share, mean
// and median cost, mean duration and turns the seed gives, and Few under five packages.
func TestInsightsModelsWide(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	from := storetest.WideStart.Add(5 * 24 * time.Hour)
	got, err := st.Query().Insights(core.RunFilter{From: from, To: wideNow})
	if err != nil {
		t.Fatal(err)
	}
	type acc struct {
		n, first, turns int
		cost            float64
		costs           []float64
		dur             time.Duration
	}
	exp := map[[2]string]*acc{}
	for _, r := range ws {
		if r.Kind != core.RunKindPlan {
			continue
		}
		for _, p := range r.Packages {
			switch p.Verdict {
			case core.PkgDone, core.PkgFailed, core.PkgLeft, core.PkgInterrupted:
			default:
				continue
			}
			if !in(pkgAt(r, p), from, wideNow) {
				continue
			}
			k := [2]string{p.Model, wideType(p)}
			a := exp[k]
			if a == nil {
				a = &acc{}
				exp[k] = a
			}
			a.n++
			first := p.Sessions == 1 && p.Verdict == core.PkgDone
			for _, c := range p.Checks {
				first = first && (p.Integration || c.OK)
			}
			if first {
				a.first++
			}
			a.cost += p.Cost
			a.costs = append(a.costs, p.Cost)
			a.dur += p.Duration
			a.turns += p.Turns
		}
	}
	if len(got.Models) != len(exp) {
		t.Fatalf("%d rows, want %d: %+v", len(got.Models), len(exp), got.Models)
	}
	few := 0
	for _, m := range got.Models {
		a := exp[[2]string{m.Model, m.Type}]
		if a == nil {
			t.Fatalf("unexpected row %+v", m)
		}
		n := float64(a.n)
		if m.Packages != a.n || !near(m.FirstTime, float64(a.first)/n) || !near(m.CostMean, a.cost/n) ||
			!near(m.CostMedian, median(a.costs)) || m.DurationMean != a.dur/time.Duration(a.n) ||
			!near(m.TurnsMean, float64(a.turns)/n) || m.Few != (a.n < 5) {
			t.Errorf("%s/%q: %+v, want n %d first %d cost %v turns %d", m.Model, m.Type, m, a.n, a.first, a.cost, a.turns)
		}
		if m.Few {
			few++
		}
	}
	if docs := exp[[2]string{storetest.Model, "docs"}]; docs == nil || docs.n >= 5 || few == 0 {
		t.Fatal("the seed has no row with fewer than five packages")
	}
	if exp[[2]string{storetest.ModelB, "feature"}] == nil || exp[[2]string{storetest.Model, store.TypeIntegration}] == nil {
		t.Fatal("the seed lacks a second model on a type, or integrations")
	}
	if got.ContextUnknown != 0 || len(got.Context) != store.ContextTop || got.TurnsMedian != 10 {
		t.Fatalf("context: unknown %d, %d rows, turns median %d", got.ContextUnknown, len(got.Context), got.TurnsMedian)
	}
}

// median is the middle value, or the mean of the two middle ones.
func median(vs []float64) float64 {
	s := append([]float64(nil), vs...)
	for i := range s { // insertion sort: the lists are short
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// TestInsightsModelsAndContext: a small history computed by hand.
func TestInsightsModelsAndContext(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	ok := []core.CheckRow{{Name: "go test", OK: true}}
	bad := []core.CheckRow{{Name: "go vet", OK: false}, {Name: "go test", OK: true}}
	pkg := func(id, typ, model, verdict string, sessions int, cost float64, dur time.Duration, turns int, input, cache int64, checks []core.CheckRow) store.HistoryPkg {
		return store.HistoryPkg{ID: core.PackageID(id), Batch: 1, Type: typ, Model: model, Verdict: verdict, Sessions: sessions,
			Usage: core.Usage{Input: input, CacheRead: cache, CostUSD: cost}, Duration: dur, Turns: turns, Checks: checks,
			Ended: at.Add(time.Hour)}
	}
	line := func(id, kind string, start time.Time, ps ...store.HistoryPkg) store.HistoryLine {
		return store.HistoryLine{RunSummary: core.RunSummary{ID: id, Project: "example-app", Prefix: id, Kind: kind,
			Status: core.RunFinished, Started: start, Ended: start.Add(2 * time.Hour)}, Packages: ps}
	}
	running := pkg("1.3", "docs", "m2", core.PkgRunning, 1, 0.2, time.Minute, 0, 0, 0, nil)
	running.Ended = time.Time{}
	oldPkg := pkg("1.1", "", "m1", core.PkgDone, 0, 2, time.Hour, 0, 0, 0, nil) // before v1.6: no sessions, no turns
	lines := []store.HistoryLine{
		line("ra", core.RunKindPlan, at,
			pkg("1.1", "docs", "m1", core.PkgDone, 1, 1.0, 10*time.Minute, 10, 100, 900, ok),
			pkg("1.2", "docs", "m1", core.PkgDone, 2, 3.0, 30*time.Minute, 20, 200, 3800, ok),
			pkg("1.3", "docs", "m1", core.PkgDone, 1, 2.0, 20*time.Minute, 30, 0, 9000, bad),
			pkg("1.4", "", "m1", core.PkgFailed, 1, 4.0, 40*time.Minute, 40, 400, 15600, ok),
			pkg("batch-1", "", "m1", core.PkgDone, 1, 0.5, 5*time.Minute, 5, 50, 450, bad)),
		line("rb", core.RunKindPlan, at,
			pkg("1.1", "docs", "m2", core.PkgDone, 1, 6.0, time.Hour, 60, 0, 3000, nil),
			pkg("1.2", "docs", "m2", core.PkgDone, 1, 1.0, time.Hour, 0, 0, 0, nil), // ran before v1.7: unknown
			running),
		line("rc", core.RunKindLand, at, pkg("pr-7", "", "m1", core.PkgMerged, 1, 0.4, 3*time.Minute, 6, 60, 540, nil)),
		line("rd", core.RunKindPlan, at, oldPkg),
	}
	var buf []byte
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(append(buf, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(home, "history.jsonl"), buf, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(at.Add(24 * time.Hour)), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	in, err := st.Query().Insights(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	wantModels := []core.ModelStat{
		// 1.1 first time; 1.2 resumed; 1.3 a failed check. Costs 1, 3, 2.
		{Model: "m1", Type: "docs", Packages: 3, FirstTime: 1.0 / 3, CostMean: 2, CostMedian: 2, DurationMean: 20 * time.Minute,
			TurnsMean: 20, Few: true},
		// The integration's failed check does not count (SPEC §8).
		{Model: "m1", Type: store.TypeIntegration, Packages: 1, FirstTime: 1, CostMean: 0.5, CostMedian: 0.5,
			DurationMean: 5 * time.Minute, TurnsMean: 5, Few: true},
		{Model: "m1", Type: "", Packages: 1, FirstTime: 0, CostMean: 4, CostMedian: 4, DurationMean: 40 * time.Minute,
			TurnsMean: 40, Few: true},
		{Model: "m2", Type: "docs", Packages: 1, FirstTime: 1, CostMean: 6, CostMedian: 6, DurationMean: time.Hour,
			TurnsMean: 60, Few: true},
	}
	if len(in.Models) != len(wantModels) {
		t.Fatalf("models %+v", in.Models)
	}
	for i, w := range wantModels {
		g := in.Models[i]
		if g.Model != w.Model || g.Type != w.Type || g.Packages != w.Packages || !near(g.FirstTime, w.FirstTime) ||
			!near(g.CostMean, w.CostMean) || !near(g.CostMedian, w.CostMedian) || g.DurationMean != w.DurationMean ||
			!near(g.TurnsMean, w.TurnsMean) || g.Few != w.Few {
			t.Errorf("row %d: %+v, want %+v", i, g, w)
		}
	}
	// Per turn: (cache read + input) / turns. Most expensive first; the land's package is a row too.
	wantCtx := []core.ContextRow{
		{Run: "rb", Pkg: "1.1", Model: "m2", Type: "docs", Turns: 60, PerTurn: 50, Cost: 6},
		{Run: "ra", Pkg: "1.4", Model: "m1", Type: "", Turns: 40, PerTurn: 400, Cost: 4},
		{Run: "ra", Pkg: "1.2", Model: "m1", Type: "docs", Turns: 20, PerTurn: 200, Cost: 3},
		{Run: "ra", Pkg: "1.3", Model: "m1", Type: "docs", Turns: 30, PerTurn: 300, Cost: 2},
		{Run: "ra", Pkg: "1.1", Model: "m1", Type: "docs", Turns: 10, PerTurn: 100, Cost: 1},
		{Run: "ra", Pkg: "batch-1", Model: "m1", Type: store.TypeIntegration, Turns: 5, PerTurn: 100, Cost: 0.5},
		{Run: "rc", Pkg: "pr-7", Model: "m1", Type: "", Turns: 6, PerTurn: 100, Cost: 0.4},
	}
	for i := range wantCtx {
		wantCtx[i].Project = "example-app"
	}
	if !reflect.DeepEqual(in.Context, wantCtx) {
		t.Fatalf("context\n got %+v\nwant %+v", in.Context, wantCtx)
	}
	// Per turn 50 100 100 100 200 300 400; turns 5 6 10 20 30 40 60. Unknown: rb's 1.2 and rd's package (the
	// running one is not counted).
	if in.ContextMedian != 100 || in.TurnsMedian != 20 || in.ContextUnknown != 2 {
		t.Fatalf("medians %d tokens %d turns, unknown %d", in.ContextMedian, in.TurnsMedian, in.ContextUnknown)
	}

	// An even count: the middle two are averaged.
	in, err = st.Query().Insights(core.RunFilter{Plans: []string{"ra"}, Not: map[string][]string{"pkg": {"batch-1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if in.ContextMedian != 250 || in.TurnsMedian != 25 || len(in.Context) != 4 { // 100 200 300 400; 10 20 30 40
		t.Fatalf("even: %d %d %d", in.ContextMedian, in.TurnsMedian, len(in.Context))
	}
}
