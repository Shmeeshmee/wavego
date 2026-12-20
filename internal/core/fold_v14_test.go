package core

import (
	"reflect"
	"testing"
)

func landStarted(prs ...int) Event {
	var ids []PackageID
	for _, n := range prs {
		ids = append(ids, LandPkg(n))
	}
	return ev(0, EvRunStarted, 0, "", RunStartedData{
		ID: "land-20261205-100000", Project: "example-app", Repo: "/home/user/example-app", Prefix: LandPrefix,
		Max: 3, Batches: [][]PackageID{ids},
	})
}

// TestFoldLandRun folds a land run of five pull requests, one per verdict, and checks each pull request's
// verdict, what was read of it, and the run's status.
func TestFoldLandRun(t *testing.T) {
	events := []Event{
		landStarted(3, 4, 5, 6, 7),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"pr-3", "pr-4", "pr-5", "pr-6", "pr-7"}, BaseHead: "a1"}),
		// 3: approved, merged without a session.
		ev(2, EvLandRead, 1, "pr-3", LandReadData{Number: 3, Answer: "approved", Action: "merge", Reason: "approved by octo-user"}),
		ev(3, EvLandCI, 1, "pr-3", LandCIData{Number: 3, State: CIPass}),
		ev(4, EvLandMerged, 1, "pr-3", LandMergedData{Number: 3, Method: "squash", BranchDeleted: true}),
		ev(5, EvPkgFinalized, 1, "pr-3", PkgFinalizedData{Verdict: VerdictMerged, Reason: "merged"}),
		// 4: changes requested: fixed, pushed, replied, waits for the reviewer. Its events carry no batch.
		ev(6, EvLandRead, 0, "pr-4", LandReadData{Number: 4, Answer: "changes_requested", Action: "fix_wait", Comments: 2}),
		ev(7, EvPkgQueued, 0, "pr-4", PkgQueuedData{Lease: "l1", Estimate: 2 << 30, Class: ClassBare}),
		ev(8, EvSessionStarted, 0, "pr-4", SessionStartedData{Kind: KindPackage, SessionID: "s-4", Capped: true}),
		ev(9, EvSessionExited, 0, "pr-4", SessionExitedData{Usage: Usage{CostUSD: 1.5}}),
		ev(10, EvLandPushed, 0, "pr-4", LandPushedData{Number: 4, Head: "b2"}),
		ev(11, EvLandReplied, 0, "pr-4", LandRepliedData{Number: 4, Comment: "c1", Verdict: "fixed"}),
		ev(12, EvLandReplied, 0, "pr-4", LandRepliedData{Number: 4, Comment: "c2", Verdict: "disagree"}),
		ev(13, EvPkgFinalized, 0, "pr-4", PkgFinalizedData{Verdict: VerdictWaiting, Stage: StageReview, Commit: "b2"}),
		// 5: nobody answered.
		ev(14, EvLandRead, 1, "pr-5", LandReadData{Number: 5, Answer: "none", Action: "skip", Reason: "no word from a reviewer"}),
		ev(15, EvPkgFinalized, 1, "pr-5", PkgFinalizedData{Verdict: VerdictSkipped, Reason: "no word from a reviewer"}),
		// 6: a conflict with the base.
		ev(16, EvLandRead, 1, "pr-6", LandReadData{Number: 6, Answer: "land", Action: "merge"}),
		ev(17, EvPkgFinalized, 1, "pr-6", PkgFinalizedData{Verdict: VerdictLeft, Stage: StageConflict, Reason: "the base does not merge"}),
		// 7: CI failed after the fix.
		ev(18, EvLandRead, 1, "pr-7", LandReadData{Number: 7, Answer: "approved", Action: "fix_merge", Failing: []string{"test"}}),
		ev(19, EvLandCI, 1, "pr-7", LandCIData{Number: 7, State: CITimeout}),
		ev(20, EvPkgFinalized, 1, "pr-7", PkgFinalizedData{Verdict: VerdictFailed, Stage: StageCI, Reason: "checks timed out"}),
		ev(21, EvServicesExtra, 1, "pr-7", ServicesExtraData{Services: []string{"db"}}),
		ev(22, EvRunFinished, 0, "", RunFinishedData{Status: RunFinished, Reason: "2 of 5 waiting or merged"}),
	}
	s := Fold(events)
	if s.Kind != RunKindLand || s.Prefix != LandPrefix || s.Status != RunFinished || s.Reason != "2 of 5 waiting or merged" {
		t.Fatalf("run: kind %q prefix %q status %q reason %q", s.Kind, s.Prefix, s.Status, s.Reason)
	}
	if len(s.Batches) != 1 || s.Batches[0].Status != BatchDone || s.Batches[0].Integration != nil {
		t.Fatalf("batches: %+v", s.Batches)
	}
	want := map[PackageID]struct{ status, stage string }{
		"pr-3": {PkgMerged, ""}, "pr-4": {PkgWaiting, StageReview}, "pr-5": {PkgSkipped, ""},
		"pr-6": {PkgLeft, StageConflict}, "pr-7": {PkgFailed, StageCI},
	}
	if len(s.Batches[0].Packages) != len(want) {
		t.Fatalf("packages: %+v", s.Batches[0].Packages)
	}
	for id, w := range want {
		p := s.Pkg(id)
		if p == nil || p.Status != w.status || p.Stage != w.stage {
			t.Errorf("%s: %+v, want %s/%s", id, p, w.status, w.stage)
		}
		if p != nil && (p.Land == nil || p.Land.Number != LandNumber(id)) {
			t.Errorf("%s: land state %+v", id, p.Land)
		}
	}
	if l := s.Pkg("pr-3").Land; !l.Merged || l.Method != "squash" || !l.BranchDeleted || l.CI != CIPass || l.Answer != "approved" || l.Action != "merge" {
		t.Errorf("pr-3: %+v", l)
	}
	p4 := s.Pkg("pr-4")
	if l := p4.Land; l.Head != "b2" || l.Replies != 2 || l.Disagreed != 1 || l.Comments != 2 || l.Merged {
		t.Errorf("pr-4: %+v", l)
	}
	if p4.Session.SessionID != "s-4" || p4.Session.Usage.CostUSD != 1.5 || p4.Commit != "b2" {
		t.Errorf("pr-4 session: %+v", p4)
	}
	if l := s.Pkg("pr-7").Land; l.CI != CITimeout || !reflect.DeepEqual(l.Failing, []string{"test"}) {
		t.Errorf("pr-7: %+v", l)
	}
}

// TestFoldLandRunStopped shows that a land stopped before its end interrupts what was running and fails its
// batch, which never integrates.
func TestFoldLandRunStopped(t *testing.T) {
	s := Fold([]Event{
		landStarted(8, 9),
		ev(1, EvPkgQueued, 1, "pr-8", PkgQueuedData{Lease: "l"}),
		ev(2, EvRunFinished, 0, "", RunFinishedData{Status: RunStopped, Reason: "stop"}),
	})
	if s.Status != RunStopped || s.Batches[0].Status != BatchFailed {
		t.Fatalf("%s %s", s.Status, s.Batches[0].Status)
	}
	if p := s.Pkg("pr-8"); p.Status != PkgInterrupted {
		t.Errorf("pr-8: %s", p.Status)
	}
	if p := s.Pkg("pr-9"); p.Status != PkgPending || p.Land != nil {
		t.Errorf("pr-9: %+v", p)
	}
}

// TestFoldPlanRunKind shows a plan run is of kind plan and has no land state.
func TestFoldPlanRunKind(t *testing.T) {
	s := Fold([]Event{started(), ev(1, EvPkgFinalized, 1, "1.1", PkgFinalizedData{Verdict: VerdictDone})})
	if s.Kind != RunKindPlan || s.Pkg("1.1").Land != nil || s.Batches[0].Status != BatchPending {
		t.Fatalf("%+v", s)
	}
}

func TestLandPkgNames(t *testing.T) {
	if LandPkg(12) != "pr-12" || LandNumber("pr-12") != 12 || LandNumber("1.2") != 0 || LandNumber("pr-x") != 0 || LandNumber("pr-0") != 0 {
		t.Fatal("pr names")
	}
	if RunKind("land") != RunKindLand || RunKind("wgo") != RunKindPlan {
		t.Fatal("kinds")
	}
}

func TestServiceClass(t *testing.T) {
	cases := []struct {
		services []string
		set      bool
		want     string
	}{
		{nil, false, ClassStack},
		{[]string{"db"}, false, ClassStack},
		{[]string{"all"}, true, ClassStack},
		{[]string{"none"}, true, ClassBare},
		{nil, true, ClassBare},
		{[]string{"redis", "db", "redis"}, true, "svc:db,redis"},
		{[]string{" web "}, true, "svc:web"},
	}
	for _, c := range cases {
		if got := ServiceClass(c.services, c.set); got != c.want {
			t.Errorf("ServiceClass(%q, %v) = %q, want %q", c.services, c.set, got, c.want)
		}
	}
}

func TestServicesFor(t *testing.T) {
	old := &Plan{Packages: []Package{{ID: "1.1"}, {ID: "1.2"}}}
	if s, set := old.ServicesFor("1.1"); s != nil || set {
		t.Fatalf("old plan: %q %v", s, set)
	}
	if got := ServiceClass(old.ServicesFor("1.1")); got != ClassStack {
		t.Fatalf("old plan class %q", got)
	}
	p := &Plan{Services: []string{"db"}, Packages: []Package{{ID: "1.1"}, {ID: "1.2", Services: []string{"none"}}, {ID: "1.3", Services: []string{"all"}}}}
	for id, want := range map[PackageID]string{"1.1": "svc:db", "1.2": ClassBare, "1.3": ClassStack} {
		if got := ServiceClass(p.ServicesFor(id)); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	col := &Plan{Packages: []Package{{ID: "1.1"}, {ID: "1.2", Services: []string{"web", "db"}}}}
	if s, set := col.ServicesFor("1.1"); !set || !reflect.DeepEqual(s, []string{"none"}) {
		t.Fatalf("column without header: %q %v", s, set)
	}
	if got := ServiceClass(col.ServicesFor("1.2")); got != "svc:db,web" {
		t.Fatalf("%q", got)
	}
}
