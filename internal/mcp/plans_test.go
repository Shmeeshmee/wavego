package mcp

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// memSource is a stored plan held in memory.
type memSource struct {
	name  string
	files map[string][]byte
}

func (m memSource) Kind() string { return core.PlanStore }
func (m memSource) Name() string { return m.name }
func (m memSource) Path() string { return "/nonexistent/plans/" + m.name }
func (m memSource) ReadFile(n string) ([]byte, error) {
	b, ok := m.files[n]
	if !ok {
		return nil, fmt.Errorf("%s: %w", n, fs.ErrNotExist)
	}
	return b, nil
}
func (m memSource) Files() ([]string, error) {
	var out []string
	for n := range m.files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

// fakePlans is a plan store in memory that counts every call.
type fakePlans struct {
	plans map[string]memSource // project/name
	calls int
}

func newFakePlans() *fakePlans { return &fakePlans{plans: map[string]memSource{}} }

func (f *fakePlans) info(project string, src memSource) planstore.Info {
	in := planstore.Info{Project: project, Name: src.name, PutAt: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	names, _ := src.Files()
	for _, n := range names {
		in.Files = append(in.Files, planstore.FileInfo{Name: n, Bytes: int64(len(src.files[n]))})
	}
	if p, err := plan.Load(src); err == nil {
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

func (f *fakePlans) Put(project, name string, files map[string][]byte, check func(core.PlanSource) []planstore.Problem) (planstore.Info, []planstore.Problem, error) {
	f.calls++
	src := memSource{name: name, files: files}
	if p := check(src); len(p) > 0 {
		return planstore.Info{}, p, nil
	}
	f.plans[project+"/"+name] = src
	return f.info(project, src), nil, nil
}

func (f *fakePlans) Get(project, name string) (core.PlanSource, planstore.Info, error) {
	f.calls++
	src, ok := f.plans[project+"/"+name]
	if !ok {
		return nil, planstore.Info{}, planstore.ErrNotFound
	}
	return src, f.info(project, src), nil
}

func (f *fakePlans) List(project string) ([]planstore.Info, error) {
	f.calls++
	var out []planstore.Info
	for k, src := range f.plans {
		if strings.HasPrefix(k, project+"/") {
			out = append(out, f.info(project, src))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakePlans) Remove(project, name string) error {
	f.calls++
	if _, ok := f.plans[project+"/"+name]; !ok {
		return planstore.ErrNotFound
	}
	delete(f.plans, project+"/"+name)
	return nil
}

const storedTSV = "# prefix: sp\n# title: a stored plan\n# model: opus\n# batch: 1.1\n# batch: 1.2\n# package\ttickets\ttitle\n1.1\t-\tone\n1.2\t-\ttwo\n"
const storedImpl = "# Plan\n\n### 1.1 One\n\nDo one.\n\n### 1.2 Two\n\nDo two.\n"

func planFiles() map[string]any {
	return map[string]any{"RUN.tsv": storedTSV, "IMPLEMENTATION_PLAN.md": storedImpl, "SPEC.md": "# Spec\n"}
}

func setupPlans(t *testing.T) (*env, *fakePlans) {
	t.Helper()
	fp := newFakePlans()
	e := setupWith(t, 0, func(d *Deps) {
		d.Plans = fp
		d.Project = func(repo string) (string, error) { return "example-app", nil }
		d.ResolvePlan = func(repo, project, arg string) (core.PlanSource, error) {
			name := strings.TrimPrefix(arg, StorePrefix)
			if src, _, err := fp.Get(project, name); err == nil {
				return src, nil
			}
			return plan.RepoDir(repo, arg), nil
		}
	})
	return e, fp
}

// repoFiles lists every file under the repository, to show a tool wrote nothing there.
func repoFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestPlanPutStoresAndAnswers(t *testing.T) {
	e, fp := setupPlans(t)
	before := repoFiles(t, e.repo)
	out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	if isErr {
		t.Fatal(out)
	}
	var res struct {
		Name     string
		Packages int
		Batches  [][]string
		Warnings []string
		Stored   bool
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if !res.Stored || res.Name != "demo" || res.Packages != 2 || len(res.Batches) != 2 || res.Batches[1][0] != "1.2" {
		t.Fatalf("put: %s", out)
	}
	// Its packages use the plan's own model: no model warning (v2.3 SPEC §4).
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	if src, ok := fp.plans["example-app/demo"]; !ok || string(src.files["RUN.tsv"]) != storedTSV {
		t.Fatalf("not stored: %v", fp.plans)
	}
	if after := repoFiles(t, e.repo); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Fatalf("put wrote into the repository: %v", after)
	}
}

func TestPlanPutTwoErrorsStoresNothing(t *testing.T) {
	e, fp := setupPlans(t)
	files := planFiles()
	files["IMPLEMENTATION_PLAN.md"] = "# Plan\n\nNo sections.\n"
	out, isErr := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": files})
	if isErr {
		t.Fatal(out)
	}
	var res struct {
		Stored   bool
		Problems []struct{ File, Message string }
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.Stored || len(res.Problems) != 2 || !strings.Contains(res.Problems[0].Message, "1.1") ||
		!strings.Contains(res.Problems[1].Message, "1.2") || res.Problems[0].File != "IMPLEMENTATION_PLAN.md" {
		t.Fatalf("problems: %s", out)
	}
	if !strings.Contains(out, `"stored":false`) || len(fp.plans) != 0 {
		t.Fatalf("stored although wrong: %s %v", out, fp.plans)
	}
	// A file name outside the plan is a problem too, and nothing is stored.
	files = planFiles()
	files["../escape.md"] = "x"
	out, _ = e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": files})
	if !strings.Contains(out, `"stored":false`) || !strings.Contains(out, "escape.md") || len(fp.plans) != 0 {
		t.Fatalf("outside name: %s", out)
	}
}

func TestPlanGet(t *testing.T) {
	e, _ := setupPlans(t)
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	out, isErr := e.call(ToolPlan, map[string]any{"action": "get", "repo": e.repo, "name": "demo"})
	if isErr || !strings.Contains(out, `{"name":"RUN.tsv","bytes":`+fmt.Sprint(len(storedTSV))+`}`) ||
		!strings.Contains(out, `"SPEC.md"`) {
		t.Fatalf("list files: %s", out)
	}
	out, isErr = e.call(ToolPlan, map[string]any{"action": "get", "repo": e.repo, "name": "demo", "file": "SPEC.md"})
	if isErr || out != `{"file":"SPEC.md","name":"demo","text":"# Spec\n"}` {
		t.Fatalf("one file: %s", out)
	}
	for _, f := range []string{"../RUN.tsv", "/etc/passwd", "docs/../../x", "NOPE.md"} {
		if out, isErr := e.call(ToolPlan, map[string]any{"action": "get", "repo": e.repo, "name": "demo", "file": f}); !isErr {
			t.Errorf("file %s not refused: %s", f, out)
		}
	}
	if out, isErr := e.call(ToolPlan, map[string]any{"action": "get", "repo": e.repo, "name": "other"}); !isErr ||
		!strings.Contains(out, "no stored plan other") {
		t.Fatalf("missing plan: %s", out)
	}
}

func TestPlanListAndRemove(t *testing.T) {
	e, fp := setupPlans(t)
	out, _ := e.call(ToolPlan, map[string]any{"action": "list", "repo": e.repo})
	if !strings.Contains(out, `"plans":[]`) || !strings.Contains(out, "no plan is stored") {
		t.Fatalf("empty list: %s", out)
	}
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "busy", "files": planFiles()})
	out, _ = e.call(ToolPlan, map[string]any{"action": "list", "repo": e.repo})
	var res struct {
		Plans []struct {
			Name       string
			Packages   int
			PutAt      time.Time `json:"put_at"`
			LastRun    string    `json:"last_run"`
			LastStatus string    `json:"last_status"`
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || len(res.Plans) != 2 || res.Plans[0].Name != "busy" ||
		res.Plans[1].Packages != 2 || res.Plans[1].PutAt.IsZero() {
		t.Fatalf("list: %v %s", err, out)
	}

	// A plan in use (an active run of its prefix) is not removed.
	if err := e.st.SetActive(e.repo, "sp", e.ids[3]); err != nil {
		t.Fatal(err)
	}
	if out, isErr := e.call(ToolPlan, map[string]any{"action": "remove", "repo": e.repo, "name": "busy"}); !isErr ||
		!strings.Contains(out, "refused") || !strings.Contains(out, e.ids[3]) {
		t.Fatalf("in use: %s", out)
	}
	if _, ok := fp.plans["example-app/busy"]; !ok {
		t.Fatal("removed a plan in use")
	}
	if err := e.st.ClearActive(e.repo, "sp"); err != nil {
		t.Fatal(err)
	}
	if out, isErr := e.call(ToolPlan, map[string]any{"action": "remove", "repo": e.repo, "name": "demo"}); isErr ||
		out != `{"removed":true}` {
		t.Fatalf("remove: %s", out)
	}
	if _, ok := fp.plans["example-app/demo"]; ok {
		t.Fatal("not removed")
	}
}

func TestPlanPutSaysActiveRunKeepsItsVersion(t *testing.T) {
	e, _ := setupPlans(t)
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	if err := e.st.SetActive(e.repo, "sp", e.ids[3]); err != nil {
		t.Fatal(err)
	}
	out, _ := e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	if !strings.Contains(out, `"stored":true`) || !strings.Contains(out, "keeps the version it started with") {
		t.Fatalf("put over an active run: %s", out)
	}
}

func TestPlanRefusedOutsideAllowList(t *testing.T) {
	e, fp := setupPlans(t)
	for _, action := range []string{"put", "get", "list", "remove"} {
		out, isErr := e.call(ToolPlan, map[string]any{"action": action, "repo": storetest.RepoA, "name": "demo",
			"files": planFiles()})
		if !isErr || !strings.Contains(out, "refused") {
			t.Errorf("%s: %s", action, out)
		}
	}
	if fp.calls != 0 {
		t.Fatalf("the store was touched %d time(s) for a repository not allowed", fp.calls)
	}
}

func TestPlanWithoutStore(t *testing.T) {
	e := setup(t, 0)
	out, isErr := e.call(ToolPlan, map[string]any{"action": "list", "repo": e.repo})
	if !isErr || !strings.Contains(out, "not available") {
		t.Fatalf("no store: %s", out)
	}
	if out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "store:demo"}); !isErr ||
		!strings.Contains(out, "not available") {
		t.Fatalf("start store: without a store: %s", out)
	}
}

func TestPlanToolSchema(t *testing.T) {
	var def *toolDef
	for i := range toolDefs {
		if toolDefs[i].Name == ToolPlan {
			def = &toolDefs[i]
		}
	}
	if def == nil {
		t.Fatal("wave_plan is not in the tool list")
	}
	var schema struct {
		Type       string
		Required   []string
		Properties map[string]struct {
			Type string
			Enum []string
		}
		AdditionalProperties bool `json:"additionalProperties"`
	}
	if err := json.Unmarshal(def.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if strings.Join(schema.Properties["action"].Enum, ",") != "put,get,list,remove" ||
		strings.Join(schema.Required, ",") != "action,repo" || schema.Properties["files"].Type != "object" ||
		schema.Properties["file"].Type != "string" || schema.Properties["name"].Type != "string" || schema.AdditionalProperties {
		t.Fatalf("schema: %s", def.InputSchema)
	}
	if len(toolDefs) != len(Tools) {
		t.Fatalf("%d tool definitions for %d tools", len(toolDefs), len(Tools))
	}
	for i := range Tools {
		if toolDefs[i].Name != Tools[i] {
			t.Fatalf("tool %d is %s, want %s", i, toolDefs[i].Name, Tools[i])
		}
	}
}

func TestStartStoredPlan(t *testing.T) {
	e, _ := setupPlans(t)
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	e.runner.On("/bin/wavego run", core.Response{Stdout: "started sp-20261207-101500 in the background\n"})
	out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "demo"})
	if isErr {
		t.Fatal(out)
	}
	if got := e.runner.Calls()[0].Line(); got != "/bin/wavego run store:demo --all --detach" {
		t.Fatalf("ran %q", got)
	}
	if !strings.Contains(out, `"run":"sp-20261207-101500"`) || !strings.Contains(out, `"plan":"demo"`) {
		t.Fatalf("answer: %s", out)
	}
	// store:<name> forces the store; an unknown name is not a folder either.
	e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "store:demo"})
	if got := e.runner.Calls()[1].Line(); got != "/bin/wavego run store:demo --all --detach" {
		t.Fatalf("ran %q", got)
	}
	if out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "nothing"}); !isErr ||
		!strings.Contains(out, "no RUN.tsv") {
		t.Fatalf("unknown: %s", out)
	}
	// A folder plan starts as before.
	e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1"})
	if got := e.runner.Calls()[2].Line(); got != "/bin/wavego run docs/p1 --all --detach" {
		t.Fatalf("folder ran %q", got)
	}
}

func TestProjectsMarksStoredPlans(t *testing.T) {
	e, _ := setupPlans(t)
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	out, isErr := e.call(ToolProjects, map[string]any{"repo": e.repo})
	if isErr {
		t.Fatal(out)
	}
	var res []struct {
		Plans []struct {
			Dir, Prefix string
			Packages    int
			Stored      bool
		}
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || len(res) != 1 || len(res[0].Plans) != 2 {
		t.Fatalf("%v %s", err, out)
	}
	folder, stored := res[0].Plans[0], res[0].Plans[1]
	if folder.Dir != "docs/p1" || folder.Stored || stored.Dir != "demo" || !stored.Stored || stored.Prefix != "sp" ||
		stored.Packages != 2 {
		t.Fatalf("plans: %s", out)
	}
	if strings.Count(out, `"stored"`) != 1 {
		t.Fatalf("a folder plan is marked: %s", out)
	}
	if _, err := os.Stat(filepath.Join(e.repo, "demo")); err == nil {
		t.Fatal("a stored plan was written into the repository")
	}
}

// ./<name> is the folder of that name even when a stored plan shares it: start keeps the ./ for run.
func TestStartDotSlashIsTheFolder(t *testing.T) {
	e, _ := setupPlans(t)
	e.call(ToolPlan, map[string]any{"action": "put", "repo": e.repo, "name": "demo", "files": planFiles()})
	if err := os.MkdirAll(filepath.Join(e.repo, "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.repo, "demo", "RUN.tsv"), []byte(storedTSV), 0o644); err != nil {
		t.Fatal(err)
	}
	e.runner.On("/bin/wavego run", core.Response{Stdout: "started sp-20261207-101500 in the background\n"})
	out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "./demo"})
	if isErr {
		t.Fatal(out)
	}
	if got := e.runner.Calls()[0].Line(); got != "/bin/wavego run ./demo --all --detach" {
		t.Fatalf("ran %q", got)
	}
}
