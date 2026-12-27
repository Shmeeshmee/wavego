package web

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// rgRun is a graph run in the fixture's store, and the emitter of its events.
type rgRun struct {
	t *testing.T
	f *fixture
	r core.Run
}

func (g rgRun) emit(typ string, pkg core.PackageID, data any) {
	g.t.Helper()
	e := core.NewEvent(typ, data)
	if e.Pkg = pkg; pkg != "" || typ == core.EvBatchStarted {
		e.Batch = 1
	}
	if err := g.r.Emit(e); err != nil {
		g.t.Fatal(err)
	}
	g.f.clk.Advance(time.Second)
}

func (g rgRun) session(pkg core.PackageID, cost float64) {
	g.t.Helper()
	g.emit(core.EvSessionStarted, pkg, core.SessionStartedData{Kind: "package", PID: 1, Model: storetest.Model, SessionID: "s-" + string(pkg)})
	g.emit(core.EvSessionExited, pkg, core.SessionExitedData{DurationMS: 60000, Usage: core.Usage{Input: 10, CostUSD: cost}})
}

func (g rgRun) end(pkg core.PackageID, verdict, reason string) {
	g.t.Helper()
	g.emit(core.EvPkgFinalized, pkg, core.PkgFinalizedData{Verdict: verdict, Reason: reason})
}

// rgStart starts a run of the packages, each with what it waits on.
func rgStart(t *testing.T, f *fixture, pkgs []core.Package) rgRun {
	t.Helper()
	pl := &core.Plan{Graph: true, Packages: pkgs}
	r, err := f.st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/g1", Prefix: "g1", Feature: "feat/g1", Plan: pl})
	if err != nil {
		t.Fatal(err)
	}
	after, ids := map[core.PackageID][]core.PackageID{}, []core.PackageID{}
	for _, p := range pkgs {
		after[p.ID] = p.After
		ids = append(ids, p.ID)
	}
	g := rgRun{t, f, r}
	g.emit(core.EvRunStarted, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA, Prefix: "g1",
		Batches: [][]core.PackageID{ids}, Graph: after})
	return g
}

func rgPkg(id, title string, after ...core.PackageID) core.Package {
	return core.Package{ID: core.PackageID(id), Title: title, After: after}
}

// rgStates is a run with a package in every state.
func rgStates(t *testing.T, f *fixture) rgRun {
	t.Helper()
	g := rgStart(t, f, []core.Package{
		rgPkg("0.1", "Contracts"), rgPkg("1.1", "Loop <b>", "0.1"), rgPkg("1.2", "Merger", "0.1"), rgPkg("1.3", "Page", "0.1"),
		rgPkg("1.4", "Docs", "0.1"), rgPkg("2.1", "Tests", "1.1", "0.1"), rgPkg("3.1", "Finish", "2.1", "1.2"), rgPkg("4.1", "Later")})
	g.emit(core.EvBatchStarted, "", core.BatchStartedData{Packages: []core.PackageID{"0.1", "1.1", "1.2", "1.3", "1.4", "2.1", "3.1"},
		Held: []core.PackageID{"4.1"}})
	for _, id := range []core.PackageID{"0.1", "1.2", "1.3", "1.4"} {
		g.session(id, 1)
	}
	g.end("0.1", core.VerdictDone, "")
	g.emit(core.EvPkgMerged, "0.1", core.PkgMergedData{Commit: "c1", Head: "h1", By: "code"})
	g.end("1.2", core.VerdictDone, "")
	g.end("1.3", core.VerdictFailed, "a check fails & stays so")
	g.emit(core.EvPkgQuestion, "1.4", core.PkgQuestionData{})
	g.end("1.4", core.VerdictQuestion, "")
	g.emit(core.EvSessionStarted, "1.1", core.SessionStartedData{Kind: "package", PID: 1, Model: storetest.Model, SessionID: "s"})
	return g
}

// partOf is the html of the section of that id, up to the next section of the page.
func partOf(t *testing.T, page, id string) string {
	t.Helper()
	i := strings.Index(page, `<section id="`+id+`"`)
	if i < 0 {
		return ""
	}
	j := strings.Index(page[i:], "</section>")
	if j < 0 {
		t.Fatalf("the section %s is not closed", id)
	}
	return page[i : i+j]
}

// rgBox is the html of a package's box.
func rgBox(t *testing.T, part, id string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<a class="rg-open"[^>]*><g class="[^"]*" data-pkg="` + regexp.QuoteMeta(id) + `">.*?</g></a>`).FindString(part)
	if m == "" {
		t.Fatalf("no box of %s", id)
	}
	return m
}

// TestRunGraphStates: each state has its look, its word in the box, the tooltip and the legend; a box says how many
// packages it holds up, opens its package, and what it shows is escaped.
func TestRunGraphStates(t *testing.T) {
	t.Parallel()
	f := setup(t)
	g := rgStates(t, f)
	page := f.page(t, "/runs/"+g.r.ID())
	part := partOf(t, page, "run-graph")
	if err := wellFormed(part[strings.Index(part, "<svg") : strings.Index(part, "</svg>")+6]); err != nil {
		t.Errorf("the graph is not well-formed: %v", err)
	}
	if a, b := strings.Index(page, `id="run-graph"`), strings.Index(page, `id="timeline"`); a > b {
		t.Error("the graph is not above the timeline")
	}
	css := readStatic(t, "graph.css")
	for _, c := range []struct{ id, class, word, tip string }{
		{"0.1", "merged", "merged", "0.1: Contracts; merged"},
		{"1.1", "running", "running", "1.1: Loop &lt;b&gt;; running; holds up 2 packages"},
		{"1.2", "done", "done, to merge", "1.2: Merger; done, to merge; holds up 1 package"},
		{"1.3", "stuck", "stuck", "1.3: Page; stuck, failed: a check fails &amp; stays so"},
		{"1.4", "asks", "asks you", "1.4: Docs; asks you"},
		{"2.1", "waiting", "waiting", "2.1: Tests; waiting, waits on 1.1; holds up 1 package"},
		{"3.1", "waiting", "waiting", "3.1: Finish; waiting, waits on 2.1, 1.2"},
		{"4.1", "held", "on hold", "4.1: Later; on hold"},
	} {
		box := rgBox(t, part, c.id)
		for _, want := range []string{`class="fg-node rg-` + c.class, `<title>` + c.tip + `</title>`, `text-anchor="middle">` + c.word + `</text>`,
			`href="/runs/` + g.r.ID() + `/` + c.id + `"`} {
			if !strings.Contains(box, want) {
				t.Errorf("%s: no %q in %s", c.id, want, box)
			}
		}
		if !strings.Contains(part, `<span class="rg-key rg-key-`+c.class+`"></span> `+c.word+`</span>`) {
			t.Errorf("the legend lacks %s", c.word)
		}
		if !strings.Contains(css, ".rg-"+c.class+" .fg-box {") || (c.class != "waiting" && !strings.Contains(css, ".rg-key-"+c.class+" {")) {
			t.Errorf("graph.css has no look for %s", c.class)
		}
	}
	if !strings.Contains(rgBox(t, part, "1.1"), ">holds up 2</text>") || strings.Contains(rgBox(t, part, "0.1"), "holds up") ||
		strings.Contains(rgBox(t, part, "3.1"), "holds up") {
		t.Error("the boxes say the wrong counts of what they hold up")
	}
}

// TestRunGraphChain: the lines of the longest chain left are the strong ones, by time and not by count.
func TestRunGraphChain(t *testing.T) {
	t.Parallel()
	st := core.RunState{ID: "r", Graph: map[core.PackageID][]core.PackageID{}}
	b := core.BatchState{N: 1}
	est := map[core.PackageID]time.Duration{}
	for _, p := range []struct {
		id     core.PackageID
		min    int
		merged bool
		after  []core.PackageID
	}{{"a", 90, true, nil}, {"b", 1, false, []core.PackageID{"a"}}, {"c", 1, false, []core.PackageID{"b"}}, {"d", 1, false, []core.PackageID{"c"}},
		{"e", 30, false, []core.PackageID{"a"}}, {"f", 5, false, []core.PackageID{"e", "b"}}} {
		b.Packages = append(b.Packages, core.PkgState{ID: p.id, After: p.after, Merged: p.merged})
		est[p.id] = time.Duration(p.min) * time.Minute
	}
	st.Batches = []core.BatchState{b}
	g := runGraph(st, nil, est)
	strong := regexp.MustCompile(`class="fg-edge rg-strong" data-from="(\w)" data-to="(\w)"><title>([^<]*)<`).FindAllStringSubmatch(string(g.SVG), -1)
	if len(strong) != 1 || strong[0][1] != "e" || strong[0][2] != "f" || strong[0][3] != "f waits on e, on the longest chain left" || !g.Chain {
		t.Errorf("strong lines: %v", strong)
	}
	if n := strings.Count(string(g.SVG), `class="fg-edge"`); n != 5 {
		t.Errorf("%d other lines, want 5", n)
	}
	if n := strings.Count(string(g.SVG), " rg-chain"); n != 2 {
		t.Errorf("%d boxes on the chain, want 2", n)
	}
	for i := range b.Packages {
		b.Packages[i].Merged = true
	}
	if g := runGraph(st, nil, est); g.Chain || strings.Contains(string(g.SVG), "rg-strong") {
		t.Error("a run with everything merged has a longest chain")
	}
}

// TestChainEstimates: a package takes the median of its like in the history, one without a past the median of the
// others, and ten minutes when the plan has no past at all.
func TestChainEstimates(t *testing.T) {
	t.Parallel()
	f := setup(t)
	s, err := New(Options{Store: f.st, Clock: f.clk})
	if err != nil {
		t.Fatal(err)
	}
	old := rgStart(t, f, []core.Package{rgPkg("1", ""), rgPkg("2", ""), rgPkg("3", ""), rgPkg("4", ""), rgPkg("5", "")})
	for i, id := range []core.PackageID{"1", "2", "3", "4", "5"} {
		old.emit(core.EvSessionStarted, id, core.SessionStartedData{Kind: "package", PID: 1, Model: "model-x", Effort: "high"})
		old.emit(core.EvSessionExited, id, core.SessionExitedData{DurationMS: int64(i+1) * 60000})
		old.end(id, core.VerdictDone, "")
	}
	old.emit(core.EvRunFinished, "", core.RunFinishedData{Status: core.RunFinished})
	of := func(models ...string) map[core.PackageID]time.Duration {
		pl := &core.Plan{Graph: true}
		st := core.RunState{Project: storetest.ProjectA, Graph: map[core.PackageID][]core.PackageID{}, Batches: []core.BatchState{{N: 1}}}
		for i, m := range models {
			id := core.PackageID(strconv.Itoa(i))
			pl.Packages = append(pl.Packages, core.Package{ID: id, Settings: core.Settings{Model: m, Effort: "high"}})
			st.Batches[0].Packages = append(st.Batches[0].Packages, core.PkgState{ID: id})
		}
		return s.chainEstimates(st, pl)
	}
	if got := of("model-x", "model-new"); got["0"] != 3*time.Minute || got["1"] != 3*time.Minute {
		t.Errorf("with a past: %v", got)
	}
	if got := of("model-new"); got["0"] != 10*time.Minute {
		t.Errorf("without a past: %v", got)
	}
}

// TestRunGraphTable: the packages of a graph run stand under "Packages" with what each waits on, its joins and its
// finishing session have their names there, on their pages and on the timeline, and their cost is in the total.
func TestRunGraphTable(t *testing.T) {
	t.Parallel()
	f := setup(t)
	g := rgStates(t, f)
	g.emit(core.EvJoinStarted, "join-1", core.JoinStartedData{K: 1, Packages: []core.PackageID{"1.2"}, Why: "conflict"})
	g.session("join-1", 4)
	g.emit(core.EvJoinFinished, "join-1", core.JoinFinishedData{K: 1, OK: true})
	g.emit(core.EvIntegrationStarted, "batch-1", core.IntegrationStartedData{})
	g.session("batch-1", 8)
	id := g.r.ID()
	part := partOf(t, f.page(t, "/runs/"+id), "batches")
	for _, want := range []string{"<h2>Packages", "<th>State</th><th>Waits on</th><th>Model</th>",
		`<td class="waits-on">1.1 <span class="why">merged: 0.1</span></td>`, `<td class="waits-on">2.1, 1.2</td>`,
		`<a href="/runs/` + id + `/join-1">join 1</a>`, `<a href="/runs/` + id + `/batch-1">finish</a>`,
		"Total of 8 packages and 1 join and the finish", "$16.00"} {
		if !strings.Contains(part, want) {
			t.Errorf("no %q in the table", want)
		}
	}
	if strings.Contains(part, "Batch 1") || strings.Contains(part, "batch 1") {
		t.Error("a graph run's table names a batch")
	}
	cells := func(row string) (n int) {
		for _, m := range regexp.MustCompile(`<t[dh]( colspan="(\d+)")?[ >]`).FindAllStringSubmatch(row, -1) {
			if k, err := strconv.Atoi(m[2]); err == nil {
				n += k
				continue
			}
			n++
		}
		return n
	}
	head, foot := part[strings.Index(part, "<thead>"):strings.Index(part, "</thead>")], part[strings.Index(part, "<tfoot>"):strings.Index(part, "</tfoot>")]
	if h, b := cells(head[len("<thead>"):]), cells(foot[len("<tfoot>"):]); h != 14 || b != 14 {
		t.Errorf("the head has %d columns and the total %d, want 14", h, b)
	}
	f.page(t, "/runs/"+id+"/join-1", "join 1")
	f.page(t, "/runs/"+id+"/2.1", `<dt>Waits on</dt><dd class="waits-on">1.1`)
	_, _, tl := f.get(t, "/runs/"+id+"/timeline")
	for _, want := range []string{">join 1</a>", ">finish</li>", "join session 1", "the finishing session"} {
		if !strings.Contains(tl, want) {
			t.Errorf("no %q on the timeline", want)
		}
	}
	if strings.Contains(tl, "in batch") || strings.Contains(tl, "integration 1") {
		t.Error("a graph run's timeline names a batch")
	}
	var p RunPage
	f.api(t, "/api/runs/"+id, &p)
	if b := p.Batches[0]; !b.Graph || len(b.Joins) != 1 || b.Joins[0].ID != "join-1" || !b.Packages[0].Merged ||
		strings.Join(b.Packages[6].WaitsOn, " ") != "2.1 1.2" {
		t.Errorf("the JSON: %+v", b)
	}
}

// TestBatchRunHasNoGraph: a run with batches keeps its headings and columns and gets no graph.
func TestBatchRunHasNoGraph(t *testing.T) {
	t.Parallel()
	f := setup(t)
	page := f.page(t, "/runs/"+f.ids[0], "<h2>Batch 1 ", "<th>Package</th><th>State</th><th>Model</th>")
	for _, no := range []string{"run-graph", "Waits on", "waits-on", ">finish<"} {
		if strings.Contains(page, no) {
			t.Errorf("a run with batches has %q", no)
		}
	}
	if runGraph(core.RunState{Batches: []core.BatchState{{N: 1, Packages: []core.PkgState{{ID: "1"}}}}}, nil, nil) != nil {
		t.Error("a run with batches has a graph")
	}
}

type rgRect struct{ x, y, w, h int }

// TestRunGraphSixty: sixty packages are drawn without overlap, whatever the window: the graph has a fixed size and
// its part scrolls, a box is whole on a phone, and the titles are only in the tooltips.
func TestRunGraphSixty(t *testing.T) {
	t.Parallel()
	make60 := func(n int) (string, *RunGraph) {
		st := core.RunState{ID: "r", Graph: map[core.PackageID][]core.PackageID{}, Batches: []core.BatchState{{N: 1}}}
		titles := map[core.PackageID]string{}
		for i := range n {
			p := core.PkgState{ID: core.PackageID(fmt.Sprintf("package-long-%d", i)), Status: core.PkgDone}
			if i >= 7 { // a tree with a shortcut
				p.After = []core.PackageID{core.PackageID(fmt.Sprintf("package-long-%d", i/3)), core.PackageID(fmt.Sprintf("package-long-%d", i%7))}
			}
			titles[p.ID] = "A title of some length " + string(p.ID)
			st.Batches[0].Packages = append(st.Batches[0].Packages, p)
		}
		g := runGraph(st, titles, nil)
		return string(g.SVG), g
	}
	svg, _ := make60(60)
	if strings.Contains(svg, "viewBox") || strings.Contains(svg, `class="fg-title"`) || !strings.Contains(svg, "package-long-59: A title") {
		t.Error("the graph of sixty scales, or has its titles in the boxes, or not in the tooltips")
	}
	if forty, _ := make60(40); strings.Count(forty, `class="fg-title"`) != 40 {
		t.Error("the boxes of forty packages lack their titles")
	}
	num := func(s string) int { n, _ := strconv.Atoi(s); return n }
	size := regexp.MustCompile(`<svg [^>]*width="(\d+)" height="(\d+)"`).FindStringSubmatch(svg)
	w, h := num(size[1]), num(size[2])
	var boxes []rgRect
	for _, m := range regexp.MustCompile(`<rect class="fg-box" x="(\d+)" y="(\d+)" width="(\d+)" height="(\d+)"`).FindAllStringSubmatch(svg, -1) {
		boxes = append(boxes, rgRect{num(m[1]), num(m[2]), num(m[3]), num(m[4])})
	}
	if len(boxes) != 60 {
		t.Fatalf("%d boxes", len(boxes))
	}
	for i, a := range boxes {
		if a.x < 0 || a.y < 0 || a.x+a.w > w || a.y+a.h > h {
			t.Errorf("box %v is outside the %dx%d graph", a, w, h)
		}
		for _, b := range boxes[:i] {
			if a.x < b.x+b.w && b.x < a.x+a.w && a.y < b.y+b.h && b.y < a.y+a.h {
				t.Errorf("%v overlaps %v", a, b)
			}
		}
	}
	// what a box says fits it: the name before "holds up", at the widest digits a system font has
	for _, m := range regexp.MustCompile(`<text class="fg-name"[^>]*>([^<]*)</text>(?:<text class="rg-holds"[^>]*>([^<]*)<)?`).FindAllStringSubmatch(svg, -1) {
		if need := 20 + 8*len([]rune(m[1])) + 6*len(m[2]); need > rgBoxW {
			t.Errorf("%q and %q need %d px of %d", m[1], m[2], need, rgBoxW)
		}
	}
	css := readStatic(t, "graph.css")
	for _, width := range []int{390, 1440} {
		if room := width - 2*48; w > room && !strings.Contains(css, "#run-graph { overflow-x: auto;") {
			t.Errorf("at %d px the graph of %d px does not scroll in its part", width, w)
		}
		if gdPad+fgBoxW > width-2*48 {
			t.Errorf("at %d px a box is wider than the page", width)
		}
	}
}

// TestRunGraphRefresh: a refresh without a change of the run leaves the page's graph alone however much time went by,
// and one after a change replaces the graph's own part.
func TestRunGraphRefresh(t *testing.T) {
	t.Parallel()
	f := setup(t)
	g := rgStates(t, f)
	path := "/runs/" + g.r.ID()
	sections := func() string {
		page := f.page(t, path)
		var b strings.Builder
		for _, id := range []string{"run-questions", "run-graph", "timeline"} {
			part := partOf(t, page, id)
			b.WriteString(`<section id="` + id + `">` + part[strings.Index(part, ">")+1:] + "</section>")
		}
		return b.String()
	}
	first := sections()
	f.clk.Advance(3 * time.Minute)
	same := sections()
	g.end("1.1", core.VerdictDone, "")
	pages, err := json.Marshal([]string{first, same, sections()})
	if err != nil {
		t.Fatal(err)
	}
	app, err := filepath.Abs(filepath.Join("static", "app.js"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script, data := filepath.Join(dir, "graph_test.js"), filepath.Join(dir, "pages.json")
	js := swapTestJS[:strings.Index(swapTestJS, "const page = ")] + rgRefreshJS
	for name, text := range map[string]string{script: js, data: string(pages)} {
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := nodetest.Run(t, "", script, app, data); err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

const rgRefreshJS = `
const [first, same, changed] = JSON.parse(require('fs').readFileSync(process.argv[3], 'utf8'));
const cur = new El('main', first), served = {};
remember(cur, served);
const graph = cur.children[1];
assert.strictEqual(graph.id, 'run-graph');
assert.deepStrictEqual(swapParts(cur, new El('main', same), served), []);
assert.strictEqual(graph.sets, 0, 'the graph was drawn again without a change');
assert.deepStrictEqual(swapParts(cur, new El('main', changed), served), ['run-graph']);
assert.ok(cur.children[1] === graph, 'the part itself, which keeps its scroll position, was replaced');
assert.strictEqual(graph.sets, 1);
console.log('ok');
`
