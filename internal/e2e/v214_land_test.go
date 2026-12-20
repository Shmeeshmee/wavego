package e2e

// The end-to-end scenarios of the land part of the v2.14 SPEC, with cmd/fakegh as GitHub and a bare
// repository as the remote: a land that waits for a Copilot review that comes after two polls and fixes all of
// its comments in one session (C1); CI blocked by billing on two pull requests, told once, both merged on
// local checks, and a later land whose checks ran telling that CI runs again with both listed (B1, B3); and
// `wavego sync`, which moves a clean main folder to main and refuses a dirty one (S1).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// copilotPoll is the Copilot poll of the land in these tests ($WAVEGO_TEST_COPILOT_POLL), not a minute.
const copilotPoll = 2 * time.Second

// copilotWait is the longest the detached land of the Copilot scenario may take: two polls, then a session,
// CI and a merge.
const copilotWait = 4 * time.Minute

// requestedReads counts the reads of pull request n's requested reviewers among the gh calls.
func requestedReads(calls [][]string, n int) int {
	reads := 0
	for _, argv := range calls {
		line := strings.Join(argv, " ")
		if strings.Contains(line, "pulls/"+strconv.Itoa(n)+"/requested_reviewers") && !strings.Contains(line, "POST") &&
			!strings.Contains(line, "reviewers[]") {
			reads++
		}
	}
	return reads
}

// TestE2EV214LandWaitsForCopilot: Copilot is requested on a pull request it has not reviewed; the land waits,
// reading the requested reviewers at every poll, and the review with two comments comes on the second poll.
// The pull request is read and decided again, both comments are fixed in one session, replied to, and it is
// merged; land.copilot says it was reviewed (SPEC C1).
func TestE2EV214LandWaitsForCopilot(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch(demoBranch(1), "origin/"+Base, "demo-1.txt")
	p := GHPR{Number: 1, Title: "Change 1", Author: Login, Head: demoBranch(1), Base: Base, PushedAt: pushedAt,
		Mergeable: "MERGEABLE", Checks: []GHCheck{{Name: "test", State: "pass"}},
		Requested: []string{"Copilot"},
		// Read 1 is the land's first look; reads 2 and 3 are the two polls.
		Copilot: &GHCopilotLater{After: 3, Review: GHReview{State: "COMMENTED", Body: "Copilot reviewed 1 file and left 2 comments."},
			Comments: []GHComment{
				{ID: 901, Thread: "C1", Path: "demo-1.txt", Line: 1, Body: "name what this file is for"},
				{ID: 902, Thread: "C2", Path: "demo-1.txt", Line: 1, Body: "end the line with a full stop"},
			}},
	}
	f.write("pr-1.json", p)
	h.Script("pr-1", fixScript(1, 901, 902))

	start := time.Now()
	h.Env = append(h.Env, "WAVEGO_TEST_COPILOT_POLL="+copilotPoll.String())
	mustRun(t, h, 0, "land", "--pr", "1", "--reviewed", "--detach")
	var evs []core.Event
	for deadline := time.Now().Add(copilotWait); ; {
		if dirs := runDirs(h); len(dirs) == 1 {
			if evs = readEvents(t, dirs[0]); count(evs, core.EvRunFinished, "") > 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the land did not finish within %s\n%s", copilotWait, dump(t, h))
		}
		time.Sleep(200 * time.Millisecond)
	}
	if took := time.Since(start); took < 2*copilotPoll {
		t.Errorf("the land took %s, want at least two polls of %s", took, copilotPoll)
	}

	if v := verdicts(t, evs)["pr-1"]; v.Verdict != core.VerdictMerged {
		t.Fatalf("pr-1: %+v, want merged\n%s", v, dump(t, h))
	}
	cops := eventsOf[core.LandCopilotData](t, evs, core.EvLandCopilot)
	if len(cops) != 1 || cops[0].Number != 1 || cops[0].Outcome != "reviewed" {
		t.Fatalf("land.copilot %+v, want one with outcome reviewed\n%s", cops, dump(t, h))
	}
	if w, err := time.ParseDuration(cops[0].Waited); err != nil || w < 2*copilotPoll-time.Second {
		t.Errorf("land.copilot waited %q, want about two polls of %s", cops[0].Waited, copilotPoll)
	}
	if n := requestedReads(f.Calls(), 1); n != 3 {
		t.Errorf("%d reads of the requested reviewers, want 3: the first look and two polls", n)
	}
	calls := h.Calls()
	if len(calls) != 1 {
		t.Fatalf("%d session(s), want 1: both of Copilot's comments in one\n%s", len(calls), dump(t, h))
	}
	briefs, _ := filepath.Glob(filepath.Join(runDirs(h)[0], "packages", "pr-1", "brief.md"))
	if len(briefs) != 1 {
		t.Fatalf("briefs %v, want the one of the fix session", briefs)
	}
	b, err := os.ReadFile(briefs[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"name what this file is for", "end the line with a full stop"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the fix session's brief lacks Copilot's comment %q", want)
		}
	}
	if rs := changesOf(f.Changes(), "reply"); len(rs) < 2 {
		t.Errorf("replies %+v, want one to each of Copilot's comments", rs)
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 1 || ms[0].Number != 1 {
		t.Errorf("merges %+v, want #1", ms)
	}
	var after GHPR
	readJSON(t, filepath.Join(f.Dir, "pr-1.json"), &after)
	if after.Copilot != nil || len(after.Requested) != 0 {
		t.Errorf("fakegh still has Copilot to come: %+v %v", after.Copilot, after.Requested)
	}
}

// billingNotes returns the WAVEGO_REASON of every billing notification the notify command recorded.
func billingNotes(t *testing.T, path string) []string {
	t.Helper()
	var out []string
	for _, vars := range notifyEnvs(t, path) {
		if vars["WAVEGO_STATUS"] == "billing" {
			out = append(out, vars["WAVEGO_REASON"])
		}
	}
	return out
}

// billingMarks returns the billing mark files of the harness's store.
func billingMarks(h *Harness) []string {
	files, _ := filepath.Glob(filepath.Join(h.Home, "billing", "*.json"))
	return files
}

// readJSON decodes the JSON file at path into v.
func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestE2EV214BillingBlockedTwoPRs: every check of two pull requests never started because of the account's
// payments; one land runs .wavego/checks for each, merges both with "Merged on local checks", marks the
// repository and tells the owner once through the notify command. A later land of a pull request whose check
// ran tells the owner that CI runs again, listing both, and clears the mark (SPEC B1, B3).
func TestE2EV214BillingBlockedTwoPRs(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	got := filepath.Join(h.Root, "notified.env")
	script := filepath.Join(h.Root, "notify.sh")
	h.WriteExecutable(script, []byte("#!/bin/sh\nenv | grep '^WAVEGO_' | sort >> "+got+"\necho --- >> "+got+"\n"))
	h.EditConfig("desktop = false\n", "desktop = false\ncommand = \""+script+"\"\n")
	onBase(h, map[string]string{".wavego/checks": "echo checked\n"})
	for n := 1; n <= 2; n++ {
		f.Branch(demoBranch(n), "origin/"+Base, "demo-"+strconv.Itoa(n)+".txt")
		f.PR(approvedPR(n,
			GHCheck{Name: "test", State: "fail", RunID: strconv.Itoa(1000 + 10*n + 1), Blocked: accountBlocked},
			GHCheck{Name: "lint", State: "fail", RunID: strconv.Itoa(1000 + 10*n + 2), Blocked: accountBlocked}))
	}

	mustRun(t, h, 0, "land", "--pr", "1", "--pr", "2")
	dirs := runDirs(h)
	if len(dirs) != 1 {
		t.Fatalf("%d runs, want the one land", len(dirs))
	}
	first := dirs[0]
	evs := readEvents(t, first)
	v := verdicts(t, evs)
	for _, id := range []string{"pr-1", "pr-2"} {
		if v[id].Verdict != core.VerdictMerged || !strings.Contains(v[id].Reason, "local checks") {
			t.Fatalf("%s: %+v, want merged on local checks\n%s", id, v[id], dump(t, h))
		}
	}
	if n := count(evs, core.EvBillingBlocked, ""); n != 1 {
		t.Errorf("%d billing.blocked, want 1: the repository is marked once", n)
	}
	comments := changesOf(f.Changes(), "comment")
	if len(comments) != 2 {
		t.Fatalf("comments %+v, want one on each pull request", comments)
	}
	for _, c := range comments {
		if !strings.Contains(c.Body, "Merged on local checks") {
			t.Errorf("the comment on #%d lacks \"Merged on local checks\":\n%s", c.Number, c.Body)
		}
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s), want none: the local checks passed", n)
	}
	notes := billingNotes(t, got)
	if len(notes) != 1 {
		t.Fatalf("%d billing notification(s) %q, want 1 for both pull requests", len(notes), notes)
	}
	for _, want := range []string{"GitHub billing is blocking CI on ",
		"wavego is running the checks locally and carrying on; pull requests merged this way are marked merged on local checks.",
		"nothing is waiting on you.", "https://github.com/settings/billing"} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("the billing notification lacks %q:\n%s", want, notes[0])
		}
	}
	marks := billingMarks(h)
	if len(marks) != 1 {
		t.Fatalf("billing marks %v, want one for the repository", marks)
	}
	var mark struct {
		Notified    bool `json:"notified"`
		MergedLocal []struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		} `json:"merged_local"`
	}
	readJSON(t, marks[0], &mark)
	if !mark.Notified || len(mark.MergedLocal) != 2 {
		t.Fatalf("the billing mark %+v, want notified with both pull requests merged on local checks", mark)
	}
	var listed []string
	for _, m := range mark.MergedLocal {
		listed = append(listed, "#"+strconv.Itoa(m.Number)+" "+m.URL)
	}

	// CI runs again: a third pull request's check ran and passed.
	f.Branch(demoBranch(3), "origin/"+Base, "demo-3.txt")
	f.PR(approvedPR(3, GHCheck{Name: "test", State: "pass"}))
	mustRun(t, h, 0, "land", "--pr", "3")
	var second string
	for _, d := range runDirs(h) {
		if d != first {
			second = d
		}
	}
	if second == "" {
		t.Fatalf("no second land in the store")
	}
	evs2 := readEvents(t, second)
	if v := verdicts(t, evs2)["pr-3"]; v.Verdict != core.VerdictMerged || strings.Contains(v.Reason, "local checks") {
		t.Fatalf("pr-3: %+v, want merged on CI\n%s", v, dump(t, h))
	}
	cleared := eventsOf[core.BillingClearedData](t, evs2, core.EvBillingCleared)
	if len(cleared) != 1 || len(cleared[0].MergedLocal) != 2 {
		t.Errorf("billing.cleared %+v, want one naming both pull requests", cleared)
	}
	notes = billingNotes(t, got)
	if len(notes) != 2 {
		t.Fatalf("%d billing notification(s) %q, want the first and the end", len(notes), notes)
	}
	end := notes[1]
	if !strings.HasPrefix(end, "CI runs again on ") ||
		!strings.Contains(end, "Merged on local checks while billing was blocked: "+strings.Join(listed, ", ")+".") {
		t.Errorf("the end notification is\n%s\nwant CI runs again with %s", end, strings.Join(listed, ", "))
	}
	for _, n := range []int{1, 2} {
		if !strings.Contains(end, "#"+strconv.Itoa(n)+" https://github.com/") {
			t.Errorf("the end notification does not list #%d with its address:\n%s", n, end)
		}
	}
	if marks := billingMarks(h); len(marks) != 0 {
		t.Errorf("billing marks %v, want none once CI runs again", marks)
	}
}

// TestE2EV214SyncMainFolder: the remote's main moved on while the main folder is on the feature branch. With
// an untracked file `wavego sync` refuses, names the file and changes nothing; once the folder is clean it
// moves the folder off the feature branch to main and fast-forwards it to origin/main (SPEC S1).
func TestE2EV214SyncMainFolder(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	localMain := strings.TrimSpace(h.Git("rev-parse", Base))
	onBase(h, map[string]string{"synced.txt": "from the remote\n"})
	remoteMain := f.RemoteHead(Base)
	if remoteMain == localMain {
		t.Fatal("the remote's main did not move")
	}

	scratch := filepath.Join(h.Repo, "scratch.txt")
	h.write(scratch, "work in progress\n")
	out, code := h.Run("sync")
	if code == 0 {
		t.Fatalf("wavego sync with an untracked file: exit 0, want a refusal\n%s", out)
	}
	if msg := out + h.Stderr; !strings.Contains(msg, "scratch.txt") || !strings.Contains(msg, "refused") {
		t.Errorf("the refusal does not name the untracked file:\n%s", msg)
	}
	if b := strings.TrimSpace(h.Git("branch", "--show-current")); b != Feature {
		t.Errorf("after the refusal the main folder is on %q, want %s", b, Feature)
	}
	if c := strings.TrimSpace(h.Git("rev-parse", Base)); c != localMain {
		t.Errorf("after the refusal main is at %s, want unchanged %s", c, localMain)
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Errorf("the untracked file is gone after the refusal: %v", err)
	}

	if err := os.Remove(scratch); err != nil {
		t.Fatal(err)
	}
	out = mustRun(t, h, 0, "sync")
	for _, want := range []string{"moved the main folder off " + Feature + " to " + Base, "pulled 1 commit"} {
		if !strings.Contains(out, want) {
			t.Errorf("wavego sync says\n%s\nwant %q", out, want)
		}
	}
	if b := strings.TrimSpace(h.Git("branch", "--show-current")); b != Base {
		t.Errorf("the main folder is on %q, want %s", b, Base)
	}
	if c := strings.TrimSpace(h.Git("rev-parse", "HEAD")); c != remoteMain {
		t.Errorf("main is at %s, want origin/main %s", c, remoteMain)
	}
	if _, err := os.Stat(filepath.Join(h.Repo, "synced.txt")); err != nil {
		t.Errorf("the remote's commit is not in the main folder: %v", err)
	}
	if st := strings.TrimSpace(h.Git("status", "--porcelain")); st != "" {
		t.Errorf("the main folder is not clean after the sync:\n%s", st)
	}
	if out = mustRun(t, h, 0, "sync"); !strings.Contains(out, "already on "+Base) {
		t.Errorf("a second sync says\n%s\nwant already on %s", out, Base)
	}
}
