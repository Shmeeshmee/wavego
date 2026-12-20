package sched

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/pr"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// integrate runs batch n's integration session in the run checkout and checks it there (SPEC §5.4, v2.11 SPEC
// R4). before are the untracked files of the run checkout when the batch started. The main checkout is not
// looked at unless it is the run checkout.
func (r *runner) integrate(n int, before []string) (ok, interrupted bool, reason string) {
	if r.isDraining() {
		return false, true, fmt.Sprintf("drained before the integration of batch %d", n)
	}
	pkg := core.IntegrationPkg(n)
	span := newSpan()
	ev := r.scoped(n, pkg, span)
	repo := r.workRepo()
	fail := func(stage, why string, intr bool) (bool, bool, string) {
		head, _ := repo.Head(r.feature)
		ev(core.EvIntegrationFinished, core.IntegrationFinishedData{OK: false, Stage: stage, Reason: why, Head: head})
		r.say("batch %d: integration failed (%s)", n, why)
		return false, intr, fmt.Sprintf("the integration of batch %d failed: %s", n, why)
	}

	dir := r.run.BatchDir(n)
	pre, err := repo.Head(r.feature)
	if err != nil {
		return fail(core.StageIntegration, err.Error(), false)
	}
	if err := os.WriteFile(filepath.Join(dir, "pre-head"), []byte(pre+"\n"), 0o644); err != nil {
		return fail(core.StageIntegration, "cannot write pre-head: "+err.Error(), false)
	}
	ev(core.EvIntegrationStarted, core.IntegrationStartedData{PreHead: pre})

	ids := r.batches[n-1]
	reports := map[core.PackageID]string{}
	digests := map[core.PackageID]string{}
	for _, id := range ids {
		reports[id] = filepath.Join(r.run.PkgDir(id), "report.md")
		if b, err := os.ReadFile(reports[id]); err == nil {
			digests[id] = brief.Digest(string(b))
		}
	}
	report := filepath.Join(dir, "report.md")
	if _, err := os.Stat(report); err == nil {
		_ = os.Rename(report, filepath.Join(dir, "report.previous.md"))
	}
	prompt, err := integrationBrief(brief.IntegrationInput{Plan: r.plan, Batch: n, Packages: ids, RepoRoot: r.root,
		RunDir: r.run.Dir(), ReportsDir: filepath.Join(r.run.Dir(), "packages"), ReportPath: report, Reports: reports,
		Digests: digests, Source: r.src, PlanDir: r.briefPlanDir(r.run.Dir()), NoProgress: r.stored(),
		NoteFromOwner: r.resumeNote()})
	if err == nil {
		prompt = brief.WithCheckout(prompt, r.work)
		err = os.WriteFile(filepath.Join(dir, "prompt.md"), []byte(prompt), 0o644)
	}
	if err != nil {
		return fail(core.StageIntegration, err.Error(), false)
	}

	lease, est, admitted, why := r.acquire(ev, pkg, core.KindIntegration, r.integrationServices(), nil, budget.Budget{})
	if !admitted {
		if why == "" {
			return fail(core.StageQueue, "drained while queued", true)
		}
		return fail(core.StageQueue, why, false)
	}
	spec := core.SessionSpec{
		Kind: core.KindIntegration, Name: fmt.Sprintf("wavego-%s-batch-%d", r.plan.Prefix, n), Dir: r.work,
		Prompt: prompt, Settings: r.integrationSettings(), SessionID: newUUID(),
		AddDirs: []string{r.run.Dir()}, StrictMCP: r.strictMCP(),
		Env: append([]string{"WAVEGO_RUN_ID=" + r.id, "WAVEGO_PKG=" + string(pkg), "WAVEGO_PKG_DIR=" + dir,
			"WAVEGO_REPORT=" + report, "WAVEGO_PLAN_DIR=" + r.planCopy()}, session.CheckMemEnv(r.plan.CheckMem)...),
		StreamPath: filepath.Join(dir, "stream.jsonl"), StderrPath: filepath.Join(dir, "stderr.log"),
		Timeout: r.timeout(), IdleTimeout: r.idleTimeout(), Scope: scopeName(r.id, "batch-"+strconv.Itoa(n)),
	}
	// The integration session has a lease, a cap, a scope and memory samples like a package's (v1.2 SPEC F3).
	if r.mem().Cap {
		spec.MemMax = session.CapFor(est)
	}
	r.say("batch %d: integration started", n)
	end := r.runSession(sessionRun{n: n, pkg: pkg, span: span, spec: spec, lease: lease, est: est, dir: dir,
		briefBytes: len(prompt)})
	r.copyChecks(dir, n, pkg, span)
	// Rate limits and pressure stops resume the integration session as they resume a package's.
	for {
		var note, after string
		switch {
		case limitedEnd(end):
			r.pause(n, pkg, end.res.ResetsAt)
			if r.rateLimited(n, pkg) > 1 {
				return fail(core.StageRateLimit, "rate limited again after resuming", false)
			}
			if !r.waitPause() {
				return fail(core.StageQueue, "drained while the queue was paused for a rate limit", true)
			}
			note, after = RateLimitNote, "the rate limit"
		case pressureEnd(end):
			if k := r.pressured(n, pkg); k > core.MaxPressureRequeues {
				return fail(core.StageOOM, fmt.Sprintf("stopped by the memory pressure guard %d times", k), false)
			}
			note, after = PressureNote, "a pressure stop"
		}
		if note == "" {
			break
		}
		lease, est, admitted, why = r.acquire(ev, pkg, core.KindIntegration, r.integrationServices(), nil, budget.Budget{})
		if !admitted {
			if why == "" {
				return fail(core.StageQueue, "drained while queued", true)
			}
			return fail(core.StageQueue, why, false)
		}
		spec = resumeSpec(spec, sessionIDOf(end.res, spec), note)
		if r.mem().Cap {
			spec.MemMax = session.CapFor(est)
		}
		r.say("batch %d: integration resumed after %s (session %s)", n, after, spec.ResumeID)
		end = r.runSession(sessionRun{n: n, pkg: pkg, span: span, spec: spec, lease: lease, est: est, dir: dir,
			briefBytes: len(prompt)})
		r.copyChecks(dir, n, pkg, span)
	}
	text := ""
	if b, err := os.ReadFile(report); err == nil {
		text = string(b)
	} else if strings.TrimSpace(end.res.FinalText) != "" {
		text = end.res.FinalText
		_ = os.WriteFile(report, []byte(text), 0o644)
	}
	if verdict, stage, why := sessionFailure(end); verdict != "" {
		if stage == core.StageSession {
			stage = core.StageIntegration
		}
		return fail(stage, why, verdict == core.VerdictInterrupted)
	}
	if brief.Status(text) != "done" {
		return fail(core.StageReport, "the batch report has no STATUS: done line", false)
	}
	branch, err := repo.Branch()
	if err != nil {
		return fail(core.StageVerify, err.Error(), false)
	}
	if branch != r.feature {
		return fail(core.StageVerify, fmt.Sprintf("the run checkout %s is on %q, not %s", r.work, branch, r.feature), false)
	}
	tracked, untracked, err := repo.Dirty("")
	if err != nil {
		return fail(core.StageVerify, err.Error(), false)
	}
	had := map[string]bool{}
	for _, f := range before {
		had[f] = true
	}
	dirty := append([]string{}, tracked...)
	for _, f := range untracked {
		if !had[f] {
			dirty = append(dirty, f)
		}
	}
	if len(dirty) > 0 {
		return fail(core.StageVerify, "the run checkout "+r.work+" is not clean after the integration: "+short(dirty), false)
	}
	if repo.MergeInProgress() {
		return fail(core.StageVerify, "a merge is still in progress in the run checkout "+r.work, false)
	}
	head, _ := repo.Head(r.feature)
	ev(core.EvIntegrationFinished, core.IntegrationFinishedData{OK: true, Head: head})
	r.say("batch %d: integrated, %s is at %s", n, r.feature, head)
	return true, false, ""
}

// integrationSettings are the plan's integrate-model and -effort, then its defaults, then the config's.
func (r *runner) integrationSettings() core.Settings {
	s := r.plan.Integrate
	if s.Model == "" {
		s.Model = r.plan.Defaults.Model
	}
	if s.Effort == "" {
		s.Effort = r.plan.Defaults.Effort
	}
	if s.Model == "" {
		s.Model = r.d.Cfg.Run.Model
	}
	if s.Effort == "" {
		s.Effort = r.d.Cfg.Run.Effort
	}
	return s
}

// pushing reports whether this run pushes: a remote exists and --no-push was not given.
func (r *runner) pushing() bool { return !r.o.NoPush && r.d.Repo.HasRemote() }

// publishBatch pushes the feature branch after batch n's integration and, in batch mode, opens its PR.
func (r *runner) publishBatch(n int) {
	if !r.pushing() {
		return
	}
	head, _ := r.d.Repo.Head(r.feature)
	if err := r.d.Repo.Push(r.feature); err != nil {
		r.warn(n, "", fmt.Sprintf("push of %s failed: %v", r.feature, err))
		return
	}
	r.emitData(core.EvPushDone, n, "", core.PushDoneData{Branch: r.feature, Head: head})
	if r.pr != core.PRBatch {
		return
	}
	branch := batchBranch(r.plan.Prefix, n)
	if err := r.d.Repo.SetBranch(branch, head); err != nil {
		r.warn(n, "", err.Error())
		return
	}
	if err := r.d.Repo.Push(branch); err != nil {
		r.warn(n, "", fmt.Sprintf("push of %s failed: %v", branch, err))
		return
	}
	base := r.plan.Base
	if n > 1 {
		base = batchBranch(r.plan.Prefix, n-1)
	}
	r.openPR(n, core.PRBatch, branch, base, fmt.Sprintf("%s (batch %d)", r.title(), n))
}

// openPlanPR opens the one PR of plan mode after the last batch.
func (r *runner) openPlanPR() {
	if !r.pushing() {
		return
	}
	r.openPR(0, core.PRPlan, r.feature, r.plan.Base, r.title())
}

func (r *runner) title() string {
	if r.plan.Title != "" {
		return r.plan.Title
	}
	return r.plan.Prefix
}

func batchBranch(prefix string, n int) string { return fmt.Sprintf("pr/%s/batch-%d", prefix, n) }

func (r *runner) openPR(n int, mode core.PRMode, head, base, title string) {
	issue, summary, err := plan.Issue(r.src)
	if err != nil {
		r.warn(n, "", fmt.Sprintf("reading the plan's issue failed, so the pull request closes none: %v", err))
		issue, summary = 0, ""
	}
	req := pr.ForIssue(core.PRRequest{Head: head, Base: base, Title: title, Body: r.prBody()}, issue, summary)
	if issue == 0 && err == nil {
		// A Jira ticket's plan (v2.15 SPEC J4); a plan never has both lines.
		if key, url, summary, err := plan.Jira(r.src); err != nil {
			r.warn(n, "", fmt.Sprintf("reading the plan's Jira issue failed, so the pull request names none: %v", err))
		} else {
			req = pr.ForJira(req, key, url, summary)
		}
	}
	res, err := r.d.Publisher.Open(req)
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
