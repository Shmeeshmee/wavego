package store

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The causes of the insight "why runs stop", in the order the Overview shows them (v1.6 SPEC §6).
const (
	CauseCheck       = "check"
	CauseVerify      = "verify"
	CauseTimeout     = "timeout"
	CauseOOM         = "oom"
	CausePressure    = "pressure"
	CauseRateLimit   = "ratelimit"
	CauseIntegration = "integration"
	CauseBudget      = "budget"
	CauseInterrupted = "interrupted"
	CauseStopped     = "stopped"
)

// Causes lists the causes in their order.
var Causes = []string{CauseCheck, CauseVerify, CauseTimeout, CauseOOM, CausePressure, CauseRateLimit,
	CauseIntegration, CauseBudget, CauseInterrupted, CauseStopped}

// runCause is why a run that ended stopped before its end, or "" when nothing stopped it but its packages:
// the budget, the owner (`wavego stop`) or an interruption.
func runCause(l *HistoryLine) string {
	switch {
	case l.Status != core.RunStopped && l.Status != core.RunInterrupted:
		return ""
	case l.StopBy == "budget" || (l.Status == core.RunStopped && l.Budget > 0 && strings.Contains(l.Reason, "budget")):
		return CauseBudget
	case l.StopBy == "stop":
		return CauseStopped
	case l.Status == core.RunInterrupted:
		return CauseInterrupted
	}
	return ""
}

// pkgCause is why a package failed, by the stage it stopped at, or "".
func pkgCause(p *HistoryPkg) string {
	if isIntegration(p.ID) {
		if p.Verdict == core.PkgFailed {
			return CauseIntegration
		}
		return ""
	}
	if p.Verdict != core.PkgFailed && p.Verdict != core.PkgLeft {
		return ""
	}
	switch p.Stage {
	case core.StageVerify:
		return CauseVerify
	case core.StageTimeout:
		return CauseTimeout
	case core.StageOOM:
		return CauseOOM
	}
	return ""
}

// cacheShare is cache read over all input tokens (input, cache read, cache write); 0 without any.
func cacheShare(u core.Usage) float64 {
	if all := u.Input + u.CacheRead + u.CacheWrite; all > 0 {
		return float64(u.CacheRead) / float64(all)
	}
	return 0
}

// errPct is how far a forecast was from what came, in per cent of what came; false when nothing came.
func errPct(forecast, actual float64) (float64, bool) {
	if actual == 0 {
		return 0, false
	}
	return math.Abs(forecast-actual) / actual * 100, true
}

func medianOf(vs []float64) float64 {
	sort.Float64s(vs)
	return quantile(vs, 0.5)
}

// Insights sums what the runs the filter selects teach, in the Overview's range [From, To) (a zero To is now)
// and the way it places things: a run by its start (forecast against actual, parallelism, the causes that
// stop a whole run), a package by its end (the other causes, rework, cache, models and context: judge).
func (q query) Insights(f core.RunFilter) (core.Insights, error) {
	now := q.s.opt.Clock.Now()
	from, to := f.From, f.To
	if to.IsZero() {
		to = now
	}
	if !from.IsZero() && !from.Before(to) {
		return core.Insights{}, fmt.Errorf("insights: the range ends (%s) before it starts (%s)", to.Format(time.RFC3339), from.Format(time.RFC3339))
	}
	all, err := q.all()
	if err != nil {
		return core.Insights{}, err
	}
	es := kept(all, newMatcher(f))
	in := core.Insights{Rework: core.Rework{ByProject: map[string]float64{}}}
	causes := map[string]*core.CauseStat{}
	for _, c := range Causes {
		causes[c] = &core.CauseStat{Cause: c}
	}
	var costErrs, durErrs []float64
	var cache, cachePrev core.Usage
	var knownCost float64
	for i := range es {
		l := &es[i].HistoryLine
		var cost float64
		var sessions, queue time.Duration
		var estimate, peak int64
		for j := range l.Packages {
			p := &l.Packages[j]
			cost += p.Usage.CostUSD
			sessions += p.Duration
			queue += p.QueueWait
			estimate, peak = max(estimate, p.Estimate), max(peak, p.Peak)
		}
		if within(l.Started, from, to) && !l.Ended.IsZero() {
			wall := runDur(l, now)
			if c := runCause(l); c != "" {
				s := causes[c]
				s.Count++
				s.Cost += cost
				s.Time += wall
			}
			if l.Kind == core.RunKindPlan && wall > 0 && len(l.Packages) > 0 {
				most := l.MaxAtOnce
				if most == 0 { // a line older than v1.6: from its packages' times
					_, most = atOnce(lineRowsOnly(l))
				}
				in.Parallel = append(in.Parallel, core.ParallelRow{Run: l.ID, Project: l.Project, Started: l.Started,
					Wall: wall, Sessions: sessions, QueueWait: queue, Mean: float64(sessions) / float64(wall), Max: most})
			}
			if l.Kind == core.RunKindPlan && l.Status == core.RunFinished && l.Forecast.Basis > 0 {
				r := core.AccuracyRow{Run: l.ID, Project: l.Project, Started: l.Started,
					ForecastCost: l.Forecast.Cost, Cost: l.Usage.CostUSD, Duration: wall,
					ForecastDuration: l.Forecast.Finish.Sub(l.Started), Estimate: estimate, Peak: peak, Basis: l.Forecast.Basis}
				in.Accuracy = append(in.Accuracy, r)
				if e, ok := errPct(r.ForecastCost, r.Cost); ok {
					costErrs = append(costErrs, e)
				}
				if e, ok := errPct(float64(r.ForecastDuration), float64(r.Duration)); ok {
					durErrs = append(durErrs, e)
				}
			}
		}
		for j := range l.Packages {
			p := &l.Packages[j]
			t := pkgTime(l, p)
			if !from.IsZero() && within(t, from.Add(-to.Sub(from)), from) {
				cachePrev = cachePrev.Add(core.Usage{Input: p.Usage.Input, CacheRead: p.Usage.CacheRead, CacheWrite: p.Usage.CacheWrite})
			}
			if !within(t, from, to) {
				continue
			}
			cache = cache.Add(core.Usage{Input: p.Usage.Input, CacheRead: p.Usage.CacheRead, CacheWrite: p.Usage.CacheWrite})
			for _, c := range p.Checks {
				if !c.OK {
					s := causes[CauseCheck]
					s.Count++
					s.Time += c.Duration + c.Wait
					if p.Verdict == core.VerdictDone {
						in.ChecksFixed++
					}
				}
			}
			if c := pkgCause(p); c != "" {
				s := causes[c]
				s.Count++
				s.Cost += p.Usage.CostUSD
				s.Time += p.Duration
			}
			if p.Pressure > 0 {
				s := causes[CausePressure]
				s.Count += p.Pressure
				s.Cost += p.PressureCost
				s.Time += p.PressureTime
			}
			if p.RateLimits > 0 {
				s := causes[CauseRateLimit]
				s.Count += p.RateLimits
				s.Time += p.Paused
			}
			switch {
			case p.Sessions > 0:
				knownCost += p.Usage.CostUSD
				in.Rework.Cost += p.ReworkCost
				in.Rework.Sessions += reworkSessions(p)
				if p.ReworkCost != 0 {
					in.Rework.ByProject[l.Project] += p.ReworkCost
				}
			case p.Usage.CostUSD != 0 || p.Duration != 0: // ran, in a line older than v1.6
				in.Rework.Unknown++
			}
		}
	}
	for _, c := range Causes {
		in.Causes = append(in.Causes, *causes[c])
	}
	if knownCost > 0 {
		in.Rework.Share = in.Rework.Cost / knownCost
	}
	sort.SliceStable(in.Accuracy, func(i, j int) bool {
		a, b := in.Accuracy[i], in.Accuracy[j]
		if !a.Started.Equal(b.Started) {
			return a.Started.After(b.Started)
		}
		return a.Run > b.Run
	})
	sort.SliceStable(in.Parallel, func(i, j int) bool {
		a, b := in.Parallel[i], in.Parallel[j]
		if !a.Started.Equal(b.Started) {
			return a.Started.After(b.Started)
		}
		return a.Run > b.Run
	})
	in.CostErrMedian, in.DurationErrMedian = medianOf(costErrs), medianOf(durErrs)
	if len(in.Parallel) > 0 {
		var sum float64
		for _, r := range in.Parallel {
			sum += r.Mean
		}
		in.SpeedupMean = sum / float64(len(in.Parallel))
	}
	in.CacheShare, in.CacheSharePrevious = cacheShare(cache), cacheShare(cachePrev)
	judge(&in, es, from, to)
	return in, nil
}

// lineRowsOnly is the rows of lineRows, without what it says is missing.
func lineRowsOnly(l *HistoryLine) []core.TimelineRow {
	rows, _ := lineRows(l)
	return rows
}
