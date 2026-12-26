package report

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/graph"
)

// What the reports, `wavego status`, `wavego watch` and wave_status say of a graph run (v2.33 SPEC G5). Nothing
// here is used for a run with batches: its RunState.Graph is nil.

// waitsForMergeText is what a package says that is done and not in the feature branch yet.
const waitsForMergeText = "waits for its merge"

// WaitsOn is what a package of a graph run that has not started still waits on, in the plan's order: the
// packages of its after column that are not merged. Nil when it started, waits on nothing, or runs in a batch.
func WaitsOn(s core.RunState, p core.PkgState) []core.PackageID {
	switch p.Status {
	case "", core.PkgPending, core.PkgQueued, core.PkgHeld:
	default:
		return nil
	}
	var out []core.PackageID
	for _, id := range p.After {
		if q := s.Pkg(id); q == nil || !q.Merged {
			out = append(out, id)
		}
	}
	return out
}

// WaitsForMerge tells whether a package of a graph run is done and not merged yet.
func WaitsForMerge(s core.RunState, p core.PkgState) bool {
	return s.Graph != nil && p.Status == core.PkgDone && !p.Merged
}

// HoldsUp is how many packages wait on each package of a graph run that is not merged, directly or not. One
// that nothing waits on is left out; nil for a run with batches.
func HoldsUp(s core.RunState) map[core.PackageID]int {
	if s.Graph == nil {
		return nil
	}
	var nodes []graph.Node
	merged := map[core.PackageID]bool{}
	for _, b := range s.Batches {
		for _, p := range b.Packages {
			nodes = append(nodes, graph.Node{ID: p.ID, After: p.After})
			merged[p.ID] = p.Merged
		}
	}
	g, err := graph.New(nodes)
	if err != nil {
		return nil // the plan was checked before the run started: only damaged events come here
	}
	out := map[core.PackageID]int{}
	for _, n := range nodes {
		if k := len(g.HeldUp(n.ID, merged)); k > 0 {
			out[n.ID] = k
		}
	}
	return out
}

// GraphNote is what a package of a graph run says besides its status: what it waits on, that it waits for its
// merge or is merged, and how many it holds up (from HoldsUp). "" for a run with batches.
func GraphNote(s core.RunState, p core.PkgState, holds map[core.PackageID]int) string {
	if s.Graph == nil {
		return ""
	}
	var parts []string
	switch on := WaitsOn(s, p); {
	case len(on) > 0:
		parts = append(parts, "waits on "+idList(on))
	case p.Merged:
		parts = append(parts, "merged")
	case WaitsForMerge(s, p):
		parts = append(parts, waitsForMergeText)
	}
	if n := holds[p.ID]; n > 0 {
		parts = append(parts, fmt.Sprintf("holds up %d", n))
	}
	return strings.Join(parts, ", ")
}

// MergedText is "2 of 6 packages merged" for a graph run, "" for a run with batches.
func MergedText(s core.RunState) string {
	if s.Graph == nil {
		return ""
	}
	n, all := 0, 0
	for _, b := range s.Batches {
		for _, p := range b.Packages {
			all++
			if p.Merged {
				n++
			}
		}
	}
	return fmt.Sprintf("%d of %d %s merged", n, all, plural(all, "package", "packages"))
}

// SessionName is how a session wavego starts itself is called in a graph run: "join 2" and "finish". Any other
// id, and every id of a run with batches, is its own name.
func SessionName(s core.RunState, id core.PackageID) string {
	if s.Graph != nil {
		if k, ok := core.JoinOf(id); ok {
			return joinName(k)
		}
		if core.IntegrationBatch(id) > 0 {
			return finishName
		}
	}
	return string(id)
}

// finishName is the name of a graph run's finishing session.
const finishName = "finish"

func joinName(k int) string { return fmt.Sprintf("join %d", k) }

// JoinWhy says why a join session started (core.JoinState.Why).
func JoinWhy(why string) string {
	switch why {
	case core.JoinConflict:
		return "a merge conflicts"
	case core.JoinCheck:
		return "the merge check failed"
	case core.JoinNotes:
		return "open integration notes"
	}
	return why
}

// JoinResult is what became of a join session: running, done, failed, or interrupted when its run ended (active
// false) without it.
func JoinResult(j core.JoinState, active bool) string {
	if j.Status == core.JoinRunning && !active {
		return core.PkgInterrupted
	}
	return j.Status
}

// joinFailed is why a join failed; "" for one that did not.
func joinFailed(j core.JoinState) string {
	if j.Status != core.JoinFailed {
		return ""
	}
	return j.Reason
}

// lastJoinFailed is the run's last join when it failed and that still stands: not while the run goes on, nor once
// a resume got past it (something was merged after it, or the finishing session started). A join that failed
// merged nothing.
func lastJoinFailed(s core.RunState) (core.JoinState, bool) {
	switch s.Status {
	case core.RunRunning, core.RunDraining, core.RunFinished:
		return core.JoinState{}, false
	}
	for _, b := range s.Batches {
		if len(b.Joins) == 0 {
			continue
		}
		j := b.Joins[len(b.Joins)-1]
		if j.Status != core.JoinFailed || b.Integration != nil {
			return core.JoinState{}, false
		}
		for _, p := range b.Packages {
			if p.Merged && !j.Session.Started.IsZero() && p.MergedAt.After(j.Session.Started) {
				return core.JoinState{}, false
			}
		}
		return j, true
	}
	return core.JoinState{}, false
}

// joinReportPath is the report.md of join session k.
func (v *View) joinReportPath(k int) string {
	return filepath.Join(core.JoinDir(v.Dir, k), "report.md")
}

func idList(ids []core.PackageID) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = string(id)
	}
	return strings.Join(out, ", ")
}

// graphResult is the Result cell of a package: its status, and for a done one that it waits for its merge.
func (v *View) graphResult(p core.PkgState) string {
	if WaitsForMerge(v.State, p) {
		return p.Status + ", " + waitsForMergeText
	}
	return p.Status
}

// writeGraphPackages writes the tables of a graph run's report: the packages with what they wait on and when
// they were merged, then the join and finishing sessions with their reason and cost.
func (v *View) writeGraphPackages(b *strings.Builder, now time.Time) {
	b.WriteString("\n## Packages\n\n")
	b.WriteString("| Package | Type | Waits on | Result | Merged at | Commit | Model | Effort | Duration | Queue wait | Tokens in | Tokens out | Cache read | Cache write | Cost | Peak memory | Failed at |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, bt := range v.State.Batches {
		for _, p := range bt.Packages {
			u := p.Session.Usage
			row(b, string(p.ID), v.TypeOf(p.ID), idList(p.After), v.graphResult(p), stamp(p.MergedAt), short(p.Commit),
				p.Session.Model, p.Session.Effort, Dur(pkgTime(p, now)), v.waitText(p.ID), Tokens(u.Input), Tokens(u.Output),
				Tokens(u.CacheRead), Tokens(u.CacheWrite), UsageCost(u), Bytes(p.Session.PeakBytes), pkgFailedAt(p))
		}
	}
	b.WriteString("\n## Joins\n\n")
	b.WriteString("| Session | Reason | To merge | Result | Head | Model | Effort | Duration | Tokens in | Tokens out | Cache read | Cache write | Cost | Peak memory | Failed at |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	line := func(name, why, merges, result, head string, in core.SessionState, where string) {
		u := in.Usage
		row(b, name, why, merges, result, short(head), in.Model, in.Effort, Dur(in.Total(now)), Tokens(u.Input), Tokens(u.Output),
			Tokens(u.CacheRead), Tokens(u.CacheWrite), UsageCost(u), Bytes(in.PeakBytes), where)
	}
	for _, bt := range v.State.Batches {
		for _, j := range bt.Joins {
			line(joinName(j.K), JoinWhy(j.Why), idList(j.Packages), JoinResult(j, v.Active()), j.Head, j.Session, joinFailed(j))
		}
		line(finishName, "", "", v.integrationResult(bt), bt.Head, sessionOrNone(bt.Integration), v.finishFailed(bt.N))
	}
}

// writeGraphSummary writes the package table of a graph run's short summary, joins and the finish included.
func (v *View) writeGraphSummary(b *strings.Builder, now time.Time) {
	b.WriteString("\n## Packages\n\n")
	b.WriteString("| Package | Waits on | Result | Merged at | Duration | Cost | Failed at |\n|---|---|---|---|---|---|---|\n")
	for _, bt := range v.State.Batches {
		for _, p := range bt.Packages {
			row(b, string(p.ID), idList(p.After), v.graphResult(p), stamp(p.MergedAt), Dur(pkgTime(p, now)),
				UsageCost(p.Session.Usage), clip(pkgFailedAt(p), 80))
		}
		for _, j := range bt.Joins {
			row(b, joinName(j.K)+" ("+JoinWhy(j.Why)+")", "", JoinResult(j, v.Active()), "", Dur(j.Session.Total(now)),
				UsageCost(j.Session.Usage), clip(joinFailed(j), 80))
		}
		in := sessionOrNone(bt.Integration)
		row(b, finishName, "", v.integrationResult(bt), "", Dur(in.Total(now)), UsageCost(in.Usage), clip(v.finishFailed(bt.N), 80))
	}
}

func sessionOrNone(s *core.SessionState) core.SessionState {
	if s == nil {
		return core.SessionState{}
	}
	return *s
}

// finishFailed is where the integration of batch n failed, "" when it did not.
func (v *View) finishFailed(n int) string {
	f, ok := v.IntFail[n]
	if !ok {
		return ""
	}
	return failedAt(f.Stage, f.Reason)
}

// waitText is a package's Queue wait cell.
func (v *View) waitText(id core.PackageID) string {
	d, ok := v.Waits[id]
	switch {
	case !ok:
		return "-"
	case d == 0:
		return "0s"
	}
	return Dur(d)
}

// JoinDoc is a join session of a graph run in a BatchDoc.
type JoinDoc struct {
	K        int              `json:"k"`
	Status   string           `json:"status"` // running | done | failed | interrupted
	Why      string           `json:"why"`    // conflict | check | notes
	Reason   string           `json:"reason,omitempty"`
	Packages []core.PackageID `json:"packages,omitempty"` // what was still to merge when it started
	PreHead  string           `json:"pre_head,omitempty"`
	Head     string           `json:"head,omitempty"`
	Session  SessionDoc       `json:"session"`
}

func (v *View) joinDocs(js []core.JoinState) []JoinDoc {
	var out []JoinDoc
	for _, j := range js {
		out = append(out, JoinDoc{K: j.K, Status: JoinResult(j, v.Active()), Why: j.Why, Reason: j.Reason, Packages: j.Packages,
			PreHead: j.PreHead, Head: j.Head, Session: sessionDoc(j.Session)})
	}
	return out
}

// graphGoesOn reports whether a graph run has work besides its questions: a question holds up only what waits on it
// (v2.33 SPEC G2), so a join session, a package waiting for its merge and one that is ready go on.
func graphGoesOn(st core.RunState) bool {
	if st.Graph == nil {
		return false
	}
	for _, b := range st.Batches {
		for _, j := range b.Joins {
			if j.Status == core.JoinRunning {
				return true
			}
		}
		for _, p := range b.Packages {
			switch p.Status {
			case core.PkgDone:
				if !p.Merged {
					return true
				}
			case core.PkgPending:
				if st.Status == core.RunRunning && !slices.ContainsFunc(p.After, func(id core.PackageID) bool {
					a := st.Pkg(id)
					return a == nil || !a.Merged
				}) {
					return true
				}
			}
		}
	}
	return false
}
