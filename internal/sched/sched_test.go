package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestOrderAndMax(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3 1.4 1.5", "2.1")
	w.launc.gate = true
	o := w.opts()
	o.Max = 2
	ch := w.start(o)
	until(t, "two sessions", func() bool { return w.launc.started() == 2 })
	if got := w.launc.startedOrder(); got != "1.1 1.2" {
		t.Fatalf("started %q", got)
	}
	for _, next := range []string{"1.1", "1.2", "1.3", "1.4", "1.5"} {
		w.launc.finish(next)
		want := map[string]int{"1.1": 3, "1.2": 4, "1.3": 5, "1.4": 5, "1.5": 6}[next]
		until(t, "next start", func() bool { return w.launc.started() >= want })
		if n := w.launc.live(); n > 2 {
			t.Fatalf("%d sessions at once", n)
		}
		if next == "1.5" {
			w.launc.finish("batch-1")
			until(t, "2.1", func() bool { return w.launc.started() == 7 })
			w.launc.finish("2.1")
			until(t, "batch-2", func() bool { return w.launc.started() == 8 })
			w.launc.finish("batch-2")
		}
	}
	if err := w.wait(ch); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if got := w.launc.startedOrder(); got != "1.1 1.2 1.3 1.4 1.5 batch-1 2.1 batch-2" {
		t.Errorf("order %q", got)
	}
	if w.launc.maxSeen > 2 {
		t.Errorf("max %d sessions at once, want 2", w.launc.maxSeen)
	}
	if d := w.finished(t); d.Status != core.RunFinished {
		t.Errorf("finished %+v", d)
	}
	if len(w.repo.removed) != 6 || len(w.dock.removed) != 6 {
		t.Errorf("worktrees removed %v, compose removed %v", w.repo.removed, w.dock.removed)
	}
	if _, ok := w.store.active[prefix]; ok {
		t.Error("the active run is not cleared after it finished")
	}
	st, _ := w.store.only(t).State()
	if st.Batches[0].Status != core.BatchDone || st.Batches[1].Status != core.BatchDone || st.Batches[0].Packages[0].Commit != "c1.1" {
		t.Errorf("state %+v", st.Batches)
	}
	for _, f := range []string{"brief.md", "prompt.txt", "report.md", "result.json"} {
		if _, err := os.Stat(filepath.Join(w.store.only(t).Dir(), "packages", "1.3", f)); err != nil {
			t.Error(err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(w.store.only(t).Dir(), "batches", "1", "pre-head")); strings.TrimSpace(string(b)) != "base000" {
		t.Errorf("pre-head %q", b)
	}
}

func TestSessionSpecAndEvents(t *testing.T) {
	w := newWorld(t, "1.1")
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	spec := w.launc.specs[0]
	dir := filepath.Join(w.store.only(t).Dir(), "packages", "1.1")
	if spec.Dir != w.repo.WorktreePath(prefix, "1.1") || spec.SessionID == "" || spec.ResumeID != "" ||
		envOf(spec, "WAVEGO_PKG_DIR") != dir || envOf(spec, "WAVEGO_REPORT") != filepath.Join(dir, "report.md") ||
		envOf(spec, "WAVEGO_RUN_ID") == "" || len(spec.AddDirs) != 1 || spec.AddDirs[0] != dir || spec.Model == "" {
		t.Errorf("package spec %+v", spec)
	}
	integ := w.launc.specs[1]
	if integ.Kind != core.KindIntegration || integ.Dir != w.root || envOf(integ, "WAVEGO_PKG") != "batch-1" ||
		!strings.Contains(integ.Prompt, "Integrate batch 1: 1.1.") {
		t.Errorf("integration spec %+v", integ)
	}
	for _, e := range w.events() {
		if e.Type == core.EvSessionStarted && e.Pkg == "1.1" {
			var d core.SessionStartedData
			_ = e.Decode(&d)
			if e.Batch != 1 || e.Parent == "" || d.BriefBytes == 0 {
				t.Errorf("session.started %+v %+v", e, d)
			}
		}
	}
	want := []string{"run.started", "run.checkout", "batch.started", "pkg.queued", "pkg.admitted", "pkg.worktree", "session.started",
		"session.exited", "mem.peak", "pkg.finalized", "integration.started", "pkg.queued", "pkg.admitted",
		"session.started", "session.exited", "mem.peak", "integration.finished", "batch.finished", "run.plan_reloaded",
		"purge.done", "run.finished"}
	if got := strings.Join(w.types(), " "); got != strings.Join(want, " ") {
		t.Errorf("events\n got %s\nwant %s", got, strings.Join(want, " "))
	}
}

func TestFailedPackageLetsBatchFinish(t *testing.T) {
	w := newWorld(t, "1.1 1.2", "2.1")
	w.launc.gate = true
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 3, Error: "boom"} }
	ch := w.start(w.opts())
	until(t, "both", func() bool { return w.launc.started() == 2 })
	w.launc.finish("1.1")
	until(t, "1.1 finalized", func() bool { return w.has(core.EvPkgFinalized) })
	w.launc.finish("1.2")
	err := w.wait(ch)
	if !errors.Is(err, core.ErrStopped) || core.ExitCode(err) != 1 {
		t.Fatalf("err %v", err)
	}
	if w.has(core.EvIntegrationStarted) {
		t.Error("an integration started")
	}
	st, _ := w.store.only(t).State()
	p1, p2 := st.Pkg("1.1"), st.Pkg("1.2")
	if p1.Status != core.PkgFailed || p1.Stage != core.StageSession || p2.Status != core.PkgDone {
		t.Errorf("1.1 %+v, 1.2 %+v", p1, p2)
	}
	if d := w.finished(t); d.Status != core.RunStopped || !strings.Contains(d.Reason, "1.1 failed: the session exited with status 3: boom") {
		t.Errorf("finished %+v", d)
	}
	if !strings.Contains(err.Error(), "status 3") || w.launc.startedOrder() != "1.1 1.2" {
		t.Errorf("err %v, started %s", err, w.launc.startedOrder())
	}
	if len(w.dock.stopped) != 1 || w.dock.stopped[0] != "repo-tp-1.1" {
		t.Errorf("containers stopped %v", w.dock.stopped)
	}
	if w.store.active[prefix] == "" {
		t.Error("a stopped run is no longer active")
	}
}

func TestVerdicts(t *testing.T) {
	cases := []struct {
		name    string
		script  func(core.SessionSpec) core.SessionResult
		verdict core.Verdict
		want    string
		stage   string
	}{
		{"timeout", func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: -1, Timeout: "idle"} }, core.Verdict{}, core.PkgFailed, core.StageTimeout},
		{"oom", func(core.SessionSpec) core.SessionResult {
			return core.SessionResult{Exit: -1, Signal: "SIGKILL", OOM: true}
		}, core.Verdict{}, core.PkgFailed, core.StageOOM},
		{"is_error", func(core.SessionSpec) core.SessionResult { return core.SessionResult{Error: "model not found"} }, core.Verdict{}, core.PkgFailed, core.StageSession},
		{"dirty", nil, core.Verdict{Stage: core.StageVerify, Reason: "dirty"}, core.PkgLeft, core.StageVerify},
		{"report stopped", func(s core.SessionSpec) core.SessionResult {
			writeReport(s, "STATUS: stopped")
			return core.SessionResult{}
		}, core.Verdict{}, core.PkgLeft, core.StageReport},
		{"final message", func(s core.SessionSpec) core.SessionResult {
			return core.SessionResult{FinalText: "PACKAGE: 1.1\nSTATUS: done\n"}
		}, core.Verdict{}, core.PkgDone, ""},
		{"no report", func(s core.SessionSpec) core.SessionResult { return core.SessionResult{} }, core.Verdict{}, core.PkgDone, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, "1.1")
			if c.script != nil {
				w.launc.scripts["1.1"] = c.script
			}
			if c.verdict.Stage != "" {
				w.repo.verdicts["1.1"] = c.verdict
			}
			_ = w.wait(w.start(w.opts()))
			st, _ := w.store.only(t).State()
			if p := st.Pkg("1.1"); p.Status != c.want || p.Stage != c.stage {
				t.Errorf("1.1 %+v", p)
			}
		})
	}
}

func TestLegacyReportMoved(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.scripts["1.1"] = func(s core.SessionSpec) core.SessionResult {
		writeFile(t, filepath.Join(w.root, ".claude", "runs", prefix, "1.1.report.md"), "STATUS: done\n")
		return core.SessionResult{}
	}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.root, ".claude", "runs", prefix, "1.1.report.md")); !os.IsNotExist(err) {
		t.Error("the legacy report is still in the main checkout")
	}
	b, _ := os.ReadFile(filepath.Join(w.store.only(t).Dir(), "packages", "1.1", "report.md"))
	if !strings.Contains(string(b), "STATUS: done") {
		t.Errorf("report %q", b)
	}
}

func TestHeldStopsBeforeBatch(t *testing.T) {
	w := newWorld(t, "1.1", "2.1 2.2!")
	err := w.wait(w.start(w.opts()))
	if !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v", err)
	}
	if got := w.launc.startedOrder(); got != "1.1 batch-1" {
		t.Errorf("sessions %q", got)
	}
	d := w.finished(t)
	if !strings.Contains(d.Reason, "on hold: 2.2 of batch 2") {
		t.Errorf("reason %q", d.Reason)
	}
	st, _ := w.store.only(t).State()
	if p := st.Pkg("2.2"); p.Status != core.PkgHeld {
		t.Errorf("2.2 %+v", p)
	}

	w2 := newWorld(t, "1.1", "2.1 2.2!")
	o := w2.opts()
	o.Unhold = true
	if err := w2.wait(w2.start(o)); err != nil {
		t.Fatalf("--unhold: %v", err)
	}
	if got := w2.launc.startedOrder(); !strings.Contains(got, "2.2") {
		t.Errorf("--unhold sessions %q", got)
	}
}

func TestFirstInterruptDrains(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3", "2.1")
	w.launc.gate = true
	o := w.opts()
	o.Max = 2
	ch := w.start(o)
	until(t, "two sessions", func() bool { return w.launc.started() == 2 })
	w.ints <- Interrupt{By: "signal"}
	until(t, "draining", func() bool { return w.has(core.EvRunDraining) })
	w.launc.finish("1.1")
	w.launc.finish("1.2")
	err := w.wait(ch)
	if !errors.Is(err, core.ErrInterrupted) || core.ExitCode(err) != 130 {
		t.Fatalf("err %v", err)
	}
	if got := w.launc.startedOrder(); got != "1.1 1.2" {
		t.Errorf("sessions %q: a new session started while draining", got)
	}
	if w.has(core.EvIntegrationStarted) || w.has(core.EvRunStopping) {
		t.Errorf("events %v", w.types())
	}
	st, _ := w.store.only(t).State()
	if st.Status != core.RunInterrupted || st.Pkg("1.1").Status != core.PkgDone || st.Pkg("1.3").Status != core.PkgPending {
		t.Errorf("state %s, 1.1 %s, 1.3 %s", st.Status, st.Pkg("1.1").Status, st.Pkg("1.3").Status)
	}
	var by core.ByData
	for _, e := range w.events() {
		if e.Type == core.EvRunDraining {
			_ = e.Decode(&by)
		}
	}
	if by.By != "signal" {
		t.Errorf("by %q", by.By)
	}
}

func TestSecondInterruptStops(t *testing.T) {
	w := newWorld(t, "1.1 1.2", "2.1")
	w.launc.gate = true
	ch := w.start(w.opts())
	until(t, "two sessions", func() bool { return w.launc.started() == 2 })
	w.ints <- Interrupt{By: "stop"}
	until(t, "draining", func() bool { return w.has(core.EvRunDraining) })
	w.ints <- Interrupt{By: "stop"}
	err := w.wait(ch)
	if !errors.Is(err, core.ErrInterrupted) || core.ExitCode(err) != 130 {
		t.Fatalf("err %v", err)
	}
	if !w.launc.stopped("1.1") || !w.launc.stopped("1.2") {
		t.Error("the sessions were not stopped")
	}
	st, _ := w.store.only(t).State()
	if st.Status != core.RunInterrupted || st.Pkg("1.1").Status != core.PkgInterrupted || st.Pkg("1.2").Status != core.PkgInterrupted {
		t.Errorf("state %+v", st)
	}
	types := strings.Join(w.types(), " ")
	if !strings.Contains(types, "run.draining") || !strings.Contains(types, "run.stopping") || strings.Contains(types, "integration.started") {
		t.Errorf("events %s", types)
	}
	if len(w.dock.stopped) != 2 || len(w.repo.removed) != 0 {
		t.Errorf("containers stopped %v, worktrees removed %v", w.dock.stopped, w.repo.removed)
	}
}

func TestInterruptDuringIntegration(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	w.launc.gate = true
	ch := w.start(w.opts())
	until(t, "1.1", func() bool { return w.launc.started() == 1 })
	w.launc.finish("1.1")
	until(t, "integration", func() bool { return w.launc.started() == 2 })
	w.ints <- Interrupt{By: "signal"}
	until(t, "draining", func() bool { return w.has(core.EvRunDraining) })
	if w.launc.stopped("batch-1") {
		t.Fatal("the first interrupt stopped the integration")
	}
	w.launc.finish("batch-1")
	err := w.wait(ch)
	if core.ExitCode(err) != 130 {
		t.Fatalf("err %v", err)
	}
	st, _ := w.store.only(t).State()
	if st.Batches[0].Status != core.BatchDone || w.launc.startedOrder() != "1.1 batch-1" {
		t.Errorf("batch 1 %s, sessions %s", st.Batches[0].Status, w.launc.startedOrder())
	}
}

func TestStrayMovedTrackedStops(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	calls := 0
	w.repo.dirty = func() ([]string, []string) {
		calls++
		if calls == 3 { // after batch 1's packages (1: precondition, 2: batch start)
			writeFile(t, filepath.Join(w.root, "notes", "stray.md"), "x")
			return nil, []string{"notes/stray.md"}
		}
		return nil, nil
	}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.store.only(t).Dir(), "strays", "notes", "stray.md")); err != nil {
		t.Errorf("stray not moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w.root, "notes", "stray.md")); !os.IsNotExist(err) {
		t.Error("stray still in the main checkout")
	}
	if !w.has(core.EvMainStrays) || !w.has(core.EvWarning) {
		t.Errorf("events %v", w.types())
	}

	w2 := newWorld(t, "1.1", "2.1")
	calls2 := 0
	w2.repo.dirty = func() ([]string, []string) {
		calls2++
		if calls2 == 3 {
			return []string{"go.mod"}, nil
		}
		return nil, nil
	}
	err := w2.wait(w2.start(w2.opts()))
	if !errors.Is(err, core.ErrStopped) || w2.has(core.EvIntegrationStarted) {
		t.Fatalf("err %v, events %v", err, w2.types())
	}
	if d := w2.finished(t); !strings.Contains(d.Reason, "changed tracked files: go.mod") {
		t.Errorf("reason %q", d.Reason)
	}
}

func TestPullRequests(t *testing.T) {
	prs := func(w *world) []core.PROpenedData {
		var out []core.PROpenedData
		for _, e := range w.events() {
			if e.Type == core.EvPROpened {
				var d core.PROpenedData
				_ = e.Decode(&d)
				out = append(out, d)
			}
		}
		return out
	}
	w := newWorld(t, "1.1", "2.1")
	w.repo.remote = true
	o := w.opts()
	o.PR = core.PRBatch
	if err := w.wait(w.start(o)); err != nil {
		t.Fatal(err)
	}
	got := prs(w)
	if len(got) != 2 || got[0].Head != "pr/tp/batch-1" || got[0].Base != "main" || got[1].Base != "pr/tp/batch-1" ||
		got[1].Mode != core.PRBatch || got[0].Copilot != "requested" {
		t.Errorf("batch PRs %+v", got)
	}
	if strings.Join(w.repo.pushes, " ") != "feat/tp pr/tp/batch-1 feat/tp pr/tp/batch-2" {
		t.Errorf("pushes %v", w.repo.pushes)
	}
	if body := w.pub.reqs[1].Body; !strings.Contains(body, "| 1 | 1.1 | done |") {
		t.Errorf("body %s", body)
	}

	w2 := newWorld(t, "1.1", "2.1")
	w2.repo.remote = true
	o2 := w2.opts()
	o2.PR = core.PRPlan
	if err := w2.wait(w2.start(o2)); err != nil {
		t.Fatal(err)
	}
	if got := prs(w2); len(got) != 1 || got[0].Head != feature || got[0].Base != "main" || got[0].Mode != core.PRPlan {
		t.Errorf("plan PRs %+v", got)
	}

	w3 := newWorld(t, "1.1")
	o3 := w3.opts()
	o3.PR = core.PRPlan
	if err := w3.wait(w3.start(o3)); err != nil {
		t.Fatal(err)
	}
	if len(prs(w3)) != 0 || len(w3.repo.pushes) != 0 || w3.has(core.EvPushDone) {
		t.Errorf("without a remote: PRs %v, pushes %v", prs(w3), w3.repo.pushes)
	}

	w4 := newWorld(t, "1.1")
	w4.repo.remote = true
	o4 := w4.opts()
	o4.PR, o4.NoPush = core.PRPlan, true
	if err := w4.wait(w4.start(o4)); err != nil {
		t.Fatal(err)
	}
	if len(prs(w4)) != 0 || len(w4.repo.pushes) != 0 {
		t.Errorf("--no-push: PRs %v, pushes %v", prs(w4), w4.repo.pushes)
	}
}

func TestPreconditions(t *testing.T) {
	w := newWorld(t, "1.1")
	// A repository plan needs its feature branch (v2.11 SPEC R3); the branch of the main checkout does not matter.
	w.repo.branch = "main"
	if _, err := Run(context.Background(), w.deps(), w.opts()); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "feat/tp does not exist") {
		t.Errorf("no feature branch: %v", err)
	}
	// The feature branch checked out in a main checkout with changes: R1's single refusal, naming the folder.
	w.repo.branch = feature
	w.repo.dirty = func() ([]string, []string) { return []string{"a.go"}, nil }
	if _, err := Run(context.Background(), w.deps(), w.opts()); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "a.go") ||
		!strings.Contains(err.Error(), w.root) || !strings.Contains(err.Error(), "switch that folder to another branch, then start again") {
		t.Errorf("dirty: %v", err)
	}
	w.repo.dirty = nil
	o := w.opts()
	o.All, o.Batches = false, [][]core.PackageID{{"9.9"}}
	if _, err := Run(context.Background(), w.deps(), o); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "9.9") {
		t.Errorf("unknown package: %v", err)
	}
	if len(w.store.runs) != 0 {
		t.Error("a refused run was created")
	}
}

func TestSecondActiveRunRefused(t *testing.T) {
	w := newWorld(t, "1.1")
	r := w.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "x", Prefix: prefix, PID: 77}))
	w.store.active[prefix] = r.ID()
	alive = func(pid int, at time.Time) bool { return pid == 77 }
	_, err := Run(context.Background(), w.deps(), w.opts())
	if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "wavego stop "+r.ID()) || !strings.Contains(err.Error(), "wavego resume") {
		t.Errorf("err %v", err)
	}
}

func TestQueueNeverAndForce(t *testing.T) {
	w := newWorld(t, "1.1")
	w.queue.never = true
	_ = w.wait(w.start(w.opts()))
	st, _ := w.store.only(t).State()
	if p := st.Pkg("1.1"); p.Status != core.PkgFailed || p.Stage != core.StageQueue || w.launc.started() != 0 {
		t.Errorf("1.1 %+v", p)
	}
	w2 := newWorld(t, "1.1")
	o := w2.opts()
	o.Force = true
	if err := w2.wait(w2.start(o)); err != nil || w2.queue.forced != 2 {
		t.Errorf("force: %v, forced %d", err, w2.queue.forced)
	}
}

func TestPlanReload(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	w.launc.scripts["batch-1"] = func(s core.SessionSpec) core.SessionResult {
		tsv := filepath.Join(w.root, planDir, "RUN.tsv")
		b, _ := os.ReadFile(tsv)
		text := strings.Replace(string(b), "# batch: 2.1\n", "# batch: 2.1 2.2\n", 1) + "2.2\t-\tPackage 2.2\t\n"
		writeFile(t, tsv, text)
		impl := filepath.Join(w.root, planDir, "IMPLEMENTATION_PLAN.md")
		ib, _ := os.ReadFile(impl)
		writeFile(t, impl, string(ib)+"### 2.2 Package 2.2\n\nDo.\n")
		writeReport(s, "STATUS: done")
		return core.SessionResult{}
	}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	if got := w.launc.startedOrder(); got != "1.1 batch-1 2.1 2.2 batch-2" {
		t.Errorf("sessions %q", got)
	}

	w2 := newWorld(t, "1.1", "2.1")
	w2.launc.scripts["batch-1"] = func(s core.SessionSpec) core.SessionResult {
		tsv := filepath.Join(w2.root, planDir, "RUN.tsv")
		b, _ := os.ReadFile(tsv)
		writeFile(t, tsv, strings.Replace(string(b), "# batch: 1.1\n# batch: 2.1\n", "# batch: 2.1\n# batch: 1.1\n", 1))
		writeReport(s, "STATUS: done")
		return core.SessionResult{}
	}
	err := w2.wait(w2.start(w2.opts()))
	if !errors.Is(err, core.ErrStopped) || !strings.Contains(err.Error(), "changed batch 1") {
		t.Errorf("err %v", err)
	}
}

func TestIntegrationChecks(t *testing.T) {
	w := newWorld(t, "1.1")
	w.launc.scripts["batch-1"] = func(s core.SessionSpec) core.SessionResult {
		writeReport(s, "STATUS: stopped")
		return core.SessionResult{}
	}
	err := w.wait(w.start(w.opts()))
	if !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v", err)
	}
	st, _ := w.store.only(t).State()
	if st.Batches[0].Status != core.BatchFailed {
		t.Errorf("batch %+v", st.Batches[0])
	}

	w2 := newWorld(t, "1.1")
	w2.launc.scripts["batch-1"] = func(s core.SessionSpec) core.SessionResult {
		w2.repo.mu.Lock()
		w2.repo.branch = "other"
		w2.repo.mu.Unlock()
		writeReport(s, "STATUS: done")
		return core.SessionResult{}
	}
	if err := w2.wait(w2.start(w2.opts())); !errors.Is(err, core.ErrStopped) || !strings.Contains(err.Error(), "not feat/tp") {
		t.Errorf("wrong branch: %v", err)
	}
}

func TestDryRunChangesNothing(t *testing.T) {
	w := newWorld(t, "1.1 1.2", "2.1")
	o := w.opts()
	o.DryRun = true
	id, err := Run(context.Background(), w.deps(), o)
	if err != nil || id != "" {
		t.Fatalf("dry run: %q %v", id, err)
	}
	out := w.out.String()
	for _, want := range []string{"batch 1: 1.1 1.2", "batch 2: 2.1", "model claude-opus-5-5 (machine), effort medium", "memory estimate",
		"git worktree add -b wt/tp/1.1", "brief ", "--session-id"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, out)
		}
	}
	if len(w.store.runs) != 0 || w.launc.started() != 0 || len(w.repo.worktrees) != 0 {
		t.Error("the dry run changed something")
	}
}

func TestLocateAndAlive(t *testing.T) {
	if !Alive(os.Getpid(), time.Now()) {
		t.Error("this process is not alive")
	}
	if Alive(os.Getpid(), time.Now().Add(-24*365*time.Hour)) {
		t.Error("a process that started after the event counts as alive")
	}
	if Alive(0, time.Now()) {
		t.Error("pid 0 is alive")
	}
	if got := prefixOfRun("wgo1-20261204-100000"); got != "wgo1" {
		t.Errorf("prefix %q", got)
	}
	if got := prefixOfRun("my-plan-20261204-100000-2"); got != "my-plan" {
		t.Errorf("prefix %q", got)
	}
	if u := newUUID(); len(u) != 36 || u[14] != '4' {
		t.Errorf("uuid %q", u)
	}
}
