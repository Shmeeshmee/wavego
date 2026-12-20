package report

import (
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/notify"
)

// WaitingText is the one-line action for a person about a pull request that waits on them, by the stage it
// stopped at and the land's reason (v1.8 SPEC §5): what holds it, then what to do, with the command to run.
// The caller adds the pull request's page.
func WaitingText(stage, reason string) string {
	var lead, do string
	switch stage {
	case core.StageReview, "":
		lead = "waits for its reviewer"
		do = "review it again on its page; the next `wavego land` merges it once it is approved"
	case core.StageCIBlocked:
		lead = "CI cannot start and no local checks are known"
		do = "clear the account's block on CI and re-run the checks, or add `.wavego/checks` (one command per line) " +
			"to the base branch; then run `wavego land` again"
	case core.StageProtected:
		lead = "the base branch's rule refuses the merge: required checks did not run"
		do = "clear the account's block on CI and re-run the checks, or change the base branch's rule on required " +
			"checks; then run `wavego land` again"
	default:
		lead = "waits on you"
		do = "look at it on its page, then run `wavego land` again"
	}
	if r := clip(reason, 160); r != "" {
		lead = strings.TrimRight(r, ".;: ")
	}
	return lead + "; " + do
}

// waitingResult is how a land table shows a pull request waiting on the owner.
const waitingResult = "waiting on you"

// isLandState tells whether a run's state is of a land run.
func isLandState(s core.RunState) bool {
	return s.Kind == core.RunKindLand || core.RunKind(s.Prefix) == core.RunKindLand
}

// StatusLine is a run's status as every report writes it: the status, then its reason, then for a land with
// pull requests waiting on the owner their counts (v1.8 SPEC §5):
// "finished (4 pull requests: 2 merged, 1 waiting on you, 1 left)". A land with none waiting and a plan run
// read as before.
func StatusLine(s core.RunState) string { return statusText(s, clip(s.Reason, 200)) }

// statusText is StatusLine with the reason as given.
func statusText(s core.RunState, reason string) string {
	if held, ok := HeldText(s); ok {
		// A hold's reason is said by the line itself and by the release in "Left to do" (v2.3 SPEC §3).
		return s.Status + ": " + held
	}
	var in []string
	if reason != "" {
		in = append(in, reason)
	}
	if isLandState(s) {
		if n := s.LandCounts(); n.Waiting > 0 {
			in = append(in, notify.LandText(n))
		}
	}
	if len(in) == 0 {
		return s.Status
	}
	return s.Status + " (" + strings.Join(in, "; ") + ")"
}

// WaitingOnYou lists a land's pull requests that wait on the owner, one action line each: the pull request,
// its page and WaitingText. Empty for a plan run or when none wait.
func (v *View) WaitingOnYou() []string {
	if !v.IsLand() {
		return nil
	}
	var out []string
	for _, r := range v.LandRows() {
		if r.Result != core.PkgWaiting {
			continue
		}
		if r.Address != "" {
			out = append(out, string(r.Pkg)+" waiting on you at "+r.Address+": "+r.Todo)
		} else {
			out = append(out, string(r.Pkg)+" waiting on you: "+r.Todo)
		}
	}
	return out
}
