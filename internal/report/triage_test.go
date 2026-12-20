package report_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

const triageMD = `## Cause

go vet fails on internal/x/x.go:12: "printf: wrong argument count" in the check log of 1.2.

## Kind

code error

## Next step

Fix this first: pass the missing argument.
Add the id to the Printf call at internal/x/x.go:12, then resume.

## Confidence

high
`

// addTriage writes the triage of the stopped run: its events and, when finished, triage.md.
func addTriage(t *testing.T, f *fixture, finished bool) {
	t.Helper()
	r, err := f.st.OpenRun(f.stopped)
	if err != nil {
		t.Fatal(err)
	}
	emit := func(typ string, data any) {
		if err := r.Emit(core.NewEvent(typ, data)); err != nil {
			t.Fatal(err)
		}
	}
	emit(core.EvTriageStarted, core.TriageStartedData{Session: "4f8a2c1e-0000-4000-8000-000000000001"})
	if finished {
		writeFile(t, filepath.Join(r.Dir(), core.TriageFile), triageMD)
		emit(core.EvTriageFinished, core.TriageFinishedData{Kind: "code error", Next: "Fix this first: pass the missing argument.",
			Confidence: "high", Finished: true, CostUSD: 0.42})
		return
	}
	emit(core.EvWarning, core.WarningData{Text: "triage did not finish: it wrote no diagnosis"})
	emit(core.EvTriageFinished, core.TriageFinishedData{CostUSD: 0.05})
}

// TestReportWithTriage: the diagnosis at the top of the run report and of the summary, and its cost in the
// totals (golden files report-triage and summary-triage).
func TestReportWithTriage(t *testing.T) {
	f := setup(t)
	addTriage(t, f, true)
	v := f.view(t, f.stopped)
	md := v.Markdown(now)
	golden(t, "report-triage", md)
	sum := report.Summary(v, now)
	golden(t, "summary-triage", sum)

	for _, s := range []string{md, sum} {
		tri, out := strings.Index(s, "## Triage"), strings.Index(s, "## Outcome")
		if tri < 0 || out < tri {
			t.Fatalf("the triage block is not above the outcome:\n%s", s)
		}
		for _, want := range []string{"- Kind: **code error**, confidence high", "- Next step: Fix this first: pass the missing argument.",
			"- Cause: go vet fails on internal/x/x.go:12", "- Diagnosis: triage.md in the run folder (cost $0.42)"} {
			if !strings.Contains(s, want) {
				t.Errorf("lacks %q:\n%s", want, s)
			}
		}
	}
	if !strings.Contains(md, "  Add the id to the Printf call") {
		t.Errorf("the whole next step is not in the report:\n%s", md)
	}
	if !strings.Contains(md, "| triage | - | - | - | - | $0.42 |") || !strings.Contains(md, "| **all** | 6.0k | 1.4k | 60.0k | 6.0k | $3.42 |") {
		t.Errorf("the triage cost is not in the totals:\n%s", md)
	}
	if !strings.Contains(sum, "triage $0.42") {
		t.Errorf("the summary's totals lack the triage:\n%s", sum)
	}
	if r, ok := v.Triage(); !ok || r.Kind != "code error" || !strings.Contains(r.Cause, "printf") {
		t.Errorf("Triage %+v %v", r, ok)
	}
}

// TestReportTriageNotFinished: the report says triage did not finish; nothing else of the diagnosis.
func TestReportTriageNotFinished(t *testing.T) {
	f := setup(t)
	addTriage(t, f, false)
	v := f.view(t, f.stopped)
	for _, s := range []string{v.Markdown(now), report.Summary(v, now)} {
		if !strings.Contains(s, "## Triage\n\n"+report.TriageNotFinished) || strings.Contains(s, "- Kind:") {
			t.Errorf("report:\n%s", s)
		}
		if !strings.Contains(s, "triage did not finish: it wrote no diagnosis") {
			t.Errorf("the reason is not under the warnings:\n%s", s)
		}
	}
	if _, ok := v.Triage(); ok {
		t.Error("Triage of an unfinished triage")
	}
}

// TestReportWithoutTriage: a run without triage has no block (the other golden files hold it).
func TestReportWithoutTriage(t *testing.T) {
	f := setup(t)
	v := f.view(t, f.stopped)
	if strings.Contains(v.Markdown(now), "## Triage") || strings.Contains(report.Summary(v, now), "## Triage") {
		t.Fatal("a triage block without triage")
	}
	if _, err := os.Stat(filepath.Join(v.Dir, core.TriageFile)); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
