package graph

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

type (
	pid   = core.PackageID
	times = map[pid]time.Duration
	set   = map[pid]bool
)

// parse reads "a; b: a; c: a b" as nodes: an id and what it waits on.
func parse(s string) []Node {
	var out []Node
	for _, part := range strings.Split(s, ";") {
		id, after, _ := strings.Cut(part, ":")
		n := Node{ID: pid(strings.TrimSpace(id))}
		for _, a := range strings.Fields(after) {
			n.After = append(n.After, pid(a))
		}
		out = append(out, n)
	}
	return out
}

func mustNew(t *testing.T, s string) *Graph {
	t.Helper()
	g, err := New(parse(s))
	if err != nil {
		t.Fatalf("New(%q): %v", s, err)
	}
	return g
}

func ids(s string) []pid {
	var out []pid
	for _, f := range strings.Fields(s) {
		out = append(out, pid(f))
	}
	return out
}

func setOf(s string) set {
	out := set{}
	for _, id := range ids(s) {
		out[id] = true
	}
	return out
}

// mins reads "a=10 b=4" as minutes.
func mins(s string) times {
	out := times{}
	for _, f := range strings.Fields(s) {
		id, n, _ := strings.Cut(f, "=")
		d, err := time.ParseDuration(n + "m")
		if err != nil {
			panic(err)
		}
		out[pid(id)] = d
	}
	return out
}

func wantIDs(t *testing.T, what string, got []pid, want string) {
	t.Helper()
	if !slices.Equal(got, ids(want)) {
		t.Errorf("%s = %v, want [%s]", what, got, want)
	}
}

func wantTimes(t *testing.T, what string, got times, want string) {
	t.Helper()
	if !maps.Equal(got, mins(want)) {
		t.Errorf("%s = %v, want %v", what, got, mins(want))
	}
}

func TestShapes(t *testing.T) {
	tests := []struct {
		name, nodes, est, merged, started string
		ready, chain, longest             string
		columns                           map[pid]int
	}{
		{
			name: "line", nodes: "a; b: a; c: b", est: "a=1 b=2 c=3",
			ready: "a", chain: "a=6 b=5 c=3", longest: "a b c",
			columns: map[pid]int{"a": 0, "b": 1, "c": 2},
		},
		{
			name: "line written backwards", nodes: "c: b; b: a; a", est: "a=1 b=2 c=3",
			ready: "a", chain: "a=6 b=5 c=3", longest: "a b c",
			columns: map[pid]int{"a": 0, "b": 1, "c": 2},
		},
		{
			name: "diamond", nodes: "a; b: a; c: a; d: b c", est: "a=1 b=2 c=5 d=1",
			ready: "a", chain: "a=7 b=3 c=6 d=1", longest: "a c d",
			columns: map[pid]int{"a": 0, "b": 1, "c": 1, "d": 2},
		},
		{
			name: "diamond, one side merged", nodes: "a; b: a; c: a; d: b c", est: "a=1 b=2 c=5 d=1", merged: "a c",
			ready: "b", chain: "b=3 d=1", longest: "b d",
			columns: map[pid]int{"a": 0, "b": 1, "c": 1, "d": 2},
		},
		{
			name: "right of the deepest", nodes: "a; b: a; c: a b", est: "a=1 b=1 c=1",
			ready: "a", chain: "a=3 b=2 c=1", longest: "a b c",
			columns: map[pid]int{"a": 0, "b": 1, "c": 2},
		},
		{
			name: "two unconnected parts", nodes: "a; x; b: a; y: x", est: "a=1 b=1 x=2 y=3",
			ready: "a x", chain: "a=2 b=1 x=5 y=3", longest: "x y",
			columns: map[pid]int{"a": 0, "b": 1, "x": 0, "y": 1},
		},
		{
			name: "started is not ready", nodes: "a; x; b: a; y: x", est: "a=1 b=1 x=2 y=3", merged: "a", started: "x",
			ready: "b", chain: "b=1 x=5 y=3", longest: "x y",
			columns: map[pid]int{"a": 0, "b": 1, "x": 0, "y": 1},
		},
		{
			name: "equal chains", nodes: "a; b; c: b; d: a", est: "a=2 b=2 c=2 d=2",
			ready: "a b", chain: "a=4 b=4 c=2 d=2", longest: "a d",
			columns: map[pid]int{"a": 0, "b": 0, "c": 1, "d": 1},
		},
		{
			name: "no estimates", nodes: "b: a; a", est: "",
			ready: "a", chain: "a=0 b=0", longest: "a b",
			columns: map[pid]int{"a": 0, "b": 1},
		},
		{
			name: "all merged", nodes: "a; b: a", est: "a=1 b=1", merged: "a b",
			columns: map[pid]int{"a": 0, "b": 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := mustNew(t, tt.nodes)
			est, merged := mins(tt.est), setOf(tt.merged)
			wantIDs(t, "Ready", g.Ready(merged, setOf(tt.started)), tt.ready)
			wantTimes(t, "Chain", g.Chain(est, merged), tt.chain)
			wantIDs(t, "Longest", g.Longest(est, merged), tt.longest)
			if got := g.Columns(); !maps.Equal(got, tt.columns) {
				t.Errorf("Columns = %v, want %v", got, tt.columns)
			}
		})
	}
}

func TestHeldUpAndAncestors(t *testing.T) {
	g := mustNew(t, "e: d; a; b: a; c: a; d: b c; x; y: x")
	wantIDs(t, "HeldUp(a)", g.HeldUp("a", nil), "e b c d")
	wantIDs(t, "HeldUp(b)", g.HeldUp("b", setOf("a c")), "e d")
	wantIDs(t, "HeldUp(a), b merged", g.HeldUp("a", setOf("b")), "e c d")
	wantIDs(t, "HeldUp of a merged one", g.HeldUp("a", setOf("a")), "")
	wantIDs(t, "HeldUp(e)", g.HeldUp("e", nil), "")
	wantIDs(t, "HeldUp of an unknown one", g.HeldUp("nope", nil), "")
	wantIDs(t, "Ancestors(e)", g.Ancestors("e"), "a b c d")
	wantIDs(t, "Ancestors(y)", g.Ancestors("y"), "x")
	wantIDs(t, "Ancestors(a)", g.Ancestors("a"), "")
}

func TestNewRefuses(t *testing.T) {
	tests := []struct{ name, nodes, want string }{
		{"unknown", "a; b: a 9.9; c: 8.8", "package b waits on 9.9, which is not in the plan; package c waits on 8.8, which is not in the plan"},
		{"itself", "a; b: b", "package b waits on itself"},
		{"twice", "a; b; a", "package a is in the plan twice"},
		{"cycle of two", "a: b; b: a", "the packages wait on each other in a circle: a after b after a"},
		{
			"cycle of three, with one before and one behind", "z: c; r; a: c r; b: a; c: b",
			"the packages wait on each other in a circle: a after c after b after a",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, err := New(parse(tt.nodes))
			if err == nil || err.Error() != tt.want || g != nil {
				t.Errorf("New = %v, %v, want the error %q", g, err, tt.want)
			}
		})
	}
	g := mustNew(t, "a; b: a a")
	if got := g.Chain(mins("a=1 b=1"), nil)["a"]; got != 2*time.Minute {
		t.Errorf("an id twice in one After: score of a = %v", got)
	}
}

func TestFromPlan(t *testing.T) {
	g, err := FromPlan(&core.Plan{Packages: []core.Package{{ID: "0.2"}, {ID: "0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	wantIDs(t, "Ready", g.Ready(nil, nil), "0.2 0.1")

	type row struct {
		ID    pid
		After []pid
	}
	wantIDs(t, "afterOf", afterOf(row{ID: "b", After: ids("a c")}), "a c")
	wantIDs(t, "afterOf without the field", afterOf(struct{ ID pid }{"b"}), "")
}

// By time, never by the number of packages: ten short ones behind "many" weigh less than one long follower.
func TestLongBeforeMany(t *testing.T) {
	s, est := "many; long; last: long", mins("many=5 long=20 last=20")
	for i := range 10 {
		id := fmt.Sprintf("s%d", i)
		s += "; " + id + ": many"
		est[pid(id)] = time.Minute
	}
	g := mustNew(t, s)
	score := g.Chain(est, nil)
	if score["many"] != 6*time.Minute || score["long"] != 40*time.Minute {
		t.Errorf("scores: many %v, long %v", score["many"], score["long"])
	}
	if n := len(g.HeldUp("many", nil)); n != 10 {
		t.Errorf("many holds up %d", n)
	}
	wantIDs(t, "Longest", g.Longest(est, nil), "long last")
	if _, start := g.Simulate(est, 1, 0); start["long"] != 0 || start["many"] != 40*time.Minute {
		t.Errorf("long starts at %v, many at %v", start["long"], start["many"])
	}
}

func TestSimulate(t *testing.T) {
	tests := []struct {
		name, nodes, est string
		lanes            int
		merge            time.Duration
		total            time.Duration
		start            string
	}{
		{
			// Scores: a 15, b 12, c 8, d 5, e 5. a and b start; b ends at 4 and merges until 6, so its lane
			// goes to e (4 to 9), and c, ready at 6, waits for a lane until 9 (9 to 12). Merges: e 9 to 11;
			// a ended at 10, 11 to 13; c ended at 12, 13 to 15. d runs 15 to 20 and merges until 22.
			name: "worked by hand", nodes: "a; b; c: b; d: a c; e", est: "a=10 b=4 c=3 d=5 e=5",
			lanes: 2, merge: 2 * time.Minute, total: 22 * time.Minute, start: "a=0 b=0 c=9 d=15 e=4",
		},
		{
			// a merges from 1 to 6; b and c end meanwhile and go together from 6 to 11.
			name: "waiting ones merge together", nodes: "a; b; c; d: c", est: "a=1 b=2 c=3 d=1",
			merge: 5 * time.Minute, total: 17 * time.Minute, start: "a=0 b=0 c=0 d=11",
		},
		{
			name: "merged at once, one lane", nodes: "x; a; b: a", est: "x=3 a=1 b=9",
			lanes: 1, total: 13 * time.Minute, start: "a=0 b=1 x=10",
		},
		{
			name: "equal scores in the plan's order", nodes: "b; a; c", est: "a=1 b=1 c=1",
			lanes: 1, total: 3 * time.Minute, start: "b=0 a=1 c=2",
		},
		{
			name: "no estimates", nodes: "a; b: a", lanes: 1, merge: time.Minute, total: 2 * time.Minute, start: "a=0 b=1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			total, start := mustNew(t, tt.nodes).Simulate(mins(tt.est), tt.lanes, tt.merge)
			if total != tt.total {
				t.Errorf("total = %v, want %v", total, tt.total)
			}
			wantTimes(t, "start", start, tt.start)
		})
	}
	g, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if total, start := g.Simulate(nil, 3, time.Minute); total != 0 || len(start) != 0 {
		t.Errorf("empty: %v, %v", total, start)
	}
}

// On random graphs: never shorter than the longest chain, the sum with one lane, never more at once than the
// lanes, and nothing before what it waits on.
func TestSimulateBounds(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 300 {
		n := 1 + r.Intn(12)
		nodes, est := make([]Node, n), times{}
		var sum time.Duration
		for i := range nodes {
			nodes[i].ID = pid(fmt.Sprint(i))
			for j := range i {
				if r.Intn(4) == 0 {
					nodes[i].After = append(nodes[i].After, pid(fmt.Sprint(j)))
				}
			}
			est[nodes[i].ID] = time.Duration(r.Intn(20)) * time.Minute
			sum += est[nodes[i].ID]
		}
		r.Shuffle(n, func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })
		g, err := New(nodes)
		if err != nil {
			t.Fatal(err)
		}
		var longest time.Duration
		for _, id := range g.Longest(est, nil) {
			longest += est[id]
		}
		if one, _ := g.Simulate(est, 1, 0); one != sum {
			t.Fatalf("%v: one lane takes %v, the sum is %v", nodes, one, sum)
		}
		lanes, merge := r.Intn(5), time.Duration(r.Intn(3))*time.Minute
		total, start := g.Simulate(est, lanes, merge)
		if total < longest+merge || len(start) != n {
			t.Fatalf("%v: %v with %d starts, the longest chain is %v", nodes, total, len(start), longest)
		}
		for _, nd := range nodes {
			for _, a := range nd.After {
				if start[nd.ID] < start[a]+est[a]+merge {
					t.Fatalf("%v: %s starts at %v, before %s is merged", nodes, nd.ID, start[nd.ID], a)
				}
			}
			at := 0
			for id, s := range start {
				if s <= start[nd.ID] && start[nd.ID] < s+est[id] {
					at++
				}
			}
			if lanes > 0 && at > lanes {
				t.Fatalf("%v: %d at once on %d lanes", nodes, at, lanes)
			}
		}
	}
}
