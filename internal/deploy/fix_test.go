package deploy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
)

const fixSHA = "abc1234def5678"

// fixWorld is a repository, a deploy run and a machine of fakes for Fix: git answers from fakeGit, sessions
// act through script.
type fixWorld struct {
	t      *testing.T
	main   string
	run    *fakeRun
	git    *fakeGit
	queue  *fixQueue
	pub    *fakePub
	starts []core.SessionSpec
	script func(k int, spec core.SessionSpec) // k: 0-based session
	cfg    config.Config
}

func newFixWorld(t *testing.T) *fixWorld {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	base := t.TempDir()
	w := &fixWorld{t: t, main: filepath.Join(base, "app")}
	if err := os.MkdirAll(w.main, 0o755); err != nil {
		t.Fatal(err)
	}
	w.run = &fakeRun{id: "deploy-20261220-000000", dir: filepath.Join(base, "run")}
	w.git = &fakeGit{head: "h0"}
	w.queue = &fixQueue{}
	w.pub = &fakePub{}
	w.cfg = config.Default()
	w.cfg.Deploy.Targets = map[string]config.Target{w.main: {Workflow: "deploy-staging.yml", Environment: "staging"}}
	w.cfg.Memory.Cap = false
	return w
}

func (w *fixWorld) deps() Deps {
	return Deps{Cfg: w.cfg, Repo: &fixRepo{main: w.main}, Store: &fakeStore{run: w.run}, Queue: w.queue,
		Launcher: &fixLauncher{w: w}, Forge: nil, Actions: fakeActions{}, Pub: w.pub, Clock: core.RealClock{},
		Runner: w.git, Out: &strings.Builder{}}
}

func (w *fixWorld) fix(logs map[string]string) (string, Result) {
	return Fix(context.Background(), w.deps(), forge.WorkflowRun{ID: 77, HeadSHA: fixSHA, Status: "completed",
		Conclusion: "failure", URL: "https://github.example/o/app/actions/runs/77"}, logs, fixSHA)
}

func (w *fixWorld) pkgDir() string { return w.run.PkgDir(core.DeployPkg(fixSHA)) }

func (w *fixWorld) wt() string { return filepath.Join(filepath.Dir(w.main), "app-deploy-abc1234") }

// writeSessionReport writes a session's report where its spec says.
func writeSessionReport(t *testing.T, spec core.SessionSpec, text string) {
	for _, e := range spec.Env {
		if p, ok := strings.CutPrefix(e, "WAVEGO_REPORT="); ok {
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("no WAVEGO_REPORT in the session's environment")
}

func TestFixOpensPullRequest(t *testing.T) {
	w := newFixWorld(t)
	var brief1 string
	w.script = func(k int, spec core.SessionSpec) {
		b, err := os.ReadFile(filepath.Join(w.pkgDir(), "brief.md"))
		if err != nil {
			t.Fatal(err)
		}
		brief1 = string(b)
		w.git.commit("Read the deploy key from the right secret")
		writeSessionReport(t, spec, "STATUS: done\nCOMMIT: h1\nCHANGED: The workflow read DEPLOY_KEY from a secret that was renamed;\nit reads STAGING_DEPLOY_KEY now.\nCHECKS: make test passed\n")
	}
	var big strings.Builder
	big.WriteString("FIRST LINE OF THE BIG LOG\n")
	for i := 0; big.Len() < 20*1024; i++ {
		fmt.Fprintf(&big, "step %05d of the deploy did something\n", i)
	}
	big.WriteString("error: LAST LINE OF THE BIG LOG\n")
	logs := map[string]string{"deploy": big.String(), "build": "error: build failed on line 3"}

	url, res := w.fix(logs)

	if url != "https://github.example/o/app/pull/9" {
		t.Fatalf("url %q, result %+v", url, res)
	}
	if res.Verdict != VerdictWaiting || res.Stage != core.StagePR || !strings.Contains(res.Reason, url) ||
		res.Commit != fixSHA || res.RunURL == "" {
		t.Errorf("result %+v", res)
	}
	if len(w.starts) != 1 {
		t.Fatalf("%d sessions, want 1", len(w.starts))
	}
	spec := w.starts[0]
	if spec.Dir != w.wt() || spec.Name != "wavego-deploy-deploy-abc1234" {
		t.Errorf("spec dir %q name %q", spec.Dir, spec.Name)
	}
	// The worktree and its branch.
	if !w.git.ran("worktree add -b fix/deploy-abc1234 " + w.wt() + " " + fixSHA) {
		t.Errorf("no worktree add; git calls:\n%s", strings.Join(w.git.calls, "\n"))
	}
	// The brief.
	for _, want := range []string{
		"Commit: `" + fixSHA + "`, on `main`",
		"Workflow: `deploy-staging.yml` (environment `staging`)",
		"Failed run: https://github.example/o/app/actions/runs/77",
		"Branch: `fix/deploy-abc1234`, into `main`",
		"## Job `build`", "## Job `deploy`", "error: build failed on line 3",
		"error: LAST LINE OF THE BIG LOG",
		"[... the first",
		"Fix only what makes the deploy fail",
		"Commit once",
		"STATUS: outside",
	} {
		if !strings.Contains(brief1, want) {
			t.Errorf("the brief lacks %q", want)
		}
	}
	if strings.Contains(brief1, "FIRST LINE OF THE BIG LOG") {
		t.Error("the brief carries the start of a log longer than 16 KB")
	}
	i := strings.Index(brief1, "## Job `deploy`")
	if n := len(brief1[i:]); n > brief.MaxDeployLogBytes+200 {
		t.Errorf("the deploy job's part is %d bytes; the log is cut to 16 KB", n)
	}
	// The queue: kind deploy, released.
	if len(w.queue.reqs) != 1 || w.queue.reqs[0].Kind != core.KindDeploy || w.queue.released != 1 {
		t.Errorf("queue %+v released %d", w.queue.reqs, w.queue.released)
	}
	// The push and the pull request.
	if !w.git.ran("push origin HEAD:refs/heads/fix/deploy-abc1234") {
		t.Errorf("no push; git calls:\n%s", strings.Join(w.git.calls, "\n"))
	}
	if len(w.pub.reqs) != 1 {
		t.Fatalf("%d pull requests", len(w.pub.reqs))
	}
	pr := w.pub.reqs[0]
	if pr.Head != "fix/deploy-abc1234" || pr.Base != "main" || pr.Title != "Fix the staging deploy of abc1234" {
		t.Errorf("pull request %+v", pr)
	}
	for _, want := range []string{"https://github.example/o/app/actions/runs/77", "`deploy-staging.yml`", "`build`, `deploy`",
		"it reads STAGING_DEPLOY_KEY now.", "- Read the deploy key from the right secret", "does not merge it"} {
		if !strings.Contains(pr.Body, want) {
			t.Errorf("the body lacks %q:\n%s", want, pr.Body)
		}
	}
	if !w.run.has(core.EvDeployFix) || !w.run.has(core.EvPkgWorktree) || !w.run.has(core.EvPkgQueued) {
		t.Errorf("events %v", w.run.types())
	}
}

func TestFixOutsideTheRepository(t *testing.T) {
	w := newFixWorld(t)
	w.script = func(k int, spec core.SessionSpec) {
		writeSessionReport(t, spec, "STATUS: outside\nCOMMIT: none\nOUTSIDE: The SSH key of the staging server expired;\nreplace the STAGING_SSH_KEY secret.\nCHECKS: none\n")
	}
	url, res := w.fix(map[string]string{"deploy": "Permission denied (publickey)"})
	if url != "" || res.Verdict != VerdictWaiting || res.Stage != StageOutside ||
		!strings.Contains(res.Reason, "The SSH key of the staging server expired; replace the STAGING_SSH_KEY secret.") {
		t.Errorf("url %q result %+v", url, res)
	}
	if len(w.starts) != 1 || len(w.pub.reqs) != 0 || w.git.ran("push") {
		t.Errorf("%d sessions, %d pull requests, git %v", len(w.starts), len(w.pub.reqs), w.git.calls)
	}
}

func TestFixRounds(t *testing.T) {
	w := newFixWorld(t)
	w.cfg.Deploy.Rounds = 2
	var briefs []string
	w.script = func(k int, spec core.SessionSpec) {
		b, _ := os.ReadFile(filepath.Join(w.pkgDir(), "brief.md"))
		briefs = append(briefs, string(b))
		writeSessionReport(t, spec, "STATUS: stopped\nCOMMIT: none\nSTOP REASON: cannot find the cause in the logs\n")
	}
	url, res := w.fix(map[string]string{"deploy": "exit 1"})
	if url != "" || res.Verdict != VerdictFailed || !strings.Contains(res.Reason, "cannot find the cause") {
		t.Errorf("url %q result %+v", url, res)
	}
	if len(w.starts) != 2 {
		t.Fatalf("%d sessions, want 2 (deploy.rounds)", len(w.starts))
	}
	if !strings.Contains(briefs[1], "Round: 2") || !strings.Contains(briefs[1], "it stopped: cannot find the cause in the logs") {
		t.Errorf("round 2's brief:\n%s", briefs[1])
	}
	if _, err := os.Stat(filepath.Join(w.pkgDir(), "report.round1.md")); err != nil {
		t.Errorf("round 1's report was not kept: %v", err)
	}
	// A second Fix of the same commit in the same deploy runs no third session.
	_, res = w.fix(map[string]string{"deploy": "exit 1"})
	if len(w.starts) != 2 || res.Verdict != VerdictFailed || !strings.Contains(res.Reason, "are used") {
		t.Errorf("%d sessions after a second Fix, result %+v", len(w.starts), res)
	}
}

func TestFixNoReportRetriesThenFails(t *testing.T) {
	w := newFixWorld(t)
	w.cfg.Deploy.Rounds = 1
	w.script = func(int, core.SessionSpec) {}
	_, res := w.fix(nil)
	if len(w.starts) != 1 || res.Verdict != VerdictFailed || !strings.Contains(res.Reason, "without a report") {
		t.Errorf("%d sessions, result %+v", len(w.starts), res)
	}
}

func TestFixThroughLeaser(t *testing.T) {
	w := newFixWorld(t)
	w.script = func(k int, spec core.SessionSpec) {
		w.git.commit("Fix the deploy script")
		writeSessionReport(t, spec, "STATUS: done\nCOMMIT: h1\nCHANGED: fixed the script\n")
	}
	l := &fakeLeaser{}
	d := w.deps()
	d.Queue, d.Leaser = nil, l
	url, res := Fix(context.Background(), d, forge.WorkflowRun{ID: 5}, map[string]string{"deploy": "x"}, fixSHA)
	if url == "" || res.Verdict != VerdictWaiting {
		t.Fatalf("url %q result %+v", url, res)
	}
	if len(l.kinds) != 1 || l.kinds[0] != core.KindDeploy || l.released != 1 {
		t.Errorf("leases %v released %d", l.kinds, l.released)
	}
	if !strings.Contains(w.pub.reqs[0].Body, "run 5") {
		t.Errorf("body without the run:\n%s", w.pub.reqs[0].Body)
	}
}

func TestFixNotATarget(t *testing.T) {
	w := newFixWorld(t)
	w.cfg.Deploy.Targets = map[string]config.Target{}
	_, res := w.fix(nil)
	if res.Verdict != VerdictFailed || !strings.Contains(res.Reason, "deploy.targets") || len(w.starts) != 0 {
		t.Errorf("result %+v, %d sessions", res, len(w.starts))
	}
}

func TestFixSessionFailure(t *testing.T) {
	w := newFixWorld(t)
	w.script = func(int, core.SessionSpec) {}
	l := &fixLauncher{w: w, res: core.SessionResult{Exit: 2}}
	d := w.deps()
	d.Launcher = l
	_, res := Fix(context.Background(), d, forge.WorkflowRun{ID: 5}, nil, fixSHA)
	if res.Verdict != VerdictFailed || res.Stage != core.StageSession || len(w.starts) != 1 {
		t.Errorf("result %+v, %d sessions", res, len(w.starts))
	}
}

// --- fakes ---

type fakeGit struct {
	mu      sync.Mutex
	calls   []string
	head    string
	n       int
	commits map[string][]string // head -> subjects since h0, in order
}

func (g *fakeGit) commit(subject string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.commits == nil {
		g.commits = map[string][]string{}
	}
	prev := g.commits[g.head]
	g.n++
	g.head = fmt.Sprintf("h%d", g.n)
	g.commits[g.head] = append(append([]string{}, prev...), subject)
}

func (g *fakeGit) ran(prefix string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func (g *fakeGit) Run(_ context.Context, dir, name string, args ...string) (string, string, int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if name != "git" {
		return "", "not git", 1, nil
	}
	g.calls = append(g.calls, strings.Join(args, " "))
	switch args[0] {
	case "remote":
		return "origin\n", "", 0, nil
	case "symbolic-ref":
		return "origin/main\n", "", 0, nil
	case "rev-parse":
		return g.head + "\n", "", 0, nil
	case "worktree":
		if args[1] == "add" {
			path := args[len(args)-2]
			if err := os.MkdirAll(path, 0o755); err != nil {
				return "", err.Error(), 1, nil
			}
		}
		return "", "", 0, nil
	case "log":
		from, _, _ := strings.Cut(args[len(args)-1], "..")
		have := map[string]bool{}
		for _, s := range g.commits[from] {
			have[s] = true
		}
		var out []string
		for _, s := range g.commits[g.head] {
			if !have[s] {
				out = append(out, s)
			}
		}
		return strings.Join(out, "\n"), "", 0, nil
	}
	return "", "", 0, nil
}

type fixLauncher struct {
	w   *fixWorld
	res core.SessionResult
}

func (l *fixLauncher) Start(_ context.Context, spec core.SessionSpec, emit func(core.Event)) (core.Session, error) {
	k := len(l.w.starts)
	l.w.starts = append(l.w.starts, spec)
	emit(core.NewEvent(core.EvSessionStarted, core.SessionStartedData{}))
	if l.w.script != nil {
		l.w.script(k, spec)
	}
	return &fixSession{res: l.res}, nil
}

type fixSession struct{ res core.SessionResult }

func (s *fixSession) PID() int                 { return 0 }
func (s *fixSession) Scope() string            { return "" }
func (s *fixSession) Wait() core.SessionResult { return s.res }
func (s *fixSession) Stop(time.Duration)       {}

type fixQueue struct {
	core.Queue
	reqs     []core.LeaseRequest
	released int
}

func (q *fixQueue) Estimate(string, string, string, int64) int64 { return 1 << 30 }
func (q *fixQueue) Enqueue(r core.LeaseRequest) (string, error) {
	q.reqs = append(q.reqs, r)
	return fmt.Sprintf("lease-%d", len(q.reqs)), nil
}
func (q *fixQueue) TryAdmit(string) (bool, string, error) { return true, "", nil }
func (q *fixQueue) Release(string, int64) error           { q.released++; return nil }
func (q *fixQueue) Paused() (time.Time, string, bool)     { return time.Time{}, "", false }

type fakeLeaser struct {
	kinds    []string
	released int
}

func (l *fakeLeaser) Acquire(_ context.Context, run, pkg, kind, class string) (core.SessionLease, error) {
	l.kinds = append(l.kinds, kind)
	return &fakeLease{l: l}, nil
}

type fakeLease struct{ l *fakeLeaser }

func (f *fakeLease) Release(int64)            { f.l.released++ }
func (f *fakeLease) Stopped() <-chan struct{} { return nil }

type fakePub struct{ reqs []core.PRRequest }

func (p *fakePub) Open(r core.PRRequest) (core.PRResult, error) {
	p.reqs = append(p.reqs, r)
	return core.PRResult{URL: "https://github.example/o/app/pull/9", Copilot: "requested"}, nil
}
func (p *fakePub) Merged(string) (bool, error) { return false, nil }

type fixRepo struct {
	core.Repo
	main string
}

func (r *fixRepo) Root() string                             { return r.main }
func (r *fixRepo) Name() string                             { return filepath.Base(r.main) }
func (r *fixRepo) MainCheckout() string                     { return r.main }
func (r *fixRepo) IsWorktree(string) bool                   { return true }
func (r *fixRepo) BranchExists(string) bool                 { return false }
func (r *fixRepo) Dirty(string) ([]string, []string, error) { return nil, nil, nil }
func (r *fixRepo) At(string) core.Repo                      { return r }
func (r *fixRepo) Branch() (string, error)                  { return "main", nil }

type fakeStore struct {
	core.Store
	run *fakeRun
}

func (s *fakeStore) Active(repo, prefix string) (core.Run, bool, error) {
	if prefix != core.DeployPrefix {
		return nil, false, nil
	}
	return s.run, true, nil
}

type fakeRun struct {
	core.Run
	mu     sync.Mutex
	id     string
	dir    string
	events []core.Event
}

func (r *fakeRun) ID() string  { return r.id }
func (r *fakeRun) Dir() string { return r.dir }
func (r *fakeRun) PkgDir(id core.PackageID) string {
	p := filepath.Join(r.dir, string(id))
	_ = os.MkdirAll(p, 0o755)
	return p
}
func (r *fakeRun) Emit(e core.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	return nil
}
func (r *fakeRun) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		out = append(out, e.Type)
	}
	return out
}
func (r *fakeRun) has(typ string) bool {
	for _, t := range r.types() {
		if t == typ {
			return true
		}
	}
	return false
}
