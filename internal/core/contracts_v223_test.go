package core

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

// The test events are covered here rather than by the full run of fold_test.go.
func init() {
	for _, typ := range []string{EvTestStarted, EvTestArea, EvTestFiled, EvTestFinished} {
		v12Events[typ] = true
	}
}

// TestV223TestEventsFoldIgnores: the test events change nothing in the folded state.
func TestV223TestEventsFoldIgnores(t *testing.T) {
	base := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"checkout"}, BaseHead: "a"}),
	}
	extra := []Event{
		ev(2, EvTestStarted, 0, "", TestStartedData{Where: "staging", Commit: "abc", Areas: []string{"checkout"}}),
		ev(3, EvTestArea, 1, "checkout", TestAreaData{Area: "checkout", Status: VerdictDone, Findings: 1}),
		ev(4, EvTestFiled, 1, "checkout", TestFiledData{Area: "checkout", URL: "u"}),
		ev(5, EvTestFinished, 0, "", TestFinishedData{Findings: 1, Filed: 1}),
	}
	if with, without := Fold(append(append([]Event{}, base...), extra...)), Fold(base); !reflect.DeepEqual(with, without) {
		t.Fatalf("the test events changed the state:\n%+v\n%+v", with, without)
	}
}

// TestV223TestEvents: the four test events are listed once each, and their data have the names of the plan.
func TestV223TestEvents(t *testing.T) {
	for _, typ := range []string{EvTestStarted, EvTestArea, EvTestFiled, EvTestFinished} {
		if n := len(slices.DeleteFunc(slices.Clone(EventTypes), func(e string) bool { return e != typ })); n != 1 {
			t.Errorf("%s listed %d times in EventTypes", typ, n)
		}
	}
	for v, want := range map[any]string{
		&TestStartedData{Where: "local", Commit: "abc", Areas: []string{"api", "ui"}}: `{"where":"local","commit":"abc","areas":["api","ui"]}`,
		TestAreaData{Area: "api", Status: "done", Findings: 2}:                        `{"area":"api","status":"done","findings":2}`,
		TestFiledData{Area: "api", URL: "u", Again: true}:                             `{"area":"api","url":"u","again":true}`,
		TestFinishedData{Findings: 3, Filed: 2}:                                       `{"findings":3,"filed":2}`,
	} {
		b, err := json.Marshal(v)
		if err != nil || string(b) != want {
			t.Errorf("%T: %s %v, want %s", v, b, err, want)
		}
	}
}

// TestV223TestKind: the test prefix is a run of kind test; its sessions are of kind test.
func TestV223TestKind(t *testing.T) {
	if RunKind(TestPrefix) != RunKindTest || RunKindTest != "test" || KindTest != "test" {
		t.Error("RunKind")
	}
	if RunKind(DeployPrefix) != RunKindDeploy || RunKind(LandPrefix) != RunKindLand || RunKind("wgo") != RunKindPlan {
		t.Error("the other kinds changed")
	}
}
