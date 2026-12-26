package web

import (
	"fmt"
	"html/template"
	"net/url"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/flow"
)

// The flow drawn as a tree (v2.17 SPEC G1). The server draws it in SVG inside the page: no script, no other
// host. One box per plan, in columns by depth: a plan with no dependency in the first column, any other one
// column right of its deepest dependency; the plans of one column are stacked in the flow's order. A line goes
// from each dependency to the plan that waits for it, with the reason from the lanes as its title.
//
// Like the timeline, the SVG has no viewBox: its units are CSS pixels, so its text keeps the page's size, and
// the box around it scrolls sideways when the page is narrower than the graph.
const (
	fgPad    = 12 // the margin around the graph, px
	fgBoxW   = 240
	fgBoxH   = 56 // of a graph with no title
	fgTitleH = 20 // more for the second line, the title
	fgColGap = 56 // between two columns, where the lines run
	fgRowGap = 16 // between two boxes of a column
	fgName   = 24 // the longest name shown whole, in characters; a longer one ends with an ellipsis
	fgTitle  = 34 // the same for a title
)

// PlanInfo is what a box says of its plan beyond its state: its title, and how many of its run's packages are
// done while it runs (Total 0: not known).
type PlanInfo struct {
	Title       string
	Done, Total int
}

// GraphNode is one box of the graph: a plan, its state (or "" when the flow has not started), its run's page
// and its pull request, and its column (0 is the first).
type GraphNode struct {
	Name, State, RunURL, PRURL string
	Column                     int
}

// GraphEdge is one line of the graph: From is the dependency, To the plan that waits for it, Why the reason.
type GraphEdge struct{ From, To, Why string }

// flowLayout places the plans: the nodes in the flow's order with their columns, each node's row inside its
// column, the edges and the widest column. A dependency that is not a plan of the flow is left out, and a
// cycle (which flow.Plan never makes) is cut where it closes.
func flowLayout(plans []string, deps, why map[string][]string, state map[string]flow.PlanState) (nodes []GraphNode, rows []int, edges []GraphEdge, widest int) {
	in := map[string]bool{}
	var names []string
	for _, p := range plans {
		if p != "" && !in[p] {
			in[p] = true
			names = append(names, p)
		}
	}
	col := map[string]int{}
	busy := map[string]bool{}
	var depth func(p string) int
	depth = func(p string) int {
		if c, ok := col[p]; ok {
			return c
		}
		if busy[p] {
			return -1
		}
		busy[p] = true
		c := 0
		for _, d := range deps[p] {
			if in[d] && d != p {
				if dc := depth(d); dc >= 0 && dc+1 > c {
					c = dc + 1
				}
			}
		}
		busy[p] = false
		col[p] = c
		return c
	}
	perCol := map[int]int{}
	for _, p := range names {
		c := depth(p)
		n := GraphNode{Name: p, Column: c}
		if st, ok := state[p]; ok {
			n.State = st.State
			if st.Run != "" {
				n.RunURL = "/runs/" + url.PathEscape(st.Run)
			}
			n.PRURL = webLink(st.PRURL)
		}
		nodes = append(nodes, n)
		rows = append(rows, perCol[c])
		perCol[c]++
		if perCol[c] > widest {
			widest = perCol[c]
		}
		ws := why[p]
		for i, d := range deps[p] {
			if !in[d] || d == p {
				continue
			}
			e := GraphEdge{From: d, To: p}
			if i < len(ws) {
				e.Why = ws[i]
			}
			edges = append(edges, e)
		}
	}
	return nodes, rows, edges, widest
}

// flowAtOnce is the line above the graph: "N plans, M at once at most", M the widest column.
func flowAtOnce(plans []string, deps map[string][]string) string {
	nodes, _, _, widest := flowLayout(plans, deps, nil, nil)
	if len(nodes) == 0 {
		return ""
	}
	return countWords(len(nodes), "plan", "plans") + ", " + fmtInt(int64(widest)) + " at once at most"
}

// fgState is the class of a state's colours: those of the page's state badges (flowBadge).
func fgState(state string) string {
	return "fg-" + strings.TrimPrefix(flowBadge(state), "badge badge-")
}

// fgShort is s cut to n characters, to fit its box.
func fgShort(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// FlowGraph is the SVG of a flow: plans in the flow's order, what each waits for (deps) and why (one reason per
// dependency, in the same order), each plan's state when the flow has started (nil for a preview) and what else
// is known of the plans (nil: nothing). It is "" with no plan. Every name, title, reason and link is escaped.
func FlowGraph(plans []string, deps, why map[string][]string, state map[string]flow.PlanState, info map[string]PlanInfo) template.HTML {
	nodes, rows, edges, widest := flowLayout(plans, deps, why, state)
	if len(nodes) == 0 {
		return ""
	}
	boxH, down := fgBoxH, 0 // down: how much lower the state is under a title
	for _, n := range nodes {
		if t := info[n.Name].Title; t != "" && t != n.Name {
			boxH, down = fgBoxH+fgTitleH, fgTitleH
		}
	}
	cols := 0
	at := map[string][2]int{} // a plan's column and row
	for i, n := range nodes {
		if n.Column+1 > cols {
			cols = n.Column + 1
		}
		at[n.Name] = [2]int{n.Column, rows[i]}
	}
	x := func(c int) int { return fgPad + c*(fgBoxW+fgColGap) }
	y := func(r int) int { return fgPad + r*(boxH+fgRowGap) }
	w := 2*fgPad + cols*fgBoxW + (cols-1)*fgColGap
	h := 2*fgPad + widest*boxH + (widest-1)*fgRowGap
	esc := template.HTMLEscapeString

	var b strings.Builder
	fmt.Fprintf(&b, `<svg class="flow-graph-svg" width="%d" height="%d" role="img" aria-label="%s">`+"\n", w, h,
		esc("the flow as a graph: "+flowAtOnce(plans, deps)))
	for _, e := range edges {
		f, t := at[e.From], at[e.To]
		x1, y1 := x(f[0])+fgBoxW, y(f[1])+boxH/2
		x2, y2 := x(t[0])-2, y(t[1])+boxH/2
		mid := (x2 - x1) / 2
		d := fmt.Sprintf("M%d %d C%d %d %d %d %d %d", x1, y1, x1+mid, y1, x2-mid, y2, x2, y2)
		title := e.Why
		if title == "" {
			title = e.To + " waits for " + e.From
		}
		fmt.Fprintf(&b, `<g class="fg-edge" data-from="%s" data-to="%s"><title>%s</title><path class="fg-hit" d="%s"/><path class="fg-line" d="%s"/><polygon class="fg-arrow" points="%d,%d %d,%d %d,%d"/></g>`+"\n",
			esc(e.From), esc(e.To), esc(title), d, d, x2, y2, x2-7, y2-4, x2-7, y2+4)
	}
	for _, n := range nodes {
		p := at[n.Name]
		bx, by := x(p[0]), y(p[1])
		cls := "fg-node"
		if n.State != "" {
			cls += " " + fgState(n.State)
		}
		in := info[n.Name]
		tip := n.Name
		if in.Title != "" && in.Title != n.Name {
			tip += ": " + in.Title
		}
		fmt.Fprintf(&b, `<g class="%s" data-plan="%s"><title>%s</title><rect class="fg-box" x="%d" y="%d" width="%d" height="%d" rx="6"/><text class="fg-name" x="%d" y="%d">%s</text>`,
			cls, esc(n.Name), esc(tip), bx, by, fgBoxW, boxH, bx+10, by+21, esc(fgShort(n.Name, fgName)))
		if tip != n.Name {
			fmt.Fprintf(&b, `<text class="fg-title" x="%d" y="%d">%s</text>`, bx+10, by+39, esc(fgShort(in.Title, fgTitle)))
		}
		lx := bx + 10
		if n.State != "" {
			pill := n.State
			if n.State == flow.PlanRunning && in.Total > 0 {
				pill = fmt.Sprintf("%s, %d of %d", n.State, in.Done, in.Total)
				fmt.Fprintf(&b, `<rect class="fg-track" x="%d" y="%d" width="%d" height="3"/><rect class="fg-fill" x="%d" y="%d" width="%d" height="3"/>`,
					bx+1, by+boxH-4, fgBoxW-2, bx+1, by+boxH-4, (fgBoxW-2)*min(in.Done, in.Total)/in.Total)
			}
			pw := 14 + 7*len([]rune(pill))
			fmt.Fprintf(&b, `<rect class="fg-pill" x="%d" y="%d" width="%d" height="17" rx="8.5"/><text class="fg-pill-text" x="%d" y="%d" text-anchor="middle">%s</text>`,
				lx, by+down+31, pw, lx+pw/2, by+down+44, esc(pill))
			lx += pw + 10
		}
		if n.RunURL != "" {
			fmt.Fprintf(&b, `<a class="fg-link" href="%s"><text x="%d" y="%d">run</text></a>`, esc(n.RunURL), lx, by+down+44)
			lx += 34
		}
		if n.PRURL != "" {
			label := "pull request"
			if st, ok := state[n.Name]; ok && st.PR > 0 {
				label = fmt.Sprintf("#%d", st.PR)
			}
			fmt.Fprintf(&b, `<a class="fg-link" href="%s"><text x="%d" y="%d">%s</text></a>`, esc(n.PRURL), lx, by+down+44, esc(label))
		}
		b.WriteString("</g>\n")
	}
	b.WriteString("</svg>")
	return template.HTML(b.String()) // every name, title, reason and link above is escaped
}
