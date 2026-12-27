package web

import (
	"fmt"
	"html/template"
	"strings"
)

// The drawing the flow's graph (flowgraph.go) and a run's graph (rungraph.go) share: boxes in columns, stacked in
// each column, with a line from each box to those that wait for it. Its looks are in static/graph.css.
//
// Like the timeline, the SVG has no viewBox: its units are CSS pixels, so its text keeps the page's size, and
// the box around it scrolls sideways when the page is narrower than the graph.

const gdPad = 12 // the margin around a graph, px

// graphSize is the size of a graph's boxes and the room between them, in px: colGap between two columns, where
// the lines run, rowGap between two boxes of a column.
type graphSize struct{ boxW, boxH, colGap, rowGap int }

// graphSpot is the column and the row of a box, 0 the first.
type graphSpot struct{ col, row int }

// graphSpots stacks the boxes of each column in their order: columns is each box's column. widest is the most
// boxes in one column.
func graphSpots(columns []int) (spots []graphSpot, cols, widest int) {
	perCol := map[int]int{}
	for _, c := range columns {
		spots = append(spots, graphSpot{c, perCol[c]})
		perCol[c]++
		cols, widest = max(cols, c+1), max(widest, perCol[c])
	}
	return spots, cols, widest
}

// corner is the top left corner of a box.
func (z graphSize) corner(at graphSpot) (x, y int) {
	return gdPad + at.col*(z.boxW+z.colGap), gdPad + at.row*(z.boxH+z.rowGap)
}

// open writes the start of the SVG of a graph of cols columns and widest rows; label is its text alternative.
func (z graphSize) open(b *strings.Builder, class, role, label string, cols, widest int) {
	fmt.Fprintf(b, `<svg class="%s" width="%d" height="%d" role="%s" aria-label="%s">`+"\n", class,
		2*gdPad+cols*z.boxW+(cols-1)*z.colGap, 2*gdPad+widest*z.boxH+(widest-1)*z.rowGap, role, template.HTMLEscapeString(label))
}

// edge writes the line from the box at f, named from, to the one at t, named to.
func (z graphSize) edge(b *strings.Builder, class, from, to, title string, f, t graphSpot) {
	x1, y1 := z.corner(f)
	x2, y2 := z.corner(t)
	x1, y1, x2, y2 = x1+z.boxW, y1+z.boxH/2, x2-2, y2+z.boxH/2
	mid := (x2 - x1) / 2
	d := fmt.Sprintf("M%d %d C%d %d %d %d %d %d", x1, y1, x1+mid, y1, x2-mid, y2, x2, y2)
	esc := template.HTMLEscapeString
	fmt.Fprintf(b, `<g class="%s" data-from="%s" data-to="%s"><title>%s</title><path class="fg-hit" d="%s"/><path class="fg-line" d="%s"/><polygon class="fg-arrow" points="%d,%d %d,%d %d,%d"/></g>`+"\n",
		class, esc(from), esc(to), esc(title), d, d, x2, y2, x2-7, y2-4, x2-7, y2+4)
}

// box writes the start of a box, which the caller closes with </g>: its frame and its name, cut to nameLen
// characters. what is the attribute that holds the whole name, tip the text of the tooltip.
func (z graphSize) box(b *strings.Builder, class, what, name, tip string, nameLen int, at graphSpot) {
	x, y := z.corner(at)
	esc := template.HTMLEscapeString
	fmt.Fprintf(b, `<g class="%s" data-%s="%s"><title>%s</title><rect class="fg-box" x="%d" y="%d" width="%d" height="%d" rx="6"/><text class="fg-name" x="%d" y="%d">%s</text>`,
		class, what, esc(name), esc(tip), x, y, z.boxW, z.boxH, x+10, y+21, esc(graphShort(name, nameLen)))
}

// graphTitle writes the second line of the box whose corner is x, y.
func graphTitle(b *strings.Builder, x, y int, title string) {
	fmt.Fprintf(b, `<text class="fg-title" x="%d" y="%d">%s</text>`, x+10, y+39, template.HTMLEscapeString(graphShort(title, fgTitle)))
}

// graphPill writes a state in its pill, whose top left corner is x, y, and returns the pill's width.
func graphPill(b *strings.Builder, x, y int, state string) int {
	w := 14 + 7*len([]rune(state))
	fmt.Fprintf(b, `<rect class="fg-pill" x="%d" y="%d" width="%d" height="17" rx="8.5"/><text class="fg-pill-text" x="%d" y="%d" text-anchor="middle">%s</text>`,
		x, y, w, x+w/2, y+13, template.HTMLEscapeString(state))
	return w
}

// graphShort is s cut to n characters, to fit its box.
func graphShort(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
