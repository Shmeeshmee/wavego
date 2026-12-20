package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// movingRepo is a fakeRepo whose one git state becomes the run checkout's when the run makes it: the branch
// is then the feature branch, as it is in the run checkout. made records each run checkout asked for.
type movingRepo struct {
	*fakeRepo
	ensured []string
}

func (m *movingRepo) EnsureRunCheckout(p, b, from string) (string, bool, error) {
	path, created, err := m.fakeRepo.EnsureRunCheckout(p, b, from)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensured = append(m.ensured, b+" from "+from)
	if m.branches == nil {
		m.branches = map[string]bool{}
	}
	m.branches[m.branch] = true
	m.branch = b
	return path, created, err
}

func (m *movingRepo) At(dir string) core.Repo { m.fakeRepo.At(dir); return m }

func (m *movingRepo) made() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.ensured...)
}

// checkoutEvents returns the data of every run.checkout of events.
func checkoutEvents(t *testing.T, events []core.Event) []core.RunCheckoutData {
	t.Helper()
	var out []core.RunCheckoutData
	for _, e := range events {
		if e.Type == core.EvRunCheckout {
			var d core.RunCheckoutData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
	}
	return out
}

// TestV211SharedCheckoutAsBefore: the feature branch checked out in a clean main checkout: the run works
// there, as before v2.11, says so in its first line, and the main checkout is never removed.
func TestV211SharedCheckoutAsBefore(t *testing.T) {
	w := newWorld(t, "1.1")
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	want := []core.RunCheckoutData{{Path: w.root, Shared: true}}
	if got := checkoutEvents(t, w.events()); !reflect.DeepEqual(got, want) {
		t.Errorf("run.checkout %+v", got)
	}
	if first := strings.SplitN(w.out.String(), "\n", 2)[0]; first != "feat/tp is checked out in your folder; the run works there" {
		t.Errorf("first line %q", first)
	}
	if st, _ := w.store.only(t).State(); st.Checkout != (core.CheckoutState{Path: w.root, Shared: true}) {
		t.Errorf("state checkout %+v", st.Checkout)
	}
	if slices.Contains(w.repo.removed, w.root) || slices.Contains(w.dock.removed, "repo") || len(w.repo.made()) > 0 {
		t.Errorf("removed %v, compose removed %v, run checkouts %v", w.repo.removed, w.dock.removed, w.repo.made())
	}
}

// made returns the run checkouts the plain fake was asked for: the path of each.
func (f *fakeRepo) made() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for p := range f.worktrees {
		if strings.HasSuffix(p, "-run") {
			out = append(out, p)
		}
	}
	return out
}

// TestV211FinishedRunRemovesItsCheckout: a run of a stored plan started while the main checkout is on main
// works in ../repo-tp-run, made from the plan's base; finished and clean, the checkout and its compose
// projects are removed.
func TestV211FinishedRunRemovesItsCheckout(t *testing.T) {
	sw := newStoredWorld(t, "1.1")
	if err := sw.wait(sw.start(sw.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	path := sw.repo.RunCheckoutPath(prefix)
	if got := checkoutEvents(t, sw.events()); !reflect.DeepEqual(got, []core.RunCheckoutData{{Path: path, Created: true}}) {
		t.Errorf("run.checkout %+v", got)
	}
	if !reflect.DeepEqual(sw.repo.removed, []string{sw.repo.WorktreePath(prefix, "1.1"), path}) || !reflect.DeepEqual(sw.dock.removed, []string{"repo-tp-1.1", "repo-tp-run"}) {
		t.Errorf("removed %v, compose removed %v", sw.repo.removed, sw.dock.removed)
	}
	out := sw.out.String()
	if !strings.HasPrefix(out, "the run works in its run checkout "+path+" on feat/tp (made now)") ||
		!strings.Contains(out, "removed the run checkout "+path+"; the branch feat/tp stays") {
		t.Errorf("output:\n%s", out)
	}
}

// TestV211StoppedRunKeepsItsCheckout: a stopped run keeps its run checkout and stops its containers.
func TestV211StoppedRunKeepsItsCheckout(t *testing.T) {
	sw := newStoredWorld(t, "1.1")
	sw.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1} }
	if err := sw.wait(sw.start(sw.opts())); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("run: %v\n%s", err, sw.out.String())
	}
	if len(sw.repo.removed) > 0 || !sw.repo.IsWorktree(sw.repo.RunCheckoutPath(prefix)) {
		t.Errorf("removed %v", sw.repo.removed)
	}
	stopped := strings.Join(sw.dock.stopped, " ")
	if !strings.Contains(stopped, "repo-tp-run") || strings.Contains(strings.Join(sw.dock.removed, " "), "repo-tp-run") {
		t.Errorf("stopped %v, compose removed %v", sw.dock.stopped, sw.dock.removed)
	}
}

// TestV211DryRunSaysWhichCheckout: the dry run names the checkout and that it would make the branch, and
// makes nothing.
func TestV211DryRunSaysWhichCheckout(t *testing.T) {
	sw := newStoredWorld(t, "1.1")
	o := sw.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), sw.deps(), o); err != nil {
		t.Fatal(err)
	}
	path := sw.repo.RunCheckoutPath(prefix)
	out := sw.out.String()
	for _, want := range []string{"checkout: the run would make feat/tp from main and work in a new run checkout " + path,
		"integration in " + path} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if len(sw.moving.made()) > 0 || sw.repo.branch != "main" || len(sw.store.runs) > 0 {
		t.Errorf("the dry run changed something: %v, branch %s", sw.moving.made(), sw.repo.branch)
	}

	w := newWorld(t, "1.1")
	o = w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.out.String(), "checkout: feat/tp is checked out in your folder; the run works there") {
		t.Errorf("output:\n%s", w.out.String())
	}
}

// gitWorld is a world on a real temporary repository: main has a.txt, the main checkout is on the branch
// other (one commit beyond main) with a changed a.txt and an untracked u.txt; the plan is stored, base main.
type gitWorld struct {
	*world
	repo     core.Repo
	src      core.PlanSource
	mainHead string
}

func newGitWorld(t *testing.T) *gitWorld {
	t.Helper()
	isolateGit(t)
	w := newWorld(t, "1.1")
	storeDir := filepath.Join(filepath.Dir(w.root), "home", "projects", "repo", "plans", "tp-plan")
	if err := os.MkdirAll(filepath.Dir(storeDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(w.root, planDir), storeDir); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(w.root, "docs")); err != nil {
		t.Fatal(err)
	}
	git(t, w.root, "init", "--quiet", "--initial-branch=main")
	writeFile(t, filepath.Join(w.root, "a.txt"), "a\n")
	git(t, w.root, "add", "a.txt")
	git(t, w.root, "commit", "--quiet", "-m", "first")
	mainHead := git(t, w.root, "rev-parse", "--short", "HEAD")
	git(t, w.root, "switch", "--quiet", "--create", "other")
	writeFile(t, filepath.Join(w.root, "b.txt"), "b\n")
	git(t, w.root, "add", "b.txt")
	git(t, w.root, "commit", "--quiet", "-m", "other")
	writeFile(t, filepath.Join(w.root, "a.txt"), "changed\n")
	writeFile(t, filepath.Join(w.root, "u.txt"), "untracked\n")
	repo, err := gitx.Open(w.root)
	if err != nil {
		t.Fatal(err)
	}
	g := &gitWorld{world: w, repo: repo, src: frozen{PlanSource: plan.Dir(storeDir), name: "tp-plan"}, mainHead: mainHead}
	w.tune = func(d *Deps) { d.Repo = repo; d.Store = metaStore{w.store} }
	return g
}

func (g *gitWorld) opts() Options { return Options{PlanDir: "tp-plan", Source: g.src, All: true} }

// folder is what the test compares of a checkout: its branch, head and status.
func (g *gitWorld) folder(dir string) string {
	return git(g.t, dir, "branch", "--show-current") + " " + git(g.t, dir, "rev-parse", "HEAD") + "\n" +
		git(g.t, dir, "status", "--porcelain=v1", "--untracked-files=all")
}

// TestV211StoredPlanLeavesYourFolder: a stored plan starts while the main checkout is on another branch with
// tracked and untracked changes; the feature branch is made from # base: in ../repo-tp-run; the run (stopped
// here: its package fails) keeps that checkout; the main checkout's branch, head and status are the same.
func TestV211StoredPlanLeavesYourFolder(t *testing.T) {
	g := newGitWorld(t)
	g.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{Exit: 1} }
	before := g.folder(g.root)
	id, err := Start(g.deps(), g.opts())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	path := filepath.Join(filepath.Dir(g.root), "repo-tp-run")
	if first := strings.SplitN(g.out.String(), "\n", 2)[0]; !strings.Contains(first, "run checkout "+path) || !strings.Contains(first, "your folder is not touched") {
		t.Errorf("first line %q", first)
	}
	if b, h := git(t, path, "branch", "--show-current"), git(t, path, "rev-parse", "--short", "HEAD"); b != feature || h != g.mainHead {
		t.Errorf("run checkout on %s at %s, want %s at %s (the base)", b, h, feature, g.mainHead)
	}
	if err := Supervise(context.Background(), g.deps(), id); !errors.Is(err, core.ErrStopped) {
		t.Fatalf("supervise: %v\n%s", err, g.out.String())
	}
	if got := checkoutEvents(t, g.events()); !reflect.DeepEqual(got, []core.RunCheckoutData{{Path: path, Created: true}}) {
		t.Errorf("run.checkout %+v", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the stopped run's checkout is gone: %v", err)
	}
	if after := g.folder(g.root); after != before {
		t.Errorf("the main checkout changed:\nbefore %s\nafter  %s", before, after)
	}
}

// TestV211FinishedCleanCheckoutRemoved: at the end of a finished run, a clean run checkout is removed (the
// branch stays); one with an uncommitted file is kept and said.
func TestV211FinishedCleanCheckoutRemoved(t *testing.T) {
	for _, dirty := range []bool{false, true} {
		g := newGitWorld(t)
		before := g.folder(g.root)
		r, err := prepare(g.deps(), g.opts(), true)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.create(); err != nil {
			t.Fatal(err)
		}
		if dirty {
			writeFile(t, filepath.Join(r.work, "left.txt"), "x")
		}
		if err := r.finish(core.RunFinished, ""); err != nil {
			t.Fatal(err)
		}
		_, statErr := os.Stat(r.work)
		if dirty != (statErr == nil) {
			t.Errorf("dirty %t: the run checkout exists: %v", dirty, statErr == nil)
		}
		if dirty && !strings.Contains(g.out.String(), "has 1 uncommitted files (left.txt), so it is kept") {
			t.Errorf("output:\n%s", g.out.String())
		}
		if !g.repo.BranchExists(feature) {
			t.Error("the feature branch is gone")
		}
		if after := g.folder(g.root); after != before {
			t.Errorf("the main checkout changed:\nbefore %s\nafter  %s", before, after)
		}
	}
}

// TestV211SharedAndRefusedReal: on a real repository, the feature branch checked out in a clean main checkout
// is shared; in a main checkout with changes, or in a foreign worktree, it is refused naming the folder, and
// nothing is made.
func TestV211SharedAndRefusedReal(t *testing.T) {
	g := newGitWorld(t)
	git(t, g.root, "checkout", "--", "a.txt")
	if err := os.Remove(filepath.Join(g.root, "u.txt")); err != nil {
		t.Fatal(err)
	}
	git(t, g.root, "switch", "--quiet", "--create", feature, "main")
	r, err := prepare(g.deps(), g.opts(), true)
	if err != nil || !r.shared() || r.coLine != "feat/tp is checked out in your folder; the run works there" || !r.co.Shared {
		t.Fatalf("shared: %v, work %s, line %q", err, r.work, r.coLine)
	}
	run := filepath.Join(filepath.Dir(g.root), "repo-tp-run")

	writeFile(t, filepath.Join(g.root, "u.txt"), "untracked\n")
	_, err = prepare(g.deps(), g.opts(), true)
	if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "your folder "+g.root) || !strings.Contains(err.Error(), "u.txt") ||
		!strings.Contains(err.Error(), "switch that folder to another branch, then start again") {
		t.Errorf("dirty main checkout: %v", err)
	}

	git(t, g.root, "switch", "--quiet", "main")
	elsewhere := filepath.Join(filepath.Dir(g.root), "elsewhere")
	git(t, g.root, "worktree", "add", "--quiet", elsewhere, feature)
	_, err = prepare(g.deps(), g.opts(), true)
	if core.ExitCode(err) != 2 || !strings.Contains(err.Error(), "feat/tp is checked out in "+elsewhere+"; switch that folder to another branch") {
		t.Errorf("foreign worktree: %v", err)
	}
	if _, err := os.Stat(run); !os.IsNotExist(err) || len(g.store.runs) > 0 {
		t.Errorf("a refusal made something: %v, %d runs", err, len(g.store.runs))
	}
}

// TestV211GuardsRunCheckoutWatchesMain: a stray in the run checkout is moved to strays/; a new untracked file
// in the main checkout is only warned about, and its tracked changes are not looked at.
func TestV211GuardsRunCheckoutWatchesMain(t *testing.T) {
	g := newGitWorld(t)
	r, err := prepare(g.deps(), g.opts(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.create(); err != nil {
		t.Fatal(err)
	}
	_, before, _ := r.workRepo().Dirty("")
	_, mainBefore, _ := r.d.Repo.Dirty("")
	writeFile(t, filepath.Join(r.work, "stray.txt"), "s")
	writeFile(t, filepath.Join(g.root, "mine.txt"), "m")
	if changed := r.guardMain(1, before); len(changed) > 0 {
		t.Errorf("changed tracked files of the run checkout: %v", changed)
	}
	r.watchMain(1, mainBefore)
	if _, err := os.Stat(filepath.Join(r.run.Dir(), "strays", "stray.txt")); err != nil {
		t.Errorf("stray not moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.work, "stray.txt")); !os.IsNotExist(err) {
		t.Error("the stray is still in the run checkout")
	}
	if _, err := os.Stat(filepath.Join(g.root, "mine.txt")); err != nil {
		t.Errorf("the main checkout's new file was moved: %v", err)
	}
	var warnings []string
	for _, e := range g.events() {
		if e.Type == core.EvWarning {
			var d core.WarningData
			_ = e.Decode(&d)
			warnings = append(warnings, d.Text)
		}
	}
	text := strings.Join(warnings, "\n")
	if !strings.Contains(text, "moved 1 stray file(s) from the run checkout "+r.work) ||
		!strings.Contains(text, "1 new untracked file(s) appeared in your folder "+g.root+" while the packages ran: mine.txt; they are left there") ||
		strings.Contains(text, "a.txt") || strings.Contains(text, "u.txt") {
		t.Errorf("warnings:\n%s", text)
	}
}
