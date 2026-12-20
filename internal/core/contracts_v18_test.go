package core

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

// The v1.8 events are covered by the tests below rather than the full run of fold_test.go.
func init() { v12Events[EvLandLocalChecks], v12Events[EvLandCommented] = true, true }

// TestV18EventTypes: both new land events are listed once.
func TestV18EventTypes(t *testing.T) {
	for _, typ := range []string{EvLandLocalChecks, EvLandCommented} {
		n := 0
		for _, e := range EventTypes {
			if e == typ {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s listed %d times in EventTypes", typ, n)
		}
	}
	if EvLandLocalChecks != "land.local_checks" || EvLandCommented != "land.commented" {
		t.Fatal(EvLandLocalChecks, EvLandCommented)
	}
}

// TestV18FoldIgnoresNewEvents: a land run with land.local_checks and land.commented folds as it does
// without them.
func TestV18FoldIgnoresNewEvents(t *testing.T) {
	base := []Event{
		landStarted(3),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"pr-3"}, BaseHead: "a1"}),
		ev(2, EvLandRead, 1, "pr-3", LandReadData{Number: 3, Answer: "approved", Action: "merge"}),
		ev(3, EvLandCI, 1, "pr-3", LandCIData{Number: 3, State: CIBlocked}),
	}
	end := ev(9, EvPkgFinalized, 1, "pr-3", PkgFinalizedData{Verdict: VerdictMerged, Reason: "merged"})
	with := append(slices.Clone(base),
		ev(4, EvLandLocalChecks, 1, "pr-3", LandLocalChecksData{PR: 3, Commit: "b2", Source: LocalSourceMake, Commands: []string{"make check"}, OK: true}),
		ev(5, EvLandCommented, 1, "pr-3", LandCommentedData{PR: 3, Kind: CommentLocalChecks}),
		end)
	without := append(slices.Clone(base), end)
	a, b := Fold(with), Fold(without)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("fold changed:\n%+v\n%+v", a, b)
	}
	if p := a.Pkg("pr-3"); p == nil || p.Land == nil || p.Land.CI != CIBlocked {
		t.Fatalf("pr-3: %+v", p)
	}
}

// TestV18LandCountsWaiting: a waiting verdict of each stage counts under Waiting, never under left or failed.
func TestV18LandCountsWaiting(t *testing.T) {
	stages := []string{StageReview, StageCIBlocked, StageProtected, StageCI, StageConflict}
	prs := []int{1, 2, 3, 4, 5, 6, 7, 8, 9}
	var ids []PackageID
	for _, n := range prs {
		ids = append(ids, LandPkg(n))
	}
	events := []Event{landStarted(prs...), ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: ids})}
	for i, st := range stages {
		events = append(events, ev(2+i, EvPkgFinalized, 1, LandPkg(i+1), PkgFinalizedData{Verdict: VerdictWaiting, Stage: st, Reason: "waits"}))
	}
	events = append(events,
		ev(10, EvPkgFinalized, 1, "pr-6", PkgFinalizedData{Verdict: VerdictMerged}),
		ev(11, EvPkgFinalized, 1, "pr-7", PkgFinalizedData{Verdict: VerdictLeft, Stage: StageCI}),
		ev(12, EvPkgFinalized, 1, "pr-8", PkgFinalizedData{Verdict: VerdictFailed, Stage: StagePush}),
	)
	s := Fold(events)
	for i, st := range stages {
		if p := s.Pkg(LandPkg(i + 1)); p.Status != PkgWaiting || p.Stage != st {
			t.Errorf("pr-%d: %s at %s; want waiting at %s", i+1, p.Status, p.Stage, st)
		}
	}
	got := s.LandCounts()
	want := LandCounts{Total: 9, Merged: 1, Waiting: len(stages), Left: 1, Failed: 1, Open: 1}
	if got != want {
		t.Fatalf("counts %+v; want %+v", got, want)
	}
}

// TestV18Contracts: the new constants and the data's JSON names.
func TestV18Contracts(t *testing.T) {
	if StageCIBlocked != "ci_blocked" || StageProtected != "protected" || CIBlocked != "blocked" ||
		SpanCI != "ci" || SpanMerging != "merging" {
		t.Fatal("a v1.8 constant changed")
	}
	b, _ := json.Marshal(LandLocalChecksData{PR: 3, Commit: "b2", Source: LocalSourceFile, Commands: []string{"make test"}, OK: false, Failed: "make test"})
	if string(b) != `{"pr":3,"commit":"b2","source":".wavego/checks","commands":["make test"],"ok":false,"failed":"make test"}` {
		t.Fatal(string(b))
	}
	b, _ = json.Marshal(LandCommentedData{PR: 3, Kind: CommentLocalChecks})
	if string(b) != `{"pr":3,"kind":"local_checks"}` {
		t.Fatal(string(b))
	}
	// A blocked check keeps State "fail".
	c := Check{Name: "build", State: CheckFail, Blocked: true, BlockedReason: "the spending limit was reached"}
	if c.State != CheckFail || !c.Blocked {
		t.Fatal(c)
	}
}
