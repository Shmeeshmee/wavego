package web

import (
	"cmp"
	"fmt"
	"html/template"
	"slices"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/graph"
	"github.com/Shmeeshmee/wavego/internal/startorder"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The graph of a run whose packages wait on each other (v2.33 SPEC G5), drawn above its timeline: a box per
// package with its id, title and state, and a line from each package to those that wait on it. A run with batches
// has none. Nothing in it changes with the clock alone, so a refresh replaces it only when a package changed.
const (
	rgTitlesMax = 40  // with more packages than this the titles are only in the tooltips, and the boxes smaller
	rgBoxW      = 180 // a box without a title, px
	rgColGap    = 40
	rgRowGap    = 12
	rgName      = 11 // the longest id shown whole in a small box that holds others up
)

// The looks of a box: the class of its colours and its word, which its pill and the legend say.
var (
	rgWaiting = LegendKey{"waiting", "waiting"}
	rgHeld    = LegendKey{"held", "on hold"}
	rgRunning = LegendKey{"running", "running"}
	rgAsks    = LegendKey{"asks", "asks you"}
	rgDone    = LegendKey{"done", "done, to merge"}
	rgMerged  = LegendKey{"merged", "merged"}
	rgStuck   = LegendKey{"stuck", "stuck"}

	rgLooks = []LegendKey{rgWaiting, rgHeld, rgRunning, rgAsks, rgDone, rgMerged, rgStuck} // the legend's order
)

// RunGraph is the graph of a run as its page draws it.
type RunGraph struct {
	SVG    template.HTML
	Legend []LegendKey // the looks drawn in this run
	Chain  bool        // a longest chain is left, and drawn stronger
}

// rgLook is the look of a package's box.
func rgLook(p core.PkgState) LegendKey {
	switch {
	case p.Merged:
		return rgMerged
	case p.Status == core.PkgDone:
		return rgDone
	case p.Status == core.PkgRunning:
		return rgRunning
	case p.Status == core.PkgQuestion:
		return rgAsks
	case p.Status == core.PkgHeld:
		return rgHeld
	case p.Status == core.PkgLeft, p.Status == core.PkgFailed, p.Status == core.PkgInterrupted:
		return rgStuck
	}
	return rgWaiting
}

// runMerged is which packages of a run are merged.
func runMerged(st core.RunState) map[core.PackageID]bool {
	m := map[core.PackageID]bool{}
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			if p.Merged {
				m[p.ID] = true
			}
		}
	}
	return m
}

// waitsOn splits what a package waits on into what is not merged yet and what is.
func waitsOn(p core.PkgState, merged map[core.PackageID]bool) (open, in []string) {
	for _, id := range p.After {
		if merged[id] {
			in = append(in, string(id))
		} else {
			open = append(open, string(id))
		}
	}
	return open, in
}

// runGraph is the graph of a run, or nil for a run with batches. titles are the packages' titles, est what each
// package is expected to take, for the longest chain.
func runGraph(st core.RunState, titles map[core.PackageID]string, est map[core.PackageID]time.Duration) *RunGraph {
	if st.Graph == nil {
		return nil
	}
	var pkgs []core.PkgState
	var nodes []graph.Node
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			pkgs = append(pkgs, p)
			nodes = append(nodes, graph.Node{ID: p.ID, After: p.After})
		}
	}
	g, err := graph.New(nodes)
	if err != nil || len(pkgs) == 0 {
		return nil // the plan was checked before the run started: only a damaged run folder comes here
	}
	merged, column := runMerged(st), g.Columns()
	columns := make([]int, len(pkgs))
	z, down := graphSize{rgBoxW, fgBoxH, rgColGap, rgRowGap}, 0
	small := len(pkgs) > rgTitlesMax
	if !small {
		z, down = graphSize{fgBoxW, fgBoxH + fgTitleH, fgColGap, fgRowGap}, fgTitleH
	}
	for i, p := range pkgs {
		columns[i] = column[p.ID]
	}
	spots, cols, widest := graphSpots(columns)
	at := map[core.PackageID]graphSpot{}
	for i, p := range pkgs {
		at[p.ID] = spots[i]
	}
	chain := g.Longest(est, merged)
	inChain, next := map[core.PackageID]bool{}, map[core.PackageID]core.PackageID{}
	for i, id := range chain {
		inChain[id] = true
		if i > 0 {
			next[chain[i-1]] = id
		}
	}

	out := &RunGraph{Chain: len(chain) > 0}
	looks := map[LegendKey]int{}
	for _, p := range pkgs {
		looks[rgLook(p)]++
	}
	label := "the run as a graph: " + countWords(len(pkgs), "package", "packages")
	for _, l := range rgLooks {
		if n := looks[l]; n > 0 {
			out.Legend = append(out.Legend, l)
			label += fmt.Sprintf("; %d %s", n, l.Label)
		}
	}
	var b strings.Builder
	z.open(&b, "run-graph-svg", "group", label, cols, widest)
	var strong strings.Builder // over the other lines
	for _, p := range pkgs {
		for _, from := range slices.Compact(slices.Sorted(slices.Values(p.After))) {
			title := string(p.ID) + " waits on " + string(from)
			if next[from] == p.ID {
				z.edge(&strong, "fg-edge rg-strong", string(from), string(p.ID), title+", on the longest chain left", at[from], at[p.ID])
				continue
			}
			z.edge(&b, "fg-edge", string(from), string(p.ID), title, at[from], at[p.ID])
		}
	}
	b.WriteString(strong.String())
	for _, p := range pkgs {
		look, behind := rgLook(p), len(g.HeldUp(p.ID, merged))
		cls := "fg-node rg-" + look.Class
		if inChain[p.ID] {
			cls += " rg-chain"
		}
		nameLen := fgName
		if behind > 0 {
			nameLen = 14
			if small {
				nameLen = rgName
			}
		} else if small {
			nameLen = 18
		}
		x, y := z.corner(at[p.ID])
		fmt.Fprintf(&b, `<a class="rg-open" href="/runs/%s/%s">`, template.HTMLEscapeString(urlPath(st.ID)), template.HTMLEscapeString(urlPath(string(p.ID))))
		z.box(&b, cls, "pkg", string(p.ID), rgTip(p, titles[p.ID], look, merged, behind), nameLen, at[p.ID])
		if behind > 0 {
			fmt.Fprintf(&b, `<text class="rg-holds" x="%d" y="%d" text-anchor="end">holds up %d</text>`, x+z.boxW-10, y+21, behind)
		}
		if t := titles[p.ID]; t != "" && !small {
			graphTitle(&b, x, y, t)
		}
		graphPill(&b, x+10, y+down+31, look.Label)
		b.WriteString("</g></a>\n")
	}
	b.WriteString("</svg>")
	out.SVG = template.HTML(b.String()) // every id, title and reason above is escaped
	return out
}

// rgTip is the tooltip of a box: the package, its state in words, what it waits on and what it holds up.
func rgTip(p core.PkgState, title string, look LegendKey, merged map[core.PackageID]bool, behind int) string {
	tip := string(p.ID)
	if title != "" {
		tip += ": " + title
	}
	tip += "; " + look.Label
	if w := waitsForContainers(p); w != "" {
		tip += ", " + w
	}
	switch look {
	case rgWaiting:
		if open, _ := waitsOn(p, merged); len(open) > 0 {
			tip += ", waits on " + strings.Join(open, ", ")
		} else {
			tip += " for its turn to start"
		}
	case rgStuck:
		tip += ", " + p.Status
		if p.Reason != "" {
			tip += ": " + clip(p.Reason, 200)
		}
	}
	if behind > 0 {
		tip += "; holds up " + countWords(behind, "package", "packages")
	}
	return tip
}

// chainEstimates is what each package of a graph run is expected to take, as the scheduler has it when it scores them
// (startorder.Of), so that the chain on the page is the one the run follows.
func (s *Server) chainEstimates(st core.RunState, pl *core.Plan) map[core.PackageID]time.Duration {
	if st.Graph == nil {
		return nil
	}
	var ids []core.PackageID
	bare := &core.Plan{Graph: true} // for a run folder without its plan: every package counts the same
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			ids = append(ids, p.ID)
			bare.Packages = append(bare.Packages, core.Package{ID: p.ID, After: p.After})
		}
	}
	if pl == nil {
		pl = bare
	}
	var runs []store.HistoryLine
	if h, ok := s.st.(interface {
		History() ([]store.HistoryLine, error)
	}); ok {
		runs, _ = h.History() // without it the packages count as those without a past
	}
	now := s.clk.Now()
	o, err := startorder.Of(pl, ids, st.Project, startorder.WithRun(runs, st, pl, st.Project, now), now)
	if err != nil {
		return nil
	}
	return o.Est
}

// noteGraph fills a row of a graph run: what its package waits on and whether it is merged.
func (r *PkgRow) noteGraph(p core.PkgState, merged map[core.PackageID]bool) {
	r.inGraph, r.Merged = true, p.Merged
	r.WaitsOn, r.MergedAfter = waitsOn(p, merged)
}

// joinRow is the row of a join session of a graph run. One the run ended without a word of is interrupted.
func (s *Server) joinRow(st core.RunState, j core.JoinState) PkgRow {
	status := j.Status
	if status == core.JoinRunning && !active(st.Status) {
		status = core.PkgInterrupted
	}
	row := s.sessionRow(string(core.JoinPkg(j.K)), status, j.Session)
	row.Reason, row.Label, row.inGraph = j.Reason, joinName(j.K), true
	return row
}

// The names of a graph run's own sessions on the page.
const finishName = "finish"

func joinName(k int) string { return fmt.Sprintf("join %d", k) }

// Name is what the page calls the row: a package's id, "join 2" or "finish".
func (r PkgRow) Name() string { return cmp.Or(r.Label, r.ID) }

// InGraph says that the row is of a graph run, whose table has the column "Waits on".
func (r PkgRow) InGraph() bool { return r.inGraph }

// WaitsText and MergedText are the ids a package still waits on, and those it waited on that are merged.
func (r PkgRow) WaitsText() string  { return strings.Join(r.WaitsOn, ", ") }
func (r PkgRow) MergedText() string { return strings.Join(r.MergedAfter, ", ") }

// Graph is the run's graph; nil for a run with batches.
func (p RunPage) Graph() *RunGraph { return p.view.graph }
