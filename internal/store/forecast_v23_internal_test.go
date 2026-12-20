package store

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestForecastNeverInThePast(t *testing.T) {
	now := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)
	least := now.Add(time.Minute)
	f := notPast(core.Forecast{Basis: 5, Finish: now.Add(-10 * time.Minute), FinishLow: now.Add(-20 * time.Minute),
		FinishHigh: now.Add(30 * time.Minute)}, now)
	if f.Reason != ForecastOverdue || !f.Finish.Equal(least) || !f.FinishLow.Equal(least) || !f.FinishHigh.Equal(now.Add(30*time.Minute)) {
		t.Fatalf("past: %+v", f)
	}
	ahead := core.Forecast{Basis: 5, Finish: now.Add(time.Minute), FinishLow: now.Add(time.Second), FinishHigh: now.Add(time.Hour)}
	if g := notPast(ahead, now); g != ahead {
		t.Fatalf("ahead changed: %+v", g)
	}
	none := core.Forecast{Reason: "no package of x"}
	if g := notPast(none, now); g != none {
		t.Fatalf("none changed: %+v", g)
	}
}

func TestRestPastTheMedian(t *testing.T) {
	m := func(x float64) time.Duration { return time.Duration(x * float64(time.Minute)) }
	dur := [3]time.Duration{m(20), m(30), m(40)}
	for _, c := range []struct {
		k             int
		elapsed, want float64
	}{
		{0, 5, 15}, {1, 5, 25}, {2, 5, 35}, // before the low: each its own
		{0, 25, 1}, {1, 25, 5}, {2, 25, 15}, // past the low, not the median
		{0, 30, 1}, {1, 30, 1}, // at the median: not past it
		{0, 31, 9}, {1, 31, 9}, {2, 31, 9}, // past the median: the third quartile
		{0, 50, 1}, {1, 50, 1}, {2, 50, 1}, // past all: a minute
	} {
		if got := rest(dur, c.k, m(c.elapsed)); got != m(c.want) {
			t.Errorf("quartile %d after %v minutes: %v, want %v minutes", c.k, c.elapsed, got, c.want)
		}
	}
}
