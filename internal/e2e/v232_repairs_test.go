package e2e

// The end-to-end scenarios of the v2.32 SPEC, with the real binary, cmd/fakegh as GitHub and a bare repository
// as the remote: a land waits for a Copilot review only GraphQL knows of (S1); a run whose feature branch name
// is taken on the remote is refused (S7); and a merge session that stops says what for, in the status and on
// the page (S8).

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// v232PR is a pull request as fakegh reads it, with the reviewers only GraphQL's reviewRequests names.
type v232PR struct {
	GHPR
	RequestedGraphQL []string `json:"requested_graphql,omitempty"`
}

// TestE2EV232LandWaitsForGraphQLCopilot: GitHub's REST list of requested reviewers is empty while GraphQL names
// Copilot as pending: the dry run says the land would wait, and the land waits, gets the review, fixes its
// comment and merges (SPEC S1).
func TestE2EV232LandWaitsForGraphQLCopilot(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	h.Env = append(h.Env, "WAVEGO_TEST_COPILOT_POLL=500ms")
	f.Branch(demoBranch(1), "origin/"+Base, "demo-1.txt")
	f.write("pr-1.json", v232PR{
		GHPR: GHPR{Number: 1, Title: "Change 1", Author: Login, Head: demoBranch(1), Base: Base, PushedAt: pushedAt,
			Mergeable: "MERGEABLE", Checks: []GHCheck{{Name: "test", State: "pass"}},
			// Read 1 is the dry run's, read 2 the land's first look, read 3 its first poll.
			Copilot: &GHCopilotLater{After: 3, Review: GHReview{State: "COMMENTED", Body: "Copilot left 1 comment."},
				Comments: []GHComment{{ID: 911, Thread: "C1", Path: "demo-1.txt", Line: 1, Body: "name what this file is for"}}}},
		RequestedGraphQL: []string{"copilot-pull-request-reviewer"},
	})
	h.Script("pr-1", fixScript(1, 911))

	if out := mustRun(t, h, 0, "land", "--pr", "1", "--reviewed", "--dry-run"); !strings.Contains(out, "would wait for Copilot's review") {
		t.Errorf("the dry run does not say the land would wait for Copilot:\n%s", out)
	}
	out := mustRun(t, h, 0, "land", "--pr", "1", "--reviewed")
	if !strings.Contains(out, "#1: waiting for Copilot's review") {
		t.Errorf("the land did not say it waits for Copilot:\n%s", out)
	}
	_, evs := state(t, h)
	cops := eventsOf[core.LandCopilotData](t, evs, core.EvLandCopilot)
	if len(cops) != 1 || cops[0].Number != 1 || cops[0].Outcome != "reviewed" {
		t.Fatalf("land.copilot %+v, want one for #1 with outcome reviewed\n%s", cops, dump(t, h))
	}
	if v := verdicts(t, evs)["pr-1"]; v.Verdict != core.VerdictMerged {
		t.Errorf("pr-1: %+v, want merged\n%s", v, dump(t, h))
	}
	if n := len(callsOf(h, "pr-1")); n != 1 {
		t.Errorf("%d fix session(s), want the one for Copilot's comment", n)
	}
}

// TestE2EV232TakenRemoteBranchRefused: the remote's feat/<prefix> has a commit the run does not have: the dry
// run and the run are refused with what to do, no session starts, nothing is pushed and no pull request is
// opened. Once the remote branch is renamed the same plan runs (SPEC S7).
func TestE2EV232TakenRemoteBranchRefused(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	f := h.Forge()
	taken := h.Git("commit-tree", "-p", Base, "-m", "another plan's work", Base+"^{tree}")
	h.Git("push", "-q", "--force", "origin", taken+":refs/heads/"+Feature)

	for _, args := range [][]string{{"run", Plan, "--all", "--dry-run"}, {"run", Plan, "--all"}} {
		out, code := h.Run(args...)
		if code == 0 {
			t.Errorf("wavego %s: exit 0, want it refused\n%s", strings.Join(args, " "), out)
		}
		for _, w := range []string{"the remote has a branch " + Feature + " already", "another `# prefix:`", "rename the remote branch"} {
			if all := out + h.Stderr; !strings.Contains(all, w) {
				t.Errorf("wavego %s does not say %q:\n%s", strings.Join(args, " "), w, all)
			}
		}
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s) of a refused run, want none", n)
	}
	if n := len(runDirs(h)); n != 0 {
		t.Errorf("%d run(s) in the store, want none", n)
	}
	if got := f.RemoteHead(Feature); got != taken {
		t.Errorf("the remote's %s is at %s, want it left at %s", Feature, got, taken)
	}
	if cs := f.Changes(); len(cs) != 0 {
		t.Errorf("GitHub was asked for changes: %+v", cs)
	}
	if t.Failed() {
		return
	}

	h.Git("push", "-q", "origin", taken+":refs/heads/feat/other", ":refs/heads/"+Feature)
	mustRun(t, h, 0, "run", Plan, "--all")
	assertRunFinished(t, h)
}

// TestE2EV232MergeStoppedFor: a merge session that stops with STOPPED FOR: ends the run with that sentence as
// its reason; `wavego status`, its JSON and the run's page show it (SPEC S8).
func TestE2EV232MergeStoppedFor(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noTriage(h)
	const why = "Should api.go keep the name of 1.1 or the name of 1.2?"
	h.Script("integrate-1", []Step{{"report": "BATCH: 1\nSTATUS: stopped\nSTOPPED FOR: " + why + "\n"}})

	mustRun(t, h, 1, "run", Plan, "--all")
	st, _ := state(t, h)
	if st.Status != core.RunStopped || !strings.Contains(st.Reason, why) || strings.Contains(st.Reason, "no STATUS: done line") {
		t.Errorf("run %s (%s), want stopped for %q\n%s", st.Status, st.Reason, why, dump(t, h))
	}
	for _, args := range [][]string{{"status", st.ID}, {"status", st.ID, "--json"}} {
		if out := mustRun(t, h, 0, args...); !strings.Contains(out, why) {
			t.Errorf("wavego %s does not show %q:\n%s", strings.Join(args, " "), why, out)
		}
	}
	code, _, body := Get(t, h.Serve()+"/runs/"+st.ID)
	if code != http.StatusOK || !strings.Contains(body, why) || strings.Contains(body, "no STATUS: done line") {
		t.Errorf("the run's page (%d) does not show %q", code, why)
	}
	if n := len(callsOf(h, "2.1")); n != 0 {
		t.Errorf("%d session(s) of batch 2, want none", n)
	}
}
