package report

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// landEvents builds the events of a land run of pull requests 9 and 10, then more.
func landEvents(more ...core.Event) []core.Event {
	prs := []core.PackageID{core.LandPkg(9), core.LandPkg(10)}
	ev := func(typ string, pkg core.PackageID, data any) core.Event {
		e := core.NewEvent(typ, data)
		e.Pkg = pkg
		if pkg != "" {
			e.Batch = 1
		}
		return e
	}
	out := []core.Event{
		ev(core.EvRunStarted, "", core.RunStartedData{ID: "land-1", Project: "example-app", Prefix: core.LandPrefix,
			Max: 2, Argv: []string{"wavego", "land"}, Batches: [][]core.PackageID{prs}}),
		ev(core.EvBatchStarted, "", core.BatchStartedData{Packages: prs, BaseHead: "0000"}),
		ev(core.EvLandRead, prs[0], core.LandReadData{Number: 9, Answer: "approved", Action: "fix_merge", Reason: "approved: fix, then merge",
			Failing: []string{"test"}, URL: "https://forge.example/o/r/pull/9"}),
		ev(core.EvLandRead, prs[1], core.LandReadData{Number: 10, Answer: "approved", Action: "fix_merge", Reason: "approved: fix, then merge",
			Failing: []string{"test"}, URL: "https://forge.example/o/r/pull/10"}),
	}
	for _, e := range more {
		e.Batch = 1
		out = append(out, e)
	}
	return out
}

func pkgEvent(typ string, n int, data any) core.Event {
	e := core.NewEvent(typ, data)
	e.Pkg = core.LandPkg(n)
	return e
}

// TestV225FlakyChecksSection: the land report lists a flaky check under "Flaky checks", with the pull
// request and the first failure lines of the earlier log; a land with none has no such section.
func TestV225FlakyChecksSection(t *testing.T) {
	v := FromEvents("land-1", t.TempDir(), landEvents(
		pkgEvent(core.EvLandFlaky, 9, core.LandFlakyData{Number: 9, Checks: []string{"test"},
			FirstFailures: []string{"--- FAIL: TestX (0.01s)", "FAIL\tgithub.com/example/mod/pkg\t0.1s"}}),
		pkgEvent(core.EvPkgFinalized, 9, core.PkgFinalizedData{Verdict: core.VerdictMerged, Reason: "merged by squash"}),
	))
	if got := v.FlakyChecks(); len(got) != 1 || got[0].Number != 9 || got[0].Pkg != core.LandPkg(9) || len(got[0].FirstFailures) != 2 {
		t.Fatalf("flaky: %+v", got)
	}
	var b strings.Builder
	v.writeLandMarkdown(&b)
	out := b.String()
	want := "\n## Flaky checks\n\nThese failed, then passed when their jobs were re-run; the pull requests went on to merge. Fix the tests.\n\n" +
		"- https://forge.example/o/r/pull/9: test\n" +
		"  - `--- FAIL: TestX (0.01s)`\n" +
		"  - `FAIL github.com/example/mod/pkg 0.1s`\n"
	if !strings.Contains(out, want) {
		t.Fatalf("report:\n%s", out)
	}
	if i, j := strings.Index(out, "## Pull requests"), strings.Index(out, "## Flaky checks"); i < 0 || j < i {
		t.Fatalf("the section follows the table:\n%s", out)
	}

	b.Reset()
	FromEvents("land-2", t.TempDir(), landEvents()).writeLandMarkdown(&b)
	if strings.Contains(b.String(), "Flaky checks") {
		t.Fatalf("a land with no flaky check:\n%s", b.String())
	}
}

// TestV225BaseRedWaitingReason: a pull request waiting for a red base shows "main is red: <check> fails on
// <sha>" as its reason (status, the run page), until the base turns green or the pull request ends.
func TestV225BaseRedWaitingReason(t *testing.T) {
	red := pkgEvent(core.EvLandBaseRed, 10, map[string]any{"number": 10, "checks": []string{"test"}, "sha": "base1111111",
		"base": "main", "reason": "main is red: test fails on base111"})
	reasonOf := func(v *View, n int) string {
		for _, r := range v.LandRows() {
			if r.Number == n {
				return r.Reason
			}
		}
		t.Fatalf("no row of #%d", n)
		return ""
	}
	v := FromEvents("land-1", t.TempDir(), landEvents(red))
	if got := reasonOf(v, 10); got != "main is red: test fails on base111" {
		t.Fatalf("waiting reason %q", got)
	}
	if got := reasonOf(v, 9); got != "approved: fix, then merge" {
		t.Fatalf("#9's reason %q", got)
	}
	var b strings.Builder
	if err := v.WriteStatus(&b, v.Started); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "main is red: test fails on base111") {
		t.Fatalf("status:\n%s", b.String())
	}

	// Without the land's reason, it is made from the event's checks and commit.
	bare := pkgEvent(core.EvLandBaseRed, 10, core.LandBaseRedData{Number: 10, Checks: []string{"test", "lint"}, SHA: "base1111111"})
	if got := reasonOf(FromEvents("land-1", t.TempDir(), landEvents(bare)), 10); got != "the base is red: test, lint fails on base111" {
		t.Fatalf("made reason %q", got)
	}

	green := pkgEvent(core.EvLandBaseGreen, 10, core.LandBaseGreenData{Number: 10, SHA: "base2222222"})
	if got := reasonOf(FromEvents("land-1", t.TempDir(), landEvents(red, green)), 10); strings.Contains(got, "is red") {
		t.Fatalf("after base_green: %q", got)
	}
	left := pkgEvent(core.EvPkgFinalized, 10, core.PkgFinalizedData{Verdict: core.VerdictLeft, Stage: core.StageCI,
		Reason: "main is red: test has failed on base111 for 2h; fix main, then land again"})
	if got := reasonOf(FromEvents("land-1", t.TempDir(), landEvents(red, left)), 10); got != "main is red: test has failed on base111 for 2h; fix main, then land again" {
		t.Fatalf("after the timeout: %q", got)
	}
}
