package land

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// TestMergeByRepoListed: a repository land.merge_by_repo lists merges with its method, not land.merge.
func TestMergeByRepoListed(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.Merge = "squash"
	w.cfg.Land.MergeByRepo = map[string]string{w.repo.root: "rebase"}
	w.pr(3, "feat/a", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []forgetest.Merge{{Number: 3, Method: "rebase", DeleteBranch: true}}; !reflect.DeepEqual(w.forge.Merged, want) {
		t.Fatalf("merged %+v", w.forge.Merged)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged || f.Reason != "merged with rebase" {
		t.Fatalf("%+v", f)
	}
}

// TestMergeByRepoUnlisted: a repository the list does not name merges with land.merge.
func TestMergeByRepoUnlisted(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.Merge = "merge"
	w.cfg.Land.MergeByRepo = map[string]string{"/elsewhere/app": "rebase"}
	w.pr(3, "feat/a", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	if _, err := w.land(Options{PRs: []int{3}}); err != nil {
		t.Fatal(err)
	}
	if want := []forgetest.Merge{{Number: 3, Method: "merge", DeleteBranch: true}}; !reflect.DeepEqual(w.forge.Merged, want) {
		t.Fatalf("merged %+v", w.forge.Merged)
	}
}

// TestMergeByRepoStacked: a pull request others are stacked on still merges with a merge commit and keeps its
// branch; the one on top takes the listed method.
func TestMergeByRepoStacked(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.MergeByRepo = map[string]string{w.repo.root: "rebase"}
	w.pr(12, "feat/upper", "feat/lower")
	w.pr(11, "feat/lower", "main")
	for _, n := range []int{11, 12} {
		w.decide(n, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	}
	if _, err := w.land(Options{PRs: []int{12, 11}}); err != nil {
		t.Fatal(err)
	}
	want := []forgetest.Merge{{Number: 11, Method: "merge", DeleteBranch: false}, {Number: 12, Method: "rebase", DeleteBranch: true}}
	if !reflect.DeepEqual(w.forge.Merged, want) {
		t.Fatalf("merged %+v, want %+v", w.forge.Merged, want)
	}
}

// TestMergeByRepoDryRun: the dry run names the method of each pull request and where it comes from.
func TestMergeByRepoDryRun(t *testing.T) {
	w := newWorld(t)
	w.cfg.Land.MergeByRepo = map[string]string{w.repo.root: "merge"}
	w.pr(12, "feat/upper", "main")
	w.pr(4, "feat/b", "main")
	w.pr(5, "feat/c", "main")
	w.decide(12, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	w.decide(4, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
		Fix: []core.Comment{comment("c1", "t1", "octo-reviewer")}})
	if _, err := w.land(Options{All: true, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	out := w.out.String()
	for _, s := range []string{"  would merge #12 (merge commit, from land.merge_by_repo)\n",
		"  would merge #4 (merge commit, from land.merge_by_repo)\n"} {
		if !strings.Contains(out, s) {
			t.Fatalf("lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "would merge #5") {
		t.Fatalf("a skipped pull request has a merge line:\n%s", out)
	}

	w2 := newWorld(t)
	w2.cfg.Land.Merge = "rebase"
	w2.pr(3, "feat/a", "main")
	w2.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	if _, err := w2.land(Options{All: true, DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if out := w2.out.String(); !strings.Contains(out, "  would merge #3 (rebase, from land.merge)\n") {
		t.Fatalf("unlisted:\n%s", out)
	}
	w3 := newWorld(t)
	w3.pr(3, "feat/a", "main")
	w3.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	if _, err := w3.land(Options{All: true, DryRun: true, NoMerge: true}); err != nil {
		t.Fatal(err)
	}
	if out := w3.out.String(); strings.Contains(out, "would merge #3") {
		t.Fatalf("--no-merge:\n%s", out)
	}
}

// TestMergeMethodRefused: when GitHub refuses the method, the pull request is left with the reason that says
// what to change; no conflict round, no other merge.
func TestMergeMethodRefused(t *testing.T) {
	for _, msg := range []string{"GraphQL: Merge commits are not allowed on this repository. (mergePullRequest)",
		"GraphQL: Squash merges are not allowed on this repository. (mergePullRequest)"} {
		w := newWorld(t)
		w.cfg.Land.MergeByRepo = map[string]string{w.repo.root: "merge"}
		w.pr(3, "feat/a", "main")
		w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
		w.forge.Errs["Merge 3"] = errors.New(msg)
		id, err := w.land(Options{PRs: []int{3}})
		if err != nil {
			t.Fatal(err)
		}
		f := w.final(id, 3)
		want := "the repository does not allow merge merges; change land.merge_by_repo or the repository's settings"
		if f.Verdict != core.VerdictLeft || f.Reason != want {
			t.Fatalf("%s: %+v", msg, f)
		}
		if w.launch.starts(3) != 0 || len(w.calls("Merge")) != 1 {
			t.Fatalf("sessions %d calls %v", w.launch.starts(3), w.forge.CallLog())
		}
	}
}

func TestMethodRefusal(t *testing.T) {
	for msg, want := range map[string]bool{
		"Rebase merges are not allowed on this repository.":             true,
		"Merge method squash merging is not allowed on this repository": true,
		"merge conflict between base and head":                          false,
		"required status check \"test\" is expected":                    false,
	} {
		if methodRefusal(msg) != want {
			t.Errorf("%q: %v", msg, !want)
		}
	}
}
