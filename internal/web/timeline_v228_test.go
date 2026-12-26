package web

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// gapRow is a package with one running span per pair of minutes.
func gapRow(pkg string, minutes ...int) core.TimelineRow {
	r := core.TimelineRow{Pkg: core.PackageID(pkg), Batch: 1, Kind: core.RowPackage, Verdict: "done"}
	for i := 0; i+1 < len(minutes); i += 2 {
		r.Spans = append(r.Spans, core.Span{State: core.SpanRunning, Start: tlAt(minutes[i]), End: tlAt(minutes[i+1]), OK: true})
	}
	return r
}

func gapTimeline(end int, rows ...core.TimelineRow) core.Timeline {
	tl := core.Timeline{Run: "r", Start: tlStart, End: tlAt(end), Wall: time.Duration(end) * time.Minute, MaxAtOnce: 2, Rows: rows}
	for _, r := range rows {
		for _, s := range r.Spans {
			tl.Sessions += s.End.Sub(s.Start)
		}
	}
	return tl
}

func viewOf(tl core.Timeline) TimelineView {
	return timelineView(tl, core.Forecast{}, nil, time.Local)
}

func pc(t *testing.T, s string) float64 {
	t.Helper()
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestTimelineCutsAPause: a pause of 27 hours becomes a narrow break, so the bars are at least ten times wider
// than on the whole axis; the bars' titles and the ticks keep the real times, and the summary counts without it.
func TestTimelineCutsAPause(t *testing.T) {
	t.Parallel()
	const pause = 27 * 60
	tl := gapTimeline(pause+100, gapRow("1.1", 0, 40), gapRow("1.2", 10, 50, pause+50, pause+100))
	v := viewOf(tl)
	if len(v.Gaps) != 1 || v.Gaps[0].Label != "idle 27 h" || pc(t, v.Gaps[0].W) != tlGapW {
		t.Fatalf("gaps %+v", v.Gaps)
	}
	bar := v.Rows[0].Bars[0]
	if whole := 100 * 40.0 / (pause + 100); pc(t, bar.W) < 10*whole {
		t.Errorf("the bar is %s%% wide, %.1f%% without the cut", bar.W, whole)
	}
	last := v.Rows[1].Bars[1]
	if got := pc(t, last.X) + pc(t, last.W); got < 99.8 || got > 100.2 {
		t.Errorf("the last bar ends at %.1f%%", got)
	}
	if !strings.Contains(last.Title, "started "+fmtTime(tlAt(pause+50))+", lasted 50m0s") {
		t.Errorf("the bar's title lost its real time: %s", last.Title)
	}
	var resumed bool
	for i, tk := range v.Ticks {
		resumed = resumed || tk.Label == tlAt(pause+50).Format("Jan 2 15:04")
		if i > 0 && pc(t, tk.X)-pc(t, v.Ticks[i-1].X) < tlTickRoom {
			t.Errorf("ticks %+v and %+v overlap", v.Ticks[i-1], tk)
		}
	}
	if !resumed {
		t.Errorf("no tick where the work goes on: %+v", v.Ticks)
	}
	if got := strings.Join(v.Summary, ", "); got != "Wall time 28h40m0s, working time 1h40m0s, session time 2h10m0s, speed-up 1.3×, at most 2 sessions at once" {
		t.Errorf("summary %q", got)
	}
}

func TestTimelineTwoGaps(t *testing.T) {
	t.Parallel()
	v := viewOf(gapTimeline(660, gapRow("1.1", 0, 60, 300, 360, 600, 660)))
	if len(v.Gaps) != 2 {
		t.Fatalf("gaps %+v", v.Gaps)
	}
	w := (100 - 2*tlGapW) / 3
	for i, b := range v.Rows[0].Bars {
		if x := float64(i) * (w + tlGapW); b.X != num(x) || b.W != num(w) {
			t.Errorf("bar %d at %s, %s wide; want %s, %s", i, b.X, b.W, num(x), num(w))
		}
	}
}

// TestTimelineGapAtTheEnd: a run that is paused now has its gap up to now, at the right edge.
func TestTimelineGapAtTheEnd(t *testing.T) {
	t.Parallel()
	tl := gapTimeline(600, gapRow("1.1", 0, 60))
	tl.Active = true
	v := viewOf(tl)
	if len(v.Gaps) != 1 || v.Gaps[0].X != num(100-tlGapW) || v.Gaps[0].Label != "idle 9 h" || v.Rows[0].Bars[0].W != num(100-tlGapW) {
		t.Fatalf("gaps %+v, bar %+v", v.Gaps, v.Rows[0].Bars[0])
	}
}

// TestTimelineWithoutAGap: a short pause, or one of a tenth of the wall time at most, is drawn to scale.
func TestTimelineWithoutAGap(t *testing.T) {
	t.Parallel()
	for name, tl := range map[string]core.Timeline{
		"ten minutes":          gapTimeline(30, gapRow("1.1", 0, 10, 20, 30)),
		"a tenth of the time":  gapTimeline(600, gapRow("1.1", 0, 300, 360, 600)),
		"another row works on": gapTimeline(600, gapRow("1.1", 0, 60, 540, 600), gapRow("1.2", 50, 550)),
	} {
		v := viewOf(tl)
		if len(v.Gaps) != 0 || strings.Contains(strings.Join(v.Summary, ","), "working") || v.AxisH != tlAxis {
			t.Errorf("%s: %+v", name, v)
		}
		total := tl.Wall.Minutes()
		for i, b := range v.Rows[0].Bars {
			sp := tl.Rows[0].Spans[i]
			if b.X != f1(wantX(sp.Start.Sub(tlStart).Minutes(), total)) || b.W != f1(wantX(sp.End.Sub(sp.Start).Minutes(), total)) {
				t.Errorf("%s: bar %d %+v", name, i, b)
			}
		}
	}
}

// TestTimelineGapDrawn: the fragment draws the break hatched, with its label and the real times as its title.
func TestTimelineGapDrawn(t *testing.T) {
	t.Parallel()
	body, _ := tlFragment(t, &fakeTLQuery{tl: gapTimeline(660, gapRow("1.1", 0, 60, 600, 660))})
	for _, w := range []string{`<pattern id="timeline-hatch"`, `<title>idle for 9h0m0s, from ` + fmtTime(tlAt(60)) + ` to ` + fmtTime(tlAt(600)) + `</title><rect class="gap-break"`,
		`>idle 9 h</text>`} {
		if !strings.Contains(body, w) {
			t.Errorf("no %q in\n%s", w, body)
		}
	}
}

// TestRunPageHead: the run page starts with its project, title and id, and a finished run with its outcome and
// Remove; a running run has Stop now as the dangerous button, its forecast's place and no Remove.
func TestRunPageHead(t *testing.T) {
	t.Parallel()
	f := setup(t)
	s, err := New(Options{Store: f.st, Queue: f.q, Clock: f.clk, Hidden: hidden.Store{Home: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	body := getOK(t, s, "/runs/"+f.ids[0])
	head := body[strings.Index(body, `<section id="run-head">`):]
	head = head[:strings.Index(head, "</section>")]
	for _, w := range []string{`<h1><span class="heading">`, `<span class="heading-sub">` + f.ids[0] + `</span>`, `data-remove="run"`, `class="progress-bar"`, storetest.ProjectA} {
		if !strings.Contains(head, w) {
			t.Errorf("the head of an ended run has no %q:\n%s", w, head)
		}
	}
	if strings.Index(body, `<section id="outcome">`) > strings.Index(body, `<section id="timeline"`) {
		t.Error("an ended run does not start with its outcome")
	}
	if strings.Count(body, `id="outcome"`) != 1 {
		t.Error("the outcome is not on the page once")
	}

	run := f.newRun(t, "hd", ev(core.EvRunStarted, 0, "", core.RunStartedData{Prefix: "hd", Batches: [][]core.PackageID{{"1.1"}}}))
	live := getOK(t, s, "/runs/"+run.ID())
	if strings.Contains(live, "data-remove=") || !regexp.MustCompile(`class="btn btn-danger run-action-ask"[^>]*>Stop now<`).MatchString(live) {
		t.Errorf("the head of a running run:\n%s", live[strings.Index(live, `<section id="run-head">`):])
	}
	if strings.Index(live, `<section id="outcome">`) < strings.Index(live, `<section id="batches">`) {
		t.Error("a running run starts with its outcome")
	}
}

// TestRunPageClosedParts: what is under the batches is closed, and events asked for by page are open.
func TestRunPageClosedParts(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.page(t, "/runs/"+f.ids[0], `<details id="plan-files">`, `<details id="events-list">`, `<details id="containers-list">`)
	f.page(t, "/runs/"+f.ids[0]+"?events_from=3", `<details id="events-list" open>`)
}

// TestPackagePageHead: the package page leads back to its run and has its numbers as cards.
func TestPackagePageHead(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.page(t, "/runs/"+f.ids[0]+"/1.1", `<p class="trail"><a href="/runs/`+f.ids[0]+`">`, `<h1><span class="heading">`,
		`<span class="heading-title">1.1`, `data-card="time"`, `data-card="cost"`, `data-card="tokens"`)
}
