package sched

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestChooseGraph: the packages named for a graph plan are one batch, also those of --then; a package without
// what it is after is refused, and so is --pr batch (v2.33 SPEC G1).
func TestChooseGraph(t *testing.T) {
	r := &runner{plan: &core.Plan{Dir: "docs/demo", Graph: true, PR: core.PRPlan, Packages: []core.Package{
		{ID: "0.1"}, {ID: "1.1", After: []core.PackageID{"0.1"}}, {ID: "2.1", After: []core.PackageID{"1.1"}}}}}
	if err := r.choose(Options{Batches: [][]core.PackageID{{"0.1"}, {"1.1"}}}, false); err != nil {
		t.Fatal(err)
	}
	if want := [][]core.PackageID{{"0.1", "1.1"}}; !reflect.DeepEqual(r.batches, want) {
		t.Errorf("batches %v, want %v", r.batches, want)
	}
	for want, o := range map[string]Options{
		"package 2.1 is after 1.1": {Batches: [][]core.PackageID{{"0.1"}, {"2.1"}}},
		"--pr batch does not work": {Batches: [][]core.PackageID{{"0.1"}}, PR: core.PRBatch},
	} {
		err := r.choose(o, false)
		var usage *core.UsageError
		if err == nil || !strings.HasPrefix(err.Error(), want) || !errors.As(err, &usage) {
			t.Errorf("got %v, want a usage error %q", err, want)
		}
	}
}
