package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The Overview places each run at its start (the runs card, the outcomes, the runs table) and each package at
// its end (everything else); a package without an end time, from a line written before v1.5, at its run's end,
// and one of a running run that has not ended at its run's start (SPEC §9).

// Bucket sizes of the Overview.
const (
	BucketAuto = "auto"
	BucketHour = "hour"
	BucketDay  = "day"
	BucketWeek = "week"
)

// maxBuckets is the most buckets an Overview draws; a smaller size that would give more is replaced by the next
// larger one.
const maxBuckets = 1000

// pkgTime is when a package counts: its end, else its run's end, else its run's start.
func pkgTime(l *HistoryLine, p *HistoryPkg) time.Time {
	switch {
	case !p.Ended.IsZero():
		return p.Ended
	case !l.Ended.IsZero():
		return l.Ended
	}
	return l.Started
}

// isIntegration reports whether a package is a batch's integration session (core.IntegrationPkg).
func isIntegration(id core.PackageID) bool { return strings.HasPrefix(string(id), "batch-") }

// within reports whether t is in [from, to); a zero bound is open.
func within(t, from, to time.Time) bool {
	return (from.IsZero() || !t.Before(from)) && (to.IsZero() || t.Before(to))
}

// kept returns the runs of all the filter keeps, with the packages it keeps, whatever their times; the fields
// of before v1.5 (Since, Until) still place runs by their start.
func kept(all []entry, m matcher) []entry {
	old := core.RunFilter{Since: m.f.Since, Until: m.f.Until}
	var out []entry
	for _, e := range all {
		if !startIn(e.Started, old) {
			continue
		}
		if e, ok := m.apply(e); ok {
			out = append(out, e)
		}
	}
	return out
}

// all is every run, for the queries of the Overview.
func (q query) all() ([]entry, error) {
	es, err := q.s.entries()
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	return es, nil
}

// truncate is the start of the bucket of the given size that holds t, in loc.
func truncate(t time.Time, size string, loc *time.Location) time.Time {
	t = t.In(loc)
	y, mo, d := t.Date()
	switch size {
	case BucketHour:
		return time.Date(y, mo, d, t.Hour(), 0, 0, 0, loc)
	case BucketWeek:
		return time.Date(y, mo, d-(int(t.Weekday())+6)%7, 0, 0, 0, 0, loc)
	}
	return time.Date(y, mo, d, 0, 0, 0, 0, loc)
}

// next is the start of the bucket after the one starting at t.
func next(t time.Time, size string) time.Time {
	switch size {
	case BucketHour:
		return t.Add(time.Hour)
	case BucketWeek:
		return t.AddDate(0, 0, 7)
	}
	return t.AddDate(0, 0, 1)
}

var bucketLen = map[string]time.Duration{BucketHour: time.Hour, BucketDay: 24 * time.Hour, BucketWeek: 7 * 24 * time.Hour}

// bucketSize resolves auto (at most about 60 buckets) and replaces a size that would give more than maxBuckets.
func bucketSize(size string, from, to time.Time) (string, error) {
	span := to.Sub(from)
	switch size {
	case "", BucketAuto:
		switch {
		case span <= 60*time.Hour:
			return BucketHour, nil
		case span <= 60*24*time.Hour:
			return BucketDay, nil
		}
		return BucketWeek, nil
	case BucketHour, BucketDay, BucketWeek:
		for _, s := range []string{BucketHour, BucketDay, BucketWeek} {
			if bucketLen[s] < bucketLen[size] {
				continue
			}
			if s == BucketWeek || span/bucketLen[s] < maxBuckets {
				return s, nil
			}
		}
	}
	return "", fmt.Errorf("bucket %q: use auto, hour, day or week", size)
}

// buckets is the time axis of an Overview.
type buckets []core.Bucket

func newBuckets(from, to time.Time, size string, loc *time.Location) buckets {
	var b buckets
	for t := truncate(from, size, loc); t.Before(to); t = next(t, size) {
		b = append(b, core.Bucket{Start: t, Cost: map[string]float64{}, Tokens: map[string]int64{}})
	}
	return b
}

// at is the bucket holding t, or nil.
func (b buckets) at(t time.Time) *core.Bucket {
	i := sort.Search(len(b), func(i int) bool { return b[i].Start.After(t) }) - 1
	if i < 0 {
		return nil
	}
	return &b[i]
}

// modelTokens splits a package's tokens by model: those of its usage by model, the rest under its own model.
// The parts add up to its usage's total.
func modelTokens(p *HistoryPkg, add func(model string, n int64)) {
	total := p.Usage.Total()
	for m, u := range p.Usage.ByModel {
		if n := u.Total(); n != 0 {
			add(m, n)
			total -= n
		}
	}
	if total != 0 {
		m := p.Model
		if m == "" {
			m = "unknown"
		}
		add(m, total)
	}
}

// done and notDone are the verdicts the package cards count; the others (waiting, skipped, held, still going)
// are not ended.
func pkgDone(v string) bool { return v == core.PkgDone || v == core.PkgMerged }
func pkgNotDone(v string) bool {
	return v == core.PkgFailed || v == core.PkgLeft || v == core.PkgInterrupted
}

// median of durations; the mean of the two middle ones for an even count.
func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	n := len(ds)
	if n%2 == 1 {
		return ds[n/2]
	}
	return (ds[n/2-1] + ds[n/2]) / 2
}

// cards sums the cards of [from, to), filling bk (may be nil) with the same packages.
func cards(es []entry, from, to time.Time, bk buckets) core.Cards {
	var c core.Cards
	var waits []time.Duration
	var mergedCost float64
	type qw struct {
		sum time.Duration
		n   int
	}
	bucketWaits := map[*core.Bucket]*qw{}
	for i := range es {
		l := &es[i].HistoryLine
		if within(l.Started, from, to) {
			c.Runs++
			if l.Kind == core.RunKindPlan && l.Outcome.PRMerged {
				c.MergedPRs++
				for _, p := range l.Packages {
					mergedCost += p.Usage.CostUSD
				}
			}
		}
		for j := range l.Packages {
			p := &l.Packages[j]
			t := pkgTime(l, p)
			if !within(t, from, to) {
				continue
			}
			b := bk.at(t)
			c.Cost += p.Usage.CostUSD
			c.Tokens = c.Tokens.Add(p.Usage)
			c.SessionHours += p.Duration.Hours()
			if p.Peak > c.PeakBytes {
				c.PeakBytes = p.Peak
			}
			if !isIntegration(p.ID) {
				switch {
				case pkgDone(p.Verdict):
					c.PackagesDone++
				case pkgNotDone(p.Verdict):
					c.PackagesNotDone++
				}
			}
			if p.Waits > 0 {
				waits = append(waits, p.QueueWait)
			}
			if b == nil {
				continue
			}
			if p.Usage.CostUSD != 0 {
				b.Cost[l.Project] += p.Usage.CostUSD
			}
			modelTokens(p, func(m string, n int64) { b.Tokens[m] += n })
			if !isIntegration(p.ID) {
				switch {
				case pkgDone(p.Verdict):
					b.Done++
				case pkgNotDone(p.Verdict):
					b.NotDone++
				}
			}
			if p.Waits > 0 {
				w := bucketWaits[b]
				if w == nil {
					w = &qw{}
					bucketWaits[b] = w
				}
				w.sum += p.QueueWait
				w.n++
			}
		}
	}
	for b, w := range bucketWaits {
		b.QueueWaitMean = w.sum / time.Duration(w.n)
	}
	if ended := c.PackagesDone + c.PackagesNotDone; ended > 0 {
		c.FailureRate = float64(c.PackagesNotDone) / float64(ended)
	}
	if c.MergedPRs > 0 {
		c.CostPerMergedPR = mergedCost / float64(c.MergedPRs)
	}
	c.QueueWaitMedian = median(waits)
	return c
}

// Overview sums the runs the filter selects for the Overview page, in buckets of the given size (auto, hour,
// day, week). The range is [f.From, f.To); a zero From is all time (no Previous), a zero To is now.
func (q query) Overview(f core.RunFilter, bucket string) (core.Overview, error) {
	now := q.s.opt.Clock.Now()
	from, to := f.From, f.To
	if to.IsZero() {
		to = now
	}
	if !from.IsZero() && !from.Before(to) {
		return core.Overview{}, fmt.Errorf("overview: the range ends (%s) before it starts (%s)", to.Format(time.RFC3339), from.Format(time.RFC3339))
	}
	loc := time.UTC
	if !f.From.IsZero() {
		loc = f.From.Location()
	} else if !f.To.IsZero() {
		loc = f.To.Location()
	}
	all, err := q.all()
	if err != nil {
		return core.Overview{}, err
	}
	es := kept(all, newMatcher(f))
	if from.IsZero() { // all time: from the first thing that counts
		from = to
		for i := range es {
			l := &es[i].HistoryLine
			if l.Started.Before(from) {
				from = l.Started
			}
			for j := range l.Packages {
				if t := pkgTime(l, &l.Packages[j]); t.Before(from) {
					from = t
				}
			}
		}
	}
	size, err := bucketSize(bucket, from, to)
	if err != nil {
		return core.Overview{}, fmt.Errorf("overview: %w", err)
	}
	o := core.Overview{From: from, To: to, Bucket: size, Outcomes: map[string]int{}}
	bk := newBuckets(from, to, size, loc)
	o.Cards = cards(es, from, to, bk)
	o.Buckets = bk
	if !f.From.IsZero() {
		o.Previous = cards(es, from.Add(-to.Sub(from)), from, nil)
	}
	for _, s := range []string{core.RunFinished, core.RunStopped, core.RunInterrupted, core.RunCancelled} {
		o.Outcomes[s] = 0
	}
	tools := map[string]*core.NamedDur{}
	type ck struct {
		core.CheckStat
		total time.Duration
	}
	checks := map[string]*ck{}
	type mk struct{ project, class string }
	type ms struct {
		n                int
		est, peak, maxPk int64
	}
	mem := map[mk]*ms{}
	for i := range es {
		l := &es[i].HistoryLine
		if within(l.Started, from, to) && finished(l.Status) {
			o.Outcomes[l.Status]++
		}
		for j := range l.Packages {
			p := &l.Packages[j]
			if !within(pkgTime(l, p), from, to) {
				continue
			}
			for name, d := range p.Tools {
				addNamed(tools, name, d.Total, d.Count)
			}
			for _, c := range p.Checks {
				addNamed(tools, "check", c.Duration, 1)
				s := checks[c.Name]
				if s == nil {
					s = &ck{CheckStat: core.CheckStat{Name: c.Name}}
					checks[c.Name] = s
				}
				s.Runs++
				if !c.OK {
					s.Failed++
				}
				s.total += c.Duration
				if c.Duration > s.Max {
					s.Max = c.Duration
				}
			}
			if p.Estimate != 0 || p.Peak != 0 {
				k := mk{l.Project, pkgClass(p.Class)}
				s := mem[k]
				if s == nil {
					s = &ms{}
					mem[k] = s
				}
				s.n++
				s.est += p.Estimate
				s.peak += p.Peak
				if p.Peak > s.maxPk {
					s.maxPk = p.Peak
				}
			}
		}
	}
	for _, t := range tools {
		o.Tools = append(o.Tools, *t)
	}
	sort.Slice(o.Tools, func(i, j int) bool {
		if o.Tools[i].Total != o.Tools[j].Total {
			return o.Tools[i].Total > o.Tools[j].Total
		}
		return o.Tools[i].Name < o.Tools[j].Name
	})
	for _, c := range checks {
		c.Mean = c.total / time.Duration(c.Runs)
		o.ChecksSlow = append(o.ChecksSlow, c.CheckStat)
		if c.Failed > 0 {
			o.ChecksFailing = append(o.ChecksFailing, c.CheckStat)
		}
	}
	sort.Slice(o.ChecksSlow, func(i, j int) bool {
		a, b := o.ChecksSlow[i], o.ChecksSlow[j]
		if a.Mean != b.Mean {
			return a.Mean > b.Mean
		}
		return a.Name < b.Name
	})
	sort.Slice(o.ChecksFailing, func(i, j int) bool {
		a, b := o.ChecksFailing[i], o.ChecksFailing[j]
		if a.Failed != b.Failed {
			return a.Failed > b.Failed
		}
		return a.Name < b.Name
	})
	for k, s := range mem {
		o.Memory = append(o.Memory, core.MemStat{Project: k.project, Class: k.class, Sessions: s.n,
			Estimate: s.est / int64(s.n), MeanPeak: s.peak / int64(s.n), MaxPeak: s.maxPk})
	}
	sort.Slice(o.Memory, func(i, j int) bool {
		if o.Memory[i].Project != o.Memory[j].Project {
			return o.Memory[i].Project < o.Memory[j].Project
		}
		return o.Memory[i].Class < o.Memory[j].Class
	})
	o.Projects, o.Models = choices(all, f, from, to)
	o.Facets = facets(all, f, from, to)
	return o, nil
}

func addNamed(m map[string]*core.NamedDur, name string, d time.Duration, n int) {
	r := m[name]
	if r == nil {
		r = &core.NamedDur{Name: name}
		m[name] = r
	}
	r.Total += d
	r.Count += n
}

// choices lists the projects the range holds under the filter without its project terms, and the models
// under the filter without its model terms; sorted.
func choices(all []entry, f core.RunFilter, from, to time.Time) (projects, models []string) {
	mp := newMatcher(f)
	mp.skip = keyProject
	es := kept(all, mp)
	seen := map[string]bool{}
	for i := range es {
		l := &es[i].HistoryLine
		in := within(l.Started, from, to)
		for j := 0; !in && j < len(l.Packages); j++ {
			in = within(pkgTime(l, &l.Packages[j]), from, to)
		}
		if in && !seen[l.Project] {
			seen[l.Project] = true
			projects = append(projects, l.Project)
		}
	}
	mm := newMatcher(f)
	mm.skip = keyModel
	es = kept(all, mm)
	seen = map[string]bool{}
	for i := range es {
		l := &es[i].HistoryLine
		for j := range l.Packages {
			p := &l.Packages[j]
			if !within(pkgTime(l, p), from, to) {
				continue
			}
			for _, m := range pkgModels(p) {
				if !seen[m] {
					seen[m] = true
					models = append(models, m)
				}
			}
		}
	}
	sort.Strings(projects)
	sort.Strings(models)
	return projects, models
}

// runDur is how long a run took, or has taken so far.
func runDur(l *HistoryLine, now time.Time) time.Duration {
	end := l.Ended
	if end.IsZero() {
		end = now
	}
	if end.Before(l.Started) {
		return 0
	}
	return end.Sub(l.Started)
}

// RunsPage is one page (from 1) of the runs the filter selects, those started in [From, To). sort is start,
// duration, cost or packages, ascending, or descending with a "-" before it; "" is "-start". Equal rows keep
// the order newest first, then by id, so pages are stable. size 0 or less is 25. The totals sum every run the
// filter selects, not only the page's (runsTotals, v2.4).
func (q query) RunsPage(f core.RunFilter, sortBy string, page, size int) ([]core.RunSummary, core.Totals, error) {
	desc := strings.HasPrefix(sortBy, "-")
	key := strings.TrimPrefix(sortBy, "-")
	if sortBy == "" {
		key, desc = "start", true
	}
	now := q.s.opt.Clock.Now()
	var val func(l *HistoryLine) float64
	switch key {
	case "start":
		val = func(l *HistoryLine) float64 { return float64(l.Started.UnixNano()) }
	case "duration":
		val = func(l *HistoryLine) float64 { return float64(runDur(l, now)) }
	case "cost":
		val = func(l *HistoryLine) float64 { return l.Usage.CostUSD }
	case "packages":
		val = func(l *HistoryLine) float64 { return float64(l.RunSummary.Packages) }
	default:
		return nil, core.Totals{}, fmt.Errorf("runs page: sort %q: use start, duration, cost or packages, with - before it to descend", sortBy)
	}
	g := f
	g.Limit = 0
	es, err := q.s.selected(g)
	if err != nil {
		return nil, core.Totals{}, err
	}
	sort.SliceStable(es, func(i, j int) bool { // es is newest first: that order breaks ties
		a, b := val(&es[i].HistoryLine), val(&es[j].HistoryLine)
		if desc {
			return a > b
		}
		return a < b
	})
	if size <= 0 {
		size = 25
	}
	if page < 1 {
		page = 1
	}
	total := len(es)
	tot := runsTotals(es, now)
	lo := (page - 1) * size
	if lo >= total {
		return []core.RunSummary{}, tot, nil
	}
	hi := min(lo+size, total)
	out := make([]core.RunSummary, 0, hi-lo)
	for _, e := range es[lo:hi] {
		out = append(out, e.RunSummary)
	}
	return out, tot, nil
}

// TopPackages is the n packages (and integration sessions) that ended in [From, To) with the most cost,
// duration or tokens; the others summed in other, whose run, project and package are empty. n 0 or less is
// all of them.
func (q query) TopPackages(f core.RunFilter, by string, n int) ([]core.PackageRow, core.PackageRow, error) {
	var val func(r core.PackageRow) float64
	switch by {
	case "", "cost":
		val = func(r core.PackageRow) float64 { return r.Cost }
	case "duration":
		val = func(r core.PackageRow) float64 { return float64(r.Duration) }
	case "tokens":
		val = func(r core.PackageRow) float64 { return float64(r.Tokens) }
	default:
		return nil, core.PackageRow{}, fmt.Errorf("top packages by %q: use cost, duration or tokens", by)
	}
	all, err := q.all()
	if err != nil {
		return nil, core.PackageRow{}, err
	}
	es := kept(all, newMatcher(f))
	var rows []core.PackageRow
	for i := range es {
		l := &es[i].HistoryLine
		for j := range l.Packages {
			p := &l.Packages[j]
			if !within(pkgTime(l, p), f.From, f.To) {
				continue
			}
			rows = append(rows, core.PackageRow{Run: l.ID, Project: l.Project, Pkg: p.ID, Model: p.Model, Effort: p.Effort,
				Cost: p.Usage.CostUSD, Duration: p.Duration, Tokens: p.Usage.Total(), Title: l.Title})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if va, vb := val(a), val(b); va != vb {
			return va > vb
		}
		if a.Run != b.Run {
			return a.Run > b.Run
		}
		return a.Pkg < b.Pkg
	})
	var other core.PackageRow
	if n > 0 && len(rows) > n {
		for _, r := range rows[n:] {
			other.Cost += r.Cost
			other.Duration += r.Duration
			other.Tokens += r.Tokens
			other.Packages++
		}
		rows = rows[:n]
	}
	return rows, other, nil
}
