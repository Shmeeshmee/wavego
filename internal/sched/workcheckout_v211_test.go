package sched

import (
	"slices"
	"testing"
)

// TestRunnerWorksInRootUntilV211Start: newRunner sets the run checkout to the main checkout (batch 1 of v2.11
// changes nothing), and workRepo is the repository at the run checkout.
func TestRunnerWorksInRootUntilV211Start(t *testing.T) {
	f := &fakeRepo{root: t.TempDir(), worktrees: map[string]bool{}}
	r := newRunner(Deps{Repo: f}, Options{})
	if r.work != r.root || r.root != f.root {
		t.Fatalf("work %q root %q", r.work, r.root)
	}
	if r.workRepo() != f || !slices.Equal(f.at, []string{f.root}) {
		t.Fatalf("workRepo asked At for %v", f.at)
	}
	r.work = "/elsewhere"
	r.workRepo()
	if f.at[len(f.at)-1] != "/elsewhere" {
		t.Fatalf("workRepo asked At for %v", f.at)
	}
}
