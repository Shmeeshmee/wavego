package queue

import (
	"context"
	"math"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestLearnsLandEstimate: two finished land sessions teach the queue an estimate for kind land, of its own:
// the package sessions' estimate does not change.
func TestLearnsLandEstimate(t *testing.T) {
	e := newEnv(t, 40*G, 64*G)
	q := e.open(t, 100)
	before := q.Estimate("proj", core.KindPackage, core.ClassStack, 0)
	if got := q.Estimate("proj", core.KindLand, core.ClassStack, 0); got != before {
		t.Fatalf("land before learning %d, want the default %d", got, before)
	}
	l := &Leaser{Q: q, Project: "proj", RunMax: 3, Clock: e.clock}
	for i, peak := range []int64{3 * G, 5 * G} {
		h, err := l.Acquire(context.Background(), "r1", "pr-"+string(rune('1'+i)), core.KindLand, core.ClassStack)
		if err != nil {
			t.Fatal(err)
		}
		h.Release(peak)
	}
	want := int64(math.Ceil(LearnFactor * float64(5*G)))
	if got := q.Estimate("proj", core.KindLand, core.ClassStack, 0); got != want {
		t.Fatalf("land estimate %d, want %d", got, want)
	}
	if got := q.Estimate("proj", core.KindPackage, core.ClassStack, 0); got != before {
		t.Fatalf("package estimate changed to %d", got)
	}
	rows, err := q.Estimates()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rows {
		if r.Project == "proj" && r.Kind == core.KindLand {
			found = true
			if r.Source != core.EstimateLearned || r.Estimate != want || len(r.Peaks) != 2 {
				t.Fatalf("land row %+v", r)
			}
		}
	}
	if !found {
		t.Fatalf("no land row in %+v", rows)
	}
}
