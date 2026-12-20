package web

import (
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The timeline's drawing (v1.8 SPEC §6). The SVG has no viewBox: its units are CSS pixels, so its text keeps
// the page's size at any width. Heights are fixed pixels; x is a per cent of the plot's width, which is the
// width the label column (HTML, sized to its longest label) leaves.
const (
	tlAxis   = 26.0 // the axis band at the top, px
	tlRow    = 28.0 // one row, px
	tlBar    = 16.0 // a bar's height, px
	tlCheck  = 8.0  // a check's height, drawn over the running bar, px
	tlBottom = 6.0  // the margin under the last row, px
	tlMinBar = 0.2  // the narrowest bar, per cent of the plot, so that a short span stays visible
	tlTicks  = 8    // at most this many ticks on the axis
	tlTickY  = 14.0 // the baseline of a tick's label, px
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
}

// LegendKey is one state of the legend: the class of its swatch and its words.
type LegendKey struct {
	Class, Label string
}

// legendOrder is every state the timeline draws, with its words, in the legend's order.
var legendOrder = []LegendKey{
	{"queued", "queued"}, {"running", "running"}, {"checking", "checking"}, {"failed", "check failed"},
	{"paused", "paused"}, {"ci", "waiting for CI"}, {"merging", "merging"},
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
	Anchor string // the label's text-anchor: start at the left edge, middle elsewhere
}

// TimelineRowView is one row of the SVG: a package or an integration with its bars.
type TimelineRowView struct {
	Label, Title, Link string
	Y, TextY, LineY    string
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
	var b strings.Builder
	if err := t.Execute(&b, timelineView(tl, fc, fcErr, s.loc)); err != nil {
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

// capSentence makes a message a sentence: a capital first letter and a full stop.
func capSentence(s string) string {
	s = sentence(s)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// timelineView lays out the timeline: x follows the time from the run's start to its end.
func timelineView(tl core.Timeline, fc core.Forecast, fcErr error, loc *time.Location) TimelineView {
	v := TimelineView{Run: tl.Run, Missing: tl.Missing, Summary: timelineSummary(tl)}
	if tl.Active {
		v.Forecast = forecastView(fc, fcErr, loc)
	}
	if len(tl.Rows) == 0 {
		v.Empty = "No package of this run has been queued yet; the timeline starts with the first one."
		return v
	}
	start, end := tl.Start, tl.End
	if end.Before(start) || end.Equal(start) {
		end = start.Add(time.Second)
	}
	v.RowH, v.AxisH = tlRow, tlAxis
	v.Height = tlAxis + float64(len(tl.Rows))*tlRow + tlBottom
	v.Ticks = timelineTicks(start, end, tl.End.Sub(tl.Start), loc)
	present := map[string]bool{}
	for i, row := range tl.Rows {
		top := tlAxis + float64(i)*tlRow
		rv := TimelineRowView{Label: rowLabel(row), Title: rowTitle(row), Y: num(top), TextY: num(top + tlRow/2 + 4),
			LineY: num(top + tlRow)}
		if row.Kind != core.RowIntegration {
			rv.Link = "/runs/" + urlPath(tl.Run) + "/" + urlPath(string(row.Pkg))
		}
		for _, sp := range drawOrder(row.Spans) {
			bar := timelineBar(sp, start, end, top, loc)
			present[bar.key] = true
			rv.Bars = append(rv.Bars, bar)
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

// tlX is the x of t on the axis from start to end, in per cent of the plot's width.
func tlX(t, start, end time.Time) float64 {
	if t.Before(start) {
		t = start
	}
	if t.After(end) {
		t = end
	}
	return 100 * float64(t.Sub(start)) / float64(end.Sub(start))
}

// timelineBar is one span: a full-height bar, or a thinner one centred over the running bar for a check.
func timelineBar(sp core.Span, start, end time.Time, top float64, loc *time.Location) TimelineBar {
	x0, x1 := tlX(sp.Start, start, end), tlX(sp.End, start, end)
	w := x1 - x0
	if w < tlMinBar {
		w = tlMinBar
	}
	h := tlBar
	if sp.State == core.SpanChecking {
		h = tlCheck
	}
	class, key := "bar bar-"+sp.State, sp.State
	if sp.State == core.SpanChecking && !sp.OK {
		class, key = class+" bar-failed", "failed"
	}
	return TimelineBar{Class: class, X: num(x0), Y: num(top + (tlRow-h)/2), W: num(w), H: num(h), Title: spanTitle(sp, loc), key: key}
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
	default:
		what = sp.State
		if sp.Label != "" {
			what += " " + sp.Label
		}
	}
	return what + ", started " + fmtTimeIn(sp.Start, loc) + ", lasted " + fmtDur(sp.End.Sub(sp.Start))
}

func rowLabel(row core.TimelineRow) string {
	if row.Kind == core.RowIntegration {
		return "integration " + strconv.Itoa(row.Batch)
	}
	return string(row.Pkg)
}

func rowTitle(row core.TimelineRow) string {
	t := "package " + string(row.Pkg)
	if row.Kind == core.RowIntegration {
		t = "integration of batch " + strconv.Itoa(row.Batch)
	} else if row.Batch > 0 {
		t += " in batch " + strconv.Itoa(row.Batch)
	}
	if row.Verdict != "" {
		return t + ": " + row.Verdict
	}
	return t + ": not ended yet"
}

// timelineSummary is the line above the timeline: wall time and session time, and the speed-up and the most
// sessions at once only when more than one session ran at once (a ratio under one sessions is no fault).
func timelineSummary(tl core.Timeline) []string {
	out := []string{"Wall time " + fmtDur(tl.Wall), "session time " + fmtDur(tl.Sessions)}
	if tl.MaxAtOnce > 1 && tl.Wall > 0 {
		out = append(out, "speed-up "+strconv.FormatFloat(float64(tl.Sessions)/float64(tl.Wall), 'f', 1, 64)+"×",
			"at most "+strconv.Itoa(tl.MaxAtOnce)+" sessions at once")
	}
	return out
}

// forecastView is the forecast block: the values, or the reason there are none.
func forecastView(fc core.Forecast, err error, loc *time.Location) *ForecastView {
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
	return &ForecastView{Finish: fcTime(fc.Finish, loc), FinishLow: fcTime(fc.FinishLow, loc), FinishHigh: fcTime(fc.FinishHigh, loc),
		Cost: usd(fc.Cost), CostLow: usd(fc.CostLow), CostHigh: usd(fc.CostHigh), Remaining: left, Basis: basis, Overdue: overdue}
}

func fcTime(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "not known"
	}
	return t.In(loc).Format("2006-01-02 15:04")
}

func usd(c float64) string { return fmt.Sprintf("$%.2f", c) }

// num writes an SVG coordinate with one decimal.
func num(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) }

// tickSteps are the axis' possible steps, smallest first.
var tickSteps = []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute,
	10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour,
	12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour}

// timelineTicks marks the axis from the run's start, every step of tickSteps that gives at most tlTicks
// marks, each labelled with its clock time.
func timelineTicks(start, end time.Time, wall time.Duration, loc *time.Location) []TimelineTick {
	span := end.Sub(start)
	step := tickSteps[len(tickSteps)-1]
	for _, s := range tickSteps {
		if span/s < tlTicks {
			step = s
			break
		}
	}
	layout := "15:04"
	if step < time.Minute {
		layout = "15:04:05"
	} else if wall >= 24*time.Hour {
		layout = "Jan 2 15:04"
	}
	var out []TimelineTick
	for d := time.Duration(0); d <= span; d += step {
		t := start.Add(d)
		tk := TimelineTick{X: num(tlX(t, start, end)), Label: t.In(loc).Format(layout), Anchor: "middle"}
		if d == 0 {
			tk.Anchor = "start"
		}
		out = append(out, tk)
	}
	return out
}
