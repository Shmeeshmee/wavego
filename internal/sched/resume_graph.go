package sched

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// The resume and the rollback of a graph run (v2.33 SPEC G2, G3, D2 to D4). It is one batch: each package is
// merged, to be merged, or goes on as in a batch but against its own base.

// rolledBack starts the warning a rollback writes; a graph run's resume reads from it that the merges before it
// are undone.
const rolledBack = "rolled back:"

// graphRun reports whether a run was started as a graph: its run.started says so, else its copy of the plan.
func graphRun(run core.Run, st *core.RunState) bool {
	if st.Graph != nil {
		return true
	}
	p, err := copiedPlan(run)
	return err == nil && p.Graph
}

// copiedPlan is the run folder's copy of the plan: RUN.tsv as the run last took it.
func copiedPlan(run core.Run) (*core.Plan, error) {
	return plan.Load(plan.Dir(filepath.Join(run.Dir(), planFolder)))
}

// graphPlan checks the plan a graph run is resumed with against the packages that have started, whose rows must
// be the ones they started with (SPEC D4), and sets the run's one batch.
func (r *runner) graphPlan(st *core.RunState, run core.Run, events []core.Event) error {
	switch {
	case !graphRun(run, st):
		return core.UsageErr(fmt.Errorf("RUN.tsv has an after column now, but run %s was started with batches; take the column out, then resume, "+
			"or start a new run with `wavego run %s --replace`", r.id, r.plan.Dir))
	case !r.plan.Graph:
		return core.UsageErr(fmt.Errorf("RUN.tsv has no after column any more, but run %s was started with one; restore it, then resume", r.id))
	}
	if r.o.All {
		r.batches = planBatches(r.plan)
	}
	if len(r.batches) == 0 {
		return core.UsageErr(fmt.Errorf("run %s has no packages; there is nothing to resume", r.id))
	}
	inRun := map[core.PackageID]bool{}
	for _, id := range r.batches[0] {
		inRun[id] = true
	}
	old, err := copiedPlan(run)
	if err != nil {
		old = &core.Plan{}
	}
	var gone, changed []core.PackageID
	hadWorktree := worktreesRecorded(events, 1)
	started := map[core.PackageID]bool{}
	if b := st.Batch(1); b != nil {
		for _, p := range b.Packages {
			if p.Status != core.PkgDone && !hadWorktree[p.ID] {
				continue
			}
			started[p.ID] = true
			row, ok := r.plan.Package(p.ID)
			was, known := old.Package(p.ID)
			switch {
			case !ok || !inRun[p.ID]:
				gone = append(gone, p.ID)
			case known && !reflect.DeepEqual(row, was), !known && joinIDs(row.After) != joinIDs(p.After):
				changed = append(changed, p.ID)
			}
		}
	}
	if len(gone) > 0 {
		return core.UsageErr(fmt.Errorf("RUN.tsv no longer has %s, which already started; put the rows back, then resume", joinIDs(gone)))
	}
	if len(changed) > 0 {
		return core.UsageErr(fmt.Errorf("RUN.tsv changed the rows of %s, which already started; restore them, then resume", joinIDs(changed)))
	}
	if err := plan.CheckSubset(r.plan, r.batches[0]); err != nil {
		return core.UsageErr(err)
	}
	if err := r.checkPackages(r.batches); err != nil {
		return err
	}
	if !r.stored() {
		r.resumeExtra().replanned = r.planChanges(run, old, started)
	}
	return nil
}

// planChanges says how the RUN.tsv of a repository plan, whose folder every resume reads, differs from the run's
// copy; nil when it does not.
func (r *runner) planChanges(run core.Run, old *core.Plan, started map[core.PackageID]bool) []string {
	now, err := r.src.ReadFile(plan.RunFile)
	if err != nil {
		return nil
	}
	if was, err := os.ReadFile(filepath.Join(run.Dir(), planFolder, plan.RunFile)); err == nil && bytes.Equal(was, now) {
		return nil
	}
	var out []string
	for _, id := range r.batches[0] {
		row, _ := r.plan.Package(id)
		if was, ok := old.Package(id); !ok && !started[id] {
			out = append(out, fmt.Sprintf("%s: new", id))
		} else if ok && !reflect.DeepEqual(row, was) {
			out = append(out, fmt.Sprintf("%s: its row changed", id))
		}
	}
	for _, pk := range old.Packages {
		if _, ok := r.plan.Package(pk.ID); !ok {
			out = append(out, fmt.Sprintf("%s: taken out", pk.ID))
		}
	}
	if out == nil {
		out = []string{"RUN.tsv outside the rows of the run"}
	}
	return out
}

// keepGraphPlan copies a repository plan whose RUN.tsv changed into the run folder again, so that the next resume
// compares the rows of started packages with those they started with. A stored plan's copy is what it is read from.
func (r *runner) keepGraphPlan() error {
	changed := r.resumeExtra().replanned
	if len(changed) == 0 {
		return nil
	}
	if err := snapshot(r.src, r.run.Dir()); err != nil {
		return fmt.Errorf("copy the plan %s into the run folder %s: %w; the run keeps its earlier copy", r.src.Name(), r.run.Dir(), err)
	}
	r.emitData(core.EvRunPlanReloaded, 0, "", core.PlanReloadedData{Changed: changed})
	fmt.Fprintf(r.d.Out, "RUN.tsv changed: %s\n", strings.Join(changed, "; "))
	return nil
}

// graphEvents is what a graph run's events say of its merges, those a rollback undid left out.
type graphEvents struct {
	base   string                    // the commit before the run: the base of the first batch.started
	merged map[core.PackageID]string // the commit each merged package was merged with
	joins  map[int]string            // the join sessions that finished well, with the head they left
	// join and finish say who worked in the run checkout when the run ended: a join session (its number) or
	// the finishing session, still running then or failed.
	join   int
	finish bool
}

func readGraphEvents(events []core.Event) graphEvents {
	g := graphEvents{merged: map[core.PackageID]string{}, joins: map[int]string{}}
	for _, e := range events {
		switch e.Type {
		case core.EvRunStarted:
			// A resume starts only on a checkout that nobody left a merge in.
			g.join, g.finish = 0, false
		case core.EvBatchStarted:
			var d core.BatchStartedData
			if g.base == "" && e.Batch == 1 && e.Decode(&d) == nil {
				g.base = d.BaseHead
			}
		case core.EvPkgMerged:
			var d core.PkgMergedData
			if e.Decode(&d) == nil {
				g.merged[e.Pkg] = d.Commit
			}
		case core.EvPkgWorktree:
			delete(g.merged, e.Pkg) // started again: --trust-git
		case core.EvJoinStarted:
			var d core.JoinStartedData
			if e.Decode(&d) == nil {
				g.join = d.K
			}
		case core.EvJoinFinished:
			var d core.JoinFinishedData
			if e.Decode(&d) == nil && d.OK {
				g.joins[d.K], g.join = d.Head, 0
			}
		case core.EvIntegrationStarted:
			g.finish = true
		case core.EvIntegrationFinished:
			var d core.IntegrationFinishedData
			if e.Decode(&d) == nil && d.OK {
				g.finish = false
			}
		case core.EvWarning:
			var d core.WarningData
			if e.Decode(&d) == nil && strings.HasPrefix(d.Text, rolledBack) {
				clear(g.merged)
				clear(g.joins)
				g.join, g.finish = 0, false
			}
		}
	}
	return g
}

// resumeGraph decides what a resumed graph run does with each package: merged ones are skipped, done ones that
// are not merged are merged first, in the order they ended, and the others go on as in a batch, each against its
// own base. The integration notes no join session applied are found again. Nothing is changed: a merge a killed
// wavego left half done is only noted, for abortHalfMerge.
func (r *runner) resumeGraph(st *core.RunState, run core.Run, events []core.Event) (*resumePlan, error) {
	ids := r.batches[0]
	g := readGraphEvents(events)
	wr := checkout{repo: r.workRepo(), path: r.work, shared: r.shared(),
		none: r.o.DryRun && !r.shared() && !r.d.Repo.IsWorktree(r.work)}
	rp := &resumePlan{first: 1, baseHead: g.base, modes: map[core.PackageID]mode{}, merged: map[core.PackageID]bool{}}
	asked := askedOnResume(run, events, st, 1, ids)
	hadWorktree := worktreesRecorded(events, 1)
	var disagree []string
	for _, id := range ids {
		p := pkgIn(st, 1, id)
		if p != nil && p.Status == core.PkgDone {
			merged, there, problem := r.graphDone(p, g)
			if problem != "" {
				if !r.o.TrustGit {
					disagree = append(disagree, problem)
					continue
				}
				what := "is merged again"
				if !there {
					what = "starts fresh"
				}
				fmt.Fprintf(r.d.Out, "trusting git: %s; %s %s\n", problem, id, what)
			}
			switch {
			case merged:
				rp.merged[id] = true
			case there:
				rp.toMerge = append(rp.toMerge, id)
			}
			rp.modes[id] = mode{skip: merged || there}
			continue
		}
		base := ""
		if p != nil {
			base = p.Base
		}
		m, problem := r.decide(run, p, id, base, hadWorktree[id])
		if problem != "" {
			if !r.o.TrustGit {
				disagree = append(disagree, problem)
				continue
			}
			fmt.Fprintf(r.d.Out, "trusting git: %s; %s starts fresh\n", problem, id)
			m = mode{}
			delete(asked, id)
		} else if _, ok := asked[id]; ok {
			m = mode{question: true}
		}
		rp.modes[id] = m
	}
	if len(disagree) > 0 {
		return nil, core.UsageErr(fmt.Errorf("the events and git disagree:\n  %s\nfix git, or resume with --trust-git to take git's side",
			strings.Join(disagree, "\n  ")))
	}
	sort.SliceStable(rp.toMerge, func(i, j int) bool {
		return pkgIn(st, 1, rp.toMerge[i]).EndedAt.Before(pkgIn(st, 1, rp.toMerge[j]).EndedAt)
	})
	rp.integrateOnly = len(rp.merged) == len(ids)
	if err := r.graphCheckout(wr, g, rp); err != nil {
		return nil, err
	}
	if b := st.Batch(1); rp.integrateOnly && b != nil && b.Status == core.BatchDone {
		rp.first = 2 // the finishing session is done too: only the push and the pull request are left
		return rp, nil
	}
	rp.openNotes = r.openNotes(run, g, rp)
	r.resumeExtra().asked = asked
	return rp, nil
}

// graphDone says of a done package whether it is merged, and whether its branch is there to be merged; problem is
// set when git and the events disagree.
func (r *runner) graphDone(p *core.PkgState, g graphEvents) (merged, there bool, problem string) {
	commit, ok := g.merged[p.ID]
	if ok && commit == "" {
		commit = p.Commit
	}
	if ok && (commit == "" || r.d.Repo.Contains(r.feature, commit)) {
		return true, true, ""
	}
	branch := r.d.Repo.WorktreeBranch(r.plan.Prefix, p.ID)
	_, err := r.d.Repo.Head(branch)
	switch {
	case ok:
		return false, err == nil, fmt.Sprintf("events: %s is merged with the commit %s; git: %s does not have it", p.ID, commit, r.feature)
	case err != nil:
		return false, false, fmt.Sprintf("events: %s is done on the branch %s and not merged; git: that branch is gone", p.ID, branch)
	}
	return false, true, ""
}

// graphCheckout checks the checkout a graph run goes on in. A merge in progress is wavego's own when no session
// worked there and it merges a package that waits for its merge: it is noted for abortHalfMerge (SPEC D3). Any
// other one is refused, as uncommitted files are.
func (r *runner) graphCheckout(wr checkout, g graphEvents, rp *resumePlan) error {
	if wr.none {
		return nil
	}
	back := fmt.Sprintf("or go back to the commit before the run with `wavego rollback %s`", r.id)
	by, hint := "", ""
	switch {
	case g.finish:
		by, hint = "the finishing session", back
	case g.join > 0:
		by, hint = fmt.Sprintf("the join session %s", core.JoinPkg(g.join)), back
	}
	if !wr.repo.MergeInProgress() {
		return wr.checkClean(hint)
	}
	if by == "" {
		if head, err := wr.repo.Head("MERGE_HEAD"); err == nil {
			for _, id := range rp.toMerge {
				if h, err := r.d.Repo.Head(r.d.Repo.WorktreeBranch(r.plan.Prefix, id)); err != nil || h != head {
					continue
				}
				// The merge's own files are gone with it; one git does not know would stay.
				_, untracked, err := wr.repo.Dirty("")
				if err != nil {
					return core.UsageErr(err)
				}
				if n := len(untracked); n > 0 {
					return core.UsageErr(fmt.Errorf("%s has %d uncommitted files (%s); commit or remove them", wr.name(), n, short(untracked)))
				}
				r.resumeExtra().halfMerge = id
				if r.o.DryRun {
					r.notes = append(r.notes, fmt.Sprintf("the merge of %s was cut off; it would be aborted and made again", id))
				}
				return nil
			}
		}
		by = "somebody other than wavego"
	}
	return core.UsageErr(fmt.Errorf("a merge is in progress in %s, left by %s; finish or abort it, %s", wr.name(), by, back))
}

// abortHalfMerge aborts the merge a killed wavego left half done in the run checkout; the resumed run makes it
// again (SPEC D3).
func (r *runner) abortHalfMerge() error {
	id := r.resumeExtra().halfMerge
	if id == "" {
		return nil
	}
	wr := checkout{repo: r.workRepo(), path: r.work, shared: r.shared()}
	if err := wr.repo.AbortMerge(); err != nil {
		return core.UsageErr(err)
	}
	r.resumeExtra().halfMerge = ""
	r.notes = append(r.notes, fmt.Sprintf("the merge of %s was cut off when the run ended; it was aborted and is made again", id))
	return wr.checkClean("")
}

// openNotes are the integration notes of the done packages that no join session which finished well, and is still
// in the feature branch, has in its notes.txt.
func (r *runner) openNotes(run core.Run, g graphEvents, rp *resumePlan) []string {
	ids := r.batches[0]
	applied := map[resumeNoteKey]bool{}
	for k, head := range g.joins {
		if head != "" && !r.d.Repo.Contains(r.feature, head) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(core.JoinDir(run.Dir(), k), "notes.txt"))
		if err != nil {
			if !os.IsNotExist(err) {
				r.notes = append(r.notes, fmt.Sprintf("the notes %s applied cannot be read, so they count as open: %v", core.JoinPkg(k), err))
			}
			continue
		}
		for _, n := range parseResumeNotes(string(b), ids) {
			applied[n] = true
		}
	}
	var open []string
	for _, id := range ids {
		if !rp.modes[id].skip {
			continue
		}
		b, err := os.ReadFile(filepath.Join(run.Dir(), "packages", string(id), "report.md"))
		if err != nil {
			continue
		}
		for _, n := range reportResumeNotes(id, string(b)) {
			if !applied[n] {
				open = append(open, n.String())
			}
		}
	}
	return open
}

// resumeNoteKey is one integration note of a package, its text on one line with single spaces.
type resumeNoteKey struct {
	id   core.PackageID
	text string
}

// String is the note as wiring notes are written too: "<pkg>: integration: <text>".
func (n resumeNoteKey) String() string { return string(n.id) + ": integration: " + n.text }

const integrationKey = "integration:"

// cutIntegration drops "integration:" from the start of s, in any case.
func cutIntegration(s string) (string, bool) {
	if len(s) >= len(integrationKey) && strings.EqualFold(s[:len(integrationKey)], integrationKey) {
		return strings.TrimSpace(s[len(integrationKey):]), true
	}
	return s, false
}

// reportResumeNotes returns the integration notes of a package's report, each with its indented continuation
// lines; one that says only "none" is left out.
func reportResumeNotes(id core.PackageID, report string) []resumeNoteKey {
	var notes []resumeNoteKey
	in := false
	for _, l := range strings.Split(brief.Digest(report), "\n") {
		if l == "" {
			continue
		}
		if l[0] == ' ' || l[0] == '\t' {
			if in {
				notes[len(notes)-1].text += " " + l
			}
			continue
		}
		text, ok := cutIntegration(l)
		if in = ok; ok {
			notes = append(notes, resumeNoteKey{id, text})
		}
	}
	return tidyResumeNotes(notes)
}

// parseResumeNotes reads a join's notes.txt: "<pkg>: integration: <text>" per note, where a list mark before it, a
// missing "integration:" and lines that continue a note are accepted.
func parseResumeNotes(text string, ids []core.PackageID) []resumeNoteKey {
	var notes []resumeNoteKey
	var cur core.PackageID
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "-* "))
		starts := false
		for _, id := range ids {
			if rest, ok := strings.CutPrefix(t, string(id)+":"); ok {
				cur, t, starts = id, strings.TrimSpace(rest), true
				break
			}
		}
		if rest, ok := cutIntegration(t); ok {
			t, starts = rest, true
		}
		switch {
		case cur == "" || t == "" && !starts:
		case starts:
			notes = append(notes, resumeNoteKey{cur, t})
		default:
			notes[len(notes)-1].text += " " + t
		}
	}
	return tidyResumeNotes(notes)
}

// tidyResumeNotes puts each note on one line and drops the empty ones, those that say "none" and repeated ones.
func tidyResumeNotes(notes []resumeNoteKey) []resumeNoteKey {
	var out []resumeNoteKey
	seen := map[resumeNoteKey]bool{}
	for _, n := range notes {
		n.text = strings.Join(strings.Fields(n.text), " ")
		if n.text == "" || strings.EqualFold(strings.TrimRight(n.text, "."), "none") || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// printResumeGraph tells what a resume of a graph run would do with each package.
func (r *runner) printResumeGraph(rp *resumePlan) {
	w := r.d.Out
	fmt.Fprintf(w, "one graph from %s:\n", rp.baseHead)
	released := r.released()
	for _, id := range r.batches[0] {
		m := rp.modes[id]
		what := r.resumeWhat(id, m, released)
		pk, _ := r.plan.Package(id)
		var waits []core.PackageID
		for _, a := range pk.After {
			if !rp.merged[a] {
				waits = append(waits, a)
			}
		}
		switch {
		case rp.merged[id]:
			what = "merged, nothing to do"
		case m.skip:
			what = "done, not merged yet: it is merged first"
		case len(waits) > 0:
			what += "; first it waits on " + joinIDs(waits)
		}
		fmt.Fprintf(w, "  %-8s %s\n", id, what)
	}
	if n := len(rp.openNotes); n > 0 {
		fmt.Fprintf(w, "%d integration note(s) still to apply:\n", n)
		for _, l := range rp.openNotes {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
	if rp.integrateOnly {
		fmt.Fprintln(w, "every package is merged; the run only finishes")
	}
}

// graphRollback returns the commit a graph run goes back to: the one before the run (SPEC D2). batch is the
// --batch given; 0: none.
func graphRollback(events []core.Event, runID string, batch int) (string, error) {
	if batch > 1 {
		return "", core.UsageErr(fmt.Errorf("run %s has no batch %d: its plan is a graph, whose joins cannot be rolled back one by one; "+
			"`wavego rollback %s` goes back to the commit before the run", runID, batch, runID))
	}
	pre := readGraphEvents(events).base
	if pre == "" {
		return "", core.UsageErr(fmt.Errorf("run %s started no package; there is nothing to roll back", runID))
	}
	return pre, nil
}
