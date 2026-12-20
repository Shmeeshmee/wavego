package report_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// partialRun is a stopped run of three packages (v2.1 SPEC §4): 1.1 ended with its result, 1.2 was killed
// after three messages (partial usage), 1.3 was killed before any message (no usage); the integration of batch
// 1 was killed too (partial).
func partialRun(t *testing.T) *report.View {
	t.Helper()
	home := t.TempDir()
	clk := core.NewFakeClock(storetest.Start)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/demo", Prefix: "demo", Feature: "feat/demo"})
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
	m := storetest.Model
	use := func(in, out int64, cost float64, partial bool) core.Usage {
		u := core.Usage{Input: in, Output: out, CacheRead: 10 * in, CacheWrite: in, CostUSD: cost, Partial: partial}
		mu := u
		u.ByModel = map[string]core.Usage{m: mu}
		return u
	}
	emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Plan: "docs/demo", Prefix: "demo", Feature: "feat/demo", Max: 3, Batches: [][]core.PackageID{{"1.1", "1.2", "1.3"}}})
	emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2", "1.3"}, BaseHead: "0000"})
	for _, id := range []core.PackageID{"1.1", "1.2", "1.3"} {
		emit(core.EvSessionStarted, 1, id, core.SessionStartedData{Kind: "package", Model: m, Effort: "high", SessionID: "sess-" + string(id)})
	}
	emit(core.EvSessionExited, 1, "1.1", core.SessionExitedData{DurationMS: 20000, Turns: 6, TerminalReason: "completed",
		Usage: use(4000, 800, 2.0, false)})
	emit(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111111111aa"})
	emit(core.EvSessionExited, 1, "1.2", core.SessionExitedData{Signal: "killed", DurationMS: 9000, Turns: 3, Usage: use(30, 400, 0.25, true)})
	emit(core.EvPkgFinalized, 1, "1.2", core.PkgFinalizedData{Verdict: core.VerdictFailed, Stage: core.StageSession, Reason: "killed"})
	emit(core.EvSessionExited, 1, "1.3", core.SessionExitedData{Signal: "killed", DurationMS: 2000})
	emit(core.EvPkgFinalized, 1, "1.3", core.PkgFinalizedData{Verdict: core.VerdictFailed, Stage: core.StageSession, Reason: "killed"})
	in := core.IntegrationPkg(1)
	emit(core.EvIntegrationStarted, 1, "", core.IntegrationStartedData{})
	emit(core.EvSessionStarted, 1, in, core.SessionStartedData{Kind: "integration", Model: m, Effort: "high", SessionID: "sess-int"})
	emit(core.EvSessionExited, 1, in, core.SessionExitedData{Signal: "killed", DurationMS: 5000, Turns: 2, Usage: use(20, 100, 0.10, true)})
	emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "1.2 failed"})
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPartialCostGolden(t *testing.T) {
	v := partialRun(t)
	at := storetest.Start.Add(time.Hour)
	md := v.Markdown(at)
	sum := report.Summary(v, at)
	var status, trace bytes.Buffer
	if err := v.WriteStatus(&status, at); err != nil {
		t.Fatal(err)
	}
	if err := v.WriteTrace(&trace, "", at); err != nil {
		t.Fatal(err)
	}
	golden(t, "report-partial", md)
	golden(t, "summary-partial", sum)
	golden(t, "status-partial", status.String())
	golden(t, "trace-partial", trace.String())

	if n := v.PartialCount(); n != 2 {
		t.Fatalf("partial figures = %d, want 2 (1.2 and the integration)", n)
	}
	checks := []struct {
		name, text string
		want       []string
	}{
		{"report", md, []string{"| $0.25 (partial) |", "| $0.10 (partial) |", "| $2.00 |",
			"| **all** |", "$2.35 (partial: includes 2 partial figures) |"}},
		{"summary", sum, []string{"| $0.25 (partial) |", "- $2.35 (partial: includes 2 partial figures); tokens in"}},
		{"status", status.String(), []string{"cost $2.35 (partial: includes 2 partial figures)", "$0.25 (partial)"}},
		{"trace", trace.String(), []string{"$0.00, no usage recorded", "$0.25 (partial)"}},
	}
	for _, c := range checks {
		for _, w := range c.want {
			if !strings.Contains(c.text, w) {
				t.Errorf("%s lacks %q:\n%s", c.name, w, c.text)
			}
		}
	}
	// The package that gave its result is not marked.
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "| 1 | 1.1 |") && strings.Contains(l, "partial") {
			t.Errorf("1.1 is marked partial: %s", l)
		}
	}
}

func TestCostFormats(t *testing.T) {
	cases := []struct{ got, want string }{
		{report.UsageCost(core.Usage{CostUSD: 1.5}), "$1.50"},
		{report.UsageCost(core.Usage{CostUSD: 1.5, Partial: true}), "$1.50 (partial)"},
		{report.TotalCost(3.2, 0), "$3.20"},
		{report.TotalCost(3.2, 1), "$3.20 (partial: includes 1 partial figure)"},
		{report.TotalCost(3.2, 2), "$3.20 (partial: includes 2 partial figures)"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}
