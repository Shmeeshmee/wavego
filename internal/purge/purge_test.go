package purge

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// recorder runs tools for real and records every command line.
type recorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *recorder) Run(ctx context.Context, dir, name string, args ...string) (string, string, int, error) {
	r.mu.Lock()
	r.lines = append(r.lines, strings.TrimSpace(name+" "+strings.Join(args, " ")))
	r.mu.Unlock()
	return core.ExecRunner{}.Run(ctx, dir, name, args...)
}

func (r *recorder) Lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines...)
}

// noForce fails the test when a git command purge ran could force or reset.
func noForce(t *testing.T, rec *recorder) {
	t.Helper()
	for _, l := range rec.Lines() {
		for _, bad := range []string{" -D", "--force", "reset"} {
			if strings.Contains(l, bad) {
				t.Errorf("purge ran %q", l)
			}
		}
	}
}

// fakePub answers Merged from a map of URLs.
type fakePub struct{ merged map[string]bool }

func (p fakePub) Open(core.PRRequest) (core.PRResult, error) { return core.PRResult{}, nil }
func (p fakePub) Merged(url string) (bool, error)            { return p.merged[url], nil }

type env struct {
	t    *testing.T
	tmp  string
	dir  string
	repo core.Repo
	rec  *recorder
	st   core.Store
}

func tgit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// newEnv makes <tmp>/proj on branch feat/p with docs/x tracked, a store in <tmp>/wavego, and keeps git and
// wavego away from the real home directory.
func newEnv(t *testing.T) *env {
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
	t.Setenv(EnvClaudeProjects, filepath.Join(tmp, "claude-projects"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@example.com")
	}
	dir := filepath.Join(tmp, "proj")
	write(t, filepath.Join(dir, "a.txt"), "a\n")
	write(t, filepath.Join(dir, "docs", "x", "SPEC.md"), "spec\n")
	write(t, filepath.Join(dir, "docs", "x", "sub", "RUN.tsv"), "# prefix: p\n")
	tgit(t, dir, "init", "-q", "-b", "main")
	tgit(t, dir, "add", "-A")
	tgit(t, dir, "commit", "-q", "-m", "init")
	tgit(t, dir, "checkout", "-q", "-b", "feat/p")
	rec := &recorder{}
	repo, err := gitx.OpenWith(dir, rec)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(tmp, "wavego"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &env{t: t, tmp: tmp, dir: repo.Root(), repo: repo, rec: rec, st: st}
}

func (e *env) emit(r core.Run, typ string, batch int, pkg core.PackageID, data any) {
	e.t.Helper()
	ev := core.NewEvent(typ, data)
	ev.Batch, ev.Pkg = batch, pkg
	if err := r.Emit(ev); err != nil {
		e.t.Fatal(err)
	}
}

// newRun creates a run of prefix with one batch of pkgs, all done; finished adds run.finished, else the run is
// left running.
func (e *env) newRun(prefix string, pkgs []core.PackageID, finished bool) core.Run {
	e.t.Helper()
	r, err := e.st.CreateRun(core.RunMeta{Repo: e.dir, PlanDir: "docs/x", Prefix: prefix, Feature: "feat/p"})
	if err != nil {
		e.t.Fatal(err)
	}
	e.emit(r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: "proj", Repo: e.dir, Plan: "docs/x",
		Prefix: prefix, Feature: "feat/p", Batches: [][]core.PackageID{pkgs}})
	e.emit(r, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: pkgs, BaseHead: "0000"})
	for _, id := range pkgs {
		e.emit(r, core.EvPkgFinalized, 1, id, core.PkgFinalizedData{Verdict: core.VerdictDone})
	}
	if finished {
		e.emit(r, core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true})
		e.emit(r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	}
	return r
}

func (e *env) state(r core.Run) core.RunState {
	e.t.Helper()
	s, err := r.State()
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

// branch creates name at a new commit on top of feat/p; merged fast-forwards feat/p to it.
func (e *env) branch(name string, merged bool) {
	e.t.Helper()
	tgit(e.t, e.dir, "checkout", "-q", "-b", name, "feat/p")
	write(e.t, filepath.Join(e.dir, strings.ReplaceAll(name, "/", "_")+".txt"), name+"\n")
	tgit(e.t, e.dir, "add", "-A")
	tgit(e.t, e.dir, "commit", "-q", "-m", name)
	tgit(e.t, e.dir, "checkout", "-q", "feat/p")
	if merged {
		tgit(e.t, e.dir, "merge", "-q", "--ff-only", name)
	}
}

func (e *env) hasBranch(name string) bool {
	return tgit(e.t, e.dir, "branch", "--list", name) != ""
}

func TestPlanDocs(t *testing.T) {
	e := newEnv(t)
	r := e.newRun("p", []core.PackageID{"1.1"}, false)
	before := tgit(t, e.dir, "rev-parse", "--short", "HEAD")
	commit, warning, err := PlanDocs(e.rec, e.repo, r, &core.Plan{Dir: "docs/x", Prefix: "p"})
	if err != nil || warning != "" || commit == "" {
		t.Fatalf("commit %q warning %q err %v", commit, warning, err)
	}
	if got := tgit(t, e.dir, "rev-parse", "--short", "HEAD"); got != commit {
		t.Fatalf("HEAD %s, commit %s", got, commit)
	}
	if got := tgit(t, e.dir, "rev-parse", "--short", "HEAD~1"); got != before {
		t.Fatalf("more than one commit: HEAD~1 is %s, want %s", got, before)
	}
	if got := tgit(t, e.dir, "log", "-1", "--format=%s"); got != "p(purge): remove docs/x" {
		t.Fatalf("message %q", got)
	}
	changed := tgit(t, e.dir, "show", "--name-status", "--format=", "HEAD")
	if changed != "D\tdocs/x/SPEC.md\nD\tdocs/x/sub/RUN.tsv" {
		t.Fatalf("the commit changes:\n%s", changed)
	}
	if exists(filepath.Join(e.dir, "docs", "x")) {
		t.Fatal("docs/x is still there")
	}
	b, err := os.ReadFile(filepath.Join(r.Dir(), "plan", "sub", "RUN.tsv"))
	if err != nil || string(b) != "# prefix: p\n" {
		t.Fatalf("archive: %q %v", b, err)
	}
	if !exists(filepath.Join(r.Dir(), "plan", "SPEC.md")) {
		t.Fatal("SPEC.md not archived")
	}
	if s := tgit(t, e.dir, "status", "--porcelain"); s != "" {
		t.Fatalf("tree not clean:\n%s", s)
	}
	noForce(t, e.rec)
}

func TestPlanDocsRefuses(t *testing.T) {
	cases := map[string]func(e *env) string{
		"modified": func(e *env) string {
			write(e.t, filepath.Join(e.dir, "docs", "x", "SPEC.md"), "changed\n")
			return "docs/x"
		},
		"untracked file": func(e *env) string {
			write(e.t, filepath.Join(e.dir, "docs", "x", "NOTES.md"), "new\n")
			return "docs/x"
		},
		"untracked folder": func(e *env) string {
			write(e.t, filepath.Join(e.dir, "docs", "y", "SPEC.md"), "y\n")
			return "docs/y"
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			r := e.newRun("p", []core.PackageID{"1.1"}, false)
			dir := setup(e)
			before := tgit(t, e.dir, "rev-parse", "HEAD")
			commit, warning, err := PlanDocs(e.rec, e.repo, r, &core.Plan{Dir: dir, Prefix: "p"})
			if err != nil || commit != "" || warning == "" {
				t.Fatalf("commit %q warning %q err %v", commit, warning, err)
			}
			if tgit(t, e.dir, "rev-parse", "HEAD") != before {
				t.Fatal("a commit was made")
			}
			if !exists(filepath.Join(e.dir, dir, "SPEC.md")) || exists(filepath.Join(r.Dir(), "plan")) {
				t.Fatal("the folder was touched or archived")
			}
		})
	}
}

func TestAfterRunBranches(t *testing.T) {
	e := newEnv(t)
	e.branch("wt/p/1.1", true)
	e.branch("wt/p/1.2", false)
	e.branch("wt/other/1.1", true)
	r := e.newRun("p", []core.PackageID{"1.1", "1.2"}, true)
	res, err := AfterRun(e.rec, e.repo, r, e.state(r), Options{Transcripts: TranscriptsKeep, Branches: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Branches, []string{"wt/p/1.1"}) {
		t.Fatalf("branches %v warnings %v", res.Branches, res.Warnings)
	}
	if e.hasBranch("wt/p/1.1") || !e.hasBranch("wt/p/1.2") || !e.hasBranch("wt/other/1.1") {
		t.Fatal("wrong branches deleted")
	}
	if !slices.Contains(e.rec.Lines(), "git -C "+e.dir+" worktree prune") {
		t.Fatalf("no worktree prune in %v", e.rec.Lines())
	}
	noForce(t, e.rec)
}

func TestAfterRunNotDone(t *testing.T) {
	e := newEnv(t)
	e.branch("wt/p/1.1", true)
	r := e.newRun("p", []core.PackageID{"1.1"}, false) // batch 1 never finished
	write(t, filepath.Join(r.Dir(), "packages", "1.1", "stream.jsonl"), "x\n")
	e.emit(r, core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: false})
	calls := len(e.rec.Lines())
	res, err := AfterRun(e.rec, e.repo, r, e.state(r), Options{Transcripts: TranscriptsFinish, Branches: true})
	if err != nil || len(res.Branches) != 0 || res.Files != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if !e.hasBranch("wt/p/1.1") || !exists(filepath.Join(r.Dir(), "packages", "1.1", "stream.jsonl")) {
		t.Fatal("something was removed")
	}
	if got := e.rec.Lines()[calls:]; len(got) != 0 {
		t.Fatalf("git ran: %v", got)
	}
}

// seedFiles writes a run's session files and returns the paths that must go and that must stay, and the bytes
// of those that go.
func seedFiles(t *testing.T, e *env, r core.Run) (gone, stay []string, bytes int64) {
	t.Helper()
	pkg := filepath.Join(r.Dir(), "packages", "1.1")
	bat := filepath.Join(r.Dir(), "batches", "1")
	put := func(path, content string, goes bool) {
		write(t, path, content)
		if goes {
			gone = append(gone, path)
			bytes += int64(len(content))
		} else {
			stay = append(stay, path)
		}
	}
	for i, name := range sessionFiles {
		put(filepath.Join(pkg, name), strings.Repeat("p", 10+i), true)
	}
	put(filepath.Join(bat, "stream.jsonl"), "batch stream", true)
	put(filepath.Join(bat, "stderr.log"), "batch err", true)
	for _, name := range []string{"report.md", "result.json"} {
		put(filepath.Join(pkg, name), "keep "+name, false)
	}
	put(filepath.Join(bat, "report.md"), "batch report", false)
	put(filepath.Join(bat, "prompt.md"), "batch prompt", false)
	put(filepath.Join(pkg, "checks", "1-go-test.log"), "FAIL\n", false)
	put(filepath.Join(pkg, "checks", "2-go-test.log"), "ok all fine\n", true)
	put(filepath.Join(pkg, "checks", "3-unknown.log"), "no event names me\n", false)
	put(filepath.Join(bat, "checks", "1-make.log"), "ok make\n", true)
	put(filepath.Join(bat, "checks", "2-make.log"), "FAIL make\n", false)
	put(filepath.Join(r.Dir(), "RUN-REPORT.md"), "report", false)

	check := func(batch int, id core.PackageID, log string, ok bool) {
		e.emit(r, core.EvCheckFinished, batch, id, core.CheckFinishedData{Name: "c", OK: ok, Log: log})
	}
	check(1, "1.1", filepath.Join(pkg, "checks", "1-go-test.log"), false)
	check(1, "1.1", filepath.Join(pkg, "checks", "2-go-test.log"), true)
	check(1, core.IntegrationPkg(1), "checks/2-make.log", false)
	// The passing integration check is only in the copied session file.
	ev := core.NewEvent(core.EvCheckFinished, core.CheckFinishedData{Name: "make", OK: true, Log: filepath.Join(bat, "checks", "1-make.log")})
	line, _ := ev.MarshalJSON()
	write(t, filepath.Join(bat, "checks", "events.jsonl.copied"), string(line)+"\n")
	stay = append(stay, filepath.Join(bat, "checks", "events.jsonl.copied"), filepath.Join(r.Dir(), "events.jsonl"))
	return gone, stay, bytes
}

func TestTranscripts(t *testing.T) {
	e := newEnv(t)
	r := e.newRun("p", []core.PackageID{"1.1"}, true)
	gone, stay, want := seedFiles(t, e, r)
	files, bytes, err := Transcripts(r, e.state(r))
	if err != nil {
		t.Fatal(err)
	}
	if files != len(gone) || bytes != want {
		t.Fatalf("files %d bytes %d, want %d and %d", files, bytes, len(gone), want)
	}
	for _, p := range gone {
		if exists(p) {
			t.Errorf("%s is still there", p)
		}
	}
	for _, p := range stay {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
}

func TestTranscriptsLiveRun(t *testing.T) {
	e := newEnv(t)
	r := e.newRun("p", nil, false)
	e.emit(r, core.EvPkgQueued, 1, "1.1", core.PkgQueuedData{Lease: "l"})
	write(t, filepath.Join(r.Dir(), "packages", "1.1", "stream.jsonl"), "x")
	if n, _, err := Transcripts(r, e.state(r)); err == nil || n != 0 {
		t.Fatalf("n %d err %v", n, err)
	}
}

func TestAfterRunTranscripts(t *testing.T) {
	e := newEnv(t)
	r := e.newRun("p", []core.PackageID{"1.1"}, true)
	gone, _, want := seedFiles(t, e, r)
	res, err := AfterRun(e.rec, e.repo, r, e.state(r), Options{Transcripts: TranscriptsFinish})
	if err != nil || res.Files != len(gone) || res.Bytes != want {
		t.Fatalf("%+v %v", res, err)
	}
	r2 := e.newRun("q", []core.PackageID{"1.1"}, true)
	for _, mode := range []string{TranscriptsRead, TranscriptsKeep} {
		write(t, filepath.Join(r2.Dir(), "packages", "1.1", "stream.jsonl"), "x")
		res, err := AfterRun(e.rec, e.repo, r2, e.state(r2), Options{Transcripts: mode})
		if err != nil || res.Files != 0 || !exists(filepath.Join(r2.Dir(), "packages", "1.1", "stream.jsonl")) {
			t.Fatalf("%s: %+v %v", mode, res, err)
		}
	}
}

// sweepEnv seeds a finished run of prefix p and a running run of prefix q with leftovers of every kind.
type sweepWorld struct {
	*env
	done, busy           core.Run
	doneFiles, busyFiles []string
	stale, wavegoP       string
	wavegoQ              string
	pub                  fakePub
}

func newSweepWorld(t *testing.T) *sweepWorld {
	e := newEnv(t)
	w := &sweepWorld{env: e}
	e.branch("wt/p/1.1", true)
	e.branch("wt/p/1.2", false)
	e.branch("wt/q/2.1", true)
	e.branch("pr/p/batch-1", true)
	e.branch("pr/p/batch-2", true)
	w.done = e.newRun("p", []core.PackageID{"1.1", "1.2", "1.3"}, true)
	e.emit(w.done, core.EvPROpened, 0, "", core.PROpenedData{Mode: core.PRBatch, URL: "https://x/pull/1", Head: "pr/p/batch-1"})
	e.emit(w.done, core.EvPROpened, 0, "", core.PROpenedData{Mode: core.PRBatch, URL: "https://x/pull/2", Head: "pr/p/batch-2"})
	w.pub = fakePub{merged: map[string]bool{"https://x/pull/1": true}}
	w.busy = e.newRun("q", []core.PackageID{"2.1"}, false)
	for _, r := range []core.Run{w.done, w.busy} {
		p := filepath.Join(r.Dir(), "packages", string(e.state(r).Batches[0].Packages[0].ID), "stream.jsonl")
		write(t, p, "stream")
		if r == w.done {
			w.doneFiles = append(w.doneFiles, p)
		} else {
			w.busyFiles = append(w.busyFiles, p)
		}
	}
	// A worktree folder git no longer knows, for package 1.3 of the finished run.
	w.stale = e.repo.WorktreePath("p", "1.3")
	write(t, filepath.Join(w.stale, ".git"), "gitdir: /nowhere\n")
	write(t, filepath.Join(w.stale, "file.txt"), "12345")
	w.wavegoP = filepath.Join(e.repo.CommonDir(), "wavego", "p")
	w.wavegoQ = filepath.Join(e.repo.CommonDir(), "wavego", "q")
	write(t, filepath.Join(w.wavegoP, "lock"), "")
	write(t, filepath.Join(w.wavegoQ, "lock"), "")
	return w
}

func TestSweepDryRun(t *testing.T) {
	w := newSweepWorld(t)
	var out bytes.Buffer
	res, err := Sweep(w.rec, w.repo, w.st, w.pub, true, true, &out)
	if err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"would remove branch wt/p/1.1", "would remove branch pr/p/batch-1", w.stale,
		w.wavegoP, w.doneFiles[0], "skipped run " + w.busy.ID()} {
		if !strings.Contains(text, want) {
			t.Errorf("output lacks %q:\n%s", want, text)
		}
	}
	for _, not := range []string{"wt/p/1.2", "wt/q/2.1", "pr/p/batch-2", w.wavegoQ, w.busyFiles[0]} {
		if strings.Contains(text, not) {
			t.Errorf("output names %q:\n%s", not, text)
		}
	}
	sort.Strings(res.Branches)
	if !slices.Equal(res.Branches, []string{"pr/p/batch-1", "wt/p/1.1"}) {
		t.Fatalf("branches %v", res.Branches)
	}
	for _, b := range []string{"wt/p/1.1", "wt/p/1.2", "wt/q/2.1", "pr/p/batch-1", "pr/p/batch-2"} {
		if !w.hasBranch(b) {
			t.Errorf("dry run deleted %s", b)
		}
	}
	for _, p := range []string{w.stale, w.wavegoP, w.wavegoQ, w.doneFiles[0], w.busyFiles[0]} {
		if !exists(p) {
			t.Errorf("dry run removed %s", p)
		}
	}
	for _, l := range w.rec.Lines() {
		for _, verb := range []string{" branch -d", " worktree prune", " rm ", " commit"} {
			if strings.Contains(l, verb) {
				t.Errorf("dry run ran %q", l)
			}
		}
	}
	noForce(t, w.rec)
}

func TestSweep(t *testing.T) {
	w := newSweepWorld(t)
	var out bytes.Buffer
	res, err := Sweep(w.rec, w.repo, w.st, w.pub, false, true, &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"wt/p/1.1", "pr/p/batch-1"} {
		if w.hasBranch(b) {
			t.Errorf("%s stays:\n%s", b, out.String())
		}
	}
	for _, b := range []string{"wt/p/1.2", "wt/q/2.1", "pr/p/batch-2"} {
		if !w.hasBranch(b) {
			t.Errorf("%s was deleted", b)
		}
	}
	for _, p := range []string{w.stale, w.wavegoP, w.doneFiles[0]} {
		if exists(p) {
			t.Errorf("%s stays", p)
		}
	}
	for _, p := range []string{w.wavegoQ, w.busyFiles[0]} {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
	// The stale folder (5 + 17 bytes), the stream (6) and the lock (0).
	if want := int64(5 + len("gitdir: /nowhere\n") + 6); res.Bytes != want {
		t.Errorf("bytes %d, want %d", res.Bytes, want)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings %v", res.Warnings)
	}
	noForce(t, w.rec)

	out.Reset()
	if _, err := Sweep(w.rec, w.repo, w.st, w.pub, false, true, &out); err != nil || !strings.Contains(out.String(), "nothing to remove") {
		t.Fatalf("second sweep: %v\n%s", err, out.String())
	}
}

func TestSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.5 KiB", 3 << 20: "3.0 MiB", 5 << 30: "5.0 GiB"} {
		if got := Size(n); got != want {
			t.Errorf("Size(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestSweepClaudeTranscripts(t *testing.T) {
	e := newEnv(t)
	root := os.Getenv(EnvClaudeProjects)
	done := e.newRun("p", []core.PackageID{"1.1"}, false)
	e.emit(done, core.EvSessionStarted, 1, "1.1", core.SessionStartedData{Kind: "package", SessionID: "sid-done"})
	e.emit(done, core.EvBatchFinished, 1, "", core.BatchFinishedData{OK: true})
	e.emit(done, core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished})
	busy := e.newRun("q", []core.PackageID{"2.1"}, false)
	e.emit(busy, core.EvSessionStarted, 1, "2.1", core.SessionStartedData{Kind: "package", SessionID: "sid-busy"})
	pm := ProjectName(e.dir)
	wt := ProjectName(e.repo.WorktreePath("q", "2.1"))
	seedProjects(t, root, map[string]string{
		pm + "/sid-done.jsonl":  "done",
		pm + "/sid-busy.jsonl":  "busy",
		wt + "/sid-busy.jsonl":  "busy",
		pm + "/sid-other.jsonl": "other",
	})
	gone := filepath.Join(root, pm, "sid-done.jsonl")
	stay := []string{filepath.Join(root, pm, "sid-busy.jsonl"), filepath.Join(root, wt, "sid-busy.jsonl"),
		filepath.Join(root, pm, "sid-other.jsonl")}

	// Without the setting nothing of Claude Code's goes.
	var out bytes.Buffer
	if _, err := Sweep(e.rec, e.repo, e.st, nil, false, false, &out); err != nil {
		t.Fatal(err)
	}
	if !exists(gone) || strings.Contains(out.String(), "Claude Code transcript") {
		t.Fatalf("claude off removed a transcript:\n%s", out.String())
	}
	// A dry run names it and removes nothing.
	out.Reset()
	if _, err := Sweep(e.rec, e.repo, e.st, nil, true, true, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "would remove Claude Code transcript "+gone) || !exists(gone) {
		t.Fatalf("dry run:\n%s", out.String())
	}
	// The finished run's transcript goes; the running run's and another session's stay.
	out.Reset()
	res, err := Sweep(e.rec, e.repo, e.st, nil, false, true, &out)
	if err != nil {
		t.Fatal(err)
	}
	if exists(gone) || res.Files < 1 || !strings.Contains(out.String(), "removed Claude Code transcript "+gone) {
		t.Fatalf("sweep: %+v\n%s", res, out.String())
	}
	for _, p := range stay {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
}

// TestTranscriptsOfAJoin: a join session's stream and passed check logs go, its failed ones and its report stay
// (v2.33).
func TestTranscriptsOfAJoin(t *testing.T) {
	e := newEnv(t)
	r := e.newRun("p", []core.PackageID{"1.1"}, true)
	dir, pkg := core.JoinDir(r.Dir(), 1), core.JoinPkg(1)
	e.emit(r, core.EvJoinStarted, 1, pkg, core.JoinStartedData{K: 1, Why: core.JoinCheck})
	e.emit(r, core.EvCheckFinished, 1, pkg, core.CheckFinishedData{Name: "c", OK: true, Log: "checks/1-make.log"})
	e.emit(r, core.EvCheckFinished, 1, pkg, core.CheckFinishedData{Name: "c", OK: false, Log: "checks/2-make.log"})
	goes := map[string]bool{"stream.jsonl": true, "report.md": false, "checks/1-make.log": true, "checks/2-make.log": false}
	for name := range goes {
		write(t, filepath.Join(dir, name), "x\n")
	}
	if _, _, err := Transcripts(r, e.state(r)); err != nil {
		t.Fatal(err)
	}
	for name, gone := range goes {
		if exists(filepath.Join(dir, name)) == gone {
			t.Errorf("%s: want gone %v", name, gone)
		}
	}
}
