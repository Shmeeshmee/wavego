package store_test

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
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

var updateGraph = flag.Bool("update-graph", false, "rewrite the golden timelines of a graph run in testdata")

// timelineText writes a timeline as text: a row's label, kind and verdict, then its spans in minutes.
func timelineText(tl core.Timeline) string {
	var b strings.Builder
	min := func(t time.Time) float64 { return t.Sub(tl.Start).Minutes() }
	fmt.Fprintf(&b, "wall %s, sessions %s, at once %d\n", tl.Wall, tl.Sessions, tl.MaxAtOnce)
	for _, r := range tl.Rows {
		fmt.Fprintf(&b, "%s %q %s %s:", r.Pkg, r.Label, r.Kind, r.Verdict)
		for _, s := range r.Spans {
			fmt.Fprintf(&b, " %s %g-%g", s.State, min(s.Start), min(s.End))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func graphStore(t *testing.T, finish bool) (*store.Store, string, string) {
	t.Helper()
	home := t.TempDir()
	id := storetest.SeedJoins(t, home, finish)
	st, err := store.OpenWith(home, store.Options{Clock: core.NewFakeClock(storetest.Start.Add(24 * time.Hour)), NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, home, id
}

// v2.33 SPEC G5: joins and the finish are rows of the timeline by their names, from the events and, once the
// run's folder is gone, from the history line.
func TestGraphTimelineGolden(t *testing.T) {
	for name, finish := range map[string]bool{"stopped": false, "finished": true} {
		t.Run(name, func(t *testing.T) {
			st, _, id := graphStore(t, finish)
			tl, err := st.Query().Timeline(id)
			if err != nil {
				t.Fatal(err)
			}
			got := timelineText(tl)
			r, err := st.OpenRun(id)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(r.Dir()); err != nil {
				t.Fatal(err)
			}
			if tl, err = st.Query().Timeline(id); err != nil {
				t.Fatal(err)
			}
			got += "\nfrom the history line:\n" + timelineText(tl)
			path := filepath.Join("testdata", "timeline-graph-"+name+".golden")
			if *updateGraph {
				if err := os.MkdirAll("testdata", 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run the test with -update-graph to write it)", err)
			}
			if got != string(want) {
				t.Errorf("differs from %s:\n%s", path, got)
			}
		})
	}
}

// The history line holds the graph and the joins, which count as no package but cost like every session.
func TestGraphHistoryLine(t *testing.T) {
	st, home, id := graphStore(t, true)
	b, err := os.ReadFile(filepath.Join(home, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	last := lines[len(lines)-1]
	var l store.HistoryLine
	if err := json.Unmarshal([]byte(last), &l); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"1.1": {}, "1.2": {}, "1.3": {}, "2.1": {"1.1", "1.2"}, "2.2": {"2.1"}, "3.1": {"1.3", "2.2"}}
	if l.ID != id || !reflect.DeepEqual(l.Graph, want) {
		t.Errorf("graph of %s: %v", l.ID, l.Graph)
	}
	sum, verdicts := 0.0, map[core.PackageID]string{}
	for _, p := range l.Packages {
		sum += p.Usage.CostUSD
		verdicts[p.ID] = p.Verdict
	}
	if l.RunSummary.Packages != 6 || l.Done != 6 || l.Failed != 0 || len(l.Packages) != 9 {
		t.Errorf("counts: %d packages, %d done, %d failed, %d rows", l.RunSummary.Packages, l.Done, l.Failed, len(l.Packages))
	}
	if verdicts["join-1"] != core.PkgDone || verdicts["join-2"] != core.PkgFailed {
		t.Errorf("verdicts: %v", verdicts)
	}
	if math.Abs(sum-storetest.JoinsCostFinished) > 1e-9 || math.Abs(l.Usage.CostUSD-sum) > 1e-9 {
		t.Errorf("cost: %v by package, %v of the run, want %v", sum, l.Usage.CostUSD, storetest.JoinsCostFinished)
	}
	ov, err := st.Query().Overview(core.RunFilter{}, "day")
	if err != nil {
		t.Fatal(err)
	}
	if ov.Cards.PackagesDone != 6 || ov.Cards.PackagesNotDone != 0 || math.Abs(ov.Cards.Cost-sum) > 1e-9 {
		t.Errorf("the overview counts the joins as packages or leaves out their cost: %+v", ov.Cards)
	}
}

// A line of before v2.33 reads as it did: "join-1" of a plan with batches is a package, and nothing is added.
func TestBatchHistoryLineHasNoGraph(t *testing.T) {
	const old = `{"run":{"ID":"x"},"packages":[{"ID":"join-1","Batch":1,"Verdict":"done"}]}`
	var l store.HistoryLine
	if err := json.Unmarshal([]byte(old), &l); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(l)
	if err != nil || l.Graph != nil || strings.Contains(string(b), "graph") {
		t.Errorf("%s, %v", b, err)
	}
}
