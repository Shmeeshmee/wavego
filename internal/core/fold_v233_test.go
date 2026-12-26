package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func init() {
	for _, typ := range []string{EvPkgMerged, EvJoinStarted, EvJoinFinished} {
		v12Events[typ] = true
	}
}

// graphEvents is a graph run of four packages with two joins, the second of which fails.
func graphEvents() []Event {
	cost := func(d float64) Usage { return Usage{Input: 10, CostUSD: d} }
	return []Event{
		ev(0, EvRunStarted, 0, "", RunStartedData{ID: "wgo-1", Project: "example-app", Repo: "/r", Prefix: "wgo", Max: 3,
			Batches: [][]PackageID{{"1", "2", "3", "4"}},
			Graph:   map[PackageID][]PackageID{"1": nil, "2": nil, "3": {"1", "2"}, "4": {"3"}}}),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1", "2", "3", "4"}, BaseHead: "h0"}),
		ev(2, EvPkgWorktree, 1, "1", PkgWorktreeData{Path: "/w/1", Base: "h0", Created: true}),
		ev(2, EvPkgWorktree, 1, "2", PkgWorktreeData{Path: "/w/2", Base: "h0", Created: true}),
		ev(3, EvSessionStarted, 1, "1", SessionStartedData{Kind: KindPackage}),
		ev(3, EvSessionStarted, 1, "2", SessionStartedData{Kind: KindPackage}),
		ev(13, EvSessionExited, 1, "1", SessionExitedData{DurationMS: 10000, Usage: cost(1)}),
		ev(14, EvPkgFinalized, 1, "1", PkgFinalizedData{Verdict: VerdictDone, Commit: "c1"}),
		ev(15, EvPkgMerged, 1, "1", PkgMergedData{Commit: "c1", Head: "h1", By: MergedByCode}),
		ev(23, EvSessionExited, 1, "2", SessionExitedData{DurationMS: 20000, Usage: cost(2)}),
		ev(24, EvPkgFinalized, 1, "2", PkgFinalizedData{Verdict: VerdictDone, Commit: "c2"}),
		// join 1 is resumed once after a rate limit.
		ev(25, EvJoinStarted, 1, JoinPkg(1), JoinStartedData{K: 1, Packages: []PackageID{"2"}, Why: JoinConflict, Notes: 1, PreHead: "h1"}),
		ev(26, EvPkgQueued, 1, JoinPkg(1), PkgQueuedData{}),
		ev(27, EvPkgAdmitted, 1, JoinPkg(1), PkgAdmittedData{}),
		ev(28, EvSessionStarted, 1, JoinPkg(1), SessionStartedData{Kind: KindIntegration, Model: "m"}),
		ev(33, EvSessionExited, 1, JoinPkg(1), SessionExitedData{DurationMS: 5000, Usage: cost(0.5), RateLimited: true}),
		ev(40, EvSessionStarted, 1, JoinPkg(1), SessionStartedData{Kind: KindIntegration, Model: "m", Resumed: true}),
		ev(41, EvMemPeak, 1, JoinPkg(1), MemPeakData{CgroupBytes: 7}),
		ev(47, EvSessionExited, 1, JoinPkg(1), SessionExitedData{DurationMS: 7000, Usage: cost(0.25)}),
		ev(48, EvPkgMerged, 1, "2", PkgMergedData{Commit: "c2", Head: "h2", By: string(JoinPkg(1))}),
		ev(49, EvJoinFinished, 1, JoinPkg(1), JoinFinishedData{K: 1, OK: true, Head: "h2"}),
		ev(50, EvPkgWorktree, 1, "3", PkgWorktreeData{Path: "/w/3", Base: "h2", Created: true}),
		ev(51, EvPkgFinalized, 1, "3", PkgFinalizedData{Verdict: VerdictDone, Commit: "c3"}),
		ev(52, EvJoinStarted, 1, JoinPkg(2), JoinStartedData{K: 2, Packages: []PackageID{"3"}, Why: JoinCheck, PreHead: "h2"}),
		ev(53, EvSessionStarted, 1, JoinPkg(2), SessionStartedData{Kind: KindIntegration}),
		ev(56, EvSessionExited, 1, JoinPkg(2), SessionExitedData{DurationMS: 3000, Usage: cost(0.125)}),
		ev(57, EvJoinFinished, 1, JoinPkg(2), JoinFinishedData{K: 2, OK: false, Head: "h2", Reason: "the check stays red"}),
	}
}

func TestV233FoldGraph(t *testing.T) {
	s := Fold(graphEvents())
	at := func(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }
	if len(s.Batches) != 1 || len(s.Batches[0].Packages) != 4 || s.Batches[0].Integration != nil {
		t.Fatalf("batches %+v", s.Batches)
	}
	for _, w := range []struct {
		id     PackageID
		status string
		base   string
		merged time.Time
		after  []PackageID
	}{
		{"1", PkgDone, "h0", at(15), nil},
		{"2", PkgDone, "h0", at(48), nil},
		{"3", PkgDone, "h2", time.Time{}, []PackageID{"1", "2"}},
		{"4", PkgPending, "", time.Time{}, []PackageID{"3"}},
	} {
		p := s.Pkg(w.id)
		if p.Status != w.status || p.Base != w.base || p.Merged == w.merged.IsZero() || !p.MergedAt.Equal(w.merged) || !slices.Equal(p.After, w.after) {
			t.Errorf("package %s: %+v", w.id, p)
		}
	}
	js := s.Batches[0].Joins
	if len(js) != 2 {
		t.Fatalf("joins %+v", js)
	}
	one, two := js[0], js[1]
	if one.K != 1 || one.Status != JoinDone || one.Why != JoinConflict || one.PreHead != "h1" || one.Head != "h2" ||
		one.Reason != "" || !slices.Equal(one.Packages, []PackageID{"2"}) {
		t.Errorf("join 1: %+v", one)
	}
	// Both sessions of join 1 count, not the wait between them.
	if ss := one.Session; ss.Model != "m" || ss.PeakBytes != 7 || ss.Usage.CostUSD != 0.75 || ss.Total(at(999)) != 12*time.Second {
		t.Errorf("join 1's session: %+v, total %v", ss, ss.Total(at(999)))
	}
	if two.K != 2 || two.Status != JoinFailed || two.Why != JoinCheck || two.Reason != "the check stays red" || two.Session.Total(at(999)) != 3*time.Second {
		t.Errorf("join 2: %+v", two)
	}
	if u := s.Usage(); u.CostUSD != 3.875 || u.Input != 50 {
		t.Errorf("usage %+v", u)
	}
	if s.Outcome.FailedIntegrations != 1 || s.Outcome.Resumes != 1 {
		t.Errorf("outcome %+v", s.Outcome)
	}
	if len(s.Graph) != 4 {
		t.Errorf("graph %v", s.Graph)
	}
}

// TestV233JoinCutOff: a join whose run ended under it stays running and its time stands still; one resumed
// under the same number is one join.
func TestV233JoinCutOff(t *testing.T) {
	events := append(graphEvents()[:15:15], ev(30, EvRunFinished, 0, "", RunFinishedData{Status: RunInterrupted}))
	s := Fold(events)
	j := s.Batches[0].Joins[0]
	if j.Status != JoinRunning || j.Session.Total(t0.Add(time.Hour)) != 2*time.Second {
		t.Fatalf("%+v, total %v", j, j.Session.Total(t0.Add(time.Hour)))
	}
	events = append(events, ev(60, EvJoinStarted, 1, JoinPkg(1), JoinStartedData{K: 1, Why: JoinConflict, PreHead: "h1"}),
		ev(61, EvJoinFinished, 1, JoinPkg(1), JoinFinishedData{K: 1, OK: true, Head: "h2"}))
	if js := Fold(events).Batches[0].Joins; len(js) != 1 || js[0].Status != JoinDone || js[0].Head != "h2" {
		t.Fatalf("%+v", js)
	}
}

func TestV233JoinPkg(t *testing.T) {
	if JoinPkg(2) != "join-2" {
		t.Error(JoinPkg(2))
	}
	for id, want := range map[PackageID]int{"join-1": 1, "join-12": 12, "join-0": 0, "join-01": 0, "join-+1": 0, "join-": 0, "join-x": 0, "batch-1": 0, "1.1": 0, "": 0} {
		if k, ok := JoinOf(id); k != want || ok != (want > 0) {
			t.Errorf("%q: %d %v, want %d", id, k, ok, want)
		}
	}
}

// TestV233OldEventsFoldAsBefore: testdata/events-v2.32.jsonl is a run with batches as v2.32 wrote it, one of its
// packages named like a join; state-v2.32.golden is the state v2.32 folded it to. The new fields stay empty.
func TestV233OldEventsFoldAsBefore(t *testing.T) {
	raw, err := os.ReadFile("testdata/events-v2.32.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	for sc := bufio.NewScanner(bytes.NewReader(raw)); sc.Scan(); {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	s := Fold(events)
	if s.Graph != nil {
		t.Errorf("graph %v", s.Graph)
	}
	if !reflect.DeepEqual(s.Shared, SharedState{}) {
		t.Errorf("shared %+v", s.Shared)
	}
	for _, b := range s.Batches {
		if b.Joins != nil {
			t.Errorf("batch %d has joins %+v", b.N, b.Joins)
		}
		for _, p := range b.Packages {
			if p.Base != "" || p.Merged || !p.MergedAt.IsZero() || p.After != nil || p.Containers.State != "" {
				t.Errorf("package %s: %+v", p.ID, p)
			}
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	golden, err := os.ReadFile("testdata/state-v2.32.golden")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}
	delete(got, "Graph")
	delete(got, "Shared")
	for _, b := range got["Batches"].([]any) {
		b := b.(map[string]any)
		delete(b, "Joins")
		for _, p := range b["Packages"].([]any) {
			for _, k := range []string{"Base", "Merged", "MergedAt", "After", "Containers"} {
				delete(p.(map[string]any), k)
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the state changed:\n got %v\nwant %v", got, want)
	}
}

// TestV233NewFieldsLeftOut: what a run with batches writes has none of the new fields.
func TestV233NewFieldsLeftOut(t *testing.T) {
	for _, v := range []any{RunStartedData{}, PkgWorktreeData{}, LeaseRequest{}} {
		b, _ := json.Marshal(v)
		for _, k := range []string{`"graph"`, `"base"`, `"Score"`} {
			if strings.Contains(string(b), k) {
				t.Errorf("%T writes %s: %s", v, k, b)
			}
		}
	}
}
