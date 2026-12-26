package progress

import (
	"fmt"
	"html"
	"math"
	"strings"
	"time"
)

// The charts are SVG drawn here: no script and no other file. Colours are the classes of the page's style: "c-cost"
// for money, "c-done" and "c-not" for what was finished and what was not.
const (
	chartW, chartH         = 520, 230
	plotL, plotR           = 52, 510
	plotT, plotB           = 24, 200
	maxBar                 = 24
	topPlans               = 8
	planW, planRow         = 760, 42
	planBarMax             = 660.0
	planTitle              = 90 // characters
	maxDayLabels           = 8
	barRadius      float64 = 4
)

// bars is one direction of a day chart: up from the zero line, or down.
type bars struct {
	class, name string
	points      []Point
	down        bool
}

// dayChart draws bars per day, one group up and one down when there are two.
func dayChart(label string, u unit, groups ...bars) string {
	var up, down float64
	n := 0
	for _, g := range groups {
		n = max(n, len(g.points))
		for _, p := range g.points {
			if g.down {
				down = math.Max(down, p.Value)
			} else {
				up = math.Max(up, p.Value)
			}
		}
	}
	if n == 0 {
		return ""
	}
	step := niceStep(math.Max(up, down), u)
	hi, lo := math.Ceil(up/step)*step, math.Ceil(down/step)*step
	if hi+lo == 0 {
		hi = step
	}
	y := func(v float64) float64 { return plotT + (hi-v)/(hi+lo)*(plotB-plotT) }

	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %d %d" role="img" aria-label="%s">`, chartW, chartH, html.EscapeString(label))
	for v := -lo; v <= hi+step/2; v += step {
		class := "grid"
		if math.Abs(v) < step/2 {
			class = "zero"
		}
		fmt.Fprintf(&b, `<line class="%s" x1="%d" x2="%d" y1="%.1f" y2="%.1f"/>`, class, plotL, plotR, y(v), y(v))
		fmt.Fprintf(&b, `<text class="tick" x="%d" y="%.1f" text-anchor="end">%s</text>`, plotL-8, y(v)+4, axisText(math.Abs(v), u))
	}
	slot := float64(plotR-plotL) / float64(n)
	w := math.Max(math.Min(slot-2, maxBar), 1)
	for _, g := range groups {
		for i, p := range g.points {
			if p.Value <= 0 {
				continue
			}
			x := plotL + slot*(float64(i)+.5) - w/2
			end := p.Value
			if g.down {
				end = -end
			}
			fmt.Fprintf(&b, `<path class="%s" d="%s"><title>%s: %s, %s</title></path>`, g.class, column(x, w, y(0), y(end)),
				html.EscapeString(shortDay(p.Label)), html.EscapeString(g.name), valueText(p.Value, u))
		}
	}
	every := (n + maxDayLabels - 1) / maxDayLabels
	for i := range n {
		if i%every == 0 {
			fmt.Fprintf(&b, `<text class="tick" x="%.1f" y="%d" text-anchor="middle">%s</text>`, plotL+slot*(float64(i)+.5), plotB+18,
				html.EscapeString(shortDay(groups[0].points[i].Label)))
		}
	}
	b.WriteString("</svg>")
	return b.String()
}

// column is the path of a bar from the zero line to its end, the end rounded.
func column(x, w, from, to float64) string {
	r := math.Min(math.Min(barRadius, w/2), math.Abs(to-from))
	in := r // from the end back towards the zero line
	if to > from {
		in = -r
	}
	return fmt.Sprintf("M%.1f %.1fV%.1fQ%.1f %.1f %.1f %.1fH%.1fQ%.1f %.1f %.1f %.1fV%.1fZ",
		x, from, to+in, x, to, x+r, to, x+w-r, x+w, to, x+w, to+in, from)
}

// planChart draws the cost of the most expensive plans, the first topPlans of points; the rest is said under it.
func planChart(label string, points []Point) string {
	points = points[:min(len(points), topPlans)]
	if len(points) == 0 {
		return ""
	}
	top := points[0].Value
	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %d %d" role="img" aria-label="%s">`, planW, planRow*len(points), html.EscapeString(label))
	for i, p := range points {
		y, w := i*planRow, 0.0
		if top > 0 && p.Value > 0 {
			w = math.Max(p.Value/top*planBarMax, 2)
		}
		fmt.Fprintf(&b, `<text class="name" x="0" y="%d">%s</text>`, y+15, html.EscapeString(clip(p.Label, planTitle)))
		r := math.Min(barRadius, w)
		if w > 0 {
			fmt.Fprintf(&b, `<path class="c-cost" d="M0 %dH%.1fQ%.1f %d %.1f %.1fV%.1fQ%.1f %d %.1f %dH0Z"><title>%s: %s</title></path>`,
				y+21, w-r, w, y+21, w, float64(y+21)+r, float64(y+33)-r, w, y+33, w-r, y+33, html.EscapeString(p.Label), valueText(p.Value, usd))
		}
		fmt.Fprintf(&b, `<text class="value" x="%.1f" y="%d">%s</text>`, w+8, y+32, valueText(p.Value, usd))
	}
	b.WriteString("</svg>")
	return b.String()
}

// restOfPlans says what planChart left out.
func restOfPlans(points []Point) string {
	if len(points) <= topPlans {
		return ""
	}
	sum := 0.0
	for _, p := range points[topPlans:] {
		sum += p.Value
	}
	return fmt.Sprintf("%s more cost %s together.", many(len(points)-topPlans, "plan"), valueText(sum, usd))
}

// niceStep is a round distance between grid lines, for about four up to most; counts have whole steps.
func niceStep(most float64, u unit) float64 {
	if most <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(most/4)))
	step := 10 * p
	for _, m := range []float64{1, 2, 5} {
		if most/(m*p) <= 4 {
			step = m * p
			break
		}
	}
	if u == count {
		step = math.Max(step, 1)
	}
	return step
}

func axisText(v float64, u unit) string {
	if u == usd {
		if v == math.Trunc(v) {
			return "$" + grouped(int(v))
		}
		return valueText(v, usd)
	}
	return grouped(int(v))
}

// shortDay is "16 Dec" for "2026-12-16", any other label as it is.
func shortDay(l string) string {
	t, err := time.Parse("2006-01-02", l)
	if err != nil {
		return l
	}
	return t.Format("2 Jan")
}

// summary is a chart in words, for who cannot see it: what the series add up to and their highest point.
func summary(s Series) string {
	u := seriesUnit(s.Unit)
	sum, best := 0.0, Point{}
	for _, p := range s.Points {
		sum += p.Value
		if p.Value > best.Value {
			best = p
		}
	}
	if best.Value <= 0 {
		return s.Name + ": nothing"
	}
	return fmt.Sprintf("%s: %s in all, most for %s with %s", s.Name, valueText(sum, u), shortDay(best.Label), valueText(best.Value, u))
}
