package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

const takenSentence = "give the plan another `# prefix:`, or rename the remote branch"

// remoteWorld is a gitWorld with a bare repository as origin and sessions that commit and merge for real.
type remoteWorld struct {
	*gitWorld
	remote string
}

func newRemoteWorld(t *testing.T) *remoteWorld {
	t.Helper()
	g := newGitWorld(t)
	w := &remoteWorld{gitWorld: g, remote: filepath.Join(filepath.Dir(g.root), "remote.git")}
	git(t, filepath.Dir(g.root), "init", "--quiet", "--bare", w.remote)
	git(t, g.root, "remote", "add", "origin", w.remote)
	git(t, g.root, "push", "--quiet", "origin", "main")
	w.sessions("1")
	return w
}

// sessions scripts package <n>.1 and the integration of batch n for each n.
func (w *remoteWorld) sessions(batches ...string) {
	for _, n := range batches {
		w.launc.scripts[core.PackageID(n+".1")] = func(sp core.SessionSpec) core.SessionResult {
			writeFile(w.t, filepath.Join(sp.Dir, "p"+n+".txt"), n+"\n")
			git(w.t, sp.Dir, "add", "p"+n+".txt")
			git(w.t, sp.Dir, "commit", "--quiet", "-m", "package "+n)
			writeReport(sp, "STATUS: done")
			return core.SessionResult{}
		}
		w.launc.scripts[core.PackageID("batch-"+n)] = func(sp core.SessionSpec) core.SessionResult {
			git(w.t, sp.Dir, "merge", "--quiet", "--no-ff", "-m", "batch "+n, "wt/tp/"+n+".1")
			writeReport(sp, "STATUS: done")
			return core.SessionResult{}
		}
	}
}

// foreign puts a commit this repository does not have on the remote's branch.
func (w *remoteWorld) foreign(branch string) {
	w.t.Helper()
	other := filepath.Join(filepath.Dir(w.root), "other")
	git(w.t, filepath.Dir(w.root), "clone", "--quiet", "--branch", "main", w.remote, other)
	git(w.t, other, "commit", "--quiet", "--allow-empty", "-m", "theirs")
	git(w.t, other, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
}

// refuse makes the remote refuse every push to a branch that matches pattern (a shell pattern); "": none.
func (w *remoteWorld) refuse(pattern string) {
	w.t.Helper()
	hook := filepath.Join(w.remote, "hooks", "update")
	if pattern == "" {
		if err := os.Remove(hook); err != nil {
			w.t.Fatal(err)
		}
		return
	}
	writeFile(w.t, hook, "#!/bin/sh\ncase \"$1\" in refs/heads/"+pattern+") echo refused by the test >&2; exit 1;; esac\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		w.t.Fatal(err)
	}
}

func (w *remoteWorld) onRemote(branch string) string {
	w.t.Helper()
	return git(w.t, w.remote, "rev-parse", "refs/heads/"+branch)
}

func (w *remoteWorld) prs() []string {
	var out []string
	for _, q := range w.pub.reqs {
		out = append(out, q.Head)
	}
	return out
}

func TestV232ForeignBranchRefused(t *testing.T) {
	w := newRemoteWorld(t)
	w.foreign(feature)
	for _, dry := range []bool{false, true} {
		o := w.opts()
		o.DryRun = dry
		_, err := Run(context.Background(), w.deps(), o)
		if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), takenSentence) || !strings.Contains(err.Error(), feature) {
			t.Errorf("dry run %t: %v", dry, err)
		}
	}
	if _, err := os.Stat(w.repo.RunCheckoutPath(prefix)); !os.IsNotExist(err) || w.repo.BranchExists(feature) || len(w.store.runs) > 0 {
		t.Errorf("a refused run made something: %v, %d runs", err, len(w.store.runs))
	}
	// A run that pushes nothing has no clash.
	o := w.opts()
	o.DryRun, o.NoPush = true, true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Errorf("--no-push: %v", err)
	}
}

func TestV232WaitingRunRefused(t *testing.T) {
	w := newRemoteWorld(t)
	pred := w.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "x", Prefix: "pre", Feature: "feat/pre", PID: 1}))
	git(t, w.root, "branch", "feat/pre", "main")
	o := w.opts()
	o.After = pred.ID()
	w.foreign(feature)
	if _, err := Start(w.deps(), o); core.ExitCode(err) != 2 || !strings.Contains(err.Error(), takenSentence) {
		t.Errorf("foreign: %v", err)
	}
	if w.repo.BranchExists(feature) {
		t.Error("the refused start made the branch")
	}
	// What the earlier run's branch has is merged before the push, so it is no clash.
	git(t, w.root, "fetch", "--quiet", "origin", feature)
	git(t, w.root, "branch", "--force", "feat/pre", "FETCH_HEAD")
	if _, err := Start(w.deps(), o); err != nil {
		t.Errorf("the earlier run's commits: %v", err)
	}
}

// The branch taken on the remote while the run waited: it is cancelled before any session.
func TestV232TakenWhileWaiting(t *testing.T) {
	w := newRemoteWorld(t)
	old := w.tune
	w.tune = func(d *Deps) {
		old(d)
		d.Plans = func(string, string) (core.PlanSource, error) { return w.src, nil }
	}
	git(t, w.root, "branch", "feat/pre", "main")
	pred := w.store.add(t, core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: "x", Prefix: "pre", Feature: "feat/pre", PID: 1}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished}))
	o := w.opts()
	o.After = pred.ID()
	id, err := Start(w.deps(), o)
	if err != nil {
		t.Fatal(err)
	}
	w.foreign(feature)
	if err := Supervise(context.Background(), w.deps(), id); !IsCancelled(err) || !strings.Contains(err.Error(), takenSentence) {
		t.Errorf("supervise: %v\n%s", err, w.out.String())
	}
	if w.launc.started() > 0 {
		t.Errorf("sessions %s", w.launc.startedOrder())
	}
}

func TestV232OwnPushIsNoClash(t *testing.T) {
	w := newRemoteWorld(t)
	git(t, w.root, "branch", feature, "main")
	git(t, w.root, "push", "--quiet", "origin", feature)
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("%v\n%s", err, w.out.String())
	}
	if got, want := w.onRemote(feature), git(t, w.root, "rev-parse", feature); got != want {
		t.Errorf("remote at %s, want %s", got, want)
	}
}

func TestV232UnreachableRemoteWarns(t *testing.T) {
	w := newRemoteWorld(t)
	if err := os.Rename(w.remote, w.remote+".away"); err != nil {
		t.Fatal(err)
	}
	o := w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.out.String(), "warning: the remote could not be read") {
		t.Errorf("dry run:\n%s", w.out.String())
	}
	if _, err := Start(w.deps(), w.opts()); err != nil {
		t.Errorf("start: %v", err)
	}
}

func TestV232FailedPushStopsAndResumes(t *testing.T) {
	w := newRemoteWorld(t)
	w.refuse("feat/*")
	o := w.opts()
	o.PR = core.PRPlan
	err := w.wait(w.start(o))
	if !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	run := w.store.only(t)
	if d := w.finished(t); d.Status != core.RunStopped || !strings.Contains(d.Reason, "the push of feat/tp failed, so no pull request was opened") ||
		!strings.Contains(d.Reason, "refused by the test") || !strings.Contains(d.Reason, "resume the run") || strings.Contains(d.Reason, "\n") {
		t.Errorf("finished %+v", d)
	}
	if len(w.prs()) > 0 || w.has(core.EvPushDone) || w.has(core.EvPurgeDone) {
		t.Errorf("after a failed push: pull requests %v, events %v", w.prs(), w.types())
	}

	w.refuse("")
	if err := Resume(context.Background(), w.deps(), run.ID(), Options{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	if got := w.launc.startedOrder(); got != "1.1 batch-1" {
		t.Errorf("sessions %s: the resume only publishes", got)
	}
	if got := strings.Join(w.prs(), " "); got != feature || w.onRemote(feature) != git(t, w.root, "rev-parse", feature) {
		t.Errorf("pull requests %q", got)
	}
	if d := w.finished(t); d.Status != core.RunFinished {
		t.Errorf("finished %+v", d)
	}
}

// repoPlan commits a two-batch plan on the feature branch only and takes it as the run's plan, with the real purge.
func (w *remoteWorld) repoPlan() Options {
	w.t.Helper()
	src := newWorld(w.t, "1.1", "2.1")
	tmp := filepath.Join(filepath.Dir(w.root), "planwt")
	git(w.t, w.root, "worktree", "add", "--quiet", "-b", feature, tmp, "main")
	if err := os.CopyFS(filepath.Join(tmp, planDir), os.DirFS(filepath.Join(src.root, planDir))); err != nil {
		w.t.Fatal(err)
	}
	git(w.t, tmp, "add", planDir)
	git(w.t, tmp, "commit", "--quiet", "-m", "plan")
	git(w.t, w.root, "worktree", "remove", tmp)
	w.sessions("1", "2")
	old := w.tune
	w.tune = func(d *Deps) { old(d); d.Purge = purgePkg{} }
	return Options{PlanDir: planDir, All: true, PR: core.PRBatch, Source: plan.Dir(filepath.Join(src.root, planDir))}
}

// The push of a batch before the last fails: no later batch starts, and the resume publishes that batch first.
// Then the last batch's pull request branch fails, after the plan folder was removed and the feature branch
// pushed: the resume still finds the plan and pushes without force.
func TestV232BatchPushFailsAndPlanFolderComesBack(t *testing.T) {
	w := newRemoteWorld(t)
	o := w.repoPlan()
	w.refuse("feat/*")
	r, err := prepareRepoPlan(w, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.loop(context.Background(), 1, nil); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	if got := w.launc.startedOrder(); got != "1.1 batch-1" || len(w.prs()) > 0 {
		t.Errorf("sessions %s, pull requests %v", got, w.prs())
	}

	w.refuse("pr/tp/batch-2")
	if err := Resume(context.Background(), w.deps(), r.id, Options{}); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("first resume: %v\n%s", err, w.out.String())
	}
	if got := strings.Join(w.prs(), " "); got != "pr/tp/batch-1" {
		t.Errorf("pull requests %q", got)
	}
	if !strings.Contains(w.out.String(), "the plan folder docs/tp is back on feat/tp") {
		t.Errorf("output:\n%s", w.out.String())
	}

	w.refuse("")
	if err := Resume(context.Background(), w.deps(), r.id, Options{}); err != nil {
		t.Fatalf("second resume: %v\n%s", err, w.out.String())
	}
	if got := w.launc.startedOrder(); got != "1.1 batch-1 2.1 batch-2" {
		t.Errorf("sessions %s", got)
	}
	if got := strings.Join(w.prs(), " "); got != "pr/tp/batch-1 pr/tp/batch-2" {
		t.Errorf("pull requests %q", got)
	}
	if files := git(t, w.remote, "ls-tree", "-r", "--name-only", feature); files != "a.txt\np1.txt\np2.txt" {
		t.Errorf("files on the remote:\n%s", files)
	}
}

// prepareRepoPlan starts a run of the plan committed on the feature branch, which the main checkout does not have.
func prepareRepoPlan(w *remoteWorld, o Options) (*runner, error) {
	r, err := prepare(w.deps(), o, true)
	if err != nil {
		return nil, err
	}
	r.plan.Dir = planDir
	r.src = planIn(r.root, r.work, planDir)
	return r, r.create()
}
