package report_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// outcomeEvents: a run with a $25 budget; 1.1 resumed once in a capped scope, 1.2 stopped once by the pressure
// guard and its last session uncapped; one rate-limit pause, a failed integration and a pull request.
func outcomeEvents() []core.Event {
	return []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "oc", Budget: 25, Batches: [][]core.PackageID{{"1.1", "1.2"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}}),
		ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s-a", Capped: true, Measured: core.MeasuredCgroup}),
		ev(core.EvSessionExited, 1, "1.1", core.SessionExitedData{Exit: 1, RateLimited: true, Usage: core.Usage{CostUSD: 1.25}}),
		ev(core.EvQueuePaused, 0, "", core.QueuePausedData{Reason: "rate limit"}),
		ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "s-a", Resumed: true, Capped: true, Measured: core.MeasuredCgroup}),
		ev(core.EvSessionExited, 1, "1.1", core.SessionExitedData{Usage: core.Usage{CostUSD: 2}}),
		ev(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111111111"}),
		ev(core.EvSessionStarted, 1, "1.2", core.SessionStartedData{Kind: "package", SessionID: "s-b", Capped: true, Measured: core.MeasuredCgroup}),
		ev(core.EvSessionExited, 1, "1.2", core.SessionExitedData{Exit: -1, Pressure: true}),
		ev(core.EvSessionStarted, 1, "1.2", core.SessionStartedData{Kind: "package", SessionID: "s-b", Measured: core.MeasuredTree}),
		ev(core.EvSessionExited, 1, "1.2", core.SessionExitedData{}),
		ev(core.EvPkgFinalized, 1, "1.2", core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "2222222222"}),
		ev(core.EvIntegrationStarted, 1, core.IntegrationPkg(1), core.IntegrationStartedData{PreHead: "aaaa"}),
		ev(core.EvIntegrationFinished, 1, core.IntegrationPkg(1), core.IntegrationFinishedData{OK: false, Stage: "verify"}),
		ev(core.EvPROpened, 0, "", core.PROpenedData{Mode: core.PRPlan, URL: "https://example.com/pull/7"}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "integration failed"}),
	}
}

func TestReportOutcomeBlock(t *testing.T) {
	f := setup(t)
	r := f.newRun(t, "oc", outcomeEvents()...)
	v := f.view(t, r.ID())
	md := v.Markdown(now)
	want := "\n## Outcome\n\n" +
		"- Resumes: 1 (1.1: 1)\n" +
		"- Failed integrations: 1\n" +
		"- Rate-limit pauses: 1\n" +
		"- Pressure stops: 1\n" +
		"- Uncapped sessions: 1\n" +
		"- Pull request: https://example.com/pull/7, not merged yet\n" +
		"- Cost: $3.25 of $25.00 cap\n" +
		"\n## Packages\n"
	if !strings.Contains(md, want) {
		t.Fatalf("no Outcome block:\n%s", md)
	}
	v.PRMerged = true
	got, err := v.WriteFile(now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "- Pull request: https://example.com/pull/7, merged\n") {
		t.Fatalf("merged:\n%s", got)
	}
	if b, err := os.ReadFile(filepath.Join(r.Dir(), report.FileName)); err != nil || string(b) != got {
		t.Fatalf("RUN-REPORT.md: %v", err)
	}
}

func TestStatusCostAgainstCapAndUncapped(t *testing.T) {
	f := setup(t)
	r := f.newRun(t, "oc", outcomeEvents()...)
	v := f.view(t, r.ID())
	var b bytes.Buffer
	if err := v.WriteStatus(&b, now); err != nil {
		t.Fatal(err)
	}
	text := b.String()
	if !strings.Contains(text, "cost $3.25 of $25.00 cap\n") {
		t.Fatalf("no cost against the cap:\n%s", text)
	}
	var l11, l12 string
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(l, "1      1.1 "):
			l11 = l
		case strings.HasPrefix(l, "1      1.2 "):
			l12 = l
		}
	}
	if l11 == "" || strings.Contains(l11, "uncapped") || !strings.HasSuffix(l12, "2222222, uncapped") {
		t.Fatalf("uncapped mark:\n%s", text)
	}
	d := v.Doc(now)
	if d.Budget != 25 || d.Batches[0].Packages[0].Uncapped || d.Batches[0].Packages[0].Resumes != 1 ||
		!d.Batches[0].Packages[1].Uncapped {
		t.Fatalf("doc: %+v", d)
	}

	// The list shows the cost against the cap, and its --json the outcome.
	runs, err := f.st.Runs(core.RunFilter{Prefix: "oc"})
	if err != nil || len(runs) != 1 {
		t.Fatalf("%v %v", runs, err)
	}
	b.Reset()
	if err := report.WriteList(&b, runs, now); err != nil || !strings.Contains(b.String(), "$3.25 of $25.00 cap") {
		t.Fatalf("list: %v\n%s", err, b.String())
	}
	o := report.RunDocs(runs)[0].Outcome
	if o.Resumes != 1 || o.PressureStops != 1 || o.FailedIntegrations != 1 || o.RateLimitPauses != 1 ||
		o.Uncapped != 1 || o.PR != "https://example.com/pull/7" || report.RunDocs(runs)[0].Budget != 25 {
		t.Fatalf("run doc outcome %+v", o)
	}
}
