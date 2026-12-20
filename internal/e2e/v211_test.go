package e2e

// The end-to-end tests of v2.11 (a run works in its own checkout; the owner's checkout is never touched), with
// the real binary and fakeclaude: the main checkout is on another branch with a tracked change and an
// untracked file, and its branch, head and status are the same after every run; a finished run's checkout is
// removed, a stopped run's is kept and resumed; a chained run and a run of another prefix use their own run
// checkouts; a feature branch checked out, clean, in the main checkout is shared as before v2.11.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// ownBranch is the branch the owner works on in the main checkout during the tests of this file.
const ownBranch = "own-work"

// checkoutSnap is what the owner sees in the main checkout: its branch, head, status and changes.
type checkoutSnap struct {
	branch, head, status, diff, untracked string
}

// ownCheckout makes the main checkout the owner's: on ownBranch (one commit beyond the base), with a tracked
// change and an untracked file, no plan folder and no feature branch. It returns what the main checkout shows.
func ownCheckout(t *testing.T, h *Harness) checkoutSnap {
	t.Helper()
	noPlanInRepo(h)
	h.Git("checkout", "-q", "-b", ownBranch)
	h.write(filepath.Join(h.Repo, "own.txt"), "the owner's committed file\n")
	h.Git("add", "own.txt")
	h.Git("commit", "-q", "-m", "own: work in progress")
	h.write(filepath.Join(h.Repo, "README.md"), "# e2e repository\n\nThe owner's uncommitted line.\n")
	h.write(filepath.Join(h.Repo, "scratch.txt"), "the owner's untracked notes\n")
	s := snap(t, h)
	if !strings.Contains(s.status, "M README.md") || !strings.Contains(s.status, "?? scratch.txt") {
		t.Fatalf("the owner's checkout is not set up: status\n%s", s.status)
	}
	return s
}

// snap reads what the main checkout shows.
func snap(t *testing.T, h *Harness) checkoutSnap {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.Repo, "scratch.txt"))
	if err != nil {
		b = []byte("(missing: " + err.Error() + ")")
	}
	return checkoutSnap{
		branch:    h.Git("branch", "--show-current"),
		head:      h.Git("rev-parse", "HEAD"),
		status:    h.Git("status", "--porcelain"),
		diff:      h.Git("diff"),
		untracked: string(b),
	}
}

// assertUntouched checks the main checkout shows what it showed before.
func assertUntouched(t *testing.T, h *Harness, before checkoutSnap, when string) {
	t.Helper()
	if now := snap(t, h); now != before {
		t.Errorf("%s the main checkout changed (v2.11 SPEC):\nbefore %+v\nafter  %+v", when, before, now)
	}
}

// runCheckout is the run checkout of prefix: ../repo-<prefix>-run beside the main checkout.
func runCheckout(h *Harness, prefix string) string {
	return filepath.Join(h.Root, "repo-"+prefix+"-run")
}

// samePath reports whether a and b name the same folder.
func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// assertGone checks the run checkout folder is removed and no longer a worktree of the repository.
func assertGone(t *testing.T, h *Harness, dir string) {
	t.Helper()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the run checkout %s is still there after the run finished (stat: %v)", dir, err)
	}
	if wl := h.Git("worktree", "list", "--porcelain"); strings.Contains(wl, dir) {
		t.Errorf("the run checkout %s is still a worktree:\n%s", dir, wl)
	}
}

// assertKept checks the run checkout is a worktree on branch.
func assertKept(t *testing.T, h *Harness, dir, branch string) {
	t.Helper()
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("the run checkout %s was not kept: %v", dir, err)
	}
	if b := h.GitIn(dir, "branch", "--show-current"); b != branch {
		t.Errorf("the run checkout %s is on %q, want %s", dir, b, branch)
	}
}

// checkoutEvent returns the data of the run's one run.checkout event (the first, when resumed).
func checkoutEvent(t *testing.T, evs []core.Event) core.RunCheckoutData {
	t.Helper()
	for _, e := range evs {
		if e.Type == core.EvRunCheckout {
			var d core.RunCheckoutData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			return d
		}
	}
	t.Fatalf("no %s event", core.EvRunCheckout)
	return core.RunCheckoutData{}
}

// assertIntegrationsIn checks every integration session of the harness ran in dir.
func assertIntegrationsIn(t *testing.T, h *Harness, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		calls := callsOf(h, n)
		if len(calls) == 0 {
			t.Errorf("%s: no session", n)
		}
		for _, c := range calls {
			if !samePath(c.Cwd, dir) {
				t.Errorf("%s ran in %s, want the run checkout %s", n, c.Cwd, dir)
			}
		}
	}
}

// TestE2EV211StoredPlanLeavesCheckout: a two-batch stored plan, started from a main checkout on another branch
// with a tracked change and an untracked file, runs to finished in its run checkout: the feature branch is made
// from the base and holds both integrations, the run checkout is gone at the end, and the main checkout's
// branch, head and status are what they were (SPEC R1, R2, R4).
func TestE2EV211StoredPlanLeavesCheckout(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	before := ownCheckout(t, h)
	putStored(t, h, storedName, storedPlanFiles())
	rc := runCheckout(h, Prefix)

	out := mustRun(t, h, 0, "run", storedName, "--all")
	if !strings.Contains(out, rc) {
		t.Errorf("the run did not name its run checkout %s:\n%s", rc, out)
	}
	assertRunFinished(t, h)
	assertUntouched(t, h, before, "after a finished run")
	assertGone(t, h, rc)
	if got := h.Git("merge-base", Base, Feature); got != h.Git("rev-parse", Base) {
		t.Errorf("%s was not made from %s (merge-base %s)", Feature, Base, got)
	}
	if _, code := h.execGit("merge-base", "--is-ancestor", ownBranch, Feature); code == 0 {
		t.Errorf("%s holds the main checkout's branch %s: it must be made from the plan's base", Feature, ownBranch)
	}
	for _, f := range []string{"fake/1.1.txt", "fake/1.2.txt", "fake/2.1.txt"} {
		if got := h.Git("ls-tree", "--name-only", Feature, f); got != f {
			t.Errorf("%s is not on %s", f, Feature)
		}
	}
	_, evs := state(t, h)
	if d := checkoutEvent(t, evs); !samePath(d.Path, rc) || !d.Created || d.Shared {
		t.Errorf("run.checkout %+v, want %s, created, not shared", d, rc)
	}
	assertIntegrationsIn(t, h, rc, "integrate-1", "integrate-2")
	for _, p := range []string{"1.1", "1.2", "2.1"} {
		for _, c := range callsOf(h, p) {
			if samePath(c.Cwd, h.Repo) {
				t.Errorf("package %s ran in the main checkout", p)
			}
		}
	}
}

// TestE2EV211StoppedRunKeepsCheckout: a run whose package stops keeps its run checkout on the feature branch;
// resume works there and finishes, and then the run checkout is gone. The main checkout is the same after
// each (SPEC R1 at the end, R4 resume).
func TestE2EV211StoppedRunKeepsCheckout(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	before := ownCheckout(t, h)
	noTriage(h)
	h.Script("1.2", stoppedPkg("1.2"))
	putStored(t, h, storedName, storedPlanFiles())
	rc := runCheckout(h, Prefix)

	mustRun(t, h, 1, "run", storedName, "--all")
	if st, _ := state(t, h); st.Status != core.RunStopped {
		t.Fatalf("run %s (%s), want stopped\n%s", st.Status, st.Reason, dump(t, h))
	}
	assertKept(t, h, rc, Feature)
	if s := h.GitIn(rc, "status", "--porcelain"); s != "" {
		t.Errorf("the kept run checkout is not clean:\n%s", s)
	}
	assertUntouched(t, h, before, "after a stopped run")

	h.Script("1.2", donePkg("1.2"))
	mustRun(t, h, 0, "resume", storedName)
	assertRunFinished(t, h)
	assertUntouched(t, h, before, "after the resume")
	assertGone(t, h, rc)
	assertIntegrationsIn(t, h, rc, "integrate-1", "integrate-2")
	if c := callsOf(h, "1.1"); len(c) != 1 {
		t.Errorf("the done package 1.1 ran %d times, want once", len(c))
	}
}

// TestE2EV211ChainedRunAfterIt: a stored plan chained with --after the first starts once the first finished,
// in its own run checkout on its own branch with the first run's branch merged in; both run checkouts are gone
// at the end and the main checkout is the same (SPEC R4 chained run).
func TestE2EV211ChainedRunAfterIt(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	before := ownCheckout(t, h)
	h.Script("1.1", donePkg("1.1", Step{"sleep_ms": 1000}))
	putStored(t, h, storedName, storedPlanFiles())
	putStored(t, h, nextName, chainStoredFiles())

	first, _ := background(t, h, "run", storedName, "--all", "--detach")
	second, _ := background(t, h, "run", nextName, "--all", "--after", first)
	if st := core.Fold(readEvents(t, runDirOf(h, second))); st.After != first {
		t.Errorf("the chained run %+v, want it waiting for %s", st, first)
	}
	if st := core.Fold(waitRun(t, h, first, "the end", ended(core.EvRunFinished))); st.Status != core.RunFinished {
		t.Fatalf("the first run is %s (%s)\n%s", st.Status, st.Reason, dump(t, h))
	}
	evs := waitRun(t, h, second, "the end", ended(core.EvRunFinished, core.EvRunCancelled))
	st := core.Fold(evs)
	if st.Status != core.RunFinished {
		t.Fatalf("the chained run is %s (%s)\n%s", st.Status, st.Reason, dump(t, h))
	}
	if p := pkgState(st, "3.1"); p == nil || p.Status != core.PkgDone {
		t.Errorf("3.1: %+v, want done", p)
	}
	rc2 := runCheckout(h, chainPrefix)
	if d := checkoutEvent(t, evs); !samePath(d.Path, rc2) || d.Shared {
		t.Errorf("the chained run's run.checkout %+v, want %s, not shared", d, rc2)
	}
	// Each run's one integration session (integrate-1 of both plans) ran in that run's own run checkout.
	in := map[string]int{}
	for _, c := range callsOf(h, "integrate-1") {
		switch {
		case samePath(c.Cwd, rc2):
			in["chained"]++
		case samePath(c.Cwd, runCheckout(h, Prefix)):
			in["first"]++
		default:
			t.Errorf("an integration session ran in %s, which is neither run checkout", c.Cwd)
		}
	}
	if in["chained"] != 1 || in["first"] != 1 {
		t.Errorf("integrate-1 sessions by run checkout %v, want one in each", in)
	}
	if _, code := h.execGit("merge-base", "--is-ancestor", Feature, chainBranch); code != 0 {
		t.Errorf("%s is not merged into %s", Feature, chainBranch)
	}
	for _, f := range []string{"fake/1.1.txt", "fake/1.2.txt", "fake/2.1.txt", "fake/3.1.txt"} {
		if got := h.Git("ls-tree", "--name-only", chainBranch, f); got != f {
			t.Errorf("%s is not on %s", f, chainBranch)
		}
	}
	assertGone(t, h, runCheckout(h, Prefix))
	assertGone(t, h, rc2)
	assertUntouched(t, h, before, "after the chained runs")
}

// TestE2EV211TwoPrefixesAtOnce: a second plan of another prefix starts while the first runs, in the same
// repository, each in its own run checkout; both finish and the main checkout is the same (SPEC R2).
func TestE2EV211TwoPrefixesAtOnce(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	before := ownCheckout(t, h)
	h.Script("1.1", donePkg("1.1", Step{"sleep_ms": 2000}))
	putStored(t, h, storedName, storedPlanFiles())
	putStored(t, h, nextName, chainStoredFiles())

	first, _ := background(t, h, "run", storedName, "--all", "--detach")
	second, _ := background(t, h, "run", nextName, "--all", "--detach")
	firstEvs := waitRun(t, h, first, "the end", ended(core.EvRunFinished))
	secondEvs := waitRun(t, h, second, "the end", ended(core.EvRunFinished))
	for _, r := range []struct {
		id     string
		evs    []core.Event
		prefix string
	}{{first, firstEvs, Prefix}, {second, secondEvs, chainPrefix}} {
		st := core.Fold(r.evs)
		if st.Status != core.RunFinished {
			t.Fatalf("run %s is %s (%s)\n%s", r.id, st.Status, st.Reason, dump(t, h))
		}
		if d := checkoutEvent(t, r.evs); !samePath(d.Path, runCheckout(h, r.prefix)) || d.Shared {
			t.Errorf("run %s: run.checkout %+v, want %s, not shared", r.id, d, runCheckout(h, r.prefix))
		}
		assertGone(t, h, runCheckout(h, r.prefix))
	}
	// The second ran while the first did: its first session started before the first run finished.
	var firstEnd, secondStart time.Time
	for _, e := range firstEvs {
		if e.Type == core.EvRunFinished {
			firstEnd = e.Time
		}
	}
	for _, e := range secondEvs {
		if e.Type == core.EvSessionStarted && secondStart.IsZero() {
			secondStart = e.Time
		}
	}
	if secondStart.IsZero() || !secondStart.Before(firstEnd) {
		t.Errorf("the second run's first session at %v, the first run finished at %v: they did not run at the same time",
			secondStart, firstEnd)
	}
	for _, f := range []string{"fake/1.1.txt", "fake/1.2.txt", "fake/2.1.txt"} {
		if got := h.Git("ls-tree", "--name-only", Feature, f); got != f {
			t.Errorf("%s is not on %s", f, Feature)
		}
	}
	if got := h.Git("ls-tree", "--name-only", chainBranch, "fake/3.1.txt"); got != "fake/3.1.txt" {
		t.Errorf("fake/3.1.txt is not on %s", chainBranch)
	}
	if _, code := h.execGit("merge-base", "--is-ancestor", Feature, chainBranch); code == 0 {
		t.Errorf("%s holds %s: two runs of different prefixes are independent", chainBranch, Feature)
	}
	assertUntouched(t, h, before, "after two runs at once")
}

// TestE2EV211SharedMainCheckout: the feature branch checked out, clean, in the main checkout: the run works
// there as before v2.11, says so first, makes no run checkout and leaves the main checkout on the branch,
// clean. With an uncommitted change there it refuses, naming the folder, and changes nothing (SPEC R1).
func TestE2EV211SharedMainCheckout(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.write(filepath.Join(h.Repo, "README.md"), "# e2e repository\n\nAn uncommitted line.\n")
	head := h.Git("rev-parse", "HEAD")
	out, code := h.Run("run", Plan, "--all")
	if code == 0 || !strings.Contains(out+h.Stderr, h.Repo) ||
		!strings.Contains(out+h.Stderr, "switch that folder to another branch, then start again") {
		t.Errorf("a run on a branch checked out with changes in the main checkout: exit %d\n%s%s", code, out, h.Stderr)
	}
	if len(runDirs(h)) != 0 {
		t.Errorf("the refused start left a run in the store")
	}
	if _, err := os.Stat(runCheckout(h, Prefix)); !os.IsNotExist(err) {
		t.Errorf("the refused start made a run checkout (stat: %v)", err)
	}
	if st := h.Git("status", "--porcelain"); st != "M README.md" || h.Git("rev-parse", "HEAD") != head {
		t.Errorf("the refused start changed the main checkout: status %q", st)
	}
	h.Git("checkout", "-q", "--", "README.md")

	out = mustRun(t, h, 0, "run", Plan, "--all")
	if first := strings.SplitN(strings.TrimSpace(out), "\n", 2)[0]; !strings.Contains(out, Feature+" is checked out in your folder; the run works there") {
		t.Errorf("the shared run does not say it works in the main checkout (first line %q):\n%s", first, out)
	}
	assertFinished(t, h)
	if b := h.Git("branch", "--show-current"); b != Feature {
		t.Errorf("the main checkout is on %s, want %s", b, Feature)
	}
	_, evs := state(t, h)
	if d := checkoutEvent(t, evs); !samePath(d.Path, h.Repo) || !d.Shared || d.Created {
		t.Errorf("run.checkout %+v, want the main checkout %s, shared", d, h.Repo)
	}
	if _, err := os.Stat(runCheckout(h, Prefix)); !os.IsNotExist(err) {
		t.Errorf("a shared run made a run checkout (stat: %v)", err)
	}
	if _, err := os.Stat(h.Repo); err != nil {
		t.Errorf("the shared main checkout was removed: %v", err)
	}
	assertIntegrationsIn(t, h, h.Repo, "integrate-1", "integrate-2")
}
