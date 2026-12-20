package sched

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// fakeGit answers the git commands of prepare.DoWith on top of a fakeRepo and records every one.
type fakeGit struct {
	mu    sync.Mutex
	repo  *fakeRepo
	calls []string
}

func (g *fakeGit) Run(_ context.Context, _ string, name string, args ...string) (string, string, int, error) {
	g.mu.Lock()
	g.calls = append(g.calls, name+" "+strings.Join(args, " "))
	g.mu.Unlock()
	if name != "git" || len(args) == 0 {
		return "", "", 0, nil
	}
	r := g.repo
	r.mu.Lock()
	defer r.mu.Unlock()
	switch args[0] {
	case "rev-parse":
		ref := args[len(args)-1]
		if ref == "HEAD^{commit}" {
			return r.head + "\n", "", 0, nil
		}
		if b, ok := strings.CutPrefix(strings.TrimSuffix(ref, "^{commit}"), "refs/heads/"); ok && (b == r.branch || r.branches[b]) {
			return r.head + "\n", "", 0, nil
		}
		return "", "", 1, nil
	case "rev-list":
		return "0\n", "", 0, nil
	case "switch":
		if r.branches == nil {
			r.branches = map[string]bool{}
		}
		r.branches[r.branch] = true
		r.branch = args[len(args)-1]
		r.switched = append(r.switched, r.branch)
	}
	return "", "", 0, nil
}

// mutating returns the recorded git commands that would change a checkout beyond making and switching a branch.
func (g *fakeGit) mutating() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, c := range g.calls {
		f := strings.Fields(c)
		if len(f) < 2 {
			continue
		}
		switch f[1] {
		case "rev-parse", "rev-list", "switch", "branch":
		default:
			out = append(out, c)
		}
	}
	return out
}

func (g *fakeGit) has(cmd string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if c == cmd {
			return true
		}
	}
	return false
}

// metaStore writes run.json's options as the real store does, so a resume reads them back.
type metaStore struct{ *fakeStore }

func (s metaStore) CreateRun(m core.RunMeta) (core.Run, error) {
	run, err := s.fakeStore.CreateRun(m)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(map[string]any{"options": m.Options})
	return run, os.WriteFile(filepath.Join(run.Dir(), "run.json"), b, 0o644)
}

// storedWorld is a world whose plan is moved out of the repository into a plan store folder: the checkout is
// on main and has no file at all; src is the stored plan "tp-plan".
type storedWorld struct {
	*world
	src      core.PlanSource
	storeDir string
	git      *fakeGit
	moving   *movingRepo       // the repository the runs see: its state becomes the run checkout's once made
	orig     map[string]string // the stored plan's files at the start

	mu     sync.Mutex
	briefs map[core.PackageID]brief.PackageInput
}

func newStoredWorld(t *testing.T, batches ...string) *storedWorld {
	t.Helper()
	w := newWorld(t, batches...)
	storeDir := filepath.Join(filepath.Dir(w.root), "home", "projects", "repo", "plans", "tp-plan")
	if err := os.MkdirAll(filepath.Dir(storeDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(w.root, planDir), storeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(w.root, "docs")); err != nil {
		t.Fatal(err)
	}
	w.repo.branch = "main"
	sw := &storedWorld{world: w, storeDir: storeDir, git: &fakeGit{repo: w.repo},
		src: frozen{PlanSource: plan.Dir(storeDir), name: "tp-plan"}, briefs: map[core.PackageID]brief.PackageInput{}}
	sw.orig = files(t, storeDir)
	sw.moving = &movingRepo{fakeRepo: w.repo}
	w.tune = func(d *Deps) {
		d.Repo = sw.moving
		d.Runner = sw.git
		d.Store = metaStore{w.store}
		d.Plans = func(project, name string) (core.PlanSource, error) {
			if project != "repo" || name != "tp-plan" {
				return nil, errors.New("no such stored plan")
			}
			return sw.src, nil
		}
	}
	// The briefs of a stored plan are 1.2's: until it is merged they are faked, and their input recorded.
	packageBrief = func(in brief.PackageInput) (brief.Output, error) {
		sw.mu.Lock()
		sw.briefs[in.Pkg.ID] = in
		sw.mu.Unlock()
		return brief.Output{Brief: "brief of " + string(in.Pkg.ID), Prompt: "implement " + string(in.Pkg.ID)}, nil
	}
	integrationBrief = func(in brief.IntegrationInput) (string, error) { return "integrate", nil }
	t.Cleanup(func() { packageBrief, integrationBrief = brief.Package, brief.Integration })
	return sw
}

func (sw *storedWorld) opts() Options { return Options{PlanDir: "tp-plan", Source: sw.src, All: true} }

func (sw *storedWorld) brief(id core.PackageID) brief.PackageInput {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.briefs[id]
}

// files returns every regular file under dir, by slash path, with its text.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return out
}

func batchWiring(t *testing.T, events []core.Event) map[int][]string {
	t.Helper()
	out := map[int][]string{}
	for _, e := range events {
		if e.Type != core.EvBatchFinished {
			continue
		}
		var d core.BatchFinishedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		out[e.Batch] = d.Wiring
	}
	return out
}

func TestStoredPlanRun(t *testing.T) {
	sw := newStoredWorld(t, "1.1 1.2", "2.1", "3.1")
	sw.launc.scripts["1.1"] = func(s core.SessionSpec) core.SessionResult {
		// The stored plan changes while the run goes on: the run keeps its copy.
		writeFile(t, filepath.Join(sw.storeDir, "RUN.tsv"), "not a plan any more\n")
		writeFile(t, filepath.Join(sw.storeDir, "IMPLEMENTATION_PLAN.md"), "# changed\n")
		writeReport(s, "STATUS: done\nwiring: cli/run.go calls sched.Run with the new option\n- wiring: none")
		return core.SessionResult{}
	}
	sw.launc.scripts["1.2"] = func(s core.SessionSpec) core.SessionResult {
		writeReport(s, "STATUS: done\n- wiring: register the tool in mcp/server.go")
		return core.SessionResult{}
	}
	sw.launc.scripts["2.1"] = func(s core.SessionSpec) core.SessionResult {
		writeReport(s, "STATUS: done\nWIRING: the page reads plan_kind\nintegration: none")
		return core.SessionResult{}
	}
	if err := sw.wait(sw.start(sw.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	run := sw.store.only(t)
	copyDir := filepath.Join(run.Dir(), "plan")

	// Nothing of the plan in the repository: no file, no add or commit, only the branch made from the plan's
	// base with its run checkout (v2.11 SPEC R1).
	if got := files(t, sw.root); len(got) > 0 {
		t.Errorf("files in the repository: %v", got)
	}
	if m := sw.git.mutating(); len(m) > 0 {
		t.Errorf("git commands beyond the branch: %v", m)
	}
	if got := sw.moving.made(); !reflect.DeepEqual(got, []string{"feat/tp from main"}) || len(sw.repo.switched) > 0 {
		t.Errorf("run checkouts %v, switched %v", got, sw.repo.switched)
	}
	if sw.purge.planCalls != 0 {
		t.Errorf("the plan purge ran %d times for a stored plan", sw.purge.planCalls)
	}

	// The run folder's copy is the plan as it was at the start.
	if got := files(t, copyDir); !reflect.DeepEqual(got, sw.orig) {
		t.Errorf("plan copy %v, want %v", got, sw.orig)
	}

	// Sessions get the copy.
	for _, s := range sw.launc.specs {
		if envOf(s, "WAVEGO_PLAN_DIR") != copyDir {
			t.Errorf("%s: WAVEGO_PLAN_DIR %q", pkgOf(s), envOf(s, "WAVEGO_PLAN_DIR"))
		}
		if s.Kind == core.KindPackage && (len(s.AddDirs) != 2 || s.AddDirs[1] != copyDir) {
			t.Errorf("%s: add dirs %v", pkgOf(s), s.AddDirs)
		}
	}

	// The wiring notes: in the batch.finished events and in the last batch's brief only.
	b1 := []string{"1.1: wiring: cli/run.go calls sched.Run with the new option", "1.2: wiring: register the tool in mcp/server.go"}
	b2 := []string{"2.1: WIRING: the page reads plan_kind"}
	wiring := batchWiring(t, sw.events())
	if !reflect.DeepEqual(wiring[1], b1) || !reflect.DeepEqual(wiring[2], b2) || len(wiring[3]) != 0 {
		t.Errorf("batch.finished wiring %v", wiring)
	}
	if got := sw.brief("3.1").Carried; !reflect.DeepEqual(got, append(append([]string{}, b1...), b2...)) {
		t.Errorf("carried into 3.1: %q", got)
	}
	for _, id := range []core.PackageID{"1.1", "1.2", "2.1"} {
		if c := sw.brief(id).Carried; len(c) != 0 {
			t.Errorf("carried into %s: %q", id, c)
		}
	}
	in := sw.brief("3.1")
	if !in.NoProgress || in.PlanDir != copyDir || in.Source.Kind() != core.PlanStore || in.Source.Path() != copyDir ||
		in.Plan.Dir != "tp-plan" {
		t.Errorf("brief input: no progress %t, plan dir %q, source %s %s, plan %q", in.NoProgress, in.PlanDir,
			in.Source.Kind(), in.Source.Path(), in.Plan.Dir)
	}
	if st, _ := run.State(); len(st.Carried) != 3 {
		t.Errorf("state carried %q", st.Carried)
	}
	if !strings.Contains(sw.out.String(), "prepare: created feat/tp from main; the plan is kept outside the repository") {
		t.Errorf("output:\n%s", sw.out.String())
	}
}

func TestStoredPlanOneBatchCarriesNothing(t *testing.T) {
	sw := newStoredWorld(t, "1.1 1.2")
	sw.launc.scripts["1.1"] = func(s core.SessionSpec) core.SessionResult {
		writeReport(s, "STATUS: done\nwiring: something for later")
		return core.SessionResult{}
	}
	if err := sw.wait(sw.start(sw.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	for _, id := range []core.PackageID{"1.1", "1.2"} {
		if c := sw.brief(id).Carried; len(c) != 0 {
			t.Errorf("carried into %s: %q", id, c)
		}
	}
	if w := batchWiring(t, sw.events())[1]; !reflect.DeepEqual(w, []string{"1.1: wiring: something for later"}) {
		t.Errorf("wiring %q", w)
	}
}

func TestStoredPlanOnItsBranch(t *testing.T) {
	sw := newStoredWorld(t, "1.1")
	sw.repo.branch = feature
	if err := sw.wait(sw.start(sw.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	if len(sw.repo.switched) > 0 || len(sw.git.mutating()) > 0 {
		t.Errorf("switched %v, git %v", sw.repo.switched, sw.git.calls)
	}
}

func TestRepoPlanCopiedAndPurged(t *testing.T) {
	w := newWorld(t, "1.1")
	orig := files(t, filepath.Join(w.root, planDir))
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	run := w.store.only(t)
	if got := files(t, filepath.Join(run.Dir(), "plan")); !reflect.DeepEqual(got, orig) {
		t.Errorf("plan copy %v, want %v", got, orig)
	}
	if w.purge.planCalls != 1 {
		t.Errorf("the plan purge ran %d times for a repository plan", w.purge.planCalls)
	}
	spec := w.launc.specs[0]
	if envOf(spec, "WAVEGO_PLAN_DIR") != filepath.Join(run.Dir(), "plan") || len(spec.AddDirs) != 1 {
		t.Errorf("spec %+v", spec)
	}
}

func TestStoredPlanDryRun(t *testing.T) {
	sw := newStoredWorld(t, "1.1")
	o := sw.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), sw.deps(), o); err != nil {
		t.Fatal(err)
	}
	out := sw.out.String()
	for _, want := range []string{"plan: the stored plan tp-plan, in " + sw.storeDir,
		"prepare (dry run): created feat/tp from main; the plan is kept outside the repository",
		"feature branch feat/tp"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if sw.repo.branch != "main" || len(sw.git.mutating()) > 0 || sw.git.has("git switch --quiet --create feat/tp") ||
		len(sw.store.runs) > 0 {
		t.Errorf("the dry run changed something: branch %s, git %v", sw.repo.branch, sw.git.calls)
	}

	w := newWorld(t, "1.1")
	o = w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	if want := "plan: the repository folder docs/tp (" + filepath.Join(w.root, planDir) + ")"; !strings.Contains(w.out.String(), want) {
		t.Errorf("no %q in:\n%s", want, w.out.String())
	}
}

func TestStoredPlanReload(t *testing.T) {
	sw := newStoredWorld(t, "1.1", "2.1")
	sw.launc.scripts["2.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1} }
	if err := sw.wait(sw.start(sw.opts())); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	run := sw.store.only(t)
	copyDir := filepath.Join(run.Dir(), "plan")
	changed := strings.Replace(sw.orig["IMPLEMENTATION_PLAN.md"], "### 2.1 Package 2.1\n\nDo it.", "### 2.1 Package 2.1\n\nDo it again.", 1)
	writeFile(t, filepath.Join(sw.storeDir, "IMPLEMENTATION_PLAN.md"), changed)
	delete(sw.launc.scripts, "2.1")

	// A dry resume without --reload-plan keeps the copy.
	if err := Resume(context.Background(), sw.deps(), run.ID(), Options{DryRun: true}); err != nil {
		t.Fatalf("dry resume: %v", err)
	}
	if got := files(t, copyDir); !reflect.DeepEqual(got, sw.orig) {
		t.Errorf("the copy changed without --reload-plan: %v", got)
	}

	if err := Resume(context.Background(), sw.deps(), run.ID(), Options{ReloadPlan: true}); err != nil {
		t.Fatalf("resume: %v\n%s", err, sw.out.String())
	}
	if got := files(t, copyDir)["IMPLEMENTATION_PLAN.md"]; got != changed {
		t.Errorf("the copy after --reload-plan:\n%s", got)
	}
	if got := sw.launc.startedOrder(); got != "1.1 batch-1 2.1 2.1 batch-2" {
		t.Errorf("sessions %q", got)
	}
	if in := sw.brief("2.1"); in.Source.Path() != copyDir {
		t.Errorf("2.1 read its plan from %s", in.Source.Path())
	}
	if !strings.Contains(sw.out.String(), "the stored plan tp-plan is taken again") {
		t.Errorf("output:\n%s", sw.out.String())
	}
	if len(sw.git.mutating()) > 0 || len(files(t, sw.root)) > 0 {
		t.Errorf("the resume touched the repository: %v", sw.git.calls)
	}
}

func TestStoredPlanSupervisedReadsCopy(t *testing.T) {
	sw := newStoredWorld(t, "1.1")
	id, err := Start(sw.deps(), sw.opts())
	if err != nil {
		t.Fatal(err)
	}
	// The detached process has no Source: it reads the run folder's copy, whatever the store holds now.
	if err := os.RemoveAll(sw.storeDir); err != nil {
		t.Fatal(err)
	}
	if err := Supervise(context.Background(), sw.deps(), id); err != nil {
		t.Fatalf("supervise: %v\n%s", err, sw.out.String())
	}
	run := sw.store.only(t)
	if in := sw.brief("1.1"); in.Source == nil || in.Source.Kind() != core.PlanStore || in.Source.Path() != filepath.Join(run.Dir(), "plan") {
		t.Errorf("brief source %+v", in.Source)
	}
	if sw.purge.planCalls != 0 {
		t.Errorf("the plan purge ran for a stored plan")
	}
}

func TestWiringLines(t *testing.T) {
	got := wiringLines("1.3", "STATUS: done\nwiring: a\n  - wiring: b c\n* Wiring: d\nwiring: none\nwiring:\nnot wiring: e\nintegration: f")
	want := []string{"1.3: wiring: a", "1.3: wiring: b c", "1.3: Wiring: d"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q", got)
	}
}
