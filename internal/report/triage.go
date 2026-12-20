package report

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// TriageNotFinished is the line of a run whose triage session failed or wrote nothing (v2.0 SPEC §4).
const TriageNotFinished = "Triage did not finish: the session failed or wrote no diagnosis. Nothing else changed; " +
	"the reason is under Warnings."

// triagePath is the triage session's diagnosis in the run folder.
func (v *View) triagePath() string { return filepath.Join(v.Dir, core.TriageFile) }

// Triage is the diagnosis of the run's last end as triage.md gives it, and whether there is one: nil state,
// a triage still running, or one that did not finish give false.
func (v *View) Triage() (triage.Result, bool) {
	t := v.State.Triage
	if t == nil || !t.Done || !t.Finished {
		return triage.Result{}, false
	}
	r := triage.Result{Kind: t.Kind, Next: t.Next, Confidence: t.Confidence, Finished: true, Cost: t.CostUSD}
	if md, ok := readText(v.triagePath()); ok {
		if p, _ := triage.Parse([]byte(md)); p.Finished {
			r.Cause, r.Next = p.Cause, p.Next
		}
	}
	return r, true
}

// writeTriage writes the Triage block at the top of a report: the kind, the confidence, the next step and the
// cause, or the line saying triage did not finish; nothing when the run has had none. full writes the whole
// next step and cause; else they are cut (the summary).
func (v *View) writeTriage(b *strings.Builder, full bool) {
	t := v.State.Triage
	if t == nil {
		return
	}
	b.WriteString("\n## Triage\n\n")
	switch {
	case !t.Done:
		if v.Active() {
			b.WriteString("Triage is running: one read-only session looks for the cause.\n")
		} else {
			b.WriteString(TriageNotFinished + "\n")
		}
		return
	case !t.Finished:
		fmt.Fprintf(b, "%s Cost: %s.\n", TriageNotFinished, Cost(t.CostUSD))
		return
	}
	r, _ := v.Triage()
	conf := r.Confidence
	if conf == "" {
		conf = "not given"
	}
	fmt.Fprintf(b, "- Kind: **%s**, confidence %s\n", orDash(r.Kind), conf)
	if full {
		fmt.Fprintf(b, "- Next step: %s\n", indentList(r.Next))
		if r.Cause != "" {
			fmt.Fprintf(b, "- Cause: %s\n", indentList(r.Cause))
		}
	} else {
		fmt.Fprintf(b, "- Next step: %s\n", clip(r.Next, 300))
		if r.Cause != "" {
			fmt.Fprintf(b, "- Cause: %s\n", clip(r.Cause, 400))
		}
	}
	fmt.Fprintf(b, "- Diagnosis: %s in the run folder (cost %s)\n", core.TriageFile, Cost(t.CostUSD))
}

// TriageCost is the cost of the run's triage session, 0 without one.
func (v *View) TriageCost() float64 {
	if v.State.Triage == nil {
		return 0
	}
	return v.State.Triage.CostUSD
}

// indentList makes a text of several lines fit one list item: its later lines indented by two spaces.
func indentList(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "-"
	}
	return strings.ReplaceAll(s, "\n", "\n  ")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
