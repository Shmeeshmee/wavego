package mcp

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/report/reporttest"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// setupWaitingLand is setup with the seed's alpha repository allowed and reporttest.SeedWaitingLand's run in
// the store; it returns the env and the land's id.
func setupWaitingLand(t *testing.T) (*env, string) {
	t.Helper()
	var id string
	e := setupWith(t, 0, func(d *Deps) {
		d.AllowRepos = append(d.AllowRepos, storetest.RepoA)
		id = reporttest.SeedWaitingLand(t, os.Getenv("WAVEGO_HOME"), storetest.Start.Add(9*24*time.Hour))
	})
	return e, id
}

// TestWaveStatusOfAWaitingLand: wave_status gives the land's status line and, for each waiting pull request,
// its stage and its action.
func TestWaveStatusOfAWaitingLand(t *testing.T) {
	e, id := setupWaitingLand(t)
	out, isErr := e.call(ToolStatus, map[string]any{"run": id})
	if isErr {
		t.Fatalf("status: %s", out)
	}
	var o runOut
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if o.StatusText != "finished (6 pull requests: 1 merged, 3 waiting on you, 1 left, 1 failed)" || o.Status != core.RunFinished {
		t.Fatalf("status text %q of %s", o.StatusText, out)
	}
	stages := map[string]string{}
	for _, p := range o.Batches[0].Packages {
		if p.Status == core.PkgWaiting {
			if p.Todo != report.WaitingText(p.Stage, p.Reason) || !strings.Contains(p.Todo, "`wavego land`") {
				t.Errorf("%s: todo %q", p.ID, p.Todo)
			}
			stages[p.ID] = p.Stage
		} else if p.Todo != "" {
			t.Errorf("%s (%s) has a todo %q", p.ID, p.Status, p.Todo)
		}
	}
	if len(stages) != 3 || stages["pr-12"] != core.StageReview || stages["pr-13"] != core.StageCIBlocked || stages["pr-14"] != core.StageProtected {
		t.Fatalf("waiting stages %v", stages)
	}
}

// TestWaveStatusOfAPlanRunHasNoStatusText: a plan run's status is as before.
func TestWaveStatusOfAPlanRunHasNoStatusText(t *testing.T) {
	e := setup(t, 0)
	out, isErr := e.call(ToolStatus, map[string]any{"run": e.ids[2]})
	if isErr || strings.Contains(out, "status_text") || strings.Contains(out, "todo") {
		t.Fatalf("status: %v %s", isErr, out)
	}
}

// TestWaveReportOfAWaitingLand: wave_report's summary lists the waiting pull requests first, under "Waiting
// on you", one action line each.
func TestWaveReportOfAWaitingLand(t *testing.T) {
	e, id := setupWaitingLand(t)
	out, isErr := e.call(ToolReport, map[string]any{"run": id})
	if isErr {
		t.Fatalf("report: %s", out)
	}
	i, j := strings.Index(out, "## Waiting on you"), strings.Index(out, "## Pull requests")
	if i < 0 || i > j || !strings.Contains(out, "**finished (6 pull requests: 1 merged, 3 waiting on you, 1 left, 1 failed)**") {
		t.Fatalf("summary:\n%s", out)
	}
	for _, n := range []string{"12", "13", "14"} {
		if c := strings.Count(out, "- pr-"+n+" waiting on you at "+reporttest.WaitingPRBase+n+": "); c != 2 {
			t.Errorf("pr-%s has %d lines (want one under Waiting on you and one under Left to do)", n, c)
		}
	}
}
