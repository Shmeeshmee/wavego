package e2e

// The end-to-end tests of v2.33 (SPEC G1 to G5), with the real binary, cmd/fakeclaude and cmd/fakegh: plans whose
// packages wait on each other. A graph from start to pull request, a conflict a join session merges, a note
// applied before what waits on it starts, a killed supervisor and its resume, a failed package beside the rest,
// the run page and wave_status against the events, and a flow of a graph plan and a plan with batches.

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

// graphRow is a package of a graph plan and what it waits on.
type graphRow struct {
	id    string
	after string // ids separated by spaces; "" nothing
}

func (g graphRow) waits() []string { return strings.Fields(g.after) }

// graphMergeCheck is the merge check and the full check of these plans: it fails while red.txt is in the checkout.
const graphMergeCheck = "test ! -e red.txt"

// graphFiles is a stored graph plan of rows, with a full check set wavego can run itself.
func graphFiles(rows ...graphRow) map[string]string {
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.id)
	}
	files := planFiles([][]string{ids})
	tsv := fmt.Sprintf("# prefix: %s\n# title: e2e graph plan\n# base: %s\n# stack: no\n# pr: plan\n# merge-check: %s\n# package\ttickets\ttitle\tafter\n",
		Prefix, Base, graphMergeCheck)
	for _, r := range rows {
		after := r.after
		if after == "" {
			after = "-"
		}
		tsv += fmt.Sprintf("%s\t-\tPackage %s\t%s\n", r.id, r.id, after)
	}
	files["RUN.tsv"] = tsv
	files["IMPLEMENTATION_PLAN.md"] = strings.Replace(files["IMPLEMENTATION_PLAN.md"], "## Rules for every package",
		"## Check sets\n\n- Integration: `"+graphMergeCheck+"`\n\n## Rules for every package", 1)
	delete(files, "INTEGRATE.md")
	delete(files, "PROGRESS.md")
	return files
}

// graphHarness is a harness with the graph plan of rows in the store, a forge, and the main checkout on Base.
func graphHarness(t *testing.T, rows ...graphRow) (*Harness, *Forge) {
	t.Helper()
	h := New(t)
	noPlanInRepo(h)
	h.Git("checkout", "-q", "-b", Feature)
	f := h.Forge()
	h.Git("checkout", "-q", Base)
	h.Git("branch", "-q", "-D", Feature)
	h.Git("push", "-q", "origin", "--delete", Feature)
	noTriage(h)
	waitSupervisors(t, h)
	putStored(t, h, storedName, graphFiles(rows...))
	mustRun(t, h, 0, "allow", h.Repo)
	return h, f
}

// graphPkg is the script of a package: it waits, writes its file, commits, and reports done with the lines more.
func graphPkg(pkg string, sleepMS int, file, text string, more ...string) []Step {
	return []Step{{"sleep_ms": sleepMS}, {"write": file, "text": text}, {"commit": Prefix + "(" + pkg + "): change"},
		{"report": "PACKAGE: " + pkg + "\nSTATUS: done\n" + strings.Join(more, "\n") + "\n"}}
}

// graphStarts is the packages in the order their sessions started, without wavego's own sessions.
func graphStarts(evs []core.Event) []string {
	var out []string
	for _, e := range evs {
		_, join := core.JoinOf(e.Pkg)
		if e.Type == core.EvSessionStarted && !join && core.IntegrationBatch(e.Pkg) == 0 {
			out = append(out, string(e.Pkg))
		}
	}
	return out
}

// graphEvent is the index of the first event of typ for pkg, -1 without one.
func graphEvent(evs []core.Event, typ, pkg string) int {
	return slices.IndexFunc(evs, func(e core.Event) bool { return e.Type == typ && string(e.Pkg) == pkg })
}

// assertWaited checks from the events and git that no package started before everything it waits on was merged,
// and that its base has their work.
func assertWaited(t *testing.T, h *Harness, evs []core.Event, rows ...graphRow) {
	t.Helper()
	st := core.Fold(evs)
	for _, r := range rows {
		started, p := graphEvent(evs, core.EvPkgWorktree, r.id), pkgState(st, r.id)
		if started < 0 || p == nil {
			t.Errorf("%s never started", r.id)
			continue
		}
		for _, on := range r.waits() {
			if in := graphEvent(evs, core.EvPkgMerged, on); in < 0 || started < in {
				t.Errorf("%s started at event %d, %s was merged at %d", r.id, started, on, in)
			}
			if dep := pkgState(st, on); p.Base == "" || dep == nil || dep.Commit == "" {
				t.Errorf("%s has the base %q, %s is %+v", r.id, p.Base, on, dep)
			} else if _, code := h.execGit("merge-base", "--is-ancestor", dep.Commit, p.Base); code != 0 {
				t.Errorf("the base of %s, %s, has not the commit of %s", r.id, p.Base, on)
			}
		}
	}
}

// assertGraphFinished checks that the run finished with every package merged, each session run once except those
// in again, and one pull request, opened after the last merge.
func assertGraphFinished(t *testing.T, h *Harness, f *Forge, rows []graphRow, again ...string) (core.RunState, []core.Event) {
	t.Helper()
	st, evs := state(t, h)
	if st.Status != core.RunFinished {
		t.Fatalf("run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, h))
	}
	for _, r := range rows {
		if p := pkgState(st, r.id); p == nil || p.Status != core.PkgDone || !p.Merged {
			t.Errorf("%s: %+v, want done and merged", r.id, p)
		}
		if n := count(evs, core.EvPkgMerged, r.id); n != 1 {
			t.Errorf("%s was merged %d times, want once", r.id, n)
		}
		if n := len(callsOf(h, r.id)); n != 1 && !slices.Contains(again, r.id) {
			t.Errorf("%s ran %d times, want once", r.id, n)
		}
	}
	pr := slices.IndexFunc(evs, func(e core.Event) bool { return e.Type == core.EvPROpened })
	for i, e := range evs {
		if e.Type == core.EvPkgMerged && i > pr {
			t.Errorf("%s was merged after the pull request was opened", e.Pkg)
		}
	}
	if n := len(changesOf(f.Changes(), "create")); pr < 0 || n != 1 {
		t.Errorf("%d pull requests opened, event %d; want one", n, pr)
	}
	if local := h.Git("rev-parse", Feature); f.RemoteHead(Feature) != local {
		t.Errorf("%s is at %s on the remote, %s here", Feature, f.RemoteHead(Feature), local)
	}
	return st, evs
}

// TestE2EV233GraphToPullRequest: six packages, one at a time, from start to pull request. The longest chain starts
// first and not the plan's first row; a package that is ready does not wait for one that is not; nothing starts
// before what it waits on is merged; and with no note and a green check no session of wavego's own runs.
func TestE2EV233GraphToPullRequest(t *testing.T) {
	fullSet(t)
	t.Parallel()
	rows := []graphRow{{"1.1", ""}, {"1.2", ""}, {"1.3", "1.2"}, {"1.4", "1.2"}, {"1.5", "1.4"}, {"1.6", "1.3 1.5"}}
	h, f := graphHarness(t, rows...)
	h.EditConfig("max = 3\n", "max = 1\n")
	// Every package takes as long as the others, and longer than a merge: what is ready next is merged by then.
	for _, r := range rows {
		h.Script(r.id, graphPkg(r.id, 1500, "fake/"+r.id+".txt", r.id+"\n"))
	}
	mustRun(t, h, 0, "run", storedName, "--all")
	st, evs := assertGraphFinished(t, h, f, rows)
	assertWaited(t, h, evs, rows...)
	// 1.2 has three behind it. While it is merged only 1.1 is ready. Then 1.4, with two behind it, before 1.3.
	if got, want := graphStarts(evs), []string{"1.2", "1.1", "1.4", "1.3", "1.5", "1.6"}; !slices.Equal(got, want) {
		t.Errorf("the packages started in the order %q, want %q", got, want)
	}
	if len(st.Batches) != 1 || len(st.Batches[0].Joins) != 0 || len(h.Calls()) != len(rows) {
		t.Errorf("%d batches, joins %+v, %d sessions; want one batch and only the packages' sessions", len(st.Batches), st.Batches[0].Joins, len(h.Calls()))
	}
	for _, r := range rows {
		if !remoteHas(h, f, Feature, "fake/"+r.id+".txt") {
			t.Errorf("the pull request's branch lacks the file of %s", r.id)
		}
	}
	assertNoPlanCommitted(t, h, Feature)
}

// TestE2EV233ConflictJoin: 1.1 and 1.2 write the same file. The second merge conflicts, one join session merges it,
// and 1.3, which waits on both, starts from the joined code.
func TestE2EV233ConflictJoin(t *testing.T) {
	fullSet(t)
	t.Parallel()
	rows := []graphRow{{"1.1", ""}, {"1.2", ""}, {"1.3", "1.1 1.2"}}
	h, f := graphHarness(t, rows...)
	h.Script("1.1", graphPkg("1.1", 0, "shared.txt", "from 1.1\n"))
	h.Script("1.2", graphPkg("1.2", 2000, "shared.txt", "from 1.2\n"))
	// The session keeps both sides: with the union driver git merges what conflicted before.
	h.Script("join-1", []Step{
		{"write": ".gitattributes", "text": "shared.txt merge=union\n"},
		{"commit": Prefix + "(join 1): keep both lines of shared.txt"},
		{"merge": []string{"1.2"}},
		{"report": "STATUS: done\n"},
	})
	mustRun(t, h, 0, "run", storedName, "--all")
	st, evs := assertGraphFinished(t, h, f, rows)
	assertWaited(t, h, evs, rows...)
	js := st.Batches[0].Joins
	if len(js) != 1 || js[0].Why != core.JoinConflict || js[0].Status != core.JoinDone || !slices.Equal(js[0].Packages, []core.PackageID{"1.2"}) {
		t.Fatalf("the joins %+v; want one, done, for the conflict of 1.2", js)
	}
	by := map[string]string{}
	for _, e := range evs {
		var d core.PkgMergedData
		if e.Type == core.EvPkgMerged && e.Decode(&d) == nil {
			by[string(e.Pkg)] = d.By
		}
	}
	if by["1.1"] != core.MergedByCode || by["1.2"] != "join-1" || by["1.3"] != core.MergedByCode {
		t.Errorf("merged by %v; want 1.2 by join-1 and the others by code", by)
	}
	text := h.Git("show", pkgState(st, "1.3").Base+":shared.txt")
	if !strings.Contains(text, "from 1.1") || !strings.Contains(text, "from 1.2") {
		t.Errorf("1.3 started from shared.txt = %q, want both lines", text)
	}
	if c := callsOf(h, "join-1"); len(c) != 1 || !strings.Contains(c[0].Prompt, "- 1.2: `wt/"+Prefix+"/1.2`") {
		t.Errorf("the join session's calls: %+v", c)
	}
}

// TestE2EV233NoteBeforeWaiting: 1.1 leaves an integration note. A join session applies it before 1.2, which waits on
// 1.1, starts; 1.3 waits on nothing and does not wait for the join.
func TestE2EV233NoteBeforeWaiting(t *testing.T) {
	fullSet(t)
	t.Parallel()
	rows := []graphRow{{"1.1", ""}, {"1.2", "1.1"}, {"1.3", ""}, {"1.4", "1.3"}}
	h, f := graphHarness(t, rows...)
	const note = "add the line one to index.txt"
	h.Script("1.1", graphPkg("1.1", 0, "fake/1.1.txt", "1.1\n", "integration: "+note))
	h.Script("join-1", []Step{{"sleep_ms": 1500}, {"write": "index.txt", "text": "one\n"},
		{"commit": Prefix + "(join 1): the index"}, {"report": "STATUS: done\n"}})
	mustRun(t, h, 0, "run", storedName, "--all")
	st, evs := assertGraphFinished(t, h, f, rows)
	assertWaited(t, h, evs, rows...)
	js := st.Batches[0].Joins
	if len(js) != 1 || js[0].Why != core.JoinNotes || js[0].Status != core.JoinDone {
		t.Fatalf("the joins %+v; want one, done, for the note", js)
	}
	joined := graphEvent(evs, core.EvJoinFinished, "join-1")
	if s := graphEvent(evs, core.EvPkgWorktree, "1.2"); s < joined {
		t.Errorf("1.2 started at event %d, the join ended at %d", s, joined)
	}
	if s := graphEvent(evs, core.EvPkgWorktree, "1.3"); s > graphEvent(evs, core.EvJoinStarted, "join-1") {
		t.Errorf("1.3, which waits on nothing, started at event %d, after the join", s)
	}
	if got := h.Git("show", pkgState(st, "1.2").Base+":index.txt"); got != "one" {
		t.Errorf("1.2 started from index.txt = %q, want the note applied", got)
	}
	if c := callsOf(h, "join-1"); len(c) != 1 || strings.Count(c[0].Prompt, "- 1.1: integration: "+note) != 1 {
		t.Errorf("the join session's calls: %+v; want one with the note once", c)
	}
	if c := callsOf(h, "integrate-1"); len(c) != 0 {
		t.Errorf("%d finishing sessions; the one note is applied already", len(c))
	}
}

// TestE2EV233KillThenResume: the supervisor is killed while 1.3 runs, with 1.1 merged. The resume runs neither 1.1
// nor its merge again, and the run finishes.
func TestE2EV233KillThenResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	rows := []graphRow{{"1.1", ""}, {"1.2", "1.1"}, {"1.3", "1.1"}, {"1.4", "1.2 1.3"}}
	h, f := graphHarness(t, rows...)
	h.Script("1.2", []Step{{"hang": true}})
	h.Script("1.3", []Step{{"hang": true}})
	id, pid := background(t, h, "run", storedName, "--all", "--detach")
	waitRun(t, h, id, "1.2 and 1.3 running", func(evs []core.Event) bool {
		return count(evs, core.EvSessionStarted, "1.2") == 1 && count(evs, core.EvSessionStarted, "1.3") == 1
	})
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitExit(t, pid)
	for _, p := range []string{"1.2", "1.3"} { // their sessions go on where they were
		h.Script(p+".resume", graphPkg(p, 0, "fake/"+p+".txt", p+"\n"))
	}
	before := len(readEvents(t, runDirOf(h, id)))
	mustRun(t, h, 0, "resume", id)
	_, evs := assertGraphFinished(t, h, f, rows, "1.2", "1.3")
	if n := graphEvent(evs, core.EvPkgMerged, "1.1"); n < 0 || n >= before {
		t.Errorf("1.1 was merged at event %d, the kill came at %d", n, before)
	}
	if n := graphEvent(evs, core.EvPkgWorktree, "1.4"); n < before {
		t.Errorf("1.4 started at event %d, before the resume at %d", n, before)
	}
	assertWaited(t, h, evs, rows...)
}

// TestE2EV233FailedPackage: 1.1 fails and holds up 1.2 and 1.3; 1.4 and 1.5 finish and are merged all the same. The
// run ends stopped and says so, with no pull request; a resume finishes it.
func TestE2EV233FailedPackage(t *testing.T) {
	fullSet(t)
	t.Parallel()
	rows := []graphRow{{"1.1", ""}, {"1.2", "1.1"}, {"1.3", "1.2"}, {"1.4", ""}, {"1.5", "1.4"}}
	h, f := graphHarness(t, rows...)
	h.Script("1.1", []Step{{"write": "fake/1.1.txt", "text": "x\n"}, {"kill": "SIGKILL"}})
	h.Script("1.4", graphPkg("1.4", 1500, "fake/1.4.txt", "1.4\n"))
	mustRun(t, h, 1, "run", storedName, "--all")
	st, evs := state(t, h)
	if st.Status != core.RunStopped || !strings.HasPrefix(st.Reason, "nothing more can start: 1.1 failed") ||
		!strings.Contains(st.Reason, "(holds up 2 packages)") {
		t.Fatalf("run %s (%s); want stopped, 1.1 failed and holding up 2 packages\n%s", st.Status, st.Reason, dump(t, h))
	}
	for _, id := range []string{"1.4", "1.5"} {
		if p := pkgState(st, id); p == nil || !p.Merged {
			t.Errorf("%s: %+v, want merged", id, p)
		}
	}
	if s := graphEvent(evs, core.EvPkgWorktree, "1.5"); s < graphEvent(evs, core.EvPkgFinalized, "1.1") {
		t.Errorf("1.5 started at event %d, before 1.1 failed: the test shows nothing", s)
	}
	if len(callsOf(h, "1.2"))+len(callsOf(h, "1.3")) != 0 || len(changesOf(f.Changes(), "create")) != 0 {
		t.Errorf("sessions %q, changes %+v; want neither 1.2, 1.3 nor a pull request", graphStarts(evs), f.Changes())
	}
	assertShown(t, h, h.Serve(), startMCP(t, h), map[string]string{"1.1": "stuck", "1.2": "waiting", "1.3": "waiting", "1.4": "merged", "1.5": "merged"},
		map[string]int{"1.1": 2, "1.2": 1})

	h.Script("1.1.resume", graphPkg("1.1", 0, "fake/1.1.txt", "1.1\n"))
	mustRun(t, h, 0, "resume", st.ID)
	_, evs = assertGraphFinished(t, h, f, rows, "1.1")
	assertWaited(t, h, evs, rows...)
}

var (
	graphBox  = regexp.MustCompile(`(?s)<g class="fg-node rg-(\w+)[^"]*" data-pkg="([^"]+)"(.*?)</g>`)
	graphHold = regexp.MustCompile(`>holds up (\d+)<`)
	graphLine = regexp.MustCompile(`<g class="fg-edge[^"]*" data-from="([^"]+)" data-to="([^"]+)"`)
)

// shownPkg is a package as the page's graph and wave_status show it.
type shownPkg struct {
	Look  string
	Holds int
	Waits string // the packages it waits on
}

// graphFacts is what the events say of each package, in the page's words.
func graphFacts(st core.RunState) (pkgs map[string]shownPkg, lines []string) {
	pkgs = map[string]shownPkg{}
	behind := map[core.PackageID]map[core.PackageID]bool{}
	var walk func(from, id core.PackageID)
	walk = func(from, id core.PackageID) {
		for _, a := range st.Graph[id] {
			if behind[a] == nil {
				behind[a] = map[core.PackageID]bool{}
			}
			behind[a][from] = true
			walk(from, a)
		}
	}
	for id := range st.Graph {
		walk(id, id)
	}
	for id, after := range st.Graph {
		p := st.Pkg(id)
		s := shownPkg{Look: "waiting"}
		switch {
		case p.Merged:
			s.Look = "merged"
		case p.Status == core.PkgDone:
			s.Look = "done"
		case p.Status == core.PkgRunning:
			s.Look = "running"
		case p.Status == core.PkgFailed:
			s.Look = "stuck"
		}
		if !p.Merged {
			s.Holds = len(behind[id])
		}
		var open []string
		for _, a := range after {
			lines = append(lines, string(a)+" "+string(id))
			if !st.Pkg(a).Merged {
				open = append(open, string(a))
			}
		}
		s.Waits = strings.Join(open, " ")
		pkgs[string(id)] = s
	}
	slices.Sort(lines)
	return pkgs, lines
}

// assertShown checks that the run page's graph and wave_status say of every package what the events say, which is
// looks and holds (those that hold nothing up left out). The run must stand still meanwhile.
func assertShown(t *testing.T, h *Harness, base string, c *mcpClient, looks map[string]string, holds map[string]int) {
	t.Helper()
	st, before := state(t, h)
	_, _, body := Get(t, base+"/runs/"+st.ID)
	answer := c.tool("wave_status", map[string]any{"run": st.ID})
	if _, after := state(t, h); len(after) != len(before) {
		t.Fatalf("%d events came while the page and the status were read", len(after)-len(before))
	}
	want, wantLines := graphFacts(st)
	for id, p := range want {
		if p.Look != looks[id] || p.Holds != holds[id] {
			t.Errorf("the events say of %s %+v; want %s, holding up %d", id, p, looks[id], holds[id])
		}
	}

	_, svg, found := strings.Cut(body, `<svg class="run-graph-svg"`)
	svg, _, _ = strings.Cut(svg, "</svg>")
	if !found {
		t.Fatalf("the run page has no graph:\n%s", body)
	}
	page := map[string]shownPkg{}
	for _, m := range graphBox.FindAllStringSubmatch(svg, -1) {
		p := shownPkg{Look: m[1], Waits: want[m[2]].Waits} // the lines are checked below
		if n := graphHold.FindStringSubmatch(m[3]); n != nil {
			fmt.Sscan(n[1], &p.Holds)
		}
		page[m[2]] = p
	}
	var lines []string
	for _, m := range graphLine.FindAllStringSubmatch(svg, -1) {
		lines = append(lines, m[1]+" "+m[2])
	}
	slices.Sort(lines)
	if !slices.Equal(lines, wantLines) {
		t.Errorf("the page's lines %q, the events' %q", lines, wantLines)
	}

	var status struct {
		Batches []struct {
			Packages []struct {
				ID      string   `json:"id"`
				Status  string   `json:"status"`
				WaitsOn []string `json:"waits_on"`
				HoldsUp int      `json:"holds_up"`
				Merged  bool     `json:"merged"`
			} `json:"packages"`
		} `json:"batches"`
	}
	if err := json.Unmarshal([]byte(answer), &status); err != nil || len(status.Batches) != 1 {
		t.Fatalf("wave_status: %v\n%s", err, answer)
	}
	told := status.Batches[0].Packages
	if len(page) != len(want) || len(told) != len(want) {
		t.Errorf("%d boxes, %d packages in wave_status, want %d", len(page), len(told), len(want))
	}
	for id, p := range want {
		if page[id] != p {
			t.Errorf("the page shows %s as %+v, the events say %+v", id, page[id], p)
		}
	}
	for _, p := range told {
		w, ev := want[p.ID], pkgState(st, p.ID)
		if ev == nil || p.Status != ev.Status || p.Merged != ev.Merged || p.HoldsUp != w.Holds || strings.Join(p.WaitsOn, " ") != w.Waits {
			t.Errorf("wave_status says %+v; the events say %+v", p, w)
		}
	}
}

// TestE2EV233PageAndStatus: in the middle of a run, with one package merged, one running and two waiting, the page's
// graph and wave_status say what the events say; and once more when it is finished.
func TestE2EV233PageAndStatus(t *testing.T) {
	fullSet(t)
	t.Parallel()
	rows := []graphRow{{"1.1", ""}, {"1.2", "1.1"}, {"1.3", "1.2"}, {"1.4", "1.1 1.3"}}
	h, f := graphHarness(t, rows...)
	h.Script("1.2", graphPkg("1.2", 8000, "fake/1.2.txt", "1.2\n"))
	base, c := h.Serve(), startMCP(t, h)
	id := detached(t, h, "run", storedName, "--all")
	waitRun(t, h, id, "1.2 running", has(core.EvSessionStarted, "1.2"))
	time.Sleep(time.Second) // the events right after a session's start
	assertShown(t, h, base, c, map[string]string{"1.1": "merged", "1.2": "running", "1.3": "waiting", "1.4": "waiting"},
		map[string]int{"1.2": 2, "1.3": 1})
	waitRun(t, h, id, "the end", finishedRuns(1))
	assertGraphFinished(t, h, f, rows)
	waitSupervisorExit(t, h.Home, time.Now().Add(runWait))
	assertShown(t, h, base, c, map[string]string{"1.1": "merged", "1.2": "merged", "1.3": "merged", "1.4": "merged"}, nil)
}

// TestE2EV233FlowGraphAndBatches: a flow of a graph plan and a plan with batches that shares a file with it. The
// graph plan's pull request is merged first; the other plan starts from its code, runs its batch with an
// integration as ever, and is merged too.
func TestE2EV233FlowGraphAndBatches(t *testing.T) {
	fullSet(t)
	t.Parallel()
	beta := flowPlan{name: "beta", prefix: "hb", title: "Plan beta", pkg: "3.1", file: "shared/a.txt"}
	h, f := flowHarness(t, nil, beta)
	rows := []graphRow{{"1.1", ""}, {"1.2", "1.1"}, {"1.3", "1.1"}}
	alpha := flowPlan{name: "alpha", prefix: "ha", title: "Plan alpha"}
	files := graphFiles(rows...)
	files["RUN.tsv"] = strings.NewReplacer("# prefix: "+Prefix+"\n", "# prefix: "+alpha.prefix+"\n",
		"# title: e2e graph plan\n", "# title: "+alpha.title+"\n").Replace(files["RUN.tsv"])
	files["INTERFACES.md"] = "# Plan alpha: interfaces\n\n## §1 Who owns which file\n\n| Package | Files |\n|---|---|\n" +
		"| 1.1 | `fake/1.1.txt` |\n| 1.2 | `shared/a.txt` |\n| 1.3 | `fake/1.3.txt` |\n"
	h.Script("1.2", graphPkg("1.2", 0, "shared/a.txt", "from plan alpha\n"))
	putStored(t, h, alpha.name, files)
	head := h.Git("rev-parse", "HEAD")

	id := createFlow(t, h, alpha.name, beta.name).Flow
	st := waitFlow(t, h, id, "the flow finished or stuck", func(st flow.State) bool {
		return st.Status == flow.FlowFinished || planIs(flow.PlanStuck, alpha.name)(st) || planIs(flow.PlanStuck, beta.name)(st)
	})
	if !planIs(flow.PlanMerged, alpha.name, beta.name)(st) {
		t.Fatalf("the finished flow: %+v, want both plans merged\n%s", st.Plans, flowDump(t, h, id))
	}
	evs := flowEvents(t, h, id)
	if b, a := eventIndex(evs, 0, "plan.started", beta.name), eventIndex(evs, 0, "plan.merged", alpha.name); a < 0 || b < a {
		t.Errorf("beta started at event %d, alpha merged at %d: beta waits for alpha", b, a)
	}
	seen := map[string]bool{}
	for _, dir := range runDirs(h) {
		evs := readEvents(t, dir)
		switch run := core.Fold(evs); {
		case strings.HasPrefix(filepath.Base(dir), alpha.prefix+"-"):
			seen[alpha.name] = true
			if run.Graph == nil || run.Status != core.RunFinished {
				t.Errorf("alpha's run: %s, graph %v", run.Status, run.Graph)
			}
			assertWaited(t, h, evs, rows...)
		case strings.HasPrefix(filepath.Base(dir), beta.prefix+"-"):
			seen[beta.name] = true
			if run.Graph != nil || run.Status != core.RunFinished || count(evs, core.EvIntegrationFinished, "") != 1 || count(evs, core.EvPkgMerged, "") != 0 {
				t.Errorf("beta's run: %s, graph %v; want a run with batches and its integration", run.Status, run.Graph)
			}
		}
	}
	if len(seen) != 2 {
		t.Errorf("runs of %v, want of both plans", seen)
	}
	if got := remoteGit(h, f, "show", Base+":shared/a.txt"); got+"\n" != beta.text() {
		t.Errorf("shared/a.txt on %s is %q, want beta's", Base, got)
	}
	for _, r := range []string{"1.1", "1.3"} {
		if !remoteHas(h, f, Base, "fake/"+r+".txt") {
			t.Errorf("the file of %s is not on %s", r, Base)
		}
	}
	mainUnchanged(t, h, head)
}
