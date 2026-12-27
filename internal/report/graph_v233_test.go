package report_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func graphView(t *testing.T, finish bool) (*store.Store, *report.View) {
	t.Helper()
	home := t.TempDir()
	id := storetest.SeedJoins(t, home, finish)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(now), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	return st, v
}

// v2.33 SPEC G5: a graph run with two joins, one of them failed, stopped and then finished by a resume, in the
// report, the summary, the status and the trace. Its cost is the same in each and in the history.
func TestGraphRunGolden(t *testing.T) {
	for name, c := range map[string]struct {
		finish bool
		cost   float64
	}{"stopped": {false, storetest.JoinsCostStopped}, "finished": {true, storetest.JoinsCostFinished}} {
		t.Run(name, func(t *testing.T) {
			st, v := graphView(t, c.finish)
			md := strings.ReplaceAll(v.Markdown(now), v.Dir, "RUNDIR")
			sum := strings.ReplaceAll(report.Summary(v, now), v.Dir, "RUNDIR")
			var status, trace bytes.Buffer
			if err := v.WriteStatus(&status, now); err != nil {
				t.Fatal(err)
			}
			if err := v.WriteTrace(&trace, "", now); err != nil {
				t.Fatal(err)
			}
			golden(t, "graph-report-"+name, md)
			golden(t, "graph-summary-"+name, sum)
			golden(t, "graph-status-"+name, status.String())
			golden(t, "graph-trace-"+name, trace.String())

			want := fmt.Sprintf("$%.2f", c.cost)
			if !strings.Contains(status.String(), "cost "+want) || !strings.Contains(sum, "- "+want+";") || !strings.Contains(md, "| "+want+" |\n") {
				t.Errorf("the cost %s is not the total of the status, the summary and the report", want)
			}
			runs, err := st.Runs(core.RunFilter{})
			if err != nil || len(runs) != 1 {
				t.Fatalf("runs: %v, %v", runs, err)
			}
			if got := runs[0].Usage.CostUSD; math.Abs(got-c.cost) > 1e-9 || runs[0].Packages != 6 {
				t.Errorf("history: cost %v of %d packages, want %v of 6", got, runs[0].Packages, c.cost)
			}
		})
	}
}

// A failed join is left to do and what the run stopped for only while it stands.
func TestGraphStoppedMerge(t *testing.T) {
	_, v := graphView(t, false)
	m, ok := report.StoppedMerge(v.State, v.Dir)
	if !ok || m.Join != 2 || !strings.HasPrefix(m.Text(""), "Join 2 stopped for: which of the two names is right (its report: ") {
		t.Errorf("stopped: %+v, %v: %s", m, ok, m.Text(""))
	}
	_, v = graphView(t, true)
	if m, ok := report.StoppedMerge(v.State, v.Dir); ok || strings.Contains(strings.Join(v.LeftToDo(), "\n"), "join") {
		t.Errorf("finished by a resume: %+v, %q", m, v.LeftToDo())
	}
}

func TestGraphStatusDoc(t *testing.T) {
	_, v := graphView(t, false)
	b := v.Doc(now).Batches[0]
	type row struct {
		on     []core.PackageID
		holds  int
		merged bool
	}
	want := map[core.PackageID]row{"1.1": {merged: true}, "1.2": {merged: true}, "1.3": {holds: 1}, "2.1": {holds: 2},
		"2.2": {on: []core.PackageID{"2.1"}, holds: 1}, "3.1": {on: []core.PackageID{"1.3", "2.2"}}}
	for _, p := range b.Packages {
		if got := (row{p.WaitsOn, p.HoldsUp, p.Merged}); !reflect.DeepEqual(got, want[p.ID]) || p.Merged != (p.MergedAt != nil) {
			t.Errorf("%s: %+v, want %+v", p.ID, got, want[p.ID])
		}
	}
	if len(b.Joins) != 2 || b.Joins[1].Status != "failed" || b.Joins[1].Why != "check" || b.Joins[1].Session.Usage.CostUSD != 0.25 {
		t.Errorf("joins: %+v", b.Joins)
	}
}

// A run with batches gets no new field, also with a package named as a join.
func TestBatchRunHasNoGraphText(t *testing.T) {
	s := core.RunState{Batches: []core.BatchState{{N: 1, Packages: []core.PkgState{{ID: "join-1", Status: core.PkgDone}}}}}
	p := s.Batches[0].Packages[0]
	if g := report.GraphNote(s, p, report.HoldsUp(s)); g != "" || report.MergedText(s) != "" || report.WaitsForMerge(s, p) ||
		report.SessionName(s, "join-1") != "join-1" || report.SessionName(s, "batch-1") != "batch-1" {
		t.Errorf("a run with batches reads as a graph: %q", g)
	}
	f := setup(t)
	b, err := json.Marshal(f.view(t, f.finished).Doc(now))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"waits_on", "holds_up", "merged", "joins"} {
		if strings.Contains(string(b), `"`+k) {
			t.Errorf("the status of a run with batches has %s", k)
		}
	}
}

func TestGraphHeldText(t *testing.T) {
	s := core.RunState{Status: core.RunStopped, Graph: map[core.PackageID][]core.PackageID{"1.1": nil, "2.1": {"1.1"}},
		Batches: []core.BatchState{{N: 1, Status: core.BatchFailed, Packages: []core.PkgState{
			{ID: "1.1", Status: core.PkgDone, Merged: true}, {ID: "2.1", Status: core.PkgHeld}}}}}
	if got, ok := report.HeldText(s); !ok || got != "on hold before 2.1" {
		t.Errorf("held: %q, %v", got, ok)
	}
	s.Batches[0].Packages[0].Status = core.PkgFailed
	if got, ok := report.HeldText(s); ok {
		t.Errorf("a failed package too: %q hides the run's reason", got)
	}
}
