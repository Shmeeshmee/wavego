package core

import (
	"testing"
	"time"
)

func TestEstimateLine(t *testing.T) {
	e := Estimate{
		Wall:  [3]time.Duration{70 * time.Minute, 95 * time.Minute, 140 * time.Minute},
		Cost:  [3]float64{18.4, 24.9, 33},
		Basis: 41,
		From:  EstimateFromProject,
	}
	want := "estimate: 1h35m (1h10m to 2h20m), $24.90 ($18.40 to $33.00), from 41 past packages of this project"
	if got := e.Line(); got != want {
		t.Fatalf("Line:\n got %q\nwant %q", got, want)
	}
	e.From, e.Basis = EstimateFromAll, 1
	want = "estimate: 1h35m (1h10m to 2h20m), $24.90 ($18.40 to $33.00), from 1 past package of all projects"
	if got := e.Line(); got != want {
		t.Fatalf("Line:\n got %q\nwant %q", got, want)
	}
	n := Estimate{None: "not enough past packages to estimate (3 found)"}
	if got, want := n.Line(), "estimate: not enough past packages to estimate (3 found)"; got != want {
		t.Fatalf("Line:\n got %q\nwant %q", got, want)
	}
}

func TestEstimateDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                            "0m",
		20 * time.Second:             "1m",
		40 * time.Minute:             "40m",
		2 * time.Hour:                "2h",
		2*time.Hour + 29*time.Second: "2h",
		time.Hour + 5*time.Minute:    "1h5m",
	} {
		if got := EstimateDuration(d); got != want {
			t.Errorf("EstimateDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
