package syncmain_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/syncmain"
)

// world is a bare remote, the main checkout cloned from it and a second clone that pushes to it.
type world struct {
	t                    *testing.T
	tmp, bare, main, alt string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("WAVEGO_HOME", filepath.Join(tmp, "wavego"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid"} {
		t.Setenv(k, v)
	}
	w := &world{t: t, tmp: tmp, bare: filepath.Join(tmp, "remote.git"), main: filepath.Join(tmp, "proj"), alt: filepath.Join(tmp, "alt")}
	w.git(tmp, "init", "-q", "--bare", "-b", "main", w.bare)
	w.git(tmp, "clone", "-q", w.bare, w.alt)
	w.commit(w.alt, "a.txt", "one")
	w.git(w.alt, "push", "-q", "origin", "main")
	w.git(tmp, "clone", "-q", w.bare, w.main)
	return w
}

func (w *world) git(dir string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// gitFails runs a git command that is expected to fail (a conflict).
func (w *world) gitFails(dir string, args ...string) {
	w.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if err := cmd.Run(); err == nil {
		w.t.Fatalf("git %v in %s: expected a failure", args, dir)
	}
}

func (w *world) write(dir, name, body string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) commit(dir, name, body string) {
	w.t.Helper()
	w.write(dir, name, body)
	w.git(dir, "add", name)
	w.git(dir, "commit", "-q", "-m", name+" "+body)
}

// pushAlt adds n commits on the remote's main.
func (w *world) pushAlt(n int) {
	w.t.Helper()
	for i := 0; i < n; i++ {
		w.commit(w.alt, "a.txt", "remote "+string(rune('a'+i)))
	}
	w.git(w.alt, "push", "-q", "origin", "main")
}

// snapshot is what a refusal must leave as it was: the files, the status, the branch, HEAD and the stash list.
func (w *world) snapshot() string {
	w.t.Helper()
	var b strings.Builder
	b.WriteString(w.git(w.main, "status", "--porcelain=v1", "--untracked-files=all") + "\n--\n")
	b.WriteString(w.git(w.main, "rev-parse", "HEAD") + "\n")
	b.WriteString(w.git(w.main, "branch", "--list", "--format=%(refname) %(objectname)") + "\n--\n")
	b.WriteString(w.git(w.main, "stash", "list") + "\n--\n")
	_ = filepath.Walk(w.main, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() && info.Name() == ".git" {
			return filepath.SkipDir
		}
		if !info.IsDir() {
			data, _ := os.ReadFile(p)
			b.WriteString(p + ":" + string(data))
		}
		return nil
	})
	return b.String()
}

func (w *world) sync(runs core.Store, branch string) (syncmain.Result, error) {
	w.t.Helper()
	repo, err := gitx.Open(w.main)
	if err != nil {
		w.t.Fatal(err)
	}
	return syncmain.Sync(context.Background(), repo, core.ExecRunner{}, runs, syncmain.Options{Branch: branch})
}

// fakeStore answers Runs and OpenRun; the rest of core.Store is never called by Sync.
type fakeStore struct {
	core.Store
	sums   []core.RunSummary
	states map[string]core.RunState
}

func (f *fakeStore) Runs(core.RunFilter) ([]core.RunSummary, error) { return f.sums, nil }

func (f *fakeStore) OpenRun(id string) (core.Run, error) {
	st, ok := f.states[id]
	if !ok {
		return nil, errors.New("no such run")
	}
	return fakeRun{id: id, st: st}, nil
}

type fakeRun struct {
	core.Run
	id string
	st core.RunState
}

func (r fakeRun) ID() string                    { return r.id }
func (r fakeRun) State() (core.RunState, error) { return r.st, nil }

func TestSyncMovesOffFeatureBranchAndFastForwards(t *testing.T) {
	w := newWorld(t)
	before := w.git(w.main, "rev-parse", "--short", "HEAD")
	w.git(w.main, "switch", "-q", "-c", "feat/x")
	w.commit(w.main, "b.txt", "feature")
	w.pushAlt(3)

	res, err := w.sync(&fakeStore{}, "")
	if err != nil {
		t.Fatal(err)
	}
	remote := w.git(w.main, "rev-parse", "--short", "origin/main")
	want := syncmain.Result{Branch: "main", MovedOff: "feat/x", Before: before, After: remote, Pulled: 3}
	if res != want {
		t.Fatalf("result %+v, want %+v", res, want)
	}
	if b := w.git(w.main, "branch", "--show-current"); b != "main" {
		t.Fatalf("on %s, want main", b)
	}
	if h := w.git(w.main, "rev-parse", "--short", "HEAD"); h != remote {
		t.Fatalf("HEAD %s, want %s", h, remote)
	}
	if txt := res.Text(); !strings.Contains(txt, "off feat/x") || !strings.Contains(txt, "pulled 3 commits") ||
		!strings.Contains(txt, before+" -> "+remote) {
		t.Fatalf("text %q", txt)
	}
	// The feature branch is untouched.
	if n := w.git(w.main, "rev-list", "--count", "main..feat/x"); n != "1" {
		t.Fatalf("feat/x has %s commits beyond main, want 1", n)
	}
}

func TestSyncAlreadyOnMain(t *testing.T) {
	w := newWorld(t)
	res, err := w.sync(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.MovedOff != "" || res.Pulled != 0 || res.Before != res.After || res.Branch != "main" {
		t.Fatalf("up to date: %+v", res)
	}
	if txt := res.Text(); !strings.Contains(txt, "already on main") || !strings.Contains(txt, "pulled 0 commits") {
		t.Fatalf("text %q", txt)
	}

	w.pushAlt(1)
	res, err = w.sync(&fakeStore{}, "main")
	if err != nil {
		t.Fatal(err)
	}
	if res.MovedOff != "" || res.Pulled != 1 || res.After != w.git(w.main, "rev-parse", "--short", "origin/main") {
		t.Fatalf("one behind: %+v", res)
	}
	if txt := res.Text(); !strings.Contains(txt, "already on main") || !strings.Contains(txt, "pulled 1 commit") {
		t.Fatalf("text %q", txt)
	}
}

func TestSyncCreatesMissingLocalBranch(t *testing.T) {
	w := newWorld(t)
	w.git(w.alt, "switch", "-q", "-c", "release")
	w.commit(w.alt, "r.txt", "release")
	w.git(w.alt, "push", "-q", "origin", "release")

	res, err := w.sync(&fakeStore{}, "release")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || res.MovedOff != "main" || res.Branch != "release" ||
		res.After != w.git(w.main, "rev-parse", "--short", "origin/release") {
		t.Fatalf("result %+v", res)
	}
	if up := w.git(w.main, "rev-parse", "--abbrev-ref", "release@{upstream}"); up != "origin/release" {
		t.Fatalf("upstream %s", up)
	}
	if b := w.git(w.main, "branch", "--show-current"); b != "release" {
		t.Fatalf("on %s", b)
	}
	if !strings.Contains(res.Text(), "created release") {
		t.Fatalf("text %q", res.Text())
	}
}

func TestSyncDefaultBranchFromRemoteHead(t *testing.T) {
	w := newWorld(t)
	w.git(w.alt, "switch", "-q", "-c", "trunk")
	w.commit(w.alt, "t.txt", "trunk")
	w.git(w.alt, "push", "-q", "origin", "trunk")
	w.git(w.main, "fetch", "-q", "origin")
	w.git(w.main, "remote", "set-head", "origin", "trunk")

	res, err := w.sync(&fakeStore{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Branch != "trunk" || !res.Created {
		t.Fatalf("result %+v", res)
	}
}

func TestSyncRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(w *world) core.Store
		want  []string
	}{
		{"tracked change", func(w *world) core.Store {
			w.write(w.main, "a.txt", "edited")
			return &fakeStore{}
		}, []string{"1 changed files", "a.txt"}},
		{"untracked file", func(w *world) core.Store {
			w.write(w.main, "new.txt", "new")
			return &fakeStore{}
		}, []string{"untracked", "new.txt"}},
		{"more than 20 paths", func(w *world) core.Store {
			for i := 0; i < 25; i++ {
				w.write(w.main, "n"+string(rune('a'+i))+".txt", "x")
			}
			return &fakeStore{}
		}, []string{"25 changed files", "and 5 more"}},
		{"merge in progress", func(w *world) core.Store {
			w.git(w.main, "switch", "-q", "-c", "side")
			w.commit(w.main, "a.txt", "side")
			w.git(w.main, "switch", "-q", "main")
			w.commit(w.main, "a.txt", "main")
			w.gitFails(w.main, "merge", "side")
			w.git(w.main, "checkout", "--theirs", "a.txt")
			w.git(w.main, "add", "a.txt")
			return &fakeStore{}
		}, []string{"a merge is in progress"}},
		{"rebase in progress", func(w *world) core.Store {
			w.git(w.main, "switch", "-q", "-c", "side")
			w.commit(w.main, "a.txt", "side")
			w.git(w.main, "switch", "-q", "main")
			w.commit(w.main, "a.txt", "main")
			w.gitFails(w.main, "rebase", "side")
			w.git(w.main, "checkout", "--theirs", "a.txt")
			w.git(w.main, "add", "a.txt")
			return &fakeStore{}
		}, []string{"a rebase is in progress"}},
		{"cherry-pick in progress", func(w *world) core.Store {
			w.git(w.main, "switch", "-q", "-c", "side")
			w.commit(w.main, "a.txt", "side")
			w.git(w.main, "switch", "-q", "main")
			w.commit(w.main, "a.txt", "main")
			w.gitFails(w.main, "cherry-pick", "side")
			w.git(w.main, "checkout", "--theirs", "a.txt")
			w.git(w.main, "add", "a.txt")
			return &fakeStore{}
		}, []string{"a cherry-pick is in progress"}},
		{"local commits", func(w *world) core.Store {
			w.commit(w.main, "l.txt", "local")
			w.git(w.main, "switch", "-q", "-c", "feat/y")
			w.pushAlt(1)
			return &fakeStore{}
		}, []string{"main has 1 local commits not on origin/main", "l.txt local", "never resets"}},
		{"shared run working", func(w *world) core.Store {
			return &fakeStore{
				sums: []core.RunSummary{{ID: "r1", Repo: w.main, Kind: "plan", Status: core.RunRunning}},
				states: map[string]core.RunState{
					"r1": {Checkout: core.CheckoutState{Path: w.main, Shared: true}},
				},
			}
		}, []string{"the run r1 (running) is working in the main folder"}},
		{"land working", func(w *world) core.Store {
			// A land records no checkout: it reads as working in the main checkout, shared.
			return &fakeStore{
				sums:   []core.RunSummary{{ID: "l1", Repo: w.main, Kind: "land", Status: core.RunDraining}},
				states: map[string]core.RunState{"l1": {}},
			}
		}, []string{"the land l1 (draining)"}},
		{"no remote", func(w *world) core.Store {
			w.git(w.main, "remote", "remove", "origin")
			return &fakeStore{}
		}, []string{"no remote"}},
		{"branch checked out elsewhere", func(w *world) core.Store {
			w.git(w.main, "switch", "-q", "-c", "feat/z")
			w.git(w.main, "worktree", "add", "-q", filepath.Join(w.tmp, "other"), "main")
			return &fakeStore{}
		}, []string{"main is checked out in", "other"}},
		{"branch not on the remote", func(w *world) core.Store {
			return &fakeStore{}
		}, []string{"origin has no branch nope"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			runs := c.setup(w)
			branch := ""
			if c.name == "branch not on the remote" {
				branch = "nope"
			}
			before := w.snapshot()
			res, err := w.sync(runs, branch)
			if err == nil {
				t.Fatalf("synced: %+v", res)
			}
			msg := err.Error()
			if !strings.Contains(msg, "sync refused, nothing was changed") {
				t.Fatalf("not a refusal: %v", err)
			}
			for _, s := range c.want {
				if !strings.Contains(msg, s) {
					t.Fatalf("error %q lacks %q", msg, s)
				}
			}
			if after := w.snapshot(); after != before {
				t.Fatalf("the folder changed:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// TestSyncNamesEveryFinding: changes and a working run are named in the same refusal.
func TestSyncNamesEveryFinding(t *testing.T) {
	w := newWorld(t)
	w.write(w.main, "new.txt", "x")
	runs := &fakeStore{
		sums:   []core.RunSummary{{ID: "r1", Repo: w.main, Status: core.RunWaiting}},
		states: map[string]core.RunState{"r1": {Checkout: core.CheckoutState{Path: w.main, Shared: true}}},
	}
	_, err := w.sync(runs, "")
	if err == nil || !strings.Contains(err.Error(), "new.txt") || !strings.Contains(err.Error(), "run r1") {
		t.Fatalf("error %v", err)
	}
}

// TestSyncIgnoresRunsElsewhere: a run in its own run checkout, an ended run in the main folder and a run of
// another repository do not stop a sync.
func TestSyncIgnoresRunsElsewhere(t *testing.T) {
	w := newWorld(t)
	w.pushAlt(1)
	runs := &fakeStore{
		sums: []core.RunSummary{
			{ID: "own", Repo: w.main, Status: core.RunRunning},
			{ID: "ended", Repo: w.main, Status: core.RunFinished},
			{ID: "stopped", Repo: w.main, Status: core.RunStopped},
			{ID: "other", Repo: filepath.Join(w.tmp, "elsewhere"), Status: core.RunRunning},
		},
		states: map[string]core.RunState{
			"own":     {Checkout: core.CheckoutState{Path: filepath.Join(w.tmp, "proj-x-run")}},
			"ended":   {Checkout: core.CheckoutState{Path: w.main, Shared: true}},
			"stopped": {Checkout: core.CheckoutState{Path: w.main, Shared: true}},
			"other":   {Checkout: core.CheckoutState{Path: filepath.Join(w.tmp, "elsewhere"), Shared: true}},
		},
	}
	res, err := w.sync(runs, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.Pulled != 1 {
		t.Fatalf("result %+v", res)
	}
}
