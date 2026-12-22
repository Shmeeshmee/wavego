package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// LandRow is one pull request of a land run (SPEC §5): what was read, what was done and what came of it.
type LandRow struct {
	Pkg      core.PackageID `json:"pkg"`
	Number   int            `json:"number"`
	Answer   string         `json:"answer"`  // land.read's answer, "-" before it was read
	Action   string         `json:"action"`  // land.read's action
	Result   string         `json:"result"`  // the package's status: merged | waiting | skipped | left | failed | ...
	Reason   string         `json:"reason"`  // the verdict's reason, else land.read's
	CI       string         `json:"ci"`      // the last land.ci state
	Replies  int            `json:"replies"` // replies posted
	Sessions int            `json:"sessions"`
	Usage    core.Usage     `json:"usage"`
	Address  string         `json:"address"`          // the pull request's address, or "#<number>" when it is not known
	Stage    string         `json:"stage,omitempty"`  // where it stopped: a waiting one's stage (review | ci_blocked | protected)
	Todo     string         `json:"todo,omitempty"`   // a waiting one: what the owner does next (WaitingText)
	Method   string         `json:"method,omitempty"` // a merged one: its land.merged method (squash | merge | rebase)
}

// IsLand tells whether the view is of a land run.
func (v *View) IsLand() bool {
	return v.State.Kind == core.RunKindLand || core.RunKind(v.State.Prefix) == core.RunKindLand
}

// pullPath is the part of a pull request's address before its number.
const pullPath = "/pull/"

// PRBase returns the address of the pull requests of repo without their number ("https://host/o/r/pull/"),
// taken from the pull request of any run of repo in runs; "" when none has one.
func PRBase(runs []core.RunSummary, repo string) string {
	for _, r := range runs {
		if r.Repo != repo || r.Outcome.PRURL == "" {
			continue
		}
		if i := strings.LastIndex(r.Outcome.PRURL, pullPath); i > 0 {
			return r.Outcome.PRURL[:i+len(pullPath)]
		}
	}
	return ""
}

// SetPRBase sets PRBase from the run history (PRBase of runs), unless the view has one.
func (v *View) SetPRBase(runs []core.RunSummary) {
	if v.PRBase == "" && v.IsLand() {
		v.PRBase = PRBase(runs, v.State.Repo)
	}
}

// Address is the address of pull request n: the one its land.read gave, else PRBase with n, else "#n".
func (v *View) Address(n int) string {
	if u := v.PRURLs[n]; u != "" {
		return u
	}
	if v.PRBase != "" {
		return v.PRBase + strconv.Itoa(n)
	}
	return "#" + strconv.Itoa(n)
}

// LandRows returns one row per pull request of a land run, in the run's order.
func (v *View) LandRows() []LandRow {
	var out []LandRow
	red := v.baseRedReasons()
	methods := v.mergeMethods()
	for _, b := range v.State.Batches {
		for _, p := range b.Packages {
			n := core.LandNumber(p.ID)
			r := LandRow{Pkg: p.ID, Number: n, Result: p.Status, Reason: p.Reason, Sessions: v.Sessions[p.ID],
				Usage: p.Session.Usage, Answer: "-", Action: "-", Stage: p.Stage}
			if l := p.Land; l != nil {
				if l.Number > 0 {
					n, r.Number = l.Number, l.Number
				}
				r.Answer, r.Action, r.CI, r.Replies = dash(l.Answer), dash(l.Action), l.CI, l.Replies
				if r.Reason == "" {
					r.Reason = l.Reason
				}
			}
			r.Method = methods[p.ID]
			if why := red[p.ID]; why != "" {
				r.Reason = why // waiting for a red base (v2.25 SPEC L3)
			}
			if n > 0 {
				r.Address = v.Address(n)
			}
			if r.Result == core.PkgWaiting {
				r.Todo = WaitingText(r.Stage, r.Reason)
			}
			out = append(out, r)
		}
	}
	return out
}

// AnswerText is how a land.read answer reads in a table: the comment words with their slash, and
// "reviewed (say-so)" for the owner's say-so (landrule.AnswerText).
func AnswerText(a string) string { return landrule.AnswerText(a) }

// ActionText is how a land.read action reads in a table.
func ActionText(a string) string {
	switch a {
	case "fix_merge":
		return "fix, merge"
	case "fix_wait":
		return "fix, wait"
	}
	return a
}

// resultText is how a land table shows a pull request's result and reason: one waiting on the owner reads
// "waiting on you" with what to do (WaitingText); any other as it is.
func (r LandRow) resultText() (result, reason string) {
	if r.Result == core.PkgWaiting {
		return waitingResult, r.Todo
	}
	return r.mergedText(), r.Reason
}

// mergedText is the result of a merged pull request with its method (v2.27 SPEC M2), "merged (merge
// commit)"; any other result as it is.
func (r LandRow) mergedText() string {
	if r.Result != core.PkgMerged || r.Method == "" {
		return r.Result
	}
	m := r.Method
	if m == "merge" {
		m = "merge commit"
	}
	return r.Result + " (" + m + ")"
}

// mergeMethods returns the method of each pull request's last land.merged event.
func (v *View) mergeMethods() map[core.PackageID]string {
	out := map[core.PackageID]string{}
	for _, e := range v.Events {
		if e.Type != core.EvLandMerged {
			continue
		}
		var d core.LandMergedData
		if e.Decode(&d) == nil && d.Method != "" {
			out[e.Pkg] = d.Method
		}
	}
	return out
}

// writeLandStatus prints the table of a land run's pull requests, for WriteStatus, then the action of each
// pull request waiting on the owner.
func (v *View) writeLandStatus(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PR\tANSWER\tACTION\tRESULT\tREASON\tSESSIONS\tCOST\tADDRESS")
	for _, r := range v.LandRows() {
		result := r.mergedText()
		if result == core.PkgWaiting {
			result = waitingResult
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", r.Pkg, AnswerText(r.Answer), ActionText(r.Action), result,
			dash(r.Reason), r.Sessions, UsageCost(r.Usage), dash(r.Address))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	// The actions would make the table too wide for a terminal: they follow it, one line each.
	if waiting := v.WaitingOnYou(); len(waiting) > 0 {
		fmt.Fprintln(w, "\nwaiting on you:")
		for _, l := range waiting {
			fmt.Fprintln(w, "  "+l)
		}
	}
	return nil
}

// writeLandMarkdown writes the pull request table of a land run's report, in place of the package table.
func (v *View) writeLandMarkdown(b *strings.Builder) {
	b.WriteString("\n## Pull requests\n\n")
	if v.Note != "" {
		b.WriteString("Note from the owner: " + strings.Join(strings.Fields(v.Note), " ") + "\n\n")
	}
	b.WriteString("| Pull request | Answer | Action | Result | Reason | Sessions | Cost | Address |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	for _, r := range v.LandRows() {
		result, reason := r.resultText()
		cells := []string{string(r.Pkg), AnswerText(r.Answer), ActionText(r.Action), result, reason,
			strconv.Itoa(r.Sessions), UsageCost(r.Usage), r.Address}
		for i := range cells {
			cells[i] = cell(cells[i])
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}
	v.writeFlakyMarkdown(b)
}

// FlakyCheck is one land.flaky of a land run (v2.25 SPEC L2): checks that failed, then passed when their jobs
// were re-run, with the first failure lines of the earlier log.
type FlakyCheck struct {
	Pkg           core.PackageID `json:"pkg"`
	Number        int            `json:"number"`
	Checks        []string       `json:"checks"`
	FirstFailures []string       `json:"first_failures"`
}

// FlakyChecks returns the land.flaky events of the run, in order.
func (v *View) FlakyChecks() []FlakyCheck {
	var out []FlakyCheck
	for _, e := range v.Events {
		if e.Type != core.EvLandFlaky {
			continue
		}
		var d core.LandFlakyData
		if e.Decode(&d) != nil {
			continue
		}
		n := d.Number
		if n == 0 {
			n = core.LandNumber(e.Pkg)
		}
		out = append(out, FlakyCheck{Pkg: e.Pkg, Number: n, Checks: d.Checks, FirstFailures: d.FirstFailures})
	}
	return out
}

// writeFlakyMarkdown writes the "Flaky checks" section of a land report, so the owner can fix the tests;
// nothing when no check was flaky.
func (v *View) writeFlakyMarkdown(b *strings.Builder) {
	flaky := v.FlakyChecks()
	if len(flaky) == 0 {
		return
	}
	b.WriteString("\n## Flaky checks\n\nThese failed, then passed when their jobs were re-run; the pull requests went on to merge. Fix the tests.\n\n")
	for _, f := range flaky {
		fmt.Fprintf(b, "- %s: %s\n", v.Address(f.Number), strings.Join(f.Checks, ", "))
		for _, l := range f.FirstFailures {
			b.WriteString("  - `" + strings.ReplaceAll(strings.Join(strings.Fields(l), " "), "`", "'") + "`\n")
		}
	}
}

// baseRedReasons returns the waiting reason of each pull request a land is waiting on a red base for (v2.25
// SPEC L3): "main is red: <check> fails on <sha>", from its last land.base_red, until its land.base_green or
// its end.
func (v *View) baseRedReasons() map[core.PackageID]string {
	out := map[core.PackageID]string{}
	for _, e := range v.Events {
		switch e.Type {
		case core.EvLandBaseRed:
			var d core.LandBaseRedData
			if e.Decode(&d) != nil {
				continue
			}
			why := d.Reason
			if why == "" {
				sha := d.SHA
				if len(sha) > 7 {
					sha = sha[:7]
				}
				why = fmt.Sprintf("%s is red: %s fails on %s", orBase(d.Base), strings.Join(d.Checks, ", "), sha)
			}
			out[e.Pkg] = why
		case core.EvLandBaseGreen, core.EvPkgFinalized:
			delete(out, e.Pkg)
		}
	}
	return out
}

// orBase is the base's name, "the base" when the event did not give it.
func orBase(base string) string {
	if base == "" {
		return "the base"
	}
	return base
}

// landLeftToDo lists what is left after a land: first the pull requests waiting on the owner, one action
// each (WaitingOnYou), then the ones left or that failed.
func (v *View) landLeftToDo() []string {
	out := v.WaitingOnYou()
	for _, r := range v.LandRows() {
		why := ""
		if r.Reason != "" {
			why = " (" + r.Reason + ")"
		}
		switch r.Result {
		case core.PkgLeft, core.PkgFailed, core.PkgInterrupted:
			out = append(out, fmt.Sprintf("%s %s%s: read `wavego logs %s %s`, then look at %s", r.Pkg, r.Result, why, v.ID, r.Pkg, r.Address))
		}
	}
	switch v.State.Status {
	case core.RunRunning, core.RunDraining, "":
		out = append(out, fmt.Sprintf("the land is still going; follow it with `wavego status %s --watch`", v.ID))
	case core.RunStopped, core.RunInterrupted:
		out = append(out, "the land stopped; run `wavego land` again for what is left")
	}
	if len(out) == 0 {
		out = append(out, "nothing")
	}
	return out
}

// landURL is the address a land.read carries (core.LandReadData.URL).
type landURL struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// noteLandEvent records what a view keeps of a land event: the pull request's address when land.read has one.
func (v *View) noteLandEvent(e core.Event) {
	if e.Type != core.EvLandRead {
		return
	}
	var d landURL
	if json.Unmarshal(e.Data, &d) != nil || d.URL == "" {
		return
	}
	n := d.Number
	if n == 0 {
		n = core.LandNumber(e.Pkg)
	}
	if n > 0 {
		v.PRURLs[n] = d.URL
	}
}

// prCount is "1 pull request" or "n pull requests".
func prCount(n int) string {
	if n == 1 {
		return "1 pull request"
	}
	return fmt.Sprintf("%d pull requests", n)
}
