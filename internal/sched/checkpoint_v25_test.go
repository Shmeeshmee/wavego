package sched

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
)

// ckRepo is the fake repository with real git status for the worktrees, which are real repositories, and an
// optional scripted log.
type ckRepo struct {
	*fakeRepo
	log []string
}

func (c ckRepo) Dirty(dir string) ([]string, []string, error) {
	if dir == "" {
		return c.fakeRepo.Dirty(dir)
	}
	g, err := gitx.Open(dir)
	if err != nil {
		return nil, nil, err
	}
	return g.Dirty("")
}

func (c ckRepo) Log(from, to string) ([]string, error) {
	if c.log != nil {
		return c.log, nil
	}
	return c.fakeRepo.Log(from, to)
}

// isolateGit keeps git away from the real home directory and the user's configuration.
func isolateGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@example.com")
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// ckWorld is a world whose package 1.1 has a real git worktree with a.txt and a .gitignore of *.log; calls
// records the checkpoints and container stops in order.
type ckWorld struct {
	*world
	wt    string
	repo  *ckRepo
	mu    sync.Mutex
	calls []string
}

func newCkWorld(t *testing.T) *ckWorld {
	t.Helper()
	isolateGit(t)
	w := &ckWorld{world: newWorld(t, "1.1", "2.1")}
	w.wt = w.world.repo.WorktreePath(prefix, "1.1")
	if err := os.MkdirAll(w.wt, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, w.wt, "init", "-q", "-b", "wt/tp/1.1")
	writeFile(t, filepath.Join(w.wt, "a.txt"), "a\n")
	writeFile(t, filepath.Join(w.wt, ".gitignore"), "*.log\n")
	git(t, w.wt, "add", "-A")
	git(t, w.wt, "commit", "-q", "-m", "base")
	w.world.repo.worktrees[w.wt] = true
	w.repo = &ckRepo{fakeRepo: w.world.repo}
	w.dock.onStop = func(string) { w.record("stop") }
	w.tune = func(d *Deps) {
		d.Repo = w.repo
		d.Checkpoint = func(dir, msg string) (string, bool, error) {
			w.record("checkpoint")
			return gitx.Checkpoint(dir, msg)
		}
	}
	return w
}

func (w *ckWorld) record(s string) { w.mu.Lock(); w.calls = append(w.calls, s); w.mu.Unlock() }

// edit changes a.txt, adds new.go and an ignored file in the worktree, as a session would.
func (w *ckWorld) edit() {
	_ = os.WriteFile(filepath.Join(w.wt, "a.txt"), []byte("changed\n"), 0o644)
	_ = os.WriteFile(filepath.Join(w.wt, "new.go"), []byte("package x\n"), 0o644)
	_ = os.WriteFile(filepath.Join(w.wt, "debug.log"), []byte("noise\n"), 0o644)
}

func (w *ckWorld) checkpoints() []core.PkgCheckpointData {
	var out []core.PkgCheckpointData
	for _, e := range w.events() {
		var d core.PkgCheckpointData
		if e.Type == core.EvPkgCheckpoint && e.Decode(&d) == nil {
			out = append(out, d)
		}
	}
	return out
}

func (w *ckWorld) finalized(id core.PackageID) core.PkgFinalizedData {
	var d core.PkgFinalizedData
	for _, e := range w.events() {
		if e.Type == core.EvPkgFinalized && e.Pkg == id {
			_ = e.Decode(&d)
		}
	}
	return d
}

// A stalled session with changed and new files leaves one checkpoint commit with the reason, ignored files
// not added, nothing pushed and the event written, made before its containers are stopped; the package is
// left at stage stalled with a reason that says the work is saved and how to continue.
func TestStalledSessionIsCheckpointed(t *testing.T) {
	w := newCkWorld(t)
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult {
		w.edit()
		return core.SessionResult{Timeout: "stall", Exit: -1, Signal: "SIGTERM"}
	}
	_ = w.wait(w.start(w.opts()))

	cps := w.checkpoints()
	if len(cps) != 1 {
		t.Fatalf("checkpoints %+v\n%s", cps, w.out.String())
	}
	head := git(t, w.wt, "rev-parse", "--short", "HEAD")
	if cp := cps[0]; cp.Pkg != "1.1" || cp.Commit != head || cp.Reason != core.StageStalled ||
		strings.Join(cp.Files, " ") != "a.txt new.go" {
		t.Errorf("checkpoint %+v, HEAD %s", cp, head)
	}
	if n := git(t, w.wt, "rev-list", "--count", "HEAD"); n != "2" {
		t.Errorf("%s commits, want the base and one checkpoint", n)
	}
	msg := git(t, w.wt, "log", "-1", "--format=%B")
	if !strings.HasPrefix(msg, "tp(1.1): "+gitx.CheckpointMarker+"stalled)") || !strings.Contains(msg, "timeout: stall") {
		t.Errorf("message %q", msg)
	}
	if files := git(t, w.wt, "show", "--name-only", "--format=", "HEAD"); strings.Contains(files, "debug.log") {
		t.Errorf("the ignored file was committed: %s", files)
	}
	if st := git(t, w.wt, "status", "--porcelain"); st != "" {
		t.Errorf("worktree not clean: %q", st)
	}
	if len(w.world.repo.pushes) != 0 {
		t.Errorf("pushed %v", w.world.repo.pushes)
	}
	if got := strings.Join(w.calls, " "); got != "checkpoint stop" {
		t.Errorf("calls %q, want the checkpoint before the containers stop", got)
	}
	f := w.finalized("1.1")
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageStalled || f.Commit != head ||
		!strings.Contains(f.Reason, "saved in the checkpoint "+head) || !strings.Contains(f.Reason, "wave_resume") {
		t.Errorf("finalized %+v", f)
	}
	st, _ := w.store.only(t).State()
	if p := st.Pkg("1.1"); p.Status != core.PkgLeft || p.Checkpoint != head {
		t.Errorf("state %+v", p)
	}
}

// A stalled session that changed nothing leaves no checkpoint and is failed at stage stalled.
func TestStalledSessionWithoutChangesNoCheckpoint(t *testing.T) {
	w := newCkWorld(t)
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult {
		_ = os.WriteFile(filepath.Join(w.wt, "only.log"), []byte("ignored\n"), 0o644)
		return core.SessionResult{Timeout: "stall", Exit: -1, Signal: "SIGTERM"}
	}
	_ = w.wait(w.start(w.opts()))
	if cps := w.checkpoints(); len(cps) != 0 {
		t.Errorf("checkpoints %+v", cps)
	}
	if n := git(t, w.wt, "rev-list", "--count", "HEAD"); n != "1" {
		t.Errorf("%s commits", n)
	}
	if slices.Contains(w.calls, "checkpoint") {
		t.Error("a checkpoint was attempted")
	}
	if f := w.finalized("1.1"); f.Verdict != core.VerdictFailed || f.Stage != core.StageStalled {
		t.Errorf("finalized %+v", f)
	}
}

// A session the owner stopped is checkpointed too, and the package is left at stage stopped.
func TestOwnerStopIsCheckpointed(t *testing.T) {
	w := newCkWorld(t)
	w.launc.gate = true
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult {
		w.edit()
		return core.SessionResult{}
	}
	ch := w.start(w.opts())
	until(t, "the session", func() bool { return w.launc.started() == 1 })
	w.ints <- Interrupt{By: "stop"}
	until(t, "draining", func() bool { return w.has(core.EvRunDraining) })
	w.ints <- Interrupt{By: "stop"}
	_ = w.wait(ch)
	cps := w.checkpoints()
	if len(cps) != 1 || cps[0].Reason != core.StageStopped {
		t.Fatalf("checkpoints %+v", cps)
	}
	if f := w.finalized("1.1"); f.Verdict != core.VerdictLeft || f.Stage != core.StageStopped {
		t.Errorf("finalized %+v", f)
	}
	if got := strings.Join(w.calls, " "); got != "checkpoint stop" {
		t.Errorf("calls %q", got)
	}
}

// The verify step accepts a branch that ends at a checkpoint only with a report that says done.
func TestVerifyCheckpointNeedsDoneReport(t *testing.T) {
	for _, c := range []struct {
		name, report string
		want         string
	}{
		{"done", "STATUS: done", core.PkgDone},
		{"no report", "", core.PkgLeft},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newCkWorld(t)
			w.repo.log = []string{"c1.1 tp(1.1): " + gitx.CheckpointMarker + "stalled)", "b1 tp(1.1): part"}
			w.launc.scripts["1.1"] = func(s core.SessionSpec) core.SessionResult {
				if c.report != "" {
					writeReport(s, c.report)
				}
				return core.SessionResult{}
			}
			_ = w.wait(w.start(Options{PlanDir: planDir, All: true}))
			st, _ := w.store.only(t).State()
			if p := st.Pkg("1.1"); p.Status != c.want {
				t.Fatalf("1.1 is %s (%s: %s), want %s", p.Status, p.Stage, p.Reason, c.want)
			}
			if c.want == core.PkgLeft {
				if f := w.finalized("1.1"); f.Stage != core.StageVerify || !strings.Contains(f.Reason, "checkpoint") {
					t.Errorf("finalized %+v", f)
				}
			}
		})
	}
}

// Without a checkpoint at the head, a branch with no report still passes as before v2.5.
func TestVerifyWithoutCheckpointUnchanged(t *testing.T) {
	w := newCkWorld(t)
	w.launc.scripts["1.1"] = func(core.SessionSpec) core.SessionResult { return core.SessionResult{} }
	_ = w.wait(w.start(w.opts()))
	st, _ := w.store.only(t).State()
	if p := st.Pkg("1.1"); p.Status != core.PkgDone {
		t.Errorf("1.1 is %s (%s)", p.Status, p.Reason)
	}
}

// A resume continues a left package whose branch has commits beyond the base: a new session, a brief with
// "Continue from here" holding the reason, the log, the files and the previous report, and no reset.
func TestResumeContinuesCheckpointedPackage(t *testing.T) {
	w := newWorld(t, "1.1", "2.1")
	runner := &core.FakeRunner{}
	runner.On("git diff --name-only base000 wt/tp/1.1", core.Response{Stdout: "a.txt\nnew.go\n"})
	w.tune = func(d *Deps) { d.Runner = runner }
	w.repo.worktrees[w.repo.WorktreePath(prefix, "1.1")] = true
	r := w.store.add(t,
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: "old", Prefix: prefix, Plan: planDir, Feature: feature, PID: 99,
			Batches: [][]core.PackageID{{"1.1"}, {"2.1"}}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}, BaseHead: "base000"}),
		ev(core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l"}),
		ev(core.EvPkgAdmitted, 1, "1.1", core.PkgAdmittedData{}),
		ev(core.EvSessionStarted, 1, "1.1", core.SessionStartedData{SessionID: "s1"}),
		ev(core.EvPkgCheckpoint, 1, "1.1", core.PkgCheckpointData{Pkg: "1.1", Commit: "cp1", Reason: core.StageStalled,
			Files: []string{"a.txt", "new.go"}}),
		ev(core.EvPkgFinalized, 1, "1.1", core.PkgFinalizedData{Verdict: core.VerdictLeft, Stage: core.StageStalled,
			Reason: "timeout: stall" + savedNote + "cp1 on wt/tp/1.1; continue it with wave_resume", Commit: "cp1"}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "1.1 left"}),
	)
	writeFile(t, filepath.Join(r.Dir(), "packages", "1.1", "report.md"), "PACKAGE: 1.1\nSTATUS: stopped\nhalf done\n")
	if err := Resume(t.Context(), w.deps(), r.ID(), Options{}); err != nil {
		t.Fatalf("resume: %v\n%s", err, w.out.String())
	}
	specs := w.specsOf("1.1")
	if len(specs) != 1 || specs[0].ResumeID != "" || specs[0].SessionID == "" {
		t.Fatalf("1.1 specs %+v", specs)
	}
	b := readBrief(t, r, "1.1")
	for _, want := range []string{"## Continue from here", "stalled: timeout: stall", "m1 merge", "m2 merge",
		"- `a.txt`", "- `new.go`", "> STATUS: stopped", "> half done", "do not redo the committed ones"} {
		if !strings.Contains(b, want) {
			t.Errorf("the brief lacks %q:\n%s", want, b)
		}
	}
	if strings.Contains(b, "wave_resume") || strings.Contains(b, "## This is a resume") {
		t.Errorf("the brief repeats the stop note or the resume section:\n%s", b)
	}
	if len(w.repo.resets) != 0 {
		t.Errorf("the branch was reset: %v", w.repo.resets)
	}
	st, _ := w.store.only(t).State()
	if p := st.Pkg("1.1"); p.Status != core.PkgDone {
		t.Errorf("1.1 is %s (%s)", p.Status, p.Reason)
	}
}
