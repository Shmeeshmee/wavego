package sched

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// triageCalls replaces the triage stub for one test and records each call: the run, whether run.finished was
// written before it, and how many notifications had been sent.
type triageCall struct {
	run         string
	finished    bool
	notifiedYet int
}

func recordTriage(t *testing.T, w *world) *[]triageCall {
	t.Helper()
	var calls []triageCall
	runTriage = func(ctx context.Context, d triage.Deps, run string) (triage.Result, error) {
		calls = append(calls, triageCall{run: run, finished: w.has(core.EvRunFinished), notifiedYet: len(w.note.sent())})
		if d.Emit == nil || d.Store == nil {
			t.Error("the triage deps lack the emitter or the store")
		}
		return triage.Run(ctx, d, run)
	}
	t.Cleanup(func() { runTriage = triage.Run })
	return &calls
}

// TestTriageAtEndOfRun: a run that stops on a failed package gets triage once, after run.finished and before
// the notification; a finished run, a run the owner interrupted and a run with triage off get none.
func TestTriageAtEndOfRun(t *testing.T) {
	t.Run("stopped", func(t *testing.T) {
		w := newWorld(t, "1.1", "2.1")
		calls := recordTriage(t, w)
		w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 3, Error: "boom"} }
		if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
			t.Fatalf("err %v", err)
		}
		id := w.store.only(t).ID()
		if len(*calls) != 1 || (*calls)[0] != (triageCall{run: id, finished: true, notifiedYet: 0}) {
			t.Fatalf("calls %+v", *calls)
		}
		if len(w.note.sent()) != 1 {
			t.Fatalf("notifications %d", len(w.note.sent()))
		}
		if w.has(core.EvTriageStarted) || w.has(core.EvTriageFinished) {
			t.Error("the stub wrote triage events")
		}
	})
	t.Run("stopped, with a session", func(t *testing.T) {
		w := newWorld(t, "1.1", "2.1")
		recordTriage(t, w)
		diag := "## Cause\n\nTestExport fails.\n\n## Kind\n\ncode error\n\n## Next step\n\nFix the header, then resume.\n\n## Confidence\n\nhigh\n"
		result, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "result": diag, "total_cost_usd": 0.25})
		var argv []string
		w.tune = func(d *Deps) {
			d.TriageExec = func(_ context.Context, _ string, a, _ []string, line func([]byte)) (int, string, error) {
				argv = a
				line(result)
				return 0, "", nil
			}
		}
		w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 3, Error: "boom"} }
		if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
			t.Fatalf("err %v", err)
		}
		if argv == nil {
			t.Fatal("the triage session was not started")
		}
		if !w.has(core.EvTriageStarted) || !w.has(core.EvTriageFinished) {
			t.Error("no triage.started or triage.finished")
		}
		// No plan default: the config's model and effort.
		if got := strings.Join(argv, " "); !strings.Contains(got, "--model claude-opus-5-5") || !strings.Contains(got, "--effort medium") {
			t.Errorf("the triage session is not on the config's model and effort: %s", got)
		}
		sent := w.note.sent()
		if len(sent) != 1 || sent[0].Triage == nil || !sent[0].Triage.Finished || sent[0].Triage.Kind != "code error" {
			t.Fatalf("the notification lacks the triage: %+v", sent)
		}
	})
	t.Run("on the plan's default model and effort", func(t *testing.T) {
		w := newWorld(t, "1.1", "2.1")
		recordTriage(t, w)
		tsv := filepath.Join(w.root, planDir, "RUN.tsv")
		b, err := os.ReadFile(tsv)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, tsv, "# model: claude-sonnet-5-5\n# effort: high\n"+string(b))
		var argv []string
		w.tune = func(d *Deps) {
			d.TriageExec = func(_ context.Context, _ string, a, _ []string, line func([]byte)) (int, string, error) {
				argv = a
				return 0, "", nil
			}
		}
		w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 3, Error: "boom"} }
		if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
			t.Fatalf("err %v", err)
		}
		if got := strings.Join(argv, " "); !strings.Contains(got, "--model claude-sonnet-5-5") || !strings.Contains(got, "--effort high") {
			t.Errorf("the triage session is not on the plan's default model and effort: %s", got)
		}
	})
	t.Run("finished", func(t *testing.T) {
		w := newWorld(t, "1.1")
		calls := recordTriage(t, w)
		if err := w.wait(w.start(w.opts())); err != nil {
			t.Fatal(err)
		}
		if len(*calls) != 0 {
			t.Fatalf("calls %+v", *calls)
		}
	})
	t.Run("interrupted by the owner", func(t *testing.T) {
		w := newWorld(t, "1.1 1.2", "2.1")
		calls := recordTriage(t, w)
		w.launc.gate = true
		ch := w.start(w.opts())
		until(t, "two sessions", func() bool { return w.launc.started() == 2 })
		w.ints <- Interrupt{By: "stop"}
		until(t, "draining", func() bool { return w.has(core.EvRunDraining) })
		w.launc.finish("1.1")
		w.launc.finish("1.2")
		if err := w.wait(ch); !errors.Is(err, core.ErrInterrupted) {
			t.Fatalf("err %v", err)
		}
		if len(*calls) != 0 {
			t.Fatalf("calls %+v", *calls)
		}
	})
	t.Run("cap required", func(t *testing.T) {
		w := newWorld(t, "1.1", "2.1")
		calls := recordTriage(t, w)
		w.tune = func(d *Deps) { d.Cfg.Memory.RequireCap = true }
		w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 3, Error: "boom"} }
		if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
			t.Fatalf("err %v", err)
		}
		if len(*calls) != 0 {
			t.Fatalf("calls %+v", *calls)
		}
	})
	t.Run("triage off", func(t *testing.T) {
		w := newWorld(t, "1.1", "2.1")
		calls := recordTriage(t, w)
		w.tune = func(d *Deps) { d.Cfg.Triage.Mode = "off" }
		w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 3, Error: "boom"} }
		if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
			t.Fatalf("err %v", err)
		}
		if len(*calls) != 0 {
			t.Fatalf("calls %+v", *calls)
		}
	})
}

type namedSource struct{ kind, name string }

func (s namedSource) Kind() string                    { return s.kind }
func (s namedSource) Name() string                    { return s.name }
func (s namedSource) Path() string                    { return "" }
func (s namedSource) ReadFile(string) ([]byte, error) { return nil, os.ErrNotExist }
func (s namedSource) Files() ([]string, error)        { return nil, nil }

// TestSuperviseRequestPlanFields: the request file carries plan_kind and plan_name from the source and reads
// them back; a request written before v2.0 reads as before.
func TestSuperviseRequestPlanFields(t *testing.T) {
	dir := t.TempDir()
	o := Options{PlanDir: "docs/v2", All: true, Max: 2, Source: namedSource{core.PlanStore, "v2"}}
	if err := writeSupervise(dir, newSuperviseReq(true, o)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, superviseFile))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil || raw["plan_kind"] != "store" || raw["plan_name"] != "v2" {
		t.Fatalf("%s %v", b, err)
	}
	var got superviseReq
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !got.Resume || got.PlanKind != core.PlanStore || got.PlanName != "v2" || got.Options.PlanDir != "docs/v2" || got.Options.Max != 2 {
		t.Fatalf("%+v", got)
	}
	// Without a source nothing new is written.
	var bare map[string]any
	if b, _ := json.Marshal(newSuperviseReq(false, Options{PlanDir: "docs/v2"})); json.Unmarshal(b, &bare) != nil ||
		bare["plan_kind"] != nil || bare["plan_name"] != nil {
		t.Fatalf("no source: %s", b)
	}
	old := `{"resume":false,"options":{"PlanDir":"docs/v1","All":true,"Max":3}}`
	var before, now superviseReq
	if err := json.Unmarshal([]byte(old), &now); err != nil {
		t.Fatal(err)
	}
	before = superviseReq{Options: Options{PlanDir: "docs/v1", All: true, Max: 3}}
	if !reflect.DeepEqual(now, before) {
		t.Fatalf("older request: %+v", now)
	}
}
