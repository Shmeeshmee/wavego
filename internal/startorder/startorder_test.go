package startorder

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

var at = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// graphPlan makes a plan of rows "id type after...".
func graphPlan(rows ...string) *core.Plan {
	p := &core.Plan{Graph: true}
	for _, r := range rows {
		f := strings.Fields(r)
		pk := core.Package{ID: core.PackageID(f[0]), Type: f[1]}
		for _, a := range f[2:] {
			pk.After = append(pk.After, core.PackageID(a))
		}
		p.Packages = append(p.Packages, pk)
	}
	return p
}

// history has n packages of a type that took minutes each, ended a day before at.
func history(project, typ string, n, minutes int) store.HistoryLine {
	l := store.HistoryLine{RunSummary: core.RunSummary{ID: project + typ, Project: project, Prefix: "old"}}
	for i := range n {
		l.Packages = append(l.Packages, store.HistoryPkg{ID: core.PackageID(fmt.Sprintf("1.%d", i)), Verdict: core.PkgDone,
			Type: typ, Duration: time.Duration(minutes) * time.Minute, Ended: at.Add(-24 * time.Hour)})
	}
	return l
}

func of(t *testing.T, p *core.Plan, ids []core.PackageID, runs ...store.HistoryLine) *Order {
	t.Helper()
	o, err := Of(p, ids, "example-app", runs, at)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

var diamond = []string{"0.1 a", "1.1 a 0.1", "1.2 b 0.1", "2.1 a 1.1 1.2"}

func TestDiamond(t *testing.T) {
	o := of(t, graphPlan(diamond...), nil, history("example-app", "a", 5, 10), history("example-app", "b", 5, 30))
	want := []string{
		"start order with at most 2 session(s) at once, the highest score first:",
		"  0.1      at 0m, score 50m, estimate 10m",
		"  1.2      at 10m, score 40m, estimate 30m, after 0.1",
		"  1.1      at 10m, score 20m, estimate 10m, after 0.1",
		"  2.1      at 40m, score 10m, estimate 10m, after 1.1 1.2",
		"longest chain: 0.1 > 1.2 > 2.1, 50m",
		"at most 2 package(s) can run at once",
		"time with 2 session(s) at once: 50m, without the merges",
	}
	if got := o.Lines(2); !reflect.DeepEqual(got, want) {
		t.Errorf("lines:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := o.Lines(1); !slices.Contains(got, "time with 1 session(s) at once: 1h, without the merges") {
		t.Errorf("one session: %q", got)
	}
	if w := o.Warnings(); len(w) != 0 {
		t.Errorf("warnings %q", w)
	}
	// A run of some of the packages is ordered by itself.
	o = of(t, graphPlan(diamond...), []core.PackageID{"0.1", "1.1"})
	if len(o.Packages) != 2 || o.AtOnce != 1 || o.LongestTime() != 2*Default {
		t.Errorf("subset: %+v", o)
	}
}

func TestEstimates(t *testing.T) {
	p := graphPlan("1 a", "2 b", "3 c")
	old := history("example-app", "c", 5, 99)
	for i := range old.Packages {
		old.Packages[i].Ended = at.Add(-100 * 24 * time.Hour)
	}
	own := history("example-app", "c", 6, 99)
	for i := range own.Packages {
		own.Packages[i].ID = []core.PackageID{"batch-1", "join-1"}[i%2]
	}
	own.ID = "own"
	failed := history("example-app", "c", 5, 99)
	failed.ID = "failed"
	for i := range failed.Packages {
		failed.Packages[i].Verdict = core.PkgFailed
	}
	// a: its own project's, not the other's; b: too few here, so every project's; c: nothing that counts, so the
	// median of the others.
	o := of(t, p, nil, history("example-app", "a", 5, 10), history("other-app", "a", 9, 99),
		history("example-app", "b", 1, 20), history("other-app", "b", 4, 20), old, own, failed)
	want := map[core.PackageID]time.Duration{"1": 10 * time.Minute, "2": 20 * time.Minute, "3": 15 * time.Minute}
	if !reflect.DeepEqual(o.Est, want) || o.Sampled["3"] {
		t.Errorf("estimates %v, sampled %v", o.Est, o.Sampled)
	}
	if got := o.Lines(3); got[len(got)-1] != "1 of 3 packages have too few past packages: they count as the median of the others" {
		t.Errorf("lines %q", got)
	}
	o = of(t, p, nil)
	if got := o.Lines(3); o.Est["1"] != Default || got[len(got)-1] != "too few past packages to estimate from: every package counts as 10m" {
		t.Errorf("no history: %v, %q", o.Est, got)
	}
}

func TestAtOnce(t *testing.T) {
	for want, rows := range map[int][]string{
		1: {"1 a", "2 a 1", "3 a 2"},
		2: {"1 a", "2 a", "3 a 1 2", "4 a 3"},
		3: {"1 a", "2 a 1", "3 a 1", "4 a 2", "5 a 2"}, // 3 beside 4 and 5, which sit in different columns
		4: {"1 a", "2 a", "3 a", "4 a"},
	} {
		if got := of(t, graphPlan(rows...), nil).AtOnce; got != want {
			t.Errorf("%q: %d at once, want %d", rows, got, want)
		}
	}
}

func TestWarnings(t *testing.T) {
	big := []store.HistoryLine{history("example-app", "a", 5, 10), history("example-app", "big", 5, 60)}
	for name, tc := range map[string]struct {
		rows []string
		runs []store.HistoryLine
		want []string
	}{
		"large root": {[]string{"0.1 big", "1.1 a 0.1", "1.2 a 0.1"}, big,
			[]string{"package 0.1: every other package waits on it, and it is estimated at 1h against 10m for the others; split it"}},
		"small root":           {[]string{"0.1 a", "1.1 a 0.1", "1.2 a 0.1"}, big, nil},
		"one does not wait":    {[]string{"0.1 big", "1.1 a 0.1", "1.2 a"}, big, nil},
		"nothing to rest on":   {[]string{"0.1 big", "1.1 a 0.1", "1.2 a 0.1"}, nil, nil},
		"large, only one more": {[]string{"0.1 big", "1.1 a 0.1"}, big, nil},
		"implied": {[]string{"0.1 a", "1.1 a 0.1", "2.1 a 1.1", "3.1 a 0.1 2.1"}, nil,
			[]string{"package 3.1 is after 0.1, which 2.1 already waits on; remove 0.1 from its after column"}},
		"not implied": {diamond, nil, nil},
	} {
		if got := of(t, graphPlan(tc.rows...), nil, tc.runs...).Warnings(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
