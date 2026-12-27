package web

import (
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The timeline's drawing (v1.8 SPEC §6). The SVG has no viewBox: its units are CSS pixels, so its text keeps
// the page's size at any width. Heights are fixed pixels; x is a per cent of the plot's width, which is the
// width the label column (HTML, sized to its longest label) leaves.
const (
	tlAxis   = 26.0 // the axis band at the top, px
	tlRow    = 34.0 // one row, px
	tlBar    = 22.0 // a bar's height, px
	tlCheck  = 10.0 // a check's height, drawn over the running bar, px
	tlStack  = 3.0  // the thin line of a package's containers, under the bar (v2.34), px
	tlThin   = 20.0 // the row of the run's shared services, which has only such a line (v2.35), px
	tlBottom = 6.0  // the margin under the last row, px
	tlMinBar = 0.2  // the narrowest bar, per cent of the plot, so that a short span stays visible
	tlTicks  = 8    // at most this many ticks on the axis
	tlTickY  = 14.0 // the baseline of a tick's label, px
	tlTickUp = 6.0  // a tick's line ends this far above the axis band's end, px

	// An idle gap, a stretch with no bar at all, is cut out of the axis when it is longer than tlGapMin and than
	// 1/tlGapShare of the wall time (v2.28): what is left of it is a break of tlGapW per cent of the plot.
	tlGapMin   = 10 * time.Minute
	tlGapShare = 10
	tlGapW     = 3.0
	tlGapBand  = 18.0 // the band above the ticks with the breaks' labels, px; only a cut timeline has it
	tlGapLabel = 9.0  // two labels of breaks closer than this, per cent, would overlap: the second is left out
	tlTickRoom = 7.0  // the least room of a tick's clock time in a cut timeline, per cent; twice it with a date
)

var (
	timelineTplOnce sync.Once
	timelineTpl     *template.Template
	timelineTplErr  error
)

func timelineTemplate() (*template.Template, error) {
	timelineTplOnce.Do(func() {
		timelineTpl, timelineTplErr = template.New("timeline.html").ParseFS(templateFS, "templates/timeline.html")
	})
	return timelineTpl, timelineTplErr
}

// TimelineView is what templates/timeline.html draws: the summary line, the forecast and the SVG.
type TimelineView struct {
	Run      string
	Summary  []string // wall time, session time, speed-up, most at once: each a phrase with its unit
	Forecast *ForecastView
	Missing  []string
	Empty    string  // the sentence when the run has no row yet
	Height   float64 // the SVG's height in px: the axis band, the rows and the bottom margin
	RowH     float64 // a row's height in px, for the label column
	AxisH    float64 // the axis band's height in px, for the label column
	Desc     string  // the SVG's text alternative
	Ticks    []TimelineTick
	Rows     []TimelineRowView
	Legend   []LegendKey // the states drawn in this run, in a fixed order
	Gaps     []TimelineGap
	TickY    string // the baseline of the ticks' labels, px
	TickTop  string // where the ticks' lines start, px
	PlotH    string // the height below the axis band, px
}

// TimelineGap is an idle gap that was cut out: a hatched break from X, W wide, both per cents of the plot's
// width, with its label over its middle.
type TimelineGap struct {
	X, W, Mid, Label, Title string
}

// LegendKey is one state of the legend: the class of its swatch and its words.
type LegendKey struct {
	Class, Label string
}

// legendOrder is every state the timeline draws, with its words, in the legend's order.
var legendOrder = []LegendKey{
	{"queued", "queued"}, {"running", "running"}, {"checking", "checking"}, {"failed", "check failed"},
	{"paused", "paused"}, {"ci", "waiting for CI"}, {"merging", "merging"},
	{store.SpanContainersWait, "waiting for containers"}, {store.SpanContainersUp, "containers up"},
}

// stackSpan says whether a span is of a package's containers: a thin line under the bar, which is no work.
func stackSpan(sp core.Span) bool {
	return sp.State == store.SpanContainersWait || sp.State == store.SpanContainersUp
}

// ForecastView is the forecast block of an active run: the expected values, or the reason there are none.
type ForecastView struct {
	Reason                        string
	Finish, FinishLow, FinishHigh string
	Cost, CostLow, CostHigh       string
	Remaining, Basis              string
	Overdue                       bool // the finish came out in the past and was moved to now plus a minute
}

// TimelineTick is one mark of the time axis; X is a per cent of the plot's width.
type TimelineTick struct {
	X      string
	Label  string
	Anchor string // the label's text-anchor: start where a stretch of work starts, middle elsewhere, end at the right edge
}

// TimelineRowView is one row of the SVG: a package or an integration with its bars.
type TimelineRowView struct {
	Label, Title, Link string
	Y, TextY, LineY    string
	H                  string // the row's height in px, for the light under the pointer
	Thin               bool   // the row of the shared services
	Bars               []TimelineBar
}

// TimelineBar is one span drawn as a rectangle: X and W are per cents of the plot's width, Y and H pixels.
type TimelineBar struct {
	Class, X, Y, W, H, Title string
	key                      string // its legend key
}

// timelineFragment answers GET /runs/{id}/timeline: the timeline and forecast of a run as an HTML fragment,
// with no layout and no script.
func (s *Server) timelineFragment(w http.ResponseWriter, r *http.Request) {
	tl, fc, fcErr, err := s.timelineOf(r.PathValue("id"), false)
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(errCode(err))
		_, _ = w.Write([]byte(`<p class="empty">` + template.HTMLEscapeString(capSentence(err.Error())) + "</p>\n"))
		return
	}
	t, err := timelineTemplate()
	if err != nil {
		http.Error(w, "web: template timeline: "+err.Error(), http.StatusInternalServerError)
		return
	}
	stops, isGraph := s.stopsOf(tl.Run)
	var b strings.Builder
	if err := t.Execute(&b, timelineView(tl, stops, isGraph, fc, fcErr, s.loc)); err != nil {
		http.Error(w, "web: render timeline: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(b.String()))
}

// timelineAPI answers GET /api/runs/{id}/timeline: {"timeline": Timeline, "forecast": Forecast}.
func (s *Server) timelineAPI(w http.ResponseWriter, r *http.Request) {
	tl, fc, fcErr, err := s.timelineOf(r.PathValue("id"), true)
	if err == nil {
		err = fcErr
	}
	if err != nil {
		failJSON(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"timeline": tl, "forecast": fc})
}

// timelineOf reads a run's timeline and, when the run is active or always is set, its forecast. An unknown
// run is a notFound error; a forecast that cannot be computed is fcErr, so the timeline still shows.
func (s *Server) timelineOf(id string, always bool) (tl core.Timeline, fc core.Forecast, fcErr, err error) {
	if _, err := s.st.OpenRun(id); err != nil {
		return tl, fc, nil, errNotFound("no run " + id + ": " + err.Error())
	}
	q := s.st.Query()
	tl, err = q.Timeline(id)
	if err != nil {
		return tl, fc, nil, fmt.Errorf("the timeline of run %s could not be read: %w", id, err)
	}
	if tl.Active || always {
		if fc, fcErr = q.Forecast(id); fcErr != nil {
			fcErr = fmt.Errorf("the forecast of run %s could not be computed: %w", id, fcErr)
		}
	}
	return tl, fc, fcErr, nil
}

// stopsOf are the stretches the run was stopped, from its events: from each end, or from the last event before a
// start when the supervisor was killed and wrote no end, to the start that resumed it. isGraph says that the run's
// packages wait on each other, not on batches.
func (s *Server) stopsOf(id string) (stops []tlGap, isGraph bool) {
	run, err := s.st.OpenRun(id)
	if err != nil {
		return nil, false
	}
	evs, err := run.Events()
	if err != nil {
		return nil, false
	}
	return stopsIn(evs), core.Fold(evs).Graph != nil
}

func stopsIn(evs []core.Event) []tlGap {
	var out []tlGap
	var ended, last time.Time
	started := false
	for _, e := range evs {
		switch e.Type {
		case core.EvRunFinished:
			ended = e.Time
		case core.EvRunStarted:
			from := ended
			if from.IsZero() {
				from = last
			}
			if started && e.Time.After(from) {
				out = append(out, tlGap{from, e.Time})
			}
			started, ended = true, time.Time{}
		}
		last = e.Time
	}
	return out
}

// capSentence makes a message a sentence: a capital first letter and a full stop.
func capSentence(s string) string {
	s = sentence(s)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// timelineView lays out the timeline: x follows the time from the run's start to its end, less the idle gaps. stops
// are the stretches the run was stopped; the rows of a graph run have the names of its sessions.
func timelineView(tl core.Timeline, stops []tlGap, isGraph bool, fc core.Forecast, fcErr error, loc *time.Location) TimelineView {
	v := TimelineView{Run: tl.Run, Missing: tl.Missing, Summary: timelineSummary(tl, tl.Wall)}
	if tl.Active {
		v.Forecast = forecastView(fc, fcErr, tl.End, loc)
	}
	if len(tl.Rows) == 0 {
		v.Empty = "No package of this run has been queued yet; the timeline starts with the first one."
		return v
	}
	start, end := tl.Start, tl.End
	if end.Before(start) || end.Equal(start) {
		end = start.Add(time.Second)
	}
	ax := newAxis(tl, stops, start, end)
	axisH := tlAxis
	if len(ax.gaps) > 0 {
		axisH += tlGapBand
	}
	if len(ax.gaps) > 0 {
		worked := tl
		worked.Sessions -= ax.hidden(tl.Rows)
		v.Summary = timelineSummary(worked, tl.Wall-ax.idle())
	}
	v.RowH, v.AxisH = tlRow, axisH
	v.Height = axisH + tlBottom
	for _, row := range tl.Rows {
		v.Height += rowHeight(row)
	}
	v.TickY, v.TickTop = strconv.FormatFloat(axisH-tlAxis+tlTickY, 'f', -1, 64), strconv.FormatFloat(axisH-tlTickUp, 'f', -1, 64)
	v.PlotH = num(v.Height - axisH)
	v.Ticks = timelineTicks(ax, tl.End.Sub(tl.Start), loc)
	v.Gaps = ax.breaks(loc)
	present := map[string]bool{}
	below := axisH
	for _, row := range tl.Rows {
		top, h := below, rowHeight(row)
		below += h
		rv := TimelineRowView{Label: rowLabel(row, isGraph), Title: rowTitle(row, isGraph), Y: num(top), TextY: num(top + h/2 + 4),
			LineY: num(top + h), H: num(h), Thin: row.Kind == store.RowShared}
		if _, join := core.JoinOf(row.Pkg); rv.Thin {
			// the run's shared services have no page
		} else if row.Kind != core.RowIntegration || isGraph && join {
			rv.Link = "/runs/" + urlPath(tl.Run) + "/" + urlPath(string(row.Pkg))
		}
		for _, sp := range drawOrder(row.Spans) {
			pieces := ax.pieces(sp)
			for _, p := range pieces {
				bar := timelineBar(sp, p, ax, top, loc)
				if rv.Thin {
					bar.Y = num(top + (h-tlStack)/2)
				}
				present[bar.key] = true
				rv.Bars = append(rv.Bars, bar)
			}
			if len(pieces) == 0 { // all of it is in a break, whose title then says it
				for j, g := range ax.gaps {
					if !sp.Start.Before(g.from) && !sp.End.After(g.to) {
						v.Gaps[j].Title += "; " + rv.Label + " " + spanTitle(sp, loc)
						break
					}
				}
			}
		}
		v.Rows = append(v.Rows, rv)
	}
	for _, k := range legendOrder {
		if present[k.Class] {
			v.Legend = append(v.Legend, k)
		}
	}
	state := "ended"
	if tl.Active {
		state = "still running"
	}
	v.Desc = fmt.Sprintf("Timeline of run %s, %s: %d rows from %s to %s. %s.", tl.Run, state, len(tl.Rows),
		fmtTimeIn(tl.Start, loc), fmtTimeIn(tl.End, loc), strings.Join(v.Summary, ", "))
	return v
}

// rowHeight is the height of a row in px.
func rowHeight(row core.TimelineRow) float64 {
	if row.Kind == store.RowShared {
		return tlThin
	}
	return tlRow
}

// drawOrder is the order bars are drawn in: the checks last, so that they lie over the running bar.
func drawOrder(spans []core.Span) []core.Span {
	out := make([]core.Span, 0, len(spans))
	for _, sp := range spans {
		if sp.State != core.SpanChecking {
			out = append(out, sp)
		}
	}
	for _, sp := range spans {
		if sp.State == core.SpanChecking {
			out = append(out, sp)
		}
	}
	return out
}

// tlGap is one stretch of time: idle, stopped, or a piece of a bar.
type tlGap struct{ from, to time.Time }

func (g tlGap) took() time.Duration { return g.to.Sub(g.from) }

// tlAxisMap is the time axis: from start to end, less its idle gaps, which are in order and do not touch.
type tlAxisMap struct {
	start, end time.Time
	gaps       []tlGap
}

// newAxis finds the idle gaps of a timeline: the stretches in which nothing works, also before the first bar and
// after the last. A queued or paused package does not work, nor do containers, and nothing does while the run is
// stopped, whatever bar spans it. A timeline in which nothing worked yet is not cut.
func newAxis(tl core.Timeline, stops []tlGap, start, end time.Time) tlAxisMap {
	ax := tlAxisMap{start: start, end: end}
	var work []tlGap
	for _, row := range tl.Rows {
		for _, sp := range row.Spans {
			if sp.State != core.SpanQueued && sp.State != core.SpanPaused && !stackSpan(sp) {
				work = append(work, without(tlGap{sp.Start, sp.End}, stops)...)
			}
		}
	}
	if len(work) == 0 {
		return ax
	}
	sort.Slice(work, func(i, j int) bool { return work[i].from.Before(work[j].from) })
	least := max(tlGapMin, end.Sub(start)/tlGapShare)
	busy := start // up to here the axis is covered or a gap was looked at
	look := func(to time.Time) {
		if g := (tlGap{busy, to}); g.took() > least {
			ax.gaps = append(ax.gaps, g)
		}
	}
	for _, w := range work {
		if w.from.After(busy) {
			look(earlier(w.from, end))
		}
		if w.to.After(busy) {
			busy = w.to
		}
	}
	look(end)
	if ax.idle() >= end.Sub(start) {
		ax.gaps = nil
	}
	return ax
}

// without is what is left of a stretch outside the cuts, which are in order. A stretch of no length stays whole
// unless it is inside a cut.
func without(s tlGap, cuts []tlGap) []tlGap {
	var out []tlGap
	from, cut := s.from, false
	for _, c := range cuts {
		if !c.to.After(from) {
			continue
		}
		if !c.from.Before(s.to) {
			break
		}
		if c.from.After(from) {
			out = append(out, tlGap{from, c.from})
		}
		from, cut = c.to, true
	}
	if !cut || from.Before(s.to) {
		out = append(out, tlGap{from, s.to})
	}
	return out
}

// pieces are the parts of a span that are drawn: a bar is clipped at the breaks.
func (ax tlAxisMap) pieces(sp core.Span) []tlGap { return without(tlGap{sp.Start, sp.End}, ax.gaps) }

// hidden is the time the running bars claim inside the gaps: a session whose end was never recorded, as the
// supervisor was killed, seems to run until the resume.
func (ax tlAxisMap) hidden(rows []core.TimelineRow) time.Duration {
	var d time.Duration
	for _, row := range rows {
		for _, sp := range row.Spans {
			if sp.State != core.SpanRunning {
				continue
			}
			d += sp.End.Sub(sp.Start)
			for _, p := range ax.pieces(sp) {
				d -= p.took()
			}
		}
	}
	return d
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// idle is the time of the gaps together.
func (ax tlAxisMap) idle() time.Duration {
	var d time.Duration
	for _, g := range ax.gaps {
		d += g.took()
	}
	return d
}

// x is the x of t, in per cent of the plot's width: the working time before it, to scale, and the breaks.
func (ax tlAxisMap) x(t time.Time) float64 {
	if t.Before(ax.start) {
		t = ax.start
	}
	if t.After(ax.end) {
		t = ax.end
	}
	worked, breaks := t.Sub(ax.start), 0.0
	for _, g := range ax.gaps {
		if !t.After(g.from) {
			break
		}
		in := earlier(t, g.to).Sub(g.from)
		worked -= in
		breaks += tlGapW * float64(in) / float64(g.took())
	}
	return (100-tlGapW*float64(len(ax.gaps)))*float64(worked)/float64(ax.end.Sub(ax.start)-ax.idle()) + breaks
}

// parts are the stretches of the axis between its gaps, which the ticks are set in.
func (ax tlAxisMap) parts() []tlGap {
	var out []tlGap
	from := ax.start
	for _, g := range ax.gaps {
		if g.from.After(from) {
			out = append(out, tlGap{from, g.from})
		}
		from = g.to
	}
	if ax.end.After(from) {
		out = append(out, tlGap{from, ax.end})
	}
	return out
}

// breaks are the gaps as the timeline draws them.
func (ax tlAxisMap) breaks(loc *time.Location) []TimelineGap {
	var out []TimelineGap
	last := -100.0
	for _, g := range ax.gaps {
		x := ax.x(g.from)
		b := TimelineGap{X: num(x), W: num(tlGapW), Mid: num(x + tlGapW/2),
			Title: "idle for " + fmtDur(g.took()) + ", from " + fmtTimeIn(g.from, loc) + " to " + fmtTimeIn(g.to, loc)}
		if x-last >= tlGapLabel {
			b.Label, last = "idle "+roughDur(g.took()), x
		}
		out = append(out, b)
	}
	return out
}

// roughDur is a long time as a person says it: "45 min", "27 h", "3 days".
func roughDur(d time.Duration) string {
	switch {
	case d < time.Hour:
		return strconv.Itoa(int(d.Round(time.Minute)/time.Minute)) + " min"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Round(time.Hour)/time.Hour)) + " h"
	}
	return strconv.Itoa(int(d.Round(24*time.Hour)/(24*time.Hour))) + " days"
}

// timelineBar is one piece of a span, with the times of the whole span in its title: a full-height bar, or a thinner
// one centred over the running bar for a check, or a line under the bar for containers.
func timelineBar(sp core.Span, piece tlGap, ax tlAxisMap, top float64, loc *time.Location) TimelineBar {
	x0, x1 := ax.x(piece.from), ax.x(piece.to)
	w := x1 - x0
	if w < tlMinBar {
		w = tlMinBar
	}
	h := tlBar
	if sp.State == core.SpanChecking {
		h = tlCheck
	}
	y := top + (tlRow-h)/2
	if stackSpan(sp) { // in the middle of the room between the bar and the row's end
		h = tlStack
		y = top + tlRow - (tlRow-tlBar)/4 - h/2
	}
	class, key := "bar bar-"+sp.State, sp.State
	if sp.State == core.SpanChecking && !sp.OK {
		class, key = class+" bar-failed", "failed"
	}
	return TimelineBar{Class: class, X: num(x0), Y: num(y), W: num(w), H: num(h), Title: spanTitle(sp, loc), key: key}
}

// spanTitle is a bar's title: its state, start, duration and, for a check, its name and result.
func spanTitle(sp core.Span, loc *time.Location) string {
	var what string
	switch sp.State {
	case core.SpanChecking:
		what = "checking"
		if sp.Label != "" {
			what += " " + sp.Label
		}
		if sp.OK {
			what += ", passed"
		} else {
			what += ", failed"
		}
	case core.SpanRunning:
		what = "running"
		if sp.Label != "" {
			what += ", session " + sp.Label
		}
	case core.SpanPaused:
		what = "paused for the rate limit"
	case core.SpanQueued:
		what = "queued"
	case core.SpanCI:
		what = "waiting for CI"
	case core.SpanMerging:
		what = "merging"
	case store.SpanContainersWait:
		what = "waiting for containers" + inBrackets(sp.Label)
	case store.SpanContainersUp:
		what = "containers up" + inBrackets(sp.Label)
	default:
		what = sp.State
		if sp.Label != "" {
			what += " " + sp.Label
		}
	}
	return what + ", started " + fmtTimeIn(sp.Start, loc) + ", lasted " + fmtDur(sp.End.Sub(sp.Start))
}

// rowLabel is a row's name: a package's id, "integration 2", or in a graph run "join 2" and "finish".
func rowLabel(row core.TimelineRow, isGraph bool) string {
	if row.Kind == store.RowShared {
		return row.Label
	}
	if isGraph {
		if k, ok := core.JoinOf(row.Pkg); ok {
			return joinName(k)
		} else if row.Kind == core.RowIntegration {
			return finishName
		}
	}
	if row.Kind == core.RowIntegration {
		return "integration " + strconv.Itoa(row.Batch)
	}
	return string(row.Pkg)
}

func rowTitle(row core.TimelineRow, isGraph bool) string {
	if row.Kind == store.RowShared {
		return "the services the run's packages share"
	}
	t := "package " + string(row.Pkg)
	if isGraph {
		if k, ok := core.JoinOf(row.Pkg); ok {
			t = fmt.Sprintf("join session %d", k)
		} else if row.Kind == core.RowIntegration {
			t = "the finishing session"
		}
	} else if row.Kind == core.RowIntegration {
		t = "integration of batch " + strconv.Itoa(row.Batch)
	} else if row.Batch > 0 {
		t += " in batch " + strconv.Itoa(row.Batch)
	}
	if row.Verdict != "" {
		return t + ": " + row.Verdict
	}
	return t + ": not ended yet"
}

// timelineSummary is the line above the timeline: wall time, the working time (the wall time less the idle gaps
// that were cut out) when it is less, and session time; and the speed-up over the working time and the most
// sessions at once only when more than one session ran at once (a ratio under one sessions is no fault).
func timelineSummary(tl core.Timeline, working time.Duration) []string {
	out := []string{"Wall time " + tookWords(tl.Wall)}
	if working < tl.Wall {
		out = append(out, "working time "+tookWords(working))
	}
	out = append(out, "session time "+tookWords(tl.Sessions))
	if tl.MaxAtOnce > 1 && working > 0 {
		out = append(out, "speed-up "+strconv.FormatFloat(float64(tl.Sessions)/float64(working), 'f', 1, 64)+"×",
			"at most "+strconv.Itoa(tl.MaxAtOnce)+" sessions at once")
	}
	return out
}

// forecastView is the forecast block: the values, or the reason there are none.
func forecastView(fc core.Forecast, err error, now time.Time, loc *time.Location) *ForecastView {
	if err != nil {
		return &ForecastView{Reason: capSentence(err.Error())}
	}
	overdue := fc.Overdue
	if fc.Basis == 0 || fc.Finish.IsZero() || (fc.Reason != "" && !overdue) {
		r := fc.Reason
		if r == "" {
			r = "there is no history to base it on"
		}
		return &ForecastView{Reason: capSentence(r)}
	}
	left := strconv.Itoa(fc.Remaining) + " packages and integrations left"
	if fc.Remaining == 1 {
		left = "1 package or integration left"
	}
	basis := "from " + strconv.Itoa(fc.Basis) + " past packages"
	if fc.Basis == 1 {
		basis = "from 1 past package"
	}
	return &ForecastView{Finish: fcTime(fc.Finish, now, loc), FinishLow: fcTime(fc.FinishLow, now, loc), FinishHigh: fcTime(fc.FinishHigh, now, loc),
		Cost: usd(fc.Cost), CostLow: usd(fc.CostLow), CostHigh: usd(fc.CostHigh), Remaining: left, Basis: basis, Overdue: overdue}
}

// fcTime is a time of the forecast: the hour alone when it is today.
func fcTime(t, now time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "not known"
	}
	if t = t.In(loc); t.Format(time.DateOnly) == now.In(loc).Format(time.DateOnly) {
		return t.Format("15:04")
	}
	return t.Format("2 Jan 15:04")
}

func usd(c float64) string { return fmt.Sprintf("$%.2f", c) }

// num writes an SVG coordinate with one decimal.
func num(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) }

// tickSteps are the axis' possible steps, smallest first.
var tickSteps = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute,
	10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour,
	12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour}

// timelineTicks marks the axis from the run's start, every step of tickSteps that gives at most tlTicks marks
// over the working time, each labelled with its real clock time. After a gap the steps start again where the work
// does; there a tick whose label would run into the next one is left out.
func timelineTicks(ax tlAxisMap, wall time.Duration, loc *time.Location) []TimelineTick {
	span := ax.end.Sub(ax.start) - ax.idle()
	step := tickSteps[len(tickSteps)-1]
	for _, s := range tickSteps {
		if span/s < tlTicks {
			step = s
			break
		}
	}
	layout, room := "15:04", tlTickRoom
	if step < time.Minute {
		layout = "15:04:05"
	} else if wall >= 24*time.Hour {
		layout, room = "Jan 2 15:04", 2*tlTickRoom
	}
	var out []TimelineTick
	parts, last := ax.parts(), -100.0
	for i, p := range parts {
		next := 200.0 // where the next part's first label starts
		if i+1 < len(parts) {
			next = ax.x(parts[i+1].from)
		}
		for t := p.from; !t.After(p.to); t = t.Add(step) {
			x := ax.x(t)
			if len(ax.gaps) > 0 && (x-last < room || (next-x < room && !t.Equal(ax.start))) {
				continue
			}
			tk := TimelineTick{X: num(x), Label: t.In(loc).Format(layout), Anchor: "middle"}
			if t.Equal(p.from) {
				tk.Anchor = "start"
			} else if len(ax.gaps) > 0 && x > 100-tlTickRoom/2 {
				tk.Anchor = "end"
			}
			out, last = append(out, tk), x
		}
	}
	return out
}
