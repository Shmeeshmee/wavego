package triage

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

func on() config.Triage { return config.Triage{Mode: "on", Timeout: 10 * time.Minute, MaxTurns: 25} }

// TestWanted covers each case of SPEC §4 "When".
func TestWanted(t *testing.T) {
	plan := func(status, by string) *core.RunState {
		return &core.RunState{Kind: core.RunKindPlan, Prefix: "ex", Status: status, StopBy: by}
	}
	land := &core.RunState{Kind: core.RunKindLand, Prefix: core.LandPrefix, Status: core.RunStopped}
	off := on()
	off.Mode = "off"
	cases := []struct {
		name string
		st   *core.RunState
		cfg  config.Triage
		want bool
	}{
		{"stopped", plan(core.RunStopped, ""), on(), true},
		{"failed", plan(core.PkgFailed, ""), on(), true},
		{"interrupted", plan(core.RunInterrupted, ""), on(), true},
		{"mode unset reads as on", plan(core.RunStopped, ""), config.Triage{}, true},
		{"finished", plan(core.RunFinished, ""), on(), false},
		{"still running", plan(core.RunRunning, ""), on(), false},
		{"mode off", plan(core.RunStopped, ""), off, false},
		{"stopped by the owner", plan(core.RunInterrupted, "stop"), on(), false},
		{"stopped now by the owner", plan(core.RunStopped, "stop"), on(), false},
		{"Ctrl-C or SIGTERM", plan(core.RunInterrupted, "signal"), on(), false},
		{"budget stop", plan(core.RunStopped, "budget"), on(), false},
		{"cancelled waiting run", plan(core.RunCancelled, ""), on(), false},
		{"land", land, on(), false},
		{"no state", nil, on(), false},
	}
	for _, c := range cases {
		if got := Wanted(c.st, c.cfg); got != c.want {
			t.Errorf("%s: Wanted %v, want %v", c.name, got, c.want)
		}
	}
}
