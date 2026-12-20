package report_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

func TestSummaryGolden(t *testing.T) {
	f := setup(t)
	golden(t, "summary-finished", report.Summary(f.view(t, f.finished), now))
	stop := report.Summary(f.view(t, f.stopped), now)
	golden(t, "summary-stopped", stop)
	for _, want := range []string{"- Status: **stopped (1.2 failed)**", "## Outcome", "| 1 | 1.2 | failed |",
		"verify: go vet failed", "## Totals", "## Warnings", "the effort of 1.2 was not passed",
		"## Questions for a person", "## Left to do", "`wavego resume " + f.stopped + "`", "Reports: 1.1, 1.2\n"} {
		if !strings.Contains(stop, want) {
			t.Errorf("summary lacks %q:\n%s", want, stop)
		}
	}
}

// writeFile writes text to path, making its folder.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// twelve is a stopped run of twelve packages in three batches, with long reports, long reasons, warnings and
// questions for a person.
func twelve(t *testing.T, f *fixture) core.Run {
	t.Helper()
	var batches [][]core.PackageID
	var evs []core.Event
	for b := 1; b <= 3; b++ {
		var ids []core.PackageID
		for i := 1; i <= 4; i++ {
			ids = append(ids, core.PackageID(fmt.Sprintf("%d.%d", b, i)))
		}
		batches = append(batches, ids)
	}
	evs = append(evs, ev(core.EvRunStarted, 0, "", core.RunStartedData{Project: "example-app", Repo: "/home/user/example-app",
		Plan: "docs/t12", Prefix: "t12", Feature: "feat/t12", Max: 4, Batches: batches}))
	long := strings.Repeat("a reason that goes on and on ", 20)
	for b, ids := range batches {
		n := b + 1
		evs = append(evs, ev(core.EvBatchStarted, n, "", core.BatchStartedData{Packages: ids}))
		for i, id := range ids {
			evs = append(evs, ev(core.EvSessionStarted, n, id, core.SessionStartedData{Kind: "package", Model: "claude-opus-5-5"}),
				ev(core.EvSessionExited, n, id, core.SessionExitedData{DurationMS: 600000,
					Usage: core.Usage{Input: 5000, Output: 900, CostUSD: 1.25}}))
			if n == 3 && i == 3 {
				evs = append(evs, ev(core.EvPkgFinalized, n, id, core.PkgFinalizedData{Verdict: core.VerdictFailed,
					Stage: core.StageVerify, Reason: long}))
				continue
			}
			evs = append(evs, ev(core.EvPkgFinalized, n, id, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "abcdef0123456"}))
		}
		if n < 3 {
			evs = append(evs, ev(core.EvIntegrationStarted, n, "", core.IntegrationStartedData{PreHead: "0000"}),
				ev(core.EvIntegrationFinished, n, "", core.IntegrationFinishedData{OK: true, Head: "1111"}),
				ev(core.EvBatchFinished, n, "", core.BatchFinishedData{OK: true}))
		}
	}
	for i := 0; i < 12; i++ {
		evs = append(evs, ev(core.EvWarning, 0, "", core.WarningData{Text: fmt.Sprintf("warning %d: %s", i, long)}))
	}
	evs = append(evs, ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "3.4 failed"}))
	r := f.newRun(t, "t12", evs...)
	body := strings.Repeat("A long line of the report that the summary must leave out.\n", 60)
	for _, ids := range batches {
		for _, id := range ids {
			q := "QUESTIONS FOR A PERSON: none\n"
			switch id {
			case "1.2":
				q = "QUESTIONS FOR A PERSON: should the limit be 10 or 20?\nIt changes the page too.\nSTOP REASON: \n"
			case "2.3":
				q = "QUESTIONS FOR A PERSON: " + long + "\n"
			}
			writeFile(t, filepath.Join(r.Dir(), "packages", string(id), "report.md"),
				"PACKAGE: "+string(id)+"\nSTATUS: done\nBUILT: "+body+q+"DEFERRED: none\n")
		}
	}
	writeFile(t, filepath.Join(r.Dir(), "batches", "1", "report.md"), "BATCH 1\n"+body)
	writeFile(t, filepath.Join(r.Dir(), "batches", "2", "report.md"), "BATCH 2\nQUESTIONS FOR A PERSON: merge order?\n")
	return r
}

func TestSummaryOfTwelvePackagesIsShort(t *testing.T) {
	f := setup(t)
	r := twelve(t, f)
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	s := report.Summary(v, now)
	if len(s) >= report.SummaryLimit {
		t.Fatalf("summary is %d characters, want under %d:\n%s", len(s), report.SummaryLimit, s)
	}
	for _, want := range []string{"- Status: **stopped (3.4 failed)**", "## Outcome", "## Packages", "| 3 | 3.4 | failed |",
		"| 2 | integration | done |", "## Totals", "$15.00", "## Warnings", "- and 4 more in the whole report",
		"## Questions for a person", ":1.2:1 (1.2): should the limit be 10 or 20?", ":1.2:2 (1.2): It changes the page too.",
		":batch-2:1 (batch-2): merge order?", "## Left to do", "3.4 failed at verify"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "A long line of the report") || strings.Contains(s, "1.1: none") {
		t.Errorf("summary carries report bodies or empty questions:\n%s", s)
	}
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	last := lines[len(lines)-1]
	if want := "Reports: 1.1, 1.2, 1.3, 1.4, batch-1, 2.1, 2.2, 2.3, 2.4, batch-2, 3.1, 3.2, 3.3, 3.4"; last != want {
		t.Fatalf("last line %q, want %q", last, want)
	}
}

func TestQuestionsOfReports(t *testing.T) {
	f := setup(t)
	r := twelve(t, f)
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	q := v.Questions()
	if len(q) != 3 || !strings.HasPrefix(q[0], "1.2: ") || !strings.HasPrefix(q[1], "2.3: ") || q[2] != "batch-2: merge order?" {
		t.Fatalf("questions %q", q)
	}
}
