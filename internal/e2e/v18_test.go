package e2e

// The end-to-end scenarios of docs/v1.8/SPEC.md, with cmd/fakegh as GitHub and a bare repository as the
// remote: a land of a pull request whose branch is checked out in the main folder (§2); two pull requests of
// one base where the second conflicts once the first is merged (§3); checks that cannot start for an account
// reason, run locally from .wavego/checks on the base branch, with a check that ran and failed, a local
// command that fails, and nothing to run (§4, §5).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// accountBlocked is GitHub's annotation on a job that never started because of the account's payments.
const accountBlocked = "The job was not started because recent account payments have failed or your spending limit needs to be increased. Please check the 'Billing & plans' section in your settings"

// onBase commits files on the remote's base branch, as a person who pushed them to it, and fetches it.
func onBase(h *Harness, files map[string]string) {
	h.T.Helper()
	dir := filepath.Join(h.Root, "tmp-base")
	h.Git("fetch", "-q", "origin")
	h.Git("worktree", "add", "-q", "--detach", dir, "origin/"+Base)
	for name, text := range files {
		h.write(filepath.Join(dir, name), text)
	}
	h.GitIn(dir, "add", "-A")
	h.GitIn(dir, "commit", "-q", "-m", "on the base")
	h.GitIn(dir, "push", "-q", "origin", "HEAD:refs/heads/"+Base)
	h.Git("worktree", "remove", "--force", dir)
	h.Git("fetch", "-q", "origin")
}

// branchWith makes branch from the remote's base with one commit that writes files, pushes it and deletes the
// local branch, like Forge.Branch with chosen contents.
func branchWith(h *Harness, branch string, files map[string]string) {
	h.T.Helper()
	dir := filepath.Join(h.Root, "tmp-"+strings.ReplaceAll(branch, "/", "-"))
	h.Git("worktree", "add", "-q", "-b", branch, dir, "origin/"+Base)
	for name, text := range files {
		h.write(filepath.Join(dir, name), text)
	}
	h.GitIn(dir, "add", "-A")
	h.GitIn(dir, "commit", "-q", "-m", "change on "+branch)
	h.GitIn(dir, "push", "-q", "origin", branch)
	h.Git("worktree", "remove", "--force", dir)
	h.Git("branch", "-q", "-D", branch)
}

// approvedPR is pull request n of demoBranch(n) into Base, approved by the reviewer, with checks.
func approvedPR(n int, checks ...GHCheck) GHPR {
	return GHPR{Number: n, Title: fmt.Sprintf("Change %d", n), Author: Login, Head: demoBranch(n), Base: Base, PushedAt: pushedAt,
		Mergeable: "MERGEABLE", Reviews: []GHReview{{Author: Reviewer, State: "APPROVED", At: after(time.Hour)}}, Checks: checks}
}

// eventsOf returns the data of every event of typ, decoded into T.
func eventsOf[T any](t *testing.T, evs []core.Event, typ string) []T {
	t.Helper()
	var out []T
	for _, e := range evs {
		if e.Type != typ {
			continue
		}
		var d T
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

// movingBaseScript stands in front of fakegh as gh and makes the remote behave like GitHub around merges:
//   - before every call, each open pull request's "mergeable" is worked out from the remote: CONFLICTING when
//     its base moved since the branch was cut and both sides changed a same file, else MERGEABLE (the fake's
//     stand-in for a conflict: git itself merges the two cleanly, so the fake session can bring the base in);
//   - a merge of a conflicting pull request is refused as GitHub refuses it; any other merge is made on the
//     remote as a squash commit on the base, and the new base is also put at wt/fake/base in the main
//     checkout, where the fake session's merge step finds it.
//
// Calls are taken one at a time, so a rewrite of a pull request's file never crosses fakegh's own.
const movingBaseScript = `#!/bin/sh
dir="$FAKEGH_DIR"
MOVING=$(dirname "$0")
G="git --git-dir=$FAKEGH_REMOTE"
while ! mkdir "$MOVING/lock" 2>/dev/null; do sleep 0.02; done
trap 'rmdir "$MOVING/lock"' EXIT
field() { sed -n "s/^  \"$2\": \"\([^\"]*\)\".*/\1/p" "$1" | head -n 1; }
conflicting() {
	head=$(field "$1" head); base=$(field "$1" base)
	mb=$($G merge-base "refs/heads/$base" "refs/heads/$head" 2>/dev/null) || return 1
	$G diff --name-only "$mb" "refs/heads/$base" | sort >"$MOVING/base-files"
	$G diff --name-only "$mb" "refs/heads/$head" | sort >"$MOVING/head-files"
	[ -n "$(comm -12 "$MOVING/base-files" "$MOVING/head-files")" ]
}
for f in "$dir"/pr-*.json; do
	[ -f "$f" ] || continue
	state=$(field "$f" state)
	[ -z "$state" ] || [ "$state" = open ] || continue
	m=MERGEABLE
	if conflicting "$f"; then m=CONFLICTING; fi
	sed -i "s/^  \"mergeable\": \"[A-Z]*\"/  \"mergeable\": \"$m\"/" "$f"
done
if [ "$1 $2" = "pr merge" ]; then
	f="$dir/pr-$3.json"
	if [ "$(field "$f" mergeable)" = CONFLICTING ]; then
		echo "Pull request #$3 is not mergeable: the merge commit cannot be cleanly created." >&2
		exit 1
	fi
	head=$(field "$f" head); base=$(field "$f" base)
	tree=$($G merge-tree --write-tree "refs/heads/$base" "refs/heads/$head") || { echo "fake: merge-tree failed" >&2; exit 1; }
	"$FAKEGH_REAL" "$@" || exit $?
	c=$($G commit-tree "$tree" -p "refs/heads/$base" -m "#$3 squashed")
	$G update-ref "refs/heads/$base" "$c"
	git --git-dir="$FAKEGH_MAIN" fetch -q "$FAKEGH_REMOTE" "+refs/heads/$base:refs/heads/wt/fake/base"
	exit 0
fi
"$FAKEGH_REAL" "$@"
`

// movingBase puts movingBaseScript first on PATH as gh, in front of fakegh.
func movingBase(h *Harness) {
	h.T.Helper()
	dir := filepath.Join(h.Root, "moving-base")
	h.WriteExecutable(filepath.Join(dir, "gh"), []byte(movingBaseScript))
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + dir + string(os.PathListSeparator) + v
		}
	}
	h.Env = append(h.Env, "FAKEGH_REAL="+h.Fakegh, "FAKEGH_MAIN="+filepath.Join(h.Repo, ".git"))
}

// TestE2ELandBranchInMainFolder: a pull request whose branch is checked out in the main folder is fixed in a
// detached worktree, pushed by name and merged; the main folder keeps its branch, its head and a clean tree,
// and the report says how to bring its copy up (v1.8 SPEC §2).
func TestE2ELandBranchInMainFolder(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch(demoBranch(1), Base, "demo-1.txt")
	p := approvedPR(1, GHCheck{Name: "test", State: "pass"})
	p.Comments = []GHComment{{ID: 101, Author: Reviewer, Body: "rename the file's content", At: after(2 * time.Hour)}}
	f.PR(p)
	h.Script("pr-1", fixScript(1, 101))
	h.Git("checkout", "-q", "-b", demoBranch(1), "--track", "origin/"+demoBranch(1))
	headBefore, remoteBefore := h.Git("rev-parse", "HEAD"), f.RemoteHead(demoBranch(1))

	mustRun(t, h, 0, "land", "--all")
	st, evs := state(t, h)
	if v := verdicts(t, evs)["pr-1"]; v.Verdict != core.VerdictMerged {
		t.Fatalf("pr-1: %+v, want merged\n%s", v, dump(t, h))
	}
	if f.RemoteHead(demoBranch(1)) == remoteBefore {
		t.Error("the fix was not pushed to the branch")
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 1 || ms[0].Number != 1 {
		t.Errorf("merges %+v, want #1", ms)
	}
	if b := h.Git("branch", "--show-current"); b != demoBranch(1) {
		t.Errorf("the main folder is on %s, want %s still", b, demoBranch(1))
	}
	if h.Git("rev-parse", "HEAD") != headBefore {
		t.Error("the main folder's head moved")
	}
	if s := h.Git("status", "--porcelain"); s != "" {
		t.Errorf("the main folder is not clean:\n%s", s)
	}
	if report := mustRun(t, h, 0, "report", st.ID); !strings.Contains(report, "git pull --ff-only") {
		t.Errorf("the report does not say how to bring the main folder's copy up:\n%s", report)
	}
}

// TestE2ELandSiblingConflict: two approved pull requests of one base change one file; whichever is merged
// first, the other then conflicts, gets a conflict round (the base brought in by a session, pushed, CI
// awaited) and is merged too (v1.8 SPEC §3).
func TestE2ELandSiblingConflict(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	movingBase(h)
	lines := func(first, last string) string {
		return first + "\n2\n3\n4\n5\n6\n7\n8\n9\n" + last + "\n"
	}
	onBase(h, map[string]string{"shared.txt": lines("1", "10")})
	branchWith(h, demoBranch(1), map[string]string{"shared.txt": lines("one", "10")})
	branchWith(h, demoBranch(2), map[string]string{"shared.txt": lines("1", "ten")})
	for n := 1; n <= 2; n++ {
		f.PR(approvedPR(n, GHCheck{Name: "test", State: "pass"}))
		h.Script(fmt.Sprintf("pr-%d", n), []Step{{"merge": []string{"base"}}, {"report": fmt.Sprintf("PACKAGE: pr-%d\nSTATUS: done\n", n)}})
	}

	mustRun(t, h, 0, "land", "--all")
	_, evs := state(t, h)
	v := verdicts(t, evs)
	if v["pr-1"].Verdict != core.VerdictMerged || v["pr-2"].Verdict != core.VerdictMerged {
		t.Fatalf("verdicts %+v, want both merged\n%s", v, dump(t, h))
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 2 {
		t.Errorf("merges %+v, want 2", ms)
	}
	if n := len(h.Calls()); n != 1 {
		t.Errorf("%d session(s), want 1: the conflict round of the one merged second", n)
	}
	if got := h.GitIn(h.Root, "--git-dir", f.Remote, "show", Base+":shared.txt"); got != strings.TrimSpace(lines("one", "ten")) {
		t.Errorf("the base's shared.txt is\n%s\nwant both changes", got)
	}
}

// localHarness is a land harness with one approved pull request whose checks are given, and with
// .wavego/checks on the base branch when checks is not "".
func localHarness(t *testing.T, checksFile string, checks ...GHCheck) (*Harness, *Forge) {
	t.Helper()
	h, f := landHarness(t)
	h.EditConfig("ci_timeout = \"1s\"\n", "ci_timeout = \"1s\"\nrounds = 1\n")
	if checksFile != "" {
		onBase(h, map[string]string{".wavego/checks": checksFile})
	}
	f.Branch(demoBranch(1), "origin/"+Base, "demo-1.txt")
	f.PR(approvedPR(1, checks...))
	h.Script("pr-1", []Step{
		{"write": "demo-1.txt", "text": "fixed as the checks asked\n"},
		{"commit": "fix(#1): as the checks asked"},
		{"report": "PACKAGE: pr-1\nSTATUS: done\n"},
	})
	return h, f
}

// TestE2ELandLocalChecks: every check of the pull request never started for an account reason; the commands
// of .wavego/checks on the base branch run in its worktree, pass, and it is merged with the comment that says
// so, recorded by the forge, and land.local_checks in the events (v1.8 SPEC §4).
func TestE2ELandLocalChecks(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := localHarness(t, "# run when CI cannot start\ntest -f demo-1.txt\necho checked\n",
		GHCheck{Name: "test", State: "fail", RunID: "1001", Blocked: accountBlocked},
		GHCheck{Name: "lint", State: "fail", RunID: "1002", Blocked: accountBlocked})

	mustRun(t, h, 0, "land", "--all")
	st, evs := state(t, h)
	if v := verdicts(t, evs)["pr-1"]; v.Verdict != core.VerdictMerged || !strings.Contains(v.Reason, "local checks") {
		t.Fatalf("pr-1: %+v, want merged on local checks\n%s", v, dump(t, h))
	}
	runs := eventsOf[core.LandLocalChecksData](t, evs, core.EvLandLocalChecks)
	if len(runs) != 1 || !runs[0].OK || runs[0].Source != core.LocalSourceFile || runs[0].PR != 1 ||
		strings.Join(runs[0].Commands, "; ") != "test -f demo-1.txt; echo checked" {
		t.Errorf("land.local_checks %+v, want one passing run of the two commands of .wavego/checks", runs)
	}
	if cs := eventsOf[core.LandCommentedData](t, evs, core.EvLandCommented); len(cs) != 1 || cs[0].Kind != core.CommentLocalChecks {
		t.Errorf("land.commented %+v, want one of kind %s", cs, core.CommentLocalChecks)
	}
	comments := changesOf(f.Changes(), "comment")
	if len(comments) != 1 || comments[0].Number != 1 {
		t.Fatalf("comments %+v, want one on #1", comments)
	}
	for _, want := range []string{"Merged on local checks", "account payments have failed", "test -f demo-1.txt", "echo checked",
		f.RemoteHead(demoBranch(1))} {
		if !strings.Contains(comments[0].Body, want) {
			t.Errorf("the comment lacks %q:\n%s", want, comments[0].Body)
		}
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 1 {
		t.Errorf("merges %+v, want #1", ms)
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s), want none: the local checks passed", n)
	}
	if report := mustRun(t, h, 0, "report", st.ID); !strings.Contains(report, "local checks") {
		t.Errorf("the report does not say the merge was on local checks:\n%s", report)
	}
}

// TestE2ELandCheckRanAndFailed: one check never started, another ran and failed; the land does not run the
// local commands in its place and does not merge (v1.8 SPEC §1, M4).
func TestE2ELandCheckRanAndFailed(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := localHarness(t, "echo checked\n",
		GHCheck{Name: "test", State: "fail", RunID: "1001", Blocked: accountBlocked},
		GHCheck{Name: "lint", State: "fail", RunID: "1002"})

	h.Run("land", "--all")
	_, evs := state(t, h)
	if v := verdicts(t, evs)["pr-1"]; v.Verdict == core.VerdictMerged || v.Verdict == "" {
		t.Fatalf("pr-1: %+v, want not merged\n%s", v, dump(t, h))
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 0 {
		t.Errorf("a pull request with a check that ran and failed was merged: %+v", ms)
	}
	if n := count(evs, core.EvLandLocalChecks, ""); n != 0 {
		t.Errorf("%d land.local_checks, want none: a check that ran and failed is not run locally instead", n)
	}
	if cs := changesOf(f.Changes(), "comment"); len(cs) != 0 {
		t.Errorf("comments %+v, want none", cs)
	}
}

// TestE2ELandLocalCheckFails: every check is blocked and the local command fails, before and after the fix
// session: the pull request is left, not merged, with land.local_checks saying which command failed.
func TestE2ELandLocalCheckFails(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := localHarness(t, "false\n", GHCheck{Name: "test", State: "fail", RunID: "1001", Blocked: accountBlocked})

	h.Run("land", "--all")
	_, evs := state(t, h)
	if v := verdicts(t, evs)["pr-1"]; v.Verdict != core.VerdictLeft || v.Stage != core.StageCI {
		t.Fatalf("pr-1: %+v, want left at stage ci\n%s", v, dump(t, h))
	}
	runs := eventsOf[core.LandLocalChecksData](t, evs, core.EvLandLocalChecks)
	if len(runs) != 2 {
		t.Fatalf("land.local_checks %+v, want 2: before and after the fix session", runs)
	}
	for _, r := range runs {
		if r.OK || r.Failed != "false" {
			t.Errorf("land.local_checks %+v, want failed at `false`", r)
		}
	}
	if n := len(h.Calls()); n != 1 {
		t.Errorf("%d session(s), want 1 (land.rounds = 1)", n)
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 0 {
		t.Errorf("a pull request whose local check failed was merged: %+v", ms)
	}
	if cs := changesOf(f.Changes(), "comment"); len(cs) != 0 {
		t.Errorf("comments %+v, want none", cs)
	}
}

// TestE2ELandNothingToRunWaits: every check is blocked and the base branch has neither .wavego/checks nor a
// check target: the pull request waits on the owner, and `wavego status` says so (v1.8 SPEC §5).
func TestE2ELandNothingToRunWaits(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := localHarness(t, "", GHCheck{Name: "test", State: "fail", RunID: "1001", Blocked: accountBlocked})

	h.Run("land", "--all")
	st, evs := state(t, h)
	v := verdicts(t, evs)["pr-1"]
	if v.Verdict != core.VerdictWaiting || v.Stage != core.StageCIBlocked {
		t.Fatalf("pr-1: %+v, want waiting at stage %s\n%s", v, core.StageCIBlocked, dump(t, h))
	}
	if !strings.Contains(v.Reason, ".wavego/checks") {
		t.Errorf("the reason %q does not say how to add .wavego/checks", v.Reason)
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 0 {
		t.Errorf("merged with nothing run: %+v", ms)
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s), want none", n)
	}
	out, _ := h.Run("status", st.ID)
	if !strings.Contains(out, "waiting on you") {
		t.Errorf("wavego status does not say the pull request waits on you:\n%s", out)
	}
}

// TestE2EDoctorLocalChecks: in a repository with a remote, doctor says what a land would run here when CI
// cannot start and where it comes from, and the land.keep_going_billing setting (land.ci_blocked when unset).
func TestE2EDoctorLocalChecks(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, _ := landHarness(t)
	ciLine := func() string {
		out, _ := h.Run("doctor")
		for _, l := range strings.Split(out, "\n") {
			if f := strings.Fields(l); len(f) > 1 && f[1] == "ci" {
				return l
			}
		}
		t.Fatalf("doctor has no ci line:\n%s", out)
		return ""
	}
	if l := ciLine(); !strings.Contains(l, "land.keep_going_billing = true") || !strings.Contains(l, "a land runs nothing") {
		t.Errorf("without checks: %s", l)
	}
	onBase(h, map[string]string{"Makefile": "check:\n\ttrue\n"})
	if l := ciLine(); !strings.Contains(l, "`make check`, the check target of the Makefile on origin/main") {
		t.Errorf("with a check target: %s", l)
	}
	onBase(h, map[string]string{".wavego/checks": "go vet ./...\n"})
	if l := ciLine(); !strings.Contains(l, "1 command(s) from .wavego/checks on origin/main: `go vet ./...`") {
		t.Errorf("with .wavego/checks: %s", l)
	}
	h.EditConfig("[land]\n", "[land]\nci_blocked = \"wait\"\n")
	if l := ciLine(); !strings.Contains(l, "land.keep_going_billing = false") {
		t.Errorf("with wait: %s", l)
	}
}
