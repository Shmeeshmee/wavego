package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/prepare"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// memPlan is a stored plan held in memory.
type memPlan struct {
	name  string
	files map[string][]byte
}

func (m memPlan) Kind() string { return core.PlanStore }
func (m memPlan) Name() string { return m.name }
func (m memPlan) Path() string { return "/nonexistent/plans/" + m.name }
func (m memPlan) ReadFile(n string) ([]byte, error) {
	b, ok := m.files[n]
	if !ok {
		return nil, fmt.Errorf("%s: %w", n, fs.ErrNotExist)
	}
	return b, nil
}
func (m memPlan) Files() ([]string, error) {
	var out []string
	for n := range m.files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// fakeStore is a plan store in memory with the methods of *planstore.Store that the commands use.
type fakeStore struct {
	plans   map[string]memPlan // project/name
	inUse   map[string]bool
	removed []string
	old     []planstore.Info
}

func newFakeStore() *fakeStore {
	return &fakeStore{plans: map[string]memPlan{}, inUse: map[string]bool{}}
}

func (f *fakeStore) info(project string, m memPlan) planstore.Info {
	in := planstore.Info{Project: project, Name: m.name, PutAt: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	names, _ := m.Files()
	for _, n := range names {
		in.Files = append(in.Files, planstore.FileInfo{Name: n, Bytes: int64(len(m.files[n]))})
	}
	if p, err := plan.Load(m); err == nil {
		in.Packages = len(p.Packages)
		for _, b := range p.Batches {
			var ids []string
			for _, id := range b {
				ids = append(ids, string(id))
			}
			in.Batches = append(in.Batches, ids)
		}
	}
	return in
}

func (f *fakeStore) Put(project, name string, files map[string][]byte, check func(core.PlanSource) []planstore.Problem) (planstore.Info, []planstore.Problem, error) {
	m := memPlan{name: name, files: files}
	if p := check(m); len(p) > 0 {
		return planstore.Info{}, p, nil
	}
	f.plans[project+"/"+name] = m
	return f.info(project, m), nil, nil
}

func (f *fakeStore) Get(project, name string) (core.PlanSource, planstore.Info, error) {
	m, ok := f.plans[project+"/"+name]
	if !ok {
		return nil, planstore.Info{}, planstore.ErrNotFound
	}
	return m, f.info(project, m), nil
}

func (f *fakeStore) List(project string) ([]planstore.Info, error) {
	var out []planstore.Info
	for k, m := range f.plans {
		if strings.HasPrefix(k, project+"/") {
			out = append(out, f.info(project, m))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeStore) Remove(project, name string) error {
	k := project + "/" + name
	if f.inUse[k] {
		return planstore.ErrInUse
	}
	if _, ok := f.plans[k]; !ok {
		return planstore.ErrNotFound
	}
	delete(f.plans, k)
	f.removed = append(f.removed, k)
	return nil
}

func (f *fakeStore) Import(project, name, folder string, check func(core.PlanSource) []planstore.Problem) (planstore.Info, []planstore.Problem, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(folder, p)
		b, err := os.ReadFile(p)
		files[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		return planstore.Info{}, nil, err
	}
	return f.Put(project, name, files, check)
}

func (f *fakeStore) Export(project, name, folder string) error {
	m, ok := f.plans[project+"/"+name]
	if !ok {
		return planstore.ErrNotFound
	}
	for n, b := range m.files {
		p := filepath.Join(folder, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeStore) Old(now time.Time, keep time.Duration, lastRun func(project, name string) (time.Time, bool)) []planstore.Info {
	return f.old
}

// repoOnly is a core.Repo of which only Root is used.
type repoOnly struct {
	core.Repo
	root string
}

func (r repoOnly) Root() string { return r.root }

const cliTSV = "# prefix: sp\n# title: a stored plan\n# batch: 1.1\n# batch: 1.2\n# package\ttickets\ttitle\n1.1\t-\tone\n1.2\t-\ttwo\n"
const cliImpl = "# Plan\n\n### 1.1 One\n\nDo one.\n\n### 1.2 Two\n\nDo two.\n"

// writePlan writes a plan folder with a nested file and returns its path.
func writePlan(t *testing.T, dir string) string {
	t.Helper()
	files := map[string]string{"RUN.tsv": cliTSV, "IMPLEMENTATION_PLAN.md": cliImpl, "notes/extra.md": "more\n"}
	for n, s := range files {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestResolvePlan(t *testing.T) {
	root := t.TempDir()
	writePlan(t, filepath.Join(root, "docs", "p1"))
	writePlan(t, filepath.Join(root, "both"))
	fs := newFakeStore()
	fs.plans["example-app/demo"] = memPlan{name: "demo", files: map[string][]byte{"RUN.tsv": []byte(cliTSV)}}
	fs.plans["example-app/both"] = memPlan{name: "both", files: map[string][]byte{"RUN.tsv": []byte(cliTSV)}}
	repo := repoOnly{root: root}

	cases := []struct{ arg, kind, name string }{
		{"docs/p1", core.PlanRepo, "docs/p1"},
		{"docs/p1/", core.PlanRepo, "docs/p1"},
		{filepath.Join(root, "docs", "p1"), core.PlanRepo, "docs/p1"},
		{"demo", core.PlanStore, "demo"},
		{"store:demo", core.PlanStore, "demo"},
		{"store:both", core.PlanStore, "both"},
		{"./both", core.PlanRepo, "both"},
		{"docs/missing", core.PlanRepo, "docs/missing"}, // fails later as it always did
		{"missing", core.PlanRepo, "missing"},
	}
	for _, c := range cases {
		src, err := ResolvePlan(repo, fs, "example-app", c.arg)
		if err != nil || src.Kind() != c.kind || src.Name() != c.name {
			t.Errorf("%s: %v %+v", c.arg, err, src)
		}
	}
	_, err := ResolvePlan(repo, fs, "example-app", "both")
	if err == nil || !strings.Contains(err.Error(), "store:both") || !strings.Contains(err.Error(), "./both") ||
		!strings.Contains(err.Error(), "say which") {
		t.Fatalf("both: %v", err)
	}
	if _, err := ResolvePlan(repo, fs, "example-app", "store:nothing"); err == nil || !strings.Contains(err.Error(), "no stored plan nothing") {
		t.Fatalf("store:nothing: %v", err)
	}
	if _, err := ResolvePlan(repo, fs, "example-app", "store:Bad/Name"); err == nil {
		t.Fatal("a bad name was accepted")
	}
	// Without a store, a folder still resolves.
	if src, err := ResolvePlan(repo, nil, "example-app", "docs/p1"); err != nil || src.Kind() != core.PlanRepo {
		t.Fatalf("no store: %v", err)
	}
}

// fakePlanEnv replaces the plan environment of `wavego plan` with fs and project example-app.
func fakePlanEnv(t *testing.T, fs *fakeStore) {
	t.Helper()
	old := openPlanEnv
	openPlanEnv = func(*cobra.Command) (planEnv, error) { return planEnv{plans: fs, project: "example-app"}, nil }
	t.Cleanup(func() { openPlanEnv = old })
}

func TestPlanCommands(t *testing.T) {
	fs := newFakeStore()
	fakePlanEnv(t, fs)
	folder := writePlan(t, filepath.Join(t.TempDir(), "v1.9"))

	out, errOut, code := run(t, "plan", "list")
	if code != 0 || !strings.Contains(out, "no plan is stored for project example-app") {
		t.Fatalf("empty list: %d %s%s", code, out, errOut)
	}
	out, errOut, code = run(t, "plan", "put", folder)
	if code != 0 || !strings.Contains(out, "stored plan v1.9 of project example-app: 2 package(s) in 2 batch(es)") ||
		!strings.Contains(out, "batch 2: 1.2") {
		t.Fatalf("put: %d %s%s", code, out, errOut)
	}
	if out, _, code = run(t, "plan", "put", folder, "--name", "demo"); code != 0 || !strings.Contains(out, "stored plan demo") {
		t.Fatalf("put --name: %s", out)
	}
	out, _, _ = run(t, "plan", "list")
	if !strings.Contains(out, "demo") || !strings.Contains(out, "v1.9") || !strings.Contains(out, "2 package(s)") ||
		!strings.Contains(out, "never run") {
		t.Fatalf("list: %s", out)
	}
	out, _, code = run(t, "plan", "show", "v1.9")
	if code != 0 || !strings.Contains(out, "notes/extra.md") || !strings.Contains(out, fmt.Sprintf("%d bytes", len(cliTSV))) {
		t.Fatalf("show: %s", out)
	}
	if out, _, code = run(t, "plan", "show", "v1.9", "RUN.tsv"); code != 0 || out != cliTSV {
		t.Fatalf("show file: %q", out)
	}
	if _, errOut, code = run(t, "plan", "show", "v1.9", "../RUN.tsv"); code == 0 || !strings.Contains(errOut, "no file") {
		t.Fatalf("show outside: %d %s", code, errOut)
	}
	if out, _, code = run(t, "plan", "show", "--integrate"); code != 0 || strings.TrimSpace(out) == "" {
		t.Fatalf("show --integrate: %d %q", code, out)
	}

	// put of a folder, then export, gives identical files.
	dest := filepath.Join(t.TempDir(), "out")
	if out, errOut, code = run(t, "plan", "export", "v1.9", dest); code != 0 || !strings.Contains(out, "wrote the stored plan v1.9") {
		t.Fatalf("export: %s%s", out, errOut)
	}
	for _, n := range []string{"RUN.tsv", "IMPLEMENTATION_PLAN.md", "notes/extra.md"} {
		a, _ := os.ReadFile(filepath.Join(folder, n))
		b, err := os.ReadFile(filepath.Join(dest, n))
		if err != nil || !bytes.Equal(a, b) {
			t.Errorf("%s differs after export: %v", n, err)
		}
	}

	fs.inUse["example-app/demo"] = true
	if _, errOut, code = run(t, "plan", "remove", "demo"); code == 0 || !strings.Contains(errOut, "active or waiting run") {
		t.Fatalf("remove in use: %s", errOut)
	}
	if out, _, code = run(t, "plan", "remove", "v1.9"); code != 0 || !strings.Contains(out, "removed the stored plan v1.9") {
		t.Fatalf("remove: %s", out)
	}
	if _, errOut, code = run(t, "plan", "show", "v1.9"); code == 0 || !strings.Contains(errOut, "no stored plan v1.9") {
		t.Fatalf("show after remove: %s", errOut)
	}
}

func TestPlanPutWithProblemsStoresNothing(t *testing.T) {
	fs := newFakeStore()
	fakePlanEnv(t, fs)
	folder := writePlan(t, filepath.Join(t.TempDir(), "bad"))
	if err := os.WriteFile(filepath.Join(folder, "IMPLEMENTATION_PLAN.md"), []byte("# nothing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, code := run(t, "plan", "put", folder)
	if code == 0 || !strings.Contains(out, "2 problem(s)") || !strings.Contains(out, "package 1.1") ||
		!strings.Contains(out, "package 1.2") || len(fs.plans) != 0 {
		t.Fatalf("put of a bad plan: %d %s", code, out)
	}
}

func TestHelpListsPlan(t *testing.T) {
	out, _, code := run(t, "--help")
	if code != 0 || !strings.Contains(out, "\n  plan ") {
		t.Fatalf("help does not list plan:\n%s", out)
	}
}

func TestGCDryRunNamesStoredPlans(t *testing.T) {
	home := t.TempDir()
	storetest.Seed(t, home)
	fs := newFakeStore()
	fs.plans["example-app/old-plan"] = memPlan{name: "old-plan"}
	fs.old = []planstore.Info{{Project: "example-app", Name: "old-plan"}}
	oldPlans, oldNow := gcPlans, gcNow
	gcPlans = func(string) planGC { return fs }
	gcNow = func() time.Time { return storetest.Start }
	t.Cleanup(func() { gcPlans, gcNow = oldPlans, oldNow })

	out, errOut, code := gcRun(t, home, "--dry-run")
	if code != 0 || !strings.Contains(out, "would remove stored plan example-app/old-plan") || len(fs.removed) != 0 {
		t.Fatalf("dry run: %d %s%s", code, out, errOut)
	}
	out, _, code = gcRun(t, home)
	if code != 0 || !strings.Contains(out, "removed stored plan example-app/old-plan") || len(fs.removed) != 1 {
		t.Fatalf("gc: %d %s", code, out)
	}
}

func TestGCStoredPlansLastRun(t *testing.T) {
	home := t.TempDir()
	storetest.Seed(t, home)
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.Runs(core.RunFilter{Project: storetest.ProjectB})
	if err != nil || len(rows) == 0 {
		t.Fatal(err)
	}
	r := rows[0]
	var got time.Time
	var unfinished bool
	fs := &lastRunStore{fn: func(lr func(string, string) (time.Time, bool)) { got, unfinished = lr(r.Project, r.Plan) }}
	if _, err := gcStoredPlans(&bytes.Buffer{}, fs, st, time.Now(), time.Hour, true); err != nil {
		t.Fatal(err)
	}
	if r.Ended.IsZero() != unfinished || (!unfinished && !got.Equal(r.Ended)) {
		t.Fatalf("last run of %s/%s: %v %v, want %v", r.Project, r.Plan, got, unfinished, r.Ended)
	}
}

// lastRunStore calls fn with the lastRun gc passes to Old.
type lastRunStore struct {
	fn func(func(string, string) (time.Time, bool))
}

func (l *lastRunStore) Old(_ time.Time, _ time.Duration, lr func(string, string) (time.Time, bool)) []planstore.Info {
	l.fn(lr)
	return nil
}
func (l *lastRunStore) Remove(string, string) error { return nil }

func TestRunResolvesStoredPlan(t *testing.T) {
	root := t.TempDir()
	writePlan(t, filepath.Join(root, "docs", "p1"))
	fs := newFakeStore()
	fs.plans[filepath.Base(root)+"/demo"] = memPlan{name: "demo", files: map[string][]byte{"RUN.tsv": []byte(cliTSV)}}
	old := openPlanStore
	openPlanStore = func(string) planStore { return fs }
	t.Cleanup(func() { openPlanStore = old })
	d := sched.Deps{Repo: repoOnly{root: root}}

	o := sched.Options{PlanDir: "demo"}
	if err := resolveRun(d, &o); err != nil || o.Source == nil || o.Source.Kind() != core.PlanStore || o.PlanDir != "demo" {
		t.Fatalf("stored: %v %+v", err, o)
	}
	o = sched.Options{PlanDir: "docs/p1"}
	if err := resolveRun(d, &o); err != nil || o.Source != nil || o.PlanDir != "docs/p1" {
		t.Fatalf("folder changed: %v %+v", err, o)
	}

	// --prepare of a stored plan prepares the branch only.
	var full, branchOnly int
	oldDo, oldBranch := prepareDo, prepareBranchOnly
	prepareDo = func(core.Runner, core.Repo, core.Store, string, bool) (prepare.Result, error) {
		full++
		return prepare.Result{Branch: "feat/demo"}, nil
	}
	prepareBranchOnly = func(core.Runner, core.Repo, core.Store, core.PlanSource, bool) (prepare.Result, error) {
		branchOnly++
		return prepare.Result{Branch: "feat/demo"}, nil
	}
	t.Cleanup(func() { prepareDo, prepareBranchOnly = oldDo, oldBranch })
	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	o = sched.Options{PlanDir: "demo", Prepare: true}
	if err := resolveRun(d, &o); err != nil {
		t.Fatal(err)
	}
	if err := prepareRun(cmd, d, o); err != nil || full != 0 || branchOnly != 1 {
		t.Fatalf("prepare of a stored plan: %v full %d branch %d", err, full, branchOnly)
	}
	if err := prepareRun(cmd, d, sched.Options{PlanDir: "docs/p1", Prepare: true}); err != nil || full != 1 {
		t.Fatalf("prepare of a folder: %v full %d", err, full)
	}
	if _, err := os.Stat(filepath.Join(root, "demo")); err == nil {
		t.Fatal("a stored plan was written into the repository")
	}
}

// runsOnly is a run store that only lists runs.
type runsOnly struct {
	core.Store
	rows []core.RunSummary
}

func (r runsOnly) Runs(core.RunFilter) ([]core.RunSummary, error) { return r.rows, nil }

// TestStoredInUse: `wavego plan remove` refuses a stored plan with a running or waiting run (planstore.ErrInUse
// is the caller's to return), and lets one go whose runs ended.
func TestStoredInUse(t *testing.T) {
	runs := runsOnly{rows: []core.RunSummary{
		{ID: "demo-1", Project: "example-app", Plan: "demo", Status: core.RunFinished},
		{ID: "demo-2", Project: "example-app", Plan: "store:demo", Status: core.RunRunning},
		{ID: "other-1", Project: "example-app", Plan: "other", Status: core.RunStopped},
	}}
	if id := storedInUse(runs, "example-app", "demo"); id != "demo-2" {
		t.Errorf("demo: %q, want demo-2", id)
	}
	if id := storedInUse(runs, "example-app", "other"); id != "" {
		t.Errorf("other: %q, want none", id)
	}
	if id := storedInUse(nil, "example-app", "demo"); id != "" {
		t.Errorf("no history: %q", id)
	}
}

func (r runsOnly) OpenRun(id string) (core.Run, error)           { return nil, errors.New("no run " + id) }
func (r runsOnly) Active(string, string) (core.Run, bool, error) { return nil, false, nil }

// TestResumeTargetStoredPlan: `wavego resume <name>` of a stored plan finds its unfinished run; a folder or a
// name that is no stored plan goes to sched.Locate as given.
func TestResumeTargetStoredPlan(t *testing.T) {
	root := t.TempDir()
	writePlan(t, filepath.Join(root, "docs", "p1"))
	fs := newFakeStore()
	fs.plans[filepath.Base(root)+"/demo"] = memPlan{name: "demo", files: map[string][]byte{"RUN.tsv": []byte(cliTSV)}}
	old := openPlanStore
	openPlanStore = func(string) planStore { return fs }
	t.Cleanup(func() { openPlanStore = old })
	runs := runsOnly{rows: []core.RunSummary{
		{ID: "sp-2", Prefix: "sp", Plan: "demo", Status: core.RunStopped},
		{ID: "sp-1", Prefix: "sp", Plan: "demo", Status: core.RunFinished},
	}}
	d := sched.Deps{Repo: repoOnly{root: root}, Store: runs}
	if id, err := resumeTarget(d, "demo"); err != nil || id != "sp-2" {
		t.Errorf("stored: %q %v, want sp-2", id, err)
	}
	for _, arg := range []string{"", "docs/p1", "nothing"} {
		if id, err := resumeTarget(d, arg); err != nil || id != arg {
			t.Errorf("%q: %q %v, want it as given", arg, id, err)
		}
	}
	d.Store = runsOnly{rows: runs.rows[1:]}
	if _, err := resumeTarget(d, "demo"); err == nil || !strings.Contains(err.Error(), "no unfinished run") {
		t.Errorf("all finished: %v", err)
	}
}
