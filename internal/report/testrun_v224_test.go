package report_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// testRunView makes a finished test run of two areas on staging after a deploy: three findings, two filed
// (one a comment on an open issue), both sessions in a memory-capped scope.
func testRunView(t *testing.T) *report.View {
	t.Helper()
	home := t.TempDir()
	clk := core.NewFakeClock(storetest.Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, Prefix: core.TestPrefix, Options: map[string]string{
		"where": "staging", "commit": "abcdef1234567890", "base_url": "https://staging.example.test",
		"areas": "Auth, Billing", "after_deploy": "deploy-20261221-0900"}})
	if err != nil {
		t.Fatal(err)
	}
	emit := func(typ string, batch int, pkg core.PackageID, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = batch, pkg
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Second)
	}
	pkgs := []core.PackageID{"auth", "billing"}
	emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Prefix: core.TestPrefix, Max: 2, Batches: [][]core.PackageID{pkgs}})
	emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: pkgs, BaseHead: "abcdef1234567890"})
	emit(core.EvTestStarted, 1, "", core.TestStartedData{Where: "staging", Commit: "abcdef1234567890", Areas: []string{"Auth", "Billing"}})
	for _, p := range pkgs {
		emit(core.EvSessionStarted, 1, p, core.SessionStartedData{Kind: core.KindTest, Model: storetest.Model,
			Scope: "wavego-" + r.ID() + "-" + string(p) + ".scope", Capped: true, Measured: core.MeasuredCgroup})
	}
	for _, p := range pkgs {
		emit(core.EvSessionExited, 1, p, core.SessionExitedData{DurationMS: 60000, Usage: core.Usage{Input: 100, Output: 10, CostUSD: 0.5}})
	}
	emit(core.EvTestArea, 1, "auth", core.TestAreaData{Area: "Auth", Status: core.VerdictDone, Findings: 2})
	emit(core.EvPkgFinalized, 1, "auth", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "abcdef1234567890"})
	emit(core.EvTestArea, 1, "billing", core.TestAreaData{Area: "Billing", Status: core.VerdictDone, Findings: 1})
	emit(core.EvPkgFinalized, 1, "billing", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "abcdef1234567890"})
	emit(core.EvTestFiled, 1, "auth", core.TestFiledData{Area: "Auth", URL: "https://forge.example.test/issues/7"})
	emit(core.EvTestFiled, 1, "billing", core.TestFiledData{Area: "Billing", URL: "https://forge.example.test/issues/3", Again: true})
	emit(core.EvTestFinished, 1, "", core.TestFinishedData{Findings: 3, Filed: 2})
	emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished, Reason: "2 area(s), 3 finding(s), 2 filed"})
	if err := os.MkdirAll(r.PkgDir("auth"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.PkgDir("auth"), "report.md"), []byte("Auth tested.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	v.Over = true
	return v
}

// TestTestRunReport (v2.24 X3): a test run's report has its own header (where, base URL, commit, areas, what it
// followed) and an Outcome of findings and filed issues; no Plan, feature branch, integration or pull request
// line; its capped sessions count as capped.
func TestTestRunReport(t *testing.T) {
	v := testRunView(t)
	if !v.IsTest() || v.IsLand() {
		t.Fatalf("IsTest %v IsLand %v", v.IsTest(), v.IsLand())
	}
	md := v.Markdown(now)
	for _, want := range []string{
		"- Test on staging at https://staging.example.test\n", "- Commit: abcdef12\n", "- Areas: Auth, Billing\n",
		"- After: deploy deploy-20261221-0900\n",
		"- Areas: Auth done (2 findings), Billing done (1 finding)\n", "- Findings: 3\n", "- Filed issues: 2\n",
		"  - https://forge.example.test/issues/7 (Auth)\n",
		"  - https://forge.example.test/issues/3 (Billing, already open: commented)\n",
		"- Uncapped sessions: 0\n", "| 1 | auth | - | done |", "### auth (batch 1, done)", "Auth tested.",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("the report lacks %q:\n%s", want, md)
		}
	}
	for _, not := range []string{"Plan:", "feature branch", "integration", "Integration", "Pull request", "Resumes:"} {
		if strings.Contains(md, not) {
			t.Errorf("the report has %q:\n%s", not, md)
		}
	}

	var b bytes.Buffer
	if err := v.WriteStatus(&b, now); err != nil {
		t.Fatal(err)
	}
	st := b.String()
	if !strings.Contains(st, "test of abcdef12 on staging https://staging.example.test") || strings.Contains(st, "integration") {
		t.Errorf("status:\n%s", st)
	}

	doc := v.Doc(now)
	if doc.Kind != core.RunKindTest || doc.Test == nil {
		t.Fatalf("doc kind %q test %v", doc.Kind, doc.Test)
	}
	if d := doc.Test; d.Where != "staging" || d.BaseURL != "https://staging.example.test" || d.Commit != "abcdef1234567890" ||
		strings.Join(d.Areas, ",") != "Auth,Billing" || d.After != "deploy deploy-20261221-0900" || d.Findings != 3 ||
		d.Filed != 2 || len(d.Issues) != 2 || len(d.Results) != 2 {
		t.Errorf("doc test %+v", d)
	}
	if _, err := json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
}

// TestTestRunWithoutOptions: an older test run, whose run.json has no options, takes where, the commit and the
// areas from test.started, and counts its findings from test.area while it runs.
func TestTestRunWithoutOptions(t *testing.T) {
	v := report.FromEvents("test-1", "", []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "test-1", Prefix: core.TestPrefix, Batches: [][]core.PackageID{{"a"}}}),
		core.NewEvent(core.EvTestStarted, core.TestStartedData{Where: "local", Commit: "1234567890", Areas: []string{"A"}}),
		core.NewEvent(core.EvTestArea, core.TestAreaData{Area: "A", Status: core.VerdictDone, Findings: 4}),
		core.NewEvent(core.EvTestFiled, core.TestFiledData{Area: "A", URL: "u1"}),
	})
	ti := v.Test()
	if ti.Where != "local" || ti.Commit != "1234567890" || len(ti.Areas) != 1 || ti.Findings != 4 || ti.Filed != 1 || ti.After != "" {
		t.Errorf("%+v", ti)
	}
	if h := strings.Join(v.TestHeader(), "|"); h != "Test on local|Commit: 12345678|Areas: A" {
		t.Errorf("header %q", h)
	}
}

// TestPlanRunNotTest: a plan run is no test run, and its status doc has no test part (its report is held by
// the report-* golden files).
func TestPlanRunNotTest(t *testing.T) {
	f := setup(t)
	v := f.view(t, f.finished)
	if v.IsTest() {
		t.Fatal("a plan run is a test run")
	}
	if d := v.Doc(now); d.Test != nil || d.Kind != core.RunKindPlan {
		t.Errorf("doc kind %q test %v", d.Kind, d.Test)
	}
}
