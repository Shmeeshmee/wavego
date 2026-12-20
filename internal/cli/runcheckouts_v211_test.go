package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/purge"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// noDocker answers that Docker is not there; gc then never asks it to remove compose projects.
type noDocker struct{ core.Docker }

func (noDocker) Available() bool { return false }

// seedRunCheckout adds the run checkout of prefix beside the main checkout dir, on feat/<prefix>, and a run of
// it in the store at home that worked there and ended with status; dirty leaves an untracked file in it.
func seedRunCheckout(t *testing.T, home, dir, prefix, status string, dirty bool) (path, id string) {
	t.Helper()
	repo, err := gitx.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	path = repo.RunCheckoutPath(prefix)
	t.Cleanup(func() { os.RemoveAll(path) })
	cmd := exec.Command("git", "worktree", "add", "-q", "-b", "feat/"+prefix, path, "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("worktree add: %v %s", err, out)
	}
	if dirty {
		if err := os.WriteFile(filepath.Join(path, "notes.txt"), []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.CreateRun(core.RunMeta{Project: "p", Repo: dir, PlanDir: "docs/x", Prefix: prefix, Feature: "feat/" + prefix})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), Project: "p", Repo: dir, Plan: "docs/x", Prefix: prefix,
			Feature: "feat/" + prefix}),
		core.NewEvent(core.EvRunCheckout, core.RunCheckoutData{Path: path, Created: true}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: status}),
	} {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	return path, r.ID()
}

// gitAway keeps git away from the real home directory.
func gitAway(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func gitBranchExists(t *testing.T, dir, branch string) bool {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "branch", "--list", branch).Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// TestGCRunCheckouts: gc removes the clean run checkout of a finished run and keeps, and lists, a dirty one
// and that of a stopped run; the main checkout and the branches stay (v2.11 SPEC R7).
func TestGCRunCheckouts(t *testing.T) {
	gitAway(t)
	old := purge.Docker
	purge.Docker = func() core.Docker { return noDocker{} }
	t.Cleanup(func() { purge.Docker = old })
	home := t.TempDir()
	dir := doctorRepoDir(t, "feat/x")
	clean, cleanID := seedRunCheckout(t, home, dir, "a", core.RunFinished, false)
	dirty, dirtyID := seedRunCheckout(t, home, dir, "b", core.RunFinished, true)
	stopped, _ := seedRunCheckout(t, home, dir, "c", core.RunStopped, false)

	out, errOut, code := gcRun(t, home, "--dry-run")
	if code != 0 || !strings.Contains(out, "would remove run checkout "+clean+" of run "+cleanID) ||
		!strings.Contains(out, "kept run checkout "+dirty+" of run "+dirtyID) || strings.Contains(out, stopped) {
		t.Fatalf("dry run: exit %d\n%s%s", code, out, errOut)
	}
	if _, err := os.Stat(clean); err != nil {
		t.Fatalf("dry run removed %s", clean)
	}

	out, errOut, code = gcRun(t, home)
	if code != 0 || !strings.Contains(out, "removed run checkout "+clean) || strings.Contains(out, "nothing to remove") {
		t.Fatalf("gc: exit %d\n%s%s", code, out, errOut)
	}
	if _, err := os.Stat(clean); err == nil {
		t.Errorf("%s stays", clean)
	}
	for _, p := range []string{dirty, stopped, filepath.Join(dir, "docs", "x", "RUN.tsv")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed", p)
		}
	}
	for _, b := range []string{"feat/a", "feat/b", "feat/c"} {
		if !gitBranchExists(t, dir, b) {
			t.Errorf("branch %s was deleted", b)
		}
	}
}

// TestDoctorRunCheckouts: in a repository with run checkouts, doctor's "run checkouts" line lists each with
// its run and state; without any there is no such line (TestDoctorAllOK).
func TestDoctorRunCheckouts(t *testing.T) {
	gitAway(t)
	env, _ := okEnv(t)
	a, aID := seedRunCheckout(t, env.Cfg.Home, env.Dir, "a", core.RunFinished, false)
	c, cID := seedRunCheckout(t, env.Cfg.Home, env.Dir, "c", core.RunStopped, true)
	l := lineOf(t, doctor(env), "run checkouts")
	for _, want := range []string{"2: ", a + " (run " + aID + ", finished)", c + " (run " + cID + ", stopped)"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("line %+v, want ok with %q", l, want)
		}
	}
	// A run checkout that is gone is not listed.
	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	if l := lineOf(t, doctor(env), "run checkouts"); strings.Contains(l.Text, a) || !strings.HasPrefix(l.Text, "1: ") {
		t.Errorf("line %+v after %s went", l, a)
	}
}
