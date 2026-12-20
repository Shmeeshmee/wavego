package e2e

// The end-to-end tests of v2.0 (docs/v2.0/SPEC.md §2, §4, §6): a stored plan started with --prepare, resumed
// by name and with --reload-plan; two stored plans chained with --after; triage of a run whose package failed;
// stop and resume from the page; a saved view that outlives `wavego serve`; `wavego watch --once`; and the
// triage and store lines of `wavego doctor`.

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

const (
	nextName   = "next"                                              // the second stored plan of a chain
	reloadMark = "Reloaded: the stored plan changed after the stop." // only in the changed stored plan's 2.1
	viewName   = "my projects"                                       // the view saved through the page
)

// triageMD is what the fake triage session ends on: the four parts of SPEC §4.
const triageMD = `## Cause

Package 1.2 exited with status 1 before it committed anything: its stream ends right after the write of
fake/1.2.txt (packages/1.2/stream.jsonl, last line).

## Kind

code error

## Next step

Fix this first: make 1.2 commit fake/1.2.txt before it reports, then resume the run as it is.

## Confidence

high
`

// noTriage turns triage off, for a test about something else whose run stops on purpose.
func noTriage(h *Harness) {
	h.EditConfig("[notify]\n", "[triage]\nmode = \"off\"\n\n[notify]\n")
}

// keepTranscripts keeps the session files (briefs among them) after the run, so the test can read them.
func keepTranscripts(h *Harness) {
	h.EditConfig("[notify]\n", "[purge]\ntranscripts = \"keep\"\n\n[notify]\n")
}

// putStored stores files as the plan name with `wavego plan put`.
func putStored(t *testing.T, h *Harness, name string, files map[string]string) {
	t.Helper()
	out := mustRun(t, h, 0, "plan", "put", writePlanFolder(h, name, files), "--name", name)
	if !strings.Contains(out, "stored plan "+name) {
		t.Fatalf("plan put %s said:\n%s", name, out)
	}
}

// stoppedPkg is a package that commits half its work and reports stopped.
func stoppedPkg(pkg string) []Step {
	return []Step{
		{"write": "fake/" + pkg + ".txt", "text": "half of " + pkg + "\n"},
		{"commit": Prefix + "(" + pkg + "): half"},
		{"report": "PACKAGE: " + pkg + "\nSTATUS: stopped\nSTOP REASON: needs a person\n"},
	}
}

// chainStoredFiles is the second plan of a chain as a stored plan: prefix e2f, one package 3.1.
func chainStoredFiles() map[string]string {
	files := planFiles([][]string{{"3.1"}})
	files["RUN.tsv"] = strings.Replace(files["RUN.tsv"], "# prefix: "+Prefix+"\n", "# prefix: "+chainPrefix+"\n", 1)
	delete(files, "INTEGRATE.md")
	delete(files, "PROGRESS.md")
	return files
}

// assertNoPlanCommitted checks that every file the commits of base..branch touch is a package's change: nothing
// of a stored plan is ever committed.
func assertNoPlanCommitted(t *testing.T, h *Harness, branch string) {
	t.Helper()
	for _, f := range strings.Split(h.Git("log", "--name-only", "--format=", Base+".."+branch), "\n") {
		if f = strings.TrimSpace(f); f != "" && !strings.HasPrefix(f, "fake/") {
			t.Errorf("a commit on %s holds %s: nothing of a stored plan goes into a commit", branch, f)
		}
	}
	if _, err := os.Stat(filepath.Join(h.Repo, "docs")); err == nil {
		t.Errorf("the checkout has a docs folder: nothing of a stored plan is written into a checkout")
	}
}

// waitSupervisors waits, when the test ends, for every supervisor any run of the harness started (each
// run.started names its pid; a resume starts another), so the temporary folders can go.
func waitSupervisors(t *testing.T, h *Harness) {
	t.Cleanup(func() {
		deadline := time.Now().Add(runWait)
		for _, dir := range runDirs(h) {
			for _, e := range readEvents(t, dir) {
				var d core.RunStartedData
				if e.Type != core.EvRunStarted || e.Decode(&d) != nil || d.PID <= 0 {
					continue
				}
				for syscall.Kill(d.PID, 0) == nil && time.Now().Before(deadline) {
					time.Sleep(20 * time.Millisecond)
				}
			}
		}
	})
}

// postPage posts a JSON body to the page with the write token (none when tok is "") and returns the status
// and the body of the answer.
func postPage(t *testing.T, u, tok, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("POST", u, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("X-Wavego-Token", tok)
	}
	c := &http.Client{Timeout: time.Minute}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", u, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

// TestE2EStoredPrepareResumeReload: a stored plan started with --prepare from the base branch gets its branch
// and no commit of the plan; after a package stops it is resumed by its name; after the stored plan changed,
// a resume keeps the run's copy unless --reload-plan, which takes the changed plan to the end (SPEC §2).
func TestE2EStoredPrepareResumeReload(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	noTriage(h)
	keepTranscripts(h)
	h.Script("1.2", stoppedPkg("1.2"))
	putStored(t, h, storedName, storedPlanFiles())

	out := mustRun(t, h, 1, "run", storedName, "--all", "--prepare")
	if !strings.Contains(out, "created "+Feature+" from "+Base) || !strings.Contains(out, "nothing is committed") {
		t.Errorf("--prepare of a stored plan said:\n%s", out)
	}
	if b := h.Git("branch", "--show-current"); b != Base {
		t.Errorf("the main checkout is on %s, want it left on %s (v2.11 SPEC R3)", b, Base)
	}
	if st, _ := state(t, h); st.Status != core.RunStopped {
		t.Fatalf("run %s (%s), want stopped\n%s", st.Status, st.Reason, dump(t, h))
	}

	// Resumed by the plan's name: 1.2 is left with a commit beyond the base, so a new session continues its
	// branch (v2.5 SPEC §3), and stops again.
	h.Script("1.2", []Step{{"report": "PACKAGE: 1.2\nSTATUS: stopped\nSTOP REASON: still needs a person\n"}})
	mustRun(t, h, 1, "resume", storedName)
	st, _ := state(t, h)
	if st.Status != core.RunStopped {
		t.Fatalf("after the first resume: run %s (%s), want stopped\n%s", st.Status, st.Reason, dump(t, h))
	}
	if c := callsOf(h, "1.2"); len(c) != 2 || c[1].Resume != "" {
		t.Errorf("1.2: %d call(s), want the first and one new session continuing its branch", len(c))
	}

	// The stored plan changes; the run's copy does not.
	files := storedPlanFiles()
	files["IMPLEMENTATION_PLAN.md"] = strings.Replace(files["IMPLEMENTATION_PLAN.md"],
		"- **Do:** write fake/2.1.txt.", "- **Do:** write fake/2.1.txt. "+reloadMark, 1)
	if files["IMPLEMENTATION_PLAN.md"] == storedPlanFiles()["IMPLEMENTATION_PLAN.md"] {
		t.Fatal("the test's change of the plan changed nothing")
	}
	putStored(t, h, storedName, files)
	dir := onlyRun(t, h)
	if b, err := os.ReadFile(filepath.Join(dir, "plan", "IMPLEMENTATION_PLAN.md")); err != nil || strings.Contains(string(b), reloadMark) {
		t.Errorf("the run's copy of the plan changed with the store, or cannot be read: %v", err)
	}

	h.Script("1.2", []Step{{"report": "PACKAGE: 1.2\nSTATUS: done\n"}})
	mustRun(t, h, 0, "resume", storedName, "--reload-plan")
	assertFinished(t, h)
	assertNoPlanCommitted(t, h, Feature)
	if b, err := os.ReadFile(filepath.Join(dir, "plan", "IMPLEMENTATION_PLAN.md")); err != nil || !strings.Contains(string(b), reloadMark) {
		t.Errorf("--reload-plan did not put the changed plan into the run folder (%v)", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "packages", "2.1", "brief.md")); err != nil || !strings.Contains(string(b), reloadMark) {
		t.Errorf("the brief of 2.1 is not built from the reloaded plan (%v):\n%s", err, b)
	}
	if c := callsOf(h, "1.1"); len(c) != 1 {
		t.Errorf("the done package 1.1 ran %d times, want once", len(c))
	}
}

// TestE2EStoredPlansChained: a stored plan waits with --after for another stored plan's run: its branch is
// made from the current commit when it starts waiting, it starts once the first run finished, with the first
// run's branch merged in, and both finish with nothing of either plan in the repository's history (SPEC §2).
func TestE2EStoredPlansChained(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	h.Script("1.1", donePkg("1.1", Step{"sleep_ms": 1000}))
	putStored(t, h, storedName, storedPlanFiles())
	putStored(t, h, nextName, chainStoredFiles())

	first, _ := background(t, h, "run", storedName, "--all", "--prepare", "--detach")
	second, _ := background(t, h, "run", nextName, "--all", "--after", first)
	if _, code := h.execGit("rev-parse", "--verify", "-q", chainBranch); code != 0 {
		t.Errorf("the waiting run of a stored plan made no branch %s", chainBranch)
	}
	if st := core.Fold(readEvents(t, runDirOf(h, second))); st.After != first {
		t.Errorf("the chained run %+v, want it waiting for %s", st, first)
	}

	if st := core.Fold(waitRun(t, h, first, "the end", ended(core.EvRunFinished))); st.Status != core.RunFinished {
		t.Fatalf("the first run is %s (%s)\n%s", st.Status, st.Reason, dump(t, h))
	}
	st := core.Fold(waitRun(t, h, second, "the end", ended(core.EvRunFinished, core.EvRunCancelled)))
	if st.Status != core.RunFinished {
		t.Fatalf("the chained run is %s (%s)\n%s", st.Status, st.Reason, dump(t, h))
	}
	if p := pkgState(st, "3.1"); p == nil || p.Status != core.PkgDone {
		t.Errorf("3.1: %+v, want done", p)
	}
	if _, code := h.execGit("merge-base", "--is-ancestor", Feature, chainBranch); code != 0 {
		t.Errorf("%s is not merged into %s", Feature, chainBranch)
	}
	for _, f := range []string{"fake/1.1.txt", "fake/1.2.txt", "fake/2.1.txt", "fake/3.1.txt"} {
		if out := h.Git("ls-tree", "--name-only", chainBranch, f); out != f {
			t.Errorf("%s is not on %s", f, chainBranch)
		}
	}
	assertNoPlanCommitted(t, h, Feature)
	assertNoPlanCommitted(t, h, chainBranch)
	if b, err := os.ReadFile(filepath.Join(runDirOf(h, second), "plan", "RUN.tsv")); err != nil ||
		!strings.Contains(string(b), "# prefix: "+chainPrefix) {
		t.Errorf("the chained run's folder holds no copy of its stored plan (%v)", err)
	}
	if s := h.Git("status", "--porcelain"); s != "" {
		t.Errorf("main checkout not clean:\n%s", s)
	}
}

// TestE2ETriageAfterFailedPackage: a run whose package fails gets one read-only triage session in the main
// checkout; its diagnosis is triage.md in the run folder and the top of `wavego report --summary`, and the
// checkout is as it was (SPEC §4).
func TestE2ETriageAfterFailedPackage(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	// fakeclaude runs the script "triage" for the session named wavego-triage.
	h.Script("1.2", []Step{{"write": "fake/1.2.txt", "text": "half\n"}, {"exit": 1}})
	h.Script("triage", []Step{{"report": triageMD}})

	if out, code := h.Run("run", Plan, "--all"); code == 0 {
		t.Fatalf("a run whose package failed exited 0\n%s\n%s", out, dump(t, h))
	}
	head := h.Git("rev-parse", "HEAD")
	st, evs := state(t, h)
	if p := pkgState(st, "1.2"); p == nil || p.Status != core.PkgFailed {
		t.Fatalf("1.2: %+v, want failed\n%s", p, dump(t, h))
	}
	if st.Triage == nil || !st.Triage.Done || !st.Triage.Finished || st.Triage.Kind != "code error" || st.Triage.Confidence != "high" {
		t.Fatalf("triage %+v, want a finished one: code error, high\n%s", st.Triage, dump(t, h))
	}

	calls := callsOf(h, "triage")
	if len(calls) != 1 {
		t.Fatalf("%d triage session(s), want 1", len(calls))
	}
	argv := strings.Join(calls[0].Argv, " ")
	if !strings.Contains(argv, "--permission-mode plan") || !strings.Contains(argv, "--allowedTools Read,Grep,Glob") {
		t.Errorf("the triage session is not read-only: %s", argv)
	}
	if want, _ := filepath.EvalSymlinks(h.Repo); calls[0].Cwd != h.Repo && calls[0].Cwd != want {
		t.Errorf("the triage session ran in %s, want the main checkout %s", calls[0].Cwd, h.Repo)
	}

	dir := onlyRun(t, h)
	md, err := os.ReadFile(filepath.Join(dir, core.TriageFile))
	if err != nil || !strings.Contains(string(md), "## Cause") || !strings.Contains(string(md), "exited with status 1") {
		t.Errorf("triage.md (%v):\n%s", err, md)
	}
	sum := mustRun(t, h, 0, "report", st.ID, "--summary")
	for _, want := range []string{"## Triage", "code error", "confidence high", "make 1.2 commit fake/1.2.txt", "exited with status 1"} {
		if !strings.Contains(sum, want) {
			t.Errorf("the summary lacks %q:\n%s", want, sum)
		}
	}

	if s := h.Git("status", "--porcelain"); s != "" {
		t.Errorf("the checkout changed after triage:\n%s", s)
	}
	if b := h.Git("branch", "--show-current"); b != Feature {
		t.Errorf("the checkout is on %s after triage, want %s", b, Feature)
	}
	if now := h.Git("rev-parse", "HEAD"); now != head {
		t.Errorf("the head moved from %s to %s", head, now)
	}
	for _, e := range evs {
		var w core.WarningData
		if e.Type == core.EvWarning && e.Decode(&w) == nil && strings.Contains(w.Text, "triage changed the run checkout") {
			t.Errorf("triage changed the checkout: %s", w.Text)
		}
	}
}

// TestE2EPageStopResume: the run page's POST /api/runs/<id>/stop and /resume stop a real run now and resume it
// to the end; without the token each is refused and changes nothing. `wavego watch --once` prints the run
// while it runs (SPEC §6).
func TestE2EPageStopResume(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	for _, p := range []string{"1.1", "1.2"} {
		h.Script(p, append([]Step{{"sleep_ms": 60000}}, donePkg(p)...))
		h.Script(p+".resume", donePkg(p))
	}
	base := h.Serve()
	tok := token(t, base)
	id := detached(t, h, "run", Plan, "--all")
	waitSupervisors(t, h)
	waitFor(t, h, "both sessions of batch 1 to start", func(evs []core.Event) bool {
		return count(evs, core.EvSessionStarted, "") >= 2
	})

	out := mustRun(t, h, 0, "watch", "--once")
	for _, want := range []string{id, "1.1", "1.2"} {
		if !strings.Contains(out, want) {
			t.Errorf("watch --once lacks %q:\n%s", want, out)
		}
	}

	stopURL, resumeURL := base+"/api/runs/"+id+"/stop", base+"/api/runs/"+id+"/resume"
	if code, body := postPage(t, stopURL, "", `{"now": true, "confirm": true}`); code != http.StatusForbidden {
		t.Fatalf("a stop without the token: %d %s", code, body)
	}
	time.Sleep(500 * time.Millisecond)
	if evs := readEvents(t, onlyRun(t, h)); count(evs, core.EvRunStopping, "") != 0 || count(evs, core.EvRunDraining, "") != 0 ||
		core.Fold(evs).Status != core.RunRunning {
		t.Fatalf("a refused stop changed the run:\n%s", dump(t, h))
	}

	code, body := postPage(t, stopURL, tok, `{"now": true, "confirm": true}`)
	if code != http.StatusOK || !strings.Contains(body, "stopping now") {
		t.Fatalf("the stop: %d %s", code, body)
	}
	evs := waitFor(t, h, "the stop", finishedRuns(1))
	stopped := core.Fold(evs).Status
	if stopped != core.RunStopped && stopped != core.RunInterrupted {
		t.Fatalf("run %s after the page's stop, want stopped or interrupted\n%s", stopped, dump(t, h))
	}

	if code, body := postPage(t, resumeURL, "", `{"confirm": true}`); code != http.StatusForbidden {
		t.Fatalf("a resume without the token: %d %s", code, body)
	}
	time.Sleep(500 * time.Millisecond)
	if evs := readEvents(t, onlyRun(t, h)); count(evs, core.EvRunStarted, "") != 1 || core.Fold(evs).Status != stopped {
		t.Fatalf("a refused resume changed the run:\n%s", dump(t, h))
	}

	code, body = postPage(t, resumeURL, tok, `{"confirm": true}`)
	if code != http.StatusOK || !strings.Contains(body, "resumed") {
		t.Fatalf("the resume: %d %s", code, body)
	}
	evs = waitFor(t, h, "the resumed run to finish", finishedRuns(2))
	assertFinished(t, h)
	if n := count(evs, core.EvTriageStarted, ""); n != 0 {
		t.Errorf("%d triage session(s) after a stop from the page, want none: the owner stopped the run", n)
	}
}

// TestE2EViewSurvivesServeRestart: a view saved through the page's route, with the token, is listed by the
// next `wavego serve`; a save without the token is refused.
func TestE2EViewSurvivesServeRestart(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	base, stop := h.StartServe()
	t.Cleanup(stop)
	view := `{"name": "` + viewName + `", "query": "project:example-app", "range": "30d"}`
	if code, body := postPage(t, base+"/api/views", "", view); code != http.StatusForbidden {
		t.Fatalf("a save without the token: %d %s", code, body)
	}
	if code, body := postPage(t, base+"/api/views", token(t, base), view); code != http.StatusOK || !strings.Contains(body, viewName) {
		t.Fatalf("the save: %d %s", code, body)
	}
	stop()

	base = h.Serve()
	var rows []struct {
		Name, Query, Range, Link string
	}
	body := getJSON(t, base+"/api/views", &rows)
	i := slices.IndexFunc(rows, func(r struct{ Name, Query, Range, Link string }) bool { return r.Name == viewName })
	if len(rows) != 1 || i != 0 || rows[0].Query != "project:example-app" || rows[0].Range != "30d" || !strings.Contains(rows[0].Link, "range=30d") {
		t.Errorf("the views after a restart of wavego serve: %s", body)
	}
}

// TestE2EDoctorTriageAndRepair: `wavego doctor` has a triage line with its settings, and its store line says
// when it put back a stored plan an interrupted put left missing (SPEC §2, §4).
func TestE2EDoctorTriageAndRepair(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.EditConfig("[notify]\n", "[triage]\ntimeout = \"3m\"\nmax_turns = 12\n\n[notify]\n")
	putStored(t, h, storedName, storedPlanFiles())
	dirs, _ := filepath.Glob(filepath.Join(h.Home, "projects", "*", "plans", storedName))
	if len(dirs) != 1 {
		t.Fatalf("the stored plan's folder: %v", dirs)
	}
	if err := os.Rename(dirs[0], dirs[0]+".prev"); err != nil {
		t.Fatal(err)
	}

	// doctor exits 1 here whatever the store holds: fakeclaude has no --help, so its flags line fails.
	out, _ := h.Run("doctor")
	line := func(item string) string {
		for _, l := range strings.Split(out, "\n") {
			if f := strings.Fields(l); len(f) > 1 && f[1] == item {
				return l
			}
		}
		t.Errorf("doctor has no %s line:\n%s", item, out)
		return ""
	}
	if l := line("triage"); !strings.Contains(l, `triage.mode = "on"`) || !strings.Contains(l, "3m (triage.timeout)") ||
		!strings.Contains(l, "12 turn(s)") {
		t.Errorf("the triage line: %s", l)
	}
	if l := line("store"); !strings.HasPrefix(l, "warning") || !strings.Contains(l, "put back 1 stored plan(s)") ||
		!strings.Contains(l, "/"+storedName) || !strings.Contains(l, "; 1 stored plan(s), ") {
		t.Errorf("the store line after an interrupted put: %s", l)
	}
	if _, err := os.Stat(filepath.Join(dirs[0], "RUN.tsv")); err != nil {
		t.Errorf("doctor did not put the plan back: %v", err)
	}
	if out, _ = h.Run("doctor"); strings.Contains(line("store"), "put back") {
		t.Errorf("a second doctor puts back again: %s", line("store"))
	}
}
