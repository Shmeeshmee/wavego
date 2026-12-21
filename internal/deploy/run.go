package deploy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/billing"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/testrun"
)

// The deploy run (v2.18 D2): one deploy of a repository at a time; a commit asked for while one runs waits
// for it, and of several waiting only the newest is deployed. The wait is two files under
// <git common dir>/wavego/deploy: "lock", held (flock) by the process that deploys, and "next", the newest
// commit asked for and not yet taken. A process writes its commit into next, then tries the lock: it either
// gets it and deploys what next names, or leaves the commit to the holder, which reads next again after
// each deploy, and once more after it let the lock go.

func init() { Run = deployRun }

// The seams of the tests.
var (
	notifySend  = notify.Send
	writeReport = report.Write
	startTests  = testrun.Start
)

// failedLogTail is how much of each failed job's log a fix session is given (v2.18 D4).
const failedLogTail = 16 << 10

// deployer is the deploy runs of one process in one repository.
type deployer struct {
	d      Deps
	root   string
	target config.Target
	branch string
	dir    string // <git common dir>/wavego/deploy
}

// deployRun is Run: it deploys o.Commit (the head of the default branch when empty), or leaves it to the
// deploy of the repository that runs now. It returns the id of the first deploy run it made; "" when the
// commit waits for another process's deploy.
func deployRun(ctx context.Context, d Deps, o Options) (string, error) {
	if d.Clock == nil {
		d.Clock = core.RealClock{}
	}
	if d.Out == nil {
		d.Out = io.Discard
	}
	if d.Runner == nil {
		d.Runner = core.ExecRunner{}
	}
	if d.Repo == nil || d.Store == nil {
		return "", errors.New("deploy: no repository or store; this is a bug in wavego")
	}
	x := &deployer{d: d, root: d.Repo.Root()}
	t, ok := d.Cfg.Deploy.TargetOf(x.root)
	if !ok {
		return "", core.UsageErr(fmt.Errorf("deploy: %s is not in deploy.targets, so it never deploys; add %s=<workflow file> to deploy.targets to deploy it",
			x.root, x.root))
	}
	x.target = t
	if d.Actions == nil {
		return "", errors.New("deploy: this wavego cannot read GitHub Actions; this is a bug in wavego")
	}
	x.branch = x.defaultBranch(ctx)
	if x.branch == "" {
		return "", core.UsageErr(fmt.Errorf("deploy: cannot tell the default branch of %s; run `git remote set-head origin --auto` there", x.root))
	}
	sha, err := x.commit(ctx, o.Commit)
	if err != nil {
		return "", err
	}
	x.dir = filepath.Join(d.Repo.CommonDir(), "wavego", "deploy")
	if err := os.MkdirAll(x.dir, 0o755); err != nil {
		return "", fmt.Errorf("deploy: %w", err)
	}
	if err := x.want(sha); err != nil {
		return "", err
	}
	first := ""
	for {
		unlock, ok := x.tryLock()
		if !ok {
			if first == "" {
				x.say("deploy: a deploy of %s runs%s; %s waits for it and is deployed after it, unless a newer commit is asked for first",
					x.root, x.activeText(), shortCommit(sha))
			}
			return first, nil
		}
		next, err := x.take()
		if err != nil {
			unlock()
			return first, err
		}
		if next == "" {
			unlock()
			// a commit written after take and before the unlock found the lock held: it is this process's.
			if n, _ := x.peek(); n == "" {
				return first, nil
			}
			continue
		}
		id, err := x.one(ctx, next)
		unlock()
		if first == "" {
			first = id
		}
		if err != nil {
			return first, err
		}
	}
}

// defaultBranch is the repository's default branch: from the forge, else from the remote's HEAD.
func (x *deployer) defaultBranch(ctx context.Context) string {
	if f, ok := x.d.Forge.(interface{ DefaultBranch() (string, error) }); ok {
		if b, err := f.DefaultBranch(); err == nil && b != "" {
			return b
		}
	}
	remote := x.remote(ctx)
	out, err := x.git(ctx, "symbolic-ref", "--quiet", "--short", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(out, remote+"/")
}

// remote is origin, else the first remote git names.
func (x *deployer) remote(ctx context.Context) string {
	out, _ := x.git(ctx, "remote")
	names := strings.Fields(out)
	for _, n := range names {
		if n == "origin" {
			return n
		}
	}
	if len(names) > 0 {
		return names[0]
	}
	return "origin"
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// commit returns the full hash of the commit to deploy: the one asked for, else the head of the default
// branch on the remote, fetched first.
func (x *deployer) commit(ctx context.Context, asked string) (string, error) {
	asked = strings.TrimSpace(asked)
	if asked == "" {
		remote := x.remote(ctx)
		if _, err := x.git(ctx, "fetch", "--quiet", remote, x.branch); err != nil {
			return "", fmt.Errorf("deploy: fetch %s of %s: %w", x.branch, remote, err)
		}
		sha, err := x.git(ctx, "rev-parse", "--verify", remote+"/"+x.branch+"^{commit}")
		if err != nil || !fullSHA.MatchString(sha) {
			return "", fmt.Errorf("deploy: cannot read the head of %s/%s: %v", remote, x.branch, err)
		}
		return sha, nil
	}
	if sha, err := x.git(ctx, "rev-parse", "--verify", "--quiet", asked+"^{commit}"); err == nil && fullSHA.MatchString(sha) {
		return sha, nil
	}
	if fullSHA.MatchString(strings.ToLower(asked)) {
		return strings.ToLower(asked), nil
	}
	return "", core.UsageErr(fmt.Errorf("deploy: --commit %s is not a commit of %s; fetch it, or give its full hash", asked, x.root))
}

func (x *deployer) git(ctx context.Context, args ...string) (string, error) {
	out, errOut, code, err := x.d.Runner.Run(ctx, x.root, "git", args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	if code != 0 {
		return strings.TrimSpace(out), fmt.Errorf("git %s exited %d: %s", strings.Join(args, " "), code, strings.TrimSpace(errOut))
	}
	return strings.TrimSpace(out), nil
}

// withNext runs fn under the short lock of the next file.
func (x *deployer) withNext(fn func(path string) error) error {
	f, err := os.OpenFile(filepath.Join(x.dir, "next.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("deploy: %w", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("deploy: lock %s: %w", f.Name(), err)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck
	return fn(filepath.Join(x.dir, "next"))
}

// want makes sha the commit to deploy next, in place of any older one waiting.
func (x *deployer) want(sha string) error {
	return x.withNext(func(path string) error {
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(sha+"\n"), 0o644); err != nil {
			return fmt.Errorf("deploy: %w", err)
		}
		return os.Rename(tmp, path)
	})
}

// take returns the commit waiting to be deployed and clears it; "" when none waits.
func (x *deployer) take() (string, error) {
	var sha string
	err := x.withNext(func(path string) error {
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("deploy: %w", err)
		}
		sha = strings.TrimSpace(string(b))
		return os.Remove(path)
	})
	return sha, err
}

// peek returns the commit waiting to be deployed, leaving it there.
func (x *deployer) peek() (string, error) {
	var sha string
	err := x.withNext(func(path string) error {
		b, err := os.ReadFile(path)
		sha = strings.TrimSpace(string(b))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
	return sha, err
}

// tryLock takes the deploy lock of the repository without waiting; false when another deploy holds it.
func (x *deployer) tryLock() (func(), bool) {
	f, err := os.OpenFile(filepath.Join(x.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, false
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, true
}

// activeText names the deploy run that runs now, as " (deploy-...)"; "" when the store does not say.
func (x *deployer) activeText() string {
	if run, ok, err := x.d.Store.Active(x.root, core.DeployPrefix); err == nil && ok {
		return " (" + run.ID() + ")"
	}
	return ""
}

// timeout is how long a workflow run is followed: deploy.timeout, else its default.
func (x *deployer) timeout() time.Duration {
	if t := x.d.Cfg.Deploy.Timeout; t > 0 {
		return t
	}
	return config.Default().Deploy.Timeout
}

// one is the deploy run of commit sha: it follows the workflow run, starts a fix session when it failed,
// and records, reports and notifies the end.
func (x *deployer) one(ctx context.Context, sha string) (string, error) {
	d := x.d
	run, err := d.Store.CreateRun(core.RunMeta{Repo: x.root, Prefix: core.DeployPrefix, Options: map[string]string{
		"commit": sha, "workflow": x.target.Workflow, "environment": x.target.Environment, "branch": x.branch}})
	if err != nil {
		return "", err
	}
	id := run.ID()
	project := filepath.Base(filepath.Dir(filepath.Dir(run.Dir())))
	if err := d.Store.SetActive(x.root, core.DeployPrefix, id); err != nil {
		return id, fmt.Errorf("deploy: record the active run: %w", err)
	}
	pkg := core.DeployPkg(sha)
	emit := func(typ string, batch int, p core.PackageID, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = batch, p
		if err := run.Emit(e); err != nil {
			fmt.Fprintf(d.Out, "warning: writing the %s event failed: %v\n", typ, err)
		}
	}
	started := d.Clock.Now()
	emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: id, Project: project, Repo: x.root, Prefix: core.DeployPrefix,
		Max: 1, PID: os.Getpid(), Argv: os.Args, Batches: [][]core.PackageID{{pkg}}})
	emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{pkg}, BaseHead: sha})
	emit(core.EvDeployStarted, 1, pkg, core.DeployStartedData{Commit: sha, Workflow: x.target.Workflow})
	x.say("deploy %s: %s of %s to %s through %s", id, shortCommit(sha), x.branch, x.target.Environment, x.target.Workflow)

	wr, res := Follow(ctx, d.Actions, d.Clock, x.target, x.branch, sha, x.timeout())
	if wr.ID != 0 {
		emit(core.EvDeployRun, 1, pkg, core.DeployRunData{ID: wr.ID, URL: wr.URL, Status: wr.Status})
		x.say("deploy %s: workflow run %s %s %s", id, wr.URL, wr.Status, wr.Conclusion)
	}
	if res.Verdict == VerdictFailed && wr.ID != 0 && wr.Conclusion == "failure" && !wr.Blocked && ctx.Err() == nil {
		res = x.fix(ctx, emit, pkg, wr, sha, res)
	}
	if res.Commit == "" {
		res.Commit = sha
	}
	if res.RunURL == "" {
		res.RunURL = wr.URL
	}
	if res.Verdict == "" {
		res.Verdict = VerdictFailed
	}
	emit(core.EvDeployFinished, 1, pkg, core.DeployFinishedData{Verdict: res.Verdict, Stage: res.Stage, Reason: res.Reason})
	emit(core.EvPkgFinalized, 1, pkg, core.PkgFinalizedData{Verdict: res.Verdict, Stage: res.Stage, Reason: res.Reason, Commit: sha})
	if res.Verdict == VerdictDone && ctx.Err() == nil {
		x.test(ctx, emit, pkg, id, res.Commit)
	}

	status, reason := core.RunFinished, endText(res)
	var runErr error
	if ctx.Err() != nil {
		status, reason = core.RunStopped, "stopped"
		runErr = fmt.Errorf("deploy %s stopped: %w", id, core.ErrStopped)
	}
	emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: status, Reason: reason})
	x.say("deploy %s %s: %s", id, status, reason)
	if err := d.Store.ClearActive(x.root, core.DeployPrefix); err != nil {
		fmt.Fprintf(d.Out, "warning: clearing the active deploy failed: %v\n", err)
	}
	if _, err := writeReport(run, d.Clock.Now()); err != nil {
		fmt.Fprintf(d.Out, "warning: writing the report of %s failed: %v\n", id, err)
	}
	x.notify(ctx, run, emit, project, status, res, started)
	return id, runErr
}

// test starts the test run of a successful staging deploy (v2.23 T2) in the background: the API areas of the
// repository's TESTS.md, plus its browser areas when browser-runs is every-deploy. A repository with no
// TESTS.md has none; a test run that cannot start is a warning, never the deploy's failure.
func (x *deployer) test(ctx context.Context, emit func(string, int, core.PackageID, any), pkg core.PackageID, id, sha string) {
	d := x.d
	td := testrun.Deps{Cfg: d.Cfg, Repo: d.Repo, Store: d.Store, Queue: d.Queue, Launcher: d.Launcher,
		Pub: d.Pub, Clock: d.Clock, Runner: d.Runner, Out: d.Out}
	if f, ok := d.Forge.(core.IssueForge); ok {
		td.Issues = f
	} else if d.Forge != nil && d.Runner != nil {
		// The gh forge files no issues itself; the repository's issue forge does.
		td.Issues = forge.NewIssues(d.Repo.Root(), d.Runner)
	}
	_, err := startTests(ctx, td, testrun.Options{Where: testrun.WhereStaging, Commit: sha,
		After: testrun.Link{Deploy: id}, Detach: true})
	if err != nil && !errors.Is(err, testrun.ErrNoFile) {
		x.say("warning: the test run after deploy %s did not start: %v", id, err)
		emit(core.EvWarning, 1, pkg, core.WarningData{Text: fmt.Sprintf("the test run after the deploy did not start: %v", err)})
	}
}

// fix reads the failed jobs' logs and runs the fix session of a failed workflow run (v2.18 D4), unless
// deploy.rounds is 0.
func (x *deployer) fix(ctx context.Context, emit func(string, int, core.PackageID, any), pkg core.PackageID,
	wr forge.WorkflowRun, sha string, res Result) Result {
	if x.d.Cfg.Deploy.Rounds <= 0 {
		if res.Reason == "" {
			res.Reason = "the workflow run failed"
		}
		res.Reason += "; deploy.rounds is 0, so no fix session ran"
		return res
	}
	logs, err := x.d.Actions.FailedJobLogs(wr.ID, failedLogTail)
	if err != nil {
		x.say("warning: reading the logs of the failed jobs of %s failed: %v; the fix session starts without them", wr.URL, err)
		emit(core.EvWarning, 1, pkg, core.WarningData{Text: fmt.Sprintf("reading the failed jobs' logs failed: %v", err)})
	}
	pr, fres := Fix(ctx, x.d, wr, logs, sha)
	if pr != "" {
		emit(core.EvDeployFix, 1, pkg, core.DeployFixData{PR: pr})
		x.say("deploy: the fix of the staging deploy of %s is %s", shortCommit(sha), pr)
	}
	return fres
}

// notify tells a person how the deploy ended; a billing block only once per blocked period.
func (x *deployer) notify(ctx context.Context, run core.Run, emit func(string, int, core.PackageID, any), project, status string,
	res Result, started time.Time) {
	name := filepath.Base(x.root)
	mark := filepath.Join(x.dir, "billing-notified")
	var title, body string
	switch {
	case res.Stage == StageBilling:
		if _, err := os.Stat(mark); err == nil {
			return
		}
		_ = os.WriteFile(mark, []byte(res.Reason+"\n"), 0o644)
		title = fmt.Sprintf("GitHub billing is blocking the staging deploy of %s", name)
		body = fmt.Sprintf("GitHub billing is blocking the staging deploy of %s; nothing was deployed. Add funds or raise the limit, then run wavego deploy. %s",
			name, billing.UserLink)
	case res.Verdict == VerdictDone:
		_ = os.Remove(mark)
		title = fmt.Sprintf("Deployed %s to %s", shortCommit(res.Commit), x.target.Environment)
		body = fmt.Sprintf("%s: %s deployed to %s through %s. %s", name, shortCommit(res.Commit), x.target.Environment, x.target.Workflow, res.RunURL)
	default:
		_ = os.Remove(mark)
		title = fmt.Sprintf("The %s deploy of %s is %s", x.target.Environment, shortCommit(res.Commit), res.Verdict)
		body = fmt.Sprintf("%s: %s", name, endText(res))
		if res.RunURL != "" {
			body += " " + res.RunURL
		}
	}
	m := notify.Message{Kind: status, RunID: run.ID(), Project: project, Plan: core.DeployPrefix, Status: status,
		Reason: endText(res), ReportPath: filepath.Join(run.Dir(), "RUN-REPORT.md"), Total: 1,
		Duration: x.d.Clock.Since(started), TitleText: title, BodyText: body}
	if res.Verdict == VerdictDone {
		m.Done = 1
	}
	for _, r := range notifySend(context.WithoutCancel(ctx), x.d.Cfg.Notify, x.d.Runner, m) {
		emit(core.EvNotifySent, 0, "", core.NotifySentData{Kind: r.Kind, OK: r.OK})
	}
}

// endText is a deploy's end in a line, such as "done: deployed abc1234" or "waiting: <reason>".
func endText(res Result) string {
	switch {
	case res.Verdict == VerdictDone && res.Reason == "":
		return "done: deployed " + shortCommit(res.Commit)
	case res.Reason == "":
		return res.Verdict
	}
	return res.Verdict + ": " + res.Reason
}

// say prints one line to the output.
func (x *deployer) say(format string, args ...any) {
	fmt.Fprintf(x.d.Out, "%s %s\n", x.d.Clock.Now().Local().Format("15:04:05"), fmt.Sprintf(format, args...))
}
