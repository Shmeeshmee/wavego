package testrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// ---- the rig ----

type rigRepo struct {
	core.Repo
	root string
	main string // the main checkout when root is a linked worktree; "": root
}

func (r rigRepo) Root() string { return r.root }
func (r rigRepo) MainCheckout() string {
	if r.main != "" {
		return r.main
	}
	return r.root
}
func (r rigRepo) CommonDir() string { return filepath.Join(r.root, ".git") }
func (r rigRepo) WorktreePath(prefix string, id core.PackageID) string {
	return filepath.Join(filepath.Dir(r.root), "app-"+prefix+"-"+string(id))
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// fakeSession runs its body in a goroutine; Wait returns its result.
type fakeSession struct {
	done chan struct{}
	res  core.SessionResult
	once sync.Once
	stop chan struct{}
}

func (s *fakeSession) PID() int                 { return 1 }
func (s *fakeSession) Scope() string            { return "" }
func (s *fakeSession) Wait() core.SessionResult { <-s.done; return s.res }
func (s *fakeSession) Stop(time.Duration)       { s.once.Do(func() { close(s.stop) }) }

// fakeLauncher records each spec and runs body for it (findings, file changes, waits).
type fakeLauncher struct {
	mu    sync.Mutex
	specs []core.SessionSpec
	body  func(spec core.SessionSpec) core.SessionResult
}

func (l *fakeLauncher) Start(ctx context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	l.mu.Lock()
	l.specs = append(l.specs, spec)
	l.mu.Unlock()
	s := &fakeSession{done: make(chan struct{}), stop: make(chan struct{})}
	go func() {
		defer close(s.done)
		emit(core.NewEvent(core.EvSessionStarted, core.SessionStartedData{}))
		if l.body != nil {
			s.res = l.body(spec)
		}
	}()
	return s, nil
}

func (l *fakeLauncher) names() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, s := range l.specs {
		out = append(out, strings.TrimPrefix(s.Name, "wavego-test-"))
	}
	slices.Sort(out)
	return out
}

type fakeLease struct{ stopped chan struct{} }

func (l *fakeLease) Release(int64)            {}
func (l *fakeLease) Used(int64)               {}
func (l *fakeLease) Stopped() <-chan struct{} { return l.stopped }

type fakeLeaser struct {
	mu    sync.Mutex
	kinds []string
}

func (f *fakeLeaser) Acquire(ctx context.Context, run, pkg, kind, class string) (core.SessionLease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kinds = append(f.kinds, kind)
	return &fakeLease{stopped: make(chan struct{})}, nil
}

type rig struct {
	t       *testing.T
	root    string
	st      *store.Store
	out     *syncBuf
	launch  *fakeLauncher
	leaser  *fakeLeaser
	file    File
	hasFile bool
	commits []string

	mu     sync.Mutex
	briefs []BriefInput
	filed  [][]Finding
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

// newRig makes a repository with three commits (a.txt changed in each), a store and the fakes.
func newRig(t *testing.T) *rig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	for k, v := range map[string]string{"HOME": home, "WAVEGO_HOME": filepath.Join(tmp, "wavego"),
		"GIT_CONFIG_GLOBAL": filepath.Join(home, ".gitconfig"), "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com"} {
		t.Setenv(k, v)
	}
	r := &rig{t: t, root: filepath.Join(tmp, "app"), out: &syncBuf{}, launch: &fakeLauncher{}, leaser: &fakeLeaser{}, hasFile: true}
	if err := os.MkdirAll(r.root, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, r.root, "init", "-q", "-b", "main")
	for i, s := range []string{"one", "two", "three"} {
		if err := os.WriteFile(filepath.Join(r.root, "a.txt"), []byte(s+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, r.root, "add", "-A")
		git(t, r.root, "commit", "-q", "-m", "commit "+s)
		r.commits = append(r.commits, git(t, r.root, "rev-parse", "HEAD"))
		_ = i
	}
	st, err := store.OpenWith(filepath.Join(tmp, "wavego"), store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r.st = st
	r.file = File{Staging: "https://staging.example.test", Local: "http://localhost:8080", BrowserRuns: BrowserEveryDeploy,
		Areas: []Area{{Name: "Auth", Kind: KindAPI, Text: "sign in"}, {Name: "Billing", Kind: KindAPI, Text: "pay"},
			{Name: "Dashboard", Kind: KindBrowser, Text: "charts"}}}

	oldLoad, oldBrief, oldFile, oldDetach, oldStart, oldReport := Load, Brief, FileFindings, Detach, StartLocal, WriteReport
	t.Cleanup(func() {
		Load, Brief, FileFindings, Detach, StartLocal, WriteReport = oldLoad, oldBrief, oldFile, oldDetach, oldStart, oldReport
	})
	Load = func(root string) (File, bool, []string) {
		if root != r.root {
			t.Errorf("Load of %s", root)
		}
		return r.file, r.hasFile, nil
	}
	Brief = func(in BriefInput) (string, string, error) {
		r.mu.Lock()
		r.briefs = append(r.briefs, in)
		r.mu.Unlock()
		return "brief of " + in.Area.Name, "read " + in.BriefPath, nil
	}
	FileFindings = func(ctx context.Context, d Deps, runID string, fs []Finding) []Filed {
		r.mu.Lock()
		r.filed = append(r.filed, fs)
		r.mu.Unlock()
		out := make([]Filed, len(fs))
		for i, f := range fs {
			out[i] = Filed{Finding: f, URL: "https://forge.example.test/issues/" + f.Title}
		}
		return out
	}
	Detach = nil
	StartLocal = func(ctx context.Context, dir, command, url string, wait time.Duration, logPath string) (func(), error) {
		t.Errorf("StartLocal called for a staging run")
		return func() {}, nil
	}
	WriteReport = func(core.Run, time.Time) (string, error) { return "", nil }
	return r
}

func (r *rig) deps() Deps {
	cfg := config.Default()
	return Deps{Cfg: cfg, Repo: rigRepo{root: r.root}, Store: r.st, Launcher: r.launch, Leaser: r.leaser,
		Clock: core.RealClock{}, Runner: core.ExecRunner{}, Out: r.out}
}

func (r *rig) events(id string) []core.Event {
	r.t.Helper()
	run, err := r.st.OpenRun(id)
	if err != nil {
		r.t.Fatal(err)
	}
	evs, err := run.Events()
	if err != nil {
		r.t.Fatal(err)
	}
	return evs
}

func ofType(evs []core.Event, typ string) []core.Event {
	var out []core.Event
	for _, e := range evs {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func writeFindings(t *testing.T, spec core.SessionSpec, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(spec.AddDirs[0], FindingsFile), []byte(text), 0o644); err != nil {
		t.Error(err)
	}
}

// ---- the tests ----

// TestRunAreasInParallel: three areas start at once on staging, through the queue as kind test; the session
// that changed a tracked file is warned about and its change dropped; the findings are collected and filed.
func TestRunAreasInParallel(t *testing.T) {
	r := newRig(t)
	var started sync.WaitGroup
	started.Add(3)
	all := make(chan struct{})
	go func() { started.Wait(); close(all) }()
	r.launch.body = func(spec core.SessionSpec) core.SessionResult {
		started.Done()
		select {
		case <-all:
		case <-time.After(10 * time.Second):
			t.Errorf("%s: the three sessions did not run at once", spec.Name)
		}
		switch spec.Name {
		case "wavego-test-auth":
			writeFindings(t, spec, `[{"title": "Login fails", "severity": "high", "evidence": ["login.log"]},
				{"title": "Slow login", "area": "Auth", "severity": "low"}]`)
		case "wavego-test-billing":
			if err := os.WriteFile(filepath.Join(spec.Dir, "a.txt"), []byte("changed\n"), 0o644); err != nil {
				t.Error(err)
			}
			writeFindings(t, spec, `[]`)
		case "wavego-test-dashboard":
			writeFindings(t, spec, `[{"title": "Chart empty", "severity": "medium"}]`)
		}
		return core.SessionResult{}
	}
	id, err := Start(context.Background(), r.deps(), Options{Where: WhereStaging, Commit: r.commits[2]})
	if err != nil || !strings.HasPrefix(id, core.TestPrefix+"-") {
		t.Fatalf("Start: %q %v\n%s", id, err, r.out)
	}
	if got := r.launch.names(); !slices.Equal(got, []string{"auth", "billing", "dashboard"}) {
		t.Fatalf("sessions %v", got)
	}
	for _, s := range r.launch.specs {
		if s.Kind != core.KindTest || s.Timeout != 30*time.Minute || !strings.Contains(s.Dir, id) || s.SessionID == "" {
			t.Errorf("spec %+v", s)
		}
		if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
			t.Errorf("the worktree %s was not removed: %v", s.Dir, err)
		}
	}
	if !slices.Equal(r.leaser.kinds, []string{core.KindTest, core.KindTest, core.KindTest}) {
		t.Errorf("leases %v", r.leaser.kinds)
	}
	for _, b := range r.briefs {
		if b.BaseURL != "https://staging.example.test" || b.Where != WhereStaging || b.Commit != r.commits[2] ||
			b.FindingsPath != filepath.Join(filepath.Dir(b.BriefPath), FindingsFile) {
			t.Errorf("brief input %+v", b)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(r.root, "a.txt")); string(b) != "three\n" {
		t.Errorf("the main checkout's a.txt is %q", b)
	}
	evs := r.events(id)
	warned := false
	for _, e := range ofType(evs, core.EvWarning) {
		var w core.WarningData
		_ = e.Decode(&w)
		if e.Pkg == "billing" && strings.Contains(w.Text, "a.txt") && strings.Contains(w.Text, "dropped") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("no warning about the changed file; events %+v", ofType(evs, core.EvWarning))
	}
	var st core.TestStartedData
	if s := ofType(evs, core.EvTestStarted); len(s) != 1 || s[0].Decode(&st) != nil || st.Where != WhereStaging ||
		!slices.Equal(st.Areas, []string{"Auth", "Billing", "Dashboard"}) {
		t.Errorf("test.started %+v", st)
	}
	found := map[string]int{}
	for _, e := range ofType(evs, core.EvTestArea) {
		var a core.TestAreaData
		_ = e.Decode(&a)
		if a.Status != core.VerdictDone {
			t.Errorf("area %+v", a)
		}
		found[a.Area] = a.Findings
	}
	if found["Auth"] != 2 || found["Billing"] != 0 || found["Dashboard"] != 1 {
		t.Errorf("findings per area %v", found)
	}
	if len(r.filed) != 1 || len(r.filed[0]) != 3 {
		t.Fatalf("filed %+v", r.filed)
	}
	for _, f := range r.filed[0] {
		if f.Area == "" {
			t.Errorf("finding with no area %+v", f)
		}
	}
	var fin core.TestFinishedData
	if s := ofType(evs, core.EvTestFinished); len(s) != 1 || s[0].Decode(&fin) != nil || fin.Findings != 3 || fin.Filed != 3 {
		t.Errorf("test.finished %+v", fin)
	}
	if n := len(ofType(evs, core.EvTestFiled)); n != 0 {
		t.Errorf("%d test.filed events: FileFindings records them, not Start", n)
	}
	state, err := mustRun(t, r.st, id).State()
	if err != nil || state.Kind != core.RunKindTest || state.Status != core.RunFinished {
		t.Errorf("state %+v %v", state, err)
	}
}

func mustRun(t *testing.T, st *store.Store, id string) core.Run {
	t.Helper()
	run, err := st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// TestRunFailures: a session that wrote no findings, or a broken file, fails its area; the others count.
func TestRunFailures(t *testing.T) {
	r := newRig(t)
	r.launch.body = func(spec core.SessionSpec) core.SessionResult {
		switch spec.Name {
		case "wavego-test-auth":
		case "wavego-test-billing":
			writeFindings(t, spec, `{"not": "an array"}`)
		default:
			writeFindings(t, spec, ``)
			return core.SessionResult{Timeout: "30m"}
		}
		return core.SessionResult{}
	}
	id, err := Start(context.Background(), r.deps(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range ofType(r.events(id), core.EvPkgFinalized) {
		var f core.PkgFinalizedData
		_ = e.Decode(&f)
		got[string(e.Pkg)] = f.Verdict + ": " + f.Reason
	}
	if !strings.Contains(got["auth"], "failed: the session wrote no findings.json") ||
		!strings.Contains(got["billing"], "failed: ") || !strings.Contains(got["billing"], "not a JSON array") ||
		!strings.Contains(got["dashboard"], "failed: the session hit its time limit") {
		t.Errorf("verdicts %v", got)
	}
	if len(r.filed) != 0 {
		t.Errorf("filed %v", r.filed)
	}
}

// TestRunLocal: a local run starts the app with local-start in a worktree of its own, gives the sessions the
// local URL, and stops the app at the end.
func TestRunLocal(t *testing.T) {
	r := newRig(t)
	r.file.LocalStart = "make serve"
	r.launch.body = func(spec core.SessionSpec) core.SessionResult {
		writeFindings(t, spec, "[]")
		return core.SessionResult{}
	}
	stopped := false
	StartLocal = func(ctx context.Context, dir, command, url string, wait time.Duration, logPath string) (func(), error) {
		if command != "make serve" || url != "http://localhost:8080" || wait != 3*time.Minute {
			t.Errorf("StartLocal %s %q %s %s", dir, command, url, wait)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "a.txt")); err != nil || string(b) != "two\n" {
			t.Errorf("the app's worktree is not at the commit: %q %v", b, err)
		}
		return func() { stopped = true }, nil
	}
	if _, err := Start(context.Background(), r.deps(), Options{Where: WhereLocal, Commit: r.commits[1], Areas: []string{"auth"}}); err != nil {
		t.Fatal(err)
	}
	if !stopped {
		t.Error("the app was not stopped")
	}
	if len(r.briefs) != 1 || r.briefs[0].BaseURL != "http://localhost:8080" || r.briefs[0].Where != WhereLocal || r.briefs[0].Area.Name != "Auth" {
		t.Errorf("briefs %+v", r.briefs)
	}

	// The app never answering fails every area and starts no session.
	r.launch.specs = nil
	StartLocal = func(ctx context.Context, dir, command, url string, wait time.Duration, logPath string) (func(), error) {
		return nil, errors.New("never answered")
	}
	id, err := Start(context.Background(), r.deps(), Options{Where: WhereLocal, Commit: r.commits[1]})
	if err != nil || len(r.launch.specs) != 0 {
		t.Fatalf("%q %v %d sessions", id, err, len(r.launch.specs))
	}
	for _, e := range ofType(r.events(id), core.EvTestArea) {
		var a core.TestAreaData
		if _ = e.Decode(&a); a.Status != core.VerdictFailed {
			t.Errorf("area %+v", a)
		}
	}
}

// TestAfterDeploy: after a deploy, the API areas only when browser-runs is "on demand", every area otherwise.
func TestAfterDeploy(t *testing.T) {
	r := newRig(t)
	r.launch.body = func(spec core.SessionSpec) core.SessionResult {
		writeFindings(t, spec, "[]")
		return core.SessionResult{}
	}
	r.file.BrowserRuns = BrowserOnDemand
	o := Options{Where: WhereStaging, Commit: r.commits[2], After: Link{Deploy: "deploy-20261221-010101"}}
	if _, err := Start(context.Background(), r.deps(), o); err != nil {
		t.Fatal(err)
	}
	if got := r.launch.names(); !slices.Equal(got, []string{"auth", "billing"}) {
		t.Errorf("on demand: sessions %v", got)
	}
	r.launch.specs = nil
	r.file.BrowserRuns = BrowserEveryDeploy
	if _, err := Start(context.Background(), r.deps(), o); err != nil {
		t.Fatal(err)
	}
	if got := r.launch.names(); !slices.Equal(got, []string{"auth", "billing", "dashboard"}) {
		t.Errorf("every-deploy: sessions %v", got)
	}
	// No API area and browser areas on demand: no run.
	r.launch.specs = nil
	r.file.BrowserRuns = BrowserOnDemand
	r.file.Areas = r.file.Areas[2:]
	if id, err := Start(context.Background(), r.deps(), o); id != "" || err != nil || len(r.launch.specs) != 0 {
		t.Errorf("%q %v %d sessions", id, err, len(r.launch.specs))
	}
}

func must(b []byte, _ error) []byte { return b }

// TestNoFile: a repository with no TESTS.md has no test run.
func TestNoFile(t *testing.T) {
	r := newRig(t)
	r.hasFile = false
	id, err := Start(context.Background(), r.deps(), Options{Where: WhereStaging})
	var ue *core.UsageError
	if id != "" || !errors.Is(err, ErrNoFile) || !errors.As(err, &ue) {
		t.Fatalf("%q %v", id, err)
	}
	if runs, _ := r.st.Runs(core.RunFilter{}); len(runs) != 0 || len(r.launch.specs) != 0 {
		t.Errorf("runs %v, sessions %d", runs, len(r.launch.specs))
	}
}

// TestRefused: an unknown area, a place with no URL, a commit that is not one, a file with problems.
func TestRefused(t *testing.T) {
	r := newRig(t)
	r.file.Local = ""
	for o, want := range map[*Options]string{
		{Areas: []string{"nope"}}:                       `no area "nope"`,
		{Where: WhereLocal}:                             "no local: line",
		{Where: "production"}:                           "give local or staging",
		{Where: WhereStaging, Commit: "no-such-commit"}: "not a commit",
	} {
		_, err := Start(context.Background(), r.deps(), *o)
		var ue *core.UsageError
		if err == nil || !strings.Contains(err.Error(), want) || !errors.As(err, &ue) {
			t.Errorf("%+v: %v, want %q", *o, err, want)
		}
	}
	Load = func(string) (File, bool, []string) { return r.file, true, []string{"line 3: a credential value"} }
	if _, err := Start(context.Background(), r.deps(), Options{}); err == nil || !strings.Contains(err.Error(), "credential value") {
		t.Errorf("problems: %v", err)
	}
	if len(r.launch.specs) != 0 {
		t.Errorf("%d sessions", len(r.launch.specs))
	}
}

// TestWaitAndReplace: a run asked for while one runs at the same place waits, a newer commit replaces it, and
// the first process tests the newest after its own run; the change under test is since the commit tested.
func TestWaitAndReplace(t *testing.T) {
	r := newRig(t)
	release := make(chan struct{})
	first := make(chan struct{})
	var once sync.Once
	r.launch.body = func(spec core.SessionSpec) core.SessionResult {
		if spec.Name == "wavego-test-auth" {
			once.Do(func() { close(first); <-release })
		}
		writeFindings(t, spec, "[]")
		return core.SessionResult{}
	}
	d := r.deps()
	type ret struct {
		id  string
		err error
	}
	done := make(chan ret, 1)
	go func() {
		id, err := Start(context.Background(), d, Options{Where: WhereStaging, Commit: r.commits[0], Areas: []string{"Auth"}})
		done <- ret{id, err}
	}()
	select {
	case <-first:
	case <-time.After(10 * time.Second):
		t.Fatal("the first run did not start")
	}
	for _, c := range r.commits[1:] {
		id, err := Start(context.Background(), d, Options{Where: WhereStaging, Commit: c, Areas: []string{"Auth"}})
		if id != "" || err != nil {
			t.Fatalf("a second run did not wait: %q %v", id, err)
		}
	}
	// Another place does not wait.
	StartLocal = func(context.Context, string, string, string, time.Duration, string) (func(), error) {
		return func() {}, nil
	}
	if id, err := Start(context.Background(), d, Options{Where: WhereLocal, Commit: r.commits[0], Areas: []string{"Billing"}}); id == "" || err != nil {
		t.Fatalf("a local run waited for the staging one: %q %v", id, err)
	}
	if !strings.Contains(r.out.String(), "waits for it") {
		t.Errorf("output %s", r.out)
	}
	close(release)
	res := <-done
	if res.err != nil || res.id == "" {
		t.Fatal(res.err)
	}
	var staging []BriefInput
	for _, b := range r.briefs {
		if b.Where == WhereStaging {
			staging = append(staging, b)
		}
	}
	if len(staging) != 2 || staging[0].Commit != r.commits[0] || staging[1].Commit != r.commits[2] {
		t.Fatalf("staging runs tested %+v", staging)
	}
	if !strings.Contains(staging[0].Changes, "No earlier tested") {
		t.Errorf("first changes %q", staging[0].Changes)
	}
	if c := staging[1].Changes; !strings.Contains(c, "commit two") || !strings.Contains(c, "commit three") || !strings.Contains(c, "a.txt") ||
		strings.Contains(c, "commit one") {
		t.Errorf("second changes %q", c)
	}
}

// TestDetach: a detached start checks the request, then hands it, areas and commit resolved, to Detach.
func TestDetach(t *testing.T) {
	r := newRig(t)
	var got Options
	Detach = func(ctx context.Context, d Deps, o Options) (string, error) {
		got = o
		return "test-20261221-000000", nil
	}
	r.file.BrowserRuns = BrowserOnDemand
	id, err := Start(context.Background(), r.deps(), Options{Commit: "HEAD", Detach: true, After: Link{Deploy: "deploy-1"}})
	if err != nil || id != "test-20261221-000000" {
		t.Fatalf("%q %v", id, err)
	}
	want := Options{Where: WhereStaging, Commit: r.commits[2], Areas: []string{"Auth", "Billing"}, After: Link{Deploy: "deploy-1"}}
	if b1, _ := json.Marshal(got); string(b1) != string(must(json.Marshal(want))) {
		t.Errorf("detached %+v, want %+v", got, want)
	}
	if len(r.launch.specs) != 0 {
		t.Errorf("%d sessions", len(r.launch.specs))
	}
}

// TestStartLocal: the app's command runs until the URL answers and is stopped after; one that ends first, or
// no command while nothing answers, is an error.
func TestStartLocal(t *testing.T) {
	oldAnswers, oldPoll := answers, pollEvery
	t.Cleanup(func() { answers, pollEvery = oldAnswers, oldPoll })
	pollEvery = 10 * time.Millisecond
	dir := t.TempDir()
	log := filepath.Join(dir, "local.log")
	var mu sync.Mutex
	up := false
	answers = func(string) bool { mu.Lock(); defer mu.Unlock(); return up }
	if _, err := startLocal(context.Background(), dir, "", "http://localhost:1", time.Second, log); err == nil || !strings.Contains(err.Error(), "local-start") {
		t.Errorf("no command: %v", err)
	}
	if _, err := startLocal(context.Background(), dir, "echo starting; exit 3", "http://localhost:1", time.Second, log); err == nil ||
		!strings.Contains(err.Error(), "ended before") {
		t.Errorf("ended: %v", err)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "starting") {
		t.Errorf("log %q", b)
	}
	if _, err := startLocal(context.Background(), dir, "sleep 30", "http://localhost:1", 50*time.Millisecond, log); err == nil ||
		!strings.Contains(err.Error(), "never answered") {
		t.Errorf("never: %v", err)
	}
	go func() { time.Sleep(50 * time.Millisecond); mu.Lock(); up = true; mu.Unlock() }()
	begin := time.Now()
	stop, err := startLocal(context.Background(), dir, "touch started; sleep 30", "http://localhost:1", 5*time.Second, log)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if time.Since(begin) > 5*time.Second {
		t.Errorf("stop took %s", time.Since(begin))
	}
	if _, err := os.Stat(filepath.Join(dir, "started")); err != nil {
		t.Errorf("the command did not run in its folder: %v", err)
	}
}

// TestPkgIDs: area names become package names, unique.
func TestPkgIDs(t *testing.T) {
	got := pkgIDs([]Area{{Name: "Sign in / out"}, {Name: "sign-in-out"}, {Name: "!!!"}})
	if !slices.Equal(got, []core.PackageID{"sign-in-out", "sign-in-out-2", "area"}) {
		t.Errorf("%v", got)
	}
}
