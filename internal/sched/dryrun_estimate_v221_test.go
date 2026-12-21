package sched

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// estStore is a run store that also estimates, as *store.Store does, with a fixed answer; it keeps what it
// was asked.
type estStore struct {
	core.Store
	est   core.Estimate
	shape core.PlanShape
	at    time.Time
}

func (s *estStore) EstimatePlan(sh core.PlanShape, at time.Time) core.Estimate {
	s.shape, s.at = sh, at
	return s.est
}

func (s *estStore) EstimateFlow(plans []core.PlanShape, lanes [][]int, at time.Time) ([]core.Estimate, core.Estimate) {
	return make([]core.Estimate, len(plans)), s.est
}

// TestDryRunEstimate (v2.21 SPEC E2): the dry run prints the plan's estimate line, with numbers or with the
// reason it has none, from the plan's shape at the run's clock.
func TestDryRunEstimate(t *testing.T) {
	for _, tc := range []struct {
		name string
		est  core.Estimate
		want string
	}{
		{"numbers", core.Estimate{Wall: [3]time.Duration{70 * time.Minute, 95 * time.Minute, 140 * time.Minute},
			Cost: [3]float64{18.4, 24.9, 33}, Basis: 41, From: core.EstimateFromProject},
			"estimate: 1h35m (1h10m to 2h20m), $24.90 ($18.40 to $33.00), from 41 past packages of this project\n"},
		{"none", core.Estimate{None: "not enough past packages to estimate (3 found)"},
			"estimate: not enough past packages to estimate (3 found)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t, "1.1 1.2", "2.1")
			d := w.deps()
			es := &estStore{Store: d.Store, est: tc.est}
			d.Store = es
			o := w.opts()
			o.DryRun = true
			o.Max = 2
			if _, err := Run(context.Background(), d, o); err != nil {
				t.Fatal(err)
			}
			out := w.out.String()
			if strings.Count(out, "estimate: ") != 1 || !strings.Contains(out, "\n"+tc.want) {
				t.Errorf("dry run output lacks one %q:\n%s", tc.want, out)
			}
			if es.shape.Batches != 2 || len(es.shape.Items) != 3 || es.shape.Lanes != 2 {
				t.Errorf("shape %+v", es.shape)
			}
			if !es.at.Equal(w.clock.Now()) {
				t.Errorf("estimated at %v, the clock says %v", es.at, w.clock.Now())
			}
		})
	}
}

// TestDryRunEstimateLanes: without --max the session limit is memory.max_sessions.
func TestDryRunEstimateLanes(t *testing.T) {
	w := newWorld(t, "1.1")
	d := w.deps()
	d.Cfg.Memory.MaxSessions = 5
	es := &estStore{Store: d.Store, est: core.Estimate{None: "x"}}
	d.Store = es
	o := w.opts()
	o.DryRun = true
	o.Max = 0
	if _, err := Run(context.Background(), d, o); err != nil {
		t.Fatal(err)
	}
	if es.shape.Lanes != 5 {
		t.Errorf("lanes %d, want 5", es.shape.Lanes)
	}
}
