package store_test

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// wideNow is after every run of SeedWide.
var wideNow = storetest.WideStart.Add(80 * 24 * time.Hour)

func openWide(t *testing.T) (*store.Store, []storetest.WideRun, string) {
	t.Helper()
	home := t.TempDir()
	ws := storetest.SeedWide(t, home)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(wideNow), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, ws, home
}

// oracle is a filter as the tests read it: which runs and packages of the seed it keeps.
type oracle struct {
	run      func(storetest.WideRun) bool
	pkg      func(storetest.WidePkg) bool // nil: no package terms
	positive bool                         // a package term is positive
}

func (o oracle) keep(r storetest.WideRun) (storetest.WideRun, bool) {
	if o.run != nil && !o.run(r) {
		return r, false
	}
	if o.pkg == nil {
		return r, true
	}
	var kept []storetest.WidePkg
	for _, p := range r.Packages {
		if o.pkg(p) {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 && (o.positive || len(r.Packages) > 0) {
		return r, false
	}
	r.Packages = kept
	return r, true
}

func pkgAt(r storetest.WideRun, p storetest.WidePkg) time.Time {
	switch {
	case !p.Ended.IsZero():
		return p.Ended
	case !r.Ended.IsZero():
		return r.Ended
	}
	return r.Started
}

func in(t, from, to time.Time) bool {
	return (from.IsZero() || !t.Before(from)) && (to.IsZero() || t.Before(to))
}

// want computes the cards of [from, to) from what the seed wrote, without the store.
func want(ws []storetest.WideRun, o oracle, from, to time.Time) (c core.Cards, tokens int64) {
	var waits []time.Duration
	var mergedCost float64
	for _, r := range ws {
		r, ok := o.keep(r)
		if !ok {
			continue
		}
		if in(r.Started, from, to) {
			c.Runs++
			if r.Kind == core.RunKindPlan && r.PRMerged {
				c.MergedPRs++
				mergedCost += r.Cost()
			}
		}
		for _, p := range r.Packages {
			if !in(pkgAt(r, p), from, to) {
				continue
			}
			c.Cost += p.Cost
			tokens += p.Tokens
			c.SessionHours += p.Duration.Hours()
			c.PeakBytes = max(c.PeakBytes, p.Peak)
			if p.Waits > 0 {
				waits = append(waits, p.QueueWait)
			}
			if p.Integration {
				continue
			}
			switch p.Verdict {
			case core.PkgDone, core.PkgMerged:
				c.PackagesDone++
			case core.PkgFailed, core.PkgLeft, core.PkgInterrupted:
				c.PackagesNotDone++
			}
		}
	}
	if n := c.PackagesDone + c.PackagesNotDone; n > 0 {
		c.FailureRate = float64(c.PackagesNotDone) / float64(n)
	}
	if c.MergedPRs > 0 {
		c.CostPerMergedPR = mergedCost / float64(c.MergedPRs)
	}
	sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
	if n := len(waits); n%2 == 1 {
		c.QueueWaitMedian = waits[n/2]
	} else if n > 0 {
		c.QueueWaitMedian = (waits[n/2-1] + waits[n/2]) / 2
	}
	return c, tokens
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func checkCards(t *testing.T, name string, got, w core.Cards, tokens int64) {
	t.Helper()
	if got.Runs != w.Runs || got.PackagesDone != w.PackagesDone || got.PackagesNotDone != w.PackagesNotDone ||
		!near(got.FailureRate, w.FailureRate) || !near(got.Cost, w.Cost) || got.Tokens.Total() != tokens ||
		!near(got.SessionHours, w.SessionHours) || got.MergedPRs != w.MergedPRs ||
		!near(got.CostPerMergedPR, w.CostPerMergedPR) || got.QueueWaitMedian != w.QueueWaitMedian || got.PeakBytes != w.PeakBytes {
		t.Errorf("%s:\n got  %+v (tokens %d)\n want %+v (tokens %d)", name, withoutUsage(got), got.Tokens.Total(), withoutUsage(w), tokens)
	}
}

func withoutUsage(c core.Cards) core.Cards { c.Tokens = core.Usage{}; return c }

func TestOverviewCardsAndPrevious(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	q := st.Query()
	from, to := storetest.WideStart.Add(14*24*time.Hour), storetest.WideStart.Add(28*24*time.Hour)
	o, err := q.Overview(core.RunFilter{From: from, To: to}, "auto")
	if err != nil {
		t.Fatal(err)
	}
	w, tok := want(ws, oracle{}, from, to)
	if w.Runs == 0 || w.PackagesDone == 0 || w.PackagesNotDone == 0 {
		t.Fatalf("the range holds too little to test: %+v", w)
	}
	checkCards(t, "range", o.Cards, w, tok)
	pw, ptok := want(ws, oracle{}, from.Add(-14*24*time.Hour), from)
	checkCards(t, "previous", o.Previous, pw, ptok)
	if !o.From.Equal(from) || !o.To.Equal(to) || o.Bucket != store.BucketDay || len(o.Buckets) != 15 {
		t.Fatalf("range %v..%v bucket %s, %d buckets", o.From, o.To, o.Bucket, len(o.Buckets))
	}

	all, err := q.Overview(core.RunFilter{}, "auto")
	if err != nil {
		t.Fatal(err)
	}
	w, tok = want(ws, oracle{}, time.Time{}, time.Time{})
	checkCards(t, "all", all.Cards, w, tok)
	if !reflect.DeepEqual(all.Previous, core.Cards{}) {
		t.Fatalf("all time has a previous period: %+v", all.Previous)
	}
	if all.Bucket != store.BucketWeek || !all.To.Equal(wideNow) || !all.From.Equal(storetest.WideStart) {
		t.Fatalf("all: %s %v..%v", all.Bucket, all.From, all.To)
	}
	if want := []string{storetest.ProjectA, storetest.ProjectB, storetest.ProjectC}; !reflect.DeepEqual(all.Projects, want) {
		t.Fatalf("projects %v", all.Projects)
	}
	if want := []string{storetest.Model, storetest.ModelB}; !reflect.DeepEqual(all.Models, want) {
		t.Fatalf("models %v", all.Models)
	}
	// Outcomes by run start, ended runs only.
	outs := map[string]int{core.RunFinished: 0, core.RunStopped: 0, core.RunInterrupted: 0, core.RunCancelled: 0}
	for _, r := range ws {
		if r.Status != core.RunRunning {
			outs[r.Status]++
		}
	}
	if !reflect.DeepEqual(all.Outcomes, outs) {
		t.Fatalf("outcomes %v, want %v", all.Outcomes, outs)
	}
	// Tools: Read, Bash and the checks under "check".
	tools := map[string]time.Duration{}
	checks := map[string][2]int{}
	for _, r := range ws {
		for _, p := range r.Packages {
			for n, d := range p.Tools {
				tools[n] += d
			}
			for _, c := range p.Checks {
				tools["check"] += c.Duration
				x := checks[c.Name]
				x[0]++
				if !c.OK {
					x[1]++
				}
				checks[c.Name] = x
			}
		}
	}
	got := map[string]time.Duration{}
	for _, d := range all.Tools {
		got[d.Name] = d.Total
	}
	if !reflect.DeepEqual(got, tools) || all.Tools[0].Name != "check" {
		t.Fatalf("tools %+v, want %v", all.Tools, tools)
	}
	if len(all.ChecksSlow) != 2 || all.ChecksSlow[0].Name != "go test" || all.ChecksSlow[0].Runs != checks["go test"][0] ||
		len(all.ChecksFailing) != 1 || all.ChecksFailing[0].Name != "go vet" || all.ChecksFailing[0].Failed != checks["go vet"][1] ||
		all.ChecksFailing[0].Mean != 2*time.Second {
		t.Fatalf("checks %+v / %+v", all.ChecksSlow, all.ChecksFailing)
	}
	// Memory by project and class.
	var mem []string
	for _, m := range all.Memory {
		if m.Project == storetest.ProjectC {
			mem = append(mem, m.Class)
		}
		if m.MaxPeak < m.MeanPeak || m.Sessions == 0 || m.Estimate == 0 {
			t.Fatalf("memory %+v", m)
		}
	}
	if !reflect.DeepEqual(mem, []string{"bare", "stack", "svc"}) {
		t.Fatalf("gamma's memory classes %v (%+v)", mem, all.Memory)
	}
}

// sumBuckets checks that the buckets add up to the cards and are in order, each size apart.
func sumBuckets(t *testing.T, o core.Overview) {
	t.Helper()
	var cost float64
	var done, notDone int
	var tokens int64
	for i, b := range o.Buckets {
		for _, c := range b.Cost {
			cost += c
		}
		for _, n := range b.Tokens {
			tokens += n
		}
		done += b.Done
		notDone += b.NotDone
		if i > 0 && !b.Start.After(o.Buckets[i-1].Start) {
			t.Fatalf("buckets out of order at %d", i)
		}
	}
	if !near(cost, o.Cards.Cost) || done != o.Cards.PackagesDone || notDone != o.Cards.PackagesNotDone || tokens != o.Cards.Tokens.Total() {
		t.Fatalf("%s buckets sum to cost %v done %d not done %d tokens %d; cards %v %d %d %d", o.Bucket, cost, done, notDone,
			tokens, o.Cards.Cost, o.Cards.PackagesDone, o.Cards.PackagesNotDone, o.Cards.Tokens.Total())
	}
}

func TestOverviewBuckets(t *testing.T) {
	t.Parallel()
	st, _, _ := openWide(t)
	q := st.Query()
	for _, c := range []struct {
		bucket   string
		from, to time.Time
		n        int
	}{
		{"hour", storetest.WideStart, storetest.WideStart.Add(48 * time.Hour), 48},
		{"day", storetest.WideStart.Add(7 * 24 * time.Hour), storetest.WideStart.Add(21 * 24 * time.Hour), 15}, // from 09:00: 15 days
		{"week", time.Time{}, time.Time{}, 12},
		{"auto", storetest.WideStart.Add(-6 * time.Hour), storetest.WideStart.Add(18 * time.Hour), 24},
	} {
		o, err := q.Overview(core.RunFilter{From: c.from, To: c.to}, c.bucket)
		if err != nil {
			t.Fatal(err)
		}
		if o.Cards.Cost == 0 {
			t.Fatalf("%s: nothing in the range", c.bucket)
		}
		if len(o.Buckets) != c.n {
			t.Fatalf("%s: %d buckets, want %d", c.bucket, len(o.Buckets), c.n)
		}
		sumBuckets(t, o)
		if c.bucket == "week" {
			for _, b := range o.Buckets {
				if b.Start.Weekday() != time.Monday || b.Start.Hour() != 0 {
					t.Fatalf("a week starts %v", b.Start)
				}
			}
		}
	}
	// The cost of a bucket is by project; a package counts at its end, not its run's start.
	o, err := q.Overview(core.RunFilter{From: storetest.WideStart, To: storetest.WideStart.Add(4 * time.Hour)}, "hour")
	if err != nil {
		t.Fatal(err)
	}
	// Run 0 (alpha, one package) starts 09:00; its package ends 20 minutes later, its integration 5 minutes after.
	if c := o.Buckets[0].Cost[storetest.ProjectA]; !near(c, 0.11+0.05) || o.Buckets[0].Done != 1 {
		t.Fatalf("first hour: %+v", o.Buckets[0])
	}
	if _, err := q.Overview(core.RunFilter{}, "month"); err == nil {
		t.Fatal("a month bucket was accepted")
	}
	if _, err := q.Overview(core.RunFilter{From: wideNow, To: storetest.WideStart}, "day"); err == nil {
		t.Fatal("a range ending before it starts was accepted")
	}
	// An hour bucket over all time would be too many: it becomes days.
	if o, err := q.Overview(core.RunFilter{}, "hour"); err != nil || o.Bucket != store.BucketDay {
		t.Fatalf("%v %s", err, o.Bucket)
	}
}

func TestOverviewFilters(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	q := st.Query()
	has := func(s, sub string) bool { return strings.Contains(s, sub) }
	allCost, _ := want(ws, oracle{}, time.Time{}, time.Time{})
	cases := []struct {
		name string
		f    core.RunFilter
		o    oracle
	}{
		{"project", core.RunFilter{Projects: []string{storetest.ProjectA}},
			oracle{run: func(r storetest.WideRun) bool { return r.Project == storetest.ProjectA }}},
		{"two projects", core.RunFilter{Projects: []string{storetest.ProjectA, storetest.ProjectC}},
			oracle{run: func(r storetest.WideRun) bool { return r.Project != storetest.ProjectB }}},
		{"-project", core.RunFilter{NotProjects: []string{storetest.ProjectA}},
			oracle{run: func(r storetest.WideRun) bool { return r.Project != storetest.ProjectA }}},
		{"plan", core.RunFilter{Plans: []string{"w05"}},
			oracle{run: func(r storetest.WideRun) bool { return r.Prefix == "w05" }}},
		{"-plan", core.RunFilter{Not: map[string][]string{"plan": {"w05"}}},
			oracle{run: func(r storetest.WideRun) bool { return r.Prefix != "w05" }}},
		{"model", core.RunFilter{Models: []string{"sonnet"}},
			oracle{pkg: func(p storetest.WidePkg) bool { return has(p.Model, "sonnet") }, positive: true}},
		{"-model", core.RunFilter{Not: map[string][]string{"model": {"sonnet"}}},
			oracle{pkg: func(p storetest.WidePkg) bool { return !has(p.Model, "sonnet") }}},
		{"effort", core.RunFilter{Efforts: []string{"high"}},
			oracle{pkg: func(p storetest.WidePkg) bool { return p.Effort == "high" }, positive: true}},
		{"-effort", core.RunFilter{Not: map[string][]string{"effort": {"high"}}},
			oracle{pkg: func(p storetest.WidePkg) bool { return p.Effort != "high" }}},
		{"status", core.RunFilter{Statuses: []string{core.RunStopped}},
			oracle{run: func(r storetest.WideRun) bool { return r.Status == core.RunStopped }}},
		{"status running", core.RunFilter{Statuses: []string{core.RunRunning}},
			oracle{run: func(r storetest.WideRun) bool { return r.Status == core.RunRunning }}},
		{"-status", core.RunFilter{Not: map[string][]string{"status": {core.RunFinished}}},
			oracle{run: func(r storetest.WideRun) bool { return r.Status != core.RunFinished }}},
		{"kind", core.RunFilter{Kinds: []string{core.RunKindLand}},
			oracle{run: func(r storetest.WideRun) bool { return r.Kind == core.RunKindLand }}},
		{"-kind", core.RunFilter{Not: map[string][]string{"kind": {core.RunKindLand}}},
			oracle{run: func(r storetest.WideRun) bool { return r.Kind != core.RunKindLand }}},
		{"pkg", core.RunFilter{Packages: []string{"1.2"}},
			oracle{pkg: func(p storetest.WidePkg) bool { return p.ID == "1.2" }, positive: true}},
		{"-pkg", core.RunFilter{Not: map[string][]string{"pkg": {"1.1"}}},
			oracle{pkg: func(p storetest.WidePkg) bool { return p.ID != "1.1" }}},
		{"class", core.RunFilter{Classes: []string{"svc"}},
			oracle{pkg: func(p storetest.WidePkg) bool { return p.Class == "svc:db" }, positive: true}},
		{"-class", core.RunFilter{Not: map[string][]string{"class": {"bare"}}},
			oracle{pkg: func(p storetest.WidePkg) bool { return p.Class != "bare" }}},
		{"pr merged", core.RunFilter{PR: []string{"merged"}},
			oracle{run: func(r storetest.WideRun) bool { return r.PRMerged }}},
		{"pr open", core.RunFilter{PR: []string{"open"}},
			oracle{run: func(r storetest.WideRun) bool { return r.PRURL != "" && !r.PRMerged }}},
		{"pr none", core.RunFilter{PR: []string{"none"}},
			oracle{run: func(r storetest.WideRun) bool { return r.PRURL == "" }}},
		{"-pr", core.RunFilter{Not: map[string][]string{"pr": {"none"}}},
			oracle{run: func(r storetest.WideRun) bool { return r.PRURL != "" }}},
		{"outcome", core.RunFilter{Outcomes: []string{"resumed"}},
			oracle{run: func(r storetest.WideRun) bool { return r.Resumes > 0 }}},
		{"-outcome", core.RunFilter{Not: map[string][]string{"outcome": {"resumed"}}},
			oracle{run: func(r storetest.WideRun) bool { return r.Resumes == 0 }}},
		{"text", core.RunFilter{Text: []string{"w1"}},
			oracle{run: func(r storetest.WideRun) bool { return has(r.Prefix, "w1") }}},
		{"combined", core.RunFilter{Projects: []string{storetest.ProjectA}, Models: []string{"opus"},
			Not: map[string][]string{"status": {core.RunStopped}}},
			oracle{run: func(r storetest.WideRun) bool { return r.Project == storetest.ProjectA && r.Status != core.RunStopped },
				pkg: func(p storetest.WidePkg) bool { return has(p.Model, "opus") }, positive: true}},
		{"combined negations", core.RunFilter{NotProjects: []string{storetest.ProjectB},
			Not: map[string][]string{"effort": {"medium"}, "kind": {core.RunKindLand}}},
			oracle{run: func(r storetest.WideRun) bool { return r.Project != storetest.ProjectB && r.Kind != core.RunKindLand },
				pkg: func(p storetest.WidePkg) bool { return p.Effort != "medium" }}},
	}
	for _, c := range cases {
		o, err := q.Overview(c.f, "week")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		w, tok := want(ws, c.o, time.Time{}, time.Time{})
		if w.Runs == 0 || (w.Runs == allCost.Runs && w.Cost == allCost.Cost) {
			t.Fatalf("%s: the case does not narrow the seed (%d runs)", c.name, w.Runs)
		}
		// The range is "all time": a narrower filter may start later, so the range is taken from the seed.
		checkCards(t, c.name, o.Cards, w, tok)
		sumBuckets(t, o)
		runs, err := st.Runs(c.f)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) != w.Runs {
			t.Errorf("%s: Runs gives %d runs, want %d", c.name, len(runs), w.Runs)
		}
	}
	// The project choices ignore the project filter; the model choices the model filter.
	o, err := q.Overview(core.RunFilter{Projects: []string{storetest.ProjectA}, Models: []string{"opus"}}, "week")
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Projects) != 3 || len(o.Models) != 2 {
		t.Fatalf("choices %v %v", o.Projects, o.Models)
	}
	// Runs honours From and To by start.
	from, to := storetest.WideStart.Add(24*time.Hour), storetest.WideStart.Add(5*42*time.Hour)
	runs, err := st.Runs(core.RunFilter{From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 4 { // runs 1 to 4
		t.Fatalf("%d runs between %v and %v", len(runs), from, to)
	}
}

func TestOverviewMergedPRCost(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	q := st.Query()
	o, err := q.Overview(core.RunFilter{}, "week")
	if err != nil {
		t.Fatal(err)
	}
	run9 := ws[9]
	if !run9.PRMerged || o.Cards.MergedPRs != 1 || !near(o.Cards.CostPerMergedPR, run9.Cost()) || run9.Cost() == 0 {
		t.Fatalf("merged %d, cost per merged %v, want 1 and %v", o.Cards.MergedPRs, o.Cards.CostPerMergedPR, run9.Cost())
	}
	o, err = q.Overview(core.RunFilter{From: ws[10].Started, To: wideNow}, "week")
	if err != nil {
		t.Fatal(err)
	}
	if o.Cards.MergedPRs != 0 || o.Cards.CostPerMergedPR != 0 || o.Cards.Cost == 0 {
		t.Fatalf("without a merged pull request: %+v", withoutUsage(o.Cards))
	}
}

func TestOverviewRunningRun(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	last := ws[storetest.WideRuns-1]
	if last.Status != core.RunRunning {
		t.Fatal("the seed's last run is not running")
	}
	o, err := st.Query().Overview(core.RunFilter{Statuses: []string{core.RunRunning}}, "week")
	if err != nil {
		t.Fatal(err)
	}
	if o.Cards.Runs != 1 || o.Cards.PackagesDone != 1 || !near(o.Cards.Cost, last.Packages[0].Cost) {
		t.Fatalf("running run: %+v", withoutUsage(o.Cards))
	}
	page, totals, err := st.Query().RunsPage(core.RunFilter{Statuses: []string{core.RunRunning}}, "-duration", 1, 25)
	total := totals.Rows
	if err != nil || total != 1 || page[0].ID != last.ID || page[0].Status != core.RunRunning {
		t.Fatalf("%v %d %+v", err, total, page)
	}
}

func TestOverviewPackageWithoutEnd(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	day := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	l := store.HistoryLine{RunSummary: core.RunSummary{ID: "old-1", Project: "example-app", Prefix: "o1", Kind: core.RunKindPlan,
		Status: core.RunFinished, Started: day.Add(22 * time.Hour), Ended: day.Add(26 * time.Hour), Packages: 1, Done: 1,
		Usage: core.Usage{CostUSD: 2}},
		Packages: []store.HistoryPkg{{ID: "1.1", Verdict: core.PkgDone, Model: storetest.Model, Usage: core.Usage{Input: 10, CostUSD: 2}}}}
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"Ended":"0001`) || strings.Contains(string(b), "QueuedAt") {
		t.Fatalf("a package without times writes them: %s", b)
	}
	if err := os.WriteFile(filepath.Join(home, "history.jsonl"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(day.Add(72 * time.Hour)), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	o, err := st.Query().Overview(core.RunFilter{From: day, To: day.Add(48 * time.Hour)}, "day")
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Buckets) != 2 || len(o.Buckets[0].Cost) != 0 || o.Buckets[1].Cost["example-app"] != 2 || o.Buckets[1].Done != 1 ||
		o.Buckets[1].Tokens[storetest.Model] != 10 || o.Cards.Runs != 1 {
		t.Fatalf("buckets %+v, runs %d", o.Buckets, o.Cards.Runs)
	}
}

func TestRunsPage(t *testing.T) {
	t.Parallel()
	st, ws, _ := openWide(t)
	q := st.Query()
	for _, sortBy := range []string{"start", "-start", "duration", "-duration", "cost", "-cost", "packages", "-packages", ""} {
		full, totals, err := q.RunsPage(core.RunFilter{}, sortBy, 1, 1000)
		total := totals.Rows
		if err != nil {
			t.Fatal(err)
		}
		if total != len(ws) || len(full) != total {
			t.Fatalf("%s: total %d, %d rows, want %d", sortBy, total, len(full), len(ws))
		}
		val := func(r core.RunSummary) float64 {
			switch strings.TrimPrefix(sortBy, "-") {
			case "duration":
				end := r.Ended
				if end.IsZero() {
					end = wideNow
				}
				return float64(end.Sub(r.Started))
			case "cost":
				return r.Usage.CostUSD
			case "packages":
				return float64(r.Packages)
			}
			return float64(r.Started.UnixNano())
		}
		desc := sortBy == "" || strings.HasPrefix(sortBy, "-")
		for i := 1; i < len(full); i++ {
			a, b := val(full[i-1]), val(full[i])
			if (desc && a < b) || (!desc && a > b) {
				t.Fatalf("%s: rows %d and %d out of order (%v, %v)", sortBy, i-1, i, a, b)
			}
		}
		var paged []core.RunSummary
		for p := 1; ; p++ {
			rows, tot, err := q.RunsPage(core.RunFilter{}, sortBy, p, 7)
			if err != nil || tot.Rows != total {
				t.Fatalf("%v %d", err, tot.Rows)
			}
			if len(rows) == 0 {
				break
			}
			paged = append(paged, rows...)
		}
		if len(paged) != len(full) {
			t.Fatalf("%s: pages hold %d rows, want %d", sortBy, len(paged), len(full))
		}
		for i := range paged {
			if paged[i].ID != full[i].ID {
				t.Fatalf("%s: page row %d is %s, want %s", sortBy, i, paged[i].ID, full[i].ID)
			}
		}
	}
	rows, totals, err := q.RunsPage(core.RunFilter{Projects: []string{storetest.ProjectB}}, "-cost", 1, 25)
	total := totals.Rows
	if err != nil || total != 13 || len(rows) != 13 {
		t.Fatalf("beta: %v %d %d", err, total, len(rows))
	}
	if _, _, err := q.RunsPage(core.RunFilter{}, "name", 1, 25); err == nil {
		t.Fatal("an unknown sort was accepted")
	}
}

func TestTopPackages(t *testing.T) {
	t.Parallel()
	st, _, _ := openWide(t)
	q := st.Query()
	from, to := storetest.WideStart.Add(7*24*time.Hour), storetest.WideStart.Add(49*24*time.Hour)
	f := core.RunFilter{From: from, To: to}
	o, err := q.Overview(f, "week")
	if err != nil {
		t.Fatal(err)
	}
	for _, by := range []string{"cost", "duration", "tokens"} {
		rows, other, err := q.TopPackages(f, by, 5)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 5 || other.Cost == 0 || other.Run != "" || other.Packages == 0 {
			t.Fatalf("%s: %d rows, other %+v", by, len(rows), other)
		}
		cost, dur, tok := other.Cost, other.Duration, other.Tokens
		for i, r := range rows {
			cost += r.Cost
			dur += r.Duration
			tok += r.Tokens
			if r.Run == "" || r.Project == "" || r.Pkg == "" || r.Title == "" {
				t.Fatalf("%s: row %+v", by, r)
			}
			if i > 0 {
				p := rows[i-1]
				if (by == "cost" && p.Cost < r.Cost) || (by == "duration" && p.Duration < r.Duration) || (by == "tokens" && p.Tokens < r.Tokens) {
					t.Fatalf("%s: out of order: %+v then %+v", by, p, r)
				}
			}
		}
		if !near(cost, o.Cards.Cost) || !near(dur.Hours(), o.Cards.SessionHours) || tok != o.Cards.Tokens.Total() {
			t.Fatalf("%s: rows and other sum to %v %v %d; cards %v %v %d", by, cost, dur.Hours(), tok,
				o.Cards.Cost, o.Cards.SessionHours, o.Cards.Tokens.Total())
		}
	}
	all, other, err := q.TopPackages(f, "cost", 0)
	if err != nil || other != (core.PackageRow{}) || len(all) <= 5 {
		t.Fatalf("%v %+v %d", err, other, len(all))
	}
	if _, other, _ := q.TopPackages(f, "cost", 5); other.Packages != len(all)-5 {
		t.Fatalf("the other row sums %d packages, want %d", other.Packages, len(all)-5)
	}
	if _, _, err := q.TopPackages(f, "turns", 5); err == nil {
		t.Fatal("an unknown measure was accepted")
	}
}

func TestHistoryPackageTimes(t *testing.T) {
	t.Parallel()
	st, ws, home := openWide(t)
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := map[string]store.HistoryLine{}
	for _, s := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var l store.HistoryLine
		if err := json.Unmarshal([]byte(s), &l); err != nil {
			t.Fatal(err)
		}
		lines[l.ID] = l
	}
	r := ws[2] // gamma, three packages
	l := lines[r.ID]
	if len(l.Packages) != 4 {
		t.Fatalf("%+v", l.Packages)
	}
	for i, p := range l.Packages {
		w := r.Packages[i]
		if p.ID != w.ID || !p.Ended.Equal(w.Ended) || p.Class != w.Class {
			t.Fatalf("package %d: %+v, want %+v", i, p, w)
		}
		if w.Integration {
			if !p.QueuedAt.IsZero() || p.Started.IsZero() {
				t.Fatalf("integration %+v", p)
			}
			continue
		}
		if p.QueuedAt.IsZero() || !p.Started.After(p.QueuedAt) || !p.Ended.After(p.Started) {
			t.Fatalf("package %s times: queued %v started %v ended %v", p.ID, p.QueuedAt, p.Started, p.Ended)
		}
	}
	if !reflect.DeepEqual(l.Packages[2].Services, []string{"db"}) || l.Packages[0].Services != nil {
		t.Fatalf("services %v %v", l.Packages[2].Services, l.Packages[0].Services)
	}
}

func TestOverviewSameAfterReindex(t *testing.T) {
	t.Parallel()
	st, _, _ := openWide(t)
	q := st.Query()
	f := core.RunFilter{From: storetest.WideStart.Add(10 * 24 * time.Hour), To: wideNow}
	before, err := q.Overview(f, "day")
	if err != nil {
		t.Fatal(err)
	}
	rows, other, err := q.TopPackages(f, "cost", 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	after, err := q.Overview(f, "day")
	if err != nil {
		t.Fatal(err)
	}
	rows2, other2, err := q.TopPackages(f, "cost", 5)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(rows, rows2) || other != other2 {
		t.Fatalf("a reindex changed the answers:\n%+v\n%+v", before.Cards, after.Cards)
	}
}

// TestOverviewYearIsFast generates a year of history (about two thousand runs, folders gone) and times the
// queries of the Overview page.
func TestOverviewYearIsFast(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	start := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	var buf []byte
	projects := []string{"example-app", "other-app", "third-app"}
	models := []string{storetest.Model, storetest.ModelB}
	for i := 0; i < 2000; i++ {
		at := start.Add(time.Duration(i) * 4 * time.Hour)
		l := store.HistoryLine{RunSummary: core.RunSummary{ID: fmt.Sprintf("r%05d", i),
			Project: projects[i%3], Prefix: "p" + strconv.Itoa(i%50), Plan: "docs/p" + strconv.Itoa(i%50), Kind: core.RunKindPlan,
			Status: core.RunFinished, Started: at, Ended: at.Add(3 * time.Hour), Packages: 4, Done: 4}}
		for j := 0; j < 4; j++ {
			m := models[(i+j)%2]
			u := core.Usage{Input: 1000, Output: 100, CacheRead: 10000, CacheWrite: 1000, CostUSD: 0.5,
				ByModel: map[string]core.Usage{m: {Input: 1000, Output: 100, CacheRead: 10000, CacheWrite: 1000, CostUSD: 0.5}}}
			l.Usage = l.Usage.Add(u)
			l.Packages = append(l.Packages, store.HistoryPkg{ID: core.PackageID("1." + strconv.Itoa(j+1)), Batch: 1, Model: m,
				Effort: "medium", Verdict: core.PkgDone, Usage: u, Duration: 30 * time.Minute, QueueWait: time.Minute, Waits: 1,
				Estimate: 2 << 30, Peak: 1 << 30, Class: "bare", QueuedAt: at, Started: at.Add(time.Minute),
				Ended:  at.Add(time.Duration(j+1) * 40 * time.Minute),
				Tools:  map[string]core.DurRow{"Read": {Key: "Read", Count: 3, Total: 3 * time.Second, Max: time.Second}},
				Checks: []core.CheckRow{{Name: "go test", OK: j != 2, Duration: 4 * time.Second}}})
		}
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(append(buf, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(home, "history.jsonl"), buf, 0o644); err != nil {
		t.Fatal(err)
	}
	now := start.Add(2000 * 4 * time.Hour)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(now), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	q := st.Query()
	best := time.Hour
	var o core.Overview
	for try := 0; try < 3; try++ {
		t0 := time.Now()
		if o, err = q.Overview(core.RunFilter{Models: []string{"opus"}, NotProjects: []string{"third-app"}}, "auto"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := q.RunsPage(core.RunFilter{From: now.Add(-90 * 24 * time.Hour)}, "-cost", 2, 25); err != nil {
			t.Fatal(err)
		}
		if _, _, err := q.TopPackages(core.RunFilter{}, "cost", 10); err != nil {
			t.Fatal(err)
		}
		best = min(best, time.Since(t0))
	}
	if o.Cards.Runs == 0 || o.Cards.PackagesDone == 0 {
		t.Fatalf("%+v", withoutUsage(o.Cards))
	}
	// the facets come with it: every project counted, the one left out marked and still counted
	pf := o.Facets["project"]
	if len(pf) != 3 || pf[0].Count != 667 || pf[2].Value != "third-app" || !pf[2].Negated || pf[2].Count != 666 {
		t.Fatalf("project facet %v", pf)
	}
	// shared CI runners are several times slower than a workstation; there the limit only catches a regression
	// by an order of magnitude
	limit := 200 * time.Millisecond
	if os.Getenv("CI") != "" {
		limit = 2 * time.Second
	}
	if best > limit {
		t.Fatalf("a year of history took %v to answer (limit %v)", best, limit)
	}
	t.Logf("a year of history (2000 runs) answers in %v", best)
}
