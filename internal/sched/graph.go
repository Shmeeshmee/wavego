package sched

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/graph"
	"github.com/Shmeeshmee/wavego/internal/startorder"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// graphMerger is what runGraph needs of the merger (join.go); tests put their own in its place.
type graphMerger interface {
	// done hands over a package that ended done; it is merged on the merger's own goroutine.
	done(id core.PackageID)
	// merged delivers the groups that are in the feature branch and checked; it is closed at the end.
	merged() <-chan []core.PackageID
	// failed is set once a join session stopped the run.
	failed() (reason string, interrupted, ok bool)
	// needNotes reports whether a join session must apply notes before ready may start.
	needNotes(ready []core.PackageID) (wait bool)
	// close waits for what runs.
	close()
}

// The seams tests replace: the merging and the finishing session.
var (
	openMerger  = func(r *runner, open []string) graphMerger { return r.newMerger(open) }
	finishMerge = (*runner).finishGraph
)

// graphShared is what a graph run's loop shares with the sessions it starts and with scores.
type graphShared struct {
	mu      sync.Mutex
	merged  map[core.PackageID]bool
	checked string              // see checkedHead
	past    []store.HistoryLine // the history, read once
	read    bool
}

// graphPhase is where a package of a graph run is.
type graphPhase int

const (
	graphWaiting graphPhase = iota // not started: something it waits on is not merged, or no slot is free
	graphHeld                      // on hold
	graphRunning                   // its session runs or is queued
	graphAsking                    // it asked the owner, or its session continues with the answer
	graphDone                      // ended done, not merged yet
	graphMerged
	graphStuck // left, failed or interrupted
)

// graphRun is one supervisor's pass over a graph plan. Only runGraph's goroutine uses it.
type graphRun struct {
	r       *runner
	g       *graph.Graph
	ids     []core.PackageID
	modes   map[core.PackageID]mode
	base    string // the feature branch before the run
	phase   map[core.PackageID]graphPhase
	running int
	ended   chan core.PackageID
	m       graphMerger
	groups  <-chan []core.PackageID // nil once closed
	noted   map[core.PackageID]bool // asked of needNotes: true, a join session applies notes first; false, may start
	said    int                     // the questions the last "waiting on you" line counted

	failed, failedIntr bool // the merging stopped the run
	failedWhy          string
}

// runGraph runs a graph plan, which is one batch (v2.33 SPEC G2): a package starts when everything it waits on is
// merged, the longest chain first. A non-empty status ends the run with it.
func (r *runner) runGraph(rp *resumePlan) (status, reason string) {
	if r.isDraining() {
		return core.RunInterrupted, "drained before any package started"
	}
	if rp == nil {
		rp = &resumePlan{}
	}
	g, err := r.graph()
	if err != nil {
		return core.RunStopped, err.Error()
	}
	base := rp.baseHead
	if base == "" {
		if base, err = r.d.Repo.Head(r.feature); err != nil {
			return core.RunStopped, err.Error()
		}
	}
	_, before, err := r.workRepo().Dirty("")
	if err != nil {
		return core.RunStopped, err.Error()
	}
	var mainBefore []string
	if !r.shared() {
		_, mainBefore, _ = r.d.Repo.Dirty("")
	}
	ids := r.batches[0]
	gr := &graphRun{r: r, g: g, ids: ids, modes: rp.modes, base: base, phase: map[core.PackageID]graphPhase{},
		ended: make(chan core.PackageID), noted: map[core.PackageID]bool{}}
	gr.begin(rp)
	gr.loop()
	gr.closeMerger()
	return gr.end(before, mainBefore)
}

// begin places every package, writes batch.started and hands over what a resume found done or finished.
func (gr *graphRun) begin(rp *resumePlan) {
	r := gr.r
	released := r.released()
	var run, held, merged []core.PackageID
	for _, id := range gr.ids {
		pk, _ := r.plan.Package(id)
		switch {
		case rp.merged[id]:
			gr.phase[id] = graphMerged
			merged = append(merged, id)
		case gr.modes[id].skip || slices.Contains(rp.toMerge, id):
			gr.phase[id] = graphDone
		case pk.Hold && !r.o.Unhold && !released[id]:
			gr.phase[id] = graphHeld
			held = append(held, id)
			continue
		}
		run = append(run, id)
	}
	r.setGraphMerged(merged)
	r.setCheckedHead(r.startHead(rp, gr.base))
	r.emitData(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: run, BaseHead: gr.base, Held: held})
	r.setBase(1, gr.base)
	if len(held) > 0 {
		r.overShared(held...)
		r.say("on hold: %s; they and what waits on them do not start", joinIDs(held))
	}

	// The notes of a package that is handed over come with its merge.
	gr.m = openMerger(r, slices.DeleteFunc(slices.Clone(rp.openNotes), func(note string) bool {
		id, known := r.noteOwner(note)
		return known && gr.phase[id] == graphDone
	}))
	gr.groups = gr.m.merged()
	// Merged in the order they ended, which the resume knows; any other done package after them.
	for _, id := range rp.toMerge {
		gr.m.done(id)
	}
	asked := false
	for _, id := range gr.ids {
		m := gr.modes[id]
		switch {
		case gr.phase[id] == graphDone && !slices.Contains(rp.toMerge, id):
			gr.m.done(id)
		case gr.phase[id] != graphWaiting:
		case m.question:
			// Asked before the resume: continued at once when answered, else it waits for its answer.
			if r.continueAnswered(1, id) {
				gr.phase[id] = graphAsking
				continue
			}
			st := r.state()
			if p := pkgIn(&st, 1, id); p != nil && p.Question != nil {
				r.track(1, id, *p.Question)
				gr.phase[id], asked = graphAsking, true
			}
		case m.finalize:
			r.finalizeOnly(1, id, r.graphBase(id, gr.base))
			gr.settle(id)
		}
	}
	if asked {
		r.pollAnswers()
	}
}

// loop goes from event to event until nothing runs and nothing more can start.
func (gr *graphRun) loop() {
	r := gr.r
	drain := r.drainCh
	for {
		// Taken before the look at what they announce, so that no change is missed.
		answers, slots := r.askWake(), r.slotWaker()
		gr.takeDelivered()
		gr.checkMerger()
		for _, id := range gr.ids {
			if gr.phase[id] == graphAsking {
				gr.settle(id)
			}
		}
		gr.startReady()
		if !gr.busy() {
			// An answer picked up a moment ago is still waited for; from here on none is.
			if r.closeAsks(); r.askedNow(continuing) == 0 {
				return
			}
		}
		gr.sayWaiting()
		select {
		case id := <-gr.ended: // a package's session ended
			gr.running--
			r.freeSlot()
			gr.settle(id)
		case group, ok := <-gr.groups:
			gr.take(group, ok)
		case <-answers: // an answer came, or a continued session ended
		case <-slots: // a slot is free, or run.max changed
		case <-drain:
			drain = nil
		}
	}
}

// closing reports whether nothing may start any more: the run drains, or the merging stopped it.
func (gr *graphRun) closing() bool { return gr.failed || gr.r.isDraining() }

// busy reports whether something is left to wait for. A run that is closing waits for the running sessions only.
func (gr *graphRun) busy() bool {
	if gr.running > 0 || gr.r.askedNow(continuing) > 0 {
		return true
	}
	if gr.closing() {
		return false
	}
	for _, id := range gr.ids {
		if p := gr.phase[id]; p == graphAsking || p == graphDone || p == graphWaiting && gr.noted[id] {
			return true
		}
	}
	return false
}

// settle takes the outcome of a package whose session ended: done goes to the merger, a question waits for its
// answer, and anything else holds up what waits on it.
func (gr *graphRun) settle(id core.PackageID) {
	if gr.r.isAsked(id) {
		gr.phase[id] = graphAsking
		return
	}
	st := gr.r.state()
	p := pkgIn(&st, 1, id)
	switch {
	case p != nil && p.Status == core.PkgDone:
		gr.phase[id] = graphDone
		// A closing run merges no more; the resume does.
		if !gr.closing() {
			gr.m.done(id)
		}
	case gr.closing() && (p == nil || p.Status == core.PkgPending || p.Status == core.PkgQueued):
		gr.phase[id] = graphWaiting // drained before its session started
	default:
		gr.phase[id] = graphStuck
		if n := len(gr.heldUp(id)); n > 0 && !gr.closing() {
			gr.r.say("%s holds up %s; the rest goes on", id, countPackages(n))
		}
	}
}

// takeDelivered takes the groups that are there already, so that a free slot sees everything that is ready.
func (gr *graphRun) takeDelivered() {
	for gr.groups != nil {
		select {
		case group, ok := <-gr.groups:
			gr.take(group, ok)
		default:
			return
		}
	}
}

// take records a group the merger delivered. Notes may have been applied with it, so needNotes is asked again.
func (gr *graphRun) take(group []core.PackageID, ok bool) {
	if !ok {
		gr.groups = nil
		return
	}
	var in []core.PackageID
	for _, id := range group {
		// An id that only waited for notes comes on this channel too; it is not merged.
		if gr.phase[id] == graphDone {
			gr.phase[id] = graphMerged
			in = append(in, id)
		}
	}
	gr.r.setGraphMerged(in)
	clear(gr.noted)
}

// checkMerger looks whether the merging stopped the run: nothing starts from then on.
func (gr *graphRun) checkMerger() {
	if gr.failed {
		return
	}
	why, intr, ok := gr.m.failed()
	if !ok && gr.groups == nil && gr.count(graphDone) > 0 && !gr.r.isDraining() {
		why, ok = "the merging ended before every package was merged", true
	}
	if !ok {
		return
	}
	gr.failed, gr.failedIntr, gr.failedWhy = true, intr, why
	gr.r.closeAsks()
	if gr.running > 0 {
		gr.r.say("the merging stopped (%s); nothing new starts, %d running session(s) finish", why, gr.running)
	}
}

// closeMerger waits for the merge or the join session under way and takes what it still delivers.
func (gr *graphRun) closeMerger() {
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		gr.m.close()
	}()
	for over := false; !over; {
		select {
		case group, ok := <-gr.groups: // nil once closed: only close is left to wait for
			gr.take(group, ok)
		case <-closed:
			over = true
		}
	}
	gr.takeDelivered()
	if why, intr, ok := gr.m.failed(); ok && !gr.failed {
		gr.failed, gr.failedIntr, gr.failedWhy = true, intr, why
	}
}

// startReady starts the ready packages the free slots allow, the highest score first and the plan's order between
// equals. A slot an answered package waits for is left to it.
func (gr *graphRun) startReady() {
	r := gr.r
	if gr.closing() {
		return
	}
	begun := map[core.PackageID]bool{}
	merged := map[core.PackageID]bool{}
	for id, p := range gr.phase {
		begun[id], merged[id] = p != graphWaiting, p == graphMerged
	}
	var ready []core.PackageID
	for _, id := range gr.g.Ready(merged, begun) {
		wait, asked := gr.noted[id]
		if !asked {
			wait = len(gr.g.Ancestors(id)) > 0 && gr.m.needNotes([]core.PackageID{id})
			gr.noted[id] = wait
		}
		if !wait {
			ready = append(ready, id)
		}
	}
	free := r.freeSlots() - r.askedNow(unseated)
	if len(ready) == 0 || free <= 0 {
		return
	}
	score := r.scores()
	slices.SortStableFunc(ready, func(a, b core.PackageID) int {
		switch {
		case score[a] > score[b]:
			return -1
		case score[a] < score[b]:
			return 1
		}
		return 0
	})
	for _, id := range ready[:min(free, len(ready))] {
		if r.isDraining() || !r.trySlot() {
			return
		}
		gr.start(id)
	}
}

// graphQueued tells the loop that a package it started stands in the machine's queue, or ended before that.
type graphQueued struct {
	once sync.Once
	told chan struct{}
}

func (q *graphQueued) tell() { q.once.Do(func() { close(q.told) }) }

// start starts a package beside the loop and returns once its request is in the machine's queue, so that the
// requests stand there in the order of their scores. Its slot is freed when ended is read.
func (gr *graphRun) start(id core.PackageID) {
	gr.phase[id] = graphRunning
	gr.running++
	m := gr.modes[id]
	m.queued = &graphQueued{told: make(chan struct{})}
	go func() {
		defer func() { gr.ended <- id }()
		defer m.queued.tell()
		if wait := gr.r.startPackage(1, id, m, gr.base); wait != nil {
			wait()
		}
	}()
	<-m.queued.told
}

// sayWaiting says how many questions wait on the owner when nothing else goes on, as waitAsked does.
func (gr *graphRun) sayWaiting() {
	k := gr.r.askedNow(unanswered)
	if k == 0 || k == gr.said || gr.closing() || gr.running > 0 || gr.r.askedNow(continuing) > 0 {
		return
	}
	for _, id := range gr.ids {
		if p := gr.phase[id]; p == graphDone || p == graphWaiting && gr.noted[id] {
			return // a merge or a join session goes on
		}
	}
	gr.said = k
	gr.r.say("waiting on you: %d question(s); answer with `wavego questions` and `wavego answer`", k)
}

// end decides how the run goes on after the loop: the finishing session when every package is merged, else the
// status and the reason the run ends with.
func (gr *graphRun) end(before, mainBefore []string) (status, reason string) {
	r := gr.r
	stop := func(status, why string) (string, string) {
		r.emitData(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: false})
		return status, why
	}
	if r.isStopping() {
		return stop(core.RunInterrupted, "stopped with "+gr.progress())
	}
	var problems []string
	switch {
	case gr.failed && gr.failedIntr && r.isDraining():
		problems = append(problems, gr.failedWhy) // the drain cut the merging off
	case gr.failed && gr.failedIntr:
		return stop(core.RunInterrupted, gr.failedWhy)
	case gr.failed:
		return stop(core.RunStopped, gr.failedWhy)
	}
	if changed := r.guardMain(1, before); len(changed) > 0 {
		problems = append(problems, fmt.Sprintf("%s has changed tracked files: %s; restore or commit them, then resume", r.workName(), short(changed)))
	}
	r.watchMain(1, mainBefore)
	st := r.state()
	var held []string
	var heldIDs []core.PackageID
	merged := gr.count(graphMerged)
	for _, id := range gr.ids {
		switch gr.phase[id] {
		case graphHeld:
			heldIDs = append(heldIDs, id)
			held = append(held, string(id)+gr.holdsUp(id))
		case graphStuck:
			why := "never started"
			if p := pkgIn(&st, 1, id); p != nil {
				why = p.Status
				if p.Reason != "" {
					why += ": " + p.Reason
				}
			}
			problems = append(problems, fmt.Sprintf("%s %s%s", id, why, gr.holdsUp(id)))
		}
	}
	if r.isDraining() {
		why := "drained with " + gr.progress()
		if len(problems) > 0 {
			why += " (" + strings.Join(problems, "; ") + ")"
		}
		// A drained run with questions ends stopped and keeps them, as with batches (v2.12 SPEC Q2).
		if k := questionsIn(&st, 1, gr.ids); k > 0 {
			return stop(core.RunStopped, fmt.Sprintf("%s; %d question(s) wait on you", why, k))
		}
		return stop(core.RunInterrupted, why)
	}
	hold := ""
	if len(held) > 0 {
		hold = fmt.Sprintf("on hold: %s; release it with `wavego resume %s --unhold %s`, or take hold off in RUN.tsv and resume",
			strings.Join(held, ", "), r.id, strings.Join(idStrings(heldIDs), ","))
	}
	switch {
	case len(problems) > 0:
		why := "nothing more can start: " + strings.Join(problems, "; ")
		if merged == len(gr.ids) {
			why = "not finished: " + strings.Join(problems, "; ")
		}
		if hold != "" {
			why += "; " + hold
		}
		return stop(core.RunStopped, why)
	case hold != "":
		// No batch.finished, so that the batch does not fold as failed (v2.3 SPEC §3).
		r.heldStop = true
		return core.RunStopped, hold
	case merged < len(gr.ids):
		return stop(core.RunStopped, "nothing more can start with "+gr.progress())
	}

	ok, interrupted, why := finishMerge(r, before, r.openNotes(nil, gr.ids))
	switch {
	case ok:
		r.emitData(core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true, Wiring: r.wiring(1)})
		return "", ""
	case interrupted:
		return stop(core.RunInterrupted, why)
	}
	return stop(core.RunStopped, why)
}

// progress is "3 of 7 packages merged".
func (gr *graphRun) progress() string {
	return fmt.Sprintf("%d of %s merged", gr.count(graphMerged), countPackages(len(gr.ids)))
}

// count is how many packages are in a phase.
func (gr *graphRun) count(in graphPhase) int {
	n := 0
	for _, p := range gr.phase {
		if p == in {
			n++
		}
	}
	return n
}

// heldUp is what waits on id, directly or not.
func (gr *graphRun) heldUp(id core.PackageID) []core.PackageID {
	merged := map[core.PackageID]bool{}
	for k, p := range gr.phase {
		merged[k] = p == graphMerged
	}
	return gr.g.HeldUp(id, merged)
}

// holdsUp is " (holds up 3 packages)", "" when nothing waits on id.
func (gr *graphRun) holdsUp(id core.PackageID) string {
	if n := len(gr.heldUp(id)); n > 0 {
		return " (holds up " + countPackages(n) + ")"
	}
	return ""
}

func countPackages(n int) string {
	if n == 1 {
		return "1 package"
	}
	return fmt.Sprintf("%d packages", n)
}

// graph is the graph of the run's packages, in the plan's order.
func (r *runner) graph() (*graph.Graph, error) {
	in := slices.Concat(r.batches...)
	var nodes []graph.Node
	for _, pk := range r.plan.Packages {
		if slices.Contains(in, pk.ID) {
			nodes = append(nodes, graph.Node{ID: pk.ID, After: pk.After})
		}
	}
	return graph.New(nodes)
}

// graphAfter is what each package of a graph run waits on, for run.started; nil for a plan with batches.
func (r *runner) graphAfter() map[core.PackageID][]core.PackageID {
	if !r.plan.Graph {
		return nil
	}
	out := map[core.PackageID][]core.PackageID{}
	for _, id := range slices.Concat(r.batches...) {
		pk, _ := r.plan.Package(id)
		out[id] = append([]core.PackageID{}, pk.After...)
	}
	return out
}

// setGraphMerged records packages as merged for scores.
func (r *runner) setGraphMerged(ids []core.PackageID) {
	r.gr.mu.Lock()
	defer r.gr.mu.Unlock()
	if r.gr.merged == nil {
		r.gr.merged = map[core.PackageID]bool{}
	}
	for _, id := range ids {
		r.gr.merged[id] = true
	}
}

// checkedHead is the commit of the feature branch a package starts from: the one after the last merge round that ended
// well. The branch itself may be further: with merges whose check is not over, or that a join session still repairs.
func (r *runner) checkedHead() (string, error) {
	r.gr.mu.Lock()
	head := r.gr.checked
	r.gr.mu.Unlock()
	if head != "" {
		return head, nil
	}
	return r.d.Repo.Head(r.feature)
}

func (r *runner) setCheckedHead(head string) {
	r.gr.mu.Lock()
	defer r.gr.mu.Unlock()
	r.gr.checked = head
}

// startHead is the checked commit when the graph starts or is resumed: the feature branch's head, with what the owner
// may have committed there. Only when a wavego that was killed left a merge in the branch that was never checked is it
// the head after the last round that was, else base, the commit before the run.
func (r *runner) startHead(rp *resumePlan, base string) string {
	unchecked := slices.ContainsFunc(rp.toMerge, func(id core.PackageID) bool {
		commit := r.commitOf(id)
		return commit != "" && r.d.Repo.Contains(r.feature, commit)
	})
	if !unchecked {
		head, _ := r.d.Repo.Head(r.feature)
		return head
	}
	if events, err := r.run.Events(); err == nil {
		if head := readGraphEvents(events).checked; head != "" {
			return head
		}
	}
	return base
}

// graphBase is the commit package id of a graph run started from: the one its worktree was made from, else
// fallback.
func (r *runner) graphBase(id core.PackageID, fallback string) string {
	st := r.state()
	if p := pkgIn(&st, 1, id); p != nil && p.Base != "" {
		return p.Base
	}
	return fallback
}

// graphWiring is the wiring: notes of everything package id waits on, directly or not, for its brief (v2.33 SPEC
// G2).
func (r *runner) graphWiring(id core.PackageID) []string {
	g, err := r.graph()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range g.Ancestors(id) {
		if b, err := os.ReadFile(filepath.Join(r.run.PkgDir(a), "report.md")); err == nil {
			out = append(out, wiringLines(a, string(b))...)
		}
	}
	return out
}

// freeSlots is how many more sessions of this run may start now.
func (r *runner) freeSlots() int {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	return r.max - r.slots
}

// trySlot is takeSlot without the wait: false when no slot is free.
func (r *runner) trySlot() bool {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	if r.slots >= r.max {
		return false
	}
	r.slots++
	return true
}

// slotWaker is closed when a slot is freed or run.max changes.
func (r *runner) slotWaker() <-chan struct{} {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	return r.slotWake
}

// scores is the score of every package that is not merged (v2.33 SPEC G4): its own estimated time and the longest
// sum of estimates along what waits on it. The estimates are made again at each call, so what ended in this run
// counts. It needs no run: a dry run calls it too.
func (r *runner) scores() map[core.PackageID]time.Duration {
	g, err := r.graph()
	if err != nil {
		return nil
	}
	r.gr.mu.Lock()
	merged := map[core.PackageID]bool{}
	for id := range r.gr.merged {
		merged[id] = true
	}
	r.gr.mu.Unlock()
	return g.Chain(r.graphEstimates(), merged)
}

// leaseScore is the score of a request of a graph run in seconds. A join or finishing session comes before every
// package: what waits on the merges waits on it.
func (r *runner) leaseScore(pkg core.PackageID, kind string) int64 {
	if !r.plan.Graph {
		return 0
	}
	return leaseScoreOf(r.scores(), pkg, kind)
}

// leaseScoreOf is leaseScore from the scores of the packages.
func leaseScoreOf(score map[core.PackageID]time.Duration, pkg core.PackageID, kind string) int64 {
	d := score[pkg]
	if kind != core.KindPackage {
		for _, s := range score {
			d = max(d, s)
		}
		d += time.Second
	}
	return int64(d / time.Second)
}

// graphEstimates is how long each package of the run takes, as the dry run and the run's page have it
// (startorder.Of): from the history and from this run's own packages that ended done.
func (r *runner) graphEstimates() map[core.PackageID]time.Duration {
	base := r.project
	if base == "" {
		base = filepath.Base(r.root)
	}
	project, now := r.historyProject(base), r.d.Clock.Now()
	runs := r.graphPast()
	if r.run != nil { // a dry run has none
		runs = startorder.WithRun(runs, r.state(), r.plan, project, now)
	}
	o, err := startorder.Of(r.plan, slices.Concat(r.batches...), project, runs, now)
	if err != nil {
		r.log.Warn("the estimates of the packages failed", "err", err)
		return nil
	}
	return o.Est
}

// graphPast is the history, read once per supervisor.
func (r *runner) graphPast() []store.HistoryLine {
	r.gr.mu.Lock()
	defer r.gr.mu.Unlock()
	if !r.gr.read {
		lines, err := budget.ReadRuns(r.d.Cfg.Home)
		if err != nil {
			r.log.Warn("read the history for the estimates failed", "err", err)
		}
		r.gr.past, r.gr.read = lines, true
	}
	return r.gr.past
}
