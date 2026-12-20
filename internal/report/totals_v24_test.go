package report

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestTotalsCostAndActiveLine(t *testing.T) {
	if got := TotalsCost(core.Totals{Cost: 41.2, Partial: 2}); got != "$41.20 (2 partial)" {
		t.Errorf("TotalsCost %q", got)
	}
	if got := TotalsCost(core.Totals{Cost: 3}); got != "$3.00" {
		t.Errorf("TotalsCost %q", got)
	}
	tot := core.Totals{Rows: 2, Cost: 12.345, Partial: 1, Tokens: core.Usage{Input: 29_000_000, Output: 400_000},
		Done: 4, NotDone: 1, Held: 1, Waiting: 3, EstimateSum: 12 << 30}
	want := "total: 2 active runs, cost $12.35 (1 partial), tokens 29.4M, 3 sessions running, 4 of 9 packages done, memory in use 12.0G"
	if got := ActiveTotalsLine(tot, 3); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	want = "total: 1 active run, cost $0.00, tokens 0, 1 session running, 0 of 0 packages done, memory in use 0"
	if got := ActiveTotalsLine(core.Totals{Rows: 1}, 1); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestRunning(t *testing.T) {
	s := core.RunState{Batches: []core.BatchState{
		{N: 1, Status: core.BatchIntegrating, Packages: []core.PkgState{{ID: "1.1", Status: core.PkgDone}}},
		{N: 2, Status: core.BatchRunning, Packages: []core.PkgState{{ID: "2.1", Status: core.PkgRunning},
			{ID: "2.2", Status: core.PkgRunning}, {ID: "2.3", Status: core.PkgQueued}}},
	}}
	if n := Running(s); n != 3 {
		t.Fatalf("Running = %d, want 3", n)
	}
}
