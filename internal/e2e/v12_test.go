package e2e

// The end-to-end scenarios of docs/v1.2/SPEC.md §2 to §5: `wavego check` inside a session without an installed
// wavego, the integration session's memory peak, a rate limit that pauses the queue and is resumed, chained
// runs that start or are cancelled, Claude Code's transcripts purged, and `wavego init` then a dry run.

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/purge"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// runDirOf returns the folder of run id in the harness's store, or "".
func runDirOf(h *Harness, id string) string {
	for _, d := range runDirs(h) {
		if filepath.Base(d) == id {
			return d
		}
	}
	return ""
}

// waitRun polls the events of run id until ok holds; the test fails after runWait.
func waitRun(t *testing.T, h *Harness, id, what string, ok func([]core.Event) bool) []core.Event {
	t.Helper()
	deadline := time.Now().Add(runWait)
	for {
		if dir := runDirOf(h, id); dir != "" {
			if evs := readEvents(t, dir); ok(evs) {
				return evs
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s of run %s\n%s", what, id, dump(t, h))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

var backgroundRun = regexp.MustCompile(`run (\S+) started in the background \(pid (\d+)\)`)

// background starts a run that goes to the background (--detach, or --after) and returns its id and the pid
// of its supervisor. The supervisor is waited for when the test ends, so the temporary folders can go.
func background(t *testing.T, h *Harness, args ...string) (id string, pid int) {
	t.Helper()
	out := mustRun(t, h, 0, args...)
	m := backgroundRun.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no run id and pid in %q", out)
	}
	pid, _ = strconv.Atoi(m[2])
	t.Cleanup(func() { waitExit(t, pid) })
	return m[1], pid
}

// waitExit waits for process pid to exit; the test fails after runWait.
func waitExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(runWait)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Errorf("the supervisor %d did not exit", pid)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// ended returns a predicate: the run has an event of one of the types.
func ended(types ...string) func([]core.Event) bool {
	return func(evs []core.Event) bool {
		for _, typ := range types {
			if count(evs, typ, "") > 0 {
				return true
			}
		}
		return false
	}
}

// pathWithout is the PATH of the test process without any folder that holds a wavego, plus nothing else.
func pathWithout(t *testing.T) string {
	t.Helper()
	var keep []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "wavego")); err == nil {
			continue
		}
		keep = append(keep, dir)
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

// TestE2ECheckInSessionWithoutInstalledWavego: wavego runs from a folder that is not on PATH, and no wavego is
// on PATH; each session still runs `wavego check` and finds this same binary (SPEC F1).
func TestE2ECheckInSessionWithoutInstalledWavego(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	// A copy of wavego in a folder of its own, off PATH.
	own := filepath.Join(h.Root, "wavego-bin")
	b, err := os.ReadFile(h.Wavego)
	if err != nil {
		t.Fatal(err)
	}
	h.WriteExecutable(filepath.Join(own, "wavego"), b)
	// The session command runs `wavego check` first and writes what it saw, then is fakeclaude.
	wrapper := filepath.Join(h.Root, "claude-wrapper")
	h.WriteExecutable(wrapper, []byte(`#!/bin/sh
if [ -n "$WAVEGO_PKG" ]; then
	out="$FAKECLAUDE_DIR/probe-$WAVEGO_PKG.txt"
	{ echo "which=$(command -v wavego)"; wavego check --name probe -- true; echo "exit=$?"; } >"$out" 2>&1
fi
exec "`+h.Fakeclaude+`" "$@"
`))
	env := []string{"PATH=" + pathWithout(t), "WAVE_CLAUDE=" + wrapper}
	out, code := h.exec(h.Repo, filepath.Join(own, "wavego"), env, "run", Plan, "--all")
	if code != 0 {
		t.Fatalf("wavego run: exit %d\n%s\n%s\n%s", code, out, h.Stderr, dump(t, h))
	}
	assertFinished(t, h)
	run := onlyRun(t, h)
	for _, pkg := range []string{"1.1", "1.2", "2.1", "batch-1", "batch-2"} {
		probe, err := os.ReadFile(filepath.Join(h.FakeDir, "probe-"+pkg+".txt"))
		if err != nil {
			t.Errorf("%s: the session command did not run: %v", pkg, err)
			continue
		}
		p := string(probe)
		if !strings.Contains(p, "which="+filepath.Join(own, "wavego")+"\n") {
			t.Errorf("%s: the session did not find the running wavego first on PATH:\n%s", pkg, p)
		}
		if !strings.Contains(p, "exit=0\n") {
			t.Errorf("%s: wavego check failed in the session:\n%s", pkg, p)
		}
	}
	// Inside a package session the check's log is in the package folder ($WAVEGO_PKG_DIR); the purge of the
	// finished run removes it afterwards, so the path the check printed is what is left to look at.
	probe, _ := os.ReadFile(filepath.Join(h.FakeDir, "probe-1.1.txt"))
	if want := "log: " + filepath.Join(run, "packages", "1.1", "checks") + "/"; !strings.Contains(string(probe), want) {
		t.Errorf("the check in 1.1 did not log to its package folder (want %q):\n%s", want, probe)
	}
}

// TestE2EIntegrationMemPeak: each integration session has a memory peak, like a package session (SPEC F3).
// Every session holds memory long enough to be sampled, so each has exactly one peak above zero.
func TestE2EIntegrationMemPeak(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	holdEverySession(h)
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	_, evs := state(t, h)
	for n := 1; n <= len(Batches); n++ {
		pkg := string(core.IntegrationPkg(n))
		if c := count(evs, core.EvSessionStarted, pkg); c != 1 {
			t.Errorf("%d session.started events of %s, want 1", c, pkg)
		}
	}
	for _, pkg := range sessions() {
		ps := peaks(t, evs, pkg)
		if len(ps) != 1 || ps[0].CgroupBytes+ps[0].DockerBytes <= 0 {
			t.Errorf("mem.peak of %s: %+v, want exactly one above zero\n%s", pkg, ps, dump(t, h))
		}
	}
	// The session's command line is in the trace, without the prompt (SPEC F2).
	for _, e := range evs {
		if e.Type != core.EvSessionStarted {
			continue
		}
		var d core.SessionStartedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(d.Argv, core.PromptPlaceholder) || !d.StrictMCP {
			t.Errorf("session.started of %s: argv %q strict_mcp %v", e.Pkg, d.Argv, d.StrictMCP)
		}
		for _, a := range d.Argv {
			if strings.Contains(a, "## ") || strings.Contains(a, "\n") {
				t.Errorf("session.started of %s carries the prompt in argv: %q", e.Pkg, a)
			}
		}
	}
}

// TestE2ERateLimitPausesAndResumes: a package that hits its usage limit pauses the queue until the reset, goes
// back to queued, is resumed with the same session and the note, and the run finishes (SPEC §3).
func TestE2ERateLimitPausesAndResumes(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("1.1", []Step{
		{"write": "fake/1.1.txt", "text": "change for 1.1\n"},
		{"commit": Prefix + "(1.1): change"},
		{"rate_limit": map[string]any{"resets_in_ms": 300}},
	})
	h.Script("1.1.resume", []Step{{"report": "PACKAGE: 1.1\nSTATUS: done\n"}})
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	st, evs := state(t, h)

	if c := count(evs, core.EvSessionRateLimited, "1.1"); c != 1 {
		t.Errorf("%d session.rate_limited events of 1.1, want 1\n%s", c, dump(t, h))
	}
	var paused []core.QueuePausedData
	for _, e := range evs {
		if e.Type == core.EvQueuePaused {
			var d core.QueuePausedData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			paused = append(paused, d)
		}
	}
	if len(paused) != 1 {
		t.Fatalf("%d queue.paused events, want 1\n%s", len(paused), dump(t, h))
	}
	if _, err := time.Parse(time.RFC3339, paused[0].Until); err != nil || !strings.Contains(paused[0].Reason, "1.1") {
		t.Errorf("queue.paused %+v: want the reset time and the package", paused[0])
	}
	calls := callsOf(h, "1.1")
	if len(calls) != 2 {
		t.Fatalf("%d sessions of 1.1, want 2 (the first and its resume)", len(calls))
	}
	if calls[1].Resume == "" || calls[1].Resume != calls[0].SessionID {
		t.Errorf("1.1 resumed with %q, want the first session %q", calls[1].Resume, calls[0].SessionID)
	}
	if calls[1].Prompt != sched.RateLimitNote {
		t.Errorf("1.1 resumed with the prompt %q, want %q", calls[1].Prompt, sched.RateLimitNote)
	}
	if p := pkgState(st, "1.1"); p == nil || p.RateLimited != 1 {
		t.Errorf("1.1: %+v, want one rate limit", p)
	}
	// The package was not finalized as failed on the way.
	for _, e := range evs {
		if e.Type != core.EvPkgFinalized || e.Pkg != "1.1" {
			continue
		}
		var d core.PkgFinalizedData
		if err := e.Decode(&d); err != nil {
			t.Fatal(err)
		}
		if d.Verdict != core.VerdictDone {
			t.Errorf("1.1 finalized %+v, want only done", d)
		}
	}
}

// chainedPlan is the second plan of a chain: prefix e2f, one package 3.1, committed on its own branch feat/e2f
// cut from main. The main checkout stays on Feature.
const (
	chainPrefix = "e2f"
	chainPlan   = "docs/e2f"
	chainBranch = "feat/" + chainPrefix
)

func addChainedPlan(h *Harness) {
	h.T.Helper()
	h.Git("checkout", "-q", "-b", chainBranch, Base)
	for name, text := range planFiles([][]string{{"3.1"}}) {
		if name == "RUN.tsv" {
			text = strings.Replace(text, "# prefix: "+Prefix+"\n", "# prefix: "+chainPrefix+"\n", 1)
		}
		h.write(filepath.Join(h.Repo, chainPlan, name), text)
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "setup: the chained plan")
	h.Git("checkout", "-q", Feature)
}

// TestE2EChainStartsAfterFirst: a run started with --after waits, starts when the first run finished, on its own
// branch with the first run's feature branch merged in, and finishes with both runs' work (SPEC §4).
func TestE2EChainStartsAfterFirst(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	addChainedPlan(h)
	h.Script("1.1", donePkg("1.1", Step{"sleep_ms": 1000}))
	first, _ := background(t, h, "run", Plan, "--all", "--detach")
	second, _ := background(t, h, "run", chainPlan, "--all", "--after", first, "--branch", chainBranch)

	waiting := readEvents(t, runDirOf(h, second))
	if st := core.Fold(waiting); st.After != first || st.AfterBranch != chainBranch {
		t.Errorf("the chained run %+v, want it waiting for %s on %s", st, first, chainBranch)
	}
	firstEvs := waitRun(t, h, first, "the end", ended(core.EvRunFinished))
	if st := core.Fold(firstEvs); st.Status != core.RunFinished {
		t.Fatalf("the first run is %s (%s)\n%s", st.Status, st.Reason, dump(t, h))
	}
	evs := waitRun(t, h, second, "the end", ended(core.EvRunFinished, core.EvRunCancelled))
	st := core.Fold(evs)
	if st.Status != core.RunFinished {
		t.Fatalf("the chained run is %s (%s)\n%s", st.Status, st.Reason, dump(t, h))
	}
	// It started only after the first run finished.
	var firstEnd, secondStart time.Time
	for _, e := range firstEvs {
		if e.Type == core.EvRunFinished {
			firstEnd = e.Time
		}
	}
	for _, e := range evs {
		if e.Type == core.EvSessionStarted && secondStart.IsZero() {
			secondStart = e.Time
		}
	}
	if secondStart.IsZero() || secondStart.Before(firstEnd) {
		t.Errorf("the chained run's first session at %v, the first run finished at %v", secondStart, firstEnd)
	}
	if p := pkgState(st, "3.1"); p == nil || p.Status != core.PkgDone {
		t.Errorf("3.1: %+v, want done", p)
	}
	// Its branch holds the first run's work and its own; it ran in its run checkout, so the main checkout stays
	// on the first run's branch (v2.11 SPEC R4).
	if cur := h.Git("rev-parse", "--abbrev-ref", "HEAD"); cur != Feature {
		t.Errorf("the main checkout is on %s, want it left on %s", cur, Feature)
	}
	cmdOK := func(args ...string) bool {
		_, code := h.execGit(args...)
		return code == 0
	}
	if !cmdOK("merge-base", "--is-ancestor", Feature, chainBranch) {
		t.Errorf("%s is not merged into %s", Feature, chainBranch)
	}
	for _, f := range []string{"fake/1.1.txt", "fake/1.2.txt", "fake/2.1.txt", "fake/3.1.txt"} {
		if out := h.Git("ls-tree", "--name-only", chainBranch, f); out != f {
			t.Errorf("%s is not on %s", f, chainBranch)
		}
	}
	if s := h.Git("status", "--porcelain"); s != "" {
		t.Errorf("main checkout not clean:\n%s", s)
	}
}

// execGit runs git in the main checkout and returns its output and exit status, without failing the test.
func (h *Harness) execGit(args ...string) (string, int) {
	h.T.Helper()
	git, err := lookGit()
	if err != nil {
		h.T.Fatal(err)
	}
	return h.exec(h.Repo, git, nil, args...)
}

func lookGit() (string, error) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		p := filepath.Join(dir, "git")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", os.ErrNotExist
}

// TestE2EChainCancelledWhenFirstStops: when the first run stops, the run waiting for it is cancelled with the
// reason, starts no session and switches no branch (SPEC §4).
func TestE2EChainCancelledWhenFirstStops(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	addChainedPlan(h)
	h.Script("1.2", []Step{
		{"sleep_ms": 1000},
		{"write": "fake/1.2.txt", "text": "half\n"},
		{"commit": "e2e(1.2): half"},
		{"report": "PACKAGE: 1.2\nSTATUS: stopped\nSTOP REASON: needs a person\n"},
	})
	first, _ := background(t, h, "run", Plan, "--all", "--detach")
	second, _ := background(t, h, "run", chainPlan, "--all", "--after", first, "--branch", chainBranch)

	firstEvs := waitRun(t, h, first, "the end", ended(core.EvRunFinished))
	if st := core.Fold(firstEvs); st.Status != core.RunStopped {
		t.Fatalf("the first run is %s, want stopped\n%s", st.Status, dump(t, h))
	}
	evs := waitRun(t, h, second, "the cancel", ended(core.EvRunCancelled, core.EvRunFinished))
	st := core.Fold(evs)
	if st.Status != core.RunCancelled {
		t.Fatalf("the chained run is %s (%s), want cancelled\n%s", st.Status, st.Reason, dump(t, h))
	}
	if !strings.Contains(st.Reason, first) || !strings.Contains(st.Reason, core.RunStopped) {
		t.Errorf("cancel reason %q, want it to name run %s and that it stopped", st.Reason, first)
	}
	if n := count(evs, core.EvSessionStarted, ""); n != 0 {
		t.Errorf("%d sessions in the cancelled run, want 0", n)
	}
	if c := callsOf(h, "3.1"); len(c) != 0 {
		t.Errorf("3.1 ran %d times in a cancelled run", len(c))
	}
	if cur := h.Git("rev-parse", "--abbrev-ref", "HEAD"); cur != Feature {
		t.Errorf("the main checkout is on %s, want it left on %s", cur, Feature)
	}
}

// TestE2EClaudeTranscriptsPurged: after a finished run the transcript files Claude Code keeps for its sessions
// are deleted from its projects folder; other files and every folder stay (SPEC §5 F4).
func TestE2EClaudeTranscriptsPurged(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	projects := filepath.Join(h.Root, "claude-projects")
	h.Env = append(h.Env, "FAKECLAUDE_PROJECTS="+projects, purge.EnvClaudeProjects+"="+projects)
	// A transcript of a session that is not the run's, in the main checkout's folder, must stay.
	other := filepath.Join(projects, purge.ProjectName(h.Repo), "00000000-0000-4000-8000-000000000000.jsonl")
	h.write(other, "{}\n")
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)

	calls := h.Calls()
	if len(calls) != 5 {
		t.Fatalf("%d sessions, want 5", len(calls))
	}
	// Claude Code names a project folder after the working directory with every character that is not a
	// letter or digit turned into "-" (purge.ProjectName). Where fakeclaude names it otherwise, its file is not
	// where Claude Code's would be, and that session is not checked here.
	checked := 0
	for _, c := range calls {
		fakeDir := filepath.Join(projects, strings.ReplaceAll(c.Cwd, "/", "-"))
		realDir := filepath.Join(projects, purge.ProjectName(c.Cwd))
		if fakeDir != realDir {
			// The fake did write it (so it writes the checked ones too), and the purge, which looks only in
			// the run's own folders, left it.
			t.Logf("%s: fakeclaude writes its transcript to %s, Claude Code to %s; not checked", c.Script, fakeDir, realDir)
			if _, err := os.Stat(filepath.Join(fakeDir, c.SessionID+".jsonl")); err != nil {
				t.Errorf("%s: fakeclaude wrote no transcript: %v", c.Script, err)
			}
			continue
		}
		checked++
		if c.SessionID == "" {
			t.Errorf("%s: started without --session-id", c.Script)
			continue
		}
		if _, err := os.Stat(filepath.Join(realDir, c.SessionID+".jsonl")); !os.IsNotExist(err) {
			t.Errorf("the transcript of %s (%s) is left after a finished run: %v", c.Script, c.SessionID, err)
		}
		if fi, err := os.Stat(realDir); err != nil || !fi.IsDir() {
			t.Errorf("the project folder of %s went: %v", c.Script, err)
		}
	}
	if checked < 2 {
		t.Fatalf("%d sessions checked, want at least the two integrations in the main checkout\n%s", checked, dump(t, h))
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a transcript that is not the run's was deleted: %v", err)
	}
}

// TestE2EInitThenDryRun: `wavego init` writes a plan that `wavego run --dry-run` reads and plans, with no
// session started.
func TestE2EInitThenDryRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	dir := "docs/example-app"
	out := mustRun(t, h, 0, "init", dir)
	for _, f := range []string{"RUN.tsv", "IMPLEMENTATION_PLAN.md"} {
		if _, err := os.Stat(filepath.Join(h.Repo, dir, f)); err != nil {
			t.Errorf("init wrote no %s: %v\n%s", f, err, out)
		}
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "init: example-app plan")
	out = mustRun(t, h, 0, "run", dir, "--all", "--dry-run")
	if strings.TrimSpace(out) == "" {
		t.Error("the dry run printed nothing")
	}
	if c := h.Calls(); len(c) != 0 {
		t.Errorf("a dry run started %d sessions", len(c))
	}
	if n := len(runDirs(h)); n != 0 {
		t.Errorf("a dry run made %d runs", n)
	}
}
