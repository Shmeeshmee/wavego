package web

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// v220Pkg is one package of a seeded v2.20 run: its budget, turns, wrap-up, usage and inlined use.
type v220Pkg struct {
	id            core.PackageID
	budget, turns int
	source        string
	wrapUp        bool
	usage         core.Usage
	used, unused  []string
	running       bool // no session.exited nor pkg.finalized yet
	brief         string
}

// v220Seed writes one run of repo with the packages in batch 1, its briefs in the run folder, and gives its id.
func v220Seed(t *testing.T, st *store.Store, clk *core.FakeClock, repo string, pkgs []v220Pkg) string {
	t.Helper()
	project := storetest.ProjectA
	if repo == storetest.RepoB {
		project = storetest.ProjectB
	}
	r, err := st.CreateRun(core.RunMeta{Repo: repo, PlanDir: "docs/demo", Prefix: "demo", Feature: "feat/demo"})
	if err != nil {
		t.Fatal(err)
	}
	emit := func(typ string, pkg core.PackageID, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = 1, pkg
		if typ == core.EvRunStarted || typ == core.EvRunFinished {
			e.Batch = 0
		}
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Second)
	}
	var ids []core.PackageID
	for _, p := range pkgs {
		ids = append(ids, p.id)
	}
	emit(core.EvRunStarted, "", core.RunStartedData{ID: r.ID(), Project: project, Repo: repo, Plan: "docs/demo",
		Prefix: "demo", Feature: "feat/demo", Max: 2, Batches: [][]core.PackageID{ids}})
	emit(core.EvBatchStarted, "", core.BatchStartedData{Packages: ids, BaseHead: "0000"})
	running := false
	for _, p := range pkgs {
		emit(core.EvPkgQueued, p.id, core.PkgQueuedData{Lease: "l-" + string(p.id), Estimate: 1, TurnBudget: p.budget,
			TurnBudgetSource: p.source})
		emit(core.EvSessionStarted, p.id, core.SessionStartedData{Kind: "package", Model: storetest.Model, SessionID: "s-" + string(p.id)})
		if p.brief != "" {
			write(t, filepath.Join(r.Dir(), "packages", string(p.id), "brief.md"), p.brief)
		}
	}
	for _, p := range pkgs {
		if p.running {
			running = true
			continue
		}
		if p.wrapUp {
			emit(core.EvPkgWrapUp, p.id, core.PkgWrapUpData{Turns: p.turns, Budget: p.budget})
		}
		emit(core.EvSessionExited, p.id, core.SessionExitedData{DurationMS: 1000, Turns: p.turns, Usage: p.usage})
		emit(core.EvPkgFinalized, p.id, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111",
			InlinedUsed: p.used, InlinedUnused: p.unused})
	}
	if !running {
		emit(core.EvRunFinished, "", core.RunFinishedData{Status: core.RunFinished})
	}
	return r.ID()
}

// v220Brief is a brief that inlines internal/x.go (1024 bytes) and docs/SPEC.md (2048 bytes, a fence inside).
func v220Brief() string {
	goText := strings.Repeat("// line of go code\n", 1024/19) // 53 lines of 19 bytes = 1007
	goText += strings.Repeat("x", 1024-len(goText)-1) + "\n"
	md := "# A spec\n\n```\nnested fence\n```\n"
	md += strings.Repeat("y", 2048-len(md)-1) + "\n"
	return "# Brief: package 1.1\n\nThese are in this brief. Do not read them again: `internal/x.go`, `docs/SPEC.md`.\n" +
		"\n## `internal/x.go`\n\n```go\n" + goText + "```\n" +
		"\n## `docs/SPEC.md` (B3, U1)\n\n````markdown\n" + md + "````\n" +
		"\n# Interfaces\n\nnothing\n"
}

func v220Server(t *testing.T) (*Server, *store.Store, *core.FakeClock) {
	t.Helper()
	home := t.TempDir()
	clk := core.NewFakeClock(storetest.Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(Options{Store: st, Token: testToken, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	return s, st, clk
}

func v220RunA() []v220Pkg {
	return []v220Pkg{
		{id: "1.1", budget: 40, source: "estimate", turns: 63, wrapUp: true,
			usage: core.Usage{Input: 100, CacheRead: 300, CacheWrite: 100, CostUSD: 1},
			used:  []string{"internal/a.go"}, unused: []string{"internal/x.go", "docs/SPEC.md"}, brief: v220Brief()},
		{id: "1.2", budget: 30, source: "column", turns: 10,
			usage: core.Usage{Input: 100, CacheRead: 300, CacheWrite: 100, CostUSD: 1},
			used:  []string{"internal/a.go"}, unused: []string{}},
	}
}

// TestRunPageBudgetCacheUnused: the run page shows turns against budget per package, red past budget times
// margin and marked wrapped up; the batch's cache share from known usage; the run's unused inlined KB.
func TestRunPageBudgetCacheUnused(t *testing.T) {
	s, st, clk := v220Server(t)
	id := v220Seed(t, st, clk, storetest.RepoA, v220RunA())

	var p RunPage
	apiGet(t, s, "/api/runs/"+id, &p)
	if len(p.Batches) != 1 || len(p.Batches[0].Packages) != 2 {
		t.Fatalf("batches %+v", p.Batches)
	}
	rows := map[string]PkgRow{}
	for _, r := range p.Batches[0].Packages {
		rows[r.ID] = r
	}
	if r := rows["1.1"]; r.Turns != 63 || r.TurnBudget != 40 || !r.OverBudget || !r.WrappedUp {
		t.Fatalf("1.1 %+v", r)
	}
	if r := rows["1.2"]; r.Turns != 10 || r.TurnBudget != 30 || r.OverBudget || r.WrappedUp {
		t.Fatalf("1.2 %+v", r)
	}
	// (300+300) / (200 + 600 + 200)
	if got := p.Batches[0].CacheShare; got != "60.0%" {
		t.Fatalf("cache share %q, want 60.0%%", got)
	}
	if !p.UnusedKnown || p.UnusedInlined != 3072 || p.UnusedInlinedFiles != 2 {
		t.Fatalf("unused %d bytes in %d files (known %v), want 3072 in 2", p.UnusedInlined, p.UnusedInlinedFiles, p.UnusedKnown)
	}

	body := html.UnescapeString(getOK(t, s, "/runs/"+id))
	for _, want := range []string{
		`<span class="turns error" title="past the budget times run.turn_budget_margin">turns 63 / budget 40</span>`,
		`<span class="mark wrapped-up"`, `>wrapped up</span>`,
		`<span class="turns why">turns 10 / budget 30</span>`,
		`cache share 60.0%</span>`,
		`<dt>Inlined and never used</dt><dd class="num">3.0 KB <span class="cap">in 2 files</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("run page lacks %q", want)
		}
	}
	if strings.Count(body, "wrapped up</span>") != 1 {
		t.Errorf("only 1.1 is wrapped up")
	}
}

// TestRunPageTurnsMarginAndRunning: the red mark follows run.turn_budget_margin (0 turns it off), and a running
// package counts its live turns.
func TestRunPageTurnsMarginAndRunning(t *testing.T) {
	s, st, clk := v220Server(t)
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("[run]\nturn_budget_margin = 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := v220Seed(t, st, clk, storetest.RepoA, []v220Pkg{
		{id: "1.1", budget: 10, source: "header", turns: 30},
		{id: "1.2", budget: 10, source: "header", running: true},
	})
	s.prog = func(string) map[core.PackageID]core.Progress {
		return map[core.PackageID]core.Progress{"1.2": {At: clk.Now(), Kind: core.ProgressOutput, Turns: 16}}
	}
	var p RunPage
	apiGet(t, s, "/api/runs/"+id, &p)
	rows := map[string]PkgRow{}
	for _, r := range p.Batches[0].Packages {
		rows[r.ID] = r
	}
	if r := rows["1.1"]; !r.OverBudget {
		t.Fatalf("1.1 at the default margin: %+v", r)
	}
	if r := rows["1.2"]; r.Turns != 16 || !r.OverBudget {
		t.Fatalf("running 1.2: %+v", r)
	}
	if p.UnusedKnown {
		t.Fatalf("no package counted its inlined files")
	}
	s.cfg = cfg
	if m := s.turnMargin(); m != 0 {
		t.Fatalf("margin %v from the config file, want 0", m)
	}
	var off RunPage // a fresh value: omitted fields would keep the first answer's
	apiGet(t, s, "/api/runs/"+id, &off)
	for _, r := range off.Batches[0].Packages {
		if r.OverBudget {
			t.Fatalf("margin 0 marks %s over budget", r.ID)
		}
	}
}

// TestPackagePageBudgetAndUnused: the package page shows the budget, its source and the wrap-up time beside
// Turns, and each inlined file never used with its size in the brief.
func TestPackagePageBudgetAndUnused(t *testing.T) {
	s, st, clk := v220Server(t)
	id := v220Seed(t, st, clk, storetest.RepoA, v220RunA())
	var p PkgPage
	apiGet(t, s, "/api/runs/"+id+"/1.1", &p)
	n := p.Numbers
	if n.TurnBudget != 40 || n.BudgetSource != "estimate" || n.WrapUp == "" || !n.OverBudget || !n.UnusedKnown {
		t.Fatalf("numbers %+v", n)
	}
	if len(n.Unused) != 2 || n.Unused[0].Path != "internal/x.go" || n.Unused[0].Size != 1024 ||
		n.Unused[1].Path != "docs/SPEC.md" || n.Unused[1].Size != 2048 {
		t.Fatalf("unused %+v", n.Unused)
	}
	body := html.UnescapeString(getOK(t, s, "/runs/"+id+"/1.1"))
	for _, want := range []string{
		`<dd class="turns">63 turns</dd>`,
		`<dt>Turn budget</dt><dd class="turn-budget error">40 turns <span class="why">(estimate)</span>`,
		`<dt>Wrapped up</dt><dd class="wrap-up">` + n.WrapUp + `</dd>`,
		`<h3>Inlined and never used <span class="tally">2</span></h3>`,
		`<code>internal/x.go</code> <span class="why">1.0 KB</span>`,
		`<code>docs/SPEC.md</code> <span class="why">2.0 KB</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("package page lacks %q", want)
		}
	}

	// 1.2: within its budget, not wrapped up, every inlined file used
	body = html.UnescapeString(getOK(t, s, "/runs/"+id+"/1.2"))
	for _, want := range []string{`<dd class="turn-budget">30 turns <span class="why">(column)</span>`,
		`<h3>Inlined and never used <span class="tally">0</span></h3>`, "The sessions used every inlined file."} {
		if !strings.Contains(body, want) {
			t.Errorf("1.2 page lacks %q", want)
		}
	}
	if strings.Contains(body, "<dt>Wrapped up</dt>") {
		t.Errorf("1.2 was not wrapped up")
	}
}

// TestOverviewBudgetAndInlined: the Overview's "Turns against budget" chart, "Packages over budget" card and
// "Inlined and never used" table, over every project and filtered to one.
func TestOverviewBudgetAndInlined(t *testing.T) {
	s, st, clk := v220Server(t)
	v220Seed(t, st, clk, storetest.RepoA, v220RunA())
	clk.Advance(time.Hour)
	b := v220Seed(t, st, clk, storetest.RepoB, []v220Pkg{
		{id: "1.1", budget: 20, source: "estimate", turns: 50, usage: core.Usage{Input: 10, CostUSD: 2},
			unused: []string{"internal/x.go"}},
	})
	if _, err := st.Reindex(); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)

	j := apiOK(t, s, "/api/overview?range=all")
	by := map[string]*ovChart{}
	for _, c := range j.Charts {
		by[c.ID] = c
	}
	bc := by["budget"]
	if bc == nil || bc.Empty != "" || len(bc.Labels) != 2 || len(bc.Series) != 2 {
		t.Fatalf("budget chart %+v", bc)
	}
	// the most over first: 50/20 before 63/40; 1.2 of the first run stayed within
	if bc.Labels[0] != "1.1 of "+b || bc.Series[0].Data[0] != 50 || bc.Series[1].Data[0] != 20 ||
		bc.Series[0].Data[1] != 63 || bc.Series[1].Data[1] != 40 || bc.Open[0] != "/runs/"+b+"/1.1" {
		t.Fatalf("budget chart %+v", bc)
	}
	ic := by["inlined"]
	if ic == nil || ic.Empty != "" || len(ic.Labels) != 3 {
		t.Fatalf("inlined %+v", ic)
	}
	if ic.Labels[0] != "alpha: docs/SPEC.md" && ic.Labels[0] != "alpha: internal/x.go" {
		t.Fatalf("inlined labels %v", ic.Labels)
	}
	body := html.UnescapeString(getOK(t, s, "/overview?range=all"))
	card := block(t, body, "card-over-budget")
	for _, want := range []string{"Packages over budget", "2 packages", "66.7% of the 3 packages with a turn budget"} {
		if !strings.Contains(card, want) {
			t.Errorf("card lacks %q: %s", want, card)
		}
	}
	tb := block(t, body, "chart-budget")
	for _, want := range []string{"Turns against budget", "1.1 of " + b, "150.0%", "57.5%", "yes", "no"} {
		if !strings.Contains(tb, want) {
			t.Errorf("budget table lacks %q", want)
		}
	}

	// filtered to the first project: its files only, without the project's name
	j = apiOK(t, s, "/api/overview?range=all&q=project:"+storetest.ProjectA)
	for _, c := range j.Charts {
		by[c.ID] = c
	}
	ic = by["inlined"]
	if ic == nil || len(ic.Labels) != 2 || ic.Labels[0] != "docs/SPEC.md" || ic.Labels[1] != "internal/x.go" ||
		ic.Series[0].Name != "times inlined" || ic.Series[1].Name != "times unused" ||
		ic.Series[0].Data[0] != 1 || ic.Series[1].Data[0] != 1 {
		t.Fatalf("inlined of %s: %+v", storetest.ProjectA, ic)
	}
	if bc := by["budget"]; len(bc.Labels) != 1 || bc.Series[0].Data[0] != 63 {
		t.Fatalf("budget of %s: %+v", storetest.ProjectA, bc)
	}
	body = html.UnescapeString(getOK(t, s, "/overview?range=all&q=project:"+storetest.ProjectA))
	tbl := block(t, body, "chart-inlined")
	for _, want := range []string{"Inlined and never used", "times inlined", "times unused", "docs/SPEC.md", "internal/x.go"} {
		if !strings.Contains(tbl, want) {
			t.Errorf("inlined table lacks %q", want)
		}
	}
	if strings.Contains(tbl, "beta") {
		t.Errorf("the filtered table names the other project")
	}
	if !strings.Contains(block(t, body, "card-over-budget"), "1 package") {
		t.Errorf("filtered card")
	}
}

// apiGet decodes the JSON of path into v.
func apiGet(t *testing.T, s *Server, path string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(getOK(t, s, path)), v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
