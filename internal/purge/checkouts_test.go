package purge

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// fakeDocker records the compose projects it is asked to remove; nothing else of it is used.
type fakeDocker struct {
	core.Docker
	removed []string
}

func (d *fakeDocker) Available() bool { return true }
func (d *fakeDocker) Remove(worktree, mainCheckout string) (int, int, int, error) {
	d.removed = append(d.removed, worktree+" of "+mainCheckout)
	return 0, 0, 0, nil
}

// checkoutWorld has, beside the main checkout, a clean run checkout of a finished run (a), a dirty one of a
// finished run (b), one of a stopped run (d), and a finished run (c) that worked in the main checkout, shared.
type checkoutWorld struct {
	*env
	clean, dirty, stopped string
	runs                  map[string]core.Run
	dock                  *fakeDocker
}

func newCheckoutWorld(t *testing.T) *checkoutWorld {
	e := newEnv(t)
	w := &checkoutWorld{env: e, runs: map[string]core.Run{}, dock: &fakeDocker{}}
	old := Docker
	Docker = func() core.Docker { return w.dock }
	t.Cleanup(func() { Docker = old })
	add := func(prefix, status string, shared bool) string {
		path := e.repo.RunCheckoutPath(prefix)
		if shared {
			path = e.dir
		} else {
			tgit(t, e.dir, "worktree", "add", "-q", "-b", "feat/"+prefix, path, "main")
		}
		r := e.newRun(prefix, []core.PackageID{"1.1"}, false)
		e.emit(r, core.EvRunCheckout, 0, "", core.RunCheckoutData{Path: path, Created: !shared, Shared: shared})
		e.emit(r, core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: status == core.RunFinished})
		e.emit(r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: status})
		w.runs[prefix] = r
		return path
	}
	w.clean = add("a", core.RunFinished, false)
	w.dirty = add("b", core.RunFinished, false)
	write(t, filepath.Join(w.dirty, "notes.txt"), "mine\n")
	add("c", core.RunFinished, true)
	w.stopped = add("d", core.RunStopped, false)
	return w
}

func TestRunCheckoutsLists(t *testing.T) {
	w := newCheckoutWorld(t)
	got, err := RunCheckouts(w.st, w.dir)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, c := range got {
		lines = append(lines, c.Path+" "+c.Run+" "+c.Status)
	}
	want := []string{w.clean + " " + w.runs["a"].ID() + " finished", w.dirty + " " + w.runs["b"].ID() + " finished",
		w.stopped + " " + w.runs["d"].ID() + " stopped"}
	if !slices.Equal(lines, want) {
		t.Fatalf("run checkouts\n%v\nwant\n%v", lines, want)
	}
}

func TestCheckoutsDryRun(t *testing.T) {
	w := newCheckoutWorld(t)
	var out bytes.Buffer
	res, err := Checkouts(w.rec, w.st, "", true, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Checkouts, []string{w.clean}) || !slices.Equal(res.KeptCheckouts, []string{w.dirty}) {
		t.Fatalf("result %+v\n%s", res, out.String())
	}
	if !strings.Contains(out.String(), "would remove run checkout "+w.clean) {
		t.Errorf("output:\n%s", out.String())
	}
	for _, p := range []string{w.clean, w.dirty, w.stopped} {
		if !exists(p) {
			t.Errorf("dry run removed %s", p)
		}
	}
	if len(w.dock.removed) != 0 {
		t.Errorf("dry run removed compose projects %v", w.dock.removed)
	}
	for _, l := range w.rec.Lines() {
		if strings.Contains(l, "worktree remove") {
			t.Errorf("dry run ran %q", l)
		}
	}
}

// TestSweepRunCheckouts: purge removes the clean run checkout of a finished run and its compose projects, keeps
// and lists the dirty one, leaves the stopped run's and never touches the shared main checkout; the branches
// stay.
func TestSweepRunCheckouts(t *testing.T) {
	w := newCheckoutWorld(t)
	var out bytes.Buffer
	res, err := Sweep(w.rec, w.repo, w.st, nil, false, false, &out)
	if err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if exists(w.clean) {
		t.Errorf("clean run checkout stays:\n%s", text)
	}
	for _, p := range []string{w.dirty, filepath.Join(w.dirty, "notes.txt"), w.stopped, filepath.Join(w.dir, "a.txt")} {
		if !exists(p) {
			t.Errorf("%s was removed:\n%s", p, text)
		}
	}
	for _, want := range []string{"removed run checkout " + w.clean + " of run " + w.runs["a"].ID(),
		"kept run checkout " + w.dirty + " of run " + w.runs["b"].ID() + ": 1 uncommitted file(s) (notes.txt)"} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, w.stopped) {
		t.Errorf("output names the stopped run's checkout:\n%s", text)
	}
	if !slices.Equal(res.Checkouts, []string{w.clean}) || !slices.Equal(res.KeptCheckouts, []string{w.dirty}) || len(res.Warnings) != 0 {
		t.Fatalf("result %+v", res)
	}
	if !slices.Equal(w.dock.removed, []string{w.clean + " of " + w.dir}) {
		t.Errorf("compose projects removed %v", w.dock.removed)
	}
	for _, b := range []string{"feat/a", "feat/b", "feat/d"} {
		if !w.hasBranch(b) {
			t.Errorf("branch %s was deleted", b)
		}
	}
	noForce(t, w.rec)

	// The kept one goes once it is clean.
	tgit(t, w.dirty, "add", "-A")
	tgit(t, w.dirty, "commit", "-q", "-m", "notes")
	out.Reset()
	if res, err := Checkouts(w.rec, w.st, w.dir, false, &out); err != nil || !slices.Equal(res.Checkouts, []string{w.dirty}) || exists(w.dirty) {
		t.Fatalf("second pass: %v %+v\n%s", err, res, out.String())
	}
}
