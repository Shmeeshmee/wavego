package e2e

// The end-to-end scenarios of docs/v1.4/SPEC.md, with cmd/fakegh as GitHub and a bare repository as the
// remote: the five outcomes of a land (§3), a stack of two, --dry-run, a budget that stops a land, `run
// --prepare` and `wave_start` with prepare from the base branch with an untracked plan folder (§7), bare
// packages that run four at once where one stack session would fit (§6), and doctor's land line.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// landConfig makes both logins reviewers and shortens the wait for CI: after a push a land waits one poll,
// at most land.ci_timeout, before it reads the checks.
const landConfig = `[land]
reviewers = ["` + Login + `", "` + Reviewer + `"]
ci_timeout = "1s"

`

// pushedAt is when every pull request's head was pushed; comments after it are open.
var pushedAt = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func after(d time.Duration) time.Time { return pushedAt.Add(d) }

// landHarness is a harness with a forge and the land's config.
func landHarness(t *testing.T) (*Harness, *Forge) {
	t.Helper()
	h := New(t)
	h.EditConfig("[notify]\n", landConfig+"[notify]\n")
	return h, h.Forge()
}

// demoBranch is the head branch of pull request n.
func demoBranch(n int) string { return fmt.Sprintf("feat/demo-%d", n) }

// fixScript is the script of the fix session of pull request n: it changes a file, commits and replies to
// each comment id with verdict fixed.
func fixScript(n int, ids ...int64) []Step {
	report := fmt.Sprintf("PACKAGE: pr-%d\n", n)
	for _, id := range ids {
		report += fmt.Sprintf("REPLY %d fixed: changed demo-%d.txt as asked\n", id, n)
	}
	return []Step{
		{"write": fmt.Sprintf("demo-%d.txt", n), "text": "fixed as the review asked\n"},
		{"commit": fmt.Sprintf("fix(#%d): as the review asked", n)},
		{"report": report + "STATUS: done\n"},
	}
}

// fiveOutcomes writes the five pull requests of SPEC §3, one per outcome, with their branches and scripts:
//
//	#1 no answer and no comments: skipped, "not reviewed"
//	#2 approved, no comments: waits for CI and merges, no session
//	#3 `/land` and a review comment: fixed, pushed, replied, the thread resolved, merged
//	#4 no answer and a comment: fixed, pushed, replied, merged
//	#5 changes requested and a review comment: fixed, pushed, replied, the reviewer asked again, not merged
func fiveOutcomes(h *Harness, f *Forge) {
	for n := 1; n <= 5; n++ {
		f.Branch(demoBranch(n), Base, fmt.Sprintf("demo-%d.txt", n))
	}
	pr := func(n int, title string) GHPR {
		return GHPR{Number: n, Title: title, Author: Login, Head: demoBranch(n), Base: Base, PushedAt: pushedAt,
			Checks: []GHCheck{{Name: "test", State: "pass"}}}
	}
	p1 := pr(1, "Not reviewed")
	p2 := pr(2, "Approved")
	p2.Reviews = []GHReview{{Author: Reviewer, State: "APPROVED", At: after(time.Hour)}}
	p3 := pr(3, "Land word and a comment")
	p3.Comments = []GHComment{
		{ID: 302, Thread: "T3", Author: Reviewer, Path: "demo-3.txt", Line: 1, Body: "say what this is for", At: after(time.Hour)},
		{ID: 301, Author: Login, Body: "/land", At: after(2 * time.Hour)},
	}
	p4 := pr(4, "A comment and no answer")
	p4.Comments = []GHComment{{ID: 401, Author: Reviewer, Body: "rename the file's content", At: after(time.Hour)}}
	p5 := pr(5, "Changes requested")
	p5.Reviews = []GHReview{{Author: Reviewer, State: "CHANGES_REQUESTED", Body: "see the note", At: after(2 * time.Hour)}}
	p5.Comments = []GHComment{{ID: 501, Thread: "T5", Author: Reviewer, Path: "demo-5.txt", Line: 1, Body: "this line is wrong", At: after(time.Hour)}}
	for _, p := range []GHPR{p1, p2, p3, p4, p5} {
		f.PR(p)
	}
	h.Script("pr-3", fixScript(3, 302))
	h.Script("pr-4", fixScript(4, 401))
	h.Script("pr-5", fixScript(5, 501))
}

// verdicts returns the pkg.finalized of every pull request of the run, by package id.
func verdicts(t *testing.T, evs []core.Event) map[string]core.PkgFinalizedData {
	t.Helper()
	out := map[string]core.PkgFinalizedData{}
	for _, e := range evs {
		if e.Type != core.EvPkgFinalized {
			continue
		}
		var d core.PkgFinalizedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		out[string(e.Pkg)] = d
	}
	return out
}

// changesOf returns the changes of one op, in order.
func changesOf(cs []GHChange, op string) []GHChange {
	var out []GHChange
	for _, c := range cs {
		if c.Op == op {
			out = append(out, c)
		}
	}
	return out
}

// TestE2ELandFiveOutcomes: one land takes the five pull requests of SPEC §3 to their five outcomes, with
// sessions only where something is to be fixed, and leaves the main checkout as it was.
func TestE2ELandFiveOutcomes(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	fiveOutcomes(h, f)
	before := map[int]string{}
	for n := 1; n <= 5; n++ {
		before[n] = f.RemoteHead(demoBranch(n))
	}
	headBefore := h.Git("rev-parse", "HEAD")

	out := mustRun(t, h, 0, "land", "--all")
	if !strings.Contains(out, "land land-") {
		t.Errorf("land did not name its run:\n%s", out)
	}
	st, evs := state(t, h)
	if st.Status != core.RunFinished {
		t.Fatalf("land %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, h))
	}
	v := verdicts(t, evs)
	want := map[string]string{"pr-1": core.VerdictSkipped, "pr-2": core.VerdictMerged, "pr-3": core.VerdictMerged,
		"pr-4": core.VerdictMerged, "pr-5": core.VerdictWaiting}
	for pkg, verdict := range want {
		if v[pkg].Verdict != verdict {
			t.Errorf("%s: %+v, want %s\n%s", pkg, v[pkg], verdict, dump(t, h))
		}
	}
	if !strings.Contains(v["pr-1"].Reason, "not reviewed") {
		t.Errorf("pr-1's reason %q does not say it was not reviewed", v["pr-1"].Reason)
	}

	// Sessions only for the pull requests with comments, one each.
	for _, n := range []int{1, 2} {
		if c := callsOf(h, fmt.Sprintf("pr-%d", n)); len(c) != 0 {
			t.Errorf("pr-%d had %d session(s), want none", n, len(c))
		}
	}
	for _, n := range []int{3, 4, 5} {
		if c := callsOf(h, fmt.Sprintf("pr-%d", n)); len(c) != 1 {
			t.Errorf("pr-%d had %d session(s), want 1", n, len(c))
		}
		if f.RemoteHead(demoBranch(n)) == before[n] {
			t.Errorf("the fix of #%d was not pushed", n)
		}
		if got := h.GitIn(h.Root, "--git-dir", f.Remote, "merge-base", "--is-ancestor", before[n], demoBranch(n)); got != "" {
			t.Errorf("#%d: %s", n, got)
		}
	}
	for _, n := range []int{1, 2} {
		if f.RemoteHead(demoBranch(n)) != before[n] {
			t.Errorf("#%d was pushed to, want untouched", n)
		}
	}

	// What GitHub was asked to change.
	cs := f.Changes()
	var merged []string
	for _, c := range changesOf(cs, "merge") {
		merged = append(merged, fmt.Sprintf("%d %s %v", c.Number, c.Method, c.Delete))
	}
	sort.Strings(merged)
	if got := strings.Join(merged, ", "); got != "2 squash true, 3 squash true, 4 squash true" {
		t.Errorf("merges %q, want #2, #3 and #4 squashed with their branches deleted", got)
	}
	replies := map[int]GHChange{}
	for _, c := range changesOf(cs, "reply") {
		if _, dup := replies[c.Number]; dup {
			t.Errorf("#%d got more than one reply: %+v", c.Number, cs)
		}
		replies[c.Number] = c
	}
	if r := replies[3]; r.Thread != "T3" || !strings.Contains(r.Body, "changed demo-3.txt") {
		t.Errorf("reply on #3 = %+v, want one in thread T3", r)
	}
	if r := replies[4]; r.Thread != "" || !strings.Contains(r.Body, "rename the file's content") || !strings.Contains(r.Body, "changed demo-4.txt") {
		t.Errorf("reply on #4 = %+v, want a conversation comment quoting the comment", r)
	}
	if r := replies[5]; r.Thread != "T5" {
		t.Errorf("reply on #5 = %+v, want one in thread T5", r)
	}
	if _, ok := replies[1]; ok {
		t.Error("#1, not reviewed, got a reply")
	}
	if rs := changesOf(cs, "resolve"); len(rs) != 1 || rs[0].Thread != "T3" {
		t.Errorf("resolved %+v, want only T3: #5's thread is left for the reviewer", rs)
	}
	if rr := changesOf(cs, "request_review"); len(rr) != 1 || rr[0].Number != 5 || rr[0].Login != Reviewer {
		t.Errorf("review requests %+v, want %s asked again on #5", rr, Reviewer)
	}
	for _, c := range cs {
		if c.Number == 1 {
			t.Errorf("#1 was changed: %+v", c)
		}
	}

	// The main checkout is not switched or changed, and no worktree is left.
	if b := h.Git("branch", "--show-current"); b != Feature {
		t.Errorf("the main checkout is on %s, want %s", b, Feature)
	}
	if h.Git("rev-parse", "HEAD") != headBefore || h.Git("status", "--porcelain") != "" {
		t.Errorf("the main checkout changed:\n%s", h.Git("status", "--porcelain"))
	}
	for n := 3; n <= 5; n++ {
		if _, err := os.Stat(filepath.Join(h.Root, fmt.Sprintf("repo-land-%d", n))); err == nil {
			t.Errorf("the worktree of #%d is left", n)
		}
	}
	report := mustRun(t, h, 0, "report", st.ID)
	for _, want := range []string{"pr-1", "pr-5", "waiting", "merged"} {
		if !strings.Contains(report, want) {
			t.Errorf("the land's report lacks %q:\n%s", want, report)
		}
	}
}

// TestE2ELandStack: a pull request stacked on another waits for it; the lower one is merged with "merge" and
// its branch kept, so the upper one stays valid, then the upper one is merged as configured.
func TestE2ELandStack(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch("feat/demo-a", Base, "a.txt")
	f.Branch("feat/demo-b", "origin/feat/demo-a", "b.txt")
	approved := []GHReview{{Author: Reviewer, State: "APPROVED", At: after(time.Hour)}}
	// The upper one first in the files: the order comes from the stack, not the numbers.
	f.PR(GHPR{Number: 1, Title: "Upper", Author: Login, Head: "feat/demo-b", Base: "feat/demo-a", PushedAt: pushedAt, Reviews: approved})
	f.PR(GHPR{Number: 2, Title: "Lower", Author: Login, Head: "feat/demo-a", Base: Base, PushedAt: pushedAt, Reviews: approved})

	mustRun(t, h, 0, "land", "--all")
	_, evs := state(t, h)
	v := verdicts(t, evs)
	if v["pr-1"].Verdict != core.VerdictMerged || v["pr-2"].Verdict != core.VerdictMerged {
		t.Fatalf("verdicts %+v, want both merged\n%s", v, dump(t, h))
	}
	ms := changesOf(f.Changes(), "merge")
	if len(ms) != 2 {
		t.Fatalf("merges %+v, want 2", ms)
	}
	if ms[0].Number != 2 || ms[0].Method != "merge" || ms[0].Delete {
		t.Errorf("first merge %+v, want the lower #2 with method merge, its branch kept", ms[0])
	}
	if ms[1].Number != 1 || ms[1].Method != "squash" || !ms[1].Delete {
		t.Errorf("second merge %+v, want the upper #1 squashed with its branch deleted", ms[1])
	}
	if len(h.Calls()) != 0 {
		t.Errorf("approved pull requests without comments started sessions: %d", len(h.Calls()))
	}
}

// TestE2ELandDryRun: --dry-run says per pull request what was read and what would be done, and changes
// nothing: no run, no session, no push, nothing asked of GitHub but reads.
func TestE2ELandDryRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	fiveOutcomes(h, f)
	before := f.RemoteHead(demoBranch(3))

	out := mustRun(t, h, 0, "land", "--all", "--dry-run")
	for _, want := range []string{"dry run", "#1 Not reviewed", "reason: not reviewed", "would: skip",
		"#2 Approved", "wait for CI, merge (squash", "#5 Changes requested", "ask " + Reviewer + " for a new review, not merge",
		"answer: changes requested", "read: 1 comment(s) to deal with"} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run lacks %q:\n%s", want, out)
		}
	}
	if cs := f.Changes(); len(cs) != 0 {
		t.Errorf("the dry run asked GitHub for changes: %+v", cs)
	}
	for _, argv := range f.Calls() {
		line := strings.Join(argv, " ")
		if strings.HasPrefix(line, "pr merge") || strings.HasPrefix(line, "pr update-branch") ||
			strings.Contains(line, "--method POST") || strings.Contains(line, "mutation") {
			t.Errorf("the dry run made a writing call: %s", line)
		}
	}
	if len(runDirs(h)) != 0 || len(h.Calls()) != 0 {
		t.Errorf("the dry run made %d run(s) and %d session(s)", len(runDirs(h)), len(h.Calls()))
	}
	if f.RemoteHead(demoBranch(3)) != before || h.Git("status", "--porcelain") != "" {
		t.Error("the dry run changed a branch or the checkout")
	}
}

// TestE2ELandBudget: a land whose first fix session reaches the budget drains: nothing more starts, nothing
// is merged, and the land ends stopped with the budget as its reason. The second pull request is stacked on
// the first, so it waits for it and never needs a place of its own while the first session ends.
func TestE2ELandBudget(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch(demoBranch(3), Base, "demo-3.txt")
	f.Branch(demoBranch(4), "origin/"+demoBranch(3), "demo-4.txt")
	for _, n := range []int{3, 4} {
		base := Base
		if n == 4 {
			base = demoBranch(3)
		}
		f.PR(GHPR{Number: n, Title: fmt.Sprintf("Comment %d", n), Author: Login, Head: demoBranch(n), Base: base, PushedAt: pushedAt,
			Comments: []GHComment{{ID: int64(n*100 + 1), Author: Reviewer, Body: "please change it", At: after(time.Hour)}}})
		h.Script(fmt.Sprintf("pr-%d", n), fixScript(n, int64(n*100+1)))
	}

	out, code := h.Run("land", "--all", "--budget", "0.005")
	if code == 0 {
		t.Fatalf("a land stopped by its budget exited 0:\n%s", out)
	}
	st, evs := state(t, h)
	if st.Status != core.RunStopped || !strings.Contains(st.Reason, "budget") {
		t.Errorf("land %s (%s), want stopped by the budget\n%s", st.Status, st.Reason, dump(t, h))
	}
	if n := len(h.Calls()); n != 1 {
		t.Errorf("%d sessions, want 1: the budget stops the land after the first", n)
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 0 {
		t.Errorf("a land over its budget merged: %+v", ms)
	}
	v := verdicts(t, evs)
	if v["pr-3"].Verdict != core.VerdictInterrupted {
		t.Errorf("pr-3: %+v, want interrupted before its merge", v["pr-3"])
	}
	if v["pr-4"].Verdict == core.VerdictMerged || v["pr-4"].Verdict == "" {
		t.Errorf("pr-4: %+v, want not merged", v["pr-4"])
	}
}

// unplanned puts the main checkout on the base branch with the plan folder untracked, and no feature branch:
// a plan a chat only wrote into the repository.
func unplanned(h *Harness) {
	h.Git("checkout", "-q", Base)
	h.Git("branch", "-q", "-D", Feature)
	h.Git("rm", "-r", "-q", "--cached", Plan)
	h.Git("commit", "-q", "-m", "e2e: no plan committed")
}

// assertPrepared checks the run's branch was cut from the base with the plan committed alone, and the run
// finished; the main checkout is left on the base, its only changes the untracked plan folder and the
// untracked files named in also (v2.11 SPEC R3).
func assertPrepared(t *testing.T, h *Harness, also ...string) {
	t.Helper()
	assertRunFinished(t, h)
	if b := h.Git("branch", "--show-current"); b != Base {
		t.Errorf("the main checkout is on %s, want it left on %s", b, Base)
	}
	for _, line := range strings.Split(h.Git("status", "--porcelain", "--untracked-files=all"), "\n") {
		if line == "" || strings.HasPrefix(line, "?? "+Plan+"/") || slices.Contains(also, strings.TrimPrefix(line, "?? ")) {
			continue
		}
		t.Errorf("the main checkout changed: %s", line)
	}
	subjects := h.Git("log", "--format=%s", Base+".."+Feature)
	if !strings.Contains(subjects, Prefix+"(plan): e2e test plan") {
		t.Errorf("no plan commit on %s:\n%s", Feature, subjects)
	}
	planCommit := h.Git("log", "--format=%H", "--grep", "^"+Prefix+"(plan): ", Base+".."+Feature)
	for _, file := range strings.Split(h.Git("show", "--name-only", "--format=", planCommit), "\n") {
		if !strings.HasPrefix(file, Plan+"/") {
			t.Errorf("the plan commit holds %s, outside the plan folder", file)
		}
	}
}

// TestE2EPrepareRun: `run --prepare` from the base branch with an untracked plan folder and another
// uncommitted file makes feat/<prefix>, commits the plan alone in the run checkout and runs it to the end; the
// main checkout, stray file included, is left as it was (v2.11 SPEC R3).
func TestE2EPrepareRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	unplanned(h)
	h.write(filepath.Join(h.Repo, "stray.txt"), "not part of the plan\n")

	out := mustRun(t, h, 0, "run", Plan, "--all", "--prepare")
	first, _, _ := strings.Cut(out, "\n")
	if !strings.Contains(first, Feature) {
		t.Errorf("the first line %q does not name the branch it made", first)
	}
	assertPrepared(t, h, "stray.txt")
	if b, err := os.ReadFile(filepath.Join(h.Repo, "stray.txt")); err != nil || string(b) != "not part of the plan\n" {
		t.Errorf("stray.txt in the main checkout: %q, %v", b, err)
	}
}

// TestE2EPrepareWaveStart: the same through wave_start with prepare, as a chat starts a plan it wrote
// without a terminal.
func TestE2EPrepareWaveStart(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	unplanned(h)
	mustRun(t, h, 0, "allow")
	mcp := startMCP(t, h)
	out := mcp.tool("wave_start", map[string]any{"repo": h.Repo, "plan": Plan, "prepare": true})
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("wave_start answered %q: %v", out, err)
	}
	if res["run"] == "" || !strings.Contains(res["prepared"], Feature) {
		t.Errorf("wave_start = %+v, want a run id and the prepared line naming %s", res, Feature)
	}
	waitFor(t, h, "the run to finish", finishedRuns(1))
	// The detached supervisor still writes after run.finished; the temporary home goes only once it exits.
	waitSupervisorExit(t, h.Home, time.Now().Add(runWait))
	assertPrepared(t, h)
}

// TestE2EServicesBareFourAtOnce: in a plan with a services column, packages with `none` are class bare at
// the bare estimate, and four of them run at once in memory that fits only one session of the default
// (stack) estimate.
func TestE2EServicesBareFourAtOnce(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.EditConfig("default_estimate = \"1G\"\n", "default_estimate = \"8G\"\n")
	// Free for sessions: 10G available - 1G reserve = 9G: one 8G stack session, or four bare ones at the
	// default memory.bare_estimate of 2G.
	h.SetMemAvailable(10 << 30)
	pkgs := []string{"1.1", "1.2", "1.3", "1.4"}
	files := planFiles([][]string{pkgs})
	var tsv strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(files["RUN.tsv"], "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "# package\t"):
			line += "\tservices"
		case !strings.HasPrefix(line, "#"):
			line += "\tnone"
		}
		tsv.WriteString(line + "\n")
	}
	files["RUN.tsv"] = tsv.String()
	for name, text := range files {
		h.write(filepath.Join(h.Repo, Plan, name), text)
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "e2e: bare packages")
	for _, p := range pkgs {
		h.Script(p, append([]Step{{"sleep_ms": 1500}}, donePkg(p)...))
	}

	mustRun(t, h, 0, "run", Plan, "--all", "--max", "4")
	st, evs := state(t, h)
	if st.Status != core.RunFinished {
		t.Fatalf("run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, h))
	}
	for _, e := range evs {
		if e.Type != core.EvPkgQueued {
			continue
		}
		var d core.PkgQueuedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		if d.Class != core.ClassBare || d.Estimate != 2<<30 {
			t.Errorf("pkg.queued of %s: class %q, estimate %d; want bare at 2G", e.Pkg, d.Class, d.Estimate)
		}
	}
	// All four started before any of them ended.
	started, firstExit := 0, -1
	for i, e := range evs {
		if e.Batch != 1 || core.IntegrationBatch(e.Pkg) > 0 {
			continue
		}
		if e.Type == core.EvSessionStarted && firstExit < 0 {
			started++
		}
		if e.Type == core.EvSessionExited && firstExit < 0 {
			firstExit = i
		}
	}
	if started != len(pkgs) {
		t.Errorf("%d of %d bare sessions started before the first ended, want all at once\n%s", started, len(pkgs), dump(t, h))
	}
}

// TestE2EDoctorLand: doctor's land line names the remote, the signed-in user, the reviewers and the merge
// method.
func TestE2EDoctorLand(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, _ := landHarness(t)
	out, _ := h.Run("doctor")
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l[min(len(l), 7):], " "), "land ") {
			line = l
		}
	}
	if !strings.HasPrefix(line, "ok ") {
		t.Fatalf("doctor's land line %q, want ok\n%s", line, out)
	}
	for _, want := range []string{"origin", Login, Reviewer, "squash"} {
		if !strings.Contains(line, want) {
			t.Errorf("doctor's land line lacks %q: %s", want, line)
		}
	}
}
