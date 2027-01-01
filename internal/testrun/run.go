package testrun

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// The test run (v2.23 T2): one package per area, all in one batch, each session in a detached worktree of the
// commit under test, through the machine's queue. One test run of a repository and place at a time: as for
// deploys (v2.18 D2), the wait is two files under <git common dir>/wavego/test-<where>: "lock", held (flock)
// by the process that tests, and "next", the newest request not yet taken, which a newer one replaces.

func init() { Start = start }

// ErrNoFile is wrapped by Start's error for a repository with no TESTS.md: it has no tests, and a deploy
// starts none.
var ErrNoFile = errors.New("no " + FileName)

// BriefInput is what a test session's brief is written from: brief.TestInput (INTERFACES §2) field for field.
// internal/brief imports this package, so the brief is reached through the Brief variable.
type BriefInput struct {
	Area                                          Area
	File                                          File
	Where, BaseURL, Commit                        string
	Changes                                       string // commits and changed files, already cut to 8 KB
	FindingsPath, ReportPath, BriefPath, Worktree string
}

// The seams: the command line sets Brief (to brief.Test) and Detach (a background `wavego test`); tests fake
// them and StartLocal.
var (
	// Brief writes a test session's brief and prompt.
	Brief = func(in BriefInput) (brief, prompt string, err error) {
		return "", "", errors.New("testrun: the brief of a test session is " + ErrNotBuilt.Error())
	}
	// Detach starts the test run of o in a background process and returns its run id; nil: Start runs it in
	// the foreground even when o.Detach is set.
	Detach func(ctx context.Context, d Deps, o Options) (string, error)
	// StartLocal starts the app for a local run (T1): it returns at once when url already answers, else runs
	// command in dir and waits up to wait for url to answer. stop ends what it started.
	StartLocal = startLocal
	// WriteReport writes a finished run's report.md; the command line sets it to report.Write (report imports
	// brief, which imports this package). nil: no report.
	WriteReport func(r core.Run, now time.Time) (string, error)
)

// The limits of T1 and T2.
const (
	localWait  = 3 * time.Minute
	changesMax = 8 << 10
	stopGrace  = 10 * time.Second
)

// tester is the test runs of one process for one repository and place.
type tester struct {
	d    Deps
	root string
	file File
	dir  string // <git common dir>/wavego/test-<where>
	mu   sync.Mutex
	// wtMu runs one worktree add or remove at a time: two at once can read each other's half-written
	// .git/worktrees entry and fail ("failed to read .git/worktrees/<name>/commondir").
	wtMu sync.Mutex
}

// start is Start: it checks the request, then tests it, or leaves it to the test run of this repository and
// place that runs now. It returns the id of the first run it made; "" when the request waits for another
// process's run.
func start(ctx context.Context, d Deps, o Options) (string, error) {
	if d.Clock == nil {
		d.Clock = core.RealClock{}
	}
	if d.Out == nil {
		d.Out = io.Discard
	}
	if d.Runner == nil {
		d.Runner = core.ExecRunner{}
	}
	if d.Repo == nil || d.Store == nil {
		return "", errors.New("test: no repository or store; this is a bug in wavego")
	}
	root := d.Repo.Root()
	f, ok, problems := Load(root)
	if !ok {
		return "", core.UsageErr(fmt.Errorf("test: %s has no %s, so it has no tests: %w", root, FileName, ErrNoFile))
	}
	if len(problems) > 0 {
		return "", core.UsageErr(fmt.Errorf("test: %s of %s has %d problem(s): %s; `wavego test --check` lists them",
			FileName, root, len(problems), strings.Join(problems, "; ")))
	}
	where, _, err := place(f, o.Where)
	if err != nil {
		return "", err
	}
	areas, err := pick(f, o)
	if err != nil {
		return "", err
	}
	x := &tester{d: d, root: root, file: f}
	if len(areas) == 0 {
		x.say("test: %s has no area to test on %s (browser-runs: %s leaves its browser areas to a start by hand)", root, where, f.BrowserRuns)
		return "", nil
	}
	commit, err := x.commit(ctx, o.Commit)
	if err != nil {
		return "", err
	}
	o.Where, o.Commit, o.Areas = where, commit, nil
	for _, a := range areas {
		o.Areas = append(o.Areas, a.Name)
	}
	if o.Detach && Detach != nil {
		o.Detach = false
		return Detach(ctx, d, o)
	}
	o.Detach = false
	x.dir = filepath.Join(d.Repo.CommonDir(), "wavego", "test-"+where)
	if err := os.MkdirAll(x.dir, 0o755); err != nil {
		return "", fmt.Errorf("test: %w", err)
	}
	if err := x.want(o); err != nil {
		return "", err
	}
	first := ""
	for {
		unlock, ok := x.tryLock()
		if !ok {
			if first == "" {
				x.say("test: a test run of %s on %s runs; %s waits for it and is tested after it, unless a newer commit is asked for first",
					root, where, short(commit))
			}
			return first, nil
		}
		next, err := x.take()
		if err != nil {
			unlock()
			return first, err
		}
		if next == nil {
			unlock()
			// a request written after take and before the unlock found the lock held: it is this process's.
			if n, _ := x.peek(); n == nil {
				return first, nil
			}
			continue
		}
		id, err := x.one(ctx, *next)
		unlock()
		if first == "" {
			first = id
		}
		if err != nil || ctx.Err() != nil {
			return first, err
		}
	}
}

// place returns where a run tests and its base URL: o.Where, else staging when the file names a staging URL,
// else local.
func place(f File, where string) (string, string, error) {
	switch where {
	case "":
		if f.Staging != "" {
			return WhereStaging, f.Staging, nil
		}
		where = WhereLocal
	case WhereLocal, WhereStaging:
	default:
		return "", "", core.UsageErr(fmt.Errorf("test: where %q: give %s or %s", where, WhereLocal, WhereStaging))
	}
	url := f.Staging
	if where == WhereLocal {
		url = f.Local
	}
	if url == "" {
		return "", "", core.UsageErr(fmt.Errorf("test: %s has no %s: line, so it cannot test on %s", FileName, where, where))
	}
	return where, url, nil
}

// pick returns the areas a run tests: those named, else after a deploy the API areas plus the browser areas
// when browser-runs is every-deploy (T2), else every area.
func pick(f File, o Options) ([]Area, error) {
	if len(o.Areas) > 0 {
		var out []Area
		for _, n := range o.Areas {
			i := slices.IndexFunc(f.Areas, func(a Area) bool { return strings.EqualFold(a.Name, strings.TrimSpace(n)) })
			if i < 0 {
				var names []string
				for _, a := range f.Areas {
					names = append(names, a.Name)
				}
				return nil, core.UsageErr(fmt.Errorf("test: %s has no area %q; its areas: %s", FileName, n, strings.Join(names, ", ")))
			}
			if !slices.ContainsFunc(out, func(a Area) bool { return a.Name == f.Areas[i].Name }) {
				out = append(out, f.Areas[i])
			}
		}
		return out, nil
	}
	if o.After.Deploy == "" {
		return slices.Clone(f.Areas), nil
	}
	return AfterDeploy(f), nil
}

// AfterDeploy returns the areas tested after a successful staging deploy (T2): the API areas, plus the browser
// areas unless browser-runs is "on demand".
func AfterDeploy(f File) []Area {
	var out []Area
	for _, a := range f.Areas {
		if a.Kind == KindAPI || (a.Kind == KindBrowser && f.BrowserRuns != BrowserOnDemand) {
			out = append(out, a)
		}
	}
	return out
}

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// commit returns the full hash of the commit under test: the one asked for, else the head of the default
// branch (the local branch of origin's HEAD, else origin's, else HEAD).
func (x *tester) commit(ctx context.Context, asked string) (string, error) {
	asked = strings.TrimSpace(asked)
	if asked != "" {
		if sha, err := x.git(ctx, x.root, "rev-parse", "--verify", "--quiet", asked+"^{commit}"); err == nil && fullSHA.MatchString(sha) {
			return sha, nil
		}
		return "", core.UsageErr(fmt.Errorf("test: --commit %s is not a commit of %s; fetch it first", asked, x.root))
	}
	var refs []string
	if b, err := x.git(ctx, x.root, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && b != "" {
		refs = append(refs, "refs/heads/"+strings.TrimPrefix(b, "origin/"), b)
	}
	for _, r := range append(refs, "HEAD") {
		if sha, err := x.git(ctx, x.root, "rev-parse", "--verify", "--quiet", r+"^{commit}"); err == nil && fullSHA.MatchString(sha) {
			return sha, nil
		}
	}
	return "", core.UsageErr(fmt.Errorf("test: cannot tell the head of the default branch of %s; give --commit", x.root))
}

func (x *tester) git(ctx context.Context, dir string, args ...string) (string, error) {
	out, errOut, code, err := x.d.Runner.Run(ctx, dir, "git", args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	if code != 0 {
		return strings.TrimSpace(out), fmt.Errorf("git %s exited %d: %s", strings.Join(args, " "), code, strings.TrimSpace(errOut))
	}
	return strings.TrimSpace(out), nil
}

// ---- one run per repository and place ----

// withNext runs fn under the short lock of the next file.
func (x *tester) withNext(fn func(path string) error) error {
	f, err := os.OpenFile(filepath.Join(x.dir, "next.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("test: %w", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("test: lock %s: %w", f.Name(), err)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck
	return fn(filepath.Join(x.dir, "next"))
}

// want makes o the request tested next, in place of any older one waiting.
func (x *tester) want(o Options) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return x.withNext(func(path string) error {
		if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
			return fmt.Errorf("test: %w", err)
		}
		return os.Rename(path+".tmp", path)
	})
}

// read returns the waiting request, clearing it when take; nil when none waits.
func (x *tester) read(take bool) (*Options, error) {
	var o *Options
	err := x.withNext(func(path string) error {
		b, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("test: %w", err)
		}
		var v Options
		if err := json.Unmarshal(b, &v); err == nil && v.Commit != "" {
			o = &v
		}
		if take {
			return os.Remove(path)
		}
		return nil
	})
	return o, err
}

func (x *tester) take() (*Options, error) { return x.read(true) }
func (x *tester) peek() (*Options, error) { return x.read(false) }

// tryLock takes the test lock of the repository and place without waiting; false when another run holds it.
func (x *tester) tryLock() (func(), bool) {
	f, err := os.OpenFile(filepath.Join(x.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, false
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, true
}

// last is the commit the previous run at this place tested; "" when none is known.
func (x *tester) last() string {
	b, _ := os.ReadFile(filepath.Join(x.dir, "last"))
	return strings.TrimSpace(string(b))
}

// ---- the run ----

// areaResult is how one area's session ended.
type areaResult struct {
	status, reason string
	findings       []Finding
}

// run is one test run being made.
type run struct {
	x      *tester
	r      core.Run
	id     string
	o      Options
	base   string
	change string
	mu     sync.Mutex
}

func (t *run) emit(typ string, batch int, p core.PackageID, data any) {
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, p
	t.emitEvent(e)
}

func (t *run) emitEvent(e core.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.r.Emit(e); err != nil {
		fmt.Fprintf(t.x.d.Out, "warning: writing the %s event failed: %v\n", e.Type, err)
	}
}

func (t *run) warn(p core.PackageID, format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	t.x.say("warning: test %s: %s", t.id, text)
	t.emit(core.EvWarning, 1, p, core.WarningData{Text: text})
}

// one is the test run of request o: its sessions, its findings and their filing, its report.
func (x *tester) one(ctx context.Context, o Options) (string, error) {
	d := x.d
	var areas []Area
	for _, n := range o.Areas {
		if i := slices.IndexFunc(x.file.Areas, func(a Area) bool { return a.Name == n }); i >= 0 {
			areas = append(areas, x.file.Areas[i])
		}
	}
	_, base, _ := place(x.file, o.Where)
	opts := map[string]string{"where": o.Where, "commit": o.Commit, "since": o.Since, "base_url": base,
		"areas": strings.Join(o.Areas, ", "), "after_deploy": o.After.Deploy, "after_land": o.After.Land,
		"after_flow": o.After.Flow, "after_plan_run": o.After.PlanRun}
	for k, v := range opts {
		if v == "" {
			delete(opts, k)
		}
	}
	r, err := d.Store.CreateRun(core.RunMeta{Repo: x.root, Prefix: core.TestPrefix, Options: opts})
	if err != nil {
		return "", err
	}
	t := &run{x: x, r: r, id: r.ID(), o: o, base: base}
	project := filepath.Base(filepath.Dir(filepath.Dir(r.Dir())))
	if x.d.Leaser == nil && x.d.Queue != nil {
		// Every area at once (one batch), as many as the machine's memory admits.
		x.d.Leaser = &queue.Leaser{Q: x.d.Queue, Project: project, Clock: x.d.Clock}
	}
	pkgs := pkgIDs(areas)
	t.emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: t.id, Project: project, Repo: x.root, Prefix: core.TestPrefix,
		Max: len(areas), PID: os.Getpid(), Argv: os.Args, Batches: [][]core.PackageID{pkgs}})
	t.emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: pkgs, BaseHead: o.Commit})
	t.emit(core.EvTestStarted, 1, "", core.TestStartedData{Where: o.Where, Commit: o.Commit, Areas: o.Areas})
	x.say("test %s: %s of %s on %s at %s: %s", t.id, short(o.Commit), filepath.Base(x.root), o.Where, base, strings.Join(o.Areas, ", "))

	since := o.Since
	if since == "" {
		since = x.last()
	}
	t.change = x.changes(ctx, since, o.Commit)

	results := make([]areaResult, len(areas))
	stopApp, appErr := t.startApp(ctx)
	if appErr != nil {
		t.warn("", "%v", appErr)
		for i := range areas {
			results[i] = areaResult{status: core.VerdictFailed, reason: appErr.Error()}
		}
	} else {
		var wg sync.WaitGroup
		for i, a := range areas {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i] = t.area(ctx, pkgs[i], a)
			}()
		}
		wg.Wait()
		stopApp()
	}

	var all []Finding
	tested := false
	for i, a := range areas {
		res := results[i]
		if ctx.Err() != nil && res.status != core.VerdictDone {
			res.status = core.VerdictInterrupted
		}
		tested = tested || res.status == core.VerdictDone
		all = append(all, res.findings...)
		t.emit(core.EvTestArea, 1, pkgs[i], core.TestAreaData{Area: a.Name, Status: res.status, Findings: len(res.findings)})
		t.emit(core.EvPkgFinalized, 1, pkgs[i], core.PkgFinalizedData{Verdict: res.status, Stage: stageOf(res), Reason: res.reason, Commit: o.Commit})
		line := fmt.Sprintf("test %s: %s %s, %d finding(s)", t.id, a.Name, res.status, len(res.findings))
		if res.reason != "" {
			line += ": " + res.reason
		}
		x.say("%s", line)
	}
	filed := 0
	if len(all) > 0 && ctx.Err() == nil {
		for _, f := range FileFindings(context.WithoutCancel(ctx), d, t.id, all) {
			if f.Err != "" {
				t.warn(pkgOf(pkgs, areas, f.Finding.Area), "filing the finding %q failed: %s", f.Finding.Title, f.Err)
				continue
			}
			if f.URL == "" {
				continue
			}
			filed++ // FileFindings records test.filed itself
		}
	}
	t.emit(core.EvTestFinished, 1, "", core.TestFinishedData{Findings: len(all), Filed: filed})
	if tested {
		_ = os.WriteFile(filepath.Join(x.dir, "last"), []byte(o.Commit+"\n"), 0o644)
	}
	status, reason := core.RunFinished, fmt.Sprintf("%d area(s), %d finding(s), %d filed", len(areas), len(all), filed)
	var runErr error
	if ctx.Err() != nil {
		status, reason = core.RunStopped, "stopped"
		runErr = fmt.Errorf("test %s stopped: %w", t.id, core.ErrStopped)
	}
	t.emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: status, Reason: reason})
	x.say("test %s %s: %s", t.id, status, reason)
	if WriteReport == nil {
		return t.id, runErr
	}
	if _, err := WriteReport(r, d.Clock.Now()); err != nil {
		fmt.Fprintf(d.Out, "warning: writing the report of %s failed: %v\n", t.id, err)
	}
	return t.id, runErr
}

func stageOf(res areaResult) string {
	if res.status == core.VerdictFailed {
		return core.StageSession
	}
	return ""
}

// pkgOf is the package of the area named area; "" when no area has that name.
func pkgOf(pkgs []core.PackageID, areas []Area, area string) core.PackageID {
	for i, a := range areas {
		if strings.EqualFold(a.Name, area) {
			return pkgs[i]
		}
	}
	return ""
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// AreaPkg is the package of the area named name in a test run: its name in lower case with every other run of
// characters a dash; "area" when nothing is left. FileFindings finds an area's findings and evidence in it.
func AreaPkg(name string) core.PackageID {
	base := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if base == "" {
		base = "area"
	}
	return core.PackageID(base)
}

// pkgIDs names the package of each area: its name in lower case with every other run of characters a dash,
// made unique with -2, -3...
func pkgIDs(areas []Area) []core.PackageID {
	seen := map[string]bool{}
	out := make([]core.PackageID, len(areas))
	for i, a := range areas {
		base := string(AreaPkg(a.Name))
		id := base
		for n := 2; seen[id]; n++ {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		seen[id] = true
		out[i] = core.PackageID(id)
	}
	return out
}

// changes is the change under test (T2): the commits and changed files between since and commit, cut to 8 KB.
func (x *tester) changes(ctx context.Context, since, commit string) string {
	switch {
	case since == "":
		return "No earlier tested or deployed commit is known at this place: test the areas as they are."
	case since == commit:
		return "The same commit as the previous test run at this place."
	}
	log, err1 := x.git(ctx, x.root, "log", "--oneline", "--no-decorate", since+".."+commit)
	files, err2 := x.git(ctx, x.root, "diff", "--name-status", since, commit)
	if err1 != nil || err2 != nil {
		return fmt.Sprintf("The change since %s cannot be read here: test the areas as they are.", short(since))
	}
	text := fmt.Sprintf("Since %s:\n\nCommits:\n%s\n\nChanged files:\n%s\n", short(since), log, files)
	if len(text) > changesMax {
		const more = "\n[cut to 8 KB]\n"
		text = text[:changesMax-len(more)] + more
	}
	return text
}

// startApp starts the app of a local run (local-start, up to 3 minutes) in a worktree of its own; nothing for
// a staging run.
func (t *run) startApp(ctx context.Context) (func(), error) {
	if t.o.Where != WhereLocal {
		return func() {}, nil
	}
	f := t.x.file
	var wt string
	if f.LocalStart != "" {
		var err error
		if wt, err = t.worktree(ctx, "app"); err != nil {
			return nil, fmt.Errorf("the worktree of the app: %w", err)
		}
	}
	log := filepath.Join(t.r.Dir(), "local-start.log")
	stop, err := StartLocal(ctx, wt, f.LocalStart, f.Local, localWait, log)
	if err != nil {
		t.x.dropWorktree(wt)
		return nil, fmt.Errorf("the app did not answer at %s: %w", f.Local, err)
	}
	return func() { stop(); t.x.dropWorktree(wt) }, nil
}

// worktree makes a detached worktree of the commit under test for package p.
func (t *run) worktree(ctx context.Context, p core.PackageID) (string, error) {
	wt := t.x.d.Repo.WorktreePath(t.id, p)
	t.x.wtMu.Lock()
	defer t.x.wtMu.Unlock()
	if _, err := t.x.git(ctx, t.x.root, "worktree", "add", "--detach", wt, t.o.Commit); err != nil {
		return "", err
	}
	return wt, nil
}

// dropWorktree removes a worktree with whatever its session changed in it.
func (x *tester) dropWorktree(wt string) {
	if wt == "" {
		return
	}
	x.wtMu.Lock()
	defer x.wtMu.Unlock()
	ctx := context.Background()
	if _, err := x.git(ctx, x.root, "worktree", "remove", "--force", wt); err != nil {
		_ = os.RemoveAll(wt)
		_, _ = x.git(ctx, x.root, "worktree", "prune")
	}
}

// area runs the session of one area and reads its findings.
func (t *run) area(ctx context.Context, p core.PackageID, a Area) areaResult {
	d := t.x.d
	dir := t.r.PkgDir(p)
	wt, err := t.worktree(ctx, p)
	if err != nil {
		return areaResult{status: core.VerdictFailed, reason: "cannot make the worktree: " + err.Error()}
	}
	defer t.x.dropWorktree(wt)
	t.emit(core.EvPkgWorktree, 1, p, core.PkgWorktreeData{Path: wt, Created: true})
	findingsPath := filepath.Join(dir, FindingsFile)
	reportPath := filepath.Join(dir, "report.md")
	briefPath := filepath.Join(dir, "brief.md")
	text, prompt, err := Brief(BriefInput{Area: a, File: t.x.file, Where: t.o.Where, BaseURL: t.base, Commit: t.o.Commit,
		Changes: t.change, FindingsPath: findingsPath, ReportPath: reportPath, BriefPath: briefPath, Worktree: wt})
	if err == nil {
		err = os.WriteFile(briefPath, []byte(text), 0o644)
	}
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "prompt.txt"), []byte(prompt), 0o644)
	}
	if err != nil {
		return areaResult{status: core.VerdictFailed, reason: "cannot write the brief: " + err.Error()}
	}
	env := []string{"WAVEGO_RUN_ID=" + t.id, "WAVEGO_PKG=" + string(p), "WAVEGO_PKG_DIR=" + dir,
		"WAVEGO_REPORT=" + reportPath, "WAVEGO_FINDINGS=" + findingsPath}
	for _, name := range t.x.file.Accounts {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		} else {
			t.warn(p, "the account variable %s is not set in wavego's environment; the session runs without it", name)
		}
	}
	timeout := d.Cfg.Tests.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	main := d.Repo.MainCheckout() // the settings name it, also for a test run started in a linked worktree
	if main == "" {
		main = t.x.root
	}
	ch := d.Cfg.ChoiceFor(main, config.UseTest)
	spec := core.SessionSpec{
		Kind: core.KindTest, Name: "wavego-test-" + string(p), Dir: wt, Prompt: prompt,
		Settings: core.Settings{Model: ch.Model, Effort: ch.Effort}, ModelFrom: ch.ModelFrom, EffortFrom: ch.EffortFrom,
		AddDirs: []string{dir}, StrictMCP: d.Cfg.Run.MCP == "none", Env: env,
		StreamPath: filepath.Join(dir, "stream.jsonl"), StderrPath: filepath.Join(dir, "stderr.log"),
		Timeout: timeout, IdleTimeout: d.Cfg.Run.StallTimeout, RequireCap: d.Cfg.Memory.RequireCap,
		SessionID: newUUID(), Scope: ScopeName(t.id, string(p)),
	}
	var lease core.SessionLease
	if d.Leaser != nil {
		started := d.Clock.Now()
		l, err := d.Leaser.Acquire(ctx, t.id, string(p), core.KindTest, core.ClassStack)
		if err != nil {
			if ctx.Err() != nil {
				return areaResult{status: core.VerdictInterrupted, reason: "stopped before its session started"}
			}
			return areaResult{status: core.VerdictFailed, reason: "the queue refused the session: " + err.Error()}
		}
		lease = l
		defer lease.Release(0)
		var est int64
		if e, ok := l.(interface{ Estimate() int64 }); ok {
			est = e.Estimate()
		}
		id := ""
		if i, ok := l.(interface{ ID() string }); ok {
			id = i.ID()
		}
		if d.Cfg.Memory.Cap {
			spec.MemMax = session.CapFor(est)
		}
		t.emit(core.EvPkgQueued, 1, p, core.PkgQueuedData{Lease: id, Estimate: est, Class: core.ClassStack})
		t.emit(core.EvPkgAdmitted, 1, p, core.PkgAdmittedData{WaitedMS: d.Clock.Since(started).Milliseconds()})
	}
	if spec.MemMax == 0 && d.Cfg.Memory.Cap {
		// No queue estimate (no leaser): the floor of a package session's cap.
		spec.MemMax = session.CapFor(0)
	}
	if d.Launcher == nil {
		return areaResult{status: core.VerdictFailed, reason: "no session launcher; this is a bug in wavego"}
	}
	s, err := d.Launcher.Start(ctx, spec, func(e core.Event) {
		e.Batch, e.Pkg = 1, p
		t.emitEvent(e)
	})
	if err != nil {
		return areaResult{status: core.VerdictFailed, reason: "the session did not start: " + err.Error()}
	}
	done := make(chan struct{})
	if lease != nil {
		go func() {
			select {
			case <-lease.Stopped():
				s.Stop(stopGrace)
			case <-done:
			}
		}()
	}
	res := s.Wait()
	close(done)
	if b, err := json.MarshalIndent(res, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "result.json"), b, 0o644)
	}
	if _, err := os.Stat(reportPath); err != nil && strings.TrimSpace(res.FinalText) != "" {
		_ = os.WriteFile(reportPath, []byte(res.FinalText), 0o644)
	}
	if changed := t.x.changed(wt, t.o.Commit); changed != "" {
		t.warn(p, "the session of %s changed %s; its changes were dropped with its worktree", a.Name, changed)
	}
	out := areaResult{status: core.VerdictDone}
	switch {
	case ctx.Err() != nil:
		out = areaResult{status: core.VerdictInterrupted, reason: "stopped"}
	case res.Error != "" || res.Exit != 0 || res.Timeout != "" || res.OOM || res.Signal != "":
		out = areaResult{status: core.VerdictFailed, reason: sessionFailure(res)}
	}
	fs, err := ReadFindings(findingsPath)
	switch {
	case err == nil:
		for i := range fs {
			if strings.TrimSpace(fs[i].Area) == "" {
				fs[i].Area = a.Name
			}
		}
		out.findings = fs
	case out.status == core.VerdictDone && errors.Is(err, os.ErrNotExist):
		out = areaResult{status: core.VerdictFailed, reason: "the session wrote no " + FindingsFile}
	case out.status == core.VerdictDone:
		out = areaResult{status: core.VerdictFailed, reason: err.Error()}
	}
	return out
}

// ScopeName is the systemd unit of a test session (v2.24 X3): wavego-<run>-<area>.scope, as a package
// session's, with every character outside letters, digits, - and _ made _.
func ScopeName(runID, pkg string) string {
	clean := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			return c
		}
		return '_'
	}, runID+"-"+pkg)
	return "wavego-" + clean + ".scope"
}

// sessionFailure says in a line why a session did not end well.
func sessionFailure(res core.SessionResult) string {
	switch {
	case res.Timeout != "":
		return "the session hit its time limit (" + res.Timeout + ")"
	case res.OOM && res.Error == "":
		return "the session ran out of memory"
	case res.KillCause != "":
		return "the session was " + res.Error
	case res.Error != "":
		return "the session failed: " + res.Error
	case res.Signal != "":
		return "the session was ended by " + res.Signal
	}
	return fmt.Sprintf("the session exited %d", res.Exit)
}

// changed lists what a session changed in its worktree that a test session must not: commits, or tracked
// files that differ from the commit under test; "" when nothing.
func (x *tester) changed(wt, commit string) string {
	ctx := context.Background()
	var parts []string
	if head, err := x.git(ctx, wt, "rev-parse", "HEAD"); err == nil && head != commit {
		parts = append(parts, "the worktree's HEAD (it committed)")
	}
	if out, err := x.git(ctx, wt, "diff", "--name-only", commit); err == nil && out != "" {
		parts = append(parts, "the tracked files "+strings.Join(strings.Split(out, "\n"), ", "))
	}
	return strings.Join(parts, " and ")
}

// startLocal is StartLocal.
func startLocal(ctx context.Context, dir, command, url string, wait time.Duration, logPath string) (func(), error) {
	if answers(url) {
		return func() {}, nil
	}
	if command == "" {
		return nil, fmt.Errorf("nothing answers there and %s has no local-start: line; start the app first", FileName)
	}
	logf, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return nil, fmt.Errorf("local-start: %w", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); logf.Close(); close(exited) }()
	stop := func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(stopGrace):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-exited
		}
	}
	deadline := time.Now().Add(wait)
	for {
		if answers(url) {
			return stop, nil
		}
		select {
		case <-exited:
			return nil, fmt.Errorf("local-start %q ended before the app answered; its output is in %s", command, logPath)
		case <-ctx.Done():
			stop()
			return nil, ctx.Err()
		case <-time.After(pollEvery):
		}
		if time.Now().After(deadline) {
			stop()
			return nil, fmt.Errorf("local-start %q ran %s and the app never answered; its output is in %s", command, wait, logPath)
		}
	}
}

// answers says whether anything answers an HTTP request at url; tests replace it.
var answers = func(url string) bool {
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

var pollEvery = time.Second

// newUUID returns a random UUID (version 4) for a fresh session.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// short is the first 7 characters of a commit.
func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// say prints one line to the output.
func (x *tester) say(format string, args ...any) {
	x.mu.Lock()
	defer x.mu.Unlock()
	fmt.Fprintf(x.d.Out, "%s %s\n", x.d.Clock.Now().Local().Format("15:04:05"), fmt.Sprintf(format, args...))
}
