package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

const planMD = `# Implementation plan

### 1.1 First package

Build the first thing.

### 1.2 Second package

Build the second thing.
`

// setRunSource writes the plan's source into a run's run.json, as a v1.9 run records it.
func setRunSource(t *testing.T, r core.Run, kind, name string) {
	t.Helper()
	p := filepath.Join(r.Dir(), "run.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	m["plan_kind"], m["plan_name"] = kind, name
	if b, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	write(t, p, string(b))
}

// storedPlanRun is a run of the stored plan demo with its plan/ copied into the run folder and one note carried
// from batch 1.
func storedPlanRun(t *testing.T, f *fixture) core.Run {
	t.Helper()
	r := f.planRun(t, "sp", "demo", nil, []core.PackageID{"1.1", "1.2"},
		ev(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true, Wiring: []string{"1.1: wiring: call Register from main"}}),
		ev(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true, Wiring: []string{"1.1: wiring: call Register from main"}}))
	setRunSource(t, r, core.PlanStore, "demo")
	pd := filepath.Join(r.Dir(), PlanDirName)
	write(t, filepath.Join(pd, "RUN.tsv"), "# prefix: sp\n")
	write(t, filepath.Join(pd, implementationPlan), planMD)
	write(t, filepath.Join(pd, "notes", "1.1.txt"), "a note for 1.1\n")
	write(t, filepath.Join(r.Dir(), "secret.txt"), "OUTSIDE-THE-PLAN\n")
	return r
}

// TestRunPagePlanSection: the run page names the stored plan, lists the files of plan/ with their sizes, links
// each package to its section and shows the carried notes under their batch; each file opens as text.
func TestRunPagePlanSection(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := storedPlanRun(t, f)
	id := r.ID()
	body := f.page(t, "/runs/"+id,
		`<section id="plan"`, "The stored plan demo, kept outside the repository.",
		`href="/runs/`+id+`/plan/RUN.tsv"`, `href="/runs/`+id+`/plan/notes/1.1.txt"`, `href="/runs/`+id+`/plan/IMPLEMENTATION_PLAN.md"`,
		"15 bytes", // the size of notes/1.1.txt
		`href="/runs/`+id+`/plan/IMPLEMENTATION_PLAN.md?section=1.1"`, `href="/runs/`+id+`/plan/IMPLEMENTATION_PLAN.md?section=1.2"`,
		"Notes carried from batch 1", "<li>1.1: wiring: call Register from main</li>")
	if n := strings.Count(body, "<li>1.1: wiring: call Register from main</li>"); n != 1 {
		t.Errorf("the carried note shows %d times; want once", n)
	}

	for name, want := range map[string]string{"RUN.tsv": "# prefix: sp\n", "notes/1.1.txt": "a note for 1.1\n", implementationPlan: planMD} {
		code, ct, got := f.get(t, "/runs/"+id+"/plan/"+name)
		if code != http.StatusOK || ct != "text/plain; charset=utf-8" || got != want {
			t.Errorf("GET plan/%s: %d %s %q", name, code, ct, got)
		}
	}
	code, _, sec := f.get(t, "/runs/"+id+"/plan/IMPLEMENTATION_PLAN.md?section=1.2")
	if code != http.StatusOK || !strings.Contains(sec, "Build the second thing.") || strings.Contains(sec, "first thing") {
		t.Errorf("GET section 1.2: %d %q", code, sec)
	}

	frag := f.page(t, "/runs/"+id+"/plan", "The stored plan demo", "notes/1.1.txt")
	if strings.Contains(frag, "<html") {
		t.Errorf("the plan fragment is a whole page:\n%s", frag)
	}

	var p RunPage
	f.api(t, "/api/runs/"+id, &p)
	if p.PlanView.Kind != core.PlanStore || p.PlanView.Name != "demo" || len(p.PlanView.Files) != 3 {
		t.Errorf("JSON plan view: %+v", p.PlanView)
	}
	if got := p.Batches[0].Carried; len(got) != 1 {
		t.Errorf("JSON carried notes of batch 1: %v", got)
	}
}

func TestPlanSize(t *testing.T) {
	t.Parallel()
	for n, want := range map[int64]string{1: "1 byte", 15: "15 bytes", 1023: "1023 bytes", 2355: "2.3K"} {
		if got := planSize(n); got != want {
			t.Errorf("planSize(%d) = %q, want %q", n, got, want)
		}
	}
}

// TestPlanFileOutsidePlanIs404: a name with "..", an absolute name, a link out of plan/, a missing file and a
// section of an unknown package all answer 404, and never the file outside.
func TestPlanFileOutsidePlanIs404(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := storedPlanRun(t, f)
	id := r.ID()
	if err := os.Symlink(filepath.Join(r.Dir(), "secret.txt"), filepath.Join(r.Dir(), PlanDirName, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.Dir(), filepath.Join(r.Dir(), PlanDirName, "up")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"/runs/" + id + "/plan/../secret.txt",
		"/runs/" + id + "/plan/%2e%2e/secret.txt",
		"/runs/" + id + "/plan/notes/../../secret.txt",
		"/runs/" + id + "/plan/notes/%2E%2E/%2E%2E/secret.txt",
		"/runs/" + id + "/plan/..%2fsecret.txt",
		"/runs/" + id + "/plan//" + filepath.Join(r.Dir(), "secret.txt"),
		"/runs/" + id + "/plan/link.txt",
		"/runs/" + id + "/plan/up/secret.txt",
		"/runs/" + id + "/plan/missing.md",
		"/runs/" + id + "/plan/notes",
		"/runs/" + id + "/plan/",
		"/runs/" + id + "/plan/IMPLEMENTATION_PLAN.md?section=9.9",
		"/runs/" + id + "/plan/RUN.tsv?section=1.1",
		"/runs/no-such-run/plan/RUN.tsv",
	} {
		code, _, body := f.get(t, p)
		if code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", p, code)
		}
		if strings.Contains(body, "OUTSIDE-THE-PLAN") {
			t.Errorf("GET %s answered the file outside plan/", p)
		}
	}
}

// TestRunPageOlderThanPlanCopy: a run from before the plan copy says so in a sentence, names its repository
// folder and links no package to a section.
func TestRunPageOlderThanPlanCopy(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := f.planRun(t, "old", "docs/old", nil, []core.PackageID{"1.1"})
	body := f.page(t, "/runs/"+r.ID(), "The folder docs/old of the repository",
		"This run is older than the copy of the plan in its run folder")
	if strings.Contains(body, "?section=") {
		t.Error("an old run links a package to a plan section")
	}
	f.page(t, "/runs/"+r.ID()+"/plan", "This run is older than the copy of the plan")
}

// TestPlanPagesWriteNothingIntoTheCheckout: reading a stored plan's run on the page writes nothing into the
// repository the run belongs to.
func TestPlanPagesWriteNothingIntoTheCheckout(t *testing.T) {
	t.Parallel()
	f := setup(t)
	repo := t.TempDir()
	r, err := f.st.CreateRun(core.RunMeta{Repo: repo, Prefix: "co", Feature: "feat/co", PlanKind: core.PlanStore, PlanName: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Emit(ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Repo: repo, Plan: "demo", Prefix: "co"})); err != nil {
		t.Fatal(err)
	}
	setRunSource(t, r, core.PlanStore, "demo")
	write(t, filepath.Join(r.Dir(), PlanDirName, implementationPlan), planMD)
	for _, p := range []string{"/runs/" + r.ID(), "/runs/" + r.ID() + "/plan", "/runs/" + r.ID() + "/plan/" + implementationPlan, "/"} {
		if code, _, _ := f.get(t, p); code != http.StatusOK {
			t.Errorf("GET %s: %d", p, code)
		}
	}
	ents, err := os.ReadDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Errorf("the checkout gained %d entries", len(ents))
	}
}

// fakePlans is a plan store for the queue page.
type fakePlans map[string][]planstore.Info

func (p fakePlans) List(project string) ([]planstore.Info, error) { return p[project], nil }

// plansServer is a server over the fixture's store with the given plan store.
func plansServer(t *testing.T, f *fixture, plans planLister) *httptest.Server {
	t.Helper()
	s, err := New(Options{Store: f.st, Clock: f.clk})
	if err != nil {
		t.Fatal(err)
	}
	s.plans = plans
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return srv
}

// TestQueuePageStoredPlans: the queue page lists the stored plans per project with their packages, last run and
// its status and when they were put; a sentence when there are none; no section without a plan store.
func TestQueuePageStoredPlans(t *testing.T) {
	t.Parallel()
	f := setup(t)
	r := storedPlanRun(t, f)
	put := storetest.Start.Add(48 * time.Hour)
	f.srv = plansServer(t, f, fakePlans{storetest.ProjectA: {
		{Project: storetest.ProjectA, Name: "demo", Packages: 2, PutAt: put},
		{Project: storetest.ProjectA, Name: "later", Packages: 5, PutAt: put},
	}})
	body := f.page(t, "/", `<section id="stored-plans">`, "Stored plans", storetest.ProjectA,
		`<span class="heading-title">demo</span>`, `<span class="heading-title">later</span>`, `<a href="/runs/`+r.ID()+`" title="`+r.ID()+`">`, "never run",
		fmtTimeIn(put, time.Local))
	if strings.Contains(body, "There are no stored plans") {
		t.Error("the empty sentence shows beside stored plans")
	}
	var p QueuePage
	f.api(t, "/api/queue", &p)
	if len(p.StoredPlans) != 1 || len(p.StoredPlans[0].Plans) != 2 {
		t.Fatalf("JSON stored plans: %+v", p.StoredPlans)
	}
	demo := p.StoredPlans[0].Plans[0]
	if demo.Name != "demo" || demo.Packages != 2 || demo.LastRun != r.ID() || demo.LastStatus == "" {
		t.Errorf("JSON demo: %+v", demo)
	}
	if later := p.StoredPlans[0].Plans[1]; later.LastRun != "" {
		t.Errorf("JSON later: %+v", later)
	}

	f.srv = plansServer(t, f, fakePlans{})
	f.page(t, "/", "There are no stored plans")

	f.srv = plansServer(t, f, nil)
	if body := f.page(t, "/"); strings.Contains(body, "stored-plans") {
		t.Error("a page without a plan store shows the stored plans section")
	}
}
