package sched

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/pr"
	"github.com/Shmeeshmee/wavego/internal/prsize"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// integrate runs batch n's integration session in the run checkout and checks it there (SPEC §5.4, v2.11 SPEC
// R4). before are the untracked files of the run checkout when the batch started. The main checkout is not
// looked at unless it is the run checkout.
func (r *runner) integrate(n int, before []string) (ok, interrupted bool, reason string) {
	return r.integrateWith(n, before, nil)
}

// integrateWith is integrate, or with fin the end of a graph run (v2.33 SPEC G3): the packages are merged already,
// and no session starts when fin has no notes and the full check is green.
func (r *runner) integrateWith(n int, before []string, fin *brief.Finishing) (ok, interrupted bool, reason string) {
	if r.isDraining() {
		if fin != nil {
			return false, true, "drained when every package was merged; the finishing session did not start"
		}
		return false, true, fmt.Sprintf("drained before the integration of batch %d", n)
	}
	line, what, whole := fmt.Sprintf("batch %d: integration", n), "the integration", fmt.Sprintf("the integration of batch %d", n)
	end := fmt.Sprintf("batch %d: integrated", n)
	if fin != nil {
		line, what, whole, end = "the finishing session", "the finishing session", "the end of the run", "finished"
	}
	pkg := core.IntegrationPkg(n)
	span := newSpan()
	ev := r.scoped(n, pkg, span)
	repo := r.workRepo()
	fail := func(stage, why string, intr bool) (bool, bool, string) {
		head, _ := repo.Head(r.feature)
		ev(core.EvIntegrationFinished, core.IntegrationFinishedData{OK: false, Stage: stage, Reason: why, Head: head})
		r.say("%s failed (%s)", line, why)
		return false, intr, fmt.Sprintf("%s failed: %s", whole, why)
	}
	done := func() (bool, bool, string) {
		head, _ := repo.Head(r.feature)
		ev(core.EvIntegrationFinished, core.IntegrationFinishedData{OK: true, Head: head})
		r.say("%s, %s is at %s", end, r.feature, head)
		return true, false, ""
	}

	dir := r.run.BatchDir(n)
	pre, err := repo.Head(r.feature)
	if err != nil {
		return fail(core.StageIntegration, err.Error(), false)
	}
	if fin != nil {
		pre, err = r.graphPreHead() // the commit before the first merge, not before this session
	} else {
		err = os.WriteFile(filepath.Join(dir, preHeadFile), []byte(pre+"\n"), 0o644)
	}
	if err != nil {
		return fail(core.StageIntegration, "cannot write pre-head: "+err.Error(), false)
	}
	ev(core.EvIntegrationStarted, core.IntegrationStartedData{PreHead: pre})

	report := filepath.Join(dir, "report.md")
	if _, err := os.Stat(report); err == nil {
		_ = os.Rename(report, filepath.Join(dir, "report.previous.md"))
	}
	if fin != nil && len(fin.Notes) == 0 {
		green, stop := r.finishAlone(n, before, report, fin)
		if stop != nil {
			return fail(stop.stage, stop.why, stop.interrupted)
		}
		if green {
			return done()
		}
	}
	ids := r.batches[n-1]
	reports := map[core.PackageID]string{}
	digests := map[core.PackageID]string{}
	for _, id := range ids {
		reports[id] = filepath.Join(r.run.PkgDir(id), "report.md")
		if b, err := os.ReadFile(reports[id]); err == nil {
			digests[id] = brief.Digest(string(b))
		}
	}
	prompt, err := integrationBrief(brief.IntegrationInput{Plan: r.plan, Batch: n, Packages: ids, RepoRoot: r.root,
		RunDir: r.run.Dir(), ReportsDir: filepath.Join(r.run.Dir(), "packages"), ReportPath: report, Reports: reports,
		Digests: digests, Source: r.src, PlanDir: r.briefPlanDir(r.run.Dir()), NoProgress: r.stored(),
		NoteFromOwner: r.resumeNote(), Finish: fin, SessionContainers: r.cfg().Containers.Mode == modeSession, Shared: r.sharedNow()})
	if err != nil {
		return fail(core.StageIntegration, err.Error(), false)
	}
	stop := r.inCheckout(checkoutSession{n: n, pkg: pkg, span: span, ev: ev, dir: dir, report: report,
		prompt: brief.WithCheckout(prompt, r.work), before: before, name: fmt.Sprintf("batch-%d", n),
		line: line, what: what, reportName: "the batch report"})
	if stop != nil {
		return fail(stop.stage, stop.why, stop.interrupted)
	}
	return done()
}

// preHeadFile, in a batch's folder, has the commit a rollback of the batch goes back to.
const preHeadFile = "pre-head"

// checkoutSession is a session wavego starts in the run checkout: a batch's integration or a graph run's join.
type checkoutSession struct {
	n                int
	pkg              core.PackageID
	span             string
	ev               evFn
	dir              string // its folder: prompt, stream, samples and checks
	report, prompt   string
	before           []string // the untracked files the run checkout had
	name             string   // in the session's name and its scope: "batch-2"
	line             string   // at the start of its lines: "batch 2: integration"
	what, reportName string   // in a reason: "the integration", "the batch report"
}

// sessionStop is why a session in the run checkout, or the check beside it, did not end well.
type sessionStop struct {
	stage, why  string
	interrupted bool
}

// inCheckout runs s: it waits for its lease, resumes it after a rate limit or a pressure stop as a package's, and
// checks its report and the state it left the run checkout in; nil: all is well.
func (r *runner) inCheckout(s checkoutSession) *sessionStop {
	fail := func(stage, why string, intr bool) *sessionStop { return &sessionStop{stage, why, intr} }
	if err := os.WriteFile(filepath.Join(s.dir, "prompt.md"), []byte(s.prompt), 0o644); err != nil {
		return fail(core.StageIntegration, err.Error(), false)
	}
	lease, est, admitted, why := r.acquire(s.ev, s.pkg, core.KindIntegration, r.integrationServices(), nil, budget.Budget{})
	if !admitted {
		if why == "" {
			return fail(core.StageQueue, "drained while queued", true)
		}
		return fail(core.StageQueue, why, false)
	}
	defer r.endStacks(s.pkg, s.span, nil)
	defer func() { r.dropShared(s.n, s.pkg, s.dir, r.work) }()
	set := r.integrationSettings()
	spec := core.SessionSpec{
		Kind: core.KindIntegration, Name: "wavego-" + r.plan.Prefix + "-" + s.name, Dir: r.work,
		Prompt: s.prompt, Settings: set.Settings, ModelFrom: set.ModelFrom, EffortFrom: set.EffortFrom, SessionID: newUUID(),
		AddDirs: []string{r.run.Dir()}, StrictMCP: r.strictMCP(),
		Env: slices.Concat([]string{"WAVEGO_RUN_ID=" + r.id, "WAVEGO_PKG=" + string(s.pkg), "WAVEGO_PKG_DIR=" + s.dir,
			"WAVEGO_REPORT=" + s.report, "WAVEGO_PLAN_DIR=" + r.planCopy()}, r.stackEnv(r.integrationServices()),
			session.CheckMemEnv(r.plan.CheckMem)),
		StreamPath: filepath.Join(s.dir, "stream.jsonl"), StderrPath: filepath.Join(s.dir, "stderr.log"),
		Timeout: r.timeout(), IdleTimeout: r.idleTimeout(), Scope: scopeName(r.id, s.name),
	}
	// The session has a lease, a cap, a scope and memory samples like a package's (v1.2 SPEC F3).
	if r.mem().Cap {
		spec.MemMax = session.CapFor(est)
	}
	r.say("%s started", s.line)
	run := func() sessionEnd {
		end := r.runSession(sessionRun{n: s.n, pkg: s.pkg, span: s.span, spec: spec, lease: lease, est: est, dir: s.dir,
			briefBytes: len(s.prompt)})
		r.copyChecks(s.dir, s.n, s.pkg, s.span)
		return end
	}
	end := run()
	// Rate limits and pressure stops resume the session as they resume a package's.
	for {
		var note, after string
		switch {
		case limitedEnd(end):
			r.pause(s.n, s.pkg, end.res.ResetsAt)
			if r.rateLimited(s.n, s.pkg) > 1 {
				return fail(core.StageRateLimit, "rate limited again after resuming", false)
			}
			if !r.waitPause() {
				return fail(core.StageQueue, "drained while the queue was paused for a rate limit", true)
			}
			note, after = RateLimitNote, "the rate limit"
		case pressureEnd(end):
			if k := r.pressured(s.n, s.pkg); k > core.MaxPressureRequeues {
				return fail(core.StageOOM, fmt.Sprintf("stopped by the memory pressure guard %d times", k), false)
			}
			note, after = PressureNote, "a pressure stop"
		}
		if note == "" {
			break
		}
		lease, est, admitted, why = r.acquire(s.ev, s.pkg, core.KindIntegration, r.integrationServices(), nil, budget.Budget{})
		if !admitted {
			if why == "" {
				return fail(core.StageQueue, "drained while queued", true)
			}
			return fail(core.StageQueue, why, false)
		}
		spec = r.keepModel(resumeSpec(spec, sessionIDOf(end.res, spec), note), s.n, s.pkg)
		if r.mem().Cap {
			spec.MemMax = session.CapFor(est)
		}
		r.say("%s resumed after %s (session %s)", s.line, after, spec.ResumeID)
		end = run()
	}
	text := ""
	if b, err := os.ReadFile(s.report); err == nil {
		text = string(b)
	} else if strings.TrimSpace(end.res.FinalText) != "" {
		text = end.res.FinalText
		_ = os.WriteFile(s.report, []byte(text), 0o644)
	}
	if verdict, stage, why := sessionFailure(end); verdict != "" {
		if stage == core.StageSession {
			stage = core.StageIntegration
		}
		return fail(stage, why, verdict == core.VerdictInterrupted)
	}
	if brief.Status(text) != "done" {
		why := brief.StoppedFor(text)
		if why == "" {
			why = s.reportName + " has no STATUS: done line"
		}
		return fail(core.StageReport, why, false)
	}
	if why := r.checkoutProblem(s.before, s.what); why != "" {
		return fail(core.StageVerify, why, false)
	}
	return nil
}

// checkoutProblem says what is wrong with the run checkout after what: another branch, files that are not
// committed (the untracked ones of before are not counted) or a merge in progress; "" when it is as it must be.
func (r *runner) checkoutProblem(before []string, what string) string {
	repo := r.workRepo()
	branch, err := repo.Branch()
	if err != nil {
		return err.Error()
	}
	if branch != r.feature {
		return fmt.Sprintf("the run checkout %s is on %q, not %s", r.work, branch, r.feature)
	}
	tracked, untracked, err := repo.Dirty("")
	if err != nil {
		return err.Error()
	}
	if dirty := append(append([]string{}, tracked...), added(before, untracked)...); len(dirty) > 0 {
		return "the run checkout " + r.work + " is not clean after " + what + ": " + short(dirty)
	}
	if repo.MergeInProgress() {
		return "a merge is still in progress in the run checkout " + r.work
	}
	return ""
}

// integrationSettings are the plan's integrate-model and -effort, then its defaults, then the project's and the
// machine's settings, each with where it came from.
func (r *runner) integrationSettings() core.Sourced {
	return r.plan.ResolveIntegration(r.below(config.UseIntegration))
}

// pushing reports whether this run pushes: a remote exists and --no-push was not given.
func (r *runner) pushing() bool { return !r.o.NoPush && r.d.Repo.HasRemote() }

// publishBatch pushes the feature branch after batch n's integration and, in batch mode, opens its PR. After a
// push that failed it opens none and returns why the run stops; a resume publishes the batch again (v2.32 SPEC S7).
func (r *runner) publishBatch(n int) (stop string) {
	if !r.pushing() {
		return ""
	}
	head, _ := r.d.Repo.Head(r.feature)
	if err := r.d.Repo.Push(r.feature); err != nil {
		return r.pushFailed(n, r.feature, err)
	}
	r.emitData(core.EvPushDone, n, "", core.PushDoneData{Branch: r.feature, Head: head})
	if r.pr != core.PRBatch {
		r.published(n)
		return ""
	}
	branch := batchBranch(r.plan.Prefix, n)
	if err := r.d.Repo.SetBranch(branch, head); err != nil {
		r.warn(n, "", err.Error())
		return ""
	}
	if err := r.d.Repo.Push(branch); err != nil {
		return r.pushFailed(n, branch, err)
	}
	r.published(n)
	base := r.plan.Base
	if n > 1 {
		base = batchBranch(r.plan.Prefix, n-1)
	}
	r.openPR(n, core.PRBatch, branch, base, fmt.Sprintf("%s (batch %d)", r.title(), n))
	return ""
}

// unpushedFile, in a batch's folder, marks a batch whose push failed: a resume publishes it first.
const unpushedFile = "unpushed"

// pushFailed marks batch n as not pushed and returns the reason the run stops with: what failed and what to do.
func (r *runner) pushFailed(n int, branch string, err error) string {
	why := strings.Join(strings.Fields(err.Error()), " ") // git's message has several lines
	if werr := os.WriteFile(filepath.Join(r.run.BatchDir(n), unpushedFile), []byte(why+"\n"), 0o644); werr != nil {
		r.warn(n, "", fmt.Sprintf("marking batch %d as not pushed failed: %v; push %s by hand before the resume", n, werr, branch))
	}
	none := ""
	if r.pr != core.PRNone {
		none = ", so no pull request was opened or updated"
	}
	return fmt.Sprintf("the push of %s failed%s: %s; fix the cause, then resume the run: it pushes again", branch, none, why)
}

// published takes the mark of a failed push off batch n.
func (r *runner) published(n int) {
	if err := os.Remove(filepath.Join(r.run.BatchDir(n), unpushedFile)); err != nil && !os.IsNotExist(err) {
		r.log.Warn("remove the mark of a failed push failed", "batch", n, "err", err)
	}
}

// publishLeft publishes, in a resumed run, the batches before first whose push failed, and returns why the run
// stops when one fails again. The last batch is left to complete, which publishes it anyway.
func (r *runner) publishLeft(first int) (stop string) {
	for n := 1; n < first && n < len(r.batches); n++ {
		if _, err := os.Stat(filepath.Join(r.run.BatchDir(n), unpushedFile)); err != nil {
			continue
		}
		if stop := r.publishBatch(n); stop != "" {
			return stop
		}
	}
	return ""
}

// openPlanPR opens the one PR of plan mode after the last batch.
func (r *runner) openPlanPR() {
	if !r.pushing() {
		return
	}
	if max := r.d.Cfg.PR.MaxLines; max > 0 && r.openParts(max) {
		return
	}
	r.openPR(0, core.PRPlan, r.feature, r.plan.Base, r.title())
}

func partBranch(prefix string, k int) string { return fmt.Sprintf("pr/%s/part-%d", prefix, k) }

// openParts splits a plan-mode run whose real-code lines over the base are above max into stacked pull
// requests (v2.22 SPEC S1): it counts each batch, groups them with prsize.Split, pushes pr/<prefix>/part-<k>
// at each group's last commit, opens the parts in order, then edits the earlier bodies with the later links.
// It returns false when the run stays one pull request: under the limit, a single part, or a count or push
// that failed (with a warning).
func (r *runner) openParts(max int) bool {
	head, err := r.d.Repo.Head(r.feature)
	if err != nil {
		r.warn(0, "", fmt.Sprintf("reading the head of %s failed, so the pull request is not split: %v", r.feature, err))
		return false
	}
	total, err := r.realLines(r.plan.Base, head)
	if err != nil {
		r.warn(0, "", fmt.Sprintf("counting the lines of real code failed, so the pull request is not split: %v", err))
		return false
	}
	if total <= max {
		return false
	}
	st := r.state()
	var batches []prsize.Batch
	prev := r.plan.Base
	for i, bt := range st.Batches {
		commit := bt.Head
		if i == len(st.Batches)-1 {
			// The last part ends at the branch's head, so the commit that removes the plan folder goes with it.
			commit = head
		}
		if commit == "" {
			r.warn(0, "", fmt.Sprintf("batch %d has no integration commit, so the pull request is not split", bt.N))
			return false
		}
		lines, err := r.realLines(prev, commit)
		if err != nil {
			r.warn(0, "", fmt.Sprintf("counting the lines of batch %d failed, so the pull request is not split: %v", bt.N, err))
			return false
		}
		var pkgs []string
		for _, p := range bt.Packages {
			pkgs = append(pkgs, string(p.ID))
		}
		batches = append(batches, prsize.Batch{N: bt.N, Commit: commit, Lines: lines, Packages: pkgs})
		prev = commit
	}
	parts := prsize.Split(batches, max)
	if len(parts) < 2 {
		return false
	}
	n := len(parts)
	branches := make([]string, n)
	for k, part := range parts {
		branches[k] = partBranch(r.plan.Prefix, k+1)
		commit := part.Batches[len(part.Batches)-1].Commit
		if err := r.d.Repo.SetBranch(branches[k], commit); err != nil {
			r.warn(0, "", fmt.Sprintf("%v; the run opens one pull request", err))
			return false
		}
		if err := r.d.Repo.Push(branches[k]); err != nil {
			r.warn(0, "", fmt.Sprintf("push of %s failed: %v; the run opens one pull request", branches[k], err))
			return false
		}
	}
	body := r.prBody()
	urls := make([]string, n)
	req := func(k int) core.PRRequest {
		base := r.plan.Base
		if k > 0 {
			base = branches[k-1]
		}
		q := core.PRRequest{Head: branches[k], Base: base, Title: fmt.Sprintf("%s (part %d of %d)", r.title(), k+1, n),
			Body: partBody(k, parts, urls, base, max) + "\n" + body}
		if k == n-1 { // opened once, never edited
			// Only the last part closes the plan's issue (or names its Jira issue).
			q = r.forTicket(0, q)
		}
		return q
	}
	opened := 0
	for k := range parts {
		q := req(k)
		res, err := r.d.Publisher.Open(q)
		r.publisherWarnings(0)
		if err != nil {
			r.warn(0, "", fmt.Sprintf("opening the pull request %s -> %s failed: %v; the later parts are not opened", q.Head, q.Base, err))
			break
		}
		urls[k] = res.URL
		opened++
		r.emitData(core.EvPROpened, 0, "", core.PROpenedData{Mode: core.PRPlan, URL: res.URL, Base: q.Base, Head: q.Head,
			Updated: res.Updated, Copilot: res.Copilot})
		r.say("pull request %s (%s -> %s, part %d of %d)", res.URL, q.Head, q.Base, k+1, n)
		if res.Copilot == "failed" {
			r.warn(0, "", fmt.Sprintf("the Copilot review request on %s failed; request it by hand", res.URL))
		}
	}
	// Each earlier part learns the link of the part after it.
	for k := 0; k < opened-1; k++ {
		_, err := r.d.Publisher.Open(req(k))
		r.publisherWarnings(0)
		if err != nil {
			r.warn(0, "", fmt.Sprintf("adding the next part's link to %s failed: %v", urls[k], err))
		}
	}
	return true
}

// forTicket returns req as the pull request of the plan's ticket: closing its GitHub issue, or naming its
// Jira issue.
func (r *runner) forTicket(n int, req core.PRRequest) core.PRRequest {
	// At the end of a run the plan folder is already removed from the branch; its archive holds the same files.
	src := r.src
	if r.planArchive != "" {
		src = plan.Dir(r.planArchive)
	}
	issue, summary, err := plan.Issue(src)
	if err != nil {
		r.warn(n, "", fmt.Sprintf("reading the plan's issue failed, so the pull request closes none: %v", err))
		issue, summary = 0, ""
	}
	req = pr.ForIssue(req, issue, summary)
	if issue == 0 && err == nil {
		// A Jira ticket's plan (v2.15 SPEC J4); a plan never has both lines.
		if key, url, summary, err := plan.Jira(src); err != nil {
			r.warn(n, "", fmt.Sprintf("reading the plan's Jira issue failed, so the pull request names none: %v", err))
		} else {
			req = pr.ForJira(req, key, url, summary)
		}
	}
	return req
}

// partBody is the head of part k's body: its place in the stack with the links that exist, its batches and
// packages, and its lines of real code.
func partBody(k int, parts []prsize.Part, urls []string, base string, max int) string {
	n := len(parts)
	var b strings.Builder
	fmt.Fprintf(&b, "Part %d of %d of a stack of pull requests; merge them in order.\n\n", k+1, n)
	if k == 0 {
		fmt.Fprintf(&b, "- Before: none; this part goes into `%s`\n", base)
	} else {
		fmt.Fprintf(&b, "- Before: part %d, %s\n", k, orText(urls[k-1], "`"+base+"`"))
	}
	if k == n-1 {
		b.WriteString("- After: none; this is the last part\n")
	} else {
		fmt.Fprintf(&b, "- After: part %d, %s\n", k+2, orText(urls[k+1], "not opened yet"))
	}
	var ns, pkgs []string
	for _, bt := range parts[k].Batches {
		ns = append(ns, strconv.Itoa(bt.N))
		pkgs = append(pkgs, bt.Packages...)
	}
	word := "Batch"
	if len(ns) > 1 {
		word = "Batches"
	}
	fmt.Fprintf(&b, "\n%s %s: packages %s.\n\n", word, strings.Join(ns, ", "), strings.Join(pkgs, ", "))
	if parts[k].Over {
		fmt.Fprintf(&b, "Real code: %s lines: one batch over the limit of %s stays whole\n", thousands(parts[k].Lines), thousands(max))
	} else {
		fmt.Fprintf(&b, "Real code: %s of %s lines\n", thousands(parts[k].Lines), thousands(max))
	}
	return b.String()
}

func orText(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}

// thousands writes n with a comma every three digits: 1,240.
func thousands(n int) string {
	s := strconv.Itoa(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

// realLines counts the lines of real code (not matching pr.auto_viewed) changed from the merge base of from
// and to, to to.
func (r *runner) realLines(from, to string) (int, error) {
	out, stderr, code, err := r.d.Runner.Run(context.Background(), r.root, "git", "diff", "--numstat", from+"..."+to)
	if err != nil {
		return 0, err
	}
	if code != 0 {
		return 0, fmt.Errorf("git diff --numstat %s...%s: exit %d: %s", from, to, code, strings.TrimSpace(stderr))
	}
	real, _ := prsize.RealLines(out, r.d.Cfg.PR.AutoViewed)
	return real, nil
}

func (r *runner) title() string {
	if r.plan.Title != "" {
		return r.plan.Title
	}
	return r.plan.Prefix
}

// publisherWarnings hands the publisher's kept warnings (marks that failed, v2.22 SPEC V1) to the run's report.
func (r *runner) publisherWarnings(n int) {
	if w, ok := r.d.Publisher.(pr.Warner); ok {
		for _, t := range w.Warnings() {
			r.warn(n, "", t)
		}
	}
}

func batchBranch(prefix string, n int) string { return fmt.Sprintf("pr/%s/batch-%d", prefix, n) }

func (r *runner) openPR(n int, mode core.PRMode, head, base, title string) {
	req := r.forTicket(n, core.PRRequest{Head: head, Base: base, Title: title, Body: r.prBody()})
	res, err := r.d.Publisher.Open(req)
	r.publisherWarnings(n)
	if err != nil {
		r.warn(n, "", fmt.Sprintf("opening the pull request %s -> %s failed: %v", head, base, err))
		return
	}
	r.emitData(core.EvPROpened, n, "", core.PROpenedData{Mode: mode, URL: res.URL, Base: base, Head: head,
		Updated: res.Updated, Copilot: res.Copilot})
	r.say("pull request %s (%s -> %s)", res.URL, head, base)
	if res.Copilot == "failed" {
		r.warn(n, "", fmt.Sprintf("the Copilot review request on %s failed; request it by hand", res.URL))
	}
}

// prBody is the plan title, the package table, the integration reports' "Next run" lists and the plan's
// ticket keys once.
func (r *runner) prBody() string {
	st := r.state()
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\nRun `%s` of `%s`.\n\n| Batch | Package | Result | Commit | Model | Effort |\n|---|---|---|---|---|---|\n",
		r.title(), r.id, r.plan.Dir)
	for _, bt := range st.Batches {
		for _, p := range bt.Packages {
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n", bt.N, p.ID, p.Status, p.Commit, p.Session.Model, p.Session.Effort)
		}
	}
	for _, bt := range st.Batches {
		data, err := os.ReadFile(filepath.Join(r.run.Dir(), "batches", strconv.Itoa(bt.N), "report.md"))
		if err != nil {
			continue
		}
		if next := section(string(data), "Next run"); next != "" {
			fmt.Fprintf(&b, "\n### Next run (batch %d)\n\n%s\n", bt.N, next)
		}
	}
	var keys []string
	seen := map[string]bool{}
	for _, p := range r.plan.Packages {
		for _, k := range p.Tickets {
			if !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	if len(keys) > 0 {
		fmt.Fprintf(&b, "\nTickets: %s\n", strings.Join(keys, ", "))
	}
	if r.planCommit != "" {
		fmt.Fprintf(&b, "\nThe plan folder `%s` is removed in %s; its archive is `%s`.\n", r.plan.Dir, r.planCommit, r.planArchive)
	}
	return b.String()
}

// section returns the body under the first Markdown heading whose text starts with name, up to the next
// heading of the same or a higher level.
func section(text, name string) string {
	lines := strings.Split(text, "\n")
	level := 0
	var out []string
	for _, l := range lines {
		t := strings.TrimSpace(l)
		h := len(t) - len(strings.TrimLeft(t, "#"))
		if level == 0 {
			if h > 0 && strings.HasPrefix(strings.TrimSpace(t[h:]), name) {
				level = h
			}
			continue
		}
		if h > 0 && h <= level {
			break
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
