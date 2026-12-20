package mcp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestStatusLastProgress shows wave_status giving a running package its last progress, "last progress 2 min
// ago (CPU)", from the progress the supervisor keeps (v2.5 SPEC §2); packages not running get none.
func TestStatusLastProgress(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var asked string
	e := setupWith(t, 0, func(d *Deps) {
		d.Now = func() time.Time { return now }
		d.Progress = func(run string) map[core.PackageID]core.Progress {
			asked = run
			return map[core.PackageID]core.Progress{
				"3.1": {At: now.Add(-2*time.Minute - 10*time.Second), Kind: core.ProgressCPU},
				"3.2": {At: now.Add(-time.Minute), Kind: core.ProgressOutput},
			}
		}
	})
	out, isErr := e.call(ToolStatus, map[string]any{"run": e.ids[3]})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	var ro runOut
	if err := json.Unmarshal([]byte(out), &ro); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if asked != e.ids[3] {
		t.Errorf("the progress of run %q was asked for, want %s", asked, e.ids[3])
	}
	got := map[string]pkgOut{}
	for _, p := range ro.Batches[0].Packages {
		got[p.ID] = p
	}
	if p := got["3.1"]; p.Status != core.PkgRunning || p.Progress != "last progress 2 min ago (CPU)" {
		t.Errorf("running 3.1: %+v", p)
	}
	if p := got["3.2"]; p.Status == core.PkgRunning || p.Progress != "" {
		t.Errorf("3.2 is not running, so no progress: %+v", p)
	}
}

func TestProgressText(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		p    core.Progress
		want string
	}{
		{core.Progress{}, ""},
		{core.Progress{At: now.Add(-2 * time.Minute), Kind: core.ProgressCPU}, "last progress 2 min ago (CPU)"},
		{core.Progress{At: now.Add(-40 * time.Second), Kind: core.ProgressOutput}, "last progress 40 s ago (output)"},
		{core.Progress{At: now.Add(-75 * time.Minute), Kind: core.ProgressFiles}, "last progress 1 h 15 min ago (files)"},
		{core.Progress{At: now.Add(-3 * time.Minute), Kind: core.ProgressCommit}, "last progress 3 min ago (commit)"},
		{core.Progress{At: now.Add(time.Minute)}, "last progress 0 s ago"},
	} {
		if got := progressText(c.p, now); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.p, got, c.want)
		}
	}
}
