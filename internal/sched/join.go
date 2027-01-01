package sched

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/check"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/graph"
)

// merger merges the packages of a graph run into the feature branch as they end (v2.33 SPEC G3), one round at a
// time on its own goroutine: everything done and waiting is merged in code, the plan's merge check runs once, and a
// join session starts only for a conflict, a red check, or open notes something about to start needs. A run that
// drains starts no new round: what is done and not merged is left to the resume.
type merger struct {
	r      *runner
	g      *graph.Graph
	before []string // the untracked files the run checkout had
	out    chan []core.PackageID
	wake   chan struct{}
	ended  chan struct{}
	nextK  int

	mu      sync.Mutex
	queue   []core.PackageID // done, not merged, in the order they ended
	open    []string         // the notes of the merged packages no join applied
	want    []core.PackageID // ready but for open notes
	closing bool
	stopped *sessionStop
}

// newMerger starts the merger of a graph run. open are, after a resume, the integration notes of the merged packages
// that are not applied yet. The state is not asked: it calls a package merged also after a rollback.
func (r *runner) newMerger(open []string) *merger {
	st := r.state()
	k := 0
	for _, b := range st.Batches {
		for _, j := range b.Joins {
			k = max(k, j.K)
		}
	}
	// A group is sent at most twice for each package: merged, and free of open notes.
	m := &merger{r: r, open: r.openNotes(open, nil), nextK: k + 1, out: make(chan []core.PackageID, 2*len(r.plan.Packages)),
		wake: make(chan struct{}, 1), ended: make(chan struct{})}
	m.g, _ = graph.FromPlan(r.plan) // the plan loaded, so it is a graph
	_, m.before, _ = r.workRepo().Dirty("")
	go m.loop()
	return m
}

// done hands over a package that ended done; it is merged in a later round.
func (m *merger) done(id core.PackageID) { m.add(id) }

// add hands over packages that ended at the same moment.
func (m *merger) add(ids ...core.PackageID) {
	m.mu.Lock()
	m.queue = append(m.queue, ids...)
	m.mu.Unlock()
	m.poke()
}

func (m *merger) poke() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// merged delivers groups of ids: packages that are in the feature branch and checked (pkg.merged was written), and,
// in a group of their own, the ready packages needNotes held back whose notes are applied now: those may start. It
// is closed when the merger ends: after close, or when failed says why.
func (m *merger) merged() <-chan []core.PackageID { return m.out }

// failed says why the merger ended the run; ok is false while it did not. A caller then starts nothing, waits for
// its running sessions and ends the run with reason.
func (m *merger) failed() (reason string, interrupted, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped == nil {
		return "", false, false
	}
	return m.stopped.why, m.stopped.interrupted, true
}

// needNotes reports whether something the ready packages wait on left an integration note that is not applied yet.
// True: none of ready may start; a join session applies the notes, then all of ready comes on merged.
func (m *merger) needNotes(ready []core.PackageID) (wait bool) {
	m.mu.Lock()
	wait = slices.ContainsFunc(ready, m.blocked)
	if wait {
		for _, id := range ready {
			if !slices.Contains(m.want, id) {
				m.want = append(m.want, id)
			}
		}
	}
	m.mu.Unlock()
	if wait {
		m.poke()
	}
	return wait
}

// close ends the merger after it merged what is done, and waits for it.
func (m *merger) close() {
	m.mu.Lock()
	m.closing = true
	m.mu.Unlock()
	m.poke()
	<-m.ended
}

// blocked reports whether an open note is of something id waits on. m.mu is held.
func (m *merger) blocked(id core.PackageID) bool {
	var on []core.PackageID
	if m.g != nil {
		on = m.g.Ancestors(id)
	}
	return slices.ContainsFunc(m.open, func(note string) bool {
		of, known := m.r.noteOwner(note)
		return !known || slices.Contains(on, of)
	})
}

func (m *merger) loop() {
	defer close(m.ended)
	defer close(m.out)
	for m.waitWork() {
		if stop := m.round(); stop != nil {
			m.mu.Lock()
			m.stopped = stop
			m.mu.Unlock()
			m.r.say("merging stopped: %s", stop.why)
			return
		}
	}
}

// waitWork waits until a round has something to do; false: the merger ends.
func (m *merger) waitWork() bool {
	for {
		m.mu.Lock()
		// Once the merger closes, nothing starts any more that would need notes applied.
		work, closing := len(m.queue) > 0 || (len(m.want) > 0 && !m.closing), m.closing
		m.mu.Unlock()
		if work && !m.r.isDraining() {
			return true
		}
		if closing {
			return false
		}
		<-m.wake
	}
}

// round merges what is done, checks it, and runs a join session when one is needed. The stop it returns ends the run.
func (m *merger) round() *sessionStop {
	r := m.r
	repo := r.workRepo()
	m.mu.Lock()
	ids := m.queue
	m.queue = nil
	m.open = r.openNotes(m.open, ids)
	m.mu.Unlock()

	if _, err := r.graphPreHead(); err != nil {
		return &sessionStop{why: "cannot write pre-head: " + err.Error()}
	}
	r.guardMain(1, m.before)
	if why := r.checkoutProblem(m.before, "the packages' sessions"); why != "" {
		return &sessionStop{why: why + "; put it right, then resume"}
	}
	var in, left []core.PackageID // merged here, and left to a join session
	why, log := "", ""
	for _, id := range ids {
		if r.isStopping() {
			return &sessionStop{why: "stopped before " + string(id) + " was merged", interrupted: true}
		}
		err := repo.Merge(r.d.Repo.WorktreeBranch(r.plan.Prefix, id), fmt.Sprintf("%s: merge %s", r.plan.Prefix, id))
		switch {
		case err == nil:
			in = append(in, id)
		case strings.Contains(err.Error(), mergeConflicts):
			left, why = append(left, id), core.JoinConflict
			r.say("merging %s conflicts", id)
		default:
			return &sessionStop{why: fmt.Sprintf("merging %s failed: %s", id, oneLine(err.Error()))}
		}
	}
	// With merges left the join session runs the check after them.
	if len(in) > 0 && len(left) == 0 && r.plan.MergeCheck != "" {
		ok, l, stop := r.checkCheckout(filepath.Dir(core.JoinDir(r.run.Dir(), 1)), r.plan.MergeCheck, m.before)
		if stop != nil {
			return stop
		}
		if !ok {
			why, log = core.JoinCheck, l
		}
	}
	m.mu.Lock()
	if why == "" && slices.ContainsFunc(m.want, m.blocked) {
		why = core.JoinNotes
	}
	m.mu.Unlock()
	by := map[core.PackageID]string{}
	if why != "" {
		k := m.nextK
		m.nextK++
		if stop := m.join(k, why, log, left); stop != nil {
			return stop
		}
		for _, id := range left {
			by[id] = string(core.JoinPkg(k))
		}
	}
	m.publish(ids, by)
	return nil
}

// mergeConflicts is in the error of a Repo's Merge that met a conflict and aborted the merge.
const mergeConflicts = "conflicts (merge aborted)"

// publish says that ids are in and checked, then which of the packages held back for notes may start. by names
// the join session that merged a package; without one wavego merged it.
func (m *merger) publish(ids []core.PackageID, by map[core.PackageID]string) {
	r := m.r
	head, err := r.workRepo().Head(r.feature)
	if err == nil {
		r.setCheckedHead(head)
	}
	if len(ids) > 0 {
		for _, id := range ids {
			who := by[id]
			if who == "" {
				who = core.MergedByCode
			}
			r.emitData(core.EvPkgMerged, 1, id, core.PkgMergedData{Commit: r.commitOf(id), Head: head, By: who})
		}
		r.say("merged %s, %s is at %s", joinIDs(ids), r.feature, head)
		m.out <- ids
	}
	m.mu.Lock()
	var free []core.PackageID
	if !slices.ContainsFunc(m.want, m.blocked) {
		free, m.want = m.want, nil
	}
	m.mu.Unlock()
	if len(free) > 0 {
		m.out <- free
	}
}

// commitOf is the commit package id ended with, else the head of its branch.
func (r *runner) commitOf(id core.PackageID) string {
	st := r.state()
	if p := pkgIn(&st, 1, id); p != nil && p.Commit != "" {
		return p.Commit
	}
	commit, _ := r.d.Repo.Head(r.d.Repo.WorktreeBranch(r.plan.Prefix, id))
	return commit
}

// join runs join session k in the run checkout: it merges left, repairs what the check whose log is log found, and
// applies every open note.
func (m *merger) join(k int, why, log string, left []core.PackageID) *sessionStop {
	r := m.r
	repo := r.workRepo()
	name := fmt.Sprintf("join %d", k)
	if r.isDraining() {
		return &sessionStop{why: "drained before " + name + " (" + joinWhy(why) + ")", interrupted: true}
	}
	pkg, span := core.JoinPkg(k), newSpan()
	ev := r.scoped(1, pkg, span)
	m.mu.Lock()
	notes := slices.Clone(m.open)
	m.mu.Unlock()
	pre, _ := repo.Head(r.feature)
	ev(core.EvJoinStarted, core.JoinStartedData{K: k, Packages: left, Why: why, Notes: len(notes), PreHead: pre})
	r.say("%s: %s", name, joinWhy(why))

	stop := func() *sessionStop {
		dir := core.JoinDir(r.run.Dir(), k)
		report := filepath.Join(dir, "report.md")
		err := os.MkdirAll(dir, 0o755)
		if err == nil {
			// The notes count as applied once this join is finished well.
			err = os.WriteFile(filepath.Join(dir, joinNotesFile), []byte(lines(notes)), 0o644)
		}
		if err != nil {
			return &sessionStop{why: err.Error()}
		}
		reports := map[core.PackageID]string{}
		for _, id := range left {
			reports[id] = filepath.Join(r.run.PkgDir(id), "report.md")
		}
		for _, n := range notes {
			if id, ok := r.noteOwner(n); ok {
				reports[id] = filepath.Join(r.run.PkgDir(id), "report.md")
			}
		}
		svc := r.integrationServices()
		prompt, err := brief.Join(brief.JoinInput{Plan: r.plan, K: k, Merge: left, Notes: notes, FailedLog: log,
			Checkout: r.work, RunDir: r.run.Dir(), ReportPath: report, Reports: reports, Source: r.src, RepoRoot: r.root,
			PlanDir: r.briefPlanDir(r.run.Dir()), Services: svc.names, ServicesSet: svc.set, NoProgress: r.stored(),
			NoteFromOwner: r.resumeNote(), SessionContainers: r.cfg().Containers.Mode == modeSession, Shared: r.sharedNow()})
		if err != nil {
			return &sessionStop{why: err.Error()}
		}
		if stop := r.inCheckout(checkoutSession{n: 1, pkg: pkg, span: span, ev: ev, dir: dir, report: report, prompt: prompt,
			before: m.before, name: string(pkg), line: name, what: name, reportName: "the report of " + name}); stop != nil {
			return stop
		}
		for _, id := range left {
			if !repo.Contains(r.feature, r.commitOf(id)) {
				return &sessionStop{why: fmt.Sprintf("its report says done, but %s is not merged", id)}
			}
		}
		return nil
	}()
	head, _ := repo.Head(r.feature)
	if stop != nil {
		ev(core.EvJoinFinished, core.JoinFinishedData{K: k, Head: head, Reason: stop.why})
		r.say("%s failed (%s)", name, stop.why)
		stop.why = name + " failed: " + stop.why
		return stop
	}
	ev(core.EvJoinFinished, core.JoinFinishedData{K: k, OK: true, Head: head})
	r.say("%s: done, %s is at %s", name, r.feature, head)
	m.mu.Lock()
	m.open = slices.DeleteFunc(m.open, func(n string) bool { return slices.Contains(notes, n) })
	m.mu.Unlock()
	return nil
}

func joinWhy(why string) string {
	switch why {
	case core.JoinConflict:
		return "a merge conflicts"
	case core.JoinCheck:
		return "the merge check failed"
	}
	return "integration notes to apply before the next package"
}

// joinNotesFile, in a join's folder, has the notes given to it, one per line.
const joinNotesFile = "notes.txt"

func lines(ss []string) string {
	if len(ss) == 0 {
		return ""
	}
	return strings.Join(ss, "\n") + "\n"
}

// openNotes returns given and the integration notes of the reports of ids, each once as "<pkg>: integration: <text>",
// without those a join session applied.
func (r *runner) openNotes(given []string, ids []core.PackageID) []string {
	events, err := r.run.Events()
	if err != nil {
		r.log.Error("read the events for the open notes failed", "err", err)
	}
	return r.openNotesOf(r.run, readGraphEvents(events), given, ids)
}

// openNotesOf is openNotes for a run whose events are read already. A join session applied the notes in its notes
// file when it finished well and its commit is still in the feature branch.
func (r *runner) openNotesOf(run core.Run, g graphEvents, given []string, ids []core.PackageID) []string {
	seen := map[string]bool{}
	for k, head := range g.joins {
		if head != "" && !r.d.Repo.Contains(r.feature, head) {
			continue
		}
		text, _ := os.ReadFile(filepath.Join(core.JoinDir(run.Dir(), k), joinNotesFile))
		for _, l := range strings.Split(string(text), "\n") {
			seen[strings.TrimSpace(l)] = true
		}
	}
	all := slices.Clone(given)
	for _, id := range ids {
		// Not run.PkgDir, which makes the folder: a dry run reads this too.
		text, err := os.ReadFile(filepath.Join(run.Dir(), "packages", string(id), "report.md"))
		if err != nil {
			continue
		}
		for _, n := range brief.IntegrationNotes(string(text)) {
			all = append(all, string(id)+": integration: "+n)
		}
	}
	var open []string
	for _, n := range all {
		if n = strings.TrimSpace(n); n != "" && !seen[n] {
			seen[n] = true
			open = append(open, n)
		}
	}
	return open
}

// noteOwner is the package an open note is of.
func (r *runner) noteOwner(note string) (core.PackageID, bool) {
	id, _, _ := strings.Cut(note, ": ")
	_, ok := r.plan.Package(core.PackageID(id))
	return core.PackageID(id), ok
}

// graphPreHead is the commit of the feature branch before the first merge of a graph run, kept in the pre-head
// file of its one batch: a rollback goes back to it.
func (r *runner) graphPreHead() (string, error) {
	path := filepath.Join(r.run.BatchDir(1), preHeadFile)
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b)), nil
	}
	head, err := r.workRepo().Head(r.feature)
	if err != nil {
		return "", err
	}
	return head, os.WriteFile(path, []byte(head+"\n"), 0o644)
}

// checkCheckout runs command, a shell line, in the run checkout the way `wavego check` does: with a check slot, the
// niceness, the cores and the memory cap of the config, and its log in dir/checks. The files it leaves in the
// checkout are moved away. stop is set when it could not run, was stopped, or changed a tracked file.
func (r *runner) checkCheckout(dir, command string, before []string) (ok bool, log string, stop *sessionStop) {
	ctx, cancel := context.WithCancel(r.ctx)
	defer cancel()
	go func() {
		select {
		case <-r.stopCh: // the second interrupt stops the check as it stops a session
			cancel()
		case <-ctx.Done():
		}
	}()
	r.cfgMu.Lock()
	cfg := r.d.Cfg
	r.cfgMu.Unlock()
	limit, warning, _ := check.MemLimit("", false, r.plan.CheckMem, cfg.Check.Memory)
	if warning != "" {
		r.warn(1, "", warning)
	}
	r.say("checking the merges: %s", command)
	exit := check.Run(ctx, check.Options{
		// `wavego check` runs a command in its own folder, so sh changes to the run checkout first.
		Name: command, Argv: []string{"sh", "-c", `cd "$0" && exec sh -c "$1"`, r.work, command}, PkgDir: dir,
		Emit: func(e core.Event) {
			var d core.CheckFinishedData
			_ = e.Decode(&d)
			log = d.Log
			e.Batch, e.Pkg = 1, core.IntegrationPkg(1)
			r.emit(e)
		},
		Slots: cfg.Check.Max, SlotDir: filepath.Join(cfg.Home, "checks"), Nice: cfg.Check.Nice,
		Procs: check.DefaultProcs(cfg.Check.Procs), Run: cfg.Run, Mem: limit, Room: r.checkRoom(cfg.Memory.Reserve),
	}, io.Discard)
	switch {
	case exit != 0 && (r.isStopping() || r.ctx.Err() != nil):
		return false, log, &sessionStop{stage: core.StageVerify, why: "stopped during the check `" + command + "`", interrupted: true}
	case log == "":
		return false, "", &sessionStop{stage: core.StageVerify, why: fmt.Sprintf("the check `%s` could not write its log in %s", command, dir)}
	}
	r.guardMain(1, before)
	if why := r.checkoutProblem(before, "the check `"+command+"`"); why != "" {
		return false, log, &sessionStop{stage: core.StageVerify, why: why}
	}
	if exit == 0 {
		r.say("%s passed", command)
	} else {
		r.say("%s failed (exit %d), log: %s", command, exit, log)
	}
	return exit == 0, log, nil
}

// checkRoom is check.Options.Room on this run's machine; nil when its memory is not read.
func (r *runner) checkRoom(reserve int64) func() (int64, bool) {
	if r.d.Mem == nil {
		return nil
	}
	return check.Room(r.d.Mem.Available, reserve)
}

// finishGraph ends a graph run whose packages are all merged, in the place of an integration: with open notes or a
// red full check one finishing session, else no session and wavego's own short report. open are notes known to be
// open, before as for integrate; the notes of the reports that no join applied are found here.
func (r *runner) finishGraph(before []string, open []string) (ok, interrupted bool, reason string) {
	return r.integrateWith(1, before, &brief.Finishing{Notes: r.openNotes(open, r.batches[0])})
}

// finishAlone runs the plan's full check set for a graph run without open notes and writes the short report when it
// is green. When it is not, or its commands cannot be read from the plan, fin says so to the finishing session.
func (r *runner) finishAlone(n int, before []string, report string, fin *brief.Finishing) (green bool, stop *sessionStop) {
	commands, ok := brief.FullCheck(r.src, r.plan, r.work)
	if !ok {
		r.say("the plan does not name its full check set in a way wavego can run, so a finishing session runs it")
		return false, nil
	}
	var checks []string
	for _, c := range commands {
		start := r.d.Clock.Now()
		ok, log, stop := r.checkCheckout(r.run.BatchDir(n), c, before)
		if stop != nil {
			return false, stop
		}
		if !ok {
			fin.FailedCheck, fin.FailedLog = c, log
			return false, nil
		}
		checks = append(checks, fmt.Sprintf("- `%s`: passed in %s, log `%s`", c, r.d.Clock.Since(start).Round(1e9), log))
	}
	if err := os.WriteFile(report, []byte(r.shortReport(checks)), 0o644); err != nil {
		return false, &sessionStop{stage: core.StageReport, why: err.Error()}
	}
	return true, nil
}

// shortReport is the batch report of a graph run that needed no finishing session.
func (r *runner) shortReport(checks []string) string {
	st := r.state()
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: every package is merged\n\nSTATUS: done\n\nwavego wrote this report: no integration note was open "+
		"and the full check passed, so no finishing session started.\n\n## Packages\n\n", r.title())
	for _, id := range r.batches[0] {
		fmt.Fprintf(&b, "- %s: %s\n", id, r.commitOf(id))
	}
	b.WriteString("\n## Checks\n\n" + strings.Join(checks, "\n") + "\n")
	if bt := st.Batch(1); bt != nil && len(bt.Joins) > 0 {
		b.WriteString("\n## Join sessions\n\n")
		for _, j := range bt.Joins {
			fmt.Fprintf(&b, "- join %d (%s): %s, report `%s`\n", j.K, joinWhy(j.Why), j.Status,
				filepath.Join(core.JoinDir(r.run.Dir(), j.K), "report.md"))
		}
	}
	return b.String()
}
