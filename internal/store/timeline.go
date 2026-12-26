package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// What a timeline says when older events cannot give it (Timeline.Missing).
const (
	missingQueued = "when the packages were queued: the run is older than the event that records it"
	missingEvents = "checks and pauses, and the bars of each session: the run's events were removed, so the bars come from its history line"
	missingTimes  = "when each package started and ended: the run's history line is older than the times it keeps"
)

// The spans of a package's containers (v2.34 SPEC C6), beside those of package core. They lie over the session's own
// spans, and their label is the names of the services, empty when the events do not name them.
const (
	SpanContainersWait = "containers-wait" // a check waits for room for its containers
	SpanContainersUp   = "containers-up"   // the containers are up, in use or idle
)

// rowBuild is one timeline row while its events are read.
type rowBuild struct {
	row                     core.TimelineRow
	queued, paused, running time.Time // the open spans; zero: none
	sessions                int
	// A land's pull request (v1.8): ciFrom is when the wait for the forge's checks began (the first read, the
	// end of a fix session or a push), lastCI the last land.ci or local run of the checks, merging the start
	// of the merge once land.merged says it happened. Zero: none.
	ciFrom, lastCI, merging time.Time
	// The package's containers (v2.34): since when a check waits for them and since when they are up, and the
	// services the last event named. Zero: neither.
	stackWait, stackUp time.Time
	services           string
}

// add appends a span of the given state; a span that ends before it starts is dropped.
func (b *rowBuild) add(state string, start, end time.Time, label string, ok bool) {
	if start.IsZero() || end.Before(start) {
		return
	}
	b.row.Spans = append(b.row.Spans, core.Span{State: state, Start: start, End: end, Label: label, OK: ok})
}

// closeAll ends every open span at t.
func (b *rowBuild) closeAll(t time.Time) {
	b.add(core.SpanQueued, b.queued, t, "", true)
	b.add(core.SpanPaused, b.paused, t, "", true)
	b.add(core.SpanRunning, b.running, t, "", true)
	b.add(core.SpanMerging, b.merging, t, "", true)
	b.queued, b.paused, b.running, b.merging = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	b.ciFrom = time.Time{}
	b.closeWait(t)
	b.closeStack(t)
}

// closeWait ends the wait for containers at t, closeStack the time they are up.
func (b *rowBuild) closeWait(t time.Time) {
	b.add(SpanContainersWait, b.stackWait, t, b.services, true)
	b.stackWait = time.Time{}
}

func (b *rowBuild) closeStack(t time.Time) {
	b.add(SpanContainersUp, b.stackUp, t, b.services, true)
	b.stackUp = time.Time{}
}

// containersEvent folds one containers event into its row. A check that gave up its turn and asks again goes on with
// the wait it began. Containers that are up are one span, in use or idle, until they are stopped.
func (b *rowBuild) containersEvent(at time.Time, d core.ContainersData) {
	if len(d.Services) > 0 {
		b.services = strings.Join(d.Services, ", ")
	}
	switch d.State {
	case core.ContainersWaiting:
		if b.stackWait.IsZero() {
			b.stackWait = at
		}
	case core.ContainersUp, core.ContainersIdle:
		if b.stackWait.IsZero() && d.WaitedMS > 0 {
			b.stackWait = at.Add(-time.Duration(d.WaitedMS) * time.Millisecond)
		}
		b.closeWait(at)
		if b.stackUp.IsZero() {
			b.stackUp = at
		}
	case core.ContainersFailed:
		b.closeWait(at)
		b.closeStack(at)
	case core.ContainersStopped:
		b.closeStack(at)
	}
}

// landEvent folds one land.* event of a pull request into its row: the wait for the checks is a ci span from
// the first read, the end of the last fix session or the last push to the land.ci that ends it; a local run
// of the checks is a checking span after it; the merge is a merging span from the last of those to the end.
func (b *rowBuild) landEvent(e core.Event) {
	switch e.Type {
	case core.EvLandRead:
		if b.ciFrom.IsZero() && b.lastCI.IsZero() && b.running.IsZero() {
			b.ciFrom = e.Time
		}
	case core.EvLandPushed:
		b.ciFrom = e.Time
	case core.EvLandCI:
		from := b.ciFrom
		if from.IsZero() {
			from = b.lastCI
		}
		b.add(core.SpanCI, from, e.Time, "", true)
		b.ciFrom, b.lastCI = time.Time{}, e.Time
	case core.EvLandLocalChecks:
		var d core.LandLocalChecksData
		if e.Decode(&d) != nil {
			return
		}
		from := b.lastCI
		if from.IsZero() {
			from = b.ciFrom
		}
		b.add(core.SpanChecking, from, e.Time, d.Source, d.OK)
		b.ciFrom, b.lastCI = time.Time{}, e.Time
	case core.EvLandMerged:
		from := b.lastCI
		if from.IsZero() {
			from = b.ciFrom
		}
		if from.IsZero() {
			from = e.Time
		}
		b.ciFrom, b.merging = time.Time{}, from
	}
}

// ended reports whether a package status is one it ends with.
func ended(status string) bool {
	switch status {
	case "", core.PkgPending, core.PkgQueued, core.PkgRunning:
		return false
	}
	return true
}

// shapeOf folds a run's events into timeline rows, in batch order with each batch's joins and integration last, and
// after all of them the services the run's packages shared. Spans
// still open end at end. It also says what the events could not give.
func shapeOf(evs []core.Event, st core.RunState, end time.Time) ([]core.TimelineRow, []string) {
	builds := map[core.PackageID]*rowBuild{}
	get := func(id core.PackageID, batch int) *rowBuild {
		b := builds[id]
		if b == nil {
			b = &rowBuild{row: core.TimelineRow{Pkg: id, Batch: batch, Kind: core.RowPackage}}
			if n := core.IntegrationBatch(id); n > 0 {
				b.row.Kind, b.row.Batch = core.RowIntegration, n
				if st.Graph != nil {
					b.row.Label = finishLabel
				}
			} else if j := st.Join(id); j != nil {
				b.row.Kind, b.row.Label = core.RowIntegration, joinLabel(j.K)
			}
			builds[id] = b
		}
		if b.row.Batch == 0 {
			b.row.Batch = batch
		}
		return b
	}
	queuedSeen, sessionSeen := false, false
	landSeen := map[core.PackageID]bool{}
	var last time.Time // the event before
	for _, e := range evs {
		before := last
		last = e.Time
		if e.Type == core.EvRunStarted { // a resume: the process that held the containers ended with the run
			for _, b := range builds {
				b.closeWait(before)
				b.closeStack(before)
			}
		}
		if e.Pkg == "" {
			continue
		}
		switch e.Type {
		case core.EvPkgQueued:
			queuedSeen = true
			b := get(e.Pkg, e.Batch)
			if !b.paused.IsZero() {
				b.add(core.SpanPaused, b.paused, e.Time, "", true)
				b.paused = time.Time{}
			}
			if b.queued.IsZero() && b.running.IsZero() {
				b.queued = e.Time
			}
		case core.EvPkgAdmitted:
			var d core.PkgAdmittedData
			if e.Decode(&d) != nil {
				continue
			}
			b := get(e.Pkg, e.Batch)
			switch {
			case !b.queued.IsZero():
				b.add(core.SpanQueued, b.queued, e.Time, "", true)
				b.queued = time.Time{}
			case d.WaitedMS > 0 && b.running.IsZero(): // a run older than pkg.queued: the wait says when it was queued
				b.add(core.SpanQueued, e.Time.Add(-time.Duration(d.WaitedMS)*time.Millisecond), e.Time, "", true)
			}
		case core.EvSessionStarted:
			sessionSeen = true
			b := get(e.Pkg, e.Batch)
			b.add(core.SpanQueued, b.queued, e.Time, "", true)
			b.add(core.SpanPaused, b.paused, e.Time, "", true)
			b.add(core.SpanRunning, b.running, e.Time, "", true) // a start without an exit: the earlier one ended here
			b.queued, b.paused, b.ciFrom = time.Time{}, time.Time{}, time.Time{}
			b.running = e.Time
			b.sessions++
		case core.EvSessionExited:
			var d core.SessionExitedData
			if e.Decode(&d) != nil {
				continue
			}
			b := get(e.Pkg, e.Batch)
			b.add(core.SpanRunning, b.running, e.Time, "", true)
			b.running = time.Time{}
			b.closeWait(e.Time)                        // its checks ended with it; the containers stay up until they are stopped
			if !b.lastCI.IsZero() || landSeen[e.Pkg] { // a land's fix session: the wait for the checks starts now
				b.ciFrom = e.Time
			}
			switch {
			case d.RateLimited:
				b.paused = e.Time
			case d.Pressure:
				b.queued = e.Time
			}
		case core.EvCheckFinished:
			var d core.CheckFinishedData
			if e.Decode(&d) != nil {
				continue
			}
			took := time.Duration(d.DurationMS+d.WaitMS) * time.Millisecond
			get(e.Pkg, e.Batch).add(core.SpanChecking, e.Time.Add(-took), e.Time, d.Name, d.OK)
		case core.EvContainers:
			var d core.ContainersData
			if e.Decode(&d) != nil {
				continue
			}
			get(e.Pkg, e.Batch).containersEvent(e.Time, d)
		case core.EvPkgFinalized:
			var d core.PkgFinalizedData
			if e.Decode(&d) != nil {
				continue
			}
			b := get(e.Pkg, e.Batch)
			b.closeAll(e.Time)
			b.row.Verdict = d.Verdict
		case core.EvLandRead, core.EvLandPushed, core.EvLandCI, core.EvLandLocalChecks, core.EvLandMerged:
			landSeen[e.Pkg] = true
			get(e.Pkg, e.Batch).landEvent(e)
		case core.EvIntegrationStarted, core.EvJoinStarted:
			get(e.Pkg, e.Batch)
		case core.EvJoinFinished:
			get(e.Pkg, e.Batch).closeAll(e.Time)
		case core.EvIntegrationFinished:
			var d core.IntegrationFinishedData
			if e.Decode(&d) != nil {
				continue
			}
			b := get(e.Pkg, e.Batch)
			b.closeAll(e.Time)
			b.row.Verdict = core.PkgFailed
			if d.OK {
				b.row.Verdict = core.PkgDone
			}
		}
	}
	for _, bt := range st.Batches {
		for _, j := range bt.Joins {
			if b := builds[core.JoinPkg(j.K)]; b != nil && j.Status != core.JoinRunning {
				b.row.Verdict = core.PkgFailed
				if j.Status == core.JoinDone {
					b.row.Verdict = core.PkgDone
				}
			}
		}
	}
	var rows []core.TimelineRow
	finish := func(b *rowBuild) {
		if !b.ciFrom.IsZero() && b.row.Verdict == "" { // still waiting for the checks
			b.add(core.SpanCI, b.ciFrom, end, "", true)
		}
		b.closeAll(end)
		n := 0
		for i := range b.row.Spans {
			if s := &b.row.Spans[i]; s.State == core.SpanRunning && b.sessions > 1 {
				n++
				s.Label = fmt.Sprintf("session %d", n)
			}
		}
		sort.SliceStable(b.row.Spans, func(i, j int) bool { return b.row.Spans[i].Start.Before(b.row.Spans[j].Start) })
		rows = append(rows, b.row)
	}
	done := map[core.PackageID]bool{}
	for _, bt := range st.Batches {
		for _, p := range bt.Packages {
			b := get(p.ID, bt.N)
			if b.row.Verdict == "" && ended(p.Status) {
				b.row.Verdict = p.Status
			}
			done[p.ID] = true
			finish(b)
		}
		for _, j := range bt.Joins {
			if b, ok := builds[core.JoinPkg(j.K)]; ok {
				done[b.row.Pkg] = true
				finish(b)
			}
		}
		if b, ok := builds[core.IntegrationPkg(bt.N)]; ok {
			done[b.row.Pkg] = true
			finish(b)
		}
	}
	var rest []*rowBuild // what Fold did not place: kept, after the batches
	for id, b := range builds {
		if !done[id] {
			rest = append(rest, b)
		}
	}
	sort.Slice(rest, func(i, j int) bool {
		if rest[i].row.Batch != rest[j].row.Batch {
			return rest[i].row.Batch < rest[j].row.Batch
		}
		return rest[i].row.Pkg < rest[j].row.Pkg
	})
	for _, b := range rest {
		finish(b)
	}
	if u := SharedUseOf(evs, end); len(u.Spans) > 0 {
		rows = append(rows, core.TimelineRow{Kind: RowShared, Label: sharedLabel, Spans: u.Spans})
	}
	var missing []string
	if sessionSeen && !queuedSeen {
		missing = append(missing, missingQueued)
	}
	return rows, missing
}

// atOnce is the session time of rows and the most sessions that ran at once.
func atOnce(rows []core.TimelineRow) (time.Duration, int) {
	type edge struct {
		t time.Time
		d int
	}
	var sum time.Duration
	var es []edge
	for _, r := range rows {
		for _, s := range r.Spans {
			if s.State != core.SpanRunning {
				continue
			}
			sum += s.End.Sub(s.Start)
			es = append(es, edge{s.Start, 1}, edge{s.End, -1})
		}
	}
	sort.Slice(es, func(i, j int) bool {
		if !es[i].t.Equal(es[j].t) {
			return es[i].t.Before(es[j].t)
		}
		return es[i].d < es[j].d // one that ends as another starts did not overlap it
	})
	n, most := 0, 0
	for _, e := range es {
		n += e.d
		most = max(most, n)
	}
	return sum, most
}

// The names of a graph run's own sessions on the timeline (v2.33 SPEC G5).
const finishLabel = "finish"

func joinLabel(k int) string { return fmt.Sprintf("join %d", k) }

// rowOrder places a batch's rows: its packages, then the joins, then the integration.
func rowOrder(p *HistoryPkg) int {
	switch {
	case p.join:
		return 1
	case isIntegration(p.ID):
		return 2
	}
	return 0
}

// lineRows is the timeline of a run whose folder is gone, from its history line: a queued and a running bar
// per package where the line keeps the times.
func lineRows(l *HistoryLine) ([]core.TimelineRow, []string) {
	var rows []core.TimelineRow
	timed := false
	ps := append([]HistoryPkg(nil), l.Packages...)
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].Batch != ps[j].Batch {
			return ps[i].Batch < ps[j].Batch
		}
		return rowOrder(&ps[i]) < rowOrder(&ps[j])
	})
	for _, p := range ps {
		r := core.TimelineRow{Pkg: p.ID, Batch: p.Batch, Kind: core.RowPackage}
		if p.session() {
			r.Kind = core.RowIntegration
		}
		if k, ok := core.JoinOf(p.ID); ok && p.join {
			r.Label = joinLabel(k)
		} else if l.Graph != nil && isIntegration(p.ID) {
			r.Label = finishLabel
		}
		if ended(p.Verdict) {
			r.Verdict = p.Verdict
		}
		end := p.Ended
		if end.IsZero() {
			end = l.Ended
		}
		if !p.Started.IsZero() && !end.IsZero() {
			timed = true
			if !p.QueuedAt.IsZero() && !p.Started.Before(p.QueuedAt) {
				r.Spans = append(r.Spans, core.Span{State: core.SpanQueued, Start: p.QueuedAt, End: p.Started, OK: true})
			}
			if !end.Before(p.Started) {
				r.Spans = append(r.Spans, core.Span{State: core.SpanRunning, Start: p.Started, End: end, OK: true})
			}
		}
		rows = append(rows, r)
	}
	missing := []string{missingEvents}
	if !timed && len(rows) > 0 {
		missing = append(missing, missingTimes)
	}
	return rows, missing
}

// Timeline is the shape of one run: a row per package and integration with its queued, running, checking and
// paused spans, for a land's pull request its ci and merging spans (v1.8), and those of its containers (v2.34),
// and a row for the services its packages share (v2.35). An active run ends at now. A run whose folder is gone is
// drawn from its history line.
func (q query) Timeline(id string) (core.Timeline, error) {
	if dir, project := q.s.findRun(id); dir != "" {
		r := &run{s: q.s, id: id, project: project, dir: dir}
		evs, _, _, err := r.read()
		if err != nil {
			return core.Timeline{}, fmt.Errorf("timeline of run %s: %w", id, err)
		}
		rf, _ := readRunFile(dir)
		if rf.ID == "" {
			rf.ID = id
		}
		l := buildLine(rf, evs, false)
		tl := core.Timeline{Run: id, Start: l.Started, End: l.Ended}
		if tl.End.IsZero() {
			tl.Active, tl.End = true, q.s.opt.Clock.Now()
		}
		tl.Rows, tl.Missing = shapeOf(evs, core.Fold(evs), tl.End)
		tl.Sessions, tl.MaxAtOnce = atOnce(tl.Rows)
		if tl.End.After(tl.Start) {
			tl.Wall = tl.End.Sub(tl.Start)
		}
		return tl, nil
	}
	h, err := q.s.readHistory()
	if err != nil {
		return core.Timeline{}, err
	}
	l, ok := h.byID[id]
	if !ok {
		return core.Timeline{}, fmt.Errorf("timeline: run %s is unknown; see `wavego status --all`", id)
	}
	tl := core.Timeline{Run: id, Start: l.Started, End: l.Ended}
	if tl.End.IsZero() { // a line of a run that never ended, its folder gone: it ends where its packages do
		tl.End = l.Started
		for _, p := range l.Packages {
			if p.Ended.After(tl.End) {
				tl.End = p.Ended
			}
		}
	}
	tl.Rows, tl.Missing = lineRows(&l)
	_, tl.MaxAtOnce = atOnce(tl.Rows)
	if l.MaxAtOnce > 0 {
		tl.MaxAtOnce = l.MaxAtOnce
	}
	for _, p := range l.Packages {
		tl.Sessions += p.Duration
	}
	if tl.End.After(tl.Start) {
		tl.Wall = tl.End.Sub(tl.Start)
	}
	return tl, nil
}
