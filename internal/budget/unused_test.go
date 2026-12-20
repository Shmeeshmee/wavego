package budget

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// run is a history line of project at hour h whose one package inlined used and unused.
func run(project string, h int, used, unused []string) store.HistoryLine {
	return store.HistoryLine{RunSummary: core.RunSummary{ID: fmt.Sprintf("%s-%d", project, h), Project: project,
		Started: time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC)},
		Packages: []store.HistoryPkg{{ID: "1.1", InlinedUsed: used, InlinedUnused: unused}}}
}

func list(s ...string) []string { return s }

// TestUnusedReads (SPEC U1): a file unused in 3 of the last 3 runs that inlined it is named, a line range of
// it still matches; one unused in 2 of 3, or used once, is not; a project with fewer than 3 runs never is.
func TestUnusedReads(t *testing.T) {
	const a, b, c = "internal/a.go", "internal/b.go", "internal/c.go"
	runs := []store.HistoryLine{
		// Listed out of order: the newest runs are by their start, not their place in the file.
		run("p", 4, list(b), list(a, c)),
		run("p", 1, list(a), list(b)), // a used, but before the last three runs that inlined it
		run("p", 2, list(), list(a, b, c)),
		run("p", 3, list(), list(a, b)),
		run("p", 5, list(), list("other.go")), // inlined none of them: does not count
		run("q", 6, list(a, b, c), list()),    // another project
	}
	reads := map[core.PackageID][]string{
		"1.1": {a, b},
		"1.2": {a + ":10-40", "./" + a, c, "missing.go"},
	}
	got := UnusedReads("p", runs, reads)
	want := map[core.PackageID][]string{"1.1": {a}, "1.2": {a}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	// c was inlined in only 2 runs of p, b was used in one of its last 3: neither named.
	if got := UnusedReads("p", runs, map[core.PackageID][]string{"1.1": {b, c}}); len(got) != 0 {
		t.Errorf("b, c: %v", got)
	}
	// Unused in 2 of the last 3: the newest run used it.
	two := []store.HistoryLine{run("p", 1, nil, list(a)), run("p", 2, nil, list(a)), run("p", 3, list(a), nil)}
	if got := UnusedReads("p", two, map[core.PackageID][]string{"1.1": {a}}); len(got) != 0 {
		t.Errorf("2 of 3: %v", got)
	}
	// Used by another package of a run: that run used it.
	shared := []store.HistoryLine{run("p", 1, nil, list(a)), run("p", 2, nil, list(a)), run("p", 3, nil, list(a))}
	shared[1].Packages = append(shared[1].Packages, store.HistoryPkg{ID: "1.2", InlinedUsed: list(a)})
	if got := UnusedReads("p", shared, map[core.PackageID][]string{"1.1": {a}}); len(got) != 0 {
		t.Errorf("used by another package: %v", got)
	}
	// Fewer than 3 runs: never named, even unused in both.
	if got := UnusedReads("p", shared[:2], map[core.PackageID][]string{"1.1": {a}}); len(got) != 0 {
		t.Errorf("2 runs: %v", got)
	}
	shared[1].Packages = shared[1].Packages[:1]
	if got := UnusedReads("p", shared, map[core.PackageID][]string{"1.1": {a}}); !reflect.DeepEqual(got, map[core.PackageID][]string{"1.1": {a}}) {
		t.Errorf("3 of 3: %v", got)
	}
}

type memSrc map[string][]byte

func (m memSrc) Kind() string             { return core.PlanStore }
func (m memSrc) Name() string             { return "p" }
func (m memSrc) Path() string             { return "/plans/p" }
func (m memSrc) Files() ([]string, error) { return nil, nil }
func (m memSrc) ReadFile(n string) ([]byte, error) {
	if d, ok := m[n]; ok {
		return d, nil
	}
	return nil, fmt.Errorf("%s: not found", n)
}

// TestUnusedWarnings: the warnings name each package's unused Reads entries in plan order, with SPEC U1's text.
func TestUnusedWarnings(t *testing.T) {
	impl := "# Plan\n\n### 1.1 One\n\n- **Reads:** `SPEC.md` (U1); `internal/a.go:10-20`,\n  `internal/b.go`\n- **Do:** see `internal/c.go`.\n\n" +
		"### 1.2 Two\n\n- **Do:** nothing read.\n"
	src := memSrc{"IMPLEMENTATION_PLAN.md": []byte(impl)}
	p := &core.Plan{Packages: []core.Package{{ID: "1.1"}, {ID: "1.2"}}}
	if got := PlanReads(src, p); !reflect.DeepEqual(got["1.1"], []string{"SPEC.md", "internal/a.go:10-20", "internal/b.go"}) || len(got["1.2"]) != 0 {
		t.Errorf("reads %q", got)
	}
	all := list("internal/a.go", "internal/b.go", "internal/c.go")
	runs := []store.HistoryLine{run("p", 1, nil, all), run("p", 2, nil, all), run("p", 3, list("internal/b.go"), list("internal/a.go", "internal/c.go"))}
	want := []string{"package 1.1: internal/a.go was inlined and never used in the last 3 runs; name a line range or drop it"}
	if got := UnusedWarnings(src, p, "p", runs); !reflect.DeepEqual(got, want) {
		t.Errorf("warnings %q", got)
	}
	if got := UnusedWarnings(src, p, "p", runs[:2]); len(got) != 0 {
		t.Errorf("2 runs: %q", got)
	}
}
