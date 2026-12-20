package sched

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/purge"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// fakePurger records when the supervisor calls the purge, as the number of the run's events at that moment.
type fakePurger struct {
	mu           sync.Mutex
	planAt       int // events before PlanDocs; -1: not called
	afterAt      int
	planCalls    int
	afterCalls   int
	commit, warn string
	planErr      error
	res          purge.Result
	afterErr     error
	opts         purge.Options
}

func count(run core.Run) int {
	ev, _ := run.Events()
	return len(ev)
}

func (p *fakePurger) PlanDocs(_ core.Runner, _ core.Repo, run core.Run, _ *core.Plan) (string, string, error) {
	n := count(run)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.planCalls++
	p.planAt = n
	return p.commit, p.warn, p.planErr
}

func (p *fakePurger) AfterRun(_ core.Runner, _ core.Repo, run core.Run, _ core.RunState, o purge.Options) (purge.Result, error) {
	n := count(run)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.afterCalls++
	p.afterAt, p.opts = n, o
	return p.res, p.afterErr
}

// index returns the position of the first event of typ, or -1.
func index(events []core.Event, typ string) int {
	for i, e := range events {
		if e.Type == typ {
			return i
		}
	}
	return -1
}

func lastIndex(events []core.Event, typ string) int {
	n := -1
	for i, e := range events {
		if e.Type == typ {
			n = i
		}
	}
	return n
}

func warnings(events []core.Event) []string {
	var out []string
	for _, e := range events {
		if e.Type == core.EvWarning {
			var d core.WarningData
			_ = e.Decode(&d)
			out = append(out, d.Text)
		}
	}
	return out
}

// TestEndOfRunOrder: plan docs, the final push, the pull request, the purge after the run, purge.done,
// run.finished.
func TestEndOfRunOrder(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	w.repo.remote = true
	w.purge.commit = "purge01"
	w.purge.res = purge.Result{Branches: []string{"wt/tp/1.1", "wt/tp/2.1"}, Files: 7, Bytes: 4096}
	o := w.opts()
	o.PR = core.PRPlan
	if err := w.wait(w.start(o)); err != nil {
		t.Fatal(err)
	}
	ev := w.events()
	lastPush := lastIndex(ev, core.EvPushDone)
	pr := index(ev, core.EvPROpened)
	done := index(ev, core.EvPurgeDone)
	fin := index(ev, core.EvRunFinished)
	lastBatch := lastIndex(ev, core.EvBatchFinished)
	if !(lastBatch < w.purge.planAt && w.purge.planAt <= lastPush && lastPush < pr && pr < w.purge.afterAt &&
		w.purge.afterAt <= done && done < fin) {
		t.Fatalf("order: batch.finished %d, PlanDocs at %d, last push %d, PR %d, AfterRun at %d, purge.done %d, run.finished %d; %v",
			lastBatch, w.purge.planAt, lastPush, pr, w.purge.afterAt, done, fin, w.types())
	}
	if fin != len(ev)-1 || w.purge.planCalls != 1 || w.purge.afterCalls != 1 {
		t.Errorf("run.finished at %d of %d, calls %d %d", fin, len(ev), w.purge.planCalls, w.purge.afterCalls)
	}
	var d core.PurgeDoneData
	_ = ev[done].Decode(&d)
	run := w.store.only(t)
	if d.PlanCommit != "purge01" || d.PlanArchive != filepath.Join(run.Dir(), "plan") || d.Files != 7 || d.Bytes != 4096 ||
		len(d.Branches) != 2 {
		t.Errorf("purge.done %+v", d)
	}
	if body := w.pub.reqs[0].Body; !strings.Contains(body, "purge01") || !strings.Contains(body, filepath.Join(run.Dir(), "plan")) {
		t.Errorf("the pull request does not say where the plan is archived:\n%s", body)
	}
	if strings.Join(w.repo.pushes, " ") != "feat/tp feat/tp" {
		t.Errorf("pushes %v", w.repo.pushes)
	}
	if w.purge.opts.Transcripts != "finish" || !w.purge.opts.Branches {
		t.Errorf("options %+v", w.purge.opts)
	}
	if st, _ := run.State(); st.Status != core.RunFinished {
		t.Errorf("status %s", st.Status)
	}
}

// TestEndOfRunOrderBatchPRs: in batch mode the last batch's push and pull request follow the plan docs too.
func TestEndOfRunOrderBatchPRs(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	w.repo.remote = true
	w.purge.commit = "purge01"
	o := w.opts()
	o.PR = core.PRBatch
	if err := w.wait(w.start(o)); err != nil {
		t.Fatal(err)
	}
	ev := w.events()
	lastPR := lastIndex(ev, core.EvPROpened)
	if !(w.purge.planAt < lastPR && lastPR < w.purge.afterAt && index(ev, core.EvPROpened) < w.purge.planAt) {
		t.Fatalf("PlanDocs at %d, AfterRun at %d: %v", w.purge.planAt, w.purge.afterAt, w.types())
	}
	if strings.Join(w.repo.pushes, " ") != "feat/tp pr/tp/batch-1 feat/tp pr/tp/batch-2" {
		t.Errorf("pushes %v", w.repo.pushes)
	}
}

// TestStoppedRunNotPurged: none of the end of a run happens for a run that stopped or was interrupted.
func TestStoppedRunNotPurged(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	w.repo.remote = true
	w.repo.verdicts["2.1"] = core.Verdict{Stage: core.StageVerify, Reason: "not committed"}
	o := w.opts()
	o.PR = core.PRPlan
	if err := w.wait(w.start(o)); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("err %v", err)
	}
	if w.purge.planCalls != 0 || w.purge.afterCalls != 0 || w.has(core.EvPurgeDone) || w.has(core.EvPROpened) {
		t.Errorf("a stopped run was purged: %v", w.types())
	}

	w2 := newWorld(t, "1.1", "2.1")
	w2.launc.scripts["1.1"] = func(s core.SessionSpec) core.SessionResult {
		w2.ints <- Interrupt{By: "signal"}
		until(t, "the drain", func() bool { return w2.has(core.EvRunDraining) })
		writeReport(s, "STATUS: done")
		return core.SessionResult{}
	}
	if err := w2.wait(w2.start(w2.opts())); !errors.Is(err, core.ErrInterrupted) {
		t.Fatalf("err %v", err)
	}
	if w2.purge.planCalls != 0 || w2.purge.afterCalls != 0 || w2.has(core.EvPurgeDone) {
		t.Errorf("an interrupted run was purged: %v", w2.types())
	}
}

// TestPurgeKeep: "# purge: keep" in the plan, or purge.plan = "keep", skips the plan docs only.
func TestPurgeKeep(t *testing.T) {
	w := newWorld(t, "1.1")
	tsv := filepath.Join(w.root, planDir, "RUN.tsv")
	b, _ := os.ReadFile(tsv)
	writeFile(t, tsv, "# purge: keep\n"+string(b))
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	if w.purge.planCalls != 0 || w.purge.afterCalls != 1 || !w.has(core.EvPurgeDone) {
		t.Errorf("plan keep: PlanDocs %d, AfterRun %d, %v", w.purge.planCalls, w.purge.afterCalls, w.types())
	}

	w2 := newWorld(t, "1.1")
	w2.tune = func(d *Deps) { d.Cfg.Purge.Plan = "keep" }
	if err := w2.wait(w2.start(w2.opts())); err != nil {
		t.Fatal(err)
	}
	if w2.purge.planCalls != 0 || w2.purge.afterCalls != 1 {
		t.Errorf("config keep: PlanDocs %d, AfterRun %d", w2.purge.planCalls, w2.purge.afterCalls)
	}
}

// TestPurgeFailuresAreWarnings: the purge stub's "not implemented", a PlanDocs warning and AfterRun's
// warnings never fail a finished run.
func TestPurgeFailuresAreWarnings(t *testing.T) {
	w := newWorld(t, "1.1")
	w.purge.planErr = core.ErrNotImplemented
	w.purge.afterErr = fmt.Errorf("disk full")
	w.purge.res = purge.Result{Warnings: []string{"branch wt/tp/1.1 is not merged"}}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	ws := strings.Join(warnings(w.events()), "\n")
	if !strings.Contains(ws, "not implemented") || !strings.Contains(ws, "disk full") || !strings.Contains(ws, "not merged") {
		t.Errorf("warnings %s", ws)
	}
	var d core.PurgeDoneData
	ev := w.events()
	_ = ev[index(ev, core.EvPurgeDone)].Decode(&d)
	if len(d.Warnings) != 3 || d.PlanCommit != "" {
		t.Errorf("purge.done %+v", d)
	}
	if st, _ := w.store.only(t).State(); st.Status != core.RunFinished {
		t.Errorf("status %s", st.Status)
	}

	w2 := newWorld(t, "1.1")
	w2.purge.warn = "the plan folder has uncommitted changes; it stays"
	if err := w2.wait(w2.start(w2.opts())); err != nil {
		t.Fatal(err)
	}
	if ws := strings.Join(warnings(w2.events()), "\n"); !strings.Contains(ws, "uncommitted changes") {
		t.Errorf("warnings %s", ws)
	}

	// The real stub: the run still finishes, with a warning.
	w3 := newWorld(t, "1.1")
	w3.tune = func(d *Deps) { d.Purge = nil }
	if err := w3.wait(w3.start(w3.opts())); err != nil {
		t.Fatal(err)
	}
	if !w3.has(core.EvPurgeDone) {
		t.Errorf("no purge.done: %v", w3.types())
	}
}

// TestUnfinishedRunRefused: a second run over an unfinished run is refused with exit 2, its supervisor alive
// or not; --replace starts it with a warning.
func TestUnfinishedRunRefused(t *testing.T) {
	for _, live := range []bool{false, true} {
		w := newWorld(t, "1.1")
		r := w.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "x", Prefix: prefix, PID: 77}),
			core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunStopped, Reason: "x"}))
		if live {
			r = w.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "y", Prefix: prefix, PID: 77}))
			alive = func(pid int, at time.Time) bool { return pid == 77 }
		}
		w.store.active[prefix] = r.ID()
		_, err := Run(context.Background(), w.deps(), w.opts())
		if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "wavego resume") || !strings.Contains(err.Error(), "--replace") {
			t.Errorf("alive %v: %v", live, err)
		}
		if n := len(w.store.runs); n != map[bool]int{false: 1, true: 2}[live] {
			t.Errorf("alive %v: a refused run was created (%d runs)", live, n)
		}
		if _, err := Start(w.deps(), w.opts()); core.ExitCode(err) != 2 {
			t.Errorf("alive %v: Start (wave_start) was not refused: %v", live, err)
		}
	}

	w := newWorld(t, "1.1")
	r := w.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "x", Prefix: prefix, PID: 77}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunStopped, Reason: "x"}))
	w.store.active[prefix] = r.ID()
	o := w.opts()
	o.Replace = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	newRun := w.store.runs[len(w.store.runs)-1]
	ev, _ := newRun.Events()
	if ws := strings.Join(warnings(ev), "\n"); !strings.Contains(ws, r.ID()) || !strings.Contains(ws, "replace") {
		t.Errorf("warnings %q", ws)
	}

	// A finished run does not stand in the way.
	w2 := newWorld(t, "1.1")
	r2 := w2.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "x", Prefix: prefix, PID: 77}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished}))
	w2.store.active[prefix] = r2.ID()
	if _, err := Run(context.Background(), w2.deps(), w2.opts()); err != nil {
		t.Errorf("after a finished run: %v", err)
	}
}

// TestMCPSetting: the plan's "# mcp:", else run.mcp; "none" starts sessions without the user's MCP servers.
func TestMCPSetting(t *testing.T) {
	cases := []struct {
		plan, cfg string
		strict    bool
	}{
		{"", "none", true}, {"", "inherit", false}, {"inherit", "none", false}, {"none", "inherit", true},
	}
	for _, c := range cases {
		w := newWorld(t, "1.1")
		if c.plan != "" {
			tsv := filepath.Join(w.root, planDir, "RUN.tsv")
			b, _ := os.ReadFile(tsv)
			writeFile(t, tsv, "# mcp: "+c.plan+"\n"+string(b))
		}
		w.tune = func(d *Deps) { d.Cfg.Run.MCP = c.cfg }
		if err := w.wait(w.start(w.opts())); err != nil {
			t.Fatal(err)
		}
		w.launc.mu.Lock()
		specs := append([]core.SessionSpec{}, w.launc.specs...)
		w.launc.mu.Unlock()
		if len(specs) != 2 {
			t.Fatalf("%d sessions", len(specs))
		}
		for _, s := range specs {
			if s.StrictMCP != c.strict {
				t.Errorf("plan %q config %q: %s StrictMCP %v", c.plan, c.cfg, s.Name, s.StrictMCP)
			}
		}
	}
}

// TestBriefWarning: a brief above run.brief_warn gives one warning naming the package and its biggest part.
func TestBriefWarning(t *testing.T) {
	old := briefSize
	t.Cleanup(func() { briefSize = old })
	briefSize = func(out brief.Output) (int, string) { return len(out.Brief), "interfaces" }
	w := newWorld(t, "1.1 1.2")
	w.tune = func(d *Deps) { d.Cfg.Run.BriefWarn = 10 }
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	var got []core.Event
	for _, e := range w.events() {
		if e.Type == core.EvWarning && e.Pkg == "1.1" {
			got = append(got, e)
		}
	}
	if len(got) != 1 {
		t.Fatalf("%d warnings for 1.1: %v", len(got), warnings(w.events()))
	}
	var d core.WarningData
	_ = got[0].Decode(&d)
	if !strings.Contains(d.Text, "1.1") || !strings.Contains(d.Text, `"interfaces"`) {
		t.Errorf("warning %q", d.Text)
	}

	w2 := newWorld(t, "1.1")
	if err := w2.wait(w2.start(w2.opts())); err != nil {
		t.Fatal(err)
	}
	if ws := warnings(w2.events()); len(ws) != 0 {
		t.Errorf("a brief under the limit warned: %v", ws)
	}
}

// TestDryRunStrictMCP: the dry run prints the command line the session gets, --strict-mcp-config included.
func TestDryRunStrictMCP(t *testing.T) {
	for _, c := range []struct {
		cfg    string
		strict bool
	}{{"none", true}, {"inherit", false}} {
		w := newWorld(t, "1.1")
		w.tune = func(d *Deps) { d.Cfg.Run.MCP = c.cfg }
		o := w.opts()
		o.DryRun = true
		if _, err := Run(context.Background(), w.deps(), o); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(w.out.String(), session.StrictMCPFlag); got != c.strict {
			t.Errorf("run.mcp %q: dry run shows %s = %v:\n%s", c.cfg, session.StrictMCPFlag, got, w.out.String())
		}
	}
}
