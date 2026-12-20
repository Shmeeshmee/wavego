package core

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

// The deploy events are covered here rather than by the full run of fold_test.go.
func init() {
	for _, typ := range []string{EvDeployStarted, EvDeployRun, EvDeployFinished, EvDeployFix} {
		v12Events[typ] = true
	}
}

// TestV218DeployEventsFoldIgnores: the deploy events change nothing in the folded state; a deploy run's
// package and status come from the package and run events, as a land's do.
func TestV218DeployEventsFoldIgnores(t *testing.T) {
	base := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"deploy-abc1234"}, BaseHead: "a"}),
	}
	extra := []Event{
		ev(2, EvDeployStarted, 1, "deploy-abc1234", DeployStartedData{Commit: "abc1234", Workflow: "deploy.yml"}),
		ev(3, EvDeployRun, 1, "deploy-abc1234", DeployRunData{ID: 9, URL: "u", Status: "in_progress"}),
		ev(4, EvDeployFix, 1, "deploy-abc1234", DeployFixData{PR: "u"}),
		ev(5, EvDeployFinished, 1, "deploy-abc1234", DeployFinishedData{Verdict: VerdictDone}),
	}
	if with, without := Fold(append(append([]Event{}, base...), extra...)), Fold(base); !reflect.DeepEqual(with, without) {
		t.Fatalf("the deploy events changed the state:\n%+v\n%+v", with, without)
	}
}

// TestV218DeployEvents: the four deploy events are listed once each, and their data have the names of the plan.
func TestV218DeployEvents(t *testing.T) {
	for _, typ := range []string{EvDeployStarted, EvDeployRun, EvDeployFinished, EvDeployFix} {
		if n := len(slices.DeleteFunc(slices.Clone(EventTypes), func(e string) bool { return e != typ })); n != 1 {
			t.Errorf("%s listed %d times in EventTypes", typ, n)
		}
	}
	for v, want := range map[any]string{
		DeployStartedData{Commit: "abc", Workflow: "deploy.yml"}:      `{"commit":"abc","workflow":"deploy.yml"}`,
		DeployRunData{ID: 7, URL: "u", Status: "completed"}:           `{"id":7,"url":"u","status":"completed"}`,
		DeployFinishedData{Verdict: VerdictWaiting, Stage: "billing"}: `{"verdict":"waiting","stage":"billing","reason":""}`,
		DeployFixData{PR: "https://example.com/pull/3"}:               `{"pr":"https://example.com/pull/3"}`,
	} {
		b, err := json.Marshal(v)
		if err != nil || string(b) != want {
			t.Errorf("%T: %s %v, want %s", v, b, err, want)
		}
	}
}

// TestV218DeployKind: the deploy prefix is a run of kind deploy; its package is deploy-<short sha>.
func TestV218DeployKind(t *testing.T) {
	if RunKind(DeployPrefix) != RunKindDeploy || RunKind(LandPrefix) != RunKindLand || RunKind("wgo") != RunKindPlan {
		t.Error("RunKind")
	}
	for sha, want := range map[string]PackageID{
		"0123456789abcdef": "deploy-0123456", "0123456": "deploy-0123456", "abc": "deploy-abc",
	} {
		if got := DeployPkg(sha); got != want {
			t.Errorf("DeployPkg(%q) = %q, want %q", sha, got, want)
		}
	}
}
