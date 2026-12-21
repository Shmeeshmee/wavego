package land

import (
	"fmt"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// The land's decision before a fix session for failing checks (v2.25 SPEC L1 to L3): a stale branch is
// updated, failed jobs are re-run once per head commit, and a check that also fails on the base's head waits
// for the base instead of a fix session.

// The actions of a ciVerdict.
const (
	ciFix      = "fix"       // a fix session, as before v2.25
	ciUpdate   = "update"    // L1: the branch is behind its base; update it and wait for new checks
	ciRerun    = "rerun"     // L2: re-run the failed jobs and wait for them
	ciWaitBase = "wait_base" // L3: the same checks fail on the base's head; wait for the base
	ciLeft     = "left"      // L3: the base stayed red for land.base_wait; the pull request is left
)

// ciVerdict is decideFailure's answer.
type ciVerdict struct {
	Action      string // "fix" | "update" | "rerun" | "wait_base" | "left"
	Reason      string
	BaseFailing []core.Check // for wait_base
}

// ciMemo is what one pull request's land keeps of L1 to L3 between rounds, for their once-only rules.
type ciMemo struct {
	updated    bool           // L1 updated the branch: once per land per pull request
	reruns     map[string]int // L2's re-runs by head commit
	rerun      *rerunPending  // the checks of the last re-run, until their result is read
	baseHead   string         // the base's head commit, as Behind last gave it
	baseWaited time.Duration  // how long L3 waited so far, against land.base_wait
	note       string         // what L2 and L3 found, for the next fix session's brief (ciNote)
}

// rerunPending is a re-run of failed jobs whose result is not read yet.
type rerunPending struct {
	head   string
	checks []string // the names of the checks re-run
	first  []string // the first failure lines of their earlier logs
}

// maxFirstFailures is how many first failure lines land.flaky and the report keep (SPEC L2).
const maxFirstFailures = 10

// The next step after onFailure.
type ciNext int

const (
	nextFix      ciNext = iota // a fix session for the failing checks
	nextChecks                 // wait for new checks, one poll first
	nextConflict               // a fix session that resolves a conflict with the base
)

// failingOnly reports whether the decision's fix session would be for failing checks alone: no comments, no
// suggestions, and an action that merges after it (a FixWait asks the reviewer again after its session, so it
// keeps its session).
func failingOnly(dec landrule.Decision) bool {
	return dec.Action == landrule.FixMerge && len(dec.Failing) > 0 && len(dec.Fix) == 0 && len(dec.Suggest) == 0
}

// decideFailure decides, in the order L1, L2, L3, whose failure the failing checks are, and takes the
// once-only rules: one update per land, land.rerun_failed re-runs per head commit, land.base_wait in all.
func (x *pr) decideFailure(failed []core.Check) ciVerdict {
	r, n, cfg := x.r, x.p.Number, x.r.d.Cfg.Land
	if x.ci.reruns == nil {
		x.ci.reruns = map[string]int{}
	}
	behind, baseHead, err := r.d.Forge.Behind(n)
	if err != nil {
		r.log.Warn("read whether the branch is behind failed", "number", n, "err", err)
		behind, baseHead = false, ""
	}
	x.ci.baseHead = baseHead
	var notes []string
	if x.ci.reruns[x.head] > 0 {
		notes = append(notes, "re-run failed again")
	}
	// L1: the checks ran on an old base.
	if behind && !x.ci.updated {
		x.ci.updated = true
		return ciVerdict{Action: ciUpdate, Reason: fmt.Sprintf("the checks ran on an old %s", x.p.Base)}
	}
	// L2: flaky jobs, on a branch that is up to date.
	if !behind && cfg.RerunFailed > 0 && x.ci.reruns[x.head] < cfg.RerunFailed && len(runIDs(failed)) > 0 {
		x.ci.reruns[x.head]++
		return ciVerdict{Action: ciRerun, Reason: "re-run the failed jobs of " + names(failed)}
	}
	// L3: a red base.
	if cfg.BaseWait > 0 && baseHead != "" {
		base, err := r.d.Forge.BaseChecks(baseHead)
		if err != nil {
			r.log.Warn("read the checks of the base failed", "number", n, "sha", baseHead, "err", err)
		} else if red := redOnBoth(failed, base); len(red) > 0 {
			if x.ci.baseWaited >= cfg.BaseWait {
				return ciVerdict{Action: ciLeft, Reason: x.baseTimeout(red, baseHead), BaseFailing: red}
			}
			return ciVerdict{Action: ciWaitBase, BaseFailing: red,
				Reason: fmt.Sprintf("%s is red: %s fails on %s", x.p.Base, names(red), shortSHA(baseHead))}
		} else {
			notes = append(notes, "passes on "+x.p.Base)
		}
	}
	x.ci.note = strings.Join(notes, "; ")
	return ciVerdict{Action: ciFix}
}

// ciNote is what L2 and L3 found before the next fix session ("re-run failed again", "passes on main"), for
// its brief; "" when neither ran.
func (x *pr) ciNote() string { return x.ci.note }

// onFailure acts on decideFailure for failing checks: it updates the branch, re-runs the failed jobs or waits
// for the base. It returns what comes next; stop set: the pull request ends with it.
func (x *pr) onFailure(failed []core.Check) (ciNext, *result) {
	r, n := x.r, x.p.Number
	x.ci.rerun = nil // a re-run whose checks failed again: L3 or a fix session is next
	for {
		v := x.decideFailure(failed)
		switch v.Action {
		case ciUpdate:
			if err := r.d.Forge.UpdateBranch(n); err != nil {
				r.say("#%d: %s does not merge cleanly (%v); the fix session resolves it", n, x.p.Base, err)
				return nextConflict, nil
			}
			x.ev(core.EvLandStale, core.LandStaleData{Number: n, BaseHead: x.ci.baseHead})
			r.say("#%d: the checks ran on an old %s; updated the branch and ran them again", n, x.p.Base)
			x.refresh()
			return nextChecks, nil
		case ciRerun:
			first := x.firstFailures(failed)
			if err := r.d.Forge.RerunFailed(runIDs(failed)); err != nil {
				r.log.Warn("re-run the failed jobs failed", "number", n, "err", err)
				continue // the re-run is used up: L3 or a fix session
			}
			var checks []string
			for _, c := range failed {
				checks = append(checks, c.Name)
			}
			x.ci.rerun = &rerunPending{head: x.head, checks: checks, first: first}
			r.say("#%d: re-ran the failed jobs of %s", n, names(failed))
			return nextChecks, nil
		case ciWaitBase:
			return x.waitBase(v)
		case ciLeft:
			return nextFix, &result{verdict: core.VerdictLeft, stage: core.StageCI, commit: x.head, reason: v.Reason}
		default:
			return nextFix, nil
		}
	}
}

// ciPassed is told the checks passed: after a re-run of failed jobs that is a flaky check (SPEC L2).
func (x *pr) ciPassed() {
	p := x.ci.rerun
	x.ci.rerun = nil
	if p == nil {
		return
	}
	x.ev(core.EvLandFlaky, core.LandFlakyData{Number: x.p.Number, Checks: p.checks, FirstFailures: p.first})
	x.r.say("#%d: %s failed, then passed when re-run: a flaky check; it is listed in the report under Flaky checks",
		x.p.Number, strings.Join(p.checks, ", "))
}

// baseRedData is land.base_red's data with the base's name and the waiting reason, which the report shows.
type baseRedData struct {
	core.LandBaseRedData
	Base   string `json:"base,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// waitBase waits for the base's head to pass the checks that fail on both, polling every land.base_poll for
// what is left of land.base_wait (SPEC L3). When it turns green the branch is updated and its checks awaited
// again; that update is not L1's.
func (x *pr) waitBase(v ciVerdict) (ciNext, *result) {
	r, n, cfg := x.r, x.p.Number, x.r.d.Cfg.Land
	sha := x.ci.baseHead
	var checks []string
	for _, c := range v.BaseFailing {
		checks = append(checks, c.Name)
	}
	x.ev(core.EvLandBaseRed, baseRedData{LandBaseRedData: core.LandBaseRedData{Number: n, Checks: checks, SHA: sha},
		Base: x.p.Base, Reason: v.Reason})
	r.say("#%d: %s; no fix session: waiting for %s to turn green, at most %s", n, v.Reason, x.p.Base,
		config.FormatDuration(cfg.BaseWait-x.ci.baseWaited))
	poll := cfg.BasePoll
	if poll <= 0 {
		poll = config.DefaultBasePoll
	}
	for {
		left := cfg.BaseWait - x.ci.baseWaited
		if left <= 0 {
			return nextFix, &result{verdict: core.VerdictLeft, stage: core.StageCI, commit: x.head,
				reason: x.baseTimeout(v.BaseFailing, sha)}
		}
		start := r.d.Clock.Now()
		select {
		case <-r.drainCh:
			res := x.interrupted()
			return nextFix, &res
		case <-r.stopCh:
			res := x.interrupted()
			return nextFix, &res
		case <-r.d.Clock.After(min(poll, left)):
		}
		x.ci.baseWaited += r.d.Clock.Since(start)
		_, head, err := r.d.Forge.Behind(n)
		if err != nil || head == "" {
			continue
		}
		base, err := r.d.Forge.BaseChecks(head)
		if err != nil {
			continue
		}
		x.ci.baseHead = head
		if !stillRed(checks, base) {
			x.ev(core.EvLandBaseGreen, core.LandBaseGreenData{Number: n, SHA: head})
			if err := r.d.Forge.UpdateBranch(n); err != nil {
				r.say("#%d: %s is green again on %s, but does not merge cleanly (%v); the fix session resolves it",
					n, x.p.Base, shortSHA(head), err)
				return nextConflict, nil
			}
			r.say("#%d: %s is green again on %s; updated the branch and ran the checks again", n, x.p.Base, shortSHA(head))
			x.refresh()
			return nextChecks, nil
		}
		sha = head
	}
}

// baseTimeout is the reason of a pull request left because its base stayed red for land.base_wait.
func (x *pr) baseTimeout(red []core.Check, sha string) string {
	return fmt.Sprintf("%s is red: %s has failed on %s for %s; fix %s, then land again", x.p.Base, names(red),
		shortSHA(sha), config.FormatDuration(x.r.d.Cfg.Land.BaseWait), x.p.Base)
}

// refresh reads the pull request again after the forge updated its branch, for its new head.
func (x *pr) refresh() {
	if fresh, err := x.r.d.Forge.Get(x.p.Number); err == nil {
		x.p, x.head = fresh, fresh.HeadSHA
	}
}

// firstFailures reads the logs of the failed checks for their first failure lines, at most
// maxFirstFailures in all.
func (x *pr) firstFailures(failed []core.Check) []string {
	var out []string
	for _, c := range failed {
		if len(out) >= maxFirstFailures {
			break
		}
		l, err := x.r.d.Forge.FailedLog(c, logTail)
		if err != nil {
			continue
		}
		out = append(out, FirstFailures(l, maxFirstFailures-len(out))...)
	}
	return out
}

// runIDs returns the workflow runs of the failed checks, once each, in order.
func runIDs(failed []core.Check) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range failed {
		if c.RunID != "" && !seen[c.RunID] {
			seen[c.RunID] = true
			out = append(out, c.RunID)
		}
	}
	return out
}

// redOnBoth returns the failed checks that also fail on the base (a check that never started is not a
// failure).
func redOnBoth(failed, base []core.Check) []core.Check {
	red := map[string]bool{}
	for _, c := range base {
		if c.State == core.CheckFail && !c.Blocked {
			red[c.Name] = true
		}
	}
	var out []core.Check
	for _, c := range failed {
		if red[c.Name] {
			out = append(out, c)
		}
	}
	return out
}

// stillRed reports whether any of the named checks fails or has not finished on the base: green is all of
// them passed, skipped or gone.
func stillRed(names []string, base []core.Check) bool {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	for _, c := range base {
		if want[c.Name] && !c.Blocked && (c.State == core.CheckFail || c.State == core.CheckPending) {
			return true
		}
	}
	return false
}

// shortSHA is the first 7 characters of a commit.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// FirstFailures returns the first failure lines of a check's log, at most max of them (v2.25 SPEC L2): the
// lines that start, after their indentation, with "--- FAIL", "FAIL" (as a word) or "panic:", in order, each
// once. The job and step columns and the timestamp gh run view --log-failed puts before each line are
// dropped. max <= 0 returns none.
func FirstFailures(log string, max int) []string {
	if max <= 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range strings.Split(log, "\n") {
		line := strings.TrimSpace(logText(strings.TrimRight(raw, "\r")))
		if !isFailure(line) || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
		if len(out) == max {
			break
		}
	}
	return out
}

// isFailure reports whether a trimmed log line is a failure line of a Go test run.
func isFailure(line string) bool {
	switch {
	case strings.HasPrefix(line, "--- FAIL"), strings.HasPrefix(line, "panic:"):
		return true
	case strings.HasPrefix(line, "FAIL"):
		rest := line[len("FAIL"):]
		return rest == "" || rest[0] == ' ' || rest[0] == '\t'
	}
	return false
}

// logText drops what gh run view --log-failed writes before a line of the job's output: "job<TAB>step<TAB>"
// and an RFC 3339 timestamp with a space after it.
func logText(line string) string {
	if parts := strings.SplitN(line, "\t", 3); len(parts) == 3 {
		rest := parts[2]
		if sp := strings.IndexByte(rest, ' '); sp > 0 {
			if _, err := time.Parse(time.RFC3339Nano, rest[:sp]); err == nil {
				return rest[sp+1:]
			}
		}
		if _, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(rest)); err == nil {
			return ""
		}
	}
	return line
}
