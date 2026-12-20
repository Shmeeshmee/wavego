package land

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// Land waits for Copilot's review (v2.14 SPEC C1).

// The outcomes of land.copilot.
const (
	copilotReviewed     = "reviewed"      // Copilot's review came
	copilotTimeout      = "timeout"       // land.copilot_wait went by without it
	copilotBlockedOut   = "blocked"       // Copilot is blocked by billing (SPEC B2): not waited for
	copilotNotRequested = "not_requested" // Copilot was no longer requested, without a review
)

// askCopilotBlocked asks copilotBlocked (billing.go); a test puts in its own answer.
var askCopilotBlocked = func(x *pr) (bool, string) { return x.copilotBlocked() }

// copilotPoll is how often the reviews and requested reviewers are read during the wait: a minute, or the
// positive duration in $WAVEGO_TEST_COPILOT_POLL, read once, which end-to-end tests set to stay short.
var copilotPoll = pollOf(os.Getenv("WAVEGO_TEST_COPILOT_POLL"), time.Minute)

// pollOf is the positive duration s, or def.
func pollOf(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return d
	}
	return def
}

// copilotLogins are Copilot's logins as GitHub names it in requested reviewers and reviews, in lower case.
var copilotLogins = map[string]bool{"copilot-pull-request-reviewer[bot]": true, "copilot-pull-request-reviewer": true,
	"copilot": true}

// isCopilot reports whether login is Copilot's.
func isCopilot(login string) bool { return copilotLogins[strings.ToLower(strings.TrimSpace(login))] }

// copilotRequested reports whether Copilot is among the requested reviewers.
func copilotRequested(logins []string) bool {
	for _, l := range logins {
		if isCopilot(l) {
			return true
		}
	}
	return false
}

// copilotReviewedIn reports whether one of the reviews is Copilot's.
func copilotReviewedIn(reviews []core.Review) bool {
	for _, rv := range reviews {
		if isCopilot(rv.Author) {
			return true
		}
	}
	return false
}

// copilotState reads whether Copilot is requested and whether it has reviewed. The reviews are read only when
// Copilot is requested or always is set (during the wait: Copilot that reviewed is no longer requested). ok is
// false when either could not be read: the land does not wait on what it cannot read.
func (r *runner) copilotState(number int, always bool) (requested, reviewed, ok bool) {
	logins, err := r.d.Forge.RequestedReviewers(number)
	if err != nil {
		r.log.Warn("read the requested reviewers failed", "number", number, "err", err)
		return false, false, false
	}
	requested = copilotRequested(logins)
	if !requested && !always {
		return false, false, true
	}
	reviews, err := r.d.Forge.Reviews(number)
	if err != nil {
		r.log.Warn("read the reviews failed", "number", number, "err", err)
		return requested, false, false
	}
	return requested, copilotReviewedIn(reviews), true
}

// waitCopilot waits, before the pull request's first fix session or CI wait, for Copilot's review when Copilot
// is requested and has not reviewed yet, for at most land.copilot_wait, and has the pull request decided again
// when it comes. note is added to the reason of the merge ("" for none); stop is set when the land drained or
// stopped during the wait, or when the new decision is not to land it. It asks copilotBlocked first.
func (x *pr) waitCopilot() (note string, stop *result) {
	r := x.r
	limit := r.d.Cfg.Land.CopilotWait
	if limit <= 0 {
		return "", nil
	}
	n := x.p.Number
	if requested, reviewed, ok := r.copilotState(n, false); !ok || !requested || reviewed {
		return "", nil
	}
	if blocked, why := askCopilotBlocked(x); blocked {
		note = "Copilot is blocked by billing; not waited for"
		r.say("#%d: %s (%s)", n, note, why)
		x.ev(core.EvLandCopilot, core.LandCopilotData{Number: n, Waited: "0s", Outcome: copilotBlockedOut})
		return note, nil
	}
	r.say("#%d: waiting for Copilot's review, at most %s", n, config.FormatDuration(limit))
	start := r.d.Clock.Now()
	deadline := start.Add(limit)
	outcome := copilotTimeout
	for {
		d := min(copilotPoll, deadline.Sub(r.d.Clock.Now()))
		if d > 0 {
			select {
			case <-r.drainCh:
				res := x.interrupted()
				return "", &res
			case <-r.stopCh:
				res := x.interrupted()
				return "", &res
			case <-r.d.Clock.After(d):
			}
		}
		requested, reviewed, ok := r.copilotState(n, true)
		if ok && reviewed {
			outcome = copilotReviewed
			break
		}
		if ok && !requested {
			outcome = copilotNotRequested
			break
		}
		if !r.d.Clock.Now().Before(deadline) {
			break
		}
	}
	waited := r.d.Clock.Since(start)
	x.ev(core.EvLandCopilot, core.LandCopilotData{Number: n, Waited: waited.String(), Outcome: outcome})
	if outcome == copilotTimeout {
		note = fmt.Sprintf("Copilot had not reviewed after %s; landed on CI alone", config.FormatDuration(limit))
		r.say("#%d: %s", n, note)
		return note, nil
	}
	if outcome == copilotReviewed {
		r.say("#%d: Copilot reviewed after %s; read and decided again", n, config.FormatDuration(waited.Round(time.Second)))
	} else {
		r.say("#%d: Copilot is no longer requested; read and decided again", n)
	}
	return "", x.redecide()
}

// redecide reads the pull request again and takes the new decision, so every comment that came during the wait
// is dealt with in one session. A pull request that could not be read again keeps its decision; one that is
// no longer to be landed ends here.
func (x *pr) redecide() *result {
	r := x.r
	if fresh, err := r.d.Forge.Get(x.p.Number); err == nil {
		x.p, x.head = fresh, fresh.HeadSHA
	}
	dec := r.readOne(x.p)
	if dec.Action == landrule.Skip && strings.HasPrefix(dec.Reason, "could not read it") {
		r.log.Warn("read again after Copilot's review failed; the first decision stands", "number", x.p.Number, "reason", dec.Reason)
		return nil
	}
	x.dec = dec
	var failing []string
	for _, c := range dec.Failing {
		failing = append(failing, c.Name)
	}
	x.ev(core.EvLandRead, core.LandReadData{Number: x.p.Number, Answer: dec.Answer, Action: string(dec.Action),
		Reason: dec.Reason, Comments: len(dec.Fix), Failing: failing, URL: x.p.URL})
	switch dec.Action {
	case landrule.Merge, landrule.FixMerge, landrule.FixWait:
		return nil
	case landrule.Skip:
		return &result{verdict: core.VerdictSkipped, reason: orDefault(dec.Reason, "not reviewed")}
	default:
		return &result{verdict: core.VerdictSkipped, reason: "unknown action " + string(dec.Action)}
	}
}

// dryCopilot is the dry run's line for a pull request whose land would wait for Copilot's review, or "".
func (r *runner) dryCopilot(p core.PullRequest, dec landrule.Decision) string {
	limit := r.d.Cfg.Land.CopilotWait
	if limit <= 0 || dec.Action == landrule.Skip {
		return ""
	}
	if requested, reviewed, ok := r.copilotState(p.Number, false); !ok || !requested || reviewed {
		return ""
	}
	if blocked, _ := askCopilotBlocked(&pr{r: r, p: p, id: core.LandPkg(p.Number), dec: dec, head: p.HeadSHA}); blocked {
		return "Copilot is blocked by billing; would not wait for its review"
	}
	return "would wait for Copilot's review, at most " + config.FormatDuration(limit)
}
