package plan

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const graphHead = "# prefix: demo\n# merge-check: make check\n# package\ttitle\tafter\n"

func parseGraph(t *testing.T, text string) *core.Plan {
	t.Helper()
	p, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestGraphPlan: the after column makes a graph plan: the ids of each cell once, "-", an empty and a missing
// cell none, a row may come before what it is after, and the plan is one batch in file order (v2.33 SPEC G1).
func TestGraphPlan(t *testing.T) {
	p := parseGraph(t, graphHead+"1.2\tPage\t1.1  0.1 1.1\n0.1\tContracts\t-\n1.1\tStore\t0.1\n1.3\tDocs\t\n1.4\tShort row\n")
	if !p.Graph || p.MergeCheck != "make check" {
		t.Fatalf("graph %v, merge check %q", p.Graph, p.MergeCheck)
	}
	want := map[core.PackageID][]core.PackageID{"1.2": {"1.1", "0.1"}, "0.1": nil, "1.1": {"0.1"}, "1.3": nil, "1.4": nil}
	for _, pk := range p.Packages {
		if !slices.Equal(pk.After, want[pk.ID]) {
			t.Errorf("%s after %v, want %v", pk.ID, pk.After, want[pk.ID])
		}
	}
	if b := [][]core.PackageID{{"1.2", "0.1", "1.1", "1.3", "1.4"}}; !reflect.DeepEqual(p.Batches, b) {
		t.Errorf("batches %v, want %v", p.Batches, b)
	}
	if w := Warnings(p); w != nil {
		t.Errorf("warnings %q", w)
	}
	// Two ways to the same package are no cycle.
	parseGraph(t, graphHead+"1\tA\t-\n2\tB\t1\n3\tC\t1\n4\tD\t2 3\n")
	// An empty column is a graph plan too, and "# pr: plan" goes with it.
	if p := parseGraph(t, "# pr: plan\n"+graphHead+"1\tA\t\n"); !p.Graph || p.PR != core.PRPlan {
		t.Errorf("%+v", p)
	}
}

func TestGraphRefusals(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"unknown id", graphHead + "1.1\tA\t-\n1.2\tB\t1.1 9.9\n",
			"line 5: package 1.2 is after 9.9, which has no row; add its row or remove it from the after column"},
		{"unknown ids", graphHead + "1.2\tB\t9.8 9.9\n",
			"line 4: package 1.2 is after 9.8, 9.9, which have no row; add their rows or remove them from the after column"},
		{"itself", graphHead + "1.1\tA\t1.1\n",
			"line 4: package 1.1 is after itself; remove 1.1 from its after column"},
		{"cycle", graphHead + "0.1\tZ\t1.1\n1.1\tA\t1.3\n1.2\tB\t1.1\n1.3\tC\t1.2\n",
			"line 5: these packages wait on each other in a circle: 1.1 after 1.3 after 1.2 after 1.1; remove one of them from an after column"},
		{"batch line", "# batch: 1.1\n" + graphHead + "1.1\tA\t-\n",
			"line 1: the plan has both an after column and a \"# batch:\" line; keep the column and remove every \"# batch:\" line, or remove the column"},
		{"pr batch", "# pr: batch\n" + graphHead + "1.1\tA\t-\n",
			"line 1: \"# pr: batch\" does not work with an after column: such a plan has no batches; use \"# pr: plan\" or \"# pr: none\""},
		{"a join's name", graphHead + "join-1\tA\t-\n",
			"line 4: package id join-1 is the name of a session wavego starts itself in a plan with an after column; give the package another id"},
		{"an integration's name", graphHead + "batch-1\tA\t-\n", "line 4: package id batch-1 is the name of a session"},
	} {
		if _, err := Parse([]byte(c.text)); err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s:\n got %v\nwant %s", c.name, err, c.want)
		}
	}
}

// TestGraphMergeCheckWarning: a graph plan without a merge check is accepted with a warning, a plan with
// batches without one.
func TestGraphMergeCheckWarning(t *testing.T) {
	for _, head := range []string{"", "# merge-check:\n", "# merge-check: -\n"} {
		p := parseGraph(t, "# prefix: demo\n"+head+"# package\tafter\n1.1\t-\n")
		if w := Warnings(p); len(w) != 1 || !strings.Contains(w[0], "broken merges are found only at the end") {
			t.Errorf("%q: warnings %q", head, w)
		}
	}
	if w := Warnings(parseGraph(t, "# prefix: demo\n1.1\t-\tA\n")); w != nil {
		t.Errorf("a plan with batches warns %q", w)
	}
}

// TestNoAfterColumn: a plan without the column parses as before, to the same plan and the same refusals.
func TestNoAfterColumn(t *testing.T) {
	got := parseGraph(t, "# prefix: demo\n# pr: batch\n# batch: join-1 1.2\n# batch: 2.1\n"+
		"# package\ttickets\ttitle\tturns\njoin-1\tT1\tA\t30\n1.2\t-\tB\n2.1\t-\tC\n")
	want := &core.Plan{Base: "main", Prefix: "demo", PR: core.PRBatch,
		Batches: [][]core.PackageID{{"join-1", "1.2"}, {"2.1"}},
		Packages: []core.Package{{ID: "join-1", Tickets: []string{"T1"}, Title: "A", Turns: 30},
			{ID: "1.2", Title: "B"}, {ID: "2.1", Title: "C"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if p := parseGraph(t, "# prefix: demo\n1.1\t-\tA\n"); p.Batches != nil || p.Graph {
		t.Errorf("without batch lines: %+v", p)
	}
	if err := CheckSubset(got, []core.PackageID{"2.1"}); err != nil {
		t.Errorf("a subset of a plan with batches: %v", err)
	}
}

func TestCheckSubset(t *testing.T) {
	p := parseGraph(t, graphHead+"0.1\tA\t-\n0.2\tB\t-\n1.1\tC\t0.1 0.2\n2.1\tD\t1.1\n3.1\tE\t-\n")
	for _, ids := range [][]core.PackageID{{"3.1"}, {"1.1", "0.2", "0.1"}, {"0.1", "0.2", "1.1", "2.1", "3.1"}} {
		if err := CheckSubset(p, ids); err != nil {
			t.Errorf("%v: %v", ids, err)
		}
	}
	for want, ids := range map[string][]core.PackageID{
		"package 1.1 is after 0.2, which is not among the packages of this run; add 0.2, or run the whole plan with --all": {"0.1", "1.1"},
		"package 2.1 is after 1.1, which is not among the packages of this run; add 0.1 0.2 1.1, or run":                   {"3.1", "2.1"},
	} {
		if err := CheckSubset(p, ids); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%v:\n got %v\nwant %s", ids, err, want)
		}
	}
}
