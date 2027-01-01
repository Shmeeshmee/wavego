package deploy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/session"
)

func init() { Fix = fix }

// StageOutside is the stage of a deploy whose fix session found the failure is not in the repository: a
// secret, an expired token, the server down (v2.18 SPEC D4).
const StageOutside = "outside"

// FixTitle is the title of a fix's pull request, with the commit's short sha.
const FixTitle = "Fix the staging deploy of %s"

// FixBranch is the branch of the fix of commit sha: fix/deploy-<short sha>.
func FixBranch(sha string) string { return "fix/deploy-" + brief.ShortSHA(sha) }

// FixWorktree is the worktree of the fix of commit sha: ../<repo>-deploy-<short sha> beside the main checkout.
func FixWorktree(main, repoName, sha string) string {
	return filepath.Join(filepath.Dir(main), repoName+"-deploy-"+brief.ShortSHA(sha))
}

// How a fix waits in the queue and stops a session.
var (
	fixAdmitPoll = 2 * time.Second  // how often a queued lease asks again
	fixTermGrace = 10 * time.Second // SIGTERM to SIGKILL
)

// fixRoundsFile, in the deploy package's folder, keeps how many fix sessions this deploy has run, so that a second
// Fix of the same commit in the same run does not pass deploy.rounds.
const fixRoundsFile = "fix-rounds"

type fixer struct {
	ctx    context.Context
	d      Deps
	clock  core.Clock
	run    core.Run
	pkg    core.PackageID
	dir    string // the package's folder in the run
	main   string // the main checkout
	remote string
	base   string // the default branch
	target config.Target
	wr     forge.WorkflowRun
	sha    string
	short  string
	wt     string
	branch string
	logs   map[string]string
}

// fix runs the fix sessions of a failed workflow run of commit sha, at most deploy.rounds of them, and opens
// the pull request of the first that commits (v2.18 SPEC D4). It never merges: the result is waiting, stage
// pr, with the pull request's link; waiting, stage outside, when a session says the failure is not in the
// repository; failed when no session gave a fix or wavego could not run one.
func fix(ctx context.Context, d Deps, wr forge.WorkflowRun, logs map[string]string, sha string) (string, Result) {
	res := func(verdict, stage, reason string) Result {
		return Result{Verdict: verdict, Stage: stage, Reason: reason, RunURL: wr.URL, Commit: sha}
	}
	if d.Repo == nil || d.Store == nil || d.Launcher == nil || d.Runner == nil || d.Pub == nil || (d.Queue == nil && d.Leaser == nil) {
		return "", res(VerdictFailed, core.StageSession, "the fix of a failed deploy needs a repository, a run store, a queue, "+
			"a launcher, a runner and a publisher; one is missing")
	}
	if strings.TrimSpace(sha) == "" {
		return "", res(VerdictFailed, core.StageSession, "the fix of a failed deploy needs its commit")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	x := &fixer{ctx: ctx, d: d, clock: d.Clock, wr: wr, sha: sha, short: brief.ShortSHA(sha), pkg: core.DeployPkg(sha), logs: logs}
	if x.clock == nil {
		x.clock = core.RealClock{}
	}
	x.main = d.Repo.MainCheckout()
	if x.main == "" {
		x.main = d.Repo.Root()
	}
	t, ok := d.Cfg.Deploy.TargetOf(x.main)
	if !ok {
		t, ok = d.Cfg.Deploy.TargetOf(d.Repo.Root())
	}
	if !ok {
		return "", res(VerdictFailed, core.StageSession, fmt.Sprintf("%s is not in deploy.targets, so there is no workflow to fix", x.main))
	}
	x.target = t
	run, err := x.findRun()
	if err != nil {
		return "", res(VerdictFailed, core.StageSession, err.Error())
	}
	x.run = run
	x.dir = run.PkgDir(x.pkg)

	rounds := d.Cfg.Deploy.Rounds
	used := x.roundsUsed()
	if rounds < 1 || used >= rounds {
		return "", res(VerdictFailed, core.StageSession, fmt.Sprintf("the deploy of %s failed (%s) and its %d fix session(s) of deploy.rounds "+
			"are used; fix it by hand, then run wavego deploy", x.short, fixRunLink(wr), rounds))
	}

	x.remote = x.remoteName()
	x.base = x.defaultBranch()
	x.branch = FixBranch(sha)
	if err := x.worktree(); err != nil {
		return "", res(VerdictFailed, core.StageWorktree, err.Error())
	}

	earlier := ""
	for round := used + 1; round <= rounds; round++ {
		x.saveRounds(round)
		before, err := x.git(x.wt, "rev-parse", "HEAD")
		if err != nil {
			return "", res(VerdictFailed, core.StageWorktree, err.Error())
		}
		report, verdict, stage, reason := x.session(round, logs, earlier)
		if verdict != "" {
			return "", res(verdict, stage, reason)
		}
		rep := brief.ReadDeployReport(report)
		commits, err := x.git(x.wt, "log", "--format=%s", before+"..HEAD")
		if err != nil {
			return "", res(VerdictFailed, core.StageWorktree, err.Error())
		}
		if strings.TrimSpace(commits) != "" {
			url, r := x.publish(rep, strings.Split(commits, "\n"))
			return url, r
		}
		switch {
		case rep.Status == brief.DeployOutside:
			why := fixLine(rep.Outside)
			if why == "" {
				why = "the session gave no reason"
			}
			return "", res(VerdictWaiting, StageOutside, fmt.Sprintf("the deploy of %s failed (%s) for a reason outside the repository: %s",
				x.short, fixRunLink(wr), why))
		case rep.Status == brief.DeployStopped && fixLine(rep.Stop) != "":
			earlier = "it stopped: " + fixLine(rep.Stop)
		case rep.Status == brief.DeployDone:
			earlier = "it said done but made no commit"
		case strings.TrimSpace(report) == "":
			earlier = "it ended without a report and without a commit"
		default:
			earlier = "it ended without a commit"
		}
	}
	return "", res(VerdictFailed, core.StageSession, fmt.Sprintf("the deploy of %s failed (%s) and %d fix session(s) gave no fix; the last: %s. "+
		"Fix it by hand, then run wavego deploy", x.short, fixRunLink(wr), rounds-used, earlier))
}

// findRun is the deploy run this fix belongs to: the repository's active deploy run, else its newest one.
func (x *fixer) findRun() (core.Run, error) {
	for _, root := range []string{x.main, x.d.Repo.Root()} {
		if run, ok, err := x.d.Store.Active(root, core.DeployPrefix); err == nil && ok && run != nil {
			return run, nil
		}
	}
	runs, err := x.d.Store.Runs(core.RunFilter{Repo: x.main, Prefix: core.DeployPrefix, Limit: 1})
	if err == nil && len(runs) > 0 {
		return x.d.Store.OpenRun(runs[0].ID)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot find the deploy run of %s: %v", x.main, err)
	}
	return nil, fmt.Errorf("no deploy run of %s was found to hold the fix session", x.main)
}

// roundsUsed is how many fix sessions this deploy run has run for the commit.
func (x *fixer) roundsUsed() int {
	b, err := os.ReadFile(filepath.Join(x.dir, fixRoundsFile))
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return max(n, 0)
}

func (x *fixer) saveRounds(n int) {
	_ = os.WriteFile(filepath.Join(x.dir, fixRoundsFile), []byte(strconv.Itoa(n)+"\n"), 0o644)
}

// worktree makes ../<repo>-deploy-<short sha> on fix/deploy-<short sha> from the commit, or reuses a clean one.
func (x *fixer) worktree() error {
	path := FixWorktree(x.main, x.d.Repo.Name(), x.sha)
	created := false
	if _, err := os.Lstat(path); err == nil {
		if !x.d.Repo.IsWorktree(path) {
			return fmt.Errorf("%s exists and is not a worktree of %s; move or remove that folder, then run wavego deploy", path, x.main)
		}
		tracked, untracked, err := x.d.Repo.Dirty(path)
		if err != nil {
			return err
		}
		if len(tracked)+len(untracked) > 0 {
			return fmt.Errorf("the worktree %s from an earlier fix has uncommitted changes; commit or remove them, then run wavego deploy", path)
		}
	} else {
		// The merge happened on GitHub; the commit may not be here yet.
		if _, err := x.git(x.main, "cat-file", "-e", x.sha+"^{commit}"); err != nil {
			if _, err := x.git(x.main, "fetch", "--quiet", x.remote, x.base); err != nil {
				return fmt.Errorf("fetch %s from %s to make the fix's worktree: %v", x.base, x.remote, err)
			}
		}
		if _, err := x.git(x.main, "worktree", "prune"); err != nil {
			return err
		}
		args := []string{"worktree", "add", "-b", x.branch, path, x.sha}
		if x.d.Repo.BranchExists(x.branch) {
			args = []string{"worktree", "add", path, x.branch}
		}
		if _, err := x.git(x.main, args...); err != nil {
			return fmt.Errorf("make the fix's worktree %s on %s: %v", path, x.branch, err)
		}
		created = true
	}
	x.wt = path
	x.ev(core.EvPkgWorktree, core.PkgWorktreeData{Path: path, Branch: x.branch, Created: created})
	return nil
}

// session writes the brief of round round, runs the session through the queue as kind deploy and returns its
// report. verdict is set when the session could not run or did not end well.
func (x *fixer) session(round int, logs map[string]string, earlier string) (report, verdict, stage, reason string) {
	d := x.d
	reportPath := filepath.Join(x.dir, "report.md")
	if _, err := os.Stat(reportPath); err == nil {
		_ = os.Rename(reportPath, filepath.Join(x.dir, fmt.Sprintf("report.round%d.md", round-1)))
	}
	briefPath := filepath.Join(x.dir, "brief.md")
	out, err := brief.Deploy(brief.DeployInput{Repo: d.Repo.Name(), Commit: x.sha, Base: x.base,
		Workflow: x.target.Workflow, Environment: x.target.Environment, RunID: x.wr.ID, RunURL: x.wr.URL,
		Logs: logs, Worktree: x.wt, Branch: x.branch, ReportPath: reportPath, BriefPath: briefPath,
		Round: round, Earlier: earlier})
	if err == nil {
		err = os.WriteFile(briefPath, []byte(out.Brief), 0o644)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(x.dir, "prompt.txt"), []byte(out.Prompt), 0o644)
	}
	if err != nil {
		return "", VerdictFailed, core.StageSession, "cannot write the fix session's brief: " + err.Error()
	}
	ch := d.Cfg.ChoiceFor(x.main, config.UseFix)
	spec := core.SessionSpec{
		Kind: core.KindPackage, Name: "wavego-deploy-" + string(x.pkg), Dir: x.wt, Prompt: out.Prompt,
		Settings: core.Settings{Model: ch.Model, Effort: ch.Effort}, ModelFrom: ch.ModelFrom, EffortFrom: ch.EffortFrom,
		AddDirs: []string{x.dir}, StrictMCP: d.Cfg.Run.MCP == "none",
		Env: []string{"WAVEGO_RUN_ID=" + x.run.ID(), "WAVEGO_PKG=" + string(x.pkg), "WAVEGO_PKG_DIR=" + x.dir,
			"WAVEGO_REPORT=" + reportPath},
		StreamPath: filepath.Join(x.dir, "stream.jsonl"), StderrPath: filepath.Join(x.dir, "stderr.log"),
		Timeout: d.Cfg.Run.Timeout, IdleTimeout: d.Cfg.Run.StallTimeout,
		Scope:      fixScope(x.run.ID(), string(x.pkg)),
		RequireCap: d.Cfg.Memory.RequireCap,
		SessionID:  fixUUID(),
	}
	release, est, why := x.acquire()
	if release == nil {
		if why == "" {
			return "", core.VerdictInterrupted, core.StageQueue, "stopped while the fix session waited in the queue"
		}
		return "", VerdictFailed, core.StageQueue, why
	}
	if d.Cfg.Memory.Cap {
		spec.MemMax = session.CapFor(est)
	}
	emit := func(e core.Event) {
		e.Batch, e.Pkg = 1, x.pkg
		if e.Type == core.EvSessionStarted {
			var sd core.SessionStartedData
			if e.Decode(&sd) == nil {
				sd.BriefBytes = out.Bytes
				e.Data = core.NewEvent(e.Type, sd).Data
			}
		}
		_ = x.run.Emit(e)
	}
	s, err := d.Launcher.Start(x.ctx, spec, emit)
	if err != nil {
		release()
		return "", VerdictFailed, core.StageSession, "the fix session did not start: " + err.Error()
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-x.ctx.Done():
			s.Stop(fixTermGrace)
		case <-done:
		}
	}()
	r := s.Wait()
	close(done)
	release()
	if b, err := json.MarshalIndent(r, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(x.dir, "result.json"), b, 0o644)
	}
	switch {
	case x.ctx.Err() != nil:
		return "", core.VerdictInterrupted, core.StageSession, "the fix session was stopped"
	case r.RateLimited:
		when := "when the limit resets"
		if !r.ResetsAt.IsZero() {
			when = "after " + r.ResetsAt.Local().Format("15:04")
		}
		return "", VerdictWaiting, core.StageRateLimit, fmt.Sprintf("the fix session of the deploy of %s hit Claude's rate limit; "+
			"run wavego deploy --commit %s %s", x.short, x.short, when)
	case r.Timeout != "":
		return "", VerdictFailed, core.StageTimeout, "the fix session timed out: " + r.Timeout
	case r.OOM && r.Error == "":
		return "", VerdictFailed, core.StageOOM, "the fix session was killed by the memory cap"
	case r.OOM || r.KillCause == core.KillMachine || r.KillCause == core.KillOomd:
		return "", VerdictFailed, core.StageOOM, "the fix session was " + fixLine(r.Error)
	case r.KillCause != "":
		return "", VerdictFailed, core.StageSession, "the fix session was " + fixLine(r.Error)
	case r.Signal != "":
		return "", VerdictFailed, core.StageSession, "the fix session was killed by " + r.Signal
	case r.Exit != 0:
		return "", VerdictFailed, core.StageSession, fmt.Sprintf("the fix session exited with status %d", r.Exit)
	case r.Error != "":
		return "", VerdictFailed, core.StageSession, "the fix session ended with an error: " + fixLine(r.Error)
	}
	if b, err := os.ReadFile(reportPath); err == nil {
		return string(b), "", "", ""
	}
	if strings.TrimSpace(r.FinalText) != "" {
		_ = os.WriteFile(reportPath, []byte(r.FinalText), 0o644)
	}
	return r.FinalText, "", "", ""
}

// acquire waits for the fix session's place in the machine's queue, as kind deploy. release nil: the context
// ended (why empty) or the queue refused it (why says why).
func (x *fixer) acquire() (release func(), est int64, why string) {
	d := x.d
	project := d.Repo.Name()
	start := x.clock.Now()
	if d.Leaser != nil {
		l, err := d.Leaser.Acquire(x.ctx, x.run.ID(), string(x.pkg), core.KindDeploy, core.ClassStack)
		if err != nil {
			if x.ctx.Err() != nil {
				return nil, 0, ""
			}
			return nil, 0, "the queue refused the fix session: " + err.Error()
		}
		id := ""
		if i, ok := l.(interface{ ID() string }); ok {
			id = i.ID()
		}
		if e, ok := l.(interface{ Estimate() int64 }); ok {
			est = e.Estimate()
		} else if d.Queue != nil {
			est = d.Queue.Estimate(project, core.KindDeploy, core.ClassStack, 0)
		}
		x.ev(core.EvPkgQueued, core.PkgQueuedData{Lease: id, Estimate: est, Class: core.ClassStack})
		x.ev(core.EvPkgAdmitted, core.PkgAdmittedData{WaitedMS: x.clock.Since(start).Milliseconds()})
		return func() { l.Release(0) }, est, ""
	}
	q := d.Queue
	est = q.Estimate(project, core.KindDeploy, core.ClassStack, 0)
	id, err := q.Enqueue(core.LeaseRequest{RunID: x.run.ID(), Project: project, Pkg: x.pkg, Kind: core.KindDeploy,
		Estimate: est, RunMax: 1, Class: core.ClassStack})
	if err != nil {
		return nil, 0, "the queue refused the fix session: " + err.Error()
	}
	x.ev(core.EvPkgQueued, core.PkgQueuedData{Lease: id, Estimate: est, Class: core.ClassStack})
	for {
		wait := fixAdmitPoll
		if until, _, paused := q.Paused(); paused {
			wait = until.Sub(x.clock.Now())
		} else {
			ok, reason, err := q.TryAdmit(id)
			if err != nil {
				_ = q.Release(id, 0)
				return nil, 0, "the queue failed: " + err.Error()
			}
			if ok {
				x.ev(core.EvPkgAdmitted, core.PkgAdmittedData{WaitedMS: x.clock.Since(start).Milliseconds()})
				return func() { _ = q.Release(id, 0) }, est, ""
			}
			if strings.Contains(reason, "never") {
				_ = q.Release(id, 0)
				return nil, 0, reason
			}
		}
		select {
		case <-x.ctx.Done():
			_ = q.Release(id, 0)
			return nil, 0, ""
		case <-x.clock.After(wait):
		}
	}
}

// publish pushes the fix branch and opens its pull request into the default branch, with Copilot requested.
func (x *fixer) publish(rep brief.DeployReport, commits []string) (string, Result) {
	res := func(verdict, stage, reason string) Result {
		return Result{Verdict: verdict, Stage: stage, Reason: reason, RunURL: x.wr.URL, Commit: x.sha}
	}
	if _, err := x.git(x.wt, "push", x.remote, "HEAD:refs/heads/"+x.branch); err != nil {
		return "", res(VerdictFailed, core.StagePush, fmt.Sprintf("the fix of the deploy of %s is committed in %s, and pushing %s failed "+
			"(wavego never forces a push): %v", x.short, x.wt, x.branch, err))
	}
	pr, err := x.d.Pub.Open(core.PRRequest{Head: x.branch, Base: x.base, Title: fmt.Sprintf(FixTitle, x.short),
		Body: FixBody(x.wr, x.target.Workflow, x.jobs(), x.sha, rep.Changed, commits)})
	if err != nil {
		return "", res(VerdictFailed, core.StagePR, fmt.Sprintf("the fix of the deploy of %s is pushed to %s, and opening its pull request failed: %v",
			x.short, x.branch, err))
	}
	x.ev(core.EvDeployFix, core.DeployFixData{PR: pr.URL})
	return pr.URL, res(VerdictWaiting, core.StagePR, fmt.Sprintf("the deploy of %s failed (%s); the fix is in %s: land it, and wavego deploys again",
		x.short, fixRunLink(x.wr), pr.URL))
}

// jobs are the names of the failed jobs whose logs the fix was given.
func (x *fixer) jobs() []string {
	out := make([]string, 0, len(x.logs))
	for j := range x.logs {
		out = append(out, j)
	}
	sort.Strings(out)
	return out
}

// FixBody is the description of a fix's pull request: the failed run, its jobs, and what was changed.
func FixBody(wr forge.WorkflowRun, workflow string, jobs []string, sha, changed string, commits []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The staging deploy of %s failed.\n\n", brief.ShortSHA(sha))
	fmt.Fprintf(&b, "- Failed run: %s\n", fixRunLink(wr))
	fmt.Fprintf(&b, "- Workflow: `%s`\n", workflow)
	fmt.Fprintf(&b, "- Commit: `%s`\n", sha)
	if len(jobs) > 0 {
		js := append([]string(nil), jobs...)
		sort.Strings(js)
		for i, j := range js {
			js[i] = "`" + j + "`"
		}
		fmt.Fprintf(&b, "- Failed jobs: %s\n", strings.Join(js, ", "))
	}
	b.WriteString("\n## What was changed\n\n")
	if c := strings.TrimSpace(changed); c != "" && !strings.EqualFold(c, "none") {
		b.WriteString(c + "\n")
	}
	var cs []string
	for _, c := range commits {
		if c = strings.TrimSpace(c); c != "" {
			cs = append(cs, "- "+c)
		}
	}
	if len(cs) > 0 {
		b.WriteString("\nCommits:\n\n" + strings.Join(cs, "\n") + "\n")
	}
	b.WriteString("\nOpened by wavego after the failed deploy. The deploy does not merge it; when it merges into the " +
		"default branch, wavego deploys again.\n")
	return b.String()
}

// runLink is the failed run's link, else its id.
func fixRunLink(wr forge.WorkflowRun) string {
	if wr.URL != "" {
		return wr.URL
	}
	if wr.ID > 0 {
		return "run " + strconv.FormatInt(wr.ID, 10)
	}
	return "the workflow run"
}

func (x *fixer) ev(typ string, data any) {
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = 1, x.pkg
	_ = x.run.Emit(e)
}

// git runs git in dir through the runner.
func (x *fixer) git(dir string, args ...string) (string, error) {
	out, errOut, code, err := x.d.Runner.Run(x.ctx, dir, "git", args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	if code != 0 {
		return strings.TrimSpace(out), fmt.Errorf("git %s exited %d: %s", strings.Join(args, " "), code, strings.TrimSpace(errOut))
	}
	return strings.TrimSpace(out), nil
}

// remoteName is origin when there is one, else the first remote, else origin.
func (x *fixer) remoteName() string {
	out, err := x.git(x.main, "remote")
	names := strings.Fields(out)
	if err != nil || len(names) == 0 {
		return "origin"
	}
	for _, n := range names {
		if n == "origin" {
			return n
		}
	}
	return names[0]
}

// defaultBranch is <remote>/HEAD, else the main checkout's branch, else main.
func (x *fixer) defaultBranch() string {
	if out, err := x.git(x.main, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+x.remote+"/HEAD"); err == nil {
		if b := strings.TrimPrefix(out, x.remote+"/"); b != "" && !strings.ContainsAny(b, " \n") {
			return b
		}
	}
	if b, err := x.d.Repo.At(x.main).Branch(); err == nil && b != "" {
		return b
	}
	return "main"
}

func fixLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// scopeName is the systemd unit of a capped session.
func fixScope(runID, pkg string) string {
	clean := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			return c
		}
		return '_'
	}, runID+"-"+pkg)
	return "wavego-" + clean + ".scope"
}

func fixUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
