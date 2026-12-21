package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

// TestRerunFailedThroughForge: a re-run gives the failed checks of that run their Rerun state at once (a
// check with none fails again, and a second re-run fails it), leaves other runs alone, records a change per
// run, and an unknown run is refused.
func TestRerunFailedThroughForge(t *testing.T) {
	dir := fixture(t)
	writeJSON(t, dir, prFile(2), PR{Number: 2, Title: "Flaky", Author: "octo-user", Head: "feat/demo-b", Base: "main",
		HeadSHA: "def", Checks: []Check{
			{Name: "test", State: "fail", RunID: "71", Rerun: "pass"},
			{Name: "lint", State: "fail", RunID: "72"},
			{Name: "build", State: "pass", RunID: "73"},
		}})
	f := forge.New(t.TempDir(), inProcess{dir})
	if err := f.RerunFailed([]string{"71", "72", "71"}); err != nil {
		t.Fatal(err)
	}
	checks, err := f.Checks(2)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range checks {
		got[c.Name] = c.State
	}
	if got["test"] != core.CheckPass || got["lint"] != core.CheckFail || got["build"] != core.CheckPass {
		t.Fatalf("checks after the re-run %v, want test passed, lint failed again, build untouched", got)
	}
	var reruns []string
	for _, c := range changes(t, dir) {
		if c.Op == "rerun" {
			reruns = append(reruns, c.Run)
		}
	}
	if len(reruns) != 2 || reruns[0] != "71" || reruns[1] != "72" {
		t.Fatalf("rerun changes %v, want 71 and 72 once each", reruns)
	}
	var p PR
	if err := (&fake{dir: dir}).readJSON(prFile(2), &p); err != nil {
		t.Fatal(err)
	}
	if p.Checks[0].Rerun != "" {
		t.Errorf("the re-run did not use up the Rerun state: %+v", p.Checks[0])
	}
	if err := f.RerunFailed([]string{"99"}); err == nil {
		t.Error("a re-run of an unknown run passed")
	}
}

// TestBaseChecksAndBehindThroughForge: the check runs of a commit come from commit-checks.json, by commit
// or by a branch's head in the remote, with the Then ones from read After on; a commit with no entry has
// none. Behind answers BEHIND from merge_state, else the compare of the remote's heads; an update of the
// branch clears merge_state and puts in the AfterUpdate checks.
func TestBaseChecksAndBehindThroughForge(t *testing.T) {
	gitEnv(t)
	remote := remoteWith(t, map[string]string{"feat/demo-a": "a.txt"})
	t.Setenv(RemoteEnv, remote)
	dir := fixture(t)
	main := gitIn(t, filepath.Dir(remote), "--git-dir", remote, "rev-parse", "refs/heads/main")
	writeJSON(t, dir, "commit-checks.json", []CommitChecks{{Ref: "main",
		Checks: []Check{{Name: "test", State: "fail", RunID: "81"}, {Name: "lint", State: "pass", RunID: "82"}},
		After:  2, Then: []Check{{Name: "test", State: "pass", RunID: "83"}}}})
	writeJSON(t, dir, prFile(1), PR{Number: 1, Title: "Add a", Author: "octo-user", Head: "feat/demo-a", Base: "main",
		Checks: []Check{{Name: "test", State: "fail", RunID: "91"}}, AfterUpdate: []Check{{Name: "test", State: "pass", RunID: "92"}}})
	f := forge.New(t.TempDir(), inProcess{dir})

	base, err := f.BaseChecks(main)
	if err != nil {
		t.Fatal(err)
	}
	if len(base) != 2 || base[0].Name != "test" || base[0].State != core.CheckFail || base[0].RunID != "81" ||
		base[1].State != core.CheckPass {
		t.Fatalf("first read of the base's checks %+v, want test failed (run 81), lint passed", base)
	}
	if base, err = f.BaseChecks(main); err != nil || len(base) != 1 || base[0].State != core.CheckPass {
		t.Fatalf("second read %+v, %v, want the Then checks: test passed", base, err)
	}
	if base, err = f.BaseChecks("0123456789abcdef0123456789abcdef01234567"); err != nil || len(base) != 0 {
		t.Fatalf("a commit with no entry: %+v, %v, want no checks", base, err)
	}

	behind, head, err := f.Behind(1)
	if err != nil || behind || head != main {
		t.Fatalf("Behind(1) = %v, %q, %v; want up to date with base head %s", behind, head, err, main)
	}
	// The base moves on: the compare says the head is one behind.
	work := filepath.Join(t.TempDir(), "work")
	gitIn(t, filepath.Dir(work), "clone", "-q", remote, work)
	if err := os.WriteFile(filepath.Join(work, "b.txt"), []byte("on main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, work, "add", "-A")
	gitIn(t, work, "commit", "-q", "-m", "on main")
	gitIn(t, work, "push", "-q", "origin", "main")
	moved := gitIn(t, work, "rev-parse", "HEAD")
	if behind, head, err = f.Behind(1); err != nil || !behind || head != moved {
		t.Fatalf("Behind(1) after main moved = %v, %q, %v; want behind with base head %s", behind, head, err, moved)
	}

	// merge_state BEHIND is enough on its own; the update clears it and brings the new checks.
	writeJSON(t, dir, prFile(3), PR{Number: 3, Title: "Behind", Author: "octo-user", Head: "feat/demo-a", Base: "main",
		MergeState: "BEHIND", Checks: []Check{{Name: "test", State: "fail", RunID: "93"}},
		AfterUpdate: []Check{{Name: "test", State: "pass", RunID: "94"}}})
	if behind, _, err = f.Behind(3); err != nil || !behind {
		t.Fatalf("Behind(3) = %v, %v; want behind from merge_state", behind, err)
	}
	if err := f.UpdateBranch(3); err != nil {
		t.Fatal(err)
	}
	var p PR
	if err := (&fake{dir: dir}).readJSON(prFile(3), &p); err != nil {
		t.Fatal(err)
	}
	if p.MergeState != "" || len(p.Checks) != 1 || p.Checks[0].RunID != "94" || p.AfterUpdate != nil {
		t.Fatalf("after the update %+v, want merge_state cleared and the AfterUpdate checks", p)
	}
}

// TestAPIJQAndCompareErrors: --jq picks one field of a compare; an unknown commit is a 404 and an unknown jq
// form is refused.
func TestAPIJQAndCompareErrors(t *testing.T) {
	gitEnv(t)
	remote := remoteWith(t, map[string]string{"feat/demo-a": "a.txt"})
	t.Setenv(RemoteEnv, remote)
	dir := fixture(t)
	if out, errs, code := call(t, dir, "api", "repos/{owner}/{repo}/compare/main...feat/demo-a", "--jq", ".ahead_by"); code != 0 || out != "1\n" {
		t.Fatalf("ahead_by = %q (exit %d, %s), want 1", out, code, errs)
	}
	if _, _, code := call(t, dir, "api", "repos/{owner}/{repo}/compare/main...nowhere"); code == 0 {
		t.Error("a compare with an unknown commit passed")
	}
	if _, _, code := call(t, dir, "api", "repos/{owner}/{repo}/compare/main...feat/demo-a", "--jq", ".a | .b"); code == 0 {
		t.Error("an unknown --jq form passed")
	}
}
