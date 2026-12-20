package store

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The total rows of v2.4 (SPEC §2). Across the three queries a package (an integration session left out) counts
// as Done (done, or a land's pull request merged), NotDone (failed, left, interrupted), Held, or Waiting: not
// ended yet (pending, queued, running, or a land's pull request waiting on its reviewer). A skipped pull
// request counts in none. Session sums the session time of every package and integration session; PeakMax is
// the highest peak (a max, not a sum).

// addPkg adds one package (or integration session) of a run to t; not its cost and tokens, which the callers
// take from the rows they sum.
func addPkg(t *core.Totals, p *HistoryPkg) {
	t.Session += p.Duration
	t.PeakMax = max(t.PeakMax, p.Peak)
	if isIntegration(p.ID) {
		return
	}
	switch {
	case pkgDone(p.Verdict):
		t.Done++
	case pkgNotDone(p.Verdict):
		t.NotDone++
	case p.Verdict == core.PkgHeld:
		t.Held++
	case p.Verdict == core.PkgPending, p.Verdict == core.PkgQueued, p.Verdict == core.PkgRunning, p.Verdict == core.PkgWaiting:
		t.Waiting++
	}
}

// runsTotals sums the runs of a runs table: Rows the runs; Cost, Tokens and Partial (how many runs have a
// partial cost) from the runs' own figures, as the rows show them; Wall the sum of their durations so far;
// MergedPRs the plan runs whose pull request was merged (a land run's merges are those same pull requests);
// the package counts, Session and PeakMax from the packages the filter keeps. EstimateSum is not a total of a
// runs table: it stays 0.
func runsTotals(es []entry, now time.Time) core.Totals {
	t := core.Totals{Rows: len(es)}
	for i := range es {
		l := &es[i].HistoryLine
		t.Cost += l.Usage.CostUSD
		if l.Usage.Partial {
			t.Partial++
		}
		t.Tokens = t.Tokens.Add(tokensOf(l.Usage))
		t.Wall += runDur(l, now)
		if l.Kind == core.RunKindPlan && l.Outcome.PRMerged {
			t.MergedPRs++
		}
		for j := range l.Packages {
			addPkg(&t, &l.Packages[j])
		}
	}
	return t
}

// tokensOf is a usage without its split by model: the totals add counts, and merging maps for every row of a
// year of history costs time for nothing.
func tokensOf(u core.Usage) core.Usage {
	u.ByModel = nil
	return u
}

// RunTotals sums the packages of one run (v2.4): Rows its packages and integration sessions; Cost, Tokens and
// Partial (how many of their figures are partial) over them; Wall the run's duration so far; MergedPRs a
// land's merged pull requests; EstimateSum the estimates the run's packages were measured against.
func (q query) RunTotals(id string) (core.Totals, error) {
	l, err := q.lineOf(id)
	if err != nil {
		return core.Totals{}, err
	}
	t := core.Totals{Rows: len(l.Packages), Wall: runDur(&l, q.s.opt.Clock.Now())}
	for i := range l.Packages {
		p := &l.Packages[i]
		addUsage(&t, p.Usage)
		addPkg(&t, p)
		t.EstimateSum += p.Estimate
		if p.Verdict == core.PkgMerged || p.Merged {
			t.MergedPRs++
		}
	}
	return t, nil
}

// addUsage adds one package's figures to t.
func addUsage(t *core.Totals, u core.Usage) {
	t.Cost += u.CostUSD
	if u.Partial {
		t.Partial++
	}
	t.Tokens = t.Tokens.Add(tokensOf(u))
}

// lineOf is the history line of one run: folded from its folder, else the line history.jsonl keeps.
func (q query) lineOf(id string) (HistoryLine, error) {
	if dir, _ := q.s.findRun(id); dir != "" {
		l, err := q.s.lineOfFolder(dir)
		if err != nil {
			return HistoryLine{}, fmt.Errorf("totals of run %s: %w", id, err)
		}
		return l, nil
	}
	h, err := q.s.readHistory()
	if err != nil {
		return HistoryLine{}, err
	}
	l, ok := h.byID[id]
	if !ok {
		return HistoryLine{}, fmt.Errorf("totals: run %s is unknown; see `wavego status --all`", id)
	}
	return l, nil
}

// ActiveTotals sums the runs active now, running or draining (waiting runs are not: they have their own
// table) (v2.4): Rows the runs; Cost, Tokens and Partial (how many package and integration figures are
// partial) so far; Wall and Session so far; the package counts, Done of Done+NotDone+Held+Waiting being the
// "done of all"; EstimateSum the memory in use, the estimates of the packages running now (the last one each
// was queued or measured with). How many sessions run now is not a total: the callers count them in the runs'
// states (report.Running).
func (q query) ActiveTotals() (core.Totals, error) {
	es, err := q.all()
	if err != nil {
		return core.Totals{}, err
	}
	now := q.s.opt.Clock.Now()
	var t core.Totals
	for i := range es {
		l := &es[i].HistoryLine
		if l.Status != core.RunRunning && l.Status != core.RunDraining {
			continue
		}
		t.Rows++
		t.Wall += runDur(l, now)
		var est map[core.PackageID]int64
		for j := range l.Packages {
			p := &l.Packages[j]
			addUsage(&t, p.Usage)
			addPkg(&t, p)
			if p.Verdict != core.PkgRunning {
				continue
			}
			if est == nil {
				est = q.estimates(es[i].dir)
			}
			t.EstimateSum += est[p.ID]
		}
	}
	return t, nil
}

// estimates are the memory estimates of a run's packages: the last one each was queued with (pkg.queued) or
// measured against (mem.peak). A run without a folder has none.
func (q query) estimates(dir string) map[core.PackageID]int64 {
	out := map[core.PackageID]int64{}
	if dir == "" {
		return out
	}
	evs, _, _, err := (&run{s: q.s, id: filepath.Base(dir), dir: dir}).read()
	if err != nil {
		return out
	}
	for _, e := range evs {
		switch e.Type {
		case core.EvPkgQueued:
			var d core.PkgQueuedData
			if e.Decode(&d) == nil && d.Estimate != 0 {
				out[e.Pkg] = d.Estimate
			}
		case core.EvMemPeak:
			var d core.MemPeakData
			if e.Decode(&d) == nil && d.Estimate != 0 {
				out[e.Pkg] = d.Estimate
			}
		}
	}
	return out
}
